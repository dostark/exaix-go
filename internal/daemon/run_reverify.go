package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Journal action and log record of one manual re-verify.
const (
	// EventRunTreeReverified is the journal action of one accepted manual re-verify.
	EventRunTreeReverified = "run.tree_reverified"
	// RecordRunTreeReverified is the log record of one accepted manual re-verify.
	RecordRunTreeReverified = EventRunTreeReverified

	// ReverifyReasonBranchMissing refuses a re-verify without the run factory branch.
	ReverifyReasonBranchMissing = "factory_branch_missing"
	// ReverifyReasonTreeInvalid refuses a re-verify with a malformed or missing tree hash.
	ReverifyReasonTreeInvalid = "tree_invalid"
	// ReverifyReasonTreeUnchanged refuses a re-verify whose branch tree did not change.
	ReverifyReasonTreeUnchanged = "tree_unchanged"
)

// RunReverifyResult is the answer of one accepted manual re-verify.
type RunReverifyResult struct {
	RunID            leaf.RunID     `json:"run_id"`
	RequestID        string         `json:"request_id"`
	State            leaf.RunState  `json:"state"`
	BaseSHA          string         `json:"base_sha"`
	PreviousTreeHash string         `json:"previous_tree_hash"`
	NewTreeHash      string         `json:"new_tree_hash"`
	ReverifiedBy     leaf.SubjectID `json:"reverified_by"`
	ReverifiedAt     string         `json:"reverified_at"`
}

// RunReverifyJournal is the journal contract of the manual re-verify handler.
type RunReverifyJournal interface {
	RunJournal
	l1.RunStateReader
	l1.RunTreeReverifiedReader
	l1.RunTreeReverifiedRunReader
}

// RunReverifyConfig carries the manual re-verify dependencies.
type RunReverifyConfig struct {
	Journal  RunReverifyJournal
	Runs     RunDirectoryFactory
	Portals  l1.RunPortalReader
	Progress l1.StepProgressReader
	Git      PortalGitResolver
	Notify   func(leaf.RunID)
	OwnerUID uint32
	Clock    func() time.Time
	NewID    func() (string, error)
	Logger   *slog.Logger
}

// RunReverifyHandler accepts one manual-tweak re-verify for the daemon owner.
type RunReverifyHandler struct {
	cfg RunReverifyConfig
}

// NewRunReverifyHandler requires every dependency and returns ErrInvalidStartup without one.
func NewRunReverifyHandler(cfg RunReverifyConfig) (*RunReverifyHandler, error) {
	if cfg.Journal == nil || cfg.Runs == nil || cfg.Portals == nil || cfg.Progress == nil ||
		cfg.Git == nil || cfg.Notify == nil || cfg.Clock == nil || cfg.NewID == nil || cfg.Logger == nil {
		return nil, ErrInvalidStartup
	}
	return &RunReverifyHandler{cfg: cfg}, nil
}

// Handle authorizes the owner and serves one run.reverify control request.
func (h *RunReverifyHandler) Handle(ctx context.Context, req ControlRequest) ControlResponse {
	if req.Peer.UID != h.cfg.OwnerUID {
		return reverifyResponse(nil, refusePlan(PlanReasonUnauthorized))
	}
	if req.Op != ControlOpRunReverify {
		return reverifyResponse(nil, refusePlan(PlanReasonBadRequest))
	}
	runID, runErr := leaf.ParseRunID(string(req.RunID))
	requestID, requestErr := leaf.ParseRequestID(req.RequestID)
	if runErr != nil || requestErr != nil {
		return reverifyResponse(nil, refusePlan(PlanReasonBadRequest))
	}
	result, err := h.reverify(ctx, runID, string(requestID))
	return reverifyResponse(result, err)
}

func reverifyResponse(result *RunReverifyResult, err error) ControlResponse {
	if err == nil {
		return ControlResponse{Version: ControlProtocolVersion, OK: true, Reverify: result}
	}
	reason := PlanReasonStoreError
	if refusal, ok := errors.AsType[*planRefusalError](err); ok {
		reason = refusal.reason
	}
	return ControlResponse{Version: ControlProtocolVersion, Reason: reason}
}

