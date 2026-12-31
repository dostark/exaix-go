package daemon

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Step scheduler journal actions and structured log records.
const (
	// EventExecutionSchedulerResume records one run resumed from durable progress.
	EventExecutionSchedulerResume = "execution.scheduler.resume"
	// RecordExecutionSchedulerResume is the info log record of one resumed run.
	RecordExecutionSchedulerResume = "execution.scheduler.resume"
	// RecordExecutionSchedulerDrainTimeout is the error log record of a scheduler drain timeout.
	RecordExecutionSchedulerDrainTimeout = "execution.scheduler.drain_timeout"
	// RecordExecutionStepCommitFailed is the warn log record of a refused accepted-step commit.
	RecordExecutionStepCommitFailed = "execution.step.commit_failed"
	// RecordExecutionParkFailed is the warn log record of a park that was not written.
	RecordExecutionParkFailed = "execution.park_failed"
	// EventStepHandoverDeferred records a needs_handover step outcome left for the Phase 270 handover producer.
	EventStepHandoverDeferred = "execution.step.handover_deferred"
	// RecordStepHandoverDeferred is the log record of a needs_handover step outcome.
	RecordStepHandoverDeferred = EventStepHandoverDeferred
	fieldOutcomeStatus         = "status"
	toolchainLogMaxBytes       = 64

	parkReasonVerificationUnported    = "verification_unported"
	resumeReasonStaleAttemptReclaimed = "stale_attempt_reclaimed"
	resumeReasonExecutingRun          = "executing_run"
	resumeReasonReclaimFailed         = "reclaim_failed"
	actionAttemptFinished             = EventAttemptFinished
	actionAttemptQuarantined          = EventAttemptQuarantined
	fieldOperation                    = "operation"
	fieldTimeoutMS                    = "timeout_ms"
	fieldStep                         = "step"
)

// The errEmptyCommitOutcome error reports a commit call that gave no commit, no park and no error.
var errEmptyCommitOutcome = errors.New("commit_outcome_empty")

type executionSchedulerResumePayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Reason string     `json:"reason"`
}

// AttemptReclaimer removes a stale worker container left by an interrupted attempt.
type AttemptReclaimer interface {
	ReclaimAttempt(ctx context.Context, attemptID string) error
}

// StepSchedulerConfig carries the serial scheduler dependencies.
type StepSchedulerConfig struct {
	ExecutionRuntime
	Parks    *ParkWriter
	State    l1.RunStateScanner
	Progress l1.StepProgressReader
	Handoff  *ExecutionHandoff
	Executor StepExecutor
	Runtime  AttemptReclaimer
	Portals  l1.RunPortalReader
	// ActivePortals and Git serve only the binding check before a run uses Git.
	ActivePortals ActivePortalReader
	Git           PortalGitResolver
	// Finalization runs Pass-1 base-test validation and the local CAS merge after the last step.
	Config         func() PlanningConfigSnapshot
	Broker         FinalizationBroker
	ValidatorTrees ValidationTreeFactory
	CommandRunner  CommandRunner
	Receipts       EffectReceiptReader
	Revisions      l1.PlanRevisionReader
	// Recovery resumes planning and renders derived plan views during startup recovery.
	Recovery PlanningRecovery
	// Reverified supplies the newest manual re-verify tree for a Verifying run.
	Reverified l1.RunTreeReverifiedRunReader
	// Dependencies parks a needs_dependency step outcome through the approval gate.
	Dependencies *DependencyGate
}

// StepScheduler runs one execute-step attempt at a time and recovers durable runs.
type StepScheduler struct {
	cfg StepSchedulerConfig

	mu              sync.Mutex
	pending         map[leaf.RunID]struct{}
	repairs         map[leaf.RunID]struct{}
	waiting         map[leaf.RunID]string // the portal alias that each run waits for
	ready           chan struct{}
	readyOnce       *sync.Once
	reconciling     bool
	reconcileFailed bool
	wake            chan struct{}
	stop            chan struct{}
	stopOnce        sync.Once
	started         bool
	stopping        bool
	cancel          context.CancelFunc
	done            chan struct{}
}

// NewStepScheduler validates the scheduler dependencies and requires a park writer.
func NewStepScheduler(cfg StepSchedulerConfig) (*StepScheduler, error) {
	if cfg.Parks == nil || !cfg.valid(false) || cfg.State == nil || cfg.Progress == nil ||
		cfg.Handoff == nil || cfg.Executor == nil ||
		cfg.Portals == nil || cfg.ActivePortals == nil || cfg.Git == nil || cfg.Revisions == nil {
		return nil, ErrInvalidStartup
	}
	cfg.ExecutionRuntime = cfg.withDefaultLogger()
	return &StepScheduler{
		cfg: cfg, pending: map[leaf.RunID]struct{}{}, repairs: map[leaf.RunID]struct{}{},
		waiting: map[leaf.RunID]string{},
		ready:   make(chan struct{}), readyOnce: &sync.Once{}, reconciling: true,
		wake: make(chan struct{}, 1), stop: make(chan struct{}),
	}, nil
}

