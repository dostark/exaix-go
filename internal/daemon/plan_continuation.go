package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// DefaultPlanningContextWindowTokens is the conservative context window of one planning prompt.
	DefaultPlanningContextWindowTokens int64 = 128000
	// PlanSlotItem names the single stored plan of one run.
	PlanSlotItem = "plan-v1"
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

// PlanAttemptRunner runs one planning attempt in an isolated worker.
type PlanAttemptRunner interface {
	RunPlanAttempt(ctx context.Context, spec PlanAttemptSpec) (PlanAttemptResult, error)
}

// PortalBinding is one durable portal request binding.
type PortalBinding struct {
	Alias      string
	Generation uint64
	GrantID    leaf.GrantID
	ExpiresAt  time.Time
	FileSHA256 leaf.Digest
}

// PortalBindingReader reads the binding of one request digest and alias.
type PortalBindingReader interface {
	PortalBinding(ctx context.Context, digest leaf.Digest, alias string) (PortalBinding, bool, error)
}

// PortalBindingChecker reports why one binding no longer authorizes planning, or "" when it is live.
type PortalBindingChecker interface {
	BindingRefusal(ctx context.Context, binding PortalBinding) string
}

// PortalContextReader returns the relative names listed under one bound portal.
type PortalContextReader interface {
	BuildListing(ctx context.Context, binding PortalBinding) ([]string, error)
}

// PortalListingError reports a broker listing refusal that parks the run.
type PortalListingError struct {
	Reason string
}

// Error returns the broker refusal reason.
func (e *PortalListingError) Error() string { return e.Reason }

// TokenSummaryReader reports the usage of one run trace.
type TokenSummaryReader interface {
	RunTokenSummary(ctx context.Context, traceID string) (*l0.PlanTokenSummary, error)
}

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

// SkillCatalogReader loads the requested and default skills of one Blueprint.
type SkillCatalogReader interface {
	LoadSkills(ctx context.Context, req SkillLoadRequest) (SkillLoadResult, error)
}

// PlanViewWriter stores the rendered plan view.
type PlanViewWriter interface {
	WritePlanView(ctx context.Context, filename string, data []byte) error
}

// PlanViewStore stores the review view and publishes the approved view of one plan.
// A view is a projection of the journal decision and is never read as authority.
type PlanViewStore interface {
	PlanViewWriter
	PublishApproved(
		ctx context.Context, requestID leaf.RequestID, approvedBy leaf.SubjectID, approvedAt time.Time,
	) error
}

// PlanContinuationConfig carries the trusted planning dependencies.
type PlanContinuationConfig struct {
	Journal          RunJournal
	Runs             RunDirectoryFactory
	Blueprints       l1.BlueprintSource
	Skills           SkillCatalogReader
	SuppressedSkills []string
	Attempts         PlanAttemptRunner
	Tokens           TokenSummaryReader
	Views            PlanViewWriter
	Bindings         PortalBindingReader
	BindingChecker   PortalBindingChecker
	Image            string
	Model            string
	ContextWindow    int64
	// BudgetPolicy is the resolved prompt-budget policy. Its zero value disables enforcement.
	BudgetPolicy l0.PromptBudgetPolicy
	// Tokenizer counts prompt tokens. Nil uses l0.EstimateTokens.
	Tokenizer         l0.Tokenizer
	PortalContext     PortalContextReader
	ConfigSource      PlanningConfigSource
	BlueprintGrant    l1.BlueprintAccessGrant
	RouteReplay       l0.ReplayMode
	RoutePlan         l0.ProviderRoutePlan
	ProviderSelection l0.ProviderSelection
	RemoteCeiling     func(route l0.CompatibleRoute) (leaf.DataClassification, bool)
	Provider          ProviderBroker
	IncludeReasoning  bool
	PolicyRevision    string
	Clock             func() time.Time
	NewID             func() (string, error)
	Logger            *slog.Logger
}

// PlanContinuation runs the planning half of an admitted run.
type PlanContinuation struct {
	cfg PlanContinuationConfig
}