func (h *RunReverifyHandler) reverify(
	ctx context.Context, runID leaf.RunID, requestID string,
) (*RunReverifyResult, error) {
	if result, found, err := h.reverifyReplay(ctx, runID, requestID); found || err != nil {
		return result, err
	}
	run, rawRun, err := h.readReverifyRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	format, newTree, err := h.reverifyBranchTree(ctx, runID, run)
	if err != nil {
		return nil, err
	}
	progressTree, previousOID, err := h.reverifyPreviousTree(ctx, runID, format)
	if err != nil {
		return nil, err
	}
	if previousOID == newTree {
		return nil, refusePlan(ReverifyReasonTreeUnchanged)
	}
	if stateErr := h.requireAwaitingIntegration(ctx, runID); stateErr != nil {
		return nil, stateErr
	}
	now := h.cfg.Clock().UTC()
	state := h.reverifyState(run, requestID, previousOID, newTree, now)
	encoded, err := json.Marshal(state)
	if err == nil {
		_, err = l1.DecodeRunTreeReverifiedState(encoded, schemas.DefaultLimits())
	}
	if err != nil {
		return nil, refusePlan(ReverifyReasonTreeInvalid)
	}
	stored, replayed, err := h.commitReverify(ctx, reverifyCommit{
		runID: runID, requestID: requestID, runDigest: PlanReplyDigest(rawRun),
		payload: encoded, now: now, format: format, progressTree: progressTree,
	})
	if err != nil {
		return nil, err
	}
	if replayed {
		current, stateErr := h.currentState(ctx, runID)
		if stateErr != nil {
			return nil, stateErr
		}
		return reverifyResultFromState(stored, current), nil
	}
	h.cfg.Logger.Info(RecordRunTreeReverified,
		fieldRunID, string(runID), fieldRequestID, requestID,
		"previous_tree_hash", state.PreviousTreeHash, "new_tree_hash", state.NewTreeHash,
		"reverified_by", string(state.ReverifiedBy))
	h.cfg.Notify(runID)
	return reverifyResultFromState(state, leaf.RunStateVerifying), nil
}

func (h *RunReverifyHandler) reverifyReplay(
	ctx context.Context, runID leaf.RunID, requestID string,
) (*RunReverifyResult, bool, error) {
	stored, found, err := h.cfg.Journal.RunTreeReverifiedByRequestID(ctx, requestID)
	if err != nil {
		return nil, false, err
	}
	if !found {
		return nil, false, nil
	}
	if stored.RunID != runID {
		return nil, true, refusePlan(PlanReasonStateConflict)
	}
	current, stateErr := h.currentState(ctx, runID)
	if stateErr != nil {
		return nil, true, stateErr
	}
	return reverifyResultFromState(stored, current), true, nil
}

func (h *RunReverifyHandler) readReverifyRun(
	ctx context.Context, runID leaf.RunID,
) (schemas.Run, []byte, error) {
	directory, err := h.cfg.Runs(runID)
	if err != nil {
		return schemas.Run{}, nil, err
	}
	rawRun, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return schemas.Run{}, nil, slotReverifyRefusal(err)
	}
	run, err := schemas.DecodeRun(rawRun, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return schemas.Run{}, nil, refusePlan(PlanReasonApprovalBindingMissing)
	}
	events, err := h.cfg.Journal.RunEvents(ctx, runID)
	if err != nil {
		return schemas.Run{}, nil, err
	}
	if !verifyRunDefinitionDigest(events, runID, rawRun) {
		return schemas.Run{}, nil, refusePlan(PlanReasonApprovalBindingMissing)
	}
	return run, rawRun, nil
}

func (h *RunReverifyHandler) reverifyBranchTree(
	ctx context.Context, runID leaf.RunID, run schemas.Run,
) (l0.GitObjectFormat, l0.GitOID, error) {
	alias, ok := l0.RepositoryAlias(run.Repository.ID)
	if !ok {
		return "", "", refusePlan(PlanReasonUnsupportedRepository)
	}
	binding, found, err := h.cfg.Portals.RunPortalBinding(ctx, runID)
	if err != nil {
		return "", "", err
	}
	if !found || binding.Alias != alias || binding.RepositoryID != run.Repository.ID {
		return "", "", refusePlan(PlanReasonApprovalBindingMissing)
	}
	ref := broker.PortalRef{
		Alias: binding.Alias, Generation: binding.Generation, RepositoryID: binding.RepositoryID,
	}
	git, err := h.cfg.Git.Git(ref)
	if err != nil || git == nil {
		return "", "", refusePlan(PlanReasonApprovalBindingMissing)
	}
	format, err := git.ObjectFormat(ctx, ref)
	if err != nil {
		return "", "", refusePlan(PlanReasonApprovalBindingMissing)
	}
	head, found, err := git.ReadRef(ctx, ref, effectTargetRefPrefix+string(runID))
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", refusePlan(ReverifyReasonBranchMissing)
	}
	if oidErr := validateReverifyCommitOID(format, head); oidErr != nil {
		return "", "", oidErr
	}
	newTree, err := git.TreeOIDOfCommit(ctx, ref, head)
	if err != nil {
		return "", "", refusePlan(ReverifyReasonTreeInvalid)
	}
	if oidErr := validateReverifyCommitOID(format, newTree); oidErr != nil {
		return "", "", oidErr
	}
	return format, newTree, nil
}