// Start launches the single serial worker at most once.
func (s *StepScheduler) Start(ctx context.Context) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.started {
		s.mu.Unlock()
		return
	}
	workerCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.started = true
	s.done = make(chan struct{})
	done := s.done
	s.mu.Unlock()
	go func() {
		defer close(done)
		s.loop(workerCtx)
	}()
}

func (s *StepScheduler) loop(ctx context.Context) {
	for {
		if !s.waitForWork(ctx) || !s.waitReady(ctx) {
			return
		}
		runID, ok := s.popPending()
		if !ok {
			continue
		}
		s.runStep(ctx, runID)
	}
}

func (s *StepScheduler) waitForWork(ctx context.Context) bool {
	if s.hasPending() {
		return true
	}
	select {
	case <-s.wake:
		return true
	case <-ctx.Done():
		return false
	case <-s.stop:
		return false
	}
}

func (s *StepScheduler) hasPending() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.pending) > 0
}

func (s *StepScheduler) waitReady(ctx context.Context) bool {
	for {
		s.mu.Lock()
		reconciling := s.reconciling
		failed := s.reconcileFailed
		ready := s.ready
		s.mu.Unlock()
		if failed {
			return false
		}
		if !reconciling {
			return true
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return false
		case <-s.stop:
			return false
		}
	}
}

// Reconcile synchronously recovers durable runs, then queues resumable runs behind the ready barrier.
func (s *StepScheduler) Reconcile(ctx context.Context) error {
	if s == nil {
		return nil
	}
	ready, once := s.installReady()
	failed := true
	defer func() { s.releaseReady(ready, once, failed) }()
	if err := s.reconcileAll(ctx); err != nil {
		return err
	}
	failed = false
	return nil
}

func (s *StepScheduler) reconcileAll(ctx context.Context) error {
	if err := s.cfg.Handoff.ReconcileApproved(ctx); err != nil {
		return err
	}
	runs, err := s.cfg.State.NonTerminalRuns(ctx)
	if err != nil {
		return err
	}
	ordered := slices.Clone(runs)
	slices.Sort(ordered)
	ordered = slices.Compact(ordered)
	for _, runID := range ordered {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.reconcileRunState(ctx, runID); err != nil {
			return err
		}
	}
	return nil
}

func (s *StepScheduler) installReady() (chan struct{}, *sync.Once) {
	s.mu.Lock()
	previousReady := s.ready
	previousOnce := s.readyOnce
	s.ready = make(chan struct{})
	s.readyOnce = &sync.Once{}
	s.reconciling = true
	s.reconcileFailed = false
	ready, once := s.ready, s.readyOnce
	s.mu.Unlock()
	if previousOnce != nil {
		previousOnce.Do(func() { close(previousReady) })
	}
	return ready, once
}

func (s *StepScheduler) releaseReady(ready chan struct{}, once *sync.Once, failed bool) {
	s.mu.Lock()
	if s.ready == ready {
		s.reconciling = false
		s.reconcileFailed = failed
		if failed {
			clear(s.pending)
			clear(s.waiting)
		}
	}
	s.mu.Unlock()
	once.Do(func() { close(ready) })
	if !failed {
		s.signalWake()
	}
}

// reconcileRun recovers one run. A damaged slot or plan parks only this run.
func (s *StepScheduler) reconcileRun(ctx context.Context, runID leaf.RunID) error {
	grant, valid, err := s.readGrant(ctx, runID)
	switch {
	case err != nil:
	case !valid:
		err = s.parkUnbound(ctx, runID, schemas.ApprovalGrant{})
	default:
		err = s.recoverRun(ctx, runID, grant)
	}
	if !runDamaged(err) {
		return err
	}
	if _, parked := errors.AsType[*parkWriteError](err); !parked {
		err = s.parkUnbound(ctx, runID, grant)
	}
	if runDamaged(err) {
		// The damage also prevents the park. The run stays executing and the next start tries again.
		s.logParkFailed(runID, err)
		s.removePending(runID)
		return nil
	}
	return err
}

// runDamaged reports a slot or plan of one run that cannot be used. A failed read is not damage.
func runDamaged(err error) bool {
	if _, ok := errors.AsType[*executionBindingError](err); ok {
		return true
	}
	return slotListRefusal(err)
}

func (s *StepScheduler) recoverRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) error {
	progress, state, err := s.progressAndState(ctx, runID)
	if err != nil {
		return s.reconcileError(ctx, runID, grant, err)
	}
	handled, err := s.handleHeldOrQuarantined(ctx, runID, grant, progress, state)
	if err != nil || handled {
		return err
	}
	if state != leaf.RunStateExecuting {
		s.removePending(runID)
		return nil
	}
	reason, err := s.reclaimStaleAttempt(ctx, runID, progress, grant)
	if err != nil {
		return err
	}
	progress, ready, err := s.openRecoveredRun(ctx, runID, grant, progress)
	if err != nil || !ready {
		return err
	}
	if err := s.recordResume(
		ctx, runID, progress.PendingStep, progress.PendingRound, reason,
	); err != nil {
		return err
	}
	s.addPending(runID)
	return nil
}

