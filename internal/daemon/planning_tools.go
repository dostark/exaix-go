package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventPlanningToolsUnported is the Go-only action of granted catalog tools that are not ported.
	EventPlanningToolsUnported = "planning.tools.unported"
	// EventPlanningToolLoopCompleted is the kept action of a completed planning tool loop.
	EventPlanningToolLoopCompleted = "planning.tools.completed"
	// EventPlanningToolLoopAborted is the kept action of an aborted planning tool loop.
	EventPlanningToolLoopAborted = "planning.tools.aborted"
	// EventContextBudgetExceeded is the kept action of a native round over its prompt budget.
	EventContextBudgetExceeded = "context.budget.exceeded"

	skipGuardrailUnported                leaf.PlanningToolsSkipReason = "guardrail_unported"
	skipNoGrantedTools                   leaf.PlanningToolsSkipReason = "no_granted_tools"
	skipClassificationExceedsDestination leaf.PlanningToolsSkipReason = "classification_exceeds_destination"

	planningLoopJSONSchema     = true
	planningEventTarget        = "planning"
	planningDeadlineError      = "deadline_exceeded"
	planningPortalReadDeny     = "portal_read_denied"
	planningUnportedToolsField = "tools"
	toolLimitsMaxGrep          = 200
	toolLimitsMinGrep          = 1
	toolLimitsDefaultGrep      = 50
	planningTokenSource        = "tokenizer_estimate" //nolint:gosec // Payload field value, not a credential.
	planningTurnMessageCount   = 2
	planningSectionSystem      = "system"
	planningSectionPlan        = "plan"
	planningSectionPortal      = "portalKnowledge"
	planningSectionMemory      = "memory"
	planningSectionSkills      = "skills"
	planningSectionLoopHistory = "loopHistory"
	maxPlanningRounds          = 10
	minPlanningRounds          = 1
	maxPlanningTokens          = 50000
	minPlanningTokens          = 256
	maxPlanningCalls           = 20
	minPlanningCalls           = 1

	planningMemoryToolUnavailable = "memory search unavailable"
	planningMemoryToolQueryNeeded = "memory query is required"
	planningMemoryDefaultLimit    = 5
	planningMemoryMaxLimit        = 20
	planningMemorySnippetTokens   = 64
	planningMemorySnippetBytes    = 1024
	planningMemorySnippetEllipsis = "..."
	planningParamQuery            = "query"
	planningParamLimit            = "limit"
	planningToolResultMismatch    = "planning_tool_results_mismatch"
)

// PortalToolLimits carries per-round read-tool bounds without importing the readtools package.
type PortalToolLimits struct {
	MaxResultBytes  int
	GrepMaxResults  int
	GrepExcludeDirs []string
}

// PortalToolRequest asks the portal broker to execute one round of read tools.
type PortalToolRequest struct {
	TraceID    string
	Alias      string
	GrantID    leaf.GrantID
	Generation uint64
	Limits     PortalToolLimits
	Calls      []l0.ProviderToolCall
}

// PlanningToolsSpec carries one engaged planning attempt's binding and loop configuration.
type PlanningToolsSpec struct {
	Binding      PortalBinding
	Loop         l0.PlanningLoopConfig
	PromptBudget *l0.PromptBudget
}

// PlanningToolSessionConfig is the trusted input of one planning tool session.
type PlanningToolSessionConfig struct {
	AttemptID, TraceID string
	Role               string
	ProviderSelection  l0.ProviderSelection
	RoutePlan          l0.ProviderRoutePlan
	Binding            PortalBinding
	Loop               l0.PlanningLoopConfig
	PromptBudget       *l0.PromptBudget
	Classification     leaf.DataClassification
	RouteRestriction   leaf.RouteRestriction
	ConfigSource       func() PlanningConfigSnapshot
	BindingChecker     func(ctx context.Context, binding PortalBinding) string
	Tokenizer          l0.Tokenizer
	Provider           ProviderBroker
	Portal             func(ctx context.Context, req PortalToolRequest) ([]l0.ToolCallResult, error)
	MemorySearch       func(ctx context.Context, query l0.MemoryQuery) ([]schemas.MemoryHit, error)
	Journal            Journal
	Clock              func() time.Time
	NewID              func() (string, error)
	Logger             *slog.Logger
}

// PlanningToolSession drives one engaged planning claim through provider rounds.
type PlanningToolSession struct {
	cfg PlanningToolSessionConfig
}

