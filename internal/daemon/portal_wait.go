package daemon

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventExecutionPortalWaiting records that a run waits until the owner activates its portal again.
	EventExecutionPortalWaiting = "execution.portal.waiting"
	// RecordExecutionPortalWaiting is the warn log record of the same wait.
	RecordExecutionPortalWaiting = "execution.portal.waiting"

	waitReasonPortalInactive     = "portal_inactive"
	waitReasonTargetMismatch     = "portal_target_mismatch"
	waitReasonRepositoryMismatch = "portal_repository_mismatch"
	waitReasonGitUnavailable     = "portal_git_unavailable"
	fieldPortal                  = "portal"
)

// The errPortalGrantUnread error reports a run whose grant could not be read, so no new generation is safe.
var errPortalGrantUnread = errors.New("portal_grant_unread")

// ActivePortalReader reports the portal activation that this daemon instance holds now.
type ActivePortalReader interface {
	// ActivePortal always returns the daemon instance and the policy revision. The other fields are set
	// only when the result is true.
	ActivePortal(alias string) (broker.PortalActivation, bool)
}

type executionPortalWaitingPayload struct {
	RunID            leaf.RunID `json:"run_id"`
	Step             int        `json:"step"`
	Round            int        `json:"round"`
	Portal           string     `json:"portal"`
	PortalGeneration uint64     `json:"portal_generation"` // the generation that the run still holds
	Reason           string     `json:"reason"`
}

// waitRecordError marks a wait whose journal row was not written. The run still waits, so a caller must
// not park it.
type waitRecordError struct{ err error }

func (e *waitRecordError) Error() string { return e.err.Error() }
func (e *waitRecordError) Unwrap() error { return e.err }

// portalGate is the result of the binding check of one run.
type portalGate int

const (
	portalClosed  portalGate = iota // the run waits or is parked
	portalBound                     // the binding is from this daemon instance
	portalRebound                   // the run took the active generation of this daemon instance
)

// openPortal lets a run use Git only under an activation of this daemon instance. A binding of an earlier
// instance is replaced once, after the facts match and the rebound row is committed. Until then only
// portalMismatch uses the new generation, and it only reads.
func (s *StepScheduler) openPortal(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, progress l1.StepProgress,
) (portalGate, error) {
	binding, found, err := s.cfg.Portals.RunPortalBinding(ctx, runID)
	if err != nil {
		return portalClosed, err
	}
	if !found {
		return portalClosed, s.parkUnbound(ctx, runID, grant)
	}
	active, _ := s.cfg.ActivePortals.ActivePortal(binding.Alias)
	if binding.InstanceID == active.InstanceID {
		return portalBound, nil // each Git call still refuses a generation that is not active
	}
	if grant.RepositoryID == "" {
		return portalClosed, errPortalGrantUnread
	}
	if !bindingMatchesGrant(binding, grant) || binding.Retired ||
		binding.PolicyRevision != active.PolicyRevision {
		return portalClosed, s.parkUnbound(ctx, runID, grant)
	}
	// The run enters the set before the state is read again, so an activation at this moment wakes it.
	s.enterWaiting(runID, binding.Alias)
	active, isActive := s.cfg.ActivePortals.ActivePortal(binding.Alias)
	reason := waitReasonPortalInactive
	if isActive {
		reason = s.portalMismatch(ctx, runID, progress, binding, active)
	}
	if err := ctx.Err(); err != nil {
		return portalClosed, err
	}
	if reason != "" {
		return portalClosed, s.recordWaiting(ctx, runID, progress, binding, reason)
	}
	state := PortalReboundState{
		RunID: runID, Portal: binding.Alias, RepositoryID: binding.RepositoryID,
		PreviousGeneration: binding.Generation, PreviousInstanceID: binding.InstanceID,
		PortalGeneration: active.Generation, InstanceID: active.InstanceID,
		TargetDigest: active.TargetDigest, PolicyRevision: active.PolicyRevision,
	}
	s.leaveWaiting(runID)
	if !validPortalRebound(state) {
		return portalClosed, s.parkUnbound(ctx, runID, grant)
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventExecutionPortalRebound, state); err != nil {
		return portalClosed, err
	}
	return portalRebound, nil
}

