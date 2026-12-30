package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Pass-1 validation journal actions and structured log records.
const (
	// EventTamperParked records one final run stop for an unauthorized immutable path edit.
	EventTamperParked = "execution.tamper_parked"
	// EventCASRejected records one local CAS merge refusal because the base ref moved.
	EventCASRejected = "execution.cas_rejected"
	// EventCASOutcomeUnknown records one local CAS merge with an unknown ref outcome.
	EventCASOutcomeUnknown = "execution.cas_outcome_unknown"
	// RecordTamperParked names the warn log record of one F12 tamper park.
	RecordTamperParked = "execution.tamper_parked"
	// RecordCASRejected names the warn log record of one local CAS merge refusal.
	RecordCASRejected = "execution.cas_rejected"
	// RecordCASOutcomeUnknown names the warn log record of one unknown local CAS merge outcome.
	RecordCASOutcomeUnknown = "execution.cas_outcome_unknown"
	// RecordCASMerged names the info log record of one accepted local CAS merge.
	RecordCASMerged = "execution.cas_merged"
	// RecordPass1Failed names the warn log record of one failed Pass-1 validation.
	RecordPass1Failed = "execution.pass1_failed"
	// RecordValidationCleanupFailed names the warn log record of one validation tree cleanup failure.
	RecordValidationCleanupFailed = "execution.validation_cleanup_failed"

	parkReasonTamperRule       = "tamper_rule"
	parkReasonValidationFailed = "validation_failed"
	parkReasonBaseMoved        = "base_moved"
	parkReasonOutcomeUnknown   = "commit_outcome_unknown"

	pass1ValidatorProgram  = "go"
	pass1ValidatorTestArg  = "test"
	pass1ValidatorPackage  = "./..."
	tamperPathReportLimit  = 20
	pass1ErrorLogMaxBytes  = 512
	pass1OutputLogMaxBytes = 2048
	fieldTargetRef         = "target_ref"
	fieldExpectedBaseSHA   = "expected_base_sha"
	fieldObservedRefSHA    = "observed_ref_sha"
	fieldPaths             = "paths"
	fieldObjectFormat      = "object_format"
	fieldFinalizationError = "error"
	fieldStdout            = "stdout"
	fieldStderr            = "stderr"
	fieldCommit            = "commit"
)

// ValidationTreeRuntime hands a validation tree to the container UID and reclaims it before removal.
type ValidationTreeRuntime interface {
	HandOverWork(ctx context.Context, dir string) error
	ReclaimWork(ctx context.Context, dir string) error
}

// ValidationTree is a fresh host-side validation tree for one Pass-1 container run.
type ValidationTree interface {
	WorkRoot() string
	WorkDir() string
	DepsRoot() string
	DepsDir() string
	CandidateSink() broker.BaseTreeSink
	BaseSink() broker.BaseTreeSink
	HandOver(ctx context.Context) error
	Reclaim(ctx context.Context) error
	Release() error
}

// ValidationTreeFactory prepares one fresh host-side validation tree for one run.
type ValidationTreeFactory interface {
	PrepareValidationTree(ctx context.Context, validationID string, runID leaf.RunID) (ValidationTree, error)
}

// FinalizationBroker exports Git trees and merges the verified candidate onto the base ref.
type FinalizationBroker interface {
	ExportBase(
		ctx context.Context, ref broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
	) (l0.BaseExport, error)
	MergeLocal(ctx context.Context, req broker.LocalMergeRequest) (broker.LocalMergeResult, error)
}

// EffectReceiptReader reads a durable effect-intent receipt for restart recovery.
type EffectReceiptReader interface {
	EffectIntentReceipt(
		ctx context.Context, runID leaf.RunID, effectID leaf.EffectID,
	) (l1.EffectIntentReceipt, bool, error)
}

type tamperParkedPayload struct {
	RunID     leaf.RunID `json:"run_id"`
	TraceID   string     `json:"trace_id"`
	Step      int        `json:"step"`
	Round     int        `json:"round"`
	Reason    string     `json:"reason"`
	PathCount int        `json:"path_count"`
	Paths     []string   `json:"paths"`
}

