package daemon

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	parkReasonApprovalBindingMissing = PlanReasonApprovalBindingMissing
	parkReasonEffectReconciliation   = "effect_reconciliation_required"
	parkReasonExportFailed           = "export_failed"
	parkReasonMaxBytes               = 128
	parkEscalationIDPrefix           = "esc-"
	parkReasonEffectFailed           = "effect_failed"
	effectTargetRefPrefix            = "refs/heads/factory/"
	effectBaseCommitName             = "base_commit"
	effectCandidateTreeName          = "candidate_tree_oid"
	effectExpectedOldRefName         = "expected_old_ref"
	effectPlanDigestName             = "plan_digest"
	effectPortalGenerationName       = "portal_generation"
	effectRepositoryIDName           = "repository_id"
	effectTargetRefName              = "target_ref"
	effectPreconditionCount          = 7
	effectDecisionPrefix             = "plan-approval:"
	effectCommitPayloadTree          = "tree"
	effectCleanupReasonRemove        = "remove_failed"
	treeModeSymlink                  = 0o120000
)

// ErrInvalidWorkspaceTreeEntry reports a candidate tree entry outside the workspace contract.
var ErrInvalidWorkspaceTreeEntry = errors.New("invalid_workspace_tree_entry")

var errEffectPreconditionsMismatch = errors.New("effect_preconditions_mismatch")

// WorkspaceTreeContent opens candidate entries through the retained attempt workspace and proof.
type WorkspaceTreeContent struct {
	Workspace AttemptWorkspace
	Proof     attempt.RemovalProof
}

// Open validates the entry and returns a reader clamped to the walked entry size.
func (c WorkspaceTreeContent) Open(ctx context.Context, entry l0.TreeEntry) (io.ReadCloser, error) {
	if c.Workspace == nil || !c.Proof.Valid() {
		return nil, attempt.ErrRemovalUnverified
	}
	if !validWorkspaceContentEntry(entry) {
		return nil, ErrInvalidWorkspaceTreeEntry
	}
	execWS, ok := c.Workspace.(ExecutionWorkspace)
	if !ok {
		return nil, ErrInvalidWorkspaceTreeEntry
	}
	reader, err := execWS.OpenTreeFile(ctx, c.Proof, entry)
	if err != nil {
		return nil, err
	}
	return &clampedTreeReader{reader: reader, remaining: entry.Size}, nil
}

func validWorkspaceContentEntry(entry l0.TreeEntry) bool {
	if entry.Size < 0 {
		return false
	}
	canonical, ok := l0.CanonicalWorkPath(entry.Path)
	if !ok || canonical != entry.Path {
		return false
	}
	switch entry.Kind {
	case l0.TreeEntryKindFile:
		return entry.Mode == 0o100644 || entry.Mode == 0o100755
	case l0.TreeEntryKindSymlink:
		return entry.Mode == treeModeSymlink
	default:
		return false
	}
}

type clampedTreeReader struct {
	reader    io.ReadCloser
	remaining int64
}

func (r *clampedTreeReader) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.reader.Read(p)
	r.remaining -= int64(n)
	return n, err
}

func (r *clampedTreeReader) Close() error { return r.reader.Close() }

// ExecutionRuntime carries the shared journal, run-directory, clock, ID and logger seams.
type ExecutionRuntime struct {
	Journal RunJournal
	Runs    RunDirectoryFactory
	Clock   func() time.Time
	NewID   func() (string, error)
	Logger  *slog.Logger
}

func (r ExecutionRuntime) valid(requireLogger bool) bool {
	if r.Journal == nil || r.Runs == nil || r.Clock == nil || r.NewID == nil {
		return false
	}
	return !requireLogger || r.Logger != nil
}

func (r ExecutionRuntime) withDefaultLogger() ExecutionRuntime {
	if r.Logger == nil {
		r.Logger = slog.New(slog.DiscardHandler)
	}
	return r
}

// ParkWriterConfig carries the shared durable park writer dependencies.
type ParkWriterConfig struct {
	ExecutionRuntime
	Config PlanningConfigSource
}

// ParkWriter writes one durable Parked transition with its escalation and selected security row.
type ParkWriter struct {
	cfg ParkWriterConfig
}

// NewParkWriter requires every dependency and returns ErrInvalidStartup without one.
func NewParkWriter(cfg ParkWriterConfig) (*ParkWriter, error) {
	if !cfg.valid(true) || cfg.Config == nil {
		return nil, ErrInvalidStartup
	}
	return &ParkWriter{cfg: cfg}, nil
}

// ParkStepRun parks an executing run once with a deterministic escalation and selected security row.
func (w *ParkWriter) ParkStepRun(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
	security *schemas.SecurityEvent, extraEvents ...schemas.FactoryEvent,
) error {
	if w == nil {
		return ErrInvalidStartup
	}
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return err
	}
	if !validParkReason(reason) {
		return errors.New("invalid park reason")
	}
	target, err := w.loadParkTarget(ctx, runID)
	if err != nil {
		return err
	}
	if target.state == leaf.RunStateParked {
		return nil
	}
	escalation, err := w.buildParkEscalation(runID, reason, grant)
	if err != nil {
		return err
	}
	result, err := target.directory.ParkForEscalation(
		ctx, target.digest, target.events, escalation.raw,
		leaf.DecisionID(escalation.decisionID), escalation.policyRevision,
	)
	if err != nil {
		return err
	}
	parkedNow, err := w.writeParkTx(ctx, runID, security, result, extraEvents...)
	if err != nil {
		return err
	}
	if parkedNow {
		w.cfg.Logger.Warn(RecordRunParked,
			fieldRunID, string(runID), fieldEscalationID, escalation.id,
			fieldEscalationKind, string(escalation.kind), fieldReasonCode, reason)
	}
	return nil
}

type parkTarget struct {
	directory *l1.RunDirectory
	digest    leaf.Digest
	events    []schemas.FactoryEvent
	state     leaf.RunState
}

