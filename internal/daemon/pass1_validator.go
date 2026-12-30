package daemon

import (
	"context"
	"errors"
	"fmt"
	"slices"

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
	// RecordTamperParked names the warn log record of one F12 tamper park.
	RecordTamperParked = "execution.tamper_parked"
	// RecordCASRejected names the warn log record of one local CAS merge refusal.
	RecordCASRejected = "execution.cas_rejected"
	// RecordPass1Failed names the warn log record of one failed Pass-1 validation.
	RecordPass1Failed = "execution.pass1_failed"

	parkReasonTamperRule       = "tamper_rule"
	parkReasonValidationFailed = "validation_failed"
	parkReasonBaseMoved        = "base_moved"

	pass1ValidatorProgram = "go"
	pass1ValidatorTestArg = "test"
	pass1ValidatorPackage = "./..."
	tamperPathReportLimit = 20
	fieldTargetRef        = "target_ref"
	fieldExpectedBaseSHA  = "expected_base_sha"
	fieldObservedRefSHA   = "observed_ref_sha"
	fieldPaths            = "paths"
	fieldObjectFormat     = "object_format"
)

// ValidationTree is a fresh host-side validation tree for one Pass-1 container run.
type ValidationTree interface {
	WorkRoot() string
	WorkDir() string
	DepsRoot() string
	DepsDir() string
	CandidateSink() broker.BaseTreeSink
	BaseSink() broker.BaseTreeSink
	Release() error
}

// ValidationTreeFactory prepares one fresh host-side validation tree.
type ValidationTreeFactory interface {
	PrepareValidationTree(ctx context.Context, validationID string) (ValidationTree, error)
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

//nolint:gocognit,gocyclo // Finalization checks binding, F12, Pass-1 validation and CAS in order.
func (s *StepScheduler) finalizePlanRun(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, candidate l0.GitOID, provided l1.EffectIntentReceipt,
) (bool, error) {
	gate, err := s.openPortal(ctx, runID, grant, progress)
	if err != nil || gate == portalClosed {
		if err != nil {
			return false, err
		}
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
	plan, err := readPlanForFinalization(ctx, directory)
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
	oids, err := s.finalizationOIDs(ctx, portalRef, run, progress, candidate)
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, PlanReasonApprovalBindingMissing, grant, nil)
	}
	format, baseOID, candidateOID := oids.format, oids.base, oids.candidate
	runCfg, pass1Enabled := s.pass1Config()
	baseExport, err := s.cfg.Broker.ExportBase(ctx, portalRef, baseOID, discardTreeSink{})
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	candidateExport, err := s.cfg.Broker.ExportBase(ctx, portalRef, candidateOID, discardTreeSink{})
	if err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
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
	if !pass1Enabled {
		return false, nil
	}
	treeID, err := s.cfg.NewID()
	if err != nil {
		return false, err
	}
	tree, err := s.cfg.ValidatorTrees.PrepareValidationTree(ctx, treeID)
	if err != nil || tree == nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	defer func() { _ = tree.Release() }()
	if _, err = s.cfg.Broker.ExportBase(ctx, portalRef, candidateOID, tree.CandidateSink()); err != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	if restoreErr := s.restoreProtectedBase(ctx, portalRef, baseOID, tree, basePaths, approved); restoreErr != nil {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonExportFailed, grant, nil)
	}
	failed, passErr := s.runPass1Validator(ctx, runID, grant, progress, tree, runCfg, format)
	if failed || passErr != nil {
		return failed, passErr
	}
	receipt, found, err := s.finalMergeReceipt(ctx, runID, progress, provided)
	if err != nil {
		return false, err
	}
	if !found {
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonEffectReconciliation, grant, nil)
	}
	_, mergeErr := s.cfg.Broker.MergeLocal(ctx, broker.LocalMergeRequest{
		RunID: runID, Portal: portalRef, BaseRef: run.Repository.BaseRef,
		ExpectedBase: baseOID, Candidate: candidateOID, IntentReceipt: receipt,
	})
	if mergeErr != nil {
		if errors.Is(mergeErr, broker.ErrBaseMoved) {
			return s.parkBaseMoved(ctx, runID, grant, progress, run, baseOID, mergeErr)
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, s.cfg.Parks.ParkStepRun(ctx, runID, parkReasonEffectFailed, grant, nil)
	}
	if err := s.markRunIntegrated(ctx, runID, directory); err != nil {
		return false, err
	}
	return true, nil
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
	progress l1.StepProgress, candidate l0.GitOID,
) (finalizationOIDSet, error) {
	git, err := s.cfg.Git.Git(portalRef)
	if err != nil || git == nil {
		return finalizationOIDSet{}, errors.New("git unavailable")
	}
	format, err := git.ObjectFormat(ctx, portalRef)
	if err != nil {
		return finalizationOIDSet{}, err
	}
	baseSQL := progress.ExportedBase
	if baseSQL == "" {
		baseSQL = run.Repository.BaseSHA
	}
	baseOID, err := l0.ParseGitOID(format, baseSQL)
	if err != nil || baseOID == l0.ZeroGitOID(format) {
		return finalizationOIDSet{}, errors.New("base oid invalid")
	}
	candidateText := string(candidate)
	if candidateText == "" {
		candidateText = progress.Head
	}
	candidateOID, err := l0.ParseGitOID(format, candidateText)
	if err != nil || candidateOID == l0.ZeroGitOID(format) {
		return finalizationOIDSet{}, errors.New("candidate oid invalid")
	}
	return finalizationOIDSet{format: format, base: baseOID, candidate: candidateOID}, nil
}