// NewPlanContinuation validates one continuation configuration.
func NewPlanContinuation(cfg PlanContinuationConfig) (*PlanContinuation, error) {
	if cfg.Journal == nil || cfg.Runs == nil || cfg.Blueprints == nil || cfg.Skills == nil ||
		cfg.Attempts == nil || cfg.Tokens == nil || cfg.Views == nil || cfg.Image == "" ||
		cfg.Clock == nil || cfg.NewID == nil {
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
	prep, err := c.preparePlan(ctx, admitted)
	if err != nil || prep.stopped {
		return err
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
	digest, err := c.publishPlan(ctx, admitted, plan)
	if err != nil {
		return err
	}
	c.append(ctx, EventPlanParsed, admitted, map[string]any{fieldPlanDigest: digest})
	if err := c.commitPlanState(ctx, admitted, digest); err != nil {
		return err
	}
	if err := c.writeView(ctx, admitted, planViewState{
		run: prep.run, request: prep.request, parsed: admitted.Parsed, plan: plan,
		thought: envelope.Thought, digest: digest,
	}); err != nil {
		c.cfg.Logger.Error(RecordPlanViewWriteFailed, fieldRunID, string(admitted.RunID),
			fieldReasonCode, "write_failed")
		return err
	}
	c.append(ctx, EventPlanCreated, admitted, map[string]any{fieldPlanDigest: digest})
	c.append(ctx, EventRequestPlanned, admitted, map[string]any{fieldPlanDigest: digest})
	return nil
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
	binding, found, err := c.cfg.Bindings.PortalBinding(ctx, admitted.RequestSHA256, alias)
	if err != nil {
		return planContextOutcome{}, c.failRun(ctx, admitted, "portal_binding_unreadable")
	}
	if !found {
		return planContextOutcome{}, c.parkRun(ctx, admitted,
			reasonPortalBindingMissing, leaf.EscalationKindAccessDenied)
	}
	if refusal := c.cfg.BindingChecker.BindingRefusal(ctx, binding); refusal != "" {
		return planContextOutcome{}, c.parkStaleBinding(ctx, admitted, refusal)
	}
	result := planContextOutcome{
		classification: leaf.DataClassificationInternal, binding: &binding, allowed: true,
	}
	if c.cfg.PortalContext == nil {
		return result, nil
	}
	names, err := c.cfg.PortalContext.BuildListing(ctx, binding)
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
		result, err := c.cfg.Attempts.RunPlanAttempt(ctx, PlanAttemptSpec{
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

func (c *PlanContinuation) failRun(ctx context.Context, admitted AdmittedIngress, reason string) error {
	return c.failRunWith(ctx, admitted, reason)
}

func (c *PlanContinuation) failRunWith(
	ctx context.Context, admitted AdmittedIngress, reason string, extraEvents ...string,
) error {
	digest := PlanReplyDigest(admitted.RunJSON)
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, err := tx.RunEvents(admitted.RunID)
		if err != nil {
			return err
		}
		event, err := l0.TransitionRunState(admitted.RunID, digest, events, leaf.RunStateFailed)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: event,
		}
		if err := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); err != nil {
			return err
		}
		inputs := []l1.JournalInput{c.journalRow(admitted, EventRequestFailed, map[string]any{
			fieldReasonCode: reason,
		})}
		for _, extra := range extraEvents {
			inputs = append(inputs, c.journalRow(admitted, extra, map[string]any{fieldReasonCode: reason}))
		}
		return tx.AppendInputs(inputs)
	})
	if err != nil {
		c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
		return err
	}
	c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
	return nil
}

// bindingRefusal rechecks the binding of a portal run. A run without a portal has no binding to check.
func (c *PlanContinuation) bindingRefusal(ctx context.Context, planning planContextOutcome) string {
	if planning.binding == nil {
		return ""
	}
	return c.cfg.BindingChecker.BindingRefusal(ctx, *planning.binding)
}

// parkStaleBinding parks a portal run whose binding the broker refused, and logs the broker reason.
func (c *PlanContinuation) parkStaleBinding(ctx context.Context, admitted AdmittedIngress, refusal string) error {
	return c.parkRunWith(ctx, admitted, reasonPortalBindingStale, leaf.EscalationKindAccessDenied,
		fieldBindingRefusal, refusal)
}

func (c *PlanContinuation) parkRun(
	ctx context.Context, admitted AdmittedIngress, reason string, kind leaf.EscalationKind,
) error {
	return c.parkRunWith(ctx, admitted, reason, kind)
}

// parkRunWith parks the run and adds the extra key-value pairs to the run.parked record.
func (c *PlanContinuation) parkRunWith(
	ctx context.Context, admitted AdmittedIngress, reason string, kind leaf.EscalationKind, extra ...any,
) error {
	events, err := c.runEvents(ctx, admitted.RunID)
	if err != nil {
		return err
	}
	escalationID := c.newID()
	decisionID := c.newID()
	raw := encodeEscalation(admitted.RunID, escalationID, kind, reason)
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	result, err := runDir.ParkForEscalation(ctx, PlanReplyDigest(admitted.RunJSON), events, raw,
		leaf.DecisionID(decisionID), c.policyRevision())
	if err != nil {
		return c.failRun(ctx, admitted, "park_failed")
	}
	_, err = c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: result.RunEvent,
		}
		if appendErr := tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry}); appendErr != nil {
			return appendErr
		}
		if result.Security == nil {
			return nil
		}
		input, inputErr := l1.SecurityJournalInput(*result.Security)
		if inputErr != nil {
			return inputErr
		}
		input.ID, input.TraceID = c.newID(), admitted.TraceID
		input.Actor, input.Timestamp = daemonActor, c.cfg.Clock()
		return tx.AppendInputs([]l1.JournalInput{input})
	})
	if err != nil {
		c.cfg.Logger.Error(RecordRunFailed, fieldRunID, string(admitted.RunID), fieldReasonCode, reason)
		return err
	}
	attrs := make([]any, 0, parkedRecordAttrs+len(extra))
	attrs = append(attrs, fieldRunID, string(admitted.RunID),
		fieldEscalationID, escalationID, fieldEscalationKind, string(kind), fieldReasonCode, reason)
	c.cfg.Logger.Warn(RecordRunParked, append(attrs, extra...)...)
	return nil
}

