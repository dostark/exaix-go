package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Recovery log records and bounded reasons.
const (
	// EventRunRecovered is the log record of one run recovered at startup.
	EventRunRecovered = "run.recovered"
	// RecoveryReasonPlanningResumed reports a resumed planning attempt.
	RecoveryReasonPlanningResumed = "planning_resumed"
	// RecoveryReasonPlanValidated reports a validated awaiting plan.
	RecoveryReasonPlanValidated = "plan_validated"
	// RecoveryReasonExecutingResumed reports a resumed executing run.
	RecoveryReasonExecutingResumed = "executing_resumed"
	// RecoveryReasonExecutingParked reports an executing recovery that parked the run.
	RecoveryReasonExecutingParked = "executing_parked"
	// RecoveryReasonIntegrationValidated reports validated integration run content.
	RecoveryReasonIntegrationValidated = "integration_validated"
	// RecoveryReasonHandoverDeferred reports a validated handover run left to Phase 270.
	RecoveryReasonHandoverDeferred = "handover_deferred"
	// RecoveryReasonVerificationPassed reports a repeated Pass-1 validation.
	RecoveryReasonVerificationPassed = "verification_passed"
	// RecoveryReasonVerificationFailed reports a repeated Pass-1 validation that parked the run.
	RecoveryReasonVerificationFailed = "verification_failed"
)

var errRecoveryStateMismatch = errors.New("recovery_state_mismatch")

// PlanningRecovery resumes planning and renders recovered plan views.
type PlanningRecovery interface {
	RecoverPlanning(ctx context.Context, runID leaf.RunID) error
	RenderPlanView(ctx context.Context, runID leaf.RunID) error
}

func (s *StepScheduler) reconcileRunState(ctx context.Context, runID leaf.RunID) error {
	state, err := s.foldRunState(ctx, runID)
	if err != nil {
		return err
	}
	if recoveryStateNeedsDefinition(state) {
		if verifyErr := s.verifyRecoveryRunDefinition(ctx, runID); verifyErr != nil {
			if recoveryContentDamaged(verifyErr) {
				return s.parkRecoveryContent(ctx, runID, state)
			}
			return verifyErr
		}
	}
	switch state {
	case leaf.RunStatePlanning:
		return s.recoverPlanning(ctx, runID)
	case leaf.RunStateAwaitingPlanApproval:
		return s.recoverAwaitingPlanApproval(ctx, runID)
	case leaf.RunStateExecuting:
		if err := s.reconcileRun(ctx, runID); err != nil {
			return err
		}
		final, foldErr := s.foldRecoveryJournalState(ctx, runID)
		if foldErr != nil {
			return foldErr
		}
		if final == leaf.RunStateExecuting {
			s.logRunRecovered(runID, leaf.RunStateExecuting, RecoveryReasonExecutingResumed)
		} else {
			s.logRunRecovered(runID, final, RecoveryReasonExecutingParked)
		}
		return nil
	case leaf.RunStateVerifying:
		return s.recoverVerifying(ctx, runID)
	case leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating:
		return s.recoverIntegration(ctx, runID, state)
	case leaf.RunStateHandover:
		return s.recoverHandover(ctx, runID)
	default:
		s.removePending(runID)
		return nil
	}
}

func recoveryStateNeedsDefinition(state leaf.RunState) bool {
	switch state {
	case leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
		leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating,
		leaf.RunStateHandover:
		return true
	default:
		return false
	}
}

func (s *StepScheduler) verifyRecoveryRunDefinition(ctx context.Context, runID leaf.RunID) error {
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return err
	}
	raw, err := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return err
	}
	run, err := schemas.DecodeRun(raw, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return corruptRunContent()
	}
	events, err := s.cfg.State.RunEvents(ctx, runID)
	if err != nil {
		return err
	}
	if !verifyRunDefinitionDigest(events, runID, raw) {
		return corruptRunContent()
	}
	return nil
}