func (w *ParkWriter) loadParkTarget(ctx context.Context, runID leaf.RunID) (parkTarget, error) {
	directory, err := w.cfg.Runs(runID)
	if err != nil {
		return parkTarget{}, err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return parkTarget{}, err
	}
	definition, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return parkTarget{}, err
	}
	events, err := w.readRunEvents(ctx, runID)
	if err != nil {
		return parkTarget{}, err
	}
	state, err := l0.FoldRunState(runID, events)
	if err != nil {
		return parkTarget{}, err
	}
	return parkTarget{
		directory: directory, digest: PlanReplyDigest(definition), events: events, state: state,
	}, nil
}

type parkEscalation struct {
	id             string
	kind           leaf.EscalationKind
	raw            []byte
	decisionID     string
	policyRevision string
}

func (w *ParkWriter) buildParkEscalation(
	runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
) (parkEscalation, error) {
	id := deterministicEscalationID(runID, reason)
	decisionID, err := w.cfg.NewID()
	if err != nil {
		return parkEscalation{}, err
	}
	kind := parkEscalationKind(reason)
	return parkEscalation{
		id: id, kind: kind, raw: encodeEscalation(runID, id, kind, reason),
		decisionID:     decisionID,
		policyRevision: parkPolicyRevision(w.cfg.Config.Current().Generation, grant),
	}, nil
}

func (w *ParkWriter) writeParkTx(
	ctx context.Context, runID leaf.RunID, security *schemas.SecurityEvent,
	result l0.EscalationRaiseResult, extraEvents ...schemas.FactoryEvent,
) (bool, error) {
	parkedNow := false
	_, err := w.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		alreadyParked, stateErr := w.alreadyParked(tx, runID)
		if stateErr != nil || alreadyParked {
			return stateErr
		}
		entries, entryErr := w.parkEntries(runID, result.RunEvent, extraEvents)
		if entryErr != nil {
			return entryErr
		}
		if appendErr := tx.AppendFactoryEvents(runID, entries); appendErr != nil {
			return appendErr
		}
		if appendErr := w.appendParkSecurity(tx, runID, security, result.Security); appendErr != nil {
			return appendErr
		}
		parkedNow = true
		return nil
	})
	return parkedNow, err
}

func (w *ParkWriter) alreadyParked(tx l1.JournalTx, runID leaf.RunID) (bool, error) {
	current, err := tx.RunEvents(runID)
	if err != nil {
		return false, err
	}
	state, err := l0.FoldRunState(runID, current)
	if err != nil {
		return false, err
	}
	return state == leaf.RunStateParked, nil
}

func (w *ParkWriter) parkEntries(
	runID leaf.RunID, parkEvent schemas.FactoryEvent, extraEvents []schemas.FactoryEvent,
) ([]l1.FactoryJournalEntry, error) {
	events := append(append([]schemas.FactoryEvent(nil), extraEvents...), parkEvent)
	entries := make([]l1.FactoryJournalEntry, 0, len(events))
	for _, event := range events {
		id, err := w.cfg.NewID()
		if err != nil {
			return nil, err
		}
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: w.cfg.Clock(),
			},
			Event: event,
		})
	}
	return entries, nil
}

func (w *ParkWriter) appendParkSecurity(
	tx l1.JournalTx, runID leaf.RunID, caller, result *schemas.SecurityEvent,
) error {
	selected := selectParkSecurity(caller, result)
	if selected == nil {
		return nil
	}
	input, err := l1.SecurityJournalInput(*selected)
	if err != nil {
		return err
	}
	id, err := w.cfg.NewID()
	if err != nil {
		return err
	}
	input.ID, input.TraceID = id, string(runID)
	input.Actor, input.Timestamp = handoffActor, w.cfg.Clock()
	input.Target = nil
	return tx.AppendInputs([]l1.JournalInput{input})
}

func (w *ParkWriter) readRunEvents(ctx context.Context, runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	var events []schemas.FactoryEvent
	_, err := w.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = found
		return nil
	})
	return events, err
}

func selectParkSecurity(caller, result *schemas.SecurityEvent) *schemas.SecurityEvent {
	if caller != nil {
		return caller
	}
	return result
}

func deterministicEscalationID(runID leaf.RunID, reason string) string {
	sum := sha256.Sum256([]byte(string(runID) + "\x00" + reason))
	return parkEscalationIDPrefix + hex.EncodeToString(sum[:])
}

func parkEscalationKind(reason string) leaf.EscalationKind {
	switch reason {
	case parkReasonApprovalBindingMissing:
		return leaf.EscalationKindApprovalRequired
	case parkReasonEffectReconciliation:
		return leaf.EscalationKindOutcomeUnknown
	default:
		return leaf.EscalationKindBlocked
	}
}

func parkPolicyRevision(generation string, grant schemas.ApprovalGrant) string {
	if grant.PolicyRevision != "" {
		return grant.PolicyRevision
	}
	return policyRevisionOf(generation)
}

func validParkReason(reason string) bool {
	return reason != "" && len(reason) <= parkReasonMaxBytes && validExecutionReportText(reason)
}