// openRecoveredRun opens the portal of a recovered run and settles its pending effect. It returns false when
// the run waits or is parked. Only a plan without an effect can be complete before the portal is open.
func (s *StepScheduler) openRecoveredRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (l1.StepProgress, bool, error) {
	hasEffect := progress.EffectIntent != nil
	if !hasEffect {
		if done, err := s.parkIfPlanDone(ctx, runID, grant, progress); err != nil || done {
			s.removePending(runID)
			return progress, false, err
		}
	}
	if gate, err := s.openPortal(ctx, runID, grant, progress); err != nil || gate == portalClosed || !hasEffect {
		return progress, err == nil && gate != portalClosed, err
	}
	outcome, err := s.cfg.Executor.ReconcilePendingEffect(ctx, runID)
	if err != nil {
		return progress, false, s.reconcileError(ctx, runID, grant, err)
	}
	if outcome.Parked {
		s.removePending(runID)
		return progress, false, nil
	}
	done, err := s.parkIfPlanDone(ctx, runID, grant, outcome.Progress)
	if err != nil || done {
		s.removePending(runID)
	}
	return outcome.Progress, err == nil && !done, err
}

func (s *StepScheduler) progressAndState(
	ctx context.Context, runID leaf.RunID,
) (l1.StepProgress, leaf.RunState, error) {
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return l1.StepProgress{}, "", err
	}
	state, err := s.foldRunState(ctx, runID)
	if err != nil {
		return l1.StepProgress{}, "", err
	}
	return progress, state, nil
}

func (s *StepScheduler) handleHeldOrQuarantined(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, state leaf.RunState,
) (bool, error) {
	heldSlots, err := s.listHeldChangeSlots(ctx, runID)
	if err != nil {
		return false, err
	}
	reason, missingDescriptor, held := heldOrQuarantinedReason(progress, heldSlots)
	if !held {
		return false, nil
	}
	if state == leaf.RunStateExecuting {
		if missingDescriptor {
			s.cfg.Logger.Warn(RecordExecutionHeldChangeFailed,
				fieldRunID, string(runID), fieldStep, progress.HeldAttemptStep,
				fieldAttemptID, progress.HeldAttemptID, fieldReason, heldChangeReasonMissing)
		}
		if parkErr := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil); parkErr != nil {
			return false, parkErr
		}
	}
	s.removePending(runID)
	return true, nil
}

func heldOrQuarantinedReason(
	progress l1.StepProgress, heldSlots []l1.RunSlot,
) (reason string, missingDescriptor, held bool) {
	switch {
	case progress.HeldAttemptID != "":
		reason = progress.HeldAttemptReason
		if reason == "" {
			reason = parkReasonOutOfScopeChange
		}
		return reason, !hasHeldSlot(heldSlots, progress.HeldAttemptID), true
	case progress.TerminalAttemptAction == actionAttemptFinished &&
		hasHeldSlot(heldSlots, progress.TerminalAttemptID):
		return parkReasonOutOfScopeChange, false, true
	case progress.TerminalAttemptAction == actionAttemptQuarantined:
		reason = progress.TerminalAttemptReason
		if reason == "" {
			reason = AttemptReasonAttemptFailed
		}
		return reason, false, true
	default:
		return "", false, false
	}
}

func (s *StepScheduler) listHeldChangeSlots(ctx context.Context, runID leaf.RunID) ([]l1.RunSlot, error) {
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return nil, err
	}
	slots, err := directory.ListRunContent(ctx, l1.RunSlotHeldChange)
	if err != nil {
		if slotListRefusal(err) {
			return nil, nil
		}
		return nil, err
	}
	return slots, nil
}

func hasHeldSlot(slots []l1.RunSlot, attemptID string) bool {
	if attemptID == "" {
		return false
	}
	for _, slot := range slots {
		if slot.Item == attemptID {
			return true
		}
	}
	return false
}

func (s *StepScheduler) reclaimStaleAttempt(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress,
	grant schemas.ApprovalGrant,
) (string, error) {
	if progress.AttemptID == "" {
		return resumeReasonExecutingRun, nil
	}
	if s.cfg.Runtime == nil {
		return "", ErrInvalidStartup
	}
	if err := s.cfg.Runtime.ReclaimAttempt(ctx, progress.AttemptID); err != nil {
		s.cfg.Logger.Warn(RecordExecutionSchedulerResume,
			fieldRunID, string(runID), fieldStep, progress.PendingStep,
			fieldReason, resumeReasonReclaimFailed)
		parkErr := s.cfg.Parks.ParkStepRun(
			ctx, runID, parkReasonEffectReconciliation, grant, nil,
		)
		s.removePending(runID)
		if parkErr != nil && !runDamaged(parkErr) {
			return "", parkErr
		}
		return "", err // a container that remains stops the start, also when the run is damaged
	}
	return resumeReasonStaleAttemptReclaimed, nil
}