func (s *StepScheduler) recoverPlanning(ctx context.Context, runID leaf.RunID) error {
	if s.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	err := s.cfg.Recovery.RecoverPlanning(ctx, runID)
	if err == nil {
		s.logRunRecovered(runID, leaf.RunStatePlanning, RecoveryReasonPlanningResumed)
		return nil
	}
	if recoveryContentDamaged(err) {
		return s.parkRecoveryContent(ctx, runID, leaf.RunStatePlanning)
	}
	return err
}

func (s *StepScheduler) recoverAwaitingPlanApproval(ctx context.Context, runID leaf.RunID) error {
	if s.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	err := s.cfg.Recovery.RenderPlanView(ctx, runID)
	if err == nil {
		s.logRunRecovered(runID, leaf.RunStateAwaitingPlanApproval, RecoveryReasonPlanValidated)
		return nil
	}
	if recoveryContentDamaged(err) {
		return s.parkRecoveryContent(ctx, runID, leaf.RunStateAwaitingPlanApproval)
	}
	return err
}

func (s *StepScheduler) recoverVerifying(ctx context.Context, runID leaf.RunID) error {
	grant, valid, err := s.readGrant(ctx, runID)
	if err != nil {
		return err
	}
	if !valid {
		return s.parkRecoveryBinding(ctx, runID, leaf.RunStateVerifying, schemas.ApprovalGrant{})
	}
	if _, _, err = s.validateRecoveredContent(ctx, runID, false); err != nil {
		if recoveryContentDamaged(err) {
			return s.parkRecoveryContent(ctx, runID, leaf.RunStateVerifying)
		}
		return err
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return err
	}
	if !s.finalizationReady() {
		return s.parkRecoveryRun(ctx, runID, grant, parkReasonVerificationUnported)
	}
	resolved, err := s.reverifiedVerificationCandidate(ctx, runID, grant, progress)
	if err != nil || resolved.parked {
		return err
	}
	return s.finishRecoveredVerification(ctx, runID, grant, resolved.progress, resolved.candidate)
}

type reverifiedCandidate struct {
	progress  l1.StepProgress
	candidate l0.GitOID
	parked    bool
}