type casRejectedPayload struct {
	RunID           leaf.RunID `json:"run_id"`
	TraceID         string     `json:"trace_id"`
	Step            int        `json:"step"`
	Round           int        `json:"round"`
	TargetRef       string     `json:"target_ref"`
	ExpectedBaseSHA string     `json:"expected_base_sha"`
	ObservedRefSHA  string     `json:"observed_ref_sha"`
	Reason          string     `json:"reason"`
}

type casOutcomeUnknownPayload struct {
	RunID           leaf.RunID `json:"run_id"`
	TraceID         string     `json:"trace_id"`
	Step            int        `json:"step"`
	Round           int        `json:"round"`
	TargetRef       string     `json:"target_ref"`
	ExpectedBaseSHA string     `json:"expected_base_sha"`
	Reason          string     `json:"reason"`
}

type discardTreeSink struct{}

func (discardTreeSink) WriteEntry(
	_ context.Context, _ l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if content == nil {
		return nil
	}
	return content(func([]byte) error { return nil })
}

type filteredTreeSink struct {
	inner broker.BaseTreeSink
	paths map[string]struct{}
}

func (s filteredTreeSink) WriteEntry(
	ctx context.Context, entry l0.TreeEntry, content func(func([]byte) error) error,
) error {
	if _, include := s.paths[entry.Path]; include {
		return s.inner.WriteEntry(ctx, entry, content)
	}
	if content == nil {
		return nil
	}
	return content(func([]byte) error { return nil })
}

func (s *StepScheduler) finalizationReady() bool {
	return s != nil && s.cfg.Config != nil && s.cfg.Broker != nil &&
		s.cfg.Git != nil && s.cfg.Portals != nil
}

func (s *StepScheduler) pass1Config() (schemas.RunCommandConfig, bool) {
	if s == nil || s.cfg.Config == nil || s.cfg.ValidatorTrees == nil || s.cfg.CommandRunner == nil {
		return schemas.RunCommandConfig{}, false
	}
	cfg := s.cfg.Config().Config.Tools.RunCommand
	if !cfg.Enabled || attempt.ValidateImageDigest(cfg.Image) != nil {
		return schemas.RunCommandConfig{}, false
	}
	return cfg, true
}

func committedRound(progress l1.StepProgress) int {
	if progress.CommittedRound > 0 {
		return progress.CommittedRound
	}
	return progress.Round
}

func (s *StepScheduler) finalizePlanRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, candidate l0.GitOID, provided l1.EffectIntentReceipt,
) (bool, error) {
	return s.runFinalization(ctx, runID, grant, progress, candidate, provided, true)
}

//nolint:gocognit,gocyclo // Finalization checks binding, F12, Pass-1 validation and CAS in order.
func (s *StepScheduler) runFinalization(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, candidate l0.GitOID, provided l1.EffectIntentReceipt, merge bool,
) (bool, error) {
	runCfg, pass1Enabled := s.pass1Config()
	if !pass1Enabled {
		return false, nil
	}
	gate, err := s.openPortal(ctx, runID, grant, progress)
	if err != nil {
		return false, err
	}
	if gate == portalClosed {
		return true, nil
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return false, err
	}
	run, _, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
	}
	plan, err := readPlanForFinalization(ctx, s.cfg.Revisions, directory, runID, grant.PlanDigest)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
	}
	portalRef, bound, err := s.finalizationPortalRef(ctx, runID, grant)
	if err != nil || !bound {
		if err != nil {
			return false, err
		}
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
	}
	if candidate == "" {
		candidate = l0.GitOID(progress.Head)
	}
	oids, err := s.finalizationOIDs(ctx, portalRef, run, grant, progress, candidate)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
	}
	format, baseOID, candidateOID := oids.format, oids.base, oids.candidate
	step, round := progress.Committed, committedRound(progress)
	baseExport, err := s.cfg.Broker.ExportBase(ctx, portalRef, baseOID, discardTreeSink{})
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	candidateExport, err := s.cfg.Broker.ExportBase(ctx, portalRef, candidateOID, discardTreeSink{})
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	if !merge && (progress.Tree == "" || string(candidateExport.TreeOID) != progress.Tree) {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonValidationFailed, grant, nil)
	}
	changes, err := l0.DiffTrees(baseExport.Manifest, candidateExport.Manifest)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	basePaths := manifestFilePaths(baseExport.Manifest)
	approved := approvedPlanPaths(plan)
	if tamperErr := l0.CheckProtectedPaths(basePaths, changes, approved); tamperErr != nil {
		return s.parkTamper(ctx, runID, grant, progress, basePaths, changes, approved)
	}
	handled, err := s.executeValidationTree(ctx, validationTreeRun{
		runID: runID, grant: grant, progress: progress, fixLoop: merge, portalRef: portalRef,
		baseOID: baseOID, candidateOID: candidateOID, basePaths: basePaths,
		approved: approved, format: format, cfg: runCfg,
	})
	if handled || err != nil {
		return handled, err
	}
	if !merge {
		return true, s.transitionVerifyingToAwaitingIntegration(ctx, runID, directory)
	}
	return s.mergeFinalizedPlan(ctx, finalizationMerge{
		runID: runID, grant: grant, progress: progress, run: run, directory: directory,
		portalRef: portalRef, baseOID: baseOID, candidateOID: candidateOID,
		step: step, round: round, provided: provided,
	})
}

