package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Execution step journal actions.
const (
	// EventExecutionBaseExported records one verified base export into the work tree.
	EventExecutionBaseExported = "execution.base.exported"
	// EventExecutionStepStarted records one launched execute-step attempt.
	EventExecutionStepStarted = "execution.step.started"
	// EventExecutionStepFailed records one bounded execute-step failure.
	EventExecutionStepFailed = "execution.step.failed"
)

const (
	minExecutionIterations     = 1
	maxExecutionIterations     = 100
	executionMillisPerSec      = 1000
	selectionNone              = ""
	zeroRevisionLength         = 40
	stepResultOutcomeCompleted = "completed"
)

// ErrExecutionConfig reports a persisted execution configuration that has no valid core task.
var ErrExecutionConfig = errors.New("execution_config_invalid")

// PortalGitResolver returns the trusted Git port of one active portal binding.
type PortalGitResolver interface {
	Git(ref broker.PortalRef) (broker.PortalGit, error)
}

// BrokerPort is the broker base-export contract of the executor.
type BrokerPort interface {
	ExportBase(
		ctx context.Context, ref broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
	) (l0.BaseExport, error)
}

// StepOutcome carries the retained workspace of one finished core step attempt.
type StepOutcome struct {
	Base          l0.BaseExport
	Candidate     l0.TreeManifest
	ScopeDecision l0.ScopeDecision
	Changes       []l0.TreeChange
	Quarantined   bool
	RefusalReason string
	AdvisoryFiles []string
	Iterations    int
	ToolCalls     int
	Outcome       string
	AttemptID     string
	Round         int
	Held          bool
	Result        attempt.StepResult
	RefusedCalls  []attempt.RefusedCall
	Workspace     AttemptWorkspace
	Proof         attempt.RemovalProof
}

// StepExecutor runs one approved core plan step.
type StepExecutor interface {
	ExecuteStep(ctx context.Context, run leaf.RunID, step int, grant schemas.ApprovalGrant) (StepOutcome, error)
}

// StepExecutorConfig carries the executor dependencies.
type StepExecutorConfig struct {
	ExecutionRuntime
	Parks             *ParkWriter
	Progress          l1.StepProgressReader
	Approvals         l1.ApprovalReader
	Git               PortalGitResolver
	Broker            BrokerPort
	Attempts          *AttemptCoordinator
	Blueprints        l1.BlueprintSource
	Config            PlanningConfigSource
	ProviderSelection l0.ProviderSelection
	Image             string
}

type stepExecutor struct {
	cfg StepExecutorConfig
}

// NewStepExecutor validates the startup image, provider selection and dependencies.
func NewStepExecutor(cfg StepExecutorConfig) (*stepExecutor, error) {
	if cfg.Parks == nil || attempt.ValidateImageDigest(cfg.Image) != nil ||
		!supportedExecutionProvider(cfg.ProviderSelection.Provider) ||
		!hasExecutionDependencies(cfg) {
		return nil, ErrInvalidStartup
	}
	cfg.ExecutionRuntime = cfg.withDefaultLogger()
	return &stepExecutor{cfg: cfg}, nil
}

func supportedExecutionProvider(provider leaf.ProviderType) bool {
	return provider == leaf.ProviderMock || provider == leaf.ProviderOpenAIChat
}

func hasExecutionDependencies(cfg StepExecutorConfig) bool {
	return cfg.valid(false) && cfg.Progress != nil && cfg.Approvals != nil &&
		cfg.Git != nil && cfg.Broker != nil && cfg.Attempts != nil &&
		cfg.Blueprints != nil && cfg.Config != nil
}

type executionBinding struct {
	run        schemas.Run
	plan       schemas.Plan
	step       schemas.PlanStep
	grant      schemas.ApprovalGrant
	blueprint  l1.LoadedBlueprint
	objective  string
	alias      string
	planDigest leaf.Digest
}

type executionBindingError struct{ reason string }

func (e *executionBindingError) Error() string { return e.reason }

