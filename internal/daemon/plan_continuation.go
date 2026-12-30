package daemon

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// DefaultPlanningContextWindowTokens is the conservative context window of one planning prompt.
	DefaultPlanningContextWindowTokens int64 = 128000
	// PlanSlotItem names the initial plan revision slot of one run.
	PlanSlotItem = "plan-v1"
	// SkillsSlotItem names the single stored list of the skills that one run was planned with.
	SkillsSlotItem = "resolved"
	// RecordRunGateSkipped is the log record of one skipped config gate.
	RecordRunGateSkipped = "run.gate_skipped"
	// RecordPlanViewWritten is the log record of one rendered plan view.
	RecordPlanViewWritten = "plan.view.written"
	// RecordRunValidationRetry is the log record of one rejected plan reply.
	RecordRunValidationRetry = "run.validation_retry"
	// RecordPlanningPromptBudget is the log record of the skills one assembled planning prompt kept and dropped.
	RecordPlanningPromptBudget = "run.prompt_budget"
	// RecordRunParked is the log record of one parked run.
	RecordRunParked = "run.parked"
	// RecordRunFailed is the log record of one failed run.
	RecordRunFailed = "run.failed"
	// EventSkillsMatchCompleted is the kept action of one skill trigger matcher run.
	EventSkillsMatchCompleted = "skills.match_completed"
	// EventSkillsResolved is the kept action of one resolved skill set.
	EventSkillsResolved = leaf.SkillEventResolved
	// DefaultMaxPlanValidationRetries bounds the plan-validation retries after the first reply.
	DefaultMaxPlanValidationRetries = 2
	fieldPlanDigest                 = "plan_digest"
	fieldGate                       = "gate"
	fieldAttemptIndex               = "attempt"
	fieldEscalationID               = "escalation_id"
	fieldEscalationKind             = "kind"
	fieldBindingRefusal             = "binding_refusal"
	reasonPortalBindingMissing      = "portal_binding_missing"
	reasonPortalBindingStale        = "portal_binding_stale"
	reasonPromptBudgetExceeded      = "prompt_budget_exceeded"
	reasonSkillLoadFailed           = "skill_load_failed"
	reasonAuditUnavailable          = "audit_unavailable"
	fieldIncluded                   = "included"
	fieldDropped                    = "dropped"
	fieldEvent                      = "event"
	// The prompt names a portal by its run repository ID and never by its host path.
	portalLogicalRootPrefix = "portal/"
	// The kept file list text of a portal with no listed entry.
	portalEmptyListing = "Portal directory is empty."
	// The run.parked record has eight fixed key-value items.
	parkedRecordAttrs = 8
)

// PlanAttemptSpec is one controller-internal planning attempt.
type PlanAttemptSpec struct {
	RunID            leaf.RunID
	TraceID          string
	Role             string
	Lang             string
	Image            string
	Prompt           string
	Classification   leaf.DataClassification
	PlanningTools    *PlanningToolsSpec
	RouteRestriction leaf.RouteRestriction
}

// PlanAttemptResult is the reply of one planning attempt.
type PlanAttemptResult struct {
	Reply     []byte
	ReplySHA  leaf.Digest
	AttemptID string
	Category  string
	Reason    string
}

// PortalBinding is one durable portal request binding.
type PortalBinding struct {
	Alias      string
	Generation uint64
	GrantID    leaf.GrantID
	ExpiresAt  time.Time
	FileSHA256 leaf.Digest
}

// PortalListingError reports a broker listing refusal that parks the run.
type PortalListingError struct {
	Reason string
}

// Error returns the broker refusal reason.
func (e *PortalListingError) Error() string { return e.Reason }

// SkillLoadRequest carries the trusted inputs of one skill catalog load.
type SkillLoadRequest struct {
	Requested, Defaults []string
	Match               l0.SkillMatchRequest
	Settings            schemas.SkillsConfig
}