func (c *PlanContinuation) runEvents(
	ctx context.Context, runID leaf.RunID,
) ([]schemas.FactoryEvent, error) {
	var events []schemas.FactoryEvent
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		found, err := tx.RunEvents(runID)
		if err != nil {
			return err
		}
		events = found
		return nil
	})
	return events, err
}

func (c *PlanContinuation) policyRevision() string { return policyRevisionOf(c.cfg.PolicyRevision) }

func encodeEscalation(
	runID leaf.RunID, escalationID string, kind leaf.EscalationKind, reason string,
) []byte {
	raw, _ := json.Marshal(map[string]any{
		"schema_version":    1,
		"escalation_id":     escalationID,
		fieldRunID:          string(runID),
		fieldEscalationKind: string(kind),
		"required_decision": map[string]any{
			"gate": string(leaf.DecisionGatePlan),
		},
		"context":  reason,
		"options":  []string{},
		"not_done": []string{},
	})
	return raw
}

func (c *PlanContinuation) journalRow(
	admitted AdmittedIngress, action string, payload map[string]any,
) l1.JournalInput {
	encoded, _ := json.Marshal(payload)
	return l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
}

// runEnrichment returns the stored enrichment of one admitted run. A missing or unreadable slot keeps the original.
func (c *PlanContinuation) runEnrichment(ctx context.Context, runID leaf.RunID) string {
	run, err := c.cfg.Runs(runID)
	if err != nil {
		return ""
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, slotRequestEnriched)
	if err != nil {
		return ""
	}
	raw, err := run.ReadRunContent(ctx, slot)
	if err != nil {
		return ""
	}
	return string(raw)
}

// builtPrompt is one assembled planning prompt and the limits that every validation retry of it must fit.
type builtPrompt struct {
	text         string
	feedback     l0.PlanFeedbackLimits
	budget       l0.PromptBudget
	match        *l0.SkillMatchResult
	matchedTools [][]string
	agentRole    string
	resolved     *resolvedSkills
}

// resolvedSkills carries the kept skills.resolved payload of one admitted run.
type resolvedSkills struct {
	skillIDs   []string
	pinned     []string
	matched    []string
	defaults   []string
	suppressed []string
}

const (
	outputContractSkillPlan        = "response-contract"
	outputContractSkillAnalysis    = "response-contract-code-analysis"
	outputContractSkillSecurity    = "response-contract-security-analysis"
	outputContractSkillQA          = "response-contract-qa"
	outputContractSkillPerformance = "response-contract-performance"
	outputContractSkillVerdict     = "response-contract-judge"
	unknownAgentRole               = "unknown"
)

func resolvedDefaultSkills(
	contract schemas.Field[leaf.OutputContract], defaults []string,
) []string {
	ids := make([]string, 0, len(defaults)+1)
	if contract.IsSet() {
		if skill := outputContractSkill(contract.Value); skill != "" {
			ids = append(ids, skill)
		}
	}
	for _, id := range defaults {
		if id != "" && !slices.Contains(ids, id) {
			ids = append(ids, id)
		}
	}
	return ids
}

