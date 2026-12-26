package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	effectTargetRefPrefix      = "refs/heads/factory/"
	effectBaseCommitName       = "base_commit"
	effectCandidateTreeName    = "candidate_tree_oid"
	effectExpectedOldRefName   = "expected_old_ref"
	effectPlanDigestName       = "plan_digest"
	effectPortalGenerationName = "portal_generation"
	effectRepositoryIDName     = "repository_id"
	effectTargetRefName        = "target_ref"
	effectPreconditionCount    = 7
	effectDecisionPrefix       = "plan-approval:"
	effectCommitPayloadTree    = "tree"
	effectCleanupReasonRemove  = "remove_failed"
)

var (
	errEffectPreconditionsMismatch = errors.New("effect_preconditions_mismatch")
	// The errEffectSlotCleanup error reports an effect slot that stays after its intent was not recorded.
	errEffectSlotCleanup = errors.New("effect_slot_cleanup_failed")
)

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
	approval, reason, err := s.loadIssueApproval(ctx, directory, runID, grant)
	if err != nil {
		return EffectIntentState{}, err
	}
	if reason != "" {
		return s.parkIssueBinding(ctx, runID, grant, progress, reason)
	}
	portalRef, bound, err := s.runPortalRef(ctx, runID, grant)
	if err != nil {
		return EffectIntentState{}, err
	}
	approvedAt, parseErr := time.Parse(time.RFC3339Nano, approval.ApprovedAt)
	if parseErr != nil || !bound {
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
		portalRef.Generation, grant.RepositoryID, effectTargetRefPrefix+string(runID),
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
			err = errors.Join(err, s.cleanupEffectSlot(ctx, runID, directory, slot))
		}
		return EffectIntentState{}, err
	}
	state.Portal = portalRef
	state.Progress = withEffectIntent(progress, intent, state.Status)
	return state, nil
}

//nolint:gocyclo // Binding resolution checks every refusal branch.
func (s *stepExecutor) loadIssueApproval(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
	grant schemas.ApprovalGrant,
) (l1.PlanApprovalState, string, error) {
	run, alias, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		if _, ok := errors.AsType[*executionBindingError](err); ok {
			return l1.PlanApprovalState{}, PlanReasonApprovalBindingMissing, nil
		}
		return l1.PlanApprovalState{}, "", err
	}
	approval, found, err := s.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return l1.PlanApprovalState{}, "", err
	}
	if !found || approval.RunID != runID || approval.Outcome != planApprovalOutcome ||
		approval.RequestID != run.RequestID ||
		!approvalMatchesBinding(approval, run, grant, runID) ||
		!grantHasCoreScope(grant, run, runID) {
		return l1.PlanApprovalState{}, PlanReasonApprovalBindingMissing, nil
	}
	submission, subFound, err := s.cfg.Submissions.PortalSubmissionByTrace(ctx, string(runID))
	if err != nil {
		return l1.PlanApprovalState{}, "", err
	}
	if !subFound || submission.RequestID != string(run.RequestID) ||
		submission.Alias != alias || submission.TraceID != string(runID) {
		return l1.PlanApprovalState{}, PlanReasonApprovalBindingMissing, nil
	}
	if _, parseErr := leaf.ParseGrantID(string(grant.GrantID)); parseErr != nil {
		//nolint:nilerr // Binding refusal returns a park reason instead of an error.
		return l1.PlanApprovalState{}, PlanReasonApprovalBindingMissing, nil
	}
	return approval, "", nil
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
	slot l1.RunSlot,
) error {
	if err := directory.RemoveRunContent(context.WithoutCancel(ctx), slot); err != nil {
		s.logEffectSlotCleanupFailure(runID, slot, err)
		return errEffectSlotCleanup
	}
	return nil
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
	if effectCommitRowPresent(progress, step, candidateValue, values[effectExpectedOldRefName]) {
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
	if readErr == nil && found && refTree == validation.candidateTree &&
		!matchesExpectedOld(validation.expectedOld, validation.format, refCommit, found) {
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
	expectedMatch := readErr == nil && matchesExpectedOld(
		validation.expectedOld, validation.format, refCommit, found,
	)
	// A step with no net change has the tree of its parent, so an unmoved ref never proves a commit.
	candidateMatch := readErr == nil && found && !expectedMatch &&
		refTree == validation.candidateTree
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
		if validation.commitRowPresent(progress) {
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
		if validation.commitRowPresent(progress) {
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

//nolint:revive,gocognit,gocyclo // Validation returns parsed state, grant, park reason and error.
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
	portalRef, bound, err := s.runPortalRef(ctx, runID, binding.grant)
	if err != nil {
		return effectValidation{}, binding.grant, "", err
	}
	if !bound {
		return effectValidation{}, binding.grant, PlanReasonApprovalBindingMissing, nil
	}
	binding.portalRef = portalRef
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
	generation, known, err := s.cfg.Portals.EffectPortalGeneration(ctx, runID, intent.EffectID)
	if err != nil {
		return effectValidation{}, binding.grant, "", err
	}
	parsed, ok := validateReconcilePreconditions(intent, binding, runID, format, generation)
	if !known || !ok {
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
	format l0.GitObjectFormat, generation uint64,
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
		values[effectPortalGenerationName] != strconv.FormatUint(generation, 10) ||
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

func (v effectValidation) commitRowPresent(progress l1.StepProgress) bool {
	return effectCommitRowPresent(progress, v.step, string(v.candidateTree), string(v.expectedOld))
}

// effectCommitRowPresent reports whether the journal has the commit of the effect. A head that is still
// the expected old commit belongs to an earlier round, also when both trees are equal.
func effectCommitRowPresent(
	progress l1.StepProgress, step int, candidateTree, expectedOld string,
) bool {
	if progress.Committed > step {
		return true
	}
	return progress.Committed == step && progress.Tree == candidateTree && progress.Head != expectedOld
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