// SkillLoadResult carries the loaded skills, the matcher result and the matched skills' sidecar tools.
type SkillLoadResult struct {
	Skills       *l0.SkillsContext
	Match        *l0.SkillMatchResult
	MatchedTools [][]string
}

// SkillLoadError names the skill whose files did not load.
type SkillLoadError struct {
	SkillID string
	Err     error
}

// Error returns the skill ID and the read or decode error.
func (e *SkillLoadError) Error() string { return "load skill " + e.SkillID + ": " + e.Err.Error() }

// Unwrap returns the read or decode error.
func (e *SkillLoadError) Unwrap() error { return e.Err }

// SkillCatalogReader loads the requested and default skills of one Blueprint.
type SkillCatalogReader interface {
	LoadSkills(ctx context.Context, req SkillLoadRequest) (SkillLoadResult, error)
}

// PlanContinuationConfig carries the trusted planning dependencies.
type PlanContinuationConfig struct {
	Journal          RunJournal
	Runs             RunDirectoryFactory
	Blueprints       l1.BlueprintSource
	Skills           SkillCatalogReader
	SuppressedSkills []string
	Attempts         func(ctx context.Context, spec PlanAttemptSpec) (PlanAttemptResult, error)
	Tokens           func(ctx context.Context, traceID string) (*l0.PlanTokenSummary, error)
	Views            func(ctx context.Context, filename string, data []byte) error
	Bindings         func(ctx context.Context, digest leaf.Digest, alias string) (PortalBinding, bool, error)
	BindingChecker   func(ctx context.Context, binding PortalBinding) string
	Image            string
	Model            string
	ContextWindow    int64
	// BudgetPolicy is the resolved prompt-budget policy. Its zero value disables enforcement.
	BudgetPolicy l0.PromptBudgetPolicy
	// Tokenizer counts prompt tokens. Nil uses l0.EstimateTokens.
	Tokenizer         l0.Tokenizer
	PortalContext     func(ctx context.Context, binding PortalBinding) ([]string, error)
	ConfigSource      func() PlanningConfigSnapshot
	BlueprintGrant    l1.BlueprintAccessGrant
	RoutePlan         l0.ProviderRoutePlan
	ProviderSelection l0.ProviderSelection
	RemoteCeiling     func(route l0.CompatibleRoute) (leaf.DataClassification, bool)
	Provider          ProviderBroker
	PolicyRevision    string
	Clock             func() time.Time
	NewID             func() (string, error)
	Logger            *slog.Logger
	Revisions         l1.PlanRevisionReader
	// Recovery reads committed plan decisions and revision timing for startup recovery.
	// Nil refuses recovery.
	Recovery l1.PlanRecoveryReader
}

// PlanContinuation runs the planning half of an admitted run.
type PlanContinuation struct {
	cfg PlanContinuationConfig

	mu       sync.Mutex
	runLocks map[leaf.RunID]*sync.Mutex
}

func (c *PlanContinuation) runLock(runID leaf.RunID) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.runLocks == nil {
		c.runLocks = map[leaf.RunID]*sync.Mutex{}
	}
	lock := c.runLocks[runID]
	if lock == nil {
		lock = &sync.Mutex{}
		c.runLocks[runID] = lock
	}
	return lock
}