func (s *StepScheduler) readGrant(
	ctx context.Context, runID leaf.RunID,
) (schemas.ApprovalGrant, bool, error) {
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return schemas.ApprovalGrant{}, false, err
	}
	slots, err := directory.ListRunContent(ctx, l1.RunSlotGrant)
	if err != nil {
		if slotListRefusal(err) {
			return schemas.ApprovalGrant{}, false, nil
		}
		return schemas.ApprovalGrant{}, false, err
	}
	if len(slots) != 1 {
		return schemas.ApprovalGrant{}, false, nil
	}
	raw, err := directory.ReadRunContent(ctx, slots[0])
	if err != nil {
		if slotListRefusal(err) {
			return schemas.ApprovalGrant{}, false, nil
		}
		return schemas.ApprovalGrant{}, false, err
	}
	grant, valid := decodeSchedulerGrant(raw)
	return grant, valid, nil
}

func decodeSchedulerGrant(raw []byte) (schemas.ApprovalGrant, bool) {
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.ApprovalGrant{}, false
	}
	if grant.PlanDigest == "" || grant.ValidationDigest == "" || grant.RepositoryID == "" ||
		grant.PortalGeneration == 0 || grant.BaseRevision == "" || grant.PolicyRevision == "" ||
		grant.ContentDigest != grant.PlanDigest {
		return schemas.ApprovalGrant{}, false
	}
	return grant, true
}

func slotListRefusal(err error) bool {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok {
		return false
	}
	switch runErr.Category {
	case l1.RunErrorMissing, l1.RunErrorCorrupt, l1.RunErrorInvalidSlot:
		return true
	default:
		return false
	}
}

func (s *StepScheduler) foldRunState(ctx context.Context, runID leaf.RunID) (leaf.RunState, error) {
	events, err := s.cfg.State.RunEvents(ctx, runID)
	if err != nil {
		return "", err
	}
	return l0.FoldRunState(runID, events)
}

func (s *StepScheduler) recordResume(
	ctx context.Context, runID leaf.RunID, step, round int, reason string,
) error {
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventExecutionSchedulerResume, executionSchedulerResumePayload{
			RunID: runID, Step: step, Round: round, Reason: reason,
		}); err != nil {
		return err
	}
	s.cfg.Logger.Info(RecordExecutionSchedulerResume,
		fieldRunID, string(runID), fieldStep, step, fieldReason, reason)
	return nil
}

type stepSelection struct {
	step   int
	round  int
	repair bool
}

func (s *StepScheduler) runStep(ctx context.Context, runID leaf.RunID) {
	if state, stateErr := s.foldRunState(ctx, runID); stateErr == nil &&
		state == leaf.RunStateVerifying {
		if verifyErr := s.recoverVerifying(ctx, runID); verifyErr != nil {
			s.logParkFailed(runID, verifyErr)
		}
		s.removePending(runID)
		return
	}
	grant, valid, err := s.readGrant(ctx, runID)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		return
	}
	if !valid {
		s.parkRun(ctx, runID, grant, PlanReasonApprovalBindingMissing)
		return
	}
	progress, ok := s.prepareStep(ctx, runID, grant)
	if !ok {
		return
	}
	selection, ok := s.selectStepExecution(runID, progress)
	if !ok {
		s.failRun(ctx, runID, grant, l1.ErrStepNotPending)
		return
	}
	outcome, err := s.cfg.Executor.ExecuteStep(ctx, runID, selection.step, grant)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		return
	}
	s.finishSelectedStep(ctx, runID, grant, selection, progress, outcome)
}

// prepareStep reads the progress of a run that can execute, opens its portal and settles its pending
// effect. It returns false when the run is not executing, waits, is parked now or failed.
func (s *StepScheduler) prepareStep(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) (l1.StepProgress, bool) {
	progress, state, err := s.progressAndState(ctx, runID)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		return l1.StepProgress{}, false
	}
	handled, err := s.handleHeldOrQuarantined(ctx, runID, grant, progress, state)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		return l1.StepProgress{}, false
	}
	if handled || state != leaf.RunStateExecuting {
		s.removePending(runID)
		return l1.StepProgress{}, false
	}
	return s.openStep(ctx, runID, grant, progress)
}