type executionBaseExportedPayload struct {
	RunID        leaf.RunID `json:"run_id"`
	Step         int        `json:"step"`
	Round        int        `json:"round"`
	Commit       string     `json:"commit"`
	ObjectFormat string     `json:"object_format"`
	Entries      int        `json:"entries"`
	Bytes        int64      `json:"bytes"`
}

type executionStepStartedPayload struct {
	RunID      leaf.RunID `json:"run_id"`
	Step       int        `json:"step"`
	Round      int        `json:"round"`
	AttemptID  string     `json:"attempt_id"`
	BaseCommit string     `json:"base_commit"`
}

type executionStepFailedPayload struct {
	RunID  leaf.RunID `json:"run_id"`
	Step   int        `json:"step"`
	Round  int        `json:"round"`
	Reason string     `json:"reason"`
}

// ExecuteStep prepares, exports, runs and inspects one core plan step attempt.
func (s *stepExecutor) ExecuteStep(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
) (StepOutcome, error) {
	if s == nil {
		return StepOutcome{}, ErrInvalidStartup
	}
	snapshot := s.cfg.Config.Current()
	runCtx, parkReason, err := s.prepareRunContext(
		ctx, runID, step, grant, snapshot,
	)
	if err != nil {
		return StepOutcome{}, err
	}
	if parkReason != "" {
		if parkReason == AttemptReasonAttemptTimeout {
			if journalErr := s.appendStepFailed(
				ctx, runID, step, runCtx.round, parkReason,
			); journalErr != nil {
				return StepOutcome{}, journalErr
			}
		}
		return StepOutcome{}, s.park(ctx, runID, parkReason, grant)
	}
	task, prompt, err := buildCoreExecutionTask(
		runCtx.binding, runCtx.snapshot, runCtx.portalRef.Alias, runID, step,
	)
	if err != nil {
		return StepOutcome{}, err
	}
	prepared, err := s.prepareAttempt(ctx, runID, step, prompt, task, runCtx.timeoutMS)
	if err != nil {
		return StepOutcome{}, err
	}
	defer func() { _ = prepared.Release() }()
	return s.exportAndExecute(ctx, runID, step, grant, runCtx, prepared)
}

type executionContext struct {
	binding    executionBinding
	snapshot   PlanningConfigSnapshot
	round      int
	timeoutMS  int64
	portalRef  broker.PortalRef
	format     l0.GitObjectFormat
	baseCommit l0.GitOID
}

func (s *stepExecutor) prepareRunContext(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	snapshot PlanningConfigSnapshot,
) (executionContext, string, error) {
	binding, err := s.loadBinding(ctx, runID, step, grant, snapshot)
	if err != nil {
		if refusal, ok := errors.AsType[*executionBindingError](err); ok {
			return executionContext{}, bindingReason(refusal.reason), nil
		}
		return executionContext{}, "", err
	}
	progress, err := s.cfg.Progress.RunStepProgress(ctx, runID)
	if err != nil {
		return executionContext{}, "", err
	}
	round, err := l1.NextRound(progress, step)
	if err != nil {
		return executionContext{}, "", err
	}
	if progress.AttemptID != "" && (progress.AttemptRound != round || progress.AttemptStep != step) {
		return executionContext{}, "", l1.ErrStepNotPending
	}
	timeoutMS, timeoutOK := executionTimeoutMS(snapshot.Config.Agents.TimeoutSec)
	if !timeoutOK {
		return executionContext{round: round}, AttemptReasonAttemptTimeout, nil
	}
	portalRef := broker.PortalRef{
		Alias: binding.alias, Generation: grant.PortalGeneration, RepositoryID: grant.RepositoryID,
	}
	format, baseCommit, err := s.resolveBase(ctx, binding, round, progress, portalRef)
	if err != nil {
		if refusal, ok := errors.AsType[*executionBindingError](err); ok {
			return executionContext{}, bindingReason(refusal.reason), nil
		}
		return executionContext{}, "", err
	}
	return executionContext{
		binding: binding, snapshot: snapshot, round: round, timeoutMS: timeoutMS,
		portalRef: portalRef, format: format, baseCommit: baseCommit,
	}, "", nil
}