// NewPlanContinuation validates one continuation configuration.
func NewPlanContinuation(cfg PlanContinuationConfig) (*PlanContinuation, error) {
	if cfg.Journal == nil || cfg.Runs == nil || cfg.Blueprints == nil || cfg.Skills == nil ||
		cfg.Attempts == nil || cfg.Tokens == nil || cfg.Views == nil || cfg.Image == "" ||
		cfg.Clock == nil || cfg.NewID == nil || cfg.Revisions == nil {
		return nil, ErrInvalidStartup
	}
	if cfg.ContextWindow <= 0 {
		cfg.ContextWindow = DefaultPlanningContextWindowTokens
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &PlanContinuation{cfg: cfg}, nil
}

// planPreparation is the admitted run state after the gate, offer and analysis rows are durable.
type planPreparation struct {
	request  schemas.FactoryRequest
	run      schemas.Run
	snapshot PlanningConfigSnapshot
	planning planContextOutcome
	prompt   builtPrompt
	tools    *PlanningToolsSpec
	stopped  bool
}

// ContinueAdmitted journals the config skips, plans the request and publishes the plan view.
func (c *PlanContinuation) ContinueAdmitted(ctx context.Context, admitted AdmittedIngress) error {
	lock := c.runLock(admitted.RunID)
	lock.Lock()
	defer lock.Unlock()
	events, err := c.runEvents(ctx, admitted.RunID)
	if err != nil {
		return err
	}
	state, err := l0.FoldRunState(admitted.RunID, events)
	if err != nil {
		return err
	}
	if state != leaf.RunStatePlanning {
		return nil
	}
	return c.continuePlanning(ctx, admitted, 1, "")
}

// continuePlanning plans one revision of a run and publishes its immutable plan slot and view.
func (c *PlanContinuation) continuePlanning(
	ctx context.Context, admitted AdmittedIngress, revision int, feedback string,
) error {
	prep, err := c.preparePlan(ctx, admitted)
	if err != nil || prep.stopped {
		return err
	}
	if feedback != "" {
		prompt, fitErr := appendRevisionFeedback(prep.prompt.text, feedback, prep.prompt.feedback)
		if fitErr != nil {
			return c.failRun(ctx, admitted, reasonPromptBudgetExceeded)
		}
		prep.prompt.text = prompt
	}
	outcome, err := c.planWithRetries(ctx, admitted, prep.run, prep.snapshot, prep.prompt, prep.planning, prep.tools)
	if err != nil {
		return err
	}
	if !outcome.planned {
		return nil
	}
	envelope, plan := outcome.envelope, outcome.plan
	c.append(ctx, EventPlanValidationSuccess, admitted, map[string]any{})
	digest, storedPlan, publishErr := c.publishPlan(ctx, admitted, plan, revision)
	if publishErr != nil {
		return publishErr
	}
	if skillsErr := c.publishSkills(ctx, admitted, prep.prompt.skillsSlot); skillsErr != nil {
		return skillsErr
	}
	committedAt, commitErr := c.commitRevision(ctx, admitted, revision, digest)
	if commitErr != nil {
		return commitErr
	}
	c.writeView(ctx, admitted, planViewState{
		run: prep.run, request: prep.request, parsed: admitted.Parsed, plan: storedPlan,
		thought: envelope.Thought, digest: digest,
	}, committedAt)
	return c.appendRequired(
		ctx, EventRequestPlanned, admitted, map[string]any{fieldPlanDigest: digest},
	)
}

func (c *PlanContinuation) preparePlan(ctx context.Context, admitted AdmittedIngress) (planPreparation, error) {
	var prep planPreparation
	request, err := schemas.DecodeFactoryRequest(admitted.RequestJSON, schemas.DefaultLimits())
	if err != nil {
		return prep, err
	}
	run, err := schemas.DecodeRun(admitted.RunJSON, schemas.DefaultLimits())
	if err != nil {
		return prep, err
	}
	prep.request, prep.run = request, run
	parsed := admitted.Parsed
	prep.snapshot = c.configSnapshot()
	gate := c.prePlanningGate(ctx, admitted, prep.snapshot, run.Agent.Blueprint, parsed)
	if gate.skip != "" {
		if journalErr := c.journalPlanningToolsSkip(ctx, admitted, gate.skip); journalErr != nil {
			prep.stopped = true
			return prep, c.failAuditUnavailable(ctx, admitted)
		}
	}
	planning, err := c.planContext(ctx, admitted, parsed)
	if err != nil || !planning.allowed {
		prep.stopped = true
		return prep, err
	}
	prep.planning = planning
	var analysis *schemas.RequestAnalysis
	mode, selected := selectedAnalysisMode(prep.snapshot.Config.RequestAnalysis, parsed.Frontmatter.Analyze)
	if selected {
		result, analysisErr := c.runRequestAnalysis(ctx, admitted, parsed, prep.snapshot.Config.RequestAnalysis, mode)
		if analysisErr != nil {
			prep.stopped = true
			return prep, c.failAuditUnavailable(ctx, admitted)
		}
		analysis = &result
	}
	loaded, err := l1.LoadBlueprint(ctx, c.cfg.Blueprints, run.Agent.Blueprint, c.cfg.Model)
	if err != nil {
		c.append(ctx, EventBlueprintNotFound, admitted, map[string]any{"role": run.Agent.Blueprint})
		prep.stopped = true
		return prep, c.failRun(ctx, admitted, "blueprint_not_found")
	}
	prompt, refusal := c.buildPrompt(ctx, prep.snapshot, request, run, loaded, parsed, planning.listing, analysis)
	if journalErr := c.journalSkillRows(ctx, admitted, prompt); journalErr != nil {
		prep.stopped = true
		return prep, c.failAuditUnavailable(ctx, admitted)
	}
	if refusal != "" {
		prep.stopped = true
		return prep, c.failRun(ctx, admitted, refusal)
	}
	tools, err := c.engagedPlanningTools(ctx, admitted, gate, run, loaded, prompt, &planning)
	if err != nil {
		prep.stopped = true
		return prep, c.failAuditUnavailable(ctx, admitted)
	}
	prep.prompt, prep.planning, prep.tools = prompt, planning, tools
	return prep, nil
}

func (c *PlanContinuation) failAuditUnavailable(ctx context.Context, admitted AdmittedIngress) error {
	return c.failRun(ctx, admitted, reasonAuditUnavailable)
}

func selectedAnalysisMode(
	cfg schemas.RequestAnalysisConfig, override *leaf.AnalysisMode,
) (leaf.AnalysisMode, bool) {
	if override != nil {
		return *override, true
	}
	if cfg.Enabled {
		return cfg.Mode, true
	}
	return "", false
}

// planContextOutcome permits planning only when allowed is set.
// A committed park or failure returns the zero outcome and no error.
// The binding field is set for a portal run, and it is checked again before each validation retry.
type planContextOutcome struct {
	listing        string
	classification leaf.DataClassification
	binding        *PortalBinding
	allowed        bool
}

func (c *PlanContinuation) planContext(
	ctx context.Context, admitted AdmittedIngress, parsed l0.ParsedRequestFile,
) (planContextOutcome, error) {
	if parsed.Frontmatter.Portal == nil || *parsed.Frontmatter.Portal == "" {
		return planContextOutcome{classification: leaf.DataClassificationInternal, allowed: true}, nil
	}
	return c.continuePortal(ctx, admitted, *parsed.Frontmatter.Portal)
}

// continuePortal checks the binding and obtains the listing before it permits planning.
func (c *PlanContinuation) continuePortal(
	ctx context.Context, admitted AdmittedIngress, alias string,
) (planContextOutcome, error) {
	if c.cfg.Bindings == nil || c.cfg.BindingChecker == nil {
		return planContextOutcome{}, c.parkRun(ctx, admitted,
			reasonPortalBindingMissing, leaf.EscalationKindAccessDenied)
	}
	binding, found, err := c.cfg.Bindings(ctx, admitted.RequestSHA256, alias)
	if err != nil {
		return planContextOutcome{}, c.failRun(ctx, admitted, "portal_binding_unreadable")
	}
	if !found {
		return planContextOutcome{}, c.parkRun(ctx, admitted,
			reasonPortalBindingMissing, leaf.EscalationKindAccessDenied)
	}
	if refusal := c.cfg.BindingChecker(ctx, binding); refusal != "" {
		return planContextOutcome{}, c.parkStaleBinding(ctx, admitted, refusal)
	}
	result := planContextOutcome{
		classification: leaf.DataClassificationInternal, binding: &binding, allowed: true,
	}
	if c.cfg.PortalContext == nil {
		return result, nil
	}
	names, err := c.cfg.PortalContext(ctx, binding)
	if err != nil {
		return planContextOutcome{}, c.failRun(ctx, admitted, "portal_listing_failed")
	}
	fileList := portalEmptyListing
	if len(names) > 0 {
		fileList = strings.Join(names, "\n")
		result.classification = leaf.DataClassificationRestricted
	}
	result.listing = l0.BuildPortalContextBlock(l0.PortalContextArgs{
		PortalAlias: binding.Alias, PortalRoot: portalLogicalRootPrefix + binding.Alias, FileList: fileList,
	})
	return result, nil
}

// planningRouteRestriction marks a portal-bound planning attempt as content-restricted.
func planningRouteRestriction(planning planContextOutcome) leaf.RouteRestriction {
	if planning.binding != nil || planning.listing != "" {
		return leaf.RouteRestrictionPortalContent
	}
	return leaf.RouteRestrictionNone
}

// planOutcome carries one parsed plan and its reply envelope.
type planOutcome struct {
	envelope l0.ParsedReplyEnvelope
	plan     schemas.Plan
	planned  bool
}

// planWithRetries parses replies up to DefaultMaxPlanValidationRetries times after the first reply.
// A terminal failure or park already committed the run state and returns a zero outcome with no error.
func (c *PlanContinuation) planWithRetries(
	ctx context.Context, admitted AdmittedIngress, run schemas.Run, snapshot PlanningConfigSnapshot,
	base builtPrompt, planning planContextOutcome, toolsSpec *PlanningToolsSpec,
) (planOutcome, error) {
	classification := planning.classification
	prompt := base.text
	retries := 0
	restriction := planningRouteRestriction(planning)
	for attempt := 1; ; attempt++ {
		result, err := c.cfg.Attempts(ctx, PlanAttemptSpec{
			RunID: admitted.RunID, TraceID: admitted.TraceID, Role: run.Agent.Blueprint,
			Image: c.cfg.Image, Prompt: prompt, Classification: classification,
			PlanningTools: freshPlanningToolsSpec(toolsSpec), RouteRestriction: restriction,
		})
		if err != nil {
			return c.handleAttemptError(ctx, admitted, err)
		}
		if stopped, stopErr := c.stopForAttemptResult(ctx, admitted, result); stopped {
			return planOutcome{}, stopErr
		}
		outcome, parseErr := parsePlanOutcome(result)
		if parseErr == nil {
			return outcome, nil
		}
		validationErr, ok := errors.AsType[*l0.PlanValidationError](parseErr)
		if !ok {
			return planOutcome{}, c.failRun(ctx, admitted, "plan_validation_failed")
		}
		next, stopped, stopErr := c.prepareRetry(ctx, admitted, run, snapshot, planning, toolsSpec, retryInput{
			base: base, message: validationErr.Message, rejected: outcome.envelope.Content,
			attempt: attempt, retries: retries,
		})
		if stopped {
			return planOutcome{}, stopErr
		}
		prompt, toolsSpec = next.prompt, next.tools
		retries++
	}
}

// retryInput is the state of one rejected planning reply.
type retryInput struct {
	base     builtPrompt
	message  string
	rejected string
	attempt  int
	retries  int
}

// prepareRetry fails the run when no retry remains, parks it when its portal binding is refused, and bounds the
// feedback prompt by leaf.MaxPlanningPromptBytes. It records plan.validation.retry only for a prompt it returns.
type preparedRetry struct {
	prompt string
	tools  *PlanningToolsSpec
}

func (c *PlanContinuation) prepareRetry(
	ctx context.Context, admitted AdmittedIngress, run schemas.Run, snapshot PlanningConfigSnapshot,
	planning planContextOutcome, toolsSpec *PlanningToolsSpec, in retryInput,
) (preparedRetry, bool, error) {
	if in.retries >= DefaultMaxPlanValidationRetries {
		return preparedRetry{}, true,
			c.failRunWith(ctx, admitted, "plan_validation_failed", EventPlanValidationFailed)
	}
	if refusal := c.bindingRefusal(ctx, planning); refusal != "" {
		return preparedRetry{}, true, c.parkStaleBinding(ctx, admitted, refusal)
	}
	if toolsSpec != nil {
		if skip, denied := c.remoteDestinationSkip(snapshot); denied {
			return preparedRetry{}, true,
				c.parkRun(ctx, admitted, string(skip), leaf.EscalationKindAccessDenied)
		}
		if refusal := c.retryGateRefusal(ctx, snapshot, run, toolsSpec); refusal != "" {
			return preparedRetry{}, true, c.parkStaleBinding(ctx, admitted, refusal)
		}
	}
	prompt, fitErr := l0.FitPlanValidationFeedback(in.base.text, in.message, in.rejected, in.base.feedback)
	if fitErr != nil {
		return preparedRetry{}, true, c.failRun(ctx, admitted, reasonPromptBudgetExceeded)
	}
	c.recordRetry(ctx, admitted, in.attempt, in.message)
	nextTools := freshPlanningToolsSpec(toolsSpec)
	if nextTools != nil {
		nextTools.Loop.BasePrompt = prompt
	}
	return preparedRetry{prompt: prompt, tools: nextTools}, false, nil
}

func parsePlanOutcome(result PlanAttemptResult) (planOutcome, error) {
	envelope := l0.ExtractXMLTags(string(result.Reply))
	plan, err := l0.ParsePlanReply(envelope.Content)
	if err != nil {
		return planOutcome{envelope: envelope}, err
	}
	return planOutcome{envelope: envelope, plan: plan, planned: true}, nil
}

func (c *PlanContinuation) handleAttemptError(
	ctx context.Context, admitted AdmittedIngress, _ error,
) (planOutcome, error) {
	if ctx.Err() != nil {
		return planOutcome{}, ctx.Err()
	}
	return planOutcome{}, c.failRun(ctx, admitted, "attempt_failed")
}

func (c *PlanContinuation) stopForAttemptResult(
	ctx context.Context, admitted AdmittedIngress, result PlanAttemptResult,
) (bool, error) {
	if result.Category == AttemptCategoryCompleted {
		return false, nil
	}
	if ctx.Err() != nil || result.Category == AttemptCategoryCancelled {
		return true, ctx.Err()
	}
	if kind, park := planningParkKind(result.Reason); park {
		return true, c.parkRun(ctx, admitted, result.Reason, kind)
	}
	return true, c.failRun(ctx, admitted, failureReason(result))
}

func (c *PlanContinuation) recordRetry(ctx context.Context, admitted AdmittedIngress, attempt int, reason string) {
	c.append(ctx, EventPlanValidationRetry, admitted, map[string]any{
		fieldAttemptIndex: attempt, fieldReasonCode: reason,
	})
	c.cfg.Logger.Warn(RecordRunValidationRetry, fieldRunID, string(admitted.RunID),
		fieldAttemptIndex, attempt, fieldReasonCode, reason)
}

func planningParkKind(reason string) (leaf.EscalationKind, bool) {
	switch reason {
	case leaf.CostBudgetReasonExceeded, leaf.CostBudgetReasonPricingUnavailable:
		return leaf.EscalationKindBudgetExceeded, true
	case string(leaf.ProviderDestinationUnregistered), string(leaf.ProviderNetPermissionDenied),
		string(leaf.ProviderPurposeNotAllowed), string(leaf.ProviderClassificationDenied),
		reasonPortalBindingMissing, "portal_binding_stale":
		return leaf.EscalationKindAccessDenied, true
	default:
		return "", false
	}
}

func failureReason(result PlanAttemptResult) string {
	if result.Reason == "" {
		return "attempt_failed"
	}
	return result.Reason
}