// openStep settles a pending effect, parks a complete plan and opens the portal of the next step. It writes
// the resume row of a run that took its generation now.
func (s *StepScheduler) openStep(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (l1.StepProgress, bool) {
	var gate portalGate
	if progress.EffectIntent != nil {
		var settled bool
		if progress, gate, settled = s.settleEffect(ctx, runID, grant); !settled {
			return l1.StepProgress{}, false
		}
	}
	done, err := s.parkIfPlanDone(ctx, runID, grant, progress)
	if err == nil && done {
		s.removePending(runID)
		return l1.StepProgress{}, false
	}
	if err == nil && gate == portalClosed {
		gate, err = s.openPortal(ctx, runID, grant, progress)
	}
	if err == nil && gate == portalRebound {
		err = s.recordResume(ctx, runID, progress.PendingStep, progress.PendingRound, resumeReason(progress))
	}
	if err != nil {
		s.failRun(ctx, runID, grant, err)
	}
	return progress, err == nil && gate != portalClosed
}

func resumeReason(progress l1.StepProgress) string {
	if progress.AttemptID != "" {
		return resumeReasonStaleAttemptReclaimed
	}
	return resumeReasonExecutingRun
}

// failRun parks a run after an execution error. It settles a pending Git effect first, so that a run
// whose ref already moved never parks as a plain failure. A cancelled run stays executing for startup.
func (s *StepScheduler) failRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, err error,
) {
	if progress, _, ok := s.settleEffect(ctx, runID, grant); ok {
		s.parkFailure(ctx, runID, grant, err, executionFailureReason(progress, err))
	}
}

// settleEffect reads the progress and reconciles its effect once. It returns false when the run waits,
// is parked, cancelled or cannot be settled. Unreadable progress can hide a moved ref. The gate stays
// closed when no effect needed the portal.
func (s *StepScheduler) settleEffect(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) (l1.StepProgress, portalGate, bool) {
	gate := portalClosed
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err == nil && progress.EffectIntent != nil {
		if gate, err = s.openPortal(ctx, runID, grant, progress); err == nil && gate == portalClosed {
			return l1.StepProgress{}, portalClosed, false
		}
	}
	if err == nil && progress.EffectIntent != nil {
		var outcome ReconcileOutcome
		outcome, err = s.cfg.Executor.ReconcilePendingEffect(ctx, runID)
		if err == nil && outcome.Parked {
			s.removePending(runID)
			return l1.StepProgress{}, portalClosed, false
		}
		progress = outcome.Progress
	}
	if err != nil {
		s.parkFailure(ctx, runID, grant, err, parkReasonEffectReconciliation)
		return l1.StepProgress{}, portalClosed, false
	}
	return progress, gate, true
}

// parkFailure parks once with a bounded reason. A failed park is logged and never replaced by another
// park, so the run stays executing and startup recovers it.
func (s *StepScheduler) parkFailure(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, err error, reason string,
) {
	if ctx.Err() != nil {
		s.removePending(runID)
		return
	}
	if _, ok := errors.AsType[*parkWriteError](err); ok {
		s.logParkFailed(runID, err)
		s.removePending(runID)
		return
	}
	if _, ok := errors.AsType[*waitRecordError](err); ok {
		s.cfg.Logger.Error(RecordExecutionPortalWaiting,
			fieldRunID, string(runID), fieldReason, string(StopReasonJournalFailed))
		return
	}
	s.parkRun(ctx, runID, grant, reason)
}

func (s *StepScheduler) parkRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, reason string,
) {
	if err := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil); err != nil {
		s.logParkFailed(runID, err)
	}
	s.removePending(runID)
}

func (s *StepScheduler) logParkFailed(runID leaf.RunID, err error) {
	s.cfg.Logger.Warn(RecordExecutionParkFailed,
		fieldRunID, string(runID), fieldReason, parkFailureReason(err))
}

// executionFailureReason maps an execution error to a bounded park reason. It never returns raw error text.
func executionFailureReason(progress l1.StepProgress, err error) string {
	if reason, _, held := heldOrQuarantinedReason(progress, nil); held {
		return reason
	}
	if refusal, ok := errors.AsType[*attemptPrepareError](err); ok {
		return refusal.reason
	}
	switch {
	case errors.Is(err, ErrExecutionConfig):
		return ErrExecutionConfig.Error()
	case errors.Is(err, l0.ErrEffectSlotInvalid), errors.Is(err, errEffectSlotCleanup):
		return parkReasonEffectReconciliation
	default:
		return AttemptReasonAttemptFailed
	}
}

func (s *StepScheduler) selectStepExecution(
	runID leaf.RunID, progress l1.StepProgress,
) (stepSelection, bool) {
	if progress.AttemptID != "" {
		next, err := l1.NextRound(progress, progress.AttemptStep)
		if err != nil || next != progress.AttemptRound {
			return stepSelection{}, false
		}
		return stepSelection{step: progress.AttemptStep, round: progress.AttemptRound}, true
	}
	if s.hasRepairMark(runID) && progress.Committed > 0 {
		next, err := l1.NextRound(progress, progress.Committed)
		if err == nil {
			return stepSelection{step: progress.Committed, round: next, repair: true}, true
		}
		s.clearRepair(runID)
	}
	if progress.PendingStep < 1 || progress.PendingRound < 1 {
		return stepSelection{}, false
	}
	next, err := l1.NextRound(progress, progress.PendingStep)
	if err != nil || next != progress.PendingRound {
		return stepSelection{}, false
	}
	return stepSelection{step: progress.PendingStep, round: progress.PendingRound}, true
}