type finalizationMerge struct {
	runID        leaf.RunID
	grant        schemas.ApprovalGrant
	progress     l1.StepProgress
	run          schemas.Run
	directory    *l1.RunDirectory
	portalRef    broker.PortalRef
	baseOID      l0.GitOID
	candidateOID l0.GitOID
	step         int
	round        int
	provided     l1.EffectIntentReceipt
}

func (s *StepScheduler) mergeFinalizedPlan(
	ctx context.Context, m finalizationMerge,
) (bool, error) {
	receipt, found, err := s.finalMergeReceipt(ctx, m.runID, m.progress, m.provided)
	if err != nil {
		return false, err
	}
	if !found {
		return true, s.cfg.Parks.ParkStepRun(ctx, m.runID, parkReasonEffectReconciliation, m.grant, nil)
	}
	intent, intentDigest, err := loadFinalEffectIntent(
		ctx, m.directory, m.runID, m.step, m.round, receipt,
	)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, m.runID, parkReasonEffectReconciliation, m.grant, nil)
	}
	result, mergeErr := s.cfg.Broker.MergeLocal(ctx, broker.LocalMergeRequest{
		RunID: m.runID, Portal: m.portalRef, BaseRef: m.run.Repository.BaseRef,
		ExpectedBase: m.baseOID, Candidate: m.candidateOID,
		Step: m.step, Round: m.round, Intent: intent, IntentDigest: intentDigest,
		IntentReceipt: receipt,
	})
	if mergeErr != nil {
		return s.handleMergeError(ctx, m.runID, m.grant, m.progress, m.run, m.baseOID, mergeErr)
	}
	s.cfg.Logger.Info(RecordCASMerged,
		fieldRunID, string(m.runID), fieldTraceIDValue, string(m.runID),
		fieldStep, m.step, fieldRound, m.round,
		fieldTargetRef, result.TargetRef, fieldCommit, string(result.Commit))
	if err := s.markRunIntegrated(ctx, m.runID, m.directory); err != nil {
		return false, err
	}
	return true, nil
}

func (s *StepScheduler) handleMergeError(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, run schemas.Run, expected l0.GitOID, mergeErr error,
) (bool, error) {
	if errors.Is(mergeErr, broker.ErrBaseMoved) {
		return s.parkBaseMoved(ctx, runID, grant, progress, run, expected, mergeErr)
	}
	if isFinalizationOutcomeUnknown(mergeErr) {
		return s.parkFinalizationOutcomeUnknown(ctx, runID, grant, progress, run, expected)
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonEffectFailed, grant, nil)
}

type validationTreeRun struct {
	runID        leaf.RunID
	grant        schemas.ApprovalGrant
	progress     l1.StepProgress
	fixLoop      bool
	portalRef    broker.PortalRef
	baseOID      l0.GitOID
	candidateOID l0.GitOID
	basePaths    []string
	approved     []string
	format       l0.GitObjectFormat
	cfg          schemas.RunCommandConfig
}