func validateReverifyCommitOID(format l0.GitObjectFormat, oid l0.GitOID) error {
	if oid == l0.ZeroGitOID(format) {
		return refusePlan(ReverifyReasonTreeInvalid)
	}
	if _, err := l0.ParseGitOID(format, string(oid)); err != nil {
		return refusePlan(ReverifyReasonTreeInvalid)
	}
	return nil
}

func (h *RunReverifyHandler) reverifyPreviousTree(
	ctx context.Context, runID leaf.RunID, format l0.GitObjectFormat,
) (string, l0.GitOID, error) {
	progress, err := h.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return "", "", err
	}
	history, err := h.cfg.Journal.RunTreeReverifiedHistoryByRun(ctx, runID)
	if err != nil {
		return "", "", err
	}
	bound, ok := verifiedTreeBound(progress.Tree, history, format)
	if !ok {
		return "", "", refusePlan(ReverifyReasonTreeInvalid)
	}
	return progress.Tree, bound, nil
}

// verifiedTreeBound validates the committed re-verify chain from the git tree progress and returns the current
// bound verified tree. Each row must name the previous bound tree as its PreviousTreeHash.
func verifiedTreeBound(
	progressTree string, history []l1.RunTreeReverifiedState, format l0.GitObjectFormat,
) (l0.GitOID, bool) {
	if progressTree == "" {
		return "", false
	}
	bound, err := l0.ParseGitOID(format, progressTree)
	if err != nil || bound == l0.ZeroGitOID(format) {
		return "", false
	}
	for _, row := range history {
		previous, parseErr := l0.ParseGitOID(format, row.PreviousTreeHash)
		if parseErr != nil || previous == l0.ZeroGitOID(format) || previous != bound {
			return "", false
		}
		next, parseErr := l0.ParseGitOID(format, row.NewTreeHash)
		if parseErr != nil || next == l0.ZeroGitOID(format) || next == previous {
			return "", false
		}
		bound = next
	}
	return bound, true
}

func (h *RunReverifyHandler) reverifyState(
	run schemas.Run, requestID string, previous, newTree l0.GitOID, now time.Time,
) l1.RunTreeReverifiedState {
	return l1.RunTreeReverifiedState{
		RunID: run.RunID, RequestID: requestID, BaseSHA: run.Repository.BaseSHA,
		PreviousTreeHash: string(previous), NewTreeHash: string(newTree),
		ReverifiedBy: leaf.SubjectID(planApproverPrefix + strconv.FormatUint(uint64(h.cfg.OwnerUID), 10)),
		ReverifiedAt: now.Format(PlanApprovalTimestampLayout),
	}
}

func readRevisionSlot(ctx context.Context, directory *l1.RunDirectory, kind, item string) ([]byte, error) {
	slot, err := l1.NewRunSlot(kind, item)
	if err != nil {
		return nil, err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return nil, err
	}
	return raw, nil
}

func slotReverifyRefusal(err error) error {
	var runErr *l1.RunDirectoryError
	if errors.As(err, &runErr) && (runErr.Category == l1.RunErrorMissing ||
		runErr.Category == l1.RunErrorCorrupt) {
		return refusePlan(PlanReasonApprovalBindingMissing)
	}
	return err
}

func (h *RunReverifyHandler) requireAwaitingIntegration(ctx context.Context, runID leaf.RunID) error {
	state, err := h.currentState(ctx, runID)
	if err != nil {
		return err
	}
	if state != leaf.RunStateAwaitingIntegrationApproval {
		return refusePlan(PlanReasonStateConflict)
	}
	return nil
}

func (h *RunReverifyHandler) currentState(ctx context.Context, runID leaf.RunID) (leaf.RunState, error) {
	var events []schemas.FactoryEvent
	_, err := h.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = found
		return nil
	})
	if err != nil {
		return "", err
	}
	return l0.FoldRunState(runID, events)
}