func (s *StepScheduler) finishSelectedStep(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	selection stepSelection, before l1.StepProgress, outcome StepOutcome,
) {
	if selection.repair && s.startedAttemptChanged(ctx, runID, before) {
		s.clearRepair(runID)
	}
	if s.handleStepOutcome(ctx, runID, grant, selection, outcome) {
		return
	}
	if outcome.Quarantined || outcome.Held || outcome.Workspace == nil {
		s.removePending(runID)
		return
	}
	commitOutcome, err := s.cfg.Executor.CommitAcceptedStep(
		ctx, runID, selection.step, grant, outcome,
	)
	if err != nil {
		var settled bool
		commitOutcome, settled = s.settleCommitError(ctx, runID, grant, selection, outcome.Base.Commit, err)
		if !settled {
			return
		}
	}
	if commitOutcome.Parked {
		s.removePending(runID)
		return
	}
	if commitOutcome.Commit == "" {
		s.failRun(ctx, runID, grant, errEmptyCommitOutcome)
		return
	}
	if appendErr := appendExecutionRow(
		ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventExecutionStepFinished, executionStepFinishedPayload{
			RunID: runID, Step: selection.step, Round: commitOutcome.Round,
			Commit: string(commitOutcome.Commit), Tree: string(commitOutcome.Tree),
			IgnoredDropped: len(outcome.ScopeDecision.IgnoredDropped),
		},
	); appendErr != nil {
		s.failRun(ctx, runID, grant, appendErr)
		return
	}
	done, err := s.planComplete(ctx, runID, grant.PlanDigest, commitOutcome.Progress)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		return
	}
	if done {
		s.finishPlan(ctx, runID, grant, commitOutcome.Progress,
			commitOutcome.Commit, commitOutcome.IntentReceipt)
		return
	}
	s.Notify(runID)
}

// handleStepOutcome consumes a Surface A step outcome that does not commit. It reports whether it handled the outcome.
func (s *StepScheduler) handleStepOutcome(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	selection stepSelection, outcome StepOutcome,
) bool {
	switch outcome.Outcome.Status {
	case schemas.StepOutcomeStatusNeedsDependency:
		s.handleNeedsDependencyOutcome(ctx, runID, grant, selection, outcome)
		return true
	case schemas.StepOutcomeStatusNeedsHandover:
		s.handleNeedsHandoverOutcome(ctx, runID, selection, outcome)
		return true
	case schemas.StepOutcomeStatusBlocked:
		if outcome.Workspace == nil || outcome.Quarantined || outcome.Held {
			return false
		}
		s.parkRun(ctx, runID, grant, AttemptReasonAttemptFailed)
		return true
	case "", schemas.StepOutcomeStatusOK:
		return false
	default:
		if outcome.Workspace == nil || outcome.Quarantined || outcome.Held {
			return false
		}
		s.parkRun(ctx, runID, grant, AttemptReasonAttemptFailed)
		return true
	}
}

func (s *StepScheduler) handleNeedsDependencyOutcome(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	selection stepSelection, outcome StepOutcome,
) {
	if s.startDependencyApproval(ctx, runID, selection, outcome) {
		s.removePending(runID)
		return
	}
	if err := releaseAttemptWorkspace(outcome.Workspace); err != nil {
		s.logParkFailed(runID, err)
	}
	toolchain := ""
	if len(outcome.Outcome.RequestedDependencies) > 0 {
		toolchain = boundedLogText(outcome.Outcome.RequestedDependencies[0], toolchainLogMaxBytes)
	}
	payload := needsDependencyParkedPayload{
		RunID: runID, TraceID: string(runID), Reason: parkReasonNeedsDependency, Toolchain: toolchain,
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventNeedsDependencyParked, payload); err != nil {
		s.logParkFailed(runID, err)
	}
	s.cfg.Logger.Warn(EventNeedsDependencyParked,
		fieldRunID, string(runID), fieldStep, selection.step, fieldRound, selection.round,
		fieldReasonCode, parkReasonNeedsDependency, fieldToolchain, toolchain)
	s.parkRun(ctx, runID, grant, parkReasonNeedsDependency)
}