type planningToolsCompletedPayload struct {
	Rounds           int    `json:"rounds"`
	ToolCalls        int    `json:"toolCalls"`
	StopReason       string `json:"stopReason"`
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
}

type planningToolsAbortedPayload struct {
	Rounds           int    `json:"rounds"`
	ToolCalls        int    `json:"toolCalls"`
	PromptTokens     int    `json:"promptTokens"`
	CompletionTokens int    `json:"completionTokens"`
	Error            string `json:"error"`
}

type planningBudgetExceededPayload struct {
	Model         string           `json:"model"`
	SectionCounts map[string]int64 `json:"section_counts"`
	Limit         int64            `json:"limit"`
	InputTokens   int64            `json:"input_tokens"`
	TokenSource   string           `json:"token_source"`
}

type memoryToolResult struct {
	ContentTrust string          `json:"content_trust"`
	Results      []memoryToolHit `json:"results"`
}

type memoryToolHit struct {
	ID         string                   `json:"id"`
	Kind       leaf.MemoryType          `json:"kind"`
	Portal     string                   `json:"portal,omitempty"`
	Title      string                   `json:"title"`
	Snippet    string                   `json:"snippet"`
	Tags       []string                 `json:"tags"`
	Trust      schemas.MemoryTrust      `json:"trust"`
	Provenance schemas.MemoryProvenance `json:"provenance"`
	Score      float64                  `json:"score"`
}

type planningSessionError struct {
	text   string
	reason leaf.ProviderReason
}

func (e *planningSessionError) Error() string { return e.text }