type reverifyReplayTx interface {
	RunTreeReverifiedByRequestID(requestID string) (l1.RunTreeReverifiedState, bool, error)
}

type reverifyHistoryTx interface {
	RunTreeReverifiedHistoryByRun(runID leaf.RunID) ([]l1.RunTreeReverifiedState, error)
}

type reverifyCommit struct {
	runID        leaf.RunID
	requestID    string
	runDigest    leaf.Digest
	payload      []byte
	now          time.Time
	format       l0.GitObjectFormat
	progressTree string
}

func (h *RunReverifyHandler) commitReverify(
	ctx context.Context, in reverifyCommit,
) (l1.RunTreeReverifiedState, bool, error) {
	var stored l1.RunTreeReverifiedState
	replayed := false
	_, err := h.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		reader, ok := tx.(reverifyReplayTx)
		if !ok {
			return refusePlan(PlanReasonStoreError)
		}
		existing, found, readErr := reader.RunTreeReverifiedByRequestID(in.requestID)
		if readErr != nil {
			return readErr
		}
		if found {
			if existing.RunID != in.runID {
				return refusePlan(PlanReasonStateConflict)
			}
			stored, replayed = existing, true
			return nil
		}
		decoded, appendErr := h.appendReverifyTx(tx, in)
		if appendErr != nil {
			return appendErr
		}
		stored = decoded
		return nil
	})
	return stored, replayed, err
}

func (h *RunReverifyHandler) appendReverifyTx(
	tx l1.JournalTx, in reverifyCommit,
) (l1.RunTreeReverifiedState, error) {
	decoded, decodeErr := l1.DecodeRunTreeReverifiedState(in.payload, schemas.DefaultLimits())
	if decodeErr != nil {
		return l1.RunTreeReverifiedState{}, refusePlan(ReverifyReasonTreeInvalid)
	}
	if err := verifyHistoryLinkTx(tx, in.runID, decoded, in.format, in.progressTree); err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	events, err := tx.RunEvents(in.runID)
	if err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	state, err := l0.FoldRunState(in.runID, events)
	if err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	if state != leaf.RunStateAwaitingIntegrationApproval {
		return l1.RunTreeReverifiedState{}, refusePlan(PlanReasonStateConflict)
	}
	event, err := l0.TransitionRunState(in.runID, in.runDigest, events, leaf.RunStateVerifying)
	if err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	eventID, err := h.cfg.NewID()
	if err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	rowID, err := h.cfg.NewID()
	if err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	entry := l1.FactoryJournalEntry{
		Envelope: l1.JournalEnvelope{
			ID: eventID, TraceID: string(in.runID), Actor: handoffActor, Timestamp: in.now,
		},
		Event: event,
	}
	if err := tx.AppendFactoryEvents(in.runID, []l1.FactoryJournalEntry{entry}); err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	if err := tx.AppendInputs([]l1.JournalInput{{
		ID: rowID, TraceID: string(in.runID), Actor: daemonActor, ActionType: EventRunTreeReverified,
		Payload: in.payload, Timestamp: in.now,
	}}); err != nil {
		return l1.RunTreeReverifiedState{}, err
	}
	return decoded, nil
}

func verifyHistoryLinkTx(
	tx l1.JournalTx, runID leaf.RunID, state l1.RunTreeReverifiedState,
	format l0.GitObjectFormat, progressTree string,
) error {
	reader, ok := tx.(reverifyHistoryTx)
	if !ok {
		return refusePlan(PlanReasonStoreError)
	}
	history, err := reader.RunTreeReverifiedHistoryByRun(runID)
	if err != nil {
		return err
	}
	bound, valid := verifiedTreeBound(progressTree, history, format)
	if !valid || string(bound) != state.PreviousTreeHash {
		return refusePlan(ReverifyReasonTreeInvalid)
	}
	return nil
}

func reverifyResultFromState(state l1.RunTreeReverifiedState, runState leaf.RunState) *RunReverifyResult {
	return &RunReverifyResult{
		RunID: state.RunID, RequestID: state.RequestID, State: runState,
		BaseSHA: state.BaseSHA, PreviousTreeHash: state.PreviousTreeHash,
		NewTreeHash: state.NewTreeHash, ReverifiedBy: state.ReverifiedBy,
		ReverifiedAt: state.ReverifiedAt,
	}
}