// IssueEffectIntent records or reuses the round-scoped effect intent before any broker commit.
//
//nolint:gocognit,gocyclo // Intent issuing checks binding, slot and dispatch together.
func (s *stepExecutor) IssueEffectIntent(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant, outcome StepOutcome,
) (EffectIntentState, error) {
	if s == nil {
		return EffectIntentState{}, ErrInvalidStartup
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return EffectIntentState{}, err
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return EffectIntentState{}, err
	}
	binding, reason, err := s.loadIssueBinding(ctx, directory, runID, grant)
	if err != nil {
		return EffectIntentState{}, err
	}
	if reason != "" {
		return s.parkIssueBinding(ctx, runID, grant, progress, reason)
	}
	approval := binding.approval
	approvedAt, parseErr := time.Parse(time.RFC3339Nano, approval.ApprovedAt)
	if parseErr != nil {
		return s.parkIssueBinding(ctx, runID, grant, progress, PlanReasonApprovalBindingMissing)
	}
	format := outcome.Base.ObjectFormat
	if l0.ZeroGitOID(format) == "" || outcome.Candidate.ObjectFormat != format {
		return EffectIntentState{}, errEffectPreconditionsMismatch
	}
	candidateTree, err := l0.TreeObjectOID(outcome.Candidate)
	if err != nil {
		return EffectIntentState{}, errEffectPreconditionsMismatch
	}
	effectID, operationID, err := effectIdentity(runID, step, outcome.Round)
	if err != nil {
		return EffectIntentState{}, err
	}
	baseCommit, expectedOld, err := effectBaseAndOldRef(format, step, outcome.Round, outcome.Base.Commit, progress)
	if err != nil {
		return EffectIntentState{}, err
	}
	treeDigest, digestErr := l0.GitTreeDigest(format, candidateTree)
	if digestErr != nil {
		return EffectIntentState{}, errEffectPreconditionsMismatch
	}
	idempotencyKey, keyErr := l0.DeriveIdempotencyKey(
		runID, operationID, leaf.EffectKindRefUpdate, treeDigest,
	)
	if keyErr != nil {
		return EffectIntentState{}, errEffectPreconditionsMismatch
	}
	pinnedDate := approvedAt.UTC().Format(time.RFC3339)
	preconditions := effectPreconditions(
		baseCommit, candidateTree, expectedOld, grant.PlanDigest,
		grant.PortalGeneration, grant.RepositoryID, effectTargetRefPrefix+string(runID),
	)
	intent := schemas.EffectIntent{
		EffectID: effectID, RunID: runID, OperationID: operationID,
		IdempotencyKey: idempotencyKey, Kind: leaf.EffectKindRefUpdate,
		Preconditions: preconditions, PinnedCommitDate: schemas.Set(pinnedDate),
	}
	raw, encodeErr := schemas.EncodeEffectIntent(intent)
	if encodeErr != nil {
		return EffectIntentState{}, errEffectPreconditionsMismatch
	}
	digest := PlanReplyDigest(raw)
	decisionRef := leaf.DecisionID(effectDecisionPrefix + string(grant.GrantID))
	slot, slotErr := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
	if slotErr != nil {
		return EffectIntentState{}, slotErr
	}
	publishedNew, slotErr := s.ensureEffectSlot(ctx, directory, slot, raw)
	if slotErr != nil {
		return EffectIntentState{}, slotErr
	}
	state, err := s.executeEffectIntentTx(
		ctx, runID, effectID, intent, digest, decisionRef, grant.PolicyRevision, progress,
	)
	if err != nil {
		if publishedNew {
			s.cleanupEffectSlot(ctx, runID, directory, slot, effectID)
		}
		return EffectIntentState{}, err
	}
	state.Progress = withEffectIntent(progress, intent, state.Status)
	return state, nil
}

type issueBinding struct {
	approval l1.PlanApprovalState
}

//nolint:gocyclo // Binding resolution checks every refusal branch.
func (s *stepExecutor) loadIssueBinding(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
	grant schemas.ApprovalGrant,
) (issueBinding, string, error) {
	run, alias, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		if _, ok := errors.AsType[*executionBindingError](err); ok {
			return issueBinding{}, PlanReasonApprovalBindingMissing, nil
		}
		return issueBinding{}, "", err
	}
	approval, found, err := s.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return issueBinding{}, "", err
	}
	if !found || approval.RunID != runID || approval.Outcome != planApprovalOutcome ||
		approval.RequestID != run.RequestID ||
		!approvalMatchesBinding(approval, run, grant, runID) ||
		!grantHasCoreScope(grant, run, runID) {
		return issueBinding{}, PlanReasonApprovalBindingMissing, nil
	}
	submission, subFound, err := s.cfg.Submissions.PortalSubmissionByTrace(ctx, string(runID))
	if err != nil {
		return issueBinding{}, "", err
	}
	if !subFound || submission.RequestID != string(run.RequestID) ||
		submission.Alias != alias || submission.TraceID != string(runID) {
		return issueBinding{}, PlanReasonApprovalBindingMissing, nil
	}
	if _, parseErr := leaf.ParseGrantID(string(grant.GrantID)); parseErr != nil {
		//nolint:nilerr // Binding refusal returns a park reason instead of an error.
		return issueBinding{}, PlanReasonApprovalBindingMissing, nil
	}
	return issueBinding{approval: approval}, "", nil
}

func (s *stepExecutor) parkIssueBinding(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, reason string,
) (EffectIntentState, error) {
	if err := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil); err != nil {
		return EffectIntentState{}, err
	}
	return EffectIntentState{
		Parked: true, Reason: reason, Progress: progress,
	}, nil
}

func effectIdentity(
	runID leaf.RunID, step, round int,
) (leaf.EffectID, leaf.OperationID, error) {
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		return "", "", err
	}
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil {
		return "", "", err
	}
	return effectID, operationID, nil
}

//nolint:gocritic // Base and old-ref resolution returns two OIDs and error.
func effectBaseAndOldRef(
	format l0.GitObjectFormat, step, round int, base l0.GitOID, progress l1.StepProgress,
) (l0.GitOID, l0.GitOID, error) {
	if step == 1 && round == 1 {
		parsed, err := l0.ParseGitOID(format, string(base))
		if err != nil || parsed == l0.ZeroGitOID(format) {
			return "", "", errEffectPreconditionsMismatch
		}
		return parsed, l0.ZeroGitOID(format), nil
	}
	previous, err := l0.ParseGitOID(format, progress.Head)
	if err != nil || previous == l0.ZeroGitOID(format) {
		return "", "", errEffectPreconditionsMismatch
	}
	return previous, previous, nil
}

func effectPreconditions(
	baseCommit, candidateTree, expectedOld l0.GitOID, planDigest leaf.Digest,
	generation uint64, repositoryID leaf.ResourceID, targetRef string,
) []schemas.EffectPrecondition {
	return []schemas.EffectPrecondition{
		{Name: effectBaseCommitName, Value: string(baseCommit)},
		{Name: effectCandidateTreeName, Value: string(candidateTree)},
		{Name: effectExpectedOldRefName, Value: string(expectedOld)},
		{Name: effectPlanDigestName, Value: string(planDigest)},
		{Name: effectPortalGenerationName, Value: strconv.FormatUint(generation, 10)},
		{Name: effectRepositoryIDName, Value: string(repositoryID)},
		{Name: effectTargetRefName, Value: targetRef},
	}
}