// NewPlanningToolSession validates one session configuration and returns its session.
func NewPlanningToolSession(cfg PlanningToolSessionConfig) (*PlanningToolSession, error) {
	if cfg.TraceID == "" || cfg.Role == "" || cfg.ConfigSource == nil || cfg.BindingChecker == nil ||
		cfg.Provider == nil || cfg.Portal == nil || cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil {
		return nil, errors.New("planning_tool_session_config_invalid")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &PlanningToolSession{cfg: cfg}, nil
}

// Run drives the grouped-round planning loop until a final response or a failure.
func (s *PlanningToolSession) Run(ctx context.Context, attemptID string) (l0.ProviderRoundResponse, error) {
	if attemptID == "" {
		attemptID = s.cfg.AttemptID
	}
	loop, err := l0.NewPlanningToolLoop(s.cfg.Loop, s.cfg.Tokenizer)
	if err != nil {
		failure := &planningSessionError{text: err.Error(), reason: leaf.ProviderErrorReason}
		s.abort(ctx, nil, nil, failure)
		return l0.ProviderRoundResponse{}, providerReasonErr(failure.reason)
	}
	pending, final, failure := s.driveLoop(ctx, loop, attemptID)
	if failure != nil {
		failure = s.failureForContext(ctx, failure)
		s.abort(ctx, loop, pending, failure)
		return l0.ProviderRoundResponse{}, providerReasonErr(failure.reason)
	}
	return final, nil
}

type planningStepResult struct {
	pending []l1.JournalInput
	final   l0.ProviderRoundResponse
	done    bool
}

func (s *PlanningToolSession) emptyFinalFallback(
	ctx context.Context, attemptID string,
) (planningStepResult, *planningSessionError) {
	completion, err := s.cfg.Provider.Complete(ctx, AdmittedCompletion{
		AttemptID: attemptID, TraceID: s.cfg.TraceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: s.cfg.Loop.BasePrompt, Task: AttemptTaskPlan, Classification: s.cfg.Classification,
		Restriction: toolRoundRouteRestriction(s.cfg.RouteRestriction),
	})
	if err != nil {
		return planningStepResult{}, sessionFailureFromError(ctx, err)
	}
	return planningStepResult{
		final: l0.ProviderRoundResponse{
			Model: completion.Model, Content: completion.Content, FinishReason: completion.FinishReason,
		},
		done: true,
	}, nil
}

func (s *PlanningToolSession) completeRound(
	ctx context.Context, attemptID string, pending []l1.JournalInput, req l0.ProviderRoundRequest,
) (l0.ProviderRoundResponse, *planningSessionError) {
	resp, err := s.cfg.Provider.CompleteRound(ctx, AdmittedRound{
		AttemptID: attemptID, TraceID: s.cfg.TraceID, Mode: attempt.WorkerModeSandboxed,
		Task: AttemptTaskPlan, Classification: s.cfg.Classification,
		PendingInputs: pending, Request: req,
		Restriction: toolRoundRouteRestriction(s.cfg.RouteRestriction),
	})
	if err != nil {
		return l0.ProviderRoundResponse{}, sessionFailureFromError(ctx, err)
	}
	return resp, nil
}

// toolRoundRouteRestriction keeps a portal carrier and pins a plain tool round to its route.
func toolRoundRouteRestriction(restriction leaf.RouteRestriction) leaf.RouteRestriction {
	if restriction == leaf.RouteRestrictionNone {
		return leaf.RouteRestrictionPlanningToolRound
	}
	return restriction
}

func (s *PlanningToolSession) preflightNativeRound(
	snapshot PlanningConfigSnapshot, req l0.ProviderRoundRequest,
) (*l1.JournalInput, *planningSessionError) {
	if s.cfg.PromptBudget == nil {
		return nil, nil
	}
	route, err := l0.ResolveRouteForSelection(snapshot.Config, s.cfg.RoutePlan, s.cfg.ProviderSelection)
	if err != nil {
		return nil, &planningSessionError{text: err.Error(), reason: mapRouteError(err)}
	}
	body, err := s.preflightRoundBody(snapshot, route, req)
	if err != nil {
		return nil, &planningSessionError{text: err.Error(), reason: mapBuildError(err)}
	}
	measureModel := measureModelForRoute(route)
	measure, err := l0.MeasureCompatibleInput(s.cfg.Tokenizer, measureModel, req.Prompt, body.Body)
	if err != nil {
		return nil, &planningSessionError{text: err.Error(), reason: leaf.ProviderResponseInvalid}
	}
	budget := *s.cfg.PromptBudget
	limit := max(int64(0), budget.TotalBudgetTokens-budget.SafetyBufferTokens)
	if measure.Tokens <= limit {
		return nil, nil
	}
	sections := nativeSectionCounts(s.cfg.Tokenizer, measureModel, req, body.Body, measure.Tokens)
	input, err := s.newInput(EventContextBudgetExceeded, route.Model, planningBudgetExceededPayload{
		Model: route.Model, SectionCounts: sections, Limit: limit,
		InputTokens: measure.Tokens, TokenSource: planningTokenSource,
	})
	if err != nil {
		return nil, &planningSessionError{
			text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
		}
	}
	return &input, &planningSessionError{
		text: string(leaf.ProviderContextBudgetExceeded), reason: leaf.ProviderContextBudgetExceeded,
	}
}

func (s *PlanningToolSession) preflightRoundBody(
	snapshot PlanningConfigSnapshot, route l0.CompatibleRoute, req l0.ProviderRoundRequest,
) (l0.CompatibleChatRequest, error) {
	if route.Kind == l0.RouteKindOpenRouter {
		routeID := s.cfg.ProviderSelection.RouteID
		if routeID == (l0.RouteID{}) {
			routeID = l0.RouteID{
				Provider: s.cfg.ProviderSelection.Provider, Model: s.cfg.ProviderSelection.Model,
			}
		}
		return buildRouteRequest(
			snapshot.Config, s.cfg.RoutePlan, routeID, route,
			l0.RouteRequest{
				TraceID: s.cfg.TraceID, Classification: s.cfg.Classification,
				Prompt: req.Prompt, Round: &req,
			},
			false,
		)
	}
	return l0.BuildCompatibleChatToolRequest(route, req)
}

func (s *PlanningToolSession) driveLoop(
	ctx context.Context, loop *l0.PlanningToolLoop, attemptID string,
) ([]l1.JournalInput, l0.ProviderRoundResponse, *planningSessionError) {
	state := planningStepResult{}
	for {
		next, failure := s.nextRound(ctx, loop, attemptID, state.pending)
		if failure != nil {
			return next.pending, l0.ProviderRoundResponse{}, failure
		}
		state = next
		if state.done {
			return nil, state.final, nil
		}
	}
}

func (s *PlanningToolSession) nextRound(
	ctx context.Context, loop *l0.PlanningToolLoop, attemptID string, pending []l1.JournalInput,
) (planningStepResult, *planningSessionError) {
	snapshot := s.cfg.ConfigSource()
	if failure := s.prepareRound(ctx, loop, snapshot); failure != nil {
		return planningStepResult{pending: pending}, failure
	}
	req, err := loop.NextRequest()
	if err != nil {
		return planningStepResult{pending: pending}, &planningSessionError{
			text: err.Error(), reason: leaf.ProviderResponseInvalid,
		}
	}
	if req.NativeConversation != nil {
		budgetInput, failure := s.preflightNativeRound(snapshot, req)
		if budgetInput != nil {
			pending = append(slices.Clone(pending), *budgetInput)
		}
		if failure != nil {
			return planningStepResult{pending: pending}, failure
		}
	}
	response, failure := s.completeRound(ctx, attemptID, pending, req)
	if failure != nil {
		return planningStepResult{pending: pending}, failure
	}
	step, failure := s.acceptResponse(loop, response)
	if failure != nil {
		return planningStepResult{}, failure
	}
	nextPending, failure := s.eventInputs(nil, step.Events)
	if failure != nil {
		return planningStepResult{pending: nextPending}, failure
	}
	if step.Done {
		return s.finishRound(ctx, loop, attemptID, nextPending, step)
	}
	if len(step.Dispatch) == 0 {
		return planningStepResult{pending: nextPending}, nil
	}
	results, failure := s.executeTools(ctx, loop, snapshot, step.Dispatch)
	if failure != nil {
		return planningStepResult{pending: nextPending}, failure
	}
	nextPending, failure = s.eventInputs(nextPending, results)
	return planningStepResult{pending: nextPending}, failure
}

func (s *PlanningToolSession) prepareRound(
	ctx context.Context, loop *l0.PlanningToolLoop, snapshot PlanningConfigSnapshot,
) *planningSessionError {
	if failure := s.checkRound(ctx, snapshot); failure != nil {
		return failure
	}
	return s.refreshRoundPolicy(loop, snapshot)
}

func (s *PlanningToolSession) finishRound(
	ctx context.Context, loop *l0.PlanningToolLoop, attemptID string,
	pending []l1.JournalInput, step l0.RoundStep,
) (planningStepResult, *planningSessionError) {
	if completeErr := s.complete(ctx, loop, pending, step.StopReason); completeErr != nil {
		return planningStepResult{}, completeErr
	}
	if step.StopReason == leaf.PlanningToolLoopStopReasonEmptyFinal {
		return s.emptyFinalFallback(ctx, attemptID)
	}
	return planningStepResult{final: step.Final, done: true}, nil
}

func (s *PlanningToolSession) refreshRoundPolicy(
	loop *l0.PlanningToolLoop, snapshot PlanningConfigSnapshot,
) *planningSessionError {
	toolsCfg, planningCfg := normalizePlanningConfigs(snapshot.Config)
	policy, err := l0.ResolveToolsRoundPolicy(toolsCfg, planningCfg, leaf.ToolsRoundLoopPlanning)
	if err != nil {
		return &planningSessionError{text: err.Error(), reason: leaf.ProviderScopeDenied}
	}
	loop.SetPolicy(policy)
	return nil
}

func nativeSectionCounts(
	tok l0.Tokenizer, model string, req l0.ProviderRoundRequest, body []byte, total int64,
) map[string]int64 {
	sections := map[string]int64{
		planningSectionSystem: 0, planningSectionPlan: 0, planningSectionPortal: 0,
		planningSectionMemory: 0, planningSectionSkills: 0, planningSectionLoopHistory: 0,
	}
	historyCount := 0
	if req.NativeConversation != nil {
		for _, round := range req.NativeConversation.Rounds {
			historyCount += 1 + len(round.Calls)
		}
		historyCount += len(req.NativeConversation.Turns) * planningTurnMessageCount
	} else if req.PriorRound != nil {
		historyCount = 1 + len(req.PriorRound.Calls)
	}
	var decoded struct {
		Messages []json.RawMessage `json:"messages"`
	}
	if historyCount > 0 && json.Unmarshal(body, &decoded) == nil &&
		len(decoded.Messages) >= 1+historyCount {
		historyRaw, err := json.Marshal(decoded.Messages[1 : 1+historyCount])
		if err == nil {
			if count, _, countErr := l0.CountModelTokens(tok, string(historyRaw), model); countErr == nil {
				historyTokens := min(count, total)
				sections[planningSectionLoopHistory] = historyTokens
				sections[planningSectionSystem] = total - historyTokens
				return sections
			}
		}
	}
	sections[planningSectionSystem] = total
	return sections
}

func (s *PlanningToolSession) acceptResponse(
	loop *l0.PlanningToolLoop, response l0.ProviderRoundResponse,
) (l0.RoundStep, *planningSessionError) {
	step, err := loop.AcceptResponse(response)
	if err != nil {
		return l0.RoundStep{}, &planningSessionError{
			text: err.Error(), reason: leaf.ProviderResponseInvalid,
		}
	}
	return step, nil
}

func (s *PlanningToolSession) failureForContext(
	ctx context.Context, failure *planningSessionError,
) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	return failure
}