func outputContractSkill(contract leaf.OutputContract) string {
	switch contract {
	case leaf.OutputContractPlan:
		return outputContractSkillPlan
	case leaf.OutputContractAnalysis:
		return outputContractSkillAnalysis
	case leaf.OutputContractSecurity:
		return outputContractSkillSecurity
	case leaf.OutputContractQA:
		return outputContractSkillQA
	case leaf.OutputContractPerformance:
		return outputContractSkillPerformance
	case leaf.OutputContractVerdict:
		return outputContractSkillVerdict
	default:
		return ""
	}
}

// presentSuppressedSkills returns the suppressed ids that are present in the merged set, in merge order.
func presentSuppressedSkills(merged, suppressed []string) []string {
	present := make([]string, 0)
	for _, id := range merged {
		if slices.Contains(suppressed, id) {
			present = append(present, id)
		}
	}
	return present
}

// filterSuppressedSkills removes the suppressed ids from the loaded skill context.
func filterSuppressedSkills(skills *l0.SkillsContext, suppressed []string) *l0.SkillsContext {
	if skills == nil || len(suppressed) == 0 {
		return skills
	}
	matches := make([]l0.SkillMatch, 0, len(skills.Matched))
	for _, match := range skills.Matched {
		if !slices.Contains(suppressed, match.SkillID) {
			matches = append(matches, match)
		}
	}
	if len(matches) == 0 {
		return nil
	}
	return &l0.SkillsContext{Matched: matches, TotalAvailable: int64(len(matches))}
}

// filterSuppressedMatchedTools drops the matched-skill tool entries for suppressed matched ids.
func filterSuppressedMatchedTools(matchedIDs []string, matchedTools [][]string, suppressed []string) [][]string {
	if len(suppressed) == 0 || len(matchedTools) == 0 || len(matchedTools) != len(matchedIDs) {
		return matchedTools
	}
	filtered := make([][]string, 0, len(matchedTools))
	for index, tools := range matchedTools {
		if slices.Contains(suppressed, matchedIDs[index]) {
			continue
		}
		filtered = append(filtered, tools)
	}
	return filtered
}

// buildPrompt returns the assembled prompt, or the refusal reason when the skills cannot load
// (skill_load_failed) or the prompt cannot fit its budget (prompt_budget_exceeded).
//
//nolint:revive // The explicit inputs keep prompt assembly readable.
func (c *PlanContinuation) buildPrompt(
	ctx context.Context, snapshot PlanningConfigSnapshot, request schemas.FactoryRequest, run schemas.Run,
	loaded l1.LoadedBlueprint, parsed l0.ParsedRequestFile, portalContext string,
	analysis *schemas.RequestAnalysis,
) (prompt builtPrompt, refusal string) {
	requested := requestedSkills(parsed.Frontmatter.Skills)
	defaults := resolvedDefaultSkills(loaded.Frontmatter.OutputContract, loaded.Frontmatter.DefaultSkills.Value)
	match := l0.SkillMatchRequest{
		Text: parsed.Body, Tags: l0.NormalizeFrontmatterList(parsed.Frontmatter.Tags),
	}
	if analysis != nil {
		match = l0.ApplyAnalysis(match, *analysis)
	}
	loadedSkills, err := c.cfg.Skills.LoadSkills(ctx, SkillLoadRequest{
		Requested: requested, Defaults: defaults,
		Match: match, Settings: snapshot.Config.Skills,
	})
	if err != nil {
		return builtPrompt{}, reasonSkillLoadFailed
	}
	matchedIDs := make([]string, 0)
	if loadedSkills.Match != nil {
		for _, match := range loadedSkills.Match.Matched {
			matchedIDs = append(matchedIDs, match.SkillID)
		}
	}
	suppressed := presentSuppressedSkills(
		l0.MergePlanningSkills(requested, matchedIDs, defaults, nil), c.cfg.SuppressedSkills,
	)
	resolved := &resolvedSkills{
		skillIDs: l0.MergePlanningSkills(requested, matchedIDs, defaults, c.cfg.SuppressedSkills),
		pinned:   append([]string{}, requested...), matched: matchedIDs, defaults: defaults,
		suppressed: suppressed,
	}
	agentRole := loaded.AgentRole
	if agentRole == "" {
		agentRole = unknownAgentRole
	}
	skills := filterSuppressedSkills(loadedSkills.Skills, c.cfg.SuppressedSkills)
	matchedTools := filterSuppressedMatchedTools(matchedIDs, loadedSkills.MatchedTools, c.cfg.SuppressedSkills)
	model := run.Agent.Model
	if model == "" {
		model = c.cfg.Model
	}
	result, err := l0.AssemblePlanningPrompt(l0.PlanningPromptInput{
		Blueprint: loaded.SystemPrompt, TaskBody: request.Objective, Enrichment: c.runEnrichment(ctx, run.RunID),
		Skills:        skills,
		PortalContext: portalContext, ModelID: model, ContextWindow: c.cfg.ContextWindow,
		BudgetPolicy: c.cfg.BudgetPolicy, Tokenizer: c.cfg.Tokenizer,
	})
	if err != nil {
		return builtPrompt{
			match: loadedSkills.Match, matchedTools: matchedTools,
			agentRole: agentRole, resolved: resolved,
		}, reasonPromptBudgetExceeded
	}
	c.cfg.Logger.Info(RecordPlanningPromptBudget, fieldRunID, string(run.RunID),
		fieldIncluded, result.Included, fieldDropped, result.Dropped)
	feedback := l0.PlanFeedbackLimits{
		MaxBytes: leaf.MaxPlanningPromptBytes, Tokenizer: c.cfg.Tokenizer, ModelID: model,
	}
	// A retry prompt fits the same token total as the first prompt; a relaxed budget keeps the byte bound only.
	if l0.PromptBudgetEnforced(c.cfg.BudgetPolicy, false) {
		feedback.MaxTokens = result.Budget.TotalBudgetTokens
	}
	return builtPrompt{
		text: result.Prompt, feedback: feedback, budget: result.Budget,
		match: loadedSkills.Match, matchedTools: matchedTools,
		agentRole: agentRole, resolved: resolved,
	}, ""
}