func (s *stepExecutor) ensureEffectSlot(
	ctx context.Context, directory *l1.RunDirectory, slot l1.RunSlot, raw []byte,
) (bool, error) {
	existing, err := directory.ReadRunContent(ctx, slot)
	if err == nil {
		if !bytes.Equal(existing, raw) {
			return false, errEffectPreconditionsMismatch
		}
		return false, nil
	}
	if !runSlotMissing(err) {
		return false, err
	}
	if _, err := directory.PublishRunContent(ctx, slot, raw); err != nil {
		return false, err
	}
	return true, nil
}

func runSlotMissing(err error) bool {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	return ok && runErr.Category == l1.RunErrorMissing
}

func (s *stepExecutor) cleanupEffectSlot(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
	slot l1.RunSlot, effectID leaf.EffectID,
) {
	cleanupCtx := context.WithoutCancel(ctx)
	if err := directory.RemoveRunContent(cleanupCtx, slot); err != nil {
		reason := effectCleanupReasonRemove
		if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok && runErr.Category != "" {
			reason = runErr.Category
		}
		s.cfg.Logger.Warn(RecordExecutionEffectSlotCleanupFailed,
			fieldRunID, string(runID), fieldItem, string(effectID), fieldReason, reason)
	}
}

//nolint:gocognit,gocyclo,revive // Transaction helper carries dispatch inputs and branches.
func (s *stepExecutor) executeEffectIntentTx(
	ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
	intent schemas.EffectIntent, digest leaf.Digest, decisionRef leaf.DecisionID,
	policyRevision string, progress l1.StepProgress,
) (EffectIntentState, error) {
	state := EffectIntentState{Intent: intent, Digest: digest, Progress: progress}
	var envelopeID string
	var execute bool
	var intentEvent *schemas.FactoryEvent
	var recorded *l0.RecordedEffect
	var security *schemas.SecurityEvent
	var foldedStatus leaf.EffectStatus
	ack, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		plan, planErr := l0.PlanEffectDispatch(intent, digest, prior, decisionRef, policyRevision)
		if planErr != nil {
			return planErr
		}
		state.Action = plan.Action
		switch plan.Action {
		case l0.EffectActionExecute:
			if plan.Event == nil {
				return errors.New("effect dispatch has no intent event")
			}
			id, idErr := s.cfg.NewID()
			if idErr != nil {
				return idErr
			}
			envelopeID = id
			entry := l1.FactoryJournalEntry{
				Envelope: l1.JournalEnvelope{
					ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: s.cfg.Clock(),
				},
				Event: *plan.Event,
			}
			if appendErr := tx.AppendFactoryEvents(
				runID, []l1.FactoryJournalEntry{entry},
			); appendErr != nil {
				return appendErr
			}
			execute, intentEvent = true, plan.Event
		case l0.EffectActionReturnRecorded:
			if plan.Recorded == nil {
				return errors.New("effect recorded result is absent")
			}
			recorded = plan.Recorded
		case l0.EffectActionParkReconciliation:
			if plan.Security == nil {
				return errors.New("effect security event is absent")
			}
			security = plan.Security
			folded, foldErr := l0.FoldEffectState(effectID, prior)
			if foldErr != nil {
				return foldErr
			}
			foldedStatus = folded.Status
		default:
			return l0.ErrIllegalEffectTransition
		}
		return nil
	})
	if err != nil {
		return EffectIntentState{}, err
	}
	if execute {
		if err := validateEffectIntentAck(ack, envelopeID); err != nil {
			return EffectIntentState{}, err
		}
		receipt, receiptErr := l1.NewEffectIntentReceipt(
			runID, effectID, string(intent.OperationID), *intentEvent, digest, ack,
		)
		if receiptErr != nil {
			return EffectIntentState{}, receiptErr
		}
		state.Receipt = &receipt
		state.Status = leaf.EffectStatusIntended
		return state, nil
	}
	if recorded != nil {
		state.Status = recorded.Status
		state.ObservedResult = recorded.ObservedResult
		return state, nil
	}
	state.Security = security
	state.Parked = true
	state.Reason = parkReasonEffectReconciliation
	state.Status = foldedStatus
	return state, nil
}

func validateEffectIntentAck(ack l1.JournalAck, envelopeID string) error {
	if ack.Rows != 1 || ack.FirstSequence <= 0 ||
		ack.FirstSequence != ack.LastSequence || ack.LastRowID != envelopeID ||
		len(ack.HeadHash) != 64 {
		return l1.ErrInvalidEffectIntentReceipt
	}
	if _, err := leaf.ParseDigest(ack.HeadHash); err != nil {
		return l1.ErrInvalidEffectIntentReceipt
	}
	return nil
}

func withEffectIntent(
	progress l1.StepProgress, intent schemas.EffectIntent, status leaf.EffectStatus,
) l1.StepProgress {
	copied := intent
	progress.EffectIntent = &copied
	progress.EffectStatus = status
	return progress
}

type reconcileBinding struct {
	run            schemas.Run
	alias          string
	approval       l1.PlanApprovalState
	grant          schemas.ApprovalGrant
	submission     l1.PortalSubmissionState
	portalRef      broker.PortalRef
	decisionRef    leaf.DecisionID
	policyRevision string
}

type effectValidation struct {
	intent         schemas.EffectIntent
	binding        reconcileBinding
	git            broker.PortalGit
	format         l0.GitObjectFormat
	step           int
	round          int
	candidateTree  l0.GitOID
	expectedOld    l0.GitOID
	baseCommit     l0.GitOID
	digest         leaf.Digest
	decisionRef    leaf.DecisionID
	policyRevision string
}