func (s *PlanningToolSession) executeTools(
	ctx context.Context, loop *l0.PlanningToolLoop, snapshot PlanningConfigSnapshot,
	dispatch []l0.ProviderToolCall,
) ([]l0.PlanningLoopEvent, *planningSessionError) {
	results := make([]l0.ToolCallResult, len(dispatch))
	portalCalls := make([]l0.ProviderToolCall, 0, len(dispatch))
	portalIndices := make([]int, 0, len(dispatch))
	for index, call := range dispatch {
		if call.Name == string(leaf.ToolSearchMemory) {
			results[index] = s.executeMemoryTool(ctx, call)
			continue
		}
		portalCalls = append(portalCalls, call)
		portalIndices = append(portalIndices, index)
	}
	if len(portalCalls) > 0 {
		portalResults, err := s.cfg.Portal(ctx, PortalToolRequest{
			TraceID: s.cfg.TraceID, Alias: s.cfg.Binding.Alias,
			GrantID: s.cfg.Binding.GrantID, Generation: s.cfg.Binding.Generation,
			Limits: portalToolLimits(snapshot.Config.Tools), Calls: portalCalls,
		})
		if err != nil {
			return nil, sessionFailureFromPortal(ctx, err)
		}
		if len(portalResults) != len(portalCalls) {
			return nil, &planningSessionError{text: planningToolResultMismatch, reason: leaf.ProviderResponseInvalid}
		}
		for index, result := range portalResults {
			results[portalIndices[index]] = result
		}
	}
	denials, err := brokerPathDenialEvents(dispatch, results)
	if err != nil {
		return nil, &planningSessionError{text: err.Error(), reason: leaf.ProviderResponseInvalid}
	}
	events, err := loop.AcceptResults(results)
	if err != nil {
		return nil, &planningSessionError{text: err.Error(), reason: leaf.ProviderResponseInvalid}
	}
	return append(denials, events...), nil
}