// startDependencyApproval registers a pending needs_dependency request with the dependency gate and notifies the
// scheduler when the owner approves it. The retained workspace is released after the approval attempt ends.
func (s *StepScheduler) startDependencyApproval(
	ctx context.Context, runID leaf.RunID, selection stepSelection, outcome StepOutcome,
) bool {
	if s.cfg.Dependencies == nil || outcome.Workspace == nil || len(outcome.Outcome.RequestedDependencies) == 0 {
		return false
	}
	execWS, ok := outcome.Workspace.(ExecutionWorkspace)
	if !ok || execWS.WorkDir() == "" || execWS.DepsDir() == "" {
		return false
	}
	toolchain, ok := parseDependencyToolchain(outcome.Outcome.RequestedDependencies[0])
	if !ok {
		return false
	}
	classification := outcome.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	request := DependencyRequest{
		RunID: runID, TraceID: string(runID), Step: selection.step, Toolchain: toolchain,
		WorkDir: execWS.WorkDir(), DepsDir: execWS.DepsDir(),
		Classification: classification, Taint: outcome.Taint,
	}
	decision, err := s.cfg.Dependencies.startApproval(ctx, request)
	if err != nil {
		return false
	}
	go func() {
		approved, waitErr := s.cfg.Dependencies.waitApproval(ctx, runID, decision)
		if releaseErr := releaseAttemptWorkspace(outcome.Workspace); releaseErr != nil {
			s.logParkFailed(runID, releaseErr)
		}
		if waitErr == nil && approved {
			s.Notify(runID)
		}
	}()
	return true
}

func releaseAttemptWorkspace(ws AttemptWorkspace) error {
	if ws == nil {
		return nil
	}
	_, err := ws.Release(false)
	return err
}

func (s *StepScheduler) handleNeedsHandoverOutcome(
	ctx context.Context, runID leaf.RunID, selection stepSelection, outcome StepOutcome,
) {
	if err := releaseAttemptWorkspace(outcome.Workspace); err != nil {
		s.logParkFailed(runID, err)
	}
	payload := executionStepDeferredPayload{
		RunID: runID, Step: selection.step, Round: selection.round,
		Status: string(schemas.StepOutcomeStatusNeedsHandover),
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventStepHandoverDeferred, payload); err != nil {
		s.logParkFailed(runID, err)
	}
	s.cfg.Logger.Info(RecordStepHandoverDeferred,
		fieldRunID, string(runID), fieldStep, selection.step, fieldRound, selection.round,
		fieldOutcomeStatus, payload.Status)
	s.removePending(runID)
}

type executionStepDeferredPayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Status string     `json:"status"`
}

// settleCommitError returns the durable commit when the step committed despite the error.
// Otherwise it parks the run and returns false. A failed round also advances the progress round, so a
// head that is still the base of the step proves that the step did not commit.
func (s *StepScheduler) settleCommitError(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	selection stepSelection, base l0.GitOID, commitErr error,
) (CommitStepOutcome, bool) {
	s.cfg.Logger.Warn(RecordExecutionStepCommitFailed,
		fieldRunID, string(runID), fieldStep, selection.step,
		fieldReason, commitFailureReason(commitErr))
	progress, _, ok := s.settleEffect(ctx, runID, grant)
	if !ok {
		return CommitStepOutcome{}, false
	}
	if progress.Committed != selection.step || progress.Round != selection.round ||
		progress.Head == string(base) {
		s.parkFailure(ctx, runID, grant, commitErr, executionFailureReason(progress, commitErr))
		return CommitStepOutcome{}, false
	}
	return CommitStepOutcome{
		Commit: l0.GitOID(progress.Head), Tree: l0.GitOID(progress.Tree),
		Round: progress.Round, Progress: progress,
	}, true
}

func (s *StepScheduler) startedAttemptChanged(
	ctx context.Context, runID leaf.RunID, before l1.StepProgress,
) bool {
	after, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return false
	}
	return after.AttemptID != before.AttemptID ||
		after.TerminalAttemptID != before.TerminalAttemptID ||
		after.HeldAttemptID != before.HeldAttemptID
}

func (s *StepScheduler) reconcileError(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, err error,
) error {
	if !errors.Is(err, l0.ErrEffectSlotInvalid) {
		return err
	}
	s.removePending(runID)
	return s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonEffectReconciliation, grant, nil)
}

func parkFailureReason(err error) string {
	if runErr, ok := errors.AsType[*l1.RunDirectoryError](err); ok && runErr.Category != "" {
		return runErr.Category
	}
	switch {
	case errors.Is(err, context.Canceled):
		return PlanViewReasonCanceled
	case errors.Is(err, context.DeadlineExceeded):
		return PlanViewReasonDeadline
	default:
		return "park_failed"
	}
}