func (c *PlanContinuation) journalSkillRows(
	ctx context.Context, admitted AdmittedIngress, prompt builtPrompt,
) error {
	if prompt.match != nil {
		if err := c.appendRequired(ctx, EventSkillsMatchCompleted, admitted,
			skillsMatchCompletedPayload(*prompt.match)); err != nil {
			return err
		}
	}
	if prompt.resolved != nil {
		c.append(ctx, EventSkillsResolved, admitted, skillsResolvedPayload(prompt.agentRole, *prompt.resolved))
	}
	return nil
}

func skillsResolvedPayload(agentRole string, resolved resolvedSkills) map[string]any {
	return map[string]any{
		"agent_role":           agentRole,
		"skill_ids":            resolved.skillIDs,
		"skill_count":          len(resolved.skillIDs),
		"pinned_skill_ids":     resolved.pinned,
		"matched_skill_ids":    resolved.matched,
		"default_skill_ids":    resolved.defaults,
		"suppressed_skill_ids": resolved.suppressed,
	}
}

func skillsMatchCompletedPayload(result l0.SkillMatchResult) map[string]any {
	ids := make([]string, 0, len(result.Matched))
	confidences := make(map[string]float64, len(result.Matched))
	triggers := make(map[string]string, len(result.Matched))
	for _, match := range result.Matched {
		ids = append(ids, match.SkillID)
		confidences[match.SkillID] = match.Confidence
		triggers[match.SkillID] = result.TriggersSourceByName[match.SkillID]
	}
	return map[string]any{
		"matched_skill_ids":       ids,
		"matched_count":           len(result.Matched),
		"confidence_by_name":      confidences,
		"triggers_source_by_name": triggers,
		"total_available":         result.TotalAvailable,
		"max_per_request":         result.MaxPerRequest,
		"budget_truncated":        result.BudgetTruncated,
	}
}

// requestedSkills reads the request skill pins with the kept normalizer: a YAML list, one string, a comma list or a
// JSON-array string. Duplicates stay; l0.MergePlanningSkills keeps the first.
func requestedSkills(raw json.RawMessage) []string {
	return l0.NormalizeFrontmatterList(raw)
}

func (c *PlanContinuation) publishPlan(
	ctx context.Context, admitted AdmittedIngress, plan schemas.Plan,
) (string, error) {
	runDir, err := c.cfg.Runs(admitted.RunID)
	if err != nil {
		return "", err
	}
	slot, err := l1.NewRunSlot(l1.RunSlotPlan, PlanSlotItem)
	if err != nil {
		return "", err
	}
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		return "", err
	}
	published, err := runDir.PublishRunContent(ctx, slot, encoded)
	if err != nil {
		return "", err
	}
	stored, err := runDir.ReadRunContent(ctx, slot)
	if err != nil {
		return "", err
	}
	if _, err = schemas.DecodePlan(stored, schemas.DefaultLimits()); err != nil {
		return "", err
	}
	return published.Digest, nil
}