func (s *StepScheduler) reverifiedVerificationCandidate(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (reverifiedCandidate, error) {
	if s.cfg.Reverified == nil {
		return reverifiedCandidate{progress: progress, candidate: l0.GitOID(progress.Head)}, nil
	}
	history, err := s.cfg.Reverified.RunTreeReverifiedHistoryByRun(ctx, runID)
	if err != nil {
		return reverifiedCandidate{}, err
	}
	if len(history) == 0 {
		return reverifiedCandidate{progress: progress, candidate: l0.GitOID(progress.Head)}, nil
	}
	state := history[len(history)-1]
	portalRef, bound, err := s.finalizationPortalRef(ctx, runID, grant)
	if err != nil {
		return reverifiedCandidate{}, err
	}
	if !bound {
		return reverifiedCandidate{parked: true},
			s.parkRecoveryRun(ctx, runID, grant, PlanReasonApprovalBindingMissing)
	}
	git, format, err := s.reverifiedGitFormat(ctx, portalRef)
	if err != nil || git == nil {
		return s.reverifiedFailure(ctx, runID, grant, err, parkReasonValidationFailed)
	}
	if _, valid := verifiedTreeBound(progress.Tree, history, format); !valid {
		return s.reverifiedFailure(ctx, runID, grant, nil, parkReasonTamperRule)
	}
	head, tree, err := s.reverifiedBranchTree(ctx, runID, portalRef, git, format, state)
	if err != nil {
		return s.reverifiedFailure(ctx, runID, grant, err, parkReasonValidationFailed)
	}
	if string(tree) != state.NewTreeHash {
		return s.reverifiedFailure(ctx, runID, grant, nil, parkReasonTamperRule)
	}
	progress.Tree = state.NewTreeHash
	// The manual edit moved the factory head, so bind the head of the re-verified tree.
	progress.Head = string(head)
	return reverifiedCandidate{progress: progress, candidate: head}, nil
}

func (s *StepScheduler) reverifiedGitFormat(
	ctx context.Context, portalRef broker.PortalRef,
) (broker.PortalGit, l0.GitObjectFormat, error) {
	git, err := s.cfg.Git.Git(portalRef)
	if err != nil {
		return nil, "", err
	}
	if git == nil {
		return nil, "", errors.New("git unavailable")
	}
	format, err := git.ObjectFormat(ctx, portalRef)
	if err != nil {
		return nil, "", err
	}
	return git, format, nil
}

func (s *StepScheduler) reverifiedFailure(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, cause error, reason string,
) (reverifiedCandidate, error) {
	if ctxErr := ctx.Err(); ctxErr != nil {
		if cause == nil {
			cause = ctxErr
		}
		return reverifiedCandidate{}, cause
	}
	return reverifiedCandidate{parked: true}, s.parkRecoveryRun(ctx, runID, grant, reason)
}

func (s *StepScheduler) reverifiedBranchTree(
	ctx context.Context, runID leaf.RunID, portalRef broker.PortalRef,
	git broker.PortalGit, format l0.GitObjectFormat, state l1.RunTreeReverifiedState,
) (headOID, treeOID l0.GitOID, err error) {
	expected, err := l0.ParseGitOID(format, state.NewTreeHash)
	if err != nil || expected == l0.ZeroGitOID(format) {
		return "", "", errors.New("reverified tree oid invalid")
	}
	head, found, err := git.ReadRef(ctx, portalRef, effectTargetRefPrefix+string(runID))
	if err != nil {
		return "", "", err
	}
	if !found {
		return "", "", errors.New("reverified factory branch missing")
	}
	if _, oidErr := l0.ParseGitOID(format, string(head)); oidErr != nil ||
		head == l0.ZeroGitOID(format) {
		return "", "", errors.New("reverified head oid invalid")
	}
	tree, err := git.TreeOIDOfCommit(ctx, portalRef, head)
	if err != nil {
		return "", "", err
	}
	return head, tree, nil
}

func (s *StepScheduler) finishRecoveredVerification(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, candidate l0.GitOID,
) error {
	handled, err := s.runFinalization(ctx, runID, grant, progress, candidate, l1.EffectIntentReceipt{}, false)
	if err != nil {
		s.failRun(ctx, runID, grant, err)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return s.logRecoveredVerificationFailure(ctx, runID)
	}
	if !handled {
		return s.parkRecoveryRun(ctx, runID, grant, parkReasonVerificationUnported)
	}
	final, err := s.foldRecoveryJournalState(ctx, runID)
	if err != nil {
		return err
	}
	if final == leaf.RunStateAwaitingIntegrationApproval {
		s.logRunRecovered(runID, leaf.RunStateVerifying, RecoveryReasonVerificationPassed)
		return nil
	}
	s.logRunRecovered(runID, final, RecoveryReasonVerificationFailed)
	return nil
}

func (s *StepScheduler) logRecoveredVerificationFailure(
	ctx context.Context, runID leaf.RunID,
) error {
	final, err := s.foldRecoveryJournalState(ctx, runID)
	if err != nil {
		return err
	}
	s.logRunRecovered(runID, final, RecoveryReasonVerificationFailed)
	return nil
}

func (s *StepScheduler) recoverIntegration(ctx context.Context, runID leaf.RunID, state leaf.RunState) error {
	grant, valid, err := s.readGrant(ctx, runID)
	if err != nil {
		return err
	}
	if !valid {
		return s.parkRecoveryBinding(ctx, runID, state, schemas.ApprovalGrant{})
	}
	active, run, err := s.validateRecoveredContent(ctx, runID, true)
	if err != nil {
		if recoveryContentDamaged(err) {
			return s.parkRecoveryContent(ctx, runID, state)
		}
		return err
	}
	if active.digest != grant.PlanDigest {
		return s.parkRecoveryBinding(ctx, runID, state, grant)
	}
	if _, bindingErr := s.cfg.Handoff.loadBoundPlan(ctx, runID); bindingErr != nil {
		if _, refused := errors.AsType[*HandoffRefusal](bindingErr); !refused {
			return bindingErr
		}
		return s.parkRecoveryBinding(ctx, runID, state, grant)
	}
	validBinding, err := s.recoveryPortalBinding(ctx, runID, run, grant)
	if err != nil {
		return err
	}
	if !validBinding {
		return s.parkRecoveryBinding(ctx, runID, state, grant)
	}
	if s.cfg.Recovery == nil {
		return ErrInvalidStartup
	}
	if err = s.cfg.Recovery.RenderPlanView(ctx, runID); err != nil {
		if recoveryContentDamaged(err) {
			return s.parkRecoveryContent(ctx, runID, state)
		}
		return err
	}
	s.logRunRecovered(runID, state, RecoveryReasonIntegrationValidated)
	return nil
}

func (s *StepScheduler) recoveryPortalBinding(
	ctx context.Context, runID leaf.RunID, run schemas.Run, grant schemas.ApprovalGrant,
) (bool, error) {
	alias, isPortal := portalRepositoryAlias(run.Repository)
	if !isPortal {
		return true, nil
	}
	binding, found, err := s.cfg.Portals.RunPortalBinding(ctx, runID)
	if err != nil {
		return false, err
	}
	return found && binding.Alias == alias && bindingMatchesGrant(binding, grant), nil
}

func (s *StepScheduler) recoverHandover(ctx context.Context, runID leaf.RunID) error {
	if _, _, err := s.validateRecoveredContent(ctx, runID, true); err != nil {
		if recoveryContentDamaged(err) {
			return s.parkRecoveryContent(ctx, runID, leaf.RunStateHandover)
		}
		return err
	}
	s.logRunRecovered(runID, leaf.RunStateHandover, RecoveryReasonHandoverDeferred)
	return nil
}

func (s *StepScheduler) validateRecoveredContent(
	ctx context.Context, runID leaf.RunID, requireAdmission bool,
) (resolvedPlan, schemas.Run, error) {
	run, directory, err := s.recoveryRunAndDirectory(ctx, runID, requireAdmission)
	if err != nil {
		return resolvedPlan{}, schemas.Run{}, err
	}
	active, err := resolveActivePlan(ctx, s.cfg.Revisions, directory, runID)
	if err != nil {
		return resolvedPlan{}, schemas.Run{}, recoveryPlanContentError(err)
	}
	if _, err = schemas.DecodePlan(active.raw, schemas.DefaultLimits()); err != nil {
		return resolvedPlan{}, schemas.Run{}, corruptRunContent()
	}
	return active, run, nil
}

func (s *StepScheduler) recoveryRunAndDirectory(
	ctx context.Context, runID leaf.RunID, requireAdmission bool,
) (schemas.Run, *l1.RunDirectory, error) {
	if requireAdmission {
		loaded, err := loadRecoveredAdmission(ctx, s.cfg.Journal, s.cfg.Runs, runID)
		if err != nil {
			return schemas.Run{}, nil, err
		}
		return loaded.run, loaded.directory, nil
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return schemas.Run{}, nil, err
	}
	_, run, err := loadVerifiedRunDefinition(ctx, s.cfg.Journal, directory, runID)
	if err != nil {
		return schemas.Run{}, nil, err
	}
	return run, directory, nil
}

func recoveryContentDamaged(err error) bool {
	if _, ok := runContentRefusal(err); ok {
		return true
	}
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if ok && (runErr.Category == l1.RunErrorTooLarge || runErr.Category == l1.RunErrorInvalidSlot) {
		return true
	}
	return errors.Is(err, errPlanRevisionMissing) || errors.Is(err, errPlanRevisionCorrupt)
}

func (s *StepScheduler) parkRecoveryContent(
	ctx context.Context, runID leaf.RunID, state leaf.RunState,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	grant, _, grantErr := s.readGrant(ctx, runID)
	if grantErr != nil {
		grant = schemas.ApprovalGrant{}
	}
	s.removePending(runID)
	if err := s.parkWithRecoveryBridge(
		ctx, runID, state, grant, PlanReasonRunContentUnrecoverable,
	); err != nil {
		s.logParkFailed(runID, err)
		return err
	}
	s.logRunRecovered(runID, leaf.RunStateParked, PlanReasonRunContentUnrecoverable)
	return nil
}

func (s *StepScheduler) parkRecoveryBinding(
	ctx context.Context, runID leaf.RunID, state leaf.RunState, grant schemas.ApprovalGrant,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.removePending(runID)
	if err := s.parkWithRecoveryBridge(
		ctx, runID, state, grant, PlanReasonApprovalBindingMissing,
	); err != nil {
		s.logParkFailed(runID, err)
		return err
	}
	s.logRunRecovered(runID, leaf.RunStateParked, PlanReasonApprovalBindingMissing)
	return nil
}

// parkWithRecoveryBridge parks through the existing park path. States without a direct Parked edge first move
// to the nearest legal parkable state, so damaged content still ends parked with the bounded reason.
func (s *StepScheduler) parkWithRecoveryBridge(
	ctx context.Context, runID leaf.RunID, state leaf.RunState,
	grant schemas.ApprovalGrant, reason string,
) error {
	err := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil)
	if err == nil {
		return nil
	}
	if !s.bridgeRecoveryPark(ctx, runID, state, reason) {
		return err
	}
	return s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil)
}