func readPlanForFinalization(ctx context.Context, directory *l1.RunDirectory) (schemas.Plan, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, PlanSlotItem)
	if err != nil {
		return schemas.Plan{}, err
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.Plan{}, err
	}
	plan, err := schemas.DecodePlan(raw, schemas.DefaultLimits())
	if err != nil || !plan.Steps.IsSet() || len(plan.Steps.Value) == 0 {
		return schemas.Plan{}, errors.New("plan invalid")
	}
	return plan, nil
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

func tamperedPaths(basePaths []string, changes []l0.TreeChange, approved []string) []string {
	paths := make([]string, 0)
	for _, change := range changes {
		if l0.CheckProtectedPaths(basePaths, []l0.TreeChange{change}, approved) != nil {
			paths = append(paths, change.Path)
		}
	}
	slices.Sort(paths)
	if len(paths) > tamperPathReportLimit {
		paths = paths[:tamperPathReportLimit]
	}
	return paths
}

func (s *StepScheduler) parkTamper(
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, basePaths []string, changes []l0.TreeChange, approved []string,
) (bool, error) {
	paths := tamperedPaths(basePaths, changes, approved)
	payload := tamperParkedPayload{
		RunID: runID, TraceID: string(runID), Step: progress.Committed,
		Round: progress.Round, Reason: parkReasonTamperRule,
		PathCount: len(paths), Paths: paths,
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventTamperParked, payload); err != nil {
		return false, err
	}
	s.cfg.Logger.Warn(RecordTamperParked,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, progress.Round,
		fieldReasonCode, parkReasonTamperRule, fieldPathCount, len(paths), fieldPaths, paths)
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonTamperRule, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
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
	ctx context.Context, runID leaf.RunID, grant schemas.ApprovalGrant,
	progress l1.StepProgress, tree ValidationTree, cfg schemas.RunCommandConfig, format l0.GitObjectFormat,
) (bool, error) {
	commandID, err := s.cfg.NewID()
	if err != nil {
		return false, err
	}
	spec := CommandRunSpec{
		CommandID: commandID,
		Command:   []string{pass1ValidatorProgram, pass1ValidatorTestArg, pass1ValidatorPackage},
		WorkRoot:  tree.WorkRoot(), WorkDir: tree.WorkDir(),
		DepsRoot: tree.DepsRoot(), DepsDir: tree.DepsDir(),
		WorkReadOnly: true, Config: cfg,
	}
	result, runErr := s.cfg.CommandRunner.RunCommand(ctx, spec)
	if runErr == nil && result.ExitCode == 0 {
		return false, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	s.cfg.Logger.Warn(RecordPass1Failed,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, progress.Round,
		fieldExitCode, result.ExitCode, fieldTruncated, result.Truncated,
		fieldObjectFormat, string(format))
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonValidationFailed, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
}

func (s *StepScheduler) finalMergeReceipt(
	ctx context.Context, runID leaf.RunID, progress l1.StepProgress,
	provided l1.EffectIntentReceipt,
) (l1.EffectIntentReceipt, bool, error) {
	if provided.RunID != "" && provided.EffectID != "" {
		return provided, true, nil
	}
	if s.cfg.Receipts == nil || progress.Committed <= 0 || progress.Round <= 0 {
		return l1.EffectIntentReceipt{}, false, nil
	}
	effectID, err := l1.EffectID(runID, progress.Committed, progress.Round)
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
	payload := casRejectedPayload{
		RunID: runID, TraceID: string(runID), Step: progress.Committed, Round: progress.Round,
		TargetRef: targetRef, ExpectedBaseSHA: string(expected), ObservedRefSHA: observed,
		Reason: parkReasonBaseMoved,
	}
	if err := appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID,
		EventCASRejected, payload); err != nil {
		return false, err
	}
	s.cfg.Logger.Warn(RecordCASRejected,
		fieldRunID, string(runID), fieldTraceIDValue, string(runID),
		fieldStep, progress.Committed, fieldRound, progress.Round,
		fieldTargetRef, targetRef, fieldExpectedBaseSHA, string(expected),
		fieldObservedRefSHA, observed, fieldReasonCode, parkReasonBaseMoved)
	if err := s.cfg.Parks.ParkStepRun(
		ctx, runID, parkReasonBaseMoved, grant, nil,
	); err != nil {
		return false, err
	}
	return true, nil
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