//nolint:gocognit,gocyclo // The validation tree lifecycle checks export, restore, handover, reclaim and cleanup.
func (s *StepScheduler) executeValidationTree(
	ctx context.Context, run validationTreeRun,
) (handled bool, retErr error) {
	treeID, err := s.cfg.NewID()
	if err != nil {
		return false, err
	}
	tree, err := s.cfg.ValidatorTrees.PrepareValidationTree(ctx, treeID, run.runID)
	if err != nil || tree == nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, run.runID, parkReasonExportFailed, run.grant, nil)
	}
	released := false
	handoverAttempted := false
	defer func() {
		if released {
			return
		}
		if handoverAttempted {
			if reclaimErr := tree.Reclaim(context.WithoutCancel(ctx)); reclaimErr != nil {
				s.logValidationReclaimFailed(run.runID, reclaimErr)
				if retErr == nil && !handled {
					handled, retErr = false, reclaimErr
				}
			}
		}
		if cleanupErr := tree.Release(); cleanupErr != nil {
			s.logValidationCleanupFailed(run.runID, cleanupErr)
			if retErr == nil && !handled {
				handled, retErr = false, cleanupErr
			}
		}
	}()
	if _, err = s.cfg.Broker.ExportBase(ctx, run.portalRef, run.candidateOID, tree.CandidateSink()); err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, run.runID, parkReasonExportFailed, run.grant, nil)
	}
	if restoreErr := s.restoreProtectedBase(
		ctx, run.portalRef, run.baseOID, tree, run.basePaths, run.approved,
	); restoreErr != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, run.runID, parkReasonExportFailed, run.grant, nil)
	}
	handoverAttempted = true
	if handOverErr := tree.HandOver(ctx); handOverErr != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, run.runID, parkReasonExportFailed, run.grant, nil)
	}
	failed, passErr := s.runPass1Validator(ctx, run, tree)
	reclaimErr := tree.Reclaim(context.WithoutCancel(ctx))
	if reclaimErr == nil {
		handoverAttempted = false
	} else {
		s.logValidationReclaimFailed(run.runID, reclaimErr)
	}
	if failed || passErr != nil {
		return failed, passErr
	}
	if reclaimErr != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, run.runID, parkReasonExportFailed, run.grant, nil)
	}
	releaseErr := tree.Release()
	released = true
	if releaseErr != nil {
		s.logValidationCleanupFailed(run.runID, releaseErr)
		return false, releaseErr
	}
	return false, nil
}