func (s *StepScheduler) bridgeRecoveryPark(
	ctx context.Context, runID leaf.RunID, state leaf.RunState, reason string,
) bool {
	target, ok := recoveryParkBridgeTarget(state)
	if !ok {
		return false
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return false
	}
	raw, readErr := readRevisionSlot(ctx, directory, l1.RunSlotRun, runDefinitionSlotItem)
	digest := PlanReplyDigest([]byte("recovery_bridge:" + string(runID) + ":" + reason))
	if readErr == nil {
		digest = PlanReplyDigest(raw)
	} else if !recoveryContentDamaged(readErr) {
		return false
	}
	_, err = s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		current, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil || current != state {
			return errRecoveryStateMismatch
		}
		event, transitionErr := l0.TransitionRunState(runID, digest, events, target)
		if transitionErr != nil {
			return transitionErr
		}
		id, idErr := s.cfg.NewID()
		if idErr != nil {
			return idErr
		}
		return tx.AppendFactoryEvents(runID, []l1.FactoryJournalEntry{{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: s.cfg.Clock(),
			},
			Event: event,
		}})
	})
	return err == nil
}

func recoveryParkBridgeTarget(state leaf.RunState) (leaf.RunState, bool) {
	switch state {
	case leaf.RunStateAwaitingPlanApproval:
		return leaf.RunStatePlanning, true
	case leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating:
		return leaf.RunStateExecuting, true
	default:
		return "", false
	}
}

func (s *StepScheduler) parkRecoveryRun(
	ctx context.Context, runID leaf.RunID,
	grant schemas.ApprovalGrant, reason string,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.removePending(runID)
	if err := s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil); err != nil {
		s.logParkFailed(runID, err)
		return err
	}
	s.logRunRecovered(runID, leaf.RunStateParked, reason)
	return nil
}

func (s *StepScheduler) foldRecoveryJournalState(
	ctx context.Context, runID leaf.RunID,
) (leaf.RunState, error) {
	var events []schemas.FactoryEvent
	_, err := s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		read, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		events = read
		return nil
	})
	if err != nil {
		return "", err
	}
	return l0.FoldRunState(runID, events)
}

func (s *StepScheduler) logRunRecovered(runID leaf.RunID, state leaf.RunState, reason string) {
	s.cfg.Logger.Info(EventRunRecovered,
		fieldRunID, string(runID), fieldState, string(state), fieldReasonCode, reason)
}