func (s *StepScheduler) parkIfPlanDone(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (bool, error) {
	done, err := s.planDone(ctx, runID, grant, progress)
	if err != nil || !done {
		return false, err
	}
	s.finishPlan(ctx, runID, grant, progress, l0.GitOID(progress.Head), l1.EffectIntentReceipt{})
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	return true, nil
}

// finishPlan runs Pass-1 validation and the local CAS merge when finalization is configured.
// Without an enabled toolchain image it keeps the legacy verification_unported park.
func (s *StepScheduler) finishPlan(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, candidate l0.GitOID, receipt l1.EffectIntentReceipt,
) {
	if s.finalizationReady() {
		handled, err := s.finalizePlanRun(ctx, runID, grant, progress, candidate, receipt)
		if err != nil {
			s.failRun(ctx, runID, grant, err)
			return
		}
		if handled {
			s.removePending(runID)
			if s.hasRepairMark(runID) {
				s.Notify(runID)
			}
			return
		}
	}
	s.parkRun(ctx, runID, grant, parkReasonVerificationUnported)
}

func (s *StepScheduler) planDone(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (bool, error) {
	if s.pendingRepairWork(runID, progress) {
		return false, nil
	}
	return s.planComplete(ctx, runID, grant.PlanDigest, progress)
}

func (s *StepScheduler) pendingRepairWork(
	runID leaf.RunID, progress l1.StepProgress,
) bool {
	if s.hasRepairMark(runID) {
		return true
	}
	if progress.Committed <= 0 {
		return false
	}
	if progress.AttemptID != "" && progress.AttemptStep == progress.Committed {
		return true
	}
	return progress.PendingStep == progress.Committed
}

func (s *StepScheduler) planComplete(
	ctx context.Context, runID leaf.RunID, planDigest leaf.Digest, progress l1.StepProgress,
) (bool, error) {
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return false, err
	}
	active, err := resolveActivePlan(ctx, s.cfg.Revisions, directory, runID)
	if err != nil {
		if planBindingError(err) {
			return false, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
		}
		return false, err
	}
	if planDigest == "" {
		return false, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	if active.digest != planDigest {
		return false, &executionBindingError{reason: PlanReasonStaleDigest}
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err != nil {
		return false, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	if !plan.Steps.IsSet() || len(plan.Steps.Value) == 0 {
		return false, errors.Join(ErrExecutionConfig,
			&executionBindingError{reason: PlanReasonApprovalBindingMissing})
	}
	return progress.Committed >= len(plan.Steps.Value), nil
}

func (s *StepScheduler) hasRepairMark(runID leaf.RunID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.repairs[runID]
	return ok
}

func (s *StepScheduler) clearRepair(runID leaf.RunID) {
	s.mu.Lock()
	delete(s.repairs, runID)
	s.mu.Unlock()
}

// RequestRepair marks a run with a committed step for one repair round and wakes the worker.
func (s *StepScheduler) RequestRepair(runID leaf.RunID) {
	s.requestRepair(context.Background(), runID)
}

func (s *StepScheduler) requestRepair(ctx context.Context, runID leaf.RunID) {
	if s == nil {
		return
	}
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil || progress.Committed <= 0 {
		return
	}
	heldSlots, err := s.listHeldChangeSlots(ctx, runID)
	if err != nil {
		return
	}
	if _, _, held := heldOrQuarantinedReason(progress, heldSlots); held {
		return
	}
	s.mu.Lock()
	if s.stopping || s.reconcileFailed {
		s.mu.Unlock()
		return
	}
	s.repairs[runID] = struct{}{}
	s.queueLocked(runID)
	s.mu.Unlock()
	s.signalWake()
}

// NotifyVerifying queues one manually re-verified run for Pass-1 validation and signals the worker.
func (s *StepScheduler) NotifyVerifying(runID leaf.RunID) {
	if s == nil {
		return
	}
	if _, err := leaf.ParseRunID(string(runID)); err != nil {
		return
	}
	s.Notify(runID)
}

// Notify queues one run for execution and signals the worker.
func (s *StepScheduler) Notify(runID leaf.RunID) {
	if s == nil {
		return
	}
	s.mu.Lock()
	if s.stopping || s.reconcileFailed {
		s.mu.Unlock()
		return
	}
	s.queueLocked(runID)
	s.mu.Unlock()
	s.signalWake()
}

// queueLocked queues a run that does not wait for its portal. Only an activation ends that wait.
func (s *StepScheduler) queueLocked(runID leaf.RunID) {
	if _, waits := s.waiting[runID]; !waits {
		s.pending[runID] = struct{}{}
	}
}

// Wait stops accepting work, cancels the worker and waits for it to exit.
func (s *StepScheduler) Wait(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	s.stopping = true
	cancel := s.cancel
	started := s.started
	done := s.done
	s.mu.Unlock()
	s.stopOnce.Do(func() { close(s.stop) })
	if cancel != nil {
		cancel()
	}
	if !started {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *StepScheduler) addPending(runID leaf.RunID) {
	s.mu.Lock()
	if !s.stopping {
		s.pending[runID] = struct{}{}
	}
	s.mu.Unlock()
	s.signalWake()
}

func (s *StepScheduler) removePending(runID leaf.RunID) {
	s.mu.Lock()
	delete(s.pending, runID)
	s.mu.Unlock()
}

func (s *StepScheduler) popPending() (leaf.RunID, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var next leaf.RunID
	found := false
	for runID := range s.pending {
		if !found || runID < next {
			next = runID
			found = true
		}
	}
	if !found {
		return "", false
	}
	delete(s.pending, next)
	return next, true
}

func (s *StepScheduler) signalWake() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