func isFinalizationOutcomeUnknown(err error) bool {
	return errors.Is(err, broker.ErrCommitOutcomeUnknown) ||
		errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func (s *StepScheduler) finalizationPortalRef(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
) (broker.PortalRef, bool, error) {
	binding, found, err := s.cfg.Portals.RunPortalBinding(ctx, runID)
	if err != nil || !found || !bindingMatchesGrant(binding, grant) {
		return broker.PortalRef{}, false, err
	}
	return broker.PortalRef{
		Alias: binding.Alias, Generation: binding.Generation, RepositoryID: binding.RepositoryID,
	}, true, nil
}

type finalizationOIDSet struct {
	format    l0.GitObjectFormat
	base      l0.GitOID
	candidate l0.GitOID
}

func (s *StepScheduler) finalizationOIDs(
	ctx context.Context, portalRef broker.PortalRef, run schemas.Run,
	grant schemas.ApprovalGrant, progress l1.StepProgress, candidate l0.GitOID,
) (finalizationOIDSet, error) {
	git, err := s.cfg.Git.Git(portalRef)
	if err != nil || git == nil {
		return finalizationOIDSet{}, errors.New("git unavailable")
	}
	format, err := git.ObjectFormat(ctx, portalRef)
	if err != nil {
		return finalizationOIDSet{}, err
	}
	if grant.BaseRevision != run.Repository.BaseSHA {
		return finalizationOIDSet{}, errors.New("base revision mismatch")
	}
	baseOID, err := finalizationBaseOID(format, run.Repository.BaseSHA, grant.BaseRevision, progress)
	if err != nil {
		return finalizationOIDSet{}, err
	}
	candidateOID, err := l0.ParseGitOID(format, string(candidate))
	if err != nil || candidateOID == l0.ZeroGitOID(format) {
		return finalizationOIDSet{}, errors.New("candidate oid invalid")
	}
	return finalizationOIDSet{format: format, base: baseOID, candidate: candidateOID}, nil
}

// finalizationBaseOID returns the trusted base commit of one run. A real request admission writes the
// null placeholder as BaseSHA; the earliest exported base commit in durable progress binds that
// placeholder for every later step.
func finalizationBaseOID(
	format l0.GitObjectFormat, baseRevision, grantRevision string, progress l1.StepProgress,
) (l0.GitOID, error) {
	placeholder := strings.Repeat("0", zeroRevisionLength)
	if baseRevision == placeholder || baseRevision == string(l0.ZeroGitOID(format)) {
		baseOID, err := l0.ParseGitOID(format, progress.RunBase)
		if err != nil || baseOID == l0.ZeroGitOID(format) {
			return "", errors.New("run base oid invalid")
		}
		return baseOID, nil
	}
	baseOID, err := l0.ParseGitOID(format, baseRevision)
	if err != nil || baseOID == l0.ZeroGitOID(format) {
		return "", errors.New("base oid invalid")
	}
	grantBase, err := l0.ParseGitOID(format, grantRevision)
	if err != nil || grantBase != baseOID {
		return "", errors.New("grant base mismatch")
	}
	return baseOID, nil
}

func readPlanForFinalization(
	ctx context.Context, revisions l1.PlanRevisionReader, directory *l1.RunDirectory,
	runID leaf.RunID, digest leaf.Digest,
) (schemas.Plan, error) {
	active, err := resolveActivePlan(ctx, revisions, directory, runID)
	if err != nil {
		return schemas.Plan{}, err
	}
	if active.digest != digest {
		return schemas.Plan{}, errors.New("plan digest mismatch")
	}
	plan, err := schemas.DecodePlan(active.raw, schemas.DefaultLimits())
	if err != nil {
		return schemas.Plan{}, errors.New("plan invalid")
	}
	if err := l0.ValidateCoreExecutionPlan(plan); err != nil {
		return schemas.Plan{}, err
	}
	if !plan.Steps.IsSet() || len(plan.Steps.Value) == 0 {
		return schemas.Plan{}, errors.New("plan invalid")
	}
	return plan, nil
}

func loadFinalEffectIntent(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
	step, round int, receipt l1.EffectIntentReceipt,
) (schemas.EffectIntent, leaf.Digest, error) {
	effectID, err := l1.EffectID(runID, step, round)
	if err != nil {
		return schemas.EffectIntent{}, "", err
	}
	if receipt.RunID != runID || receipt.EffectID != effectID {
		return schemas.EffectIntent{}, "", errors.New("effect receipt mismatch")
	}
	if _, digestErr := leaf.ParseDigest(string(receipt.IntentDigest)); digestErr != nil {
		return schemas.EffectIntent{}, "", digestErr
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
	if err != nil {
		return schemas.EffectIntent{}, "", err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.EffectIntent{}, "", err
	}
	digest := PlanReplyDigest(raw)
	if digest != receipt.IntentDigest {
		return schemas.EffectIntent{}, "", errors.New("effect intent digest mismatch")
	}
	intent, err := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
	if err != nil || intent.RunID != runID || intent.EffectID != effectID {
		return schemas.EffectIntent{}, "", errors.New("effect intent invalid")
	}
	operationID, err := l1.OperationID(runID, step, round)
	if err != nil || intent.OperationID != operationID || receipt.OperationID != string(operationID) {
		return schemas.EffectIntent{}, "", errors.New("effect intent operation mismatch")
	}
	return intent, digest, nil
}

func manifestFilePaths(manifest l0.TreeManifest) []string {
	paths := make([]string, 0, len(manifest.Entries))
	for _, entry := range manifest.Entries {
		if entry.Kind != l0.TreeEntryKindDir {
			paths = append(paths, entry.Path)
		}
	}
	slices.Sort(paths)
	return paths
}

func approvedPlanPaths(plan schemas.Plan) []string {
	approved := map[string]struct{}{}
	if plan.Steps.IsSet() {
		for _, step := range plan.Steps.Value {
			scope, err := l0.StepScopeOf(step)
			if err != nil {
				continue
			}
			for _, path := range scope.Paths {
				approved[path] = struct{}{}
			}
		}
	}
	paths := make([]string, 0, len(approved))
	for path := range approved {
		paths = append(paths, path)
	}
	slices.Sort(paths)
	return paths
}

func protectedPathsOf(basePaths, approved []string) map[string]struct{} {
	protected := map[string]struct{}{}
	for _, path := range basePaths {
		if l0.CheckProtectedPaths([]string{path},
			[]l0.TreeChange{{Path: path, Op: l0.TreeChangeModify}}, approved) != nil {
			protected[path] = struct{}{}
		}
	}
	return protected
}

func tamperedPaths(
	basePaths []string, changes []l0.TreeChange, approved []string,
) (reported []string, total int) {
	paths := make([]string, 0)
	for _, change := range changes {
		if l0.CheckProtectedPaths(basePaths, []l0.TreeChange{change}, approved) != nil {
			paths = append(paths, change.Path)
		}
	}
	slices.Sort(paths)
	total = len(paths)
	if len(paths) > tamperPathReportLimit {
		paths = paths[:tamperPathReportLimit]
	}
	return paths, total
}

type tamperParkRequest struct {
	RunID     leaf.RunID
	Grant     schemas.ApprovalGrant
	Step      int
	Round     int
	BasePaths []string
	Changes   []l0.TreeChange
	Approved  []string
}

func (s *StepScheduler) parkTamper(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, basePaths []string, changes []l0.TreeChange, approved []string,
) (bool, error) {
	if err := appendTamperParked(ctx, s.cfg.ExecutionRuntime, s.cfg.Parks, tamperParkRequest{
		RunID: runID, Grant: grant, Step: progress.Committed, Round: committedRound(progress),
		BasePaths: basePaths, Changes: changes, Approved: approved,
	}); err != nil {
		return false, err
	}
	return true, nil
}

func appendTamperParked(
	ctx context.Context, rt ExecutionRuntime, parks *ParkWriter, req tamperParkRequest,
) error {
	paths, total := tamperedPaths(req.BasePaths, req.Changes, req.Approved)
	payload := tamperParkedPayload{
		RunID: req.RunID, TraceID: string(req.RunID), Step: req.Step,
		Round: req.Round, Reason: parkReasonTamperRule,
		PathCount: total, Paths: paths,
	}
	if err := appendExecutionRow(ctx, rt.Journal, rt.Clock, rt.NewID, req.RunID,
		EventTamperParked, payload); err != nil {
		return err
	}
	rt.Logger.Warn(RecordTamperParked,
		fieldRunID, string(req.RunID), fieldTraceIDValue, string(req.RunID),
		fieldStep, req.Step, fieldRound, req.Round,
		fieldReasonCode, parkReasonTamperRule, fieldPathCount, total, fieldPaths, paths)
	return parks.ParkStepRun(ctx, req.RunID, parkReasonTamperRule, req.Grant, nil)
}

func (s *StepScheduler) restoreProtectedBase(
	ctx context.Context, portalRef broker.PortalRef, base l0.GitOID,
	tree ValidationTree, basePaths, approved []string,
) error {
	protected := protectedPathsOf(basePaths, approved)
	if len(protected) == 0 {
		return nil
	}
	sink := filteredTreeSink{inner: tree.BaseSink(), paths: protected}
	_, err := s.cfg.Broker.ExportBase(ctx, portalRef, base, sink)
	return err
}

func (s *StepScheduler) runPass1Validator(
	ctx context.Context, run validationTreeRun, tree ValidationTree,
) (bool, error) {
	runID, grant, progress, format := run.runID, run.grant, run.progress, run.format
	commandID, err := s.cfg.NewID()
	if err != nil {
		return false, err
	}
	spec := CommandRunSpec{
		CommandID: commandID,
		Command:   []string{pass1ValidatorProgram, pass1ValidatorTestArg, pass1ValidatorPackage},
		WorkRoot:  tree.WorkRoot(), WorkDir: tree.WorkDir(),
		DepsRoot: tree.DepsRoot(), DepsDir: tree.DepsDir(),
		WorkReadOnly: true, Config: run.cfg,
	}
	result, runErr := s.cfg.CommandRunner.RunCommand(ctx, spec)
	if runErr == nil && result.ExitCode == 0 {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	round := committedRound(progress)
	attrs := []any{
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, round,
		fieldExitCode, result.ExitCode, fieldTruncated, result.Truncated,
		fieldObjectFormat, string(format),
		fieldStdout, boundedLogText(result.Stdout, pass1OutputLogMaxBytes),
		fieldStderr, boundedLogText(result.Stderr, pass1OutputLogMaxBytes),
	}
	if runErr != nil {
		attrs = append(attrs, fieldFinalizationError,
			boundedLogText(runErr.Error(), pass1ErrorLogMaxBytes))
	}
	s.cfg.Logger.Warn(RecordPass1Failed, attrs...)
	if run.fixLoop {
		return s.handleFixIteration(ctx, runID, grant, progress.Committed, round, parkReasonValidationFailed)
	}
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonValidationFailed, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
}

// handleFixIteration folds the run fix count from committed journal rows and either schedules one repair or
// parks the run at the fixed F7 cap with fix_limit.
func (s *StepScheduler) handleFixIteration(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant, step, round int, reason string,
) (bool, error) {
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return false, err
	}
	if !l0.FixIterationAllowed(progress.FixIterations) {
		s.clearRepair(runID)
		if parkErr := s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonFixLimit, grant, nil); parkErr != nil {
			return false, parkErr
		}
		return true, nil
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventExecutionStepFailed, executionStepFailedPayload{
			RunID: runID, Step: step, Round: round, Reason: reason,
		}); err != nil {
		return false, err
	}
	s.requestRepair(ctx, runID)
	return true, nil
}

func boundedLogText(raw string, limit int) string {
	if len(raw) <= limit {
		return raw
	}
	cut := limit
	for cut > 0 && !utf8.ValidString(raw[:cut]) {
		cut--
	}
	return raw[:cut] + "..."
}

func (s *StepScheduler) finalMergeReceipt(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress,
	provided l1.EffectIntentReceipt,
) (l1.EffectIntentReceipt, bool, error) {
	if provided.RunID != "" && provided.EffectID != "" {
		return provided, true, nil
	}
	round := committedRound(progress)
	if s.cfg.Receipts == nil || progress.Committed <= 0 || round <= 0 {
		return l1.EffectIntentReceipt{}, false, nil
	}
	effectID, err := l1.EffectID(runID, progress.Committed, round)
	if err != nil {
		return l1.EffectIntentReceipt{}, false, err
	}
	return s.cfg.Receipts.EffectIntentReceipt(ctx, runID, effectID)
}

func (s *StepScheduler) parkBaseMoved(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, run schemas.Run, expected l0.GitOID, mergeErr error,
) (bool, error) {
	targetRef := "refs/heads/" + run.Repository.BaseRef
	observed := ""
	moved, ok := errors.AsType[*broker.BaseMovedError](mergeErr)
	if ok {
		targetRef = moved.TargetRef
		observed = string(moved.Observed)
	}
	round := committedRound(progress)
	payload := casRejectedPayload{
		RunID: runID, TraceID: string(runID), Step: progress.Committed, Round: round,
		TargetRef: targetRef, ExpectedBaseSHA: string(expected), ObservedRefSHA: observed,
		Reason: parkReasonBaseMoved,
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventCASRejected, payload); err != nil {
		return false, err
	}
	s.cfg.Logger.Warn(RecordCASRejected,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, round,
		fieldTargetRef, targetRef, fieldExpectedBaseSHA, string(expected),
		fieldObservedRefSHA, observed, fieldReasonCode, parkReasonBaseMoved)
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonBaseMoved, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
}

func (s *StepScheduler) parkFinalizationOutcomeUnknown(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, run schemas.Run, expected l0.GitOID,
) (bool, error) {
	targetRef := "refs/heads/" + run.Repository.BaseRef
	round := committedRound(progress)
	payload := casOutcomeUnknownPayload{
		RunID: runID, TraceID: string(runID), Step: progress.Committed, Round: round,
		TargetRef: targetRef, ExpectedBaseSHA: string(expected), Reason: parkReasonOutcomeUnknown,
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventCASOutcomeUnknown, payload); err != nil {
		return false, err
	}
	s.cfg.Logger.Warn(RecordCASOutcomeUnknown,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, round,
		fieldTargetRef, targetRef, fieldExpectedBaseSHA, string(expected),
		fieldReasonCode, parkReasonOutcomeUnknown)
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonEffectReconciliation, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
}

func (s *StepScheduler) logValidationCleanupFailed(runID leaf.RunID, err error) {
	s.cfg.Logger.Warn(RecordValidationCleanupFailed,
		fieldRunID, string(runID), fieldReasonCode, "release_failed",
		fieldFinalizationError, boundedLogText(err.Error(), pass1ErrorLogMaxBytes))
}

func (s *StepScheduler) logValidationReclaimFailed(runID leaf.RunID, err error) {
	s.cfg.Logger.Warn(RecordValidationCleanupFailed,
		fieldRunID, string(runID), fieldReasonCode, "reclaim_failed",
		fieldFinalizationError, boundedLogText(err.Error(), pass1ErrorLogMaxBytes))
}

func (s *StepScheduler) transitionVerifyingToAwaitingIntegration(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
) error {
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return err
	}
	digest := PlanReplyDigest(raw)
	_, err = s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		state, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil {
			return foldErr
		}
		if state == leaf.RunStateAwaitingIntegrationApproval {
			return nil
		}
		if state != leaf.RunStateVerifying {
			return errRecoveryStateMismatch
		}
		event, transitionErr := l0.TransitionRunState(
			runID, digest, events, leaf.RunStateAwaitingIntegrationApproval,
		)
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
	return err
}