func (c *PlanContinuation) commitPlanState(ctx context.Context, admitted AdmittedIngress, digest string) error {
	_, err := c.cfg.Journal.WithWriteTx(ctx, func(tx l1.JournalTx) error {
		events, err := tx.RunEvents(admitted.RunID)
		if err != nil {
			return err
		}
		event, err := l0.TransitionRunState(
			admitted.RunID, leaf.Digest(digest), events, leaf.RunStateAwaitingPlanApproval,
		)
		if err != nil {
			return err
		}
		entry := l1.FactoryJournalEntry{
			Envelope: l1.JournalEnvelope{
				ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, Timestamp: c.cfg.Clock(),
			},
			Event: event,
		}
		return tx.AppendFactoryEvents(admitted.RunID, []l1.FactoryJournalEntry{entry})
	})
	return err
}

// planViewState carries the parsed plan and trusted facts of one view.
type planViewState struct {
	run     schemas.Run
	request schemas.FactoryRequest
	parsed  l0.ParsedRequestFile
	plan    schemas.Plan
	thought string
	digest  string
}

func (c *PlanContinuation) writeView(
	ctx context.Context, admitted AdmittedIngress, state planViewState,
) error {
	usage, err := c.cfg.Tokens.RunTokenSummary(ctx, admitted.TraceID)
	if err != nil {
		return err
	}
	// The view keeps the originating request subject and never the subject the model wrote, as the frozen
	// PlanWriter does. A request without a subject gives a view without one.
	subject := ""
	if state.parsed.Frontmatter.Subject != nil {
		subject = *state.parsed.Frontmatter.Subject
	}
	targetBranch := state.run.WorkingBranch
	if state.parsed.Frontmatter.TargetBranch != nil && *state.parsed.Frontmatter.TargetBranch != "" {
		targetBranch = *state.parsed.Frontmatter.TargetBranch
	}
	portal := ""
	if state.parsed.Frontmatter.Portal != nil {
		portal = *state.parsed.Frontmatter.Portal
	}
	filename, markdown, err := l0.RenderPlanMarkdown(l0.PlanRenderInput{
		Plan: state.plan, Thought: state.thought, RequestID: string(admitted.RequestID),
		TraceID: admitted.TraceID, AgentRole: state.run.Agent.Blueprint, Model: state.run.Agent.Model,
		Portal: portal, TargetBranch: targetBranch, Subject: subject, CreatedAt: c.cfg.Clock(),
		IncludeReasoning: c.cfg.IncludeReasoning, Usage: usage,
	})
	if err != nil {
		return err
	}
	if err := c.cfg.Views.WritePlanView(ctx, filename, []byte(markdown)); err != nil {
		return err
	}
	c.cfg.Logger.Info(RecordPlanViewWritten, fieldRunID, string(admitted.RunID),
		fieldRequestID, string(state.request.RequestID), fieldPlanDigest, state.digest)
	return nil
}

func (c *PlanContinuation) append(
	ctx context.Context, action string, admitted AdmittedIngress, payload map[string]any,
) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return
	}
	row := l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row}); err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, reasonAuditUnavailable, fieldEvent, action)
	}
}

func (c *PlanContinuation) appendRequired(
	ctx context.Context, action string, admitted AdmittedIngress, payload map[string]any,
) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	row := l1.JournalInput{
		ID: c.newID(), TraceID: admitted.TraceID, Actor: daemonActor, ActionType: action,
		Payload: encoded, Timestamp: c.cfg.Clock(),
	}
	if _, err = c.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{row}); err != nil {
		c.cfg.Logger.Error(recordRunRefused, fieldReasonCode, reasonAuditUnavailable, fieldEvent, action)
		return err
	}
	return nil
}

func (c *PlanContinuation) newID() string {
	id, err := c.cfg.NewID()
	if err != nil {
		return ""
	}
	return id
}

// PlanReplyDigest returns the SHA-256 digest of one plan reply.
func PlanReplyDigest(reply []byte) leaf.Digest {
	sum := sha256.Sum256(reply)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

// RequestFileReader reads one watched request file.
type RequestFileReader interface {
	ReadRequestFile(ctx context.Context, name string) ([]byte, error)
}