// ReconcilePendingEffect reconciles or parks the durable pending effect of one run.
//
//nolint:gocyclo // Reconciliation dispatches every durable effect status.
func (s *stepExecutor) ReconcilePendingEffect(
	ctx context.Context, runID leaf.RunID,
) (ReconcileOutcome, error) {
	if s == nil {
		return ReconcileOutcome{}, ErrInvalidStartup
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	if progress.EffectIntent == nil {
		return ReconcileOutcome{Status: progress.EffectStatus, Progress: progress}, nil
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	swept, parked, err := s.sweepOrphanEffectSlots(ctx, runID, directory)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	if parked {
		return s.reconcileProgressOutcome(
			ctx, runID, progress.EffectStatus, true, parkReasonEffectReconciliation,
		)
	}
	if swept {
		return s.reconcileProgressOutcome(ctx, runID, "", false, "")
	}
	intent := *progress.EffectIntent
	parsedRun, step, round, parseErr := l1.ParseEffectID(intent.EffectID)
	if parseErr != nil || parsedRun != runID ||
		step != progress.PendingStep || round != progress.PendingRound {
		return s.parkReconcile(
			ctx, runID, parkReasonEffectReconciliation, schemas.ApprovalGrant{}, progress.EffectStatus,
		)
	}
	status := progress.EffectStatus
	if status == leaf.EffectStatusFailed {
		return ReconcileOutcome{Status: status, Progress: progress}, nil
	}
	if status == leaf.EffectStatusSucceeded {
		return s.reconcileSucceededEffect(ctx, runID, directory, intent, progress)
	}
	if status != leaf.EffectStatusIntended && status != leaf.EffectStatusOutcomeUnknown {
		return s.parkReconcile(
			ctx, runID, parkReasonEffectReconciliation, schemas.ApprovalGrant{}, status,
		)
	}
	return s.reconcileActiveEffect(ctx, runID, directory, intent, progress)
}

//nolint:gocognit // Orphan sweep scans slots and events in one flow.
func (s *stepExecutor) sweepOrphanEffectSlots(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
) (swept, parked bool, err error) {
	slots, listErr := directory.ListRunContent(ctx, l1.RunSlotEffect)
	if listErr != nil {
		if slotListRefusal(listErr) {
			return false, false, nil
		}
		return false, false, listErr
	}
	if len(slots) == 0 {
		return false, false, nil
	}
	events, readErr := s.readRunEvents(ctx, runID)
	if readErr != nil {
		return false, false, readErr
	}
	eventIDs := map[string]bool{}
	for _, event := range events {
		if strings.HasPrefix(string(event.Type), "factory.effect.") {
			eventIDs[event.RecordID] = true
		}
	}
	for _, slot := range slots {
		if eventIDs[slot.Item] {
			continue
		}
		if removeErr := directory.RemoveRunContent(ctx, slot); removeErr != nil {
			s.logEffectSlotCleanupFailure(runID, slot, removeErr)
			if parkErr := s.cfg.Parks.ParkStepRun(
				ctx, runID, parkReasonEffectReconciliation, schemas.ApprovalGrant{}, nil,
			); parkErr != nil {
				return false, false, parkErr
			}
			return false, true, nil
		}
		swept = true
	}
	return swept, false, nil
}

func (s *stepExecutor) logEffectSlotCleanupFailure(
	runID leaf.RunID, slot l1.RunSlot, err error,
) {
	reason := effectCleanupReasonRemove
	if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok && runErr.Category != "" {
		reason = runErr.Category
	}
	s.cfg.Logger.Warn(RecordExecutionEffectSlotCleanupFailed,
		fieldRunID, string(runID), fieldItem, slot.Item, fieldReason, reason)
}

func (s *stepExecutor) reconcileProgressOutcome(
	ctx context.Context, runID leaf.RunID, status leaf.EffectStatus,
	parked bool, reason string,
) (ReconcileOutcome, error) {
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	if status == "" {
		status = progress.EffectStatus
	}
	return ReconcileOutcome{Status: status, Progress: progress, Parked: parked, Reason: reason}, nil
}

func (s *stepExecutor) parkReconcile(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
	status leaf.EffectStatus,
) (ReconcileOutcome, error) {
	if err := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil); err != nil {
		return ReconcileOutcome{}, err
	}
	newProgress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	return ReconcileOutcome{
		Status: status, Progress: newProgress, Parked: true, Reason: reason,
	}, nil
}

func (s *stepExecutor) readRunEvents(
	ctx context.Context, runID leaf.RunID,
) ([]schemas.FactoryEvent, error) {
	var events []schemas.FactoryEvent
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = found
		return nil
	})
	return events, err
}

func (s *stepExecutor) reconcileSucceededEffect(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
	intent schemas.EffectIntent, progress l1.StepProgress,
) (ReconcileOutcome, error) {
	_, step, _, parseErr := l1.ParseEffectID(intent.EffectID)
	values, ok := preconditionValues(intent)
	if parseErr != nil || !ok {
		return s.parkReconcile(
			ctx, runID, parkReasonEffectReconciliation, schemas.ApprovalGrant{}, leaf.EffectStatusSucceeded,
		)
	}
	candidateValue := values[effectCandidateTreeName]
	if effectCommitRowPresent(progress, step, candidateValue) {
		return ReconcileOutcome{Status: leaf.EffectStatusSucceeded, Progress: progress}, nil
	}
	validation, grant, parkReason, err := s.validateReconcileEffect(
		ctx, directory, runID, intent, progress,
	)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	if parkReason != "" {
		return s.parkReconcile(ctx, runID, parkReason, grant, leaf.EffectStatusSucceeded)
	}
	refCommit, found, refTree, readErr := s.readReconcileRef(ctx, validation)
	if readErr == nil && found && refTree == validation.candidateTree {
		if err := s.appendRow(ctx, runID, EventGitCommitCreated, gitCommitCreatedPayload{
			RunID: runID, Step: validation.step, Round: validation.round,
			Commit: string(refCommit), Tree: string(validation.candidateTree),
		}); err != nil {
			return ReconcileOutcome{}, err
		}
		return s.reconcileProgressOutcome(ctx, runID, leaf.EffectStatusSucceeded, false, "")
	}
	return s.parkReconcile(
		ctx, runID, parkReasonEffectReconciliation, grant, leaf.EffectStatusSucceeded,
	)
}