func (s *StepScheduler) markRunIntegrated(
	ctx context.Context, runID leaf.RunID, directory *l1.RunDirectory,
) error {
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return err
	}
	digest := PlanReplyDigest(raw)
	_, err = s.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, readErr := tx.RunEvents(runID)
		if readErr != nil {
			return readErr
		}
		state, foldErr := l0.FoldRunState(runID, events)
		if foldErr != nil {
			return foldErr
		}
		if state == leaf.RunStateIntegrated {
			return nil
		}
		entries, entryErr := s.integrationEntries(runID, digest, state, events)
		if entryErr != nil {
			return entryErr
		}
		return tx.AppendFactoryEvents(runID, entries)
	})
	return err
}

func (s *StepScheduler) integrationEntries(
	runID leaf.RunID, digest leaf.Digest, state leaf.RunState, events []schemas.FactoryEvent,
) ([]l1.FactoryJournalEntry, error) {
	targets, err := integrationTargets(state)
	if err != nil {
		return nil, err
	}
	entries := make([]l1.FactoryJournalEntry, 0, len(targets))
	for _, target := range targets {
		event, transitionErr := l0.TransitionRunState(runID, digest, events, target)
		if transitionErr != nil {
			return nil, transitionErr
		}
		events = append(events, event)
		id, idErr := s.cfg.NewID()
		if idErr != nil {
			return nil, idErr
		}
		entries = append(entries, l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: id, TraceID: string(runID), Actor: handoffActor, Timestamp: s.cfg.Clock(),
			},
			Event: event,
		})
	}
	return entries, nil
}

func integrationTargets(state leaf.RunState) ([]leaf.RunState, error) {
	path := []leaf.RunState{
		leaf.RunStateAwaitingIntegrationApproval, leaf.RunStateIntegrating, leaf.RunStateIntegrated,
	}
	switch state {
	case leaf.RunStateExecuting:
		return append([]leaf.RunState{leaf.RunStateVerifying}, path...), nil
	case leaf.RunStateVerifying:
		return path, nil
	case leaf.RunStateAwaitingIntegrationApproval:
		return path[1:], nil
	case leaf.RunStateIntegrating:
		return []leaf.RunState{leaf.RunStateIntegrated}, nil
	default:
		return nil, fmt.Errorf("cannot integrate run state %q", state)
	}
}
