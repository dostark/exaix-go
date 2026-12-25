package daemon

import (
	"context"
	"errors"
	"path/filepath"
	"slices"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Execution scope and held-change journal actions and structured log records.
const (
	// EventExecutionStepQuarantined records one scope-quarantined step before held release.
	EventExecutionStepQuarantined = "execution.step.quarantined"
	// EventSensitivePathChange records flagged in-scope changes for one step.
	EventSensitivePathChange = "sensitive_path_change"
	// RecordExecutionScopeRefused is the warn log record of one scope refusal.
	RecordExecutionScopeRefused = "execution.scope_refused"
	// RecordExecutionHeldChangeFailed is the warn log record of a held-change descriptor failure.
	RecordExecutionHeldChangeFailed = "execution.held_change_failed"

	parkReasonOutOfScopeChange      = "out_of_scope_change"
	heldChangeReasonMissing         = "held_change_missing"
	heldChangeReasonReleaseFailed   = "workspace_release_failed"
	heldChangeReasonInvalidAttempt  = "invalid_attempt_id"
	heldChangeReasonInvalidDir      = "invalid_kept_dir"
	heldChangeReasonInvalidManifest = "invalid_manifest"
	heldChangeReasonInvalidPath     = "invalid_changed_path"
	heldChangeReasonPathsLimit      = "changed_paths_limit"
	heldChangeReasonEncodeFailed    = "descriptor_encode_failed"
	heldChangeReasonPublishFailed   = "descriptor_publish_failed"

	maxScopeJournalPaths   = 20
	fieldPathCount         = "path_count"
	flagClassSensitivePath = "sensitive_path"
	flagClassLockfile      = "lockfile"
	flagClassNewSymlink    = "new_symlink"
	flagClassExecutableBit = "executable_bit"
)

type executionStepQuarantinedPayload struct {
	RunID     leaf.RunID `json:"run_id"`
	Step      int        `json:"step"`
	Round     int        `json:"round"`
	AttemptID string     `json:"attempt_id"`
	Reason    string     `json:"reason"`
	Paths     []string   `json:"paths"`
}

type sensitivePathChangePayload struct {
	RunID   leaf.RunID `json:"run_id"`
	Step    int        `json:"step"`
	Paths   []string   `json:"paths"`
	Classes []string   `json:"classes"`
}

type heldChangeError struct{ reason string }

func (e *heldChangeError) Error() string { return e.reason }

func (s *stepExecutor) quarantineHeld(
	ctx context.Context, runID leaf.RunID, step, round int,
	grant schemas.ApprovalGrant, outcome StepOutcome,
) (StepOutcome, bool, error) {
	outcome.Quarantined = true
	outcome.RefusalReason = parkReasonOutOfScopeChange
	outcome.Held = true
	outsidePaths := cappedTreeChangePaths(outcome.ScopeDecision.Outside, maxScopeJournalPaths)
	if err := s.appendRow(ctx, runID, EventExecutionStepQuarantined, executionStepQuarantinedPayload{
		RunID: runID, Step: step, Round: round, AttemptID: outcome.AttemptID,
		Reason: parkReasonOutOfScopeChange, Paths: outsidePaths,
	}); err != nil {
		return StepOutcome{}, false, err
	}
	released := s.releaseAndPublishHeld(ctx, runID, step, outcome)
	s.cfg.Logger.Warn(RecordExecutionScopeRefused,
		fieldRunID, string(runID), fieldStep, step,
		fieldReason, parkReasonOutOfScopeChange, fieldPathCount, len(outcome.ScopeDecision.Outside))
	if err := s.park(ctx, runID, parkReasonOutOfScopeChange, grant); err != nil {
		return StepOutcome{}, released, err
	}
	return outcome, released, nil
}

func (s *stepExecutor) releaseAndPublishHeld(
	ctx context.Context, runID leaf.RunID, step int, outcome StepOutcome,
) bool {
	if outcome.Workspace == nil {
		s.logHeldChangeFailure(runID, step, outcome.AttemptID, heldChangeReasonReleaseFailed)
		return false
	}
	keptDir, releaseErr := outcome.Workspace.Release(true)
	if releaseErr != nil {
		s.logHeldChangeFailure(runID, step, outcome.AttemptID, heldChangeReasonReleaseFailed)
		return true
	}
	if err := s.publishHeldChange(ctx, runID, outcome, keptDir); err != nil {
		s.logHeldChangeFailure(runID, step, outcome.AttemptID, heldChangeFailureReason(err))
	}
	return true
}

func (s *stepExecutor) publishHeldChange(
	ctx context.Context, runID leaf.RunID, outcome StepOutcome, keptDir string,
) error {
	if attempt.ValidateUUIDv4(outcome.AttemptID) != nil {
		return &heldChangeError{reason: heldChangeReasonInvalidAttempt}
	}
	if !validHeldKeptDir(keptDir) {
		return &heldChangeError{reason: heldChangeReasonInvalidDir}
	}
	treeOID, err := l0.TreeObjectOID(outcome.Candidate)
	if err != nil {
		return &heldChangeError{reason: heldChangeReasonInvalidManifest}
	}
	manifestDigest, err := l0.GitTreeDigest(outcome.Candidate.ObjectFormat, treeOID)
	if err != nil {
		return &heldChangeError{reason: heldChangeReasonInvalidManifest}
	}
	changedPaths, err := canonicalChangedPaths(outcome.Changes)
	if err != nil {
		return err
	}
	if len(changedPaths) > schemas.MaxHeldChangePaths {
		return &heldChangeError{reason: heldChangeReasonPathsLimit}
	}
	descriptor := schemas.HeldChangeDescriptor{
		SchemaVersion:  1,
		RunID:          runID,
		AttemptID:      outcome.AttemptID,
		KeptDir:        keptDir,
		ManifestDigest: manifestDigest,
		ChangedPaths:   changedPaths,
	}
	raw, err := schemas.EncodeHeldChangeDescriptor(descriptor)
	if err != nil || len(raw) > schemas.MaxHeldChangeBytes {
		return &heldChangeError{reason: heldChangeReasonEncodeFailed}
	}
	slot, err := l1.NewRunSlot(l1.RunSlotHeldChange, outcome.AttemptID)
	if err != nil {
		return &heldChangeError{reason: heldChangeReasonInvalidAttempt}
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return &heldChangeError{reason: heldChangeReasonPublishFailed}
	}
	if _, err := directory.PublishRunContent(ctx, slot, raw); err != nil {
		return &heldChangeError{reason: heldChangeReasonPublishFailed}
	}
	return nil
}

func (s *stepExecutor) logHeldChangeFailure(runID leaf.RunID, step int, attemptID, reason string) {
	s.cfg.Logger.Warn(RecordExecutionHeldChangeFailed,
		fieldRunID, string(runID), fieldStep, step,
		fieldAttemptID, attemptID, fieldReason, reason)
}

func heldChangeFailureReason(err error) string {
	if failure, ok := errors.AsType[*heldChangeError](err); ok && failure.reason != "" {
		return failure.reason
	}
	return heldChangeReasonPublishFailed
}

func validHeldKeptDir(dir string) bool {
	if dir == "" || len(dir) > leaf.MaxPortalPathBytes || !validExecutionReportText(dir) {
		return false
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || filepath.Dir(dir) == dir {
		return false
	}
	return true
}

func canonicalChangedPaths(changes []l0.TreeChange) ([]string, error) {
	seen := make(map[string]struct{}, len(changes))
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		canonical, ok := l0.CanonicalWorkPath(change.Path)
		if !ok {
			return nil, &heldChangeError{reason: heldChangeReasonInvalidPath}
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		paths = append(paths, canonical)
	}
	slices.Sort(paths)
	return paths, nil
}

func cappedTreeChangePaths(changes []l0.TreeChange, limit int) []string {
	seen := make(map[string]struct{}, len(changes))
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		canonical, ok := l0.CanonicalWorkPath(change.Path)
		if !ok {
			continue
		}
		if _, dup := seen[canonical]; dup {
			continue
		}
		seen[canonical] = struct{}{}
		paths = append(paths, canonical)
	}
	slices.Sort(paths)
	if len(paths) > limit {
		paths = paths[:limit]
	}
	return paths
}

func (s *stepExecutor) recordScopeFlags(
	ctx context.Context, runID leaf.RunID, step int, decision l0.ScopeDecision,
) error {
	paths, classes := scopeFlagDetails(decision)
	if len(classes) == 0 {
		return nil
	}
	return s.appendRow(ctx, runID, EventSensitivePathChange, sensitivePathChangePayload{
		RunID: runID, Step: step, Paths: paths, Classes: classes,
	})
}

func scopeFlagDetails(decision l0.ScopeDecision) (paths, classes []string) {
	pathSet := map[string]struct{}{}
	classSet := map[string]struct{}{}
	addFlag := func(class string, changes []l0.TreeChange) {
		if len(changes) == 0 {
			return
		}
		classSet[class] = struct{}{}
		for _, change := range changes {
			pathSet[change.Path] = struct{}{}
		}
	}
	addFlag(flagClassSensitivePath, decision.Sensitive)
	addFlag(flagClassLockfile, decision.Lockfiles)
	addFlag(flagClassNewSymlink, decision.NewSymlinks)
	addFlag(flagClassExecutableBit, decision.ExecutableChanges)
	if len(classSet) == 0 {
		return nil, nil
	}
	for path := range pathSet {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	if len(paths) > maxScopeJournalPaths {
		paths = paths[:maxScopeJournalPaths]
	}
	for class := range classSet {
		classes = append(classes, class)
	}
	slices.Sort(classes)
	return paths, classes
}