func (s *StepScheduler) parkUnbound(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) error {
	s.removePending(runID)
	return s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
}

// portalMismatch compares the active portal with the facts of the run. It returns the reason to wait, or
// an empty reason when all facts match.
func (s *StepScheduler) portalMismatch(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress,
	binding l1.RunPortalBinding, active broker.PortalActivation,
) string {
	if active.Alias != binding.Alias || active.RepositoryID != binding.RepositoryID ||
		active.TargetDigest != binding.TargetDigest {
		return waitReasonTargetMismatch
	}
	base, head := recordedCommits(progress)
	if base == "" && head == "" {
		return "" // the run never exported a base, so only the configured path identifies the repository
	}
	ref := broker.PortalRef{
		Alias: active.Alias, Generation: active.Generation, RepositoryID: active.RepositoryID,
	}
	git, err := s.cfg.Git.Git(ref)
	if err != nil {
		return waitReasonGitUnavailable
	}
	if base != "" {
		if reason := missingCommit(ctx, git, ref, base); reason != "" {
			return reason
		}
	}
	if head == "" {
		return ""
	}
	found, exists, err := git.ReadRef(ctx, ref, effectTargetRefPrefix+string(runID))
	if err != nil {
		return waitReasonGitUnavailable
	}
	if !exists || string(found) != head {
		return waitReasonRepositoryMismatch
	}
	return ""
}

// recordedCommits returns the commit that must exist and the head that the factory ref must have. A
// pending effect can have moved the ref, so then only its base commit counts. A slot without an effect
// row is not a pending effect.
func recordedCommits(progress l1.StepProgress) (base, head string) {
	base = progress.ExportedBase
	if progress.EffectIntent != nil && progress.EffectStatus != "" {
		if values, ok := preconditionValues(*progress.EffectIntent); ok {
			base = values[effectBaseCommitName]
		}
		return base, ""
	}
	if progress.Committed > 0 {
		head = progress.Head
	}
	return base, head
}

// missingCommit returns the reason to wait when the commit does not resolve to itself. The Git port has
// one error for a missing commit and for a failed process, so a second read tells them apart.
func missingCommit(ctx context.Context, git broker.PortalGit, ref broker.PortalRef, commit string) string {
	_, resolved, err := git.ResolveBase(ctx, ref, commit)
	if err == nil && string(resolved) == commit {
		return ""
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return waitReasonGitUnavailable
	}
	if _, formatErr := git.ObjectFormat(ctx, ref); formatErr != nil {
		return waitReasonGitUnavailable
	}
	return waitReasonRepositoryMismatch
}

func (s *StepScheduler) recordWaiting(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress, binding l1.RunPortalBinding, reason string,
) error {
	s.cfg.Logger.Warn(RecordExecutionPortalWaiting,
		fieldRunID, string(runID), fieldStep, progress.PendingStep,
		fieldPortal, binding.Alias, fieldReason, reason)
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventExecutionPortalWaiting, executionPortalWaitingPayload{
			RunID: runID, Step: progress.PendingStep, Round: progress.PendingRound,
			Portal: binding.Alias, PortalGeneration: binding.Generation, Reason: reason,
		}); err != nil {
		return &waitRecordError{err: err}
	}
	return nil
}

// PortalActivated queues the runs that wait for the portal alias. It does no Git work and never blocks.
func (s *StepScheduler) PortalActivated(alias string) {
	if s == nil {
		return
	}
	s.mu.Lock()
	for runID, waiting := range s.waiting {
		if waiting == alias {
			delete(s.waiting, runID)
			s.pending[runID] = struct{}{}
		}
	}
	s.mu.Unlock()
	s.signalWake()
}

func (s *StepScheduler) enterWaiting(runID leaf.RunID, alias string) {
	s.mu.Lock()
	delete(s.pending, runID)
	s.waiting[runID] = alias
	s.mu.Unlock()
}

func (s *StepScheduler) leaveWaiting(runID leaf.RunID) {
	s.mu.Lock()
	delete(s.waiting, runID)
	s.mu.Unlock()
}