func (s *PlanningToolSession) checkRound(
	ctx context.Context, snapshot PlanningConfigSnapshot,
) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	if refusal := s.cfg.BindingChecker(ctx, s.cfg.Binding); refusal != "" {
		return &planningSessionError{
			text: string(leaf.ProviderPortalBindingStale), reason: leaf.ProviderPortalBindingStale,
		}
	}
	if !l0.CheckPortalOperationAllowed(snapshot.Config.Portals, s.cfg.Binding.Alias, s.cfg.Role,
		leaf.PortalOperationRead) {
		return &planningSessionError{text: planningPortalReadDeny, reason: leaf.ProviderScopeDenied}
	}
	return nil
}

func sessionFailureFromError(ctx context.Context, err error) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	if refusal, ok := errors.AsType[*attempt.ProviderError](err); ok {
		return &planningSessionError{text: string(refusal.Reason()), reason: refusal.Reason()}
	}
	return &planningSessionError{text: err.Error(), reason: leaf.ProviderErrorReason}
}

func sessionFailureFromPortal(ctx context.Context, err error) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	if readErr, ok := errors.AsType[*broker.ReadError](err); ok {
		reason := sessionProviderReason(readErr.Reason)
		return &planningSessionError{text: string(readErr.Reason), reason: reason}
	}
	return &planningSessionError{text: err.Error(), reason: leaf.ProviderErrorReason}
}

func sessionProviderReason(reason broker.Reason) leaf.ProviderReason {
	switch reason {
	case broker.ReasonGrantNotFound, broker.ReasonPrincipalMismatch, broker.ReasonGrantRevoked,
		broker.ReasonGrantExpired, broker.ReasonGrantPortalMismatch, broker.ReasonPortalInactive,
		broker.ReasonStaleGeneration:
		return leaf.ProviderPortalBindingStale
	case broker.ReasonAuditUnavailable:
		return leaf.ProviderAuditUnavailable
	default:
		return leaf.ProviderErrorReason
	}
}