func (s *stepExecutor) reconcileActiveEffect(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
	intent schemas.EffectIntent, progress l1.StepProgress,
) (ReconcileOutcome, error) {
	validation, grant, parkReason, err := s.validateReconcileEffect(
		ctx, directory, runID, intent, progress,
	)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	if parkReason != "" {
		return s.parkReconcile(ctx, runID, parkReason, grant, progress.EffectStatus)
	}
	refCommit, found, refTree, readErr := s.readReconcileRef(ctx, validation)
	candidateMatch := readErr == nil && found && refTree == validation.candidateTree
	expectedMatch := readErr == nil && matchesExpectedOld(
		validation.expectedOld, validation.format, refCommit, found,
	)
	if progress.EffectStatus == leaf.EffectStatusIntended {
		return s.reconcileIntendedEffect(
			ctx, runID, validation, grant, progress, refCommit,
			candidateMatch, expectedMatch, readErr,
		)
	}
	return s.reconcileUnknownEffect(
		ctx, runID, validation, grant, progress, refCommit,
		candidateMatch, expectedMatch, readErr,
	)
}

//nolint:revive // Reconciliation helper carries validated effect state.
func (s *stepExecutor) reconcileIntendedEffect(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	grant schemas.ApprovalGrant, progress l1.StepProgress, refCommit l0.GitOID,
	candidateMatch, expectedMatch bool, readErr error,
) (ReconcileOutcome, error) {
	switch {
	case readErr == nil && candidateMatch:
		err := s.recordIntendedSuccess(ctx, runID, validation, progress, refCommit)
		if err != nil {
			return ReconcileOutcome{}, err
		}
		return s.reconcileProgressOutcome(ctx, runID, leaf.EffectStatusSucceeded, false, "")
	case readErr == nil && expectedMatch:
		return s.recordIntendedFailure(ctx, runID, validation, grant)
	default:
		return s.recordIntendedUnknown(ctx, runID, validation, grant)
	}
}

//nolint:revive // Reconciliation helper carries validated effect state.
func (s *stepExecutor) reconcileUnknownEffect(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	grant schemas.ApprovalGrant, progress l1.StepProgress, refCommit l0.GitOID,
	candidateMatch, expectedMatch bool, readErr error,
) (ReconcileOutcome, error) {
	switch {
	case readErr == nil && candidateMatch:
		err := s.reconcileUnknownSuccess(ctx, runID, validation, progress, refCommit)
		if err != nil {
			return ReconcileOutcome{}, err
		}
		return s.reconcileProgressOutcome(ctx, runID, leaf.EffectStatusSucceeded, false, "")
	case readErr == nil && expectedMatch:
		return s.reconcileUnknownFailure(ctx, runID, validation, grant)
	default:
		return s.parkReconcile(
			ctx, runID, parkReasonEffectReconciliation, grant, leaf.EffectStatusOutcomeUnknown,
		)
	}
}

func (s *stepExecutor) recordIntendedSuccess(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	progress l1.StepProgress, refCommit l0.GitOID,
) error {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, _, outcomeErr := l0.RecordEffectOutcome(
			validation.intent, validation.digest, prior,
			l0.EffectReport{
				Status: leaf.EffectStatusSucceeded, ObservedResult: string(refCommit),
			},
			validation.decisionRef, validation.policyRevision,
		)
		if outcomeErr != nil {
			return outcomeErr
		}
		if err := s.appendFactoryEventTx(tx, runID, event); err != nil {
			return err
		}
		if effectCommitRowPresent(progress, validation.step, string(validation.candidateTree)) {
			return nil
		}
		return s.appendRowTx(tx, runID, EventGitCommitCreated, gitCommitCreatedPayload{
			RunID: runID, Step: validation.step, Round: validation.round,
			Commit: string(refCommit), Tree: string(validation.candidateTree),
		})
	})
	return err
}

func (s *stepExecutor) recordIntendedFailure(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	grant schemas.ApprovalGrant,
) (ReconcileOutcome, error) {
	prior, err := s.readRunEvents(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	observed := string(validation.expectedOld)
	failedEvent, _, outcomeErr := l0.RecordEffectOutcome(
		validation.intent, validation.digest, prior,
		l0.EffectReport{Status: leaf.EffectStatusFailed, ObservedResult: observed},
		validation.decisionRef, validation.policyRevision,
	)
	if outcomeErr != nil {
		return ReconcileOutcome{}, outcomeErr
	}
	if parkErr := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonEffectFailed, grant, nil, failedEvent,
	); parkErr != nil {
		return ReconcileOutcome{}, parkErr
	}
	newProgress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	return ReconcileOutcome{
		Status: leaf.EffectStatusFailed, Progress: newProgress,
		Parked: true, Reason: parkReasonEffectFailed,
	}, nil
}

func (s *stepExecutor) recordIntendedUnknown(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	grant schemas.ApprovalGrant,
) (ReconcileOutcome, error) {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, security, outcomeErr := l0.RecordEffectOutcome(
			validation.intent, validation.digest, prior,
			l0.EffectReport{Status: leaf.EffectStatusOutcomeUnknown},
			validation.decisionRef, validation.policyRevision,
		)
		if outcomeErr != nil {
			return outcomeErr
		}
		if err := s.appendFactoryEventTx(tx, runID, event); err != nil {
			return err
		}
		if security == nil {
			return errors.New("effect outcome security event is absent")
		}
		return s.appendSecurityTx(tx, runID, *security)
	})
	if err != nil {
		return ReconcileOutcome{}, err
	}
	return s.parkReconcile(
		ctx, runID, parkReasonEffectReconciliation, grant, leaf.EffectStatusOutcomeUnknown,
	)
}

func (s *stepExecutor) reconcileUnknownSuccess(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	progress l1.StepProgress, refCommit l0.GitOID,
) error {
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		prior, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		event, security, reconcileErr := l0.ReconcileEffect(
			validation.intent, validation.digest, prior,
			l0.EffectReport{
				Status: leaf.EffectStatusSucceeded, ObservedResult: string(refCommit),
			},
			validation.decisionRef, validation.policyRevision,
		)
		if reconcileErr != nil {
			return reconcileErr
		}
		if err := s.appendFactoryEventTx(tx, runID, event); err != nil {
			return err
		}
		if err := s.appendSecurityTx(tx, runID, security); err != nil {
			return err
		}
		if effectCommitRowPresent(progress, validation.step, string(validation.candidateTree)) {
			return nil
		}
		return s.appendRowTx(tx, runID, EventGitCommitCreated, gitCommitCreatedPayload{
			RunID: runID, Step: validation.step, Round: validation.round,
			Commit: string(refCommit), Tree: string(validation.candidateTree),
		})
	})
	return err
}

