package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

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

// PlanningToolSession drives one engaged planning claim through provider rounds.
type PlanningToolSession interface {
	Run(ctx context.Context, attemptID string) (l0.ProviderRoundResponse, error)
}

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

// PortalToolReader executes confined read-tool calls through the portal broker.
type PortalToolReader interface {
	ExecuteReadTools(ctx context.Context, req PortalToolRequest) ([]l0.ToolCallResult, error)
}

// MemorySearcher searches the derived memory index for planning.
type MemorySearcher interface {
	SearchMemory(ctx context.Context, query l0.MemoryQuery) ([]schemas.MemoryHit, error)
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
	ConfigSource       PlanningConfigSource
	BindingChecker     PortalBindingChecker
	Tokenizer          l0.Tokenizer
	Provider           ProviderBroker
	Portal             PortalToolReader
	MemorySearch       MemorySearcher
	Journal            Journal
	Clock              func() time.Time
	NewID              func() (string, error)
	Logger             *slog.Logger
}

type planningToolSession struct {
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
func NewPlanningToolSession(cfg PlanningToolSessionConfig) (*planningToolSession, error) {
	if cfg.TraceID == "" || cfg.Role == "" || cfg.ConfigSource == nil || cfg.BindingChecker == nil ||
		cfg.Provider == nil || cfg.Portal == nil || cfg.Journal == nil || cfg.Clock == nil || cfg.NewID == nil {
		return nil, errors.New("planning_tool_session_config_invalid")
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	return &planningToolSession{cfg: cfg}, nil
}

// Run drives the grouped-round planning loop until a final response or a failure.
func (s *planningToolSession) Run(ctx context.Context, attemptID string) (l0.ProviderRoundResponse, error) {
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

func (s *planningToolSession) driveLoop(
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

func (s *planningToolSession) nextRound(
	ctx context.Context, loop *l0.PlanningToolLoop, attemptID string, pending []l1.JournalInput,
) (planningStepResult, *planningSessionError) {
	snapshot := s.cfg.ConfigSource.Current()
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

func (s *planningToolSession) prepareRound(
	ctx context.Context, loop *l0.PlanningToolLoop, snapshot PlanningConfigSnapshot,
) *planningSessionError {
	if failure := s.checkRound(ctx, snapshot); failure != nil {
		return failure
	}
	return s.refreshRoundPolicy(loop, snapshot)
}

func (s *planningToolSession) finishRound(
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

func (s *planningToolSession) refreshRoundPolicy(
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

func (s *planningToolSession) emptyFinalFallback(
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

func (s *planningToolSession) completeRound(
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

func (s *planningToolSession) preflightNativeRound(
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

func (s *planningToolSession) preflightRoundBody(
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

func (s *planningToolSession) acceptResponse(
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

func (s *planningToolSession) failureForContext(
	ctx context.Context, failure *planningSessionError,
) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	return failure
}

func (s *planningToolSession) executeTools(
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
		portalResults, err := s.cfg.Portal.ExecuteReadTools(ctx, PortalToolRequest{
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

func (s *planningToolSession) executeMemoryTool(ctx context.Context, call l0.ProviderToolCall) l0.ToolCallResult {
	if s.cfg.MemorySearch == nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	query, err := parseMemoryToolQuery(call.Input)
	if err != nil {
		return memoryToolError(call.ID, err.Error())
	}
	query.Portal = s.cfg.Binding.Alias
	hits, err := s.cfg.MemorySearch.SearchMemory(ctx, query)
	if err != nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	results := make([]memoryToolHit, 0, min(len(hits), query.Limit))
	for _, hit := range hits {
		if hit.Trust == schemas.MemoryTrustRunDerived {
			continue
		}
		if len(results) >= query.Limit {
			break
		}
		tags := hit.Tags
		if tags == nil {
			tags = []string{}
		}
		results = append(results, memoryToolHit{
			ID: hit.ID, Kind: hit.Kind, Portal: hit.Portal, Title: hit.Title,
			Snippet: boundPlanningMemorySnippet(hit.Snippet),
			Tags:    tags, Trust: hit.Trust, Provenance: hit.Provenance, Score: hit.Score,
		})
	}
	data, err := json.Marshal(memoryToolResult{
		ContentTrust: string(leaf.ContentTrustUntrusted), Results: results,
	})
	if err != nil {
		return memoryToolError(call.ID, planningMemoryToolUnavailable)
	}
	return l0.ToolCallResult{ID: call.ID, Success: true, Data: data}
}

func boundPlanningMemorySnippet(text string) string {
	fields := strings.Fields(text)
	if len(fields) > planningMemorySnippetTokens {
		text = strings.Join(fields[:planningMemorySnippetTokens], " ") + planningMemorySnippetEllipsis
	}
	if len(text) <= planningMemorySnippetBytes {
		return text
	}
	limit := max(planningMemorySnippetBytes-len(planningMemorySnippetEllipsis), 0)
	truncated := text[:limit]
	for truncated != "" && !utf8.ValidString(truncated) {
		truncated = truncated[:len(truncated)-1]
	}
	return truncated + planningMemorySnippetEllipsis
}

func memoryToolError(id, message string) l0.ToolCallResult {
	return l0.ToolCallResult{ID: id, Success: false, Error: &message}
}

func parseMemoryToolQuery(params l0.ToolParams) (l0.MemoryQuery, error) {
	text := ""
	limit := 0
	for _, param := range params {
		switch param.Key {
		case planningParamQuery:
			if err := json.Unmarshal(param.Value, &text); err != nil {
				return l0.MemoryQuery{}, errors.New(planningMemoryToolQueryNeeded)
			}
		case planningParamLimit:
			var number float64
			if err := json.Unmarshal(param.Value, &number); err == nil && number > 0 {
				limit = int(number)
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return l0.MemoryQuery{}, errors.New(planningMemoryToolQueryNeeded)
	}
	if limit <= 0 {
		limit = planningMemoryDefaultLimit
	}
	if limit > planningMemoryMaxLimit {
		limit = planningMemoryMaxLimit
	}
	return l0.MemoryQuery{Text: text, Limit: limit}, nil
}

func brokerPathDenialEvents(
	dispatch []l0.ProviderToolCall, results []l0.ToolCallResult,
) ([]l0.PlanningLoopEvent, error) {
	events := make([]l0.PlanningLoopEvent, 0)
	for index, result := range results {
		if index >= len(dispatch) || result.Success || result.Error == nil ||
			*result.Error != l0.PathAccessDeniedMessage {
			continue
		}
		call := dispatch[index]
		event, err := l0.PathAccessDeniedEvent(call.Name, call.Input, *result.Error)
		if err != nil {
			return nil, err
		}
		events = append(events, event)
	}
	return events, nil
}

func (s *planningToolSession) checkRound(
	ctx context.Context, snapshot PlanningConfigSnapshot,
) *planningSessionError {
	if ctx.Err() != nil {
		return &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	if refusal := s.cfg.BindingChecker.BindingRefusal(ctx, s.cfg.Binding); refusal != "" {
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

func (s *planningToolSession) complete(
	ctx context.Context, loop *l0.PlanningToolLoop, pending []l1.JournalInput,
	stopReason leaf.PlanningToolLoopStopReason,
) *planningSessionError {
	rounds, calls, promptTokens, completionTokens := loop.Progress()
	input, err := s.newInput(EventPlanningToolLoopCompleted, planningEventTarget,
		planningToolsCompletedPayload{
			Rounds: rounds, ToolCalls: calls, StopReason: string(stopReason),
			PromptTokens: promptTokens, CompletionTokens: completionTokens,
		})
	if err != nil {
		return &planningSessionError{
			text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
		}
	}
	inputs := append(slices.Clone(pending), input)
	if err := s.appendBatch(ctx, inputs); err != nil {
		return &planningSessionError{
			text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
		}
	}
	return nil
}

func (s *planningToolSession) abort(
	ctx context.Context, loop *l0.PlanningToolLoop, pending []l1.JournalInput,
	failure *planningSessionError,
) {
	if ctx.Err() != nil {
		failure = &planningSessionError{text: planningDeadlineError, reason: leaf.ProviderCancelled}
	}
	rounds, calls, promptTokens, completionTokens := 0, 0, 0, 0
	if loop != nil {
		rounds, calls, promptTokens, completionTokens = loop.Progress()
	}
	input, err := s.newInput(EventPlanningToolLoopAborted, planningEventTarget,
		planningToolsAbortedPayload{
			Rounds: rounds, ToolCalls: calls, PromptTokens: promptTokens,
			CompletionTokens: completionTokens, Error: failure.text,
		})
	if err != nil {
		s.cfg.Logger.Warn(EventPlanningToolLoopAborted, fieldRunID, s.cfg.TraceID,
			fieldReasonCode, string(leaf.ProviderAuditUnavailable))
		return
	}
	inputs := append(slices.Clone(pending), input)
	if err := s.appendBatch(context.WithoutCancel(ctx), inputs); err != nil {
		s.cfg.Logger.Warn(EventPlanningToolLoopAborted, fieldRunID, s.cfg.TraceID,
			fieldReasonCode, string(leaf.ProviderAuditUnavailable))
	}
}

func (s *planningToolSession) eventInputs(
	pending []l1.JournalInput, events []l0.PlanningLoopEvent,
) ([]l1.JournalInput, *planningSessionError) {
	for _, event := range events {
		input, err := s.newRawInput(event.Type, event.Target, event.Payload)
		if err != nil {
			return pending, &planningSessionError{
				text: string(leaf.ProviderAuditUnavailable), reason: leaf.ProviderAuditUnavailable,
			}
		}
		pending = append(pending, input)
	}
	return pending, nil
}

func (s *planningToolSession) newInput(action, target string, body any) (l1.JournalInput, error) {
	payload, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalInput{}, err
	}
	return s.newRawInput(action, target, payload)
}

func (s *planningToolSession) newRawInput(action, target string, payload []byte) (l1.JournalInput, error) {
	rowID, err := s.cfg.NewID()
	if err != nil || rowID == "" {
		return l1.JournalInput{}, errors.New("planning_tool_row_id_unavailable")
	}
	var targetPtr *string
	if target != "" {
		copied := target
		targetPtr = &copied
	}
	return l1.JournalInput{
		ID: rowID, TraceID: s.cfg.TraceID, Actor: daemonActor, ActionType: action,
		Target: targetPtr, Payload: payload, Timestamp: s.cfg.Clock().UTC(),
	}, nil
}

func (s *planningToolSession) appendBatch(ctx context.Context, inputs []l1.JournalInput) error {
	if len(inputs) == 0 {
		return nil
	}
	ack, err := s.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return errors.New("planning_tool_journal_ack_invalid")
	}
	return nil
}

func portalToolLimits(tools schemas.ToolsConfig) PortalToolLimits {
	grepMax := floorBoundedInt(tools.GrepSearch.MaxResults,
		toolLimitsMinGrep, toolLimitsMaxGrep, toolLimitsDefaultGrep)
	return PortalToolLimits{
		MaxResultBytes:  tools.MaxRoundReplayBytes,
		GrepMaxResults:  grepMax,
		GrepExcludeDirs: slices.Clone(tools.GrepSearch.ExcludeDirs),
	}
}

func guardrailEnabled(cfg schemas.Config) bool {
	return cfg.Guardrail != nil && cfg.Guardrail.Enabled
}

func planningGateGuardrailSkip(cfg schemas.Config) (leaf.PlanningToolsSkipReason, bool) {
	if !guardrailEnabled(cfg) {
		return "", false
	}
	return skipGuardrailUnported, true
}

func portedPlanningTools() []string {
	return []string{
		string(leaf.ToolReadFile), string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles), string(leaf.ToolGrepSearch),
		string(leaf.ToolSearchMemory),
	}
}

func freshPlanningToolsSpec(spec *PlanningToolsSpec) *PlanningToolsSpec {
	if spec == nil {
		return nil
	}
	copied := *spec
	copied.Loop.Offered = slices.Clone(spec.Loop.Offered)
	if spec.PromptBudget != nil {
		budget := *spec.PromptBudget
		copied.PromptBudget = &budget
	}
	return &copied
}

func normalizePlanningConfigs(cfg schemas.Config) (schemas.ToolsConfig, schemas.PlanningConfig) {
	tools := cfg.Tools
	if tools.ParallelCalls == "" {
		tools.ParallelCalls = leaf.ToolsRoundModeAuto
	}
	if tools.MaxCallsPerTurn == 0 {
		tools.MaxCallsPerTurn = leaf.DefaultToolsMaxCallsPerTurn
	}
	if tools.MaxConcurrentCalls == 0 {
		tools.MaxConcurrentCalls = leaf.DefaultToolsMaxConcurrentCalls
	}
	if tools.MaxResponseCalls == 0 {
		tools.MaxResponseCalls = leaf.DefaultToolsMaxResponseCalls
	}
	if tools.MaxCallArgumentBytes == 0 {
		tools.MaxCallArgumentBytes = leaf.DefaultToolsMaxCallArgumentBytes
	}
	if tools.MaxRoundReplayBytes == 0 {
		tools.MaxRoundReplayBytes = leaf.DefaultToolsMaxRoundReplayBytes
	}
	if tools.MaxResultTokens == 0 {
		tools.MaxResultTokens = leaf.DefaultToolsMaxResultTokens
	}
	planning := cfg.Planning
	planning.MaxToolRounds = float64(floorBoundedInt(planning.MaxToolRounds,
		minPlanningRounds, maxPlanningRounds, leaf.DefaultPlanningMaxToolRounds))
	planning.MaxToolResultTokens = float64(floorBoundedInt(planning.MaxToolResultTokens,
		minPlanningTokens, maxPlanningTokens, leaf.DefaultPlanningMaxToolResultTokens))
	planning.MaxToolCallsPerRound = float64(floorBoundedInt(planning.MaxToolCallsPerRound,
		minPlanningCalls, maxPlanningCalls, leaf.DefaultPlanningMaxToolCallsPerRound))
	return tools, planning
}

type planningGateState struct {
	snapshot    PlanningConfigSnapshot
	eligible    bool
	portalAlias string
	binding     PortalBinding
	skip        leaf.PlanningToolsSkipReason
}

func (c *PlanContinuation) configSnapshot() PlanningConfigSnapshot {
	if c.cfg.ConfigSource != nil {
		return c.cfg.ConfigSource.Current()
	}
	return PlanningConfigSnapshot{}
}

func portalConfigured(portals []schemas.PortalPermissions, alias string) bool {
	return slices.ContainsFunc(portals, func(portal schemas.PortalPermissions) bool {
		return portal.Alias == alias
	})
}

func (c *PlanContinuation) prePlanningGate(
	ctx context.Context, admitted AdmittedIngress, snapshot PlanningConfigSnapshot,
	role string, parsed l0.ParsedRequestFile,
) planningGateState {
	state := planningGateState{snapshot: snapshot}
	planningCfg := snapshot.Config.Planning
	if !planningCfg.ToolsEnabled || int(planningCfg.MaxToolRounds) <= 1 {
		return state
	}
	if c.cfg.RouteReplay != l0.ReplayGroupedRound && c.cfg.RouteReplay != l0.ReplayNativeConversation {
		state.skip = leaf.PlanningToolsSkipReasonProviderUnsupported
		return state
	}
	alias := ""
	if parsed.Frontmatter.Portal != nil {
		alias = *parsed.Frontmatter.Portal
	}
	if alias == "" || !portalConfigured(snapshot.Config.Portals, alias) {
		state.skip = leaf.PlanningToolsSkipReasonNoPortal
		return state
	}
	if c.cfg.Bindings == nil || c.cfg.BindingChecker == nil {
		state.skip = leaf.PlanningToolsSkipReasonPortalReadDenied
		return state
	}
	binding, found, err := c.cfg.Bindings.PortalBinding(ctx, admitted.RequestSHA256, alias)
	if err != nil || !found || binding.Alias != alias ||
		c.cfg.BindingChecker.BindingRefusal(ctx, binding) != "" ||
		!l0.CheckPortalOperationAllowed(snapshot.Config.Portals, alias, role, leaf.PortalOperationRead) {
		state.skip = leaf.PlanningToolsSkipReasonPortalReadDenied
		return state
	}
	state.eligible = true
	state.portalAlias = alias
	state.binding = binding
	return state
}

func (c *PlanContinuation) engagePlanningTools(
	ctx context.Context, admitted AdmittedIngress, snapshot PlanningConfigSnapshot,
	gate planningGateState, run schemas.Run, loaded l1.LoadedBlueprint, prompt builtPrompt,
) (*PlanningToolsSpec, leaf.PlanningToolsSkipReason, error) {
	if reason, skipped := planningGateGuardrailSkip(snapshot.Config); skipped {
		return nil, reason, nil
	}
	grant := c.cfg.BlueprintGrant
	grant.Role = run.Agent.Blueprint
	grant.Generation = gate.binding.Generation
	grant.Read = true
	grant.Write = false
	access, err := l1.ResolveBlueprintAccess(&loaded, grant)
	if err != nil {
		//nolint:nilerr // A refused access keeps the existing no_granted_tools skip.
		return nil, skipNoGrantedTools, nil
	}
	offer := l0.ResolvePlanningToolOffer(access.PermittedTools, prompt.matchedTools, portedPlanningTools())
	if len(offer.Offered) == 0 {
		return nil, skipNoGrantedTools, nil
	}
	toolsCfg, planningCfg := normalizePlanningConfigs(snapshot.Config)
	policy, err := l0.ResolveToolsRoundPolicy(toolsCfg, planningCfg, leaf.ToolsRoundLoopPlanning)
	if err != nil {
		//nolint:nilerr // A refused policy keeps the existing no_granted_tools skip.
		return nil, skipNoGrantedTools, nil
	}
	if skip, denied := c.remoteDestinationSkip(snapshot); denied {
		return nil, skip, nil
	}
	if len(offer.Unported) > 0 {
		if err := c.appendRequired(ctx, EventPlanningToolsUnported, admitted,
			map[string]any{planningUnportedToolsField: offer.Unported}); err != nil {
			return nil, "", err
		}
	}
	maxRounds := floorBoundedInt(planningCfg.MaxToolRounds,
		minPlanningRounds, maxPlanningRounds, leaf.DefaultPlanningMaxToolRounds)
	budget := prompt.budget
	return &PlanningToolsSpec{
		Binding: gate.binding, PromptBudget: &budget,
		Loop: l0.PlanningLoopConfig{
			BasePrompt: prompt.text, Offered: offer.Offered, MaxRounds: maxRounds, Policy: policy,
			PortalAlias: gate.portalAlias, Replay: c.cfg.RouteReplay, JSONSchema: planningLoopJSONSchema,
		},
	}, "", nil
}

func (c *PlanContinuation) remoteDestinationSkip(
	snapshot PlanningConfigSnapshot,
) (leaf.PlanningToolsSkipReason, bool) {
	selection := c.cfg.ProviderSelection
	if selection.Provider == leaf.ProviderMock {
		return "", false
	}
	if selection.Provider == "" {
		ai := snapshot.Config.AI
		if ai == nil || (ai.Provider != string(leaf.ProviderOpenAIChat) &&
			ai.Provider != string(leaf.ProviderOpenRouter)) {
			return "", false
		}
	}
	route, err := l0.ResolveRouteForSelection(snapshot.Config, c.cfg.RoutePlan, selection)
	if err != nil || c.cfg.RemoteCeiling == nil {
		return skipClassificationExceedsDestination, true
	}
	if route.Kind != l0.RouteKindOpenRouter && route.Kind != l0.RouteKindCompatibleChat {
		return skipClassificationExceedsDestination, true
	}
	ceiling, ok := c.cfg.RemoteCeiling(route)
	if !ok || leaf.DataClassificationRestricted.Exceeds(ceiling) {
		return skipClassificationExceedsDestination, true
	}
	return "", false
}

func (c *PlanContinuation) engagedPlanningTools(
	ctx context.Context, admitted AdmittedIngress, gate planningGateState,
	run schemas.Run, loaded l1.LoadedBlueprint, prompt builtPrompt, planning *planContextOutcome,
) (*PlanningToolsSpec, error) {
	if !gate.eligible {
		//nolint:nilnil // An ineligible gate uses the base single call.
		return nil, nil
	}
	toolsSpec, skip, err := c.engagePlanningTools(ctx, admitted, gate.snapshot, gate, run, loaded, prompt)
	if err != nil {
		return nil, err
	}
	if skip != "" {
		if err := c.journalPlanningToolsSkip(ctx, admitted, skip); err != nil {
			return nil, err
		}
	}
	if toolsSpec != nil {
		planning.classification = leaf.DataClassificationRestricted
	}
	return toolsSpec, nil
}

func (c *PlanContinuation) journalPlanningToolsSkip(
	ctx context.Context, admitted AdmittedIngress, reason leaf.PlanningToolsSkipReason,
) error {
	if err := c.appendRequired(ctx, EventPlanningToolsSkipped, admitted,
		map[string]any{fieldReasonCode: string(reason)}); err != nil {
		return err
	}
	c.cfg.Logger.Info(RecordRunGateSkipped, fieldRunID, string(admitted.RunID),
		fieldGate, "planning_tools", fieldReasonCode, string(reason))
	return nil
}

func (c *PlanContinuation) retryGateRefusal(
	ctx context.Context, snapshot PlanningConfigSnapshot, run schemas.Run, toolsSpec *PlanningToolsSpec,
) string {
	if c.cfg.BindingChecker == nil {
		return string(leaf.ProviderPortalBindingStale)
	}
	if refusal := c.cfg.BindingChecker.BindingRefusal(ctx, toolsSpec.Binding); refusal != "" {
		return refusal
	}
	if !l0.CheckPortalOperationAllowed(snapshot.Config.Portals, toolsSpec.Binding.Alias,
		run.Agent.Blueprint, leaf.PortalOperationRead) {
		return string(leaf.PlanningToolsSkipReasonPortalReadDenied)
	}
	return ""
}