func (s *stepExecutor) prepareAttempt(
	ctx context.Context, runID leaf.RunID, step int, prompt string,
	task attempt.ExecutionTask, timeoutMS int64,
) (*PreparedAttempt, error) {
	return s.cfg.Attempts.PrepareExecution(ctx, AttemptRunRequest{
		Image: s.cfg.Image, Task: AttemptTaskExecuteStep, TraceID: string(runID),
		RunID: runID, Step: step, TimeoutMS: timeoutMS,
		Classification: leaf.DataClassificationInternal,
		ExecuteStep: &ExecuteStepSpec{
			RunID: runID, Step: step, Prompt: prompt, Task: task,
		},
	})
}

func (s *stepExecutor) exportAndExecute(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	runCtx executionContext, prepared *PreparedAttempt,
) (StepOutcome, error) {
	execWS, ok := prepared.Workspace().(ExecutionWorkspace)
	if !ok {
		return StepOutcome{}, s.failPrepared(
			ctx, runID, step, runCtx.round, grant, prepared, parkReasonExportFailed,
		)
	}
	base, err := s.cfg.Broker.ExportBase(
		ctx, runCtx.portalRef, runCtx.baseCommit, execWS.BaseTreeSink(),
	)
	if err != nil {
		if ctx.Err() != nil {
			_ = prepared.releaseWorkspace()
			return StepOutcome{}, ctx.Err()
		}
		return StepOutcome{}, s.failPrepared(
			ctx, runID, step, runCtx.round, grant, prepared, parkReasonExportFailed,
		)
	}
	if err := s.appendRow(ctx, runID, EventExecutionBaseExported, executionBaseExportedPayload{
		RunID: runID, Step: step, Round: runCtx.round, Commit: string(base.Commit),
		ObjectFormat: string(base.ObjectFormat), Entries: base.Entries, Bytes: base.Bytes,
	}); err != nil {
		_ = prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	if err := s.appendRow(ctx, runID, EventExecutionStepStarted, executionStepStartedPayload{
		RunID: runID, Step: step, Round: runCtx.round, AttemptID: prepared.AttemptID(),
		BaseCommit: string(runCtx.baseCommit),
	}); err != nil {
		_ = prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	response := s.cfg.Attempts.RunPrepared(ctx, prepared)
	return s.finishExecution(ctx, stepAttemptState{
		runID: runID, step: step, round: runCtx.round, grant: grant, stepPlan: runCtx.binding.step,
		prepared: prepared, base: base, format: runCtx.format, response: response,
	})
}

func (s *stepExecutor) loadBinding(
	ctx context.Context, runID leaf.RunID, step int, grant schemas.ApprovalGrant,
	snapshot PlanningConfigSnapshot,
) (executionBinding, error) {
	if _, err := leaf.ParseRunID(string(runID)); err != nil || step < 1 {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	approval, err := s.loadApproval(ctx, runID)
	if err != nil {
		return executionBinding{}, err
	}
	directory, err := s.cfg.Runs(runID)
	if err != nil {
		return executionBinding{}, err
	}
	run, alias, err := loadRunAndAlias(ctx, directory, runID)
	if err != nil {
		return executionBinding{}, err
	}
	stepPlan, plan, err := loadPlanStep(ctx, directory, step, grant)
	if err != nil {
		return executionBinding{}, err
	}
	stored, err := s.loadGrant(ctx, directory, grant)
	if err != nil {
		return executionBinding{}, err
	}
	if stored != grant || !grantHasCoreScope(stored, run, runID) ||
		!approvalMatchesBinding(approval, run, stored, runID) {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	objective, err := s.loadObjective(ctx, directory, run)
	if err != nil {
		return executionBinding{}, err
	}
	blueprint, err := l1.LoadBlueprint(
		ctx, s.cfg.Blueprints, run.Agent.Blueprint, snapshot.Config.Agents.DefaultModel,
	)
	if err != nil {
		return executionBinding{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return executionBinding{
		run: run, plan: plan, step: stepPlan, grant: stored, blueprint: blueprint,
		objective: objective, alias: alias, planDigest: grant.PlanDigest,
	}, nil
}

func (s *stepExecutor) loadApproval(
	ctx context.Context, runID leaf.RunID,
) (l1.PlanApprovalState, error) {
	approval, found, err := s.cfg.Approvals.PlanApprovalByRun(ctx, runID)
	if err != nil {
		return l1.PlanApprovalState{}, err
	}
	if !found || approval.RunID != runID || approval.Outcome != planApprovalOutcome {
		return l1.PlanApprovalState{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return approval, nil
}

func approvalMatchesBinding(
	approval l1.PlanApprovalState, run schemas.Run, stored schemas.ApprovalGrant, runID leaf.RunID,
) bool {
	return approval.RequestID == run.RequestID && approval.RepositoryID == run.Repository.ID &&
		grantMatchesApproval(stored, approval, run, runID)
}

func loadRunAndAlias(
	ctx context.Context, directory *l1.RunDirectory, runID leaf.RunID,
) (schemas.Run, string, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRun, runDefinitionSlotItem)
	if err != nil {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	runBytes, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.Run{}, "", bindingReadError(err)
	}
	run, err := schemas.DecodeRun(runBytes, schemas.DefaultLimits())
	if err != nil || run.RunID != runID {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	alias, ok := l0.RepositoryAlias(run.Repository.ID)
	if !ok {
		return schemas.Run{}, "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return run, alias, nil
}

func loadPlanStep(
	ctx context.Context, directory *l1.RunDirectory, step int, grant schemas.ApprovalGrant,
) (schemas.PlanStep, schemas.Plan, error) {
	planSlot, err := l1.NewRunSlot(l1.RunSlotPlan, PlanSlotItem)
	if err != nil {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	planBytes, err := directory.ReadRunContent(ctx, planSlot)
	if err != nil {
		return schemas.PlanStep{}, schemas.Plan{}, bindingReadError(err)
	}
	if PlanReplyDigest(planBytes) != grant.PlanDigest {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	plan, err := schemas.DecodePlan(planBytes, schemas.DefaultLimits())
	if err != nil || l0.ValidateCoreExecutionPlan(plan) != nil {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	if !plan.Steps.IsSet() || step > len(plan.Steps.Value) || plan.Steps.Value[step-1].Step != step {
		return schemas.PlanStep{}, schemas.Plan{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return plan.Steps.Value[step-1], plan, nil
}

func bindingReadError(err error) error {
	if bindingSlotError(err) {
		return &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return err
}

func bindingReason(reason string) string {
	if reason == "" {
		return PlanReasonApprovalBindingMissing
	}
	return reason
}

func bindingSlotError(err error) bool {
	runErr, ok := errors.AsType[*l1.RunDirectoryError](err)
	if !ok {
		return false
	}
	return runErr.Category == l1.RunErrorMissing || runErr.Category == l1.RunErrorCorrupt ||
		runErr.Category == l1.RunErrorInvalidSlot
}

func (s *stepExecutor) loadGrant(
	ctx context.Context, directory *l1.RunDirectory, grant schemas.ApprovalGrant,
) (schemas.ApprovalGrant, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, string(grant.GrantID))
	if err != nil {
		return schemas.ApprovalGrant{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return schemas.ApprovalGrant{}, bindingReadError(err)
	}
	stored, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil || stored.PlanDigest == "" || stored.ValidationDigest == "" ||
		stored.RepositoryID == "" || stored.PortalGeneration == 0 || stored.BaseRevision == "" ||
		stored.PolicyRevision == "" {
		return schemas.ApprovalGrant{}, &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return stored, nil
}

func grantHasCoreScope(grant schemas.ApprovalGrant, run schemas.Run, runID leaf.RunID) bool {
	return grant.GrantID != "" && grant.PlanDigest != "" && grant.ContentDigest == grant.PlanDigest &&
		grant.RepositoryID == run.Repository.ID && grant.ResourceID == run.Repository.ID &&
		grant.TenantID == approvalTenant(run) && grant.PortalGeneration > 0 &&
		grant.BaseRevision != "" && grant.PolicyRevision != "" &&
		grant.OperationID == leaf.OperationID(planGrantOperationPrefix+string(runID))
}

func (s *stepExecutor) loadObjective(
	ctx context.Context, directory *l1.RunDirectory, run schemas.Run,
) (string, error) {
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "ingress")
	if err != nil {
		return "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	raw, err := directory.ReadRunContent(ctx, slot)
	if err != nil {
		return "", bindingReadError(err)
	}
	request, err := schemas.DecodeFactoryRequest(raw, schemas.DefaultLimits())
	if err != nil || request.RequestID != run.RequestID {
		return "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return request.Objective, nil
}

func executionTimeoutMS(seconds float64) (int64, bool) {
	if math.IsNaN(seconds) || math.IsInf(seconds, 0) || seconds <= 0 {
		return 0, false
	}
	milliseconds := int64(math.Round(seconds * executionMillisPerSec))
	if milliseconds < attempt.MinAttemptTimeout.Milliseconds() ||
		milliseconds > attempt.MaxAttemptTimeout.Milliseconds() {
		return 0, false
	}
	return milliseconds, true
}

func (s *stepExecutor) resolveBase(
	ctx context.Context, binding executionBinding, round int,
	progress l1.StepProgress, portalRef broker.PortalRef,
) (l0.GitObjectFormat, l0.GitOID, error) {
	if s.cfg.Git == nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	git, err := s.cfg.Git.Git(portalRef)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	format, resolved, err := git.ResolveBase(ctx, portalRef, binding.run.Repository.BaseRef)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	if _, parseErr := l0.ParseGitOID(format, string(resolved)); parseErr != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	format, baseCommit, err := resolveFirstRound(format, resolved, binding.grant.BaseRevision)
	if err != nil {
		return "", "", err
	}
	if binding.step.Step == 1 && round == 1 {
		return format, baseCommit, nil
	}
	previous, err := l0.ParseGitOID(format, progress.Head)
	if err != nil {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return format, previous, nil
}

func resolveFirstRound(
	format l0.GitObjectFormat, resolved l0.GitOID, revision string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	placeholder := strings.Repeat("0", zeroRevisionLength)
	if revision == placeholder || revision == string(l0.ZeroGitOID(format)) {
		return format, resolved, nil
	}
	parsed, err := l0.ParseGitOID(format, revision)
	if err != nil || parsed != resolved {
		return "", "", &executionBindingError{reason: PlanReasonApprovalBindingMissing}
	}
	return format, parsed, nil
}

func buildCoreExecutionTask(
	binding executionBinding, snapshot PlanningConfigSnapshot, alias string, runID leaf.RunID, step int,
) (attempt.ExecutionTask, string, error) {
	maxIterations, err := executionMaxIterations(snapshot.Config.Agents.MaxIterations)
	if err != nil {
		return attempt.ExecutionTask{}, "", err
	}
	actions, err := executionActionsForStep(binding.step)
	if err != nil {
		return attempt.ExecutionTask{}, "", err
	}
	capabilities := append([]string{}, binding.blueprint.Capabilities...)
	role := executionRole(binding)
	planText := leaf.PromptPlanStepTaskPrefix + binding.step.Title +
		leaf.PromptPlanStepReasoningPrefix + binding.step.Description
	allowedTools := l0.CoreExecutionToolNames()
	prompt, err := l0.BuildExecutionPrompt(l0.PromptInput{
		SystemPrompt: binding.blueprint.SystemPrompt, Role: role,
		Capabilities: strings.Join(capabilities, ", "), Request: binding.objective,
		Plan: planText, Portal: alias, TraceID: string(runID), VisibleTools: allowedTools,
	})
	if err != nil {
		return attempt.ExecutionTask{}, "", err
	}
	task := attempt.ExecutionTask{
		SchemaVersion: 1, RunID: runID, RequestID: binding.run.RequestID, Step: step,
		Title: binding.step.Title,
		Prompt: attempt.ExecutionPrompt{
			SystemPrompt: binding.blueprint.SystemPrompt, Role: role,
			Capabilities: capabilities, Request: binding.objective, Plan: planText,
			Portal: alias, TraceID: string(runID),
		},
		Actions: actions, AllowedTools: allowedTools, MaxIterations: maxIterations,
		MaxToolCalls: attempt.DefaultExecutionMaxToolCalls, MaxFileBytes: attempt.DefaultExecutionMaxFileBytes,
		ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature:               leaf.ReactDefaultTemperature, MaxTokens: leaf.ReactDefaultMaxTokens,
	}
	if _, err := attempt.EncodeExecutionTask(task); err != nil {
		return attempt.ExecutionTask{}, "", ErrExecutionConfig
	}
	return task, prompt, nil
}

func executionRole(binding executionBinding) string {
	if binding.blueprint.AgentRole != "" {
		return binding.blueprint.AgentRole
	}
	return binding.run.Agent.Blueprint
}

func executionActionsForStep(step schemas.PlanStep) ([]attempt.ExecutionAction, error) {
	actions := make([]attempt.ExecutionAction, 0)
	if !step.Actions.IsSet() {
		return actions, nil
	}
	for _, action := range step.Actions.Value {
		converted, err := convertExecutionAction(action)
		if err != nil {
			return nil, err
		}
		actions = append(actions, converted)
	}
	return actions, nil
}

func convertExecutionAction(action schemas.PlanAction) (attempt.ExecutionAction, error) {
	if err := l0.ValidateCoreExecutionAction(action); err != nil {
		return attempt.ExecutionAction{}, ErrExecutionConfig
	}
	params, err := l0.PlanParamsJSON(action.Params)
	if err != nil {
		return attempt.ExecutionAction{}, ErrExecutionConfig
	}
	converted := attempt.ExecutionAction{Tool: action.Tool, Params: params}
	if action.Description.IsSet() {
		description := action.Description.Value
		converted.Description = &description
	}
	return converted, nil
}

func executionMaxIterations(value float64) (int, error) {
	if math.IsNaN(value) || math.IsInf(value, 0) || value != math.Trunc(value) ||
		value < minExecutionIterations || value > maxExecutionIterations {
		return 0, ErrExecutionConfig
	}
	return int(value), nil
}

type stepAttemptState struct {
	runID    leaf.RunID
	step     int
	round    int
	grant    schemas.ApprovalGrant
	stepPlan schemas.PlanStep
	prepared *PreparedAttempt
	base     l0.BaseExport
	format   l0.GitObjectFormat
	response AttemptRunResponse
}

func (s *stepExecutor) finishExecution(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	switch state.response.Category {
	case AttemptCategoryQuarantined:
		return s.finishQuarantined(ctx, state)
	case AttemptCategoryCompleted:
		return s.finishCompletedAttempt(ctx, state)
	case AttemptCategoryCancelled:
		if ctx.Err() != nil {
			_ = state.prepared.releaseWorkspace()
			return StepOutcome{}, ctx.Err()
		}
		return s.finishFailedAttempt(ctx, state)
	default:
		return s.finishFailedAttempt(ctx, state)
	}
}

func (s *stepExecutor) finishQuarantined(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	reason := state.response.Reason
	if reason == "" {
		reason = AttemptReasonAttemptFailed
	}
	if err := s.park(ctx, state.runID, reason, state.grant); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round, Held: true,
		RefusalReason: reason, Workspace: state.prepared.Workspace(), Proof: state.prepared.Proof(),
	}, nil
}

func (s *stepExecutor) finishFailedAttempt(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	reason := state.response.Reason
	if reason == "" {
		reason = AttemptReasonAttemptFailed
	}
	if err := s.failPrepared(
		ctx, state.runID, state.step, state.round, state.grant, state.prepared, reason,
	); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round}, nil
}

func (s *stepExecutor) finishCompletedAttempt(ctx context.Context, state stepAttemptState) (StepOutcome, error) {
	report, hasReport := state.prepared.Report()
	if !hasReport || report.StepResultSHA256 == "" {
		return s.failAccepted(ctx, state, AttemptReasonStepResultMismatch)
	}
	execWS, ok := state.prepared.Workspace().(ExecutionWorkspace)
	if !ok {
		return s.failAccepted(ctx, state, AttemptReasonStepResultMismatch)
	}
	result, err := execWS.OpenStepResult(
		ctx, state.prepared.Proof(), string(report.StepResultSHA256),
	)
	if err != nil || result.Outcome != stepResultOutcomeCompleted {
		return s.failAccepted(ctx, state, AttemptReasonStepResultMismatch)
	}
	candidate, err := execWS.WalkWorkTree(ctx, state.format)
	if err != nil {
		return s.failAccepted(ctx, state, treeWalkReason(err))
	}
	changes, err := l0.DiffTrees(state.base.Manifest, candidate)
	if err != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	kept, dropped, err := l0.FilterIgnoredNew(state.base.Manifest, candidate, changes)
	if err != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	scope, err := l0.StepScopeOf(state.stepPlan)
	if err != nil {
		return s.failAccepted(ctx, state, parkReasonExportFailed)
	}
	decision := l0.CheckStepScope(scope, kept)
	decision.IgnoredDropped = dropped
	outcome := StepOutcome{
		Base: state.base, Candidate: candidate, ScopeDecision: decision, Changes: kept,
		AdvisoryFiles: append([]string(nil), result.Files...),
		Iterations:    result.Iterations, ToolCalls: result.ToolCalls, Outcome: result.Outcome,
		AttemptID: state.prepared.AttemptID(), Round: state.round, Result: result,
		RefusedCalls: append([]attempt.RefusedCall(nil), report.RefusedCalls...),
		Workspace:    state.prepared.Workspace(), Proof: state.prepared.Proof(),
	}
	if len(decision.Outside) > 0 {
		return s.quarantineHeld(ctx, state.runID, state.step, state.round, state.grant, outcome)
	}
	if err := s.recordScopeFlags(ctx, state.runID, state.step, decision); err != nil {
		_ = state.prepared.releaseWorkspace()
		return StepOutcome{}, err
	}
	return outcome, nil
}

func (s *stepExecutor) failPrepared(
	ctx context.Context, runID leaf.RunID, step, round int, grant schemas.ApprovalGrant,
	prepared *PreparedAttempt, reason string,
) error {
	appendErr := s.appendStepFailed(ctx, runID, step, round, reason)
	releaseErr := prepared.releaseWorkspace()
	if appendErr != nil {
		return appendErr
	}
	if parkErr := s.park(ctx, runID, reason, grant); parkErr != nil {
		return parkErr
	}
	return releaseErr
}

func (s *stepExecutor) appendStepFailed(
	ctx context.Context, runID leaf.RunID, step, round int, reason string,
) error {
	return s.appendRow(ctx, runID, EventExecutionStepFailed, executionStepFailedPayload{
		RunID: runID, Step: step, Round: round, Reason: reason,
	})
}

func (s *stepExecutor) failAccepted(
	ctx context.Context, state stepAttemptState, reason string,
) (StepOutcome, error) {
	if err := s.failPrepared(
		ctx, state.runID, state.step, state.round, state.grant, state.prepared, reason,
	); err != nil {
		return StepOutcome{}, err
	}
	return StepOutcome{
		Base: state.base, AttemptID: state.prepared.AttemptID(), Round: state.round,
	}, nil
}

func treeWalkReason(err error) string {
	switch err.Error() {
	case "special_file_refused", "hardlink_refused", "unsupported_tree_entry",
		"tree_entry_limit", "tree_bytes_exceeded", "work_tree_changed":
		return err.Error()
	default:
		return parkReasonExportFailed
	}
}

func (s *stepExecutor) park(
	ctx context.Context, runID leaf.RunID, reason string, grant schemas.ApprovalGrant,
) error {
	return s.cfg.Parks.ParkStepRun(ctx, runID, reason, grant, nil)
}

func (s *stepExecutor) appendRow(ctx context.Context, runID leaf.RunID, action string, payload any) error {
	return appendExecutionRow(ctx, s.cfg.Journal, s.cfg.Clock, s.cfg.NewID, runID, action, payload)
}

func appendExecutionRow(
	ctx context.Context, journal RunJournal, clock func() time.Time, newID func() (string, error),
	runID leaf.RunID, action string, payload any,
) error {
	id, err := newID()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = journal.AppendInputs(ctx, []l1.JournalInput{{
		ID: id, TraceID: string(runID), Actor: handoffActor, ActionType: action,
		Payload: raw, Timestamp: clock(),
	}})
	return err
}