func (s *stepExecutor) reconcileUnknownFailure(
	ctx context.Context, runID leaf.RunID, validation effectValidation,
	grant schemas.ApprovalGrant,
) (ReconcileOutcome, error) {
	prior, err := s.readRunEvents(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	observed := string(validation.expectedOld)
	event, security, reconcileErr := l0.ReconcileEffect(
		validation.intent, validation.digest, prior,
		l0.EffectReport{Status: leaf.EffectStatusFailed, ObservedResult: observed},
		validation.decisionRef, validation.policyRevision,
	)
	if reconcileErr != nil {
		return ReconcileOutcome{}, reconcileErr
	}
	if parkErr := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonEffectFailed, grant, &security, event,
	); parkErr != nil {
		return ReconcileOutcome{}, parkErr
	}
	newProgress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return ReconcileOutcome{}, err
	}
	return ReconcileOutcome{
		Status: leaf.EffectStatusFailed, Progress: newProgress,
		Parked: true, Reason: parkReasonEffectFailed,
	}, nil
}

//nolint:revive,gocyclo // Validation returns parsed state, grant, park reason and error.
func (s *stepExecutor) validateReconcileEffect(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
	intent schemas.EffectIntent, progress l1.StepProgress,
) (effectValidation, schemas.ApprovalGrant, string, error) {
	parsedRun, step, round, parseErr := l1.ParseEffectID(intent.EffectID)
	if parseErr != nil || parsedRun != runID ||
		step != progress.PendingStep || round != progress.PendingRound {
		//nolint:nilerr // Malformed intent returns a park reason instead of an error.
		return effectValidation{}, schemas.ApprovalGrant{}, parkReasonEffectReconciliation, nil
	}
	raw, encodeErr := schemas.EncodeEffectIntent(intent)
	if encodeErr != nil || intent.RunID != runID || intent.Kind != leaf.EffectKindRefUpdate {
		//nolint:nilerr // Malformed intent returns a park reason instead of an error.
		return effectValidation{}, schemas.ApprovalGrant{}, parkReasonEffectReconciliation, nil
	}
	expectedOperation, opErr := l1.OperationID(parsedRun, step, round)
	if opErr != nil || intent.OperationID != expectedOperation {
		//nolint:nilerr // Malformed operation returns a park reason instead of an error.
		return effectValidation{}, schemas.ApprovalGrant{}, parkReasonEffectReconciliation, nil
	}
	binding, reason, err := s.loadReconcileBinding(ctx, directory, runID)
	if err != nil {
		return effectValidation{}, binding.grant, "", err
	}
	if reason != "" {
		return effectValidation{}, binding.grant, reason, nil
	}
	events, eventsErr := s.readRunEvents(ctx, runID)
	if eventsErr != nil {
		return effectValidation{}, binding.grant, "", eventsErr
	}
	if !reconcileIntentMatchesJournal(intent.EffectID, raw, events) {
		return effectValidation{}, binding.grant, parkReasonEffectReconciliation, nil
	}
	git, gitErr := s.cfg.Git.Git(binding.portalRef)
	if gitErr != nil {
		//nolint:nilerr // Unavailable Git returns a park reason instead of an error.
		return effectValidation{}, binding.grant, PlanReasonApprovalBindingMissing, nil
	}
	format, formatErr := git.ObjectFormat(ctx, binding.portalRef)
	if formatErr != nil {
		//nolint:nilerr // Object-format refusal returns a park reason instead of an error.
		return effectValidation{}, binding.grant, parkReasonEffectReconciliation, nil
	}
	parsed, ok := validateReconcilePreconditions(intent, binding, runID, format)
	if !ok {
		return effectValidation{}, binding.grant, parkReasonEffectReconciliation, nil
	}
	parsed.intent = intent
	parsed.binding = binding
	parsed.git = git
	parsed.format = format
	parsed.step, parsed.round = step, round
	parsed.digest = PlanReplyDigest(raw)
	parsed.decisionRef = binding.decisionRef
	parsed.policyRevision = binding.policyRevision
	return parsed, binding.grant, "", nil
}

func reconcileIntentMatchesJournal(
	effectID leaf.EffectID, raw []byte, events []schemas.FactoryEvent,
) bool {
	digest := PlanReplyDigest(raw)
	intended := false
	for _, event := range events {
		if event.Type != schemas.FactoryEventEffectIntended ||
			event.RecordID != string(effectID) {
			continue
		}
		intended = true
		if event.ContentDigest != digest {
			return false
		}
	}
	return intended
}

func validateReconcilePreconditions(
	intent schemas.EffectIntent, binding reconcileBinding, runID leaf.RunID,
	format l0.GitObjectFormat,
) (effectValidation, bool) {
	values, ok := preconditionValues(intent)
	if !ok {
		return effectValidation{}, false
	}
	baseCommit, err := l0.ParseGitOID(format, values[effectBaseCommitName])
	if err != nil || baseCommit == l0.ZeroGitOID(format) {
		return effectValidation{}, false
	}
	candidateTree, err := l0.ParseGitOID(format, values[effectCandidateTreeName])
	if err != nil || candidateTree == l0.ZeroGitOID(format) {
		return effectValidation{}, false
	}
	expectedOld, err := l0.ParseGitOID(format, values[effectExpectedOldRefName])
	if err != nil {
		return effectValidation{}, false
	}
	if values[effectPlanDigestName] != string(binding.grant.PlanDigest) ||
		values[effectPortalGenerationName] != strconv.FormatUint(
			binding.approval.PortalGeneration, 10) ||
		values[effectRepositoryIDName] != string(binding.approval.RepositoryID) ||
		values[effectTargetRefName] != effectTargetRefPrefix+string(runID) {
		return effectValidation{}, false
	}
	if _, err := leaf.ParseDigest(values[effectPlanDigestName]); err != nil {
		return effectValidation{}, false
	}
	if intent.PinnedCommitDate.IsSet() {
		if _, err := time.Parse(time.RFC3339, intent.PinnedCommitDate.Value); err != nil {
			return effectValidation{}, false
		}
	}
	return effectValidation{
		candidateTree: candidateTree, expectedOld: expectedOld, baseCommit: baseCommit,
	}, true
}

func preconditionValues(intent schemas.EffectIntent) (map[string]string, bool) {
	if len(intent.Preconditions) != effectPreconditionCount {
		return nil, false
	}
	expected := []string{
		effectBaseCommitName, effectCandidateTreeName, effectExpectedOldRefName,
		effectPlanDigestName, effectPortalGenerationName, effectRepositoryIDName,
		effectTargetRefName,
	}
	values := make(map[string]string, effectPreconditionCount)
	for index, name := range expected {
		precondition := intent.Preconditions[index]
		if precondition.Name != name {
			return nil, false
		}
		values[name] = precondition.Value
	}
	return values, true
}

func (s *stepExecutor) loadReconcileBinding(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
) (reconcileBinding, string, error) {
	var binding reconcileBinding
	run, alias, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		if _, ok := errors.AsType[*executionBindingError](err); ok {
			return binding, PlanReasonApprovalBindingMissing, nil
		}
		return binding, "", err
	}
	binding.run, binding.alias = run, alias
	approval, found, err := s.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return binding, "", err
	}
	if !found || approval.RunID != runID || approval.Outcome != planApprovalOutcome ||
		approval.RequestID != run.RequestID {
		return binding, PlanReasonApprovalBindingMissing, nil
	}
	binding.approval = approval
	grant, reason, err := s.loadReconcileGrant(ctx, directory, approval, run, runID)
	if err != nil || reason != "" {
		return binding, reason, err
	}
	binding.grant = grant
	submission, found, err := s.cfg.Submissions.PortalSubmissionByTrace(ctx, string(runID))
	if err != nil {
		return binding, "", err
	}
	if !found || submission.RequestID != string(run.RequestID) ||
		submission.TraceID != string(runID) || submission.Alias != alias {
		return binding, PlanReasonApprovalBindingMissing, nil
	}
	binding.submission = submission
	binding.portalRef = broker.PortalRef{
		Alias: alias, Generation: approval.PortalGeneration, RepositoryID: approval.RepositoryID,
	}
	binding.decisionRef = leaf.DecisionID(effectDecisionPrefix + string(grant.GrantID))
	binding.policyRevision = grant.PolicyRevision
	return binding, "", nil
}

func (s *stepExecutor) loadReconcileGrant(
	ctx context.Context, directory *l1.RunDirectory, approval l1.PlanApprovalState,
	run schemas.Run, runID leaf.RunID,
) (schemas.ApprovalGrant, string, error) {
	slots, err := directory.ListRunContent(ctx, l1.RunSlotGrant)
	if err != nil {
		if slotListRefusal(err) {
			return schemas.ApprovalGrant{}, PlanReasonApprovalBindingMissing, nil
		}
		return schemas.ApprovalGrant{}, "", err
	}
	if len(slots) != 1 {
		return schemas.ApprovalGrant{}, PlanReasonApprovalBindingMissing, nil
	}
	raw, err := directory.ReadRunContent(ctx, slots[0])
	if err != nil {
		if slotListRefusal(err) {
			return schemas.ApprovalGrant{}, PlanReasonApprovalBindingMissing, nil
		}
		return schemas.ApprovalGrant{}, "", err
	}
	grant, valid := decodeSchedulerGrant(raw)
	if !valid || !approvalMatchesBinding(approval, run, grant, runID) ||
		!grantHasCoreScope(grant, run, runID) {
		return schemas.ApprovalGrant{}, PlanReasonApprovalBindingMissing, nil
	}
	return grant, "", nil
}

//nolint:gocritic,revive // Ref read returns commit, found, tree and error.
func (s *stepExecutor) readReconcileRef(
	ctx context.Context, validation effectValidation,
) (l0.GitOID, bool, l0.GitOID, error) {
	refName := effectTargetRefPrefix + string(validation.intent.RunID)
	refCommit, found, err := s.cfg.Broker.ReadRef(ctx, validation.binding.portalRef, refName)
	if err != nil {
		return "", false, "", err
	}
	if !found {
		return "", false, "", nil
	}
	treeOID, treeErr := s.cfg.Broker.TreeOIDOfCommit(
		ctx, validation.binding.portalRef, refCommit,
	)
	if treeErr != nil {
		return "", false, "", treeErr
	}
	return refCommit, true, treeOID, nil
}

func matchesExpectedOld(
	expectedOld l0.GitOID, format l0.GitObjectFormat, refCommit l0.GitOID, found bool,
) bool {
	if expectedOld == l0.ZeroGitOID(format) {
		return !found
	}
	return found && refCommit == expectedOld
}

func effectCommitRowPresent(progress l1.StepProgress, step int, candidateTree string) bool {
	if progress.Committed > step {
		return true
	}
	return progress.Committed == step && progress.Tree == candidateTree
}

func (s *stepExecutor) appendFactoryEventTx(
	tx l1.JournalTx, runID leaf.RunID, event schemas.FactoryEvent,
) error {
	id, err := s.cfg.NewID()
	if err != nil {
		return err
	}
	entry := l1.FactoryJournalEntry{
		Envelope: l1.JournalEnvelope{
			ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: s.cfg.Clock(),
		},
		Event: event,
	}
	return tx.AppendFactoryEvents(runID, []l1.FactoryJournalEntry{entry})
}

func (s *stepExecutor) appendRowTx(
	tx l1.JournalTx, runID leaf.RunID, action string, payload any,
) error {
	id, err := s.cfg.NewID()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.AppendInputs([]l1.JournalInput{{
		ID: id, TraceID: string(runID), Actor: handoffActor, ActionType: action,
		Payload: raw, Timestamp: s.cfg.Clock(),
	}})
}

func (s *stepExecutor) appendSecurityTx(
	tx l1.JournalTx, runID leaf.RunID, event schemas.SecurityEvent,
) error {
	input, err := l1.SecurityJournalInput(event)
	if err != nil {
		return err
	}
	id, err := s.cfg.NewID()
	if err != nil {
		return err
	}
	input.ID, input.TraceID = id, string(runID)
	input.Actor, input.Timestamp = handoffActor, s.cfg.Clock()
	input.Target = nil
	return tx.AppendInputs([]l1.JournalInput{input})
}
