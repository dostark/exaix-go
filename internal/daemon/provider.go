package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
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
	// EventEgressAllowed records a committed outbound provider permit.
	EventEgressAllowed = "broker.egress.allowed"
	// EventEgressDenied records a denied outbound provider request.
	EventEgressDenied = "broker.egress.denied"
	// ProviderTerminalAuditBudget bounds one terminal provider journal append after cancellation.
	ProviderTerminalAuditBudget = 2 * time.Second
	// ProviderEgressBrokered reports an active local provider mediation policy.
	ProviderEgressBrokered = "brokered"

	recordProviderCall          = "provider.call"
	recordProviderAuditDegraded = "broker.audit.degraded"
	fieldProviderOutcome        = "outcome"
	fieldProviderOrdinal        = "ordinal"
	fieldProviderDest           = "destination_id"
	egressOutcomeAllowed        = "allowed"
	egressOutcomeDenied         = "denied"
	providerOutcomeCompleted    = "completed"
	providerOutcomeFailed       = "failed"
	initialPermitOrdinal        = 1
	singleRowAckCount           = 1
	doubleRowAckCount           = 2
	roundStartExtraRows         = 2
	httpStatusOKMin             = 200
	httpStatusRedirectMin       = 300
	httpStatusClientErrorMin    = 400
	httpStatusServerErrorMin    = 500
	zeroAckDigest               = "0000000000000000000000000000000000000000000000000000000000000000"
)

// ErrInvalidProviderConfig reports missing dependencies on ProviderConfig.
var ErrInvalidProviderConfig = errors.New("invalid_provider_config")

// ProviderEgressConfigured checks the startup policy without credential lookup or network access.
func ProviderEgressConfigured(cfg schemas.Config) bool {
	return ProviderEgressConfiguredFor(cfg, l0.ProviderRoutePlan{}, l0.ProviderSelection{})
}

// ProviderEgressConfiguredFor checks the policy for the selected route without credential use or egress.
func ProviderEgressConfiguredFor(
	cfg schemas.Config, plan l0.ProviderRoutePlan, selection l0.ProviderSelection,
) bool {
	if selection.Provider == leaf.ProviderMock {
		return false
	}
	route, err := l0.ResolveRouteForSelection(cfg, plan, selection)
	if err != nil || !cfg.System.HasAllowNet {
		return false
	}
	return broker.EgressConfigured(cfg.Security.Egress, cfg.System.AllowNet, broker.EgressRequest{
		Route: route, Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
	})
}

// ProviderSendStage identifies the transport boundary reached before a send completes or fails.
type ProviderSendStage string

const (
	// ProviderSendStagePolicy reports a pre-send permit, credential, DNS, or TLS refusal.
	ProviderSendStagePolicy ProviderSendStage = "pre_send_policy"
	// ProviderSendStageDial reports a transient connection setup failure before any request write.
	ProviderSendStageDial ProviderSendStage = "pre_send_dial"
	// ProviderSendStagePostWrite reports that RoundTrip began or an HTTP response arrived.
	ProviderSendStagePostWrite ProviderSendStage = "post_write"
)

// ProviderHTTPResult carries the numeric status, parsed completion, and bounded retry metadata.
type ProviderHTTPResult struct {
	StatusCode   int
	Result       l0.CompatibleChatResult
	ReportedCost *l0.ReportedCost
	RawErrorBody []byte
	RetryAfter   time.Duration
	Stage        ProviderSendStage
}

// ProviderSendError classifies an adapter refusal or failure without exposing raw wire details.
type ProviderSendError struct {
	Reason            leaf.ProviderReason
	StatusCode        int
	RetryAfter        time.Duration
	Stage             ProviderSendStage
	WriteMayHaveBegun bool
}

// Error returns the closed provider reason text.
func (e *ProviderSendError) Error() string {
	if e == nil || !e.Reason.Valid() {
		return string(leaf.ProviderErrorReason)
	}
	return string(e.Reason)
}

// ProviderRoundHTTPResult carries the numeric status, parsed tool round, and bounded retry metadata.
type ProviderRoundHTTPResult struct {
	StatusCode   int
	Result       l0.CompatibleChatToolRoundResult
	ReportedCost *l0.ReportedCost
	RawErrorBody []byte
	RetryAfter   time.Duration
	Stage        ProviderSendStage
}

// ProviderSender executes one broker-authorized HTTP send.
type ProviderSender interface {
	Send(ctx context.Context, permit broker.EgressPermit) (ProviderHTTPResult, error)
	SendRound(ctx context.Context, permit broker.EgressPermit) (ProviderRoundHTTPResult, error)
	// CredentialAvailable reports only whether the named credential resolves. It returns no bytes.
	CredentialAvailable(ctx context.Context, keyEnv string) bool
}

// AdmittedCompletion binds one provider completion request to an admitted attempt.
// CallSite is the admitted call site. Only the mock route reads it.
type AdmittedCompletion struct {
	AttemptID      string
	TraceID        string
	Mode           attempt.WorkerMode
	Prompt         string
	CallSite       *attempt.CallSite
	Task           string
	Classification leaf.DataClassification
	MaxTokens      *int64
	Temperature    *float64
	Restriction    leaf.RouteRestriction
}

// ProviderConfig supplies the trusted configuration and dependencies of a provider broker.
type ProviderConfig struct {
	Config           schemas.Config
	ConfigGeneration string
	// CurrentGeneration returns the active config generation for egress rows. Nil uses ConfigGeneration.
	CurrentGeneration func() string
	Sender            ProviderSender
	Journal           Journal
	Clock             func() time.Time
	Wait              func(ctx context.Context, delay time.Duration) error
	Jitter            func() float64
	NewID             func() (string, error)
	Logger            *slog.Logger
	// Tokenizer counts o200k_base input tokens. Nil measures every call with l0.EstimateTokens.
	Tokenizer l0.Tokenizer
	// Usage reads the journaled paid ledger. A capped paid call without it is refused audit_unavailable.
	Usage     UsageReader
	RoutePlan l0.ProviderRoutePlan
	Selection l0.ProviderSelection
}

// AdmittedRound binds one planning tool round to an admitted attempt and its pending journal rows.
type AdmittedRound struct {
	AttemptID      string
	TraceID        string
	Mode           attempt.WorkerMode
	Task           string
	Classification leaf.DataClassification
	CallSite       *attempt.CallSite
	PendingInputs  []l1.JournalInput
	Request        l0.ProviderRoundRequest
	Restriction    leaf.RouteRestriction
}

// ProviderBroker authorizes, journals, and executes bounded provider completions and tool rounds.
type ProviderBroker interface {
	Complete(ctx context.Context, call AdmittedCompletion) (attempt.ProviderCompletion, error)
	CompleteRound(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error)
}

type egressAuditPayload struct {
	AttemptID        string                  `json:"attempt_id"`
	ConfigGeneration string                  `json:"config_generation"`
	DestinationID    string                  `json:"destination_id,omitempty"`
	Origin           string                  `json:"origin,omitempty"`
	Purpose          leaf.EgressPurpose      `json:"purpose,omitempty"`
	Classification   leaf.DataClassification `json:"classification,omitempty"`
	PayloadBytes     *int                    `json:"payload_bytes,omitempty"`
	PayloadDigest    string                  `json:"payload_digest,omitempty"`
	ProviderID       string                  `json:"provider_id,omitempty"`
	Model            string                  `json:"model,omitempty"`
	CredentialRef    string                  `json:"credential_ref,omitempty"`
	Ordinal          int                     `json:"ordinal,omitempty"`
	CallID           string                  `json:"call_id,omitempty"`
	Billing          string                  `json:"billing,omitempty"`
	Profile          string                  `json:"profile,omitempty"`
	EstimateNUSD     *int64                  `json:"estimate_nusd,omitempty"`
	BudgetDay        string                  `json:"budget_day,omitempty"`
	Reason           leaf.ProviderReason     `json:"reason,omitempty"`
	Outcome          string                  `json:"outcome"`
}

type providerBroker struct {
	cfg       ProviderConfig
	prices    map[string]l0.ModelPricing
	admission *providerAdmission
	circuits  *circuitRegistry
}

// NewProviderBroker binds an immutable configuration snapshot to a journaled provider sender.
func NewProviderBroker(cfg ProviderConfig) (ProviderBroker, error) {
	if cfg.ConfigGeneration == "" || cfg.Sender == nil || cfg.Journal == nil ||
		cfg.Clock == nil || cfg.NewID == nil {
		return nil, ErrInvalidProviderConfig
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}
	if cfg.Wait == nil {
		cfg.Wait = func(ctx context.Context, _ time.Duration) error { return ctx.Err() }
	}
	if cfg.Jitter == nil {
		cfg.Jitter = func() float64 { return 0 }
	}
	cfg.Config = cloneProviderConfigSnapshot(cfg.Config)
	cfg.RoutePlan = cloneProviderConfigSnapshotRoute(cfg.RoutePlan)
	return &providerBroker{
		cfg: cfg, prices: l0.PricingOverlay(), admission: newProviderAdmission(cfg),
		circuits: newCircuitRegistry(cfg.Clock),
	}, nil
}

func (b *providerBroker) resolveRoute(routeID l0.RouteID) (l0.CompatibleRoute, error) {
	if routeID == (l0.RouteID{}) {
		return l0.ResolveRouteForSelection(b.cfg.Config, b.cfg.RoutePlan, b.cfg.Selection)
	}
	return l0.ResolveSelectedRoute(b.cfg.Config, b.cfg.RoutePlan, routeID)
}

func (b *providerBroker) routeTarget(routeID l0.RouteID) l0.RouteTarget {
	if target, ok := b.cfg.RoutePlan.Targets[routeID]; ok {
		return target
	}
	return l0.RouteTarget{}
}

func providerTypeForRoute(route l0.CompatibleRoute) leaf.ProviderType {
	if route.Kind == l0.RouteKindOpenRouter {
		return leaf.ProviderOpenRouter
	}
	return leaf.ProviderOpenAIChat
}

func cloneProviderConfigSnapshot(cfg schemas.Config) schemas.Config {
	cfg.System.AllowNet = slices.Clone(cfg.System.AllowNet)
	cfg.AIRetry.Providers = maps.Clone(cfg.AIRetry.Providers)
	cfg.AITimeout.Providers = maps.Clone(cfg.AITimeout.Providers)
	cfg.ProviderOptions = maps.Clone(cfg.ProviderOptions)
	dests := make([]schemas.EgressDestination, len(cfg.Security.Egress.Destinations))
	for i, dest := range cfg.Security.Egress.Destinations {
		dest.Purposes = slices.Clone(dest.Purposes)
		if dest.MaxCostPerDay != nil {
			maxCost := *dest.MaxCostPerDay
			dest.MaxCostPerDay = &maxCost
		}
		dests[i] = dest
	}
	cfg.Security.Egress.Destinations = dests
	if cfg.AI != nil {
		aiCopy := *cfg.AI
		if aiCopy.Compatible != nil {
			compatCopy := *aiCopy.Compatible
			aiCopy.Compatible = &compatCopy
		}
		cfg.AI = &aiCopy
	}
	return cfg
}

func cloneProviderConfigSnapshotRoute(plan l0.ProviderRoutePlan) l0.ProviderRoutePlan {
	plan.Chain = slices.Clone(plan.Chain)
	if plan.Targets == nil {
		return plan
	}
	targets := make(map[l0.RouteID]l0.RouteTarget, len(plan.Targets))
	for id, target := range plan.Targets {
		copied := target
		if target.Compatible != nil {
			compatible := *target.Compatible
			if compatible.Headers != nil {
				compatible.Headers = maps.Clone(compatible.Headers)
			}
			copied.Compatible = &compatible
		}
		copied.OpenRouter = cloneAIOpenRouterConfig(target.OpenRouter)
		targets[id] = copied
	}
	plan.Targets = targets
	return plan
}

func cloneAIOpenRouterConfig(cfg schemas.AIOpenRouterConfig) schemas.AIOpenRouterConfig {
	if cfg.Routing == nil {
		return cfg
	}
	routing := *cfg.Routing
	if cfg.Routing.Provider != nil {
		provider := *cfg.Routing.Provider
		provider.Order = slices.Clone(cfg.Routing.Provider.Order)
		provider.Only = slices.Clone(cfg.Routing.Provider.Only)
		provider.Ignore = slices.Clone(cfg.Routing.Provider.Ignore)
		provider.Quantizations = slices.Clone(cfg.Routing.Provider.Quantizations)
		if cfg.Routing.Provider.MaxPrice != nil {
			maxPrice := *cfg.Routing.Provider.MaxPrice
			provider.MaxPrice = &maxPrice
		}
		routing.Provider = &provider
	}
	cfg.Routing = &routing
	return cfg
}

type ordinalOnePlan struct {
	permit            broker.EgressPermit
	route             l0.CompatibleRoute
	denied            egressAuditPayload
	reason            leaf.ProviderReason
	openRouterRequest *l0.OpenRouterRequest
}

type providerDispatch struct {
	route             l0.CompatibleRoute
	routeID           l0.RouteID
	startedAt         time.Time
	reservation       *providerReservation
	decision          *retryDecision
	circuit           circuitAttempt
	budget            *logicalAttemptBudget
	ordinals          *attemptOrdinalCounter
	openRouterRequest *l0.OpenRouterRequest
	sendStarted       bool
	// managedHop keeps the upstream pin on every retry of a fallback hop.
	managedHop bool
}

type completionAttemptResult struct {
	completion attempt.ProviderCompletion
	eligible   bool
}

type roundAttemptResult struct {
	response l0.ProviderRoundResponse
	eligible bool
}

// CompleteRound authorizes and executes one admitted remote planning tool round.
func (b *providerBroker) CompleteRound(
	ctx context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, attempt.MaxAttemptTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderCancelled)
	}
	if call.AttemptID == "" || call.TraceID == "" {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if !call.Restriction.Valid() {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if call.Restriction == leaf.RouteRestrictionNone {
		call.Restriction = toolRoundRouteRestriction(call.Restriction)
	}
	completion := roundCompletion(call)
	plan, allowed := b.authorizeRoundOrdinal(call, initialPermitOrdinal)
	if !allowed {
		return l0.ProviderRoundResponse{}, b.recordDenial(ctx, completion, plan.denied, plan.reason)
	}
	if ctx.Err() != nil {
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderCancelled)
	}
	req := roundRouteRequest(call)
	chain := slices.Clone(b.cfg.RoutePlan.Chain)
	failedRoute := routeIDForRoute(plan.route)
	budget := &logicalAttemptBudget{
		remaining: logicalAttemptLimit(b.cfg.Config, b.cfg.RoutePlan, plan.route),
	}
	ordinals := &attemptOrdinalCounter{next: initialPermitOrdinal + 1}
	result, err := b.dispatchAdmittedRound(ctx, call, completion, plan, budget, ordinals)
	if err == nil {
		return result.response, nil
	}
	return b.finishRoundFallback(ctx, req, chain, failedRoute, err)
}

func roundCompletion(call AdmittedRound) AdmittedCompletion {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	return AdmittedCompletion{
		AttemptID: call.AttemptID, TraceID: call.TraceID, Mode: call.Mode,
		Prompt: call.Request.Prompt, CallSite: call.CallSite, Task: task, Classification: classification,
	}
}

func (b *providerBroker) activeConfigGeneration() string {
	if b.cfg.CurrentGeneration != nil {
		if generation := b.cfg.CurrentGeneration(); generation != "" {
			return generation
		}
	}
	return b.cfg.ConfigGeneration
}

func (b *providerBroker) authorizeRoundOrdinal(call AdmittedRound, ordinal int) (ordinalOnePlan, bool) {
	return b.authorizeRoundOrdinalAttempt(call, ordinal, nil, b.cfg.Selection.RouteID)
}

func (b *providerBroker) authorizeRoundOrdinalAttempt(
	call AdmittedRound, ordinal int, openRouterAttempt *l0.OpenRouterRequest, routeID l0.RouteID,
) (ordinalOnePlan, bool) {
	denied := egressAuditPayload{
		AttemptID: call.AttemptID, ConfigGeneration: b.activeConfigGeneration(),
		Purpose: leaf.EgressPurposeGeneration,
	}
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	if call.Mode != attempt.WorkerModeSandboxed || !validAdmittedPrompt(task, call.Request.Prompt) ||
		(classification != leaf.DataClassificationInternal && classification != leaf.DataClassificationRestricted) {
		return ordinalOnePlan{denied: denied, reason: leaf.ProviderScopeDenied}, false
	}
	denied.Classification = classification
	resolved, err := b.resolveRoute(routeID)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapRouteError(err)}, false
	}
	setDeniedRoute(&denied, resolved)
	chatReq, openRouterReq, buildReason := b.buildAdmittedRoundRequest(
		call, resolved, classification, openRouterAttempt, routeID,
	)
	if buildReason != "" {
		return ordinalOnePlan{denied: denied, reason: buildReason}, false
	}
	plan, allowed := b.authorizeOrdinalEgress(
		call.AttemptID, call.TraceID, resolved, classification, ordinal, chatReq, denied,
	)
	if allowed {
		plan.openRouterRequest = openRouterReq
	}
	return plan, allowed
}

func (b *providerBroker) buildAdmittedRoundRequest(
	call AdmittedRound, resolved l0.CompatibleRoute, classification leaf.DataClassification,
	openRouterAttempt *l0.OpenRouterRequest, routeID l0.RouteID,
) (l0.CompatibleChatRequest, *l0.OpenRouterRequest, leaf.ProviderReason) {
	if resolved.Kind == l0.RouteKindOpenRouter {
		return b.buildAdmittedOpenRouterRoundRequest(
			call, resolved, classification, openRouterAttempt, routeID,
		)
	}
	chatReq, err := l0.BuildCompatibleChatToolRequest(resolved, call.Request)
	if err != nil {
		return l0.CompatibleChatRequest{}, nil, mapRoundBuildError(err)
	}
	return chatReq, nil, ""
}

func (b *providerBroker) buildAdmittedOpenRouterRoundRequest(
	call AdmittedRound, resolved l0.CompatibleRoute, classification leaf.DataClassification,
	openRouterAttempt *l0.OpenRouterRequest, routeID l0.RouteID,
) (l0.CompatibleChatRequest, *l0.OpenRouterRequest, leaf.ProviderReason) {
	in, err := b.openRouterRoundInput(call, resolved, classification, openRouterAttempt, routeID)
	if err != nil {
		return l0.CompatibleChatRequest{}, nil, mapRoundBuildError(err)
	}
	chatReq, err := l0.EncodeOpenRouterRequest(in)
	if err != nil {
		return l0.CompatibleChatRequest{}, nil, mapRoundBuildError(err)
	}
	return chatReq, &in, ""
}

func (b *providerBroker) openRouterRoundInput(
	call AdmittedRound, resolved l0.CompatibleRoute, classification leaf.DataClassification,
	openRouterAttempt *l0.OpenRouterRequest, routeID l0.RouteID,
) (l0.OpenRouterRequest, error) {
	if openRouterAttempt != nil {
		return *openRouterAttempt, nil
	}
	return buildOpenRouterRequest(
		b.cfg.Config, b.cfg.RoutePlan, routeID, resolved,
		l0.RouteRequest{
			TraceID: call.TraceID, Classification: classification,
			Prompt: call.Request.Prompt, Round: &call.Request,
		},
		false,
	)
}

func setDeniedRoute(denied *egressAuditPayload, resolved l0.CompatibleRoute) {
	denied.Origin = resolved.Origin
	denied.ProviderID = resolved.ProviderID
	denied.Model = resolved.Model
	denied.CredentialRef = resolved.KeyEnv
}

func (b *providerBroker) authorizeOrdinalEgress(
	attemptID, traceID string,
	resolved l0.CompatibleRoute,
	classification leaf.DataClassification,
	ordinal int,
	chatReq l0.CompatibleChatRequest,
	denied egressAuditPayload,
) (ordinalOnePlan, bool) {
	size := len(chatReq.Body)
	denied.PayloadBytes = &size
	denied.PayloadDigest = string(chatReq.SHA256)
	denied.Ordinal = ordinal
	var allowNet []string
	if b.cfg.Config.System.HasAllowNet {
		allowNet = b.cfg.Config.System.AllowNet
	}
	permit, decision := broker.AuthorizeEgress(
		b.cfg.Config.Security.Egress,
		allowNet,
		broker.EgressRequest{
			AttemptID: attemptID, TraceID: traceID, ConfigGeneration: b.activeConfigGeneration(),
			Route: resolved, Purpose: leaf.EgressPurposeGeneration, Classification: classification,
			Ordinal: ordinal, Body: chatReq.Body, BodySHA256: chatReq.SHA256,
		},
	)
	denied.DestinationID = decision.DestinationID
	if !decision.Allowed || !permit.Valid() {
		reason := decision.Reason
		if !reason.Valid() {
			reason = leaf.ProviderScopeDenied
		}
		return ordinalOnePlan{denied: denied, reason: reason}, false
	}
	return ordinalOnePlan{permit: permit, route: resolved}, true
}

func mapRoundBuildError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported):
		return leaf.ProviderProfileUnsupported
	case errors.Is(err, l0.ErrCompatiblePromptInvalid), errors.Is(err, l0.ErrCompatibleRequestInvalid):
		return leaf.ProviderScopeDenied
	default:
		return mapBuildError(err)
	}
}

func (b *providerBroker) dispatchAdmittedRound(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion, plan ordinalOnePlan,
	budget *logicalAttemptBudget, ordinals *attemptOrdinalCounter,
) (roundAttemptResult, error) {
	circuit, err := b.enterCircuit(ctx, completion, plan)
	if err != nil {
		return roundAttemptResult{}, err
	}
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err = b.checkCallLimit(ctx, completion, target); err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return roundAttemptResult{}, err
	}
	measure := b.measureRemoteInput(measureModelForRoute(plan.route), call.Request.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, completion, plan.route.ProviderID, plan.route.Model, measure)
	reservation, err := b.admit(ctx, completion, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return roundAttemptResult{}, err
	}
	defer reservation.release()
	run := providerDispatch{
		route: plan.route, routeID: b.cfg.Selection.RouteID,
		startedAt: b.cfg.Clock().UTC(), reservation: reservation,
		decision: &retryDecision{}, circuit: circuit,
		budget: budget, ordinals: ordinals, openRouterRequest: plan.openRouterRequest,
	}
	if err := b.commitInitialRoundPermit(ctx, call, completion, plan.permit, run); err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return roundAttemptResult{}, err
	}
	return b.executeRoundWithRetries(ctx, call, completion, plan.permit, run)
}

func (b *providerBroker) commitInitialRoundPermit(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
) error {
	permitInput, err := b.buildPermitInput(completion, permit, run, true)
	if err != nil {
		return b.auditUnavailable(completion, EventEgressAllowed)
	}
	startedPayload := l0.BuildCompatibleCallStarted(run.route, call.Request.Prompt, call.TraceID)
	startedInput, err := b.newJournalInput(call.TraceID, run.route.ProviderID, l0.CompatibleCallStarted, startedPayload)
	if err != nil {
		return b.auditUnavailable(completion, l0.CompatibleCallStarted)
	}
	inputs := make([]l1.JournalInput, 0, len(call.PendingInputs)+roundStartExtraRows)
	inputs = append(inputs, slices.Clone(call.PendingInputs)...)
	inputs = append(inputs, permitInput, startedInput)
	ack, err := b.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return b.auditUnavailable(completion, EventEgressAllowed)
	}
	return nil
}

//nolint:gocognit,gocyclo // The round retry state machine keeps alternate retries and the shared budget together.
func (b *providerBroker) executeRoundWithRetries(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
) (roundAttemptResult, error) {
	provider := providerTypeForRoute(run.route)
	settings := resolveProviderRetrySettingsFor(b.cfg.Config, provider)
	settings.requestTimeout = resolveProviderRequestTimeoutFor(
		b.cfg.Config, b.routeTarget(run.routeID), provider,
	)
	run.circuit.retryAfterCap = settings.retryAfterCap
	current := permit
	var currentRequest *l0.OpenRouterRequest
	if run.openRouterRequest != nil {
		copied := *run.openRouterRequest
		currentRequest = &copied
	}
	attempts := 0
	for {
		if ctx.Err() != nil {
			b.abortCircuit(run.circuit, leaf.ProviderCancelled)
			return roundAttemptResult{}, b.recordTerminalFailure(
				ctx, completion, current, run, leaf.ProviderCancelled,
			)
		}
		if !run.budget.take() {
			return roundAttemptResult{}, providerReasonErr(leaf.ProviderErrorReason)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		httpRes, sendErr := b.cfg.Sender.SendRound(sendCtx, current)
		sendCancel()
		run.sendStarted = run.sendStarted || sendMayHaveStarted(httpRes.StatusCode, httpRes.Stage, sendErr)
		attempts++
		decision := retryDecisionForRoute(
			run.route.Kind, httpRes.StatusCode, httpRes.RetryAfter, httpRes.RawErrorBody, sendErr,
		)
		nextDecision, nextRequest, alternate := openRouterAlternateRoundRequest(
			ctx, run.route, currentRequest, decision, sendErr, attempts, settings.maxAttempts,
		)
		decision, currentRequest = nextDecision, nextRequest
		if alternate && run.budget.available() {
			nextPermit, permitErr := b.prepareRoundRetryOrdinal(
				ctx, call, completion, current, run, run.ordinals.take(), currentRequest,
			)
			if permitErr != nil {
				b.abortCircuit(run.circuit, providerReasonOf(permitErr))
				return roundAttemptResult{}, permitErr
			}
			current = nextPermit
			continue
		}
		if retryableDecision(ctx, decision, attempts, settings.maxAttempts) && run.budget.available() {
			if err := b.waitForRetryDecision(
				ctx, completion, current, run, decision, attempts, settings,
			); err != nil {
				b.abortCircuit(run.circuit, providerReasonOf(err))
				return roundAttemptResult{}, err
			}
			nextPermit, permitErr := b.prepareRoundRetryOrdinal(
				ctx, call, completion, current, run, run.ordinals.take(), currentRequest,
			)
			if permitErr != nil {
				b.abortCircuit(run.circuit, providerReasonOf(permitErr))
				return roundAttemptResult{}, permitErr
			}
			current = nextPermit
			continue
		}
		if run.decision != nil {
			*run.decision = decision
		}
		eligible := fallbackEligible(decision, sendErr)
		result, err := b.finishRoundSend(ctx, call, completion, current, run, httpRes, decision)
		if err == nil {
			return roundAttemptResult{response: result}, nil
		}
		eligible = eligible && decision.Failure.Reason != "" &&
			providerReasonOf(err) == decision.Failure.Reason
		return roundAttemptResult{response: result, eligible: eligible}, err
	}
}

func (b *providerBroker) prepareRoundRetryOrdinal(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	current broker.EgressPermit, run providerDispatch, ordinal int,
	openRouterAttempt *l0.OpenRouterRequest,
) (broker.EgressPermit, error) {
	if ctx.Err() != nil {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, completion, current, run, leaf.ProviderCancelled,
		)
	}
	nextPlan, ok := b.authorizeRoundOrdinalAttempt(call, ordinal, openRouterAttempt, run.routeID)
	if !ok {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, completion, current, run, nextPlan.reason,
		)
	}
	if err := b.commitLaterPermit(ctx, completion, nextPlan.permit, run); err != nil {
		return broker.EgressPermit{}, err
	}
	return nextPlan.permit, nil
}

func (b *providerBroker) finishRoundSend(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
	httpRes ProviderRoundHTTPResult, decision retryDecision,
) (l0.ProviderRoundResponse, error) {
	if decision.Failure.Reason != "" {
		terminalErr := b.recordTerminalFailure(ctx, completion, permit, run, decision.Failure.Reason)
		if circuitErr := b.recordCircuitDecision(ctx, completion, run, decision); circuitErr != nil {
			return l0.ProviderRoundResponse{}, circuitErr
		}
		return l0.ProviderRoundResponse{}, terminalErr
	}
	result := httpRes.Result
	if run.route.Kind == l0.RouteKindOpenRouter && len(bytes.TrimSpace(call.Request.JSONSchema)) > 0 {
		validated, err := validateOpenRouterRoundOutput(call.Request.JSONSchema, result)
		if err != nil {
			terminalErr := b.recordTerminalFailure(
				ctx, completion, permit, run, leaf.ProviderResponseInvalid,
			)
			if circuitErr := b.recordCircuitOutcome(
				ctx, completion, run, l0.CircuitResultNotCounted, leaf.ProviderResponseInvalid, 0,
			); circuitErr != nil {
				return l0.ProviderRoundResponse{}, circuitErr
			}
			return l0.ProviderRoundResponse{}, terminalErr
		}
		result = validated
	}
	compat := l0.CompatibleChatResult{
		Model: result.Model, FinishReason: result.FinishReason, Usage: result.Usage,
	}
	_, terminalErr := b.recordTerminalSuccess(
		ctx, completion, permit, run, compat, httpRes.ReportedCost, attempt.ProviderCompletion{},
	)
	if circuitErr := b.recordCircuitDecision(ctx, completion, run, decision); circuitErr != nil {
		return l0.ProviderRoundResponse{}, circuitErr
	}
	if terminalErr != nil {
		return l0.ProviderRoundResponse{}, terminalErr
	}
	return providerRoundResponse(result), nil
}

func validateOpenRouterRoundOutput(
	schema json.RawMessage, result l0.CompatibleChatToolRoundResult,
) (l0.CompatibleChatToolRoundResult, error) {
	plan, err := l0.PlanOpenRouterOutput(schema)
	if err != nil {
		return result, err
	}
	content := ""
	if result.Content != nil {
		content = *result.Content
	}
	validated, err := l0.CompleteOpenRouterStructuredOutput(l0.OpenRouterResult{
		Model: result.Model, Content: content, FinishReason: result.FinishReason,
		ReasoningContent: result.ReasoningContent, ReasoningDetails: slices.Clone(result.ReasoningDetails),
		RawToolCalls: slices.Clone(result.RawToolCalls), ToolCalls: slices.Clone(result.ToolCalls),
	}, schema, plan)
	if err != nil {
		return result, err
	}
	if result.Content != nil {
		normalized := validated.Content
		result.Content = &normalized
	}
	return result, nil
}

func providerRoundResponse(result l0.CompatibleChatToolRoundResult) l0.ProviderRoundResponse {
	content := ""
	if result.Content != nil {
		content = *result.Content
	}
	var reasoning *string
	if result.ReasoningContent != nil {
		value := *result.ReasoningContent
		reasoning = &value
	}
	return l0.ProviderRoundResponse{
		Model: result.Model, Content: content, FinishReason: result.FinishReason,
		ReasoningContent: reasoning, ReasoningDetails: slices.Clone(result.ReasoningDetails),
		RawToolCalls: slices.Clone(result.RawToolCalls), ToolCalls: slices.Clone(result.ToolCalls),
		PromptTokens: int(result.Usage.PromptTokens), CompletionTokens: int(result.Usage.CompletionTokens),
	}
}

func (b *providerBroker) Complete(
	ctx context.Context, call AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	ctx, cancel := context.WithTimeout(ctx, attempt.MaxAttemptTimeout)
	defer cancel()
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	if call.AttemptID == "" || call.TraceID == "" {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	if !call.Restriction.Valid() {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderScopeDenied)
	}
	plan, allowed := b.authorizeOrdinalOne(call)
	if !allowed {
		return attempt.ProviderCompletion{}, b.recordDenial(ctx, call, plan.denied, plan.reason)
	}
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	req := completionRouteRequest(call)
	chain := slices.Clone(b.cfg.RoutePlan.Chain)
	failedRoute := routeIDForRoute(plan.route)
	budget := &logicalAttemptBudget{
		remaining: logicalAttemptLimit(b.cfg.Config, b.cfg.RoutePlan, plan.route),
	}
	ordinals := &attemptOrdinalCounter{next: initialPermitOrdinal + 1}
	result, err := b.dispatchAdmittedCall(ctx, call, plan, budget, ordinals)
	if err == nil {
		return result.completion, nil
	}
	state := &fallbackCallState{
		call: call, req: req, chain: chain, budget: budget, ordinals: ordinals,
	}
	return b.finishCompletionFallback(ctx, state, failedRoute, err, result.eligible)
}

func (b *providerBroker) dispatchAdmittedCall(
	ctx context.Context, call AdmittedCompletion, plan ordinalOnePlan,
	budget *logicalAttemptBudget, ordinals *attemptOrdinalCounter,
) (completionAttemptResult, error) {
	circuit, err := b.enterCircuit(ctx, call, plan)
	if err != nil {
		return completionAttemptResult{}, err
	}
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err = b.checkCallLimit(ctx, call, target); err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return completionAttemptResult{}, err
	}
	measure := b.measureRemoteInput(measureModelForRoute(plan.route), call.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, call, plan.route.ProviderID, plan.route.Model, measure)
	reservation, err := b.admit(ctx, call, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return completionAttemptResult{}, err
	}
	defer reservation.release()
	run := providerDispatch{
		route: plan.route, routeID: b.cfg.Selection.RouteID,
		startedAt: b.cfg.Clock().UTC(), reservation: reservation,
		decision: &retryDecision{}, circuit: circuit, budget: budget, ordinals: ordinals,
	}
	if err := b.commitInitialPermit(ctx, call, plan.permit, run); err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return completionAttemptResult{}, err
	}
	return b.executeWithRetries(ctx, call, plan.permit, run)
}

//nolint:gocognit // The completion retry loop keeps the shared attempt budget and terminal mapping together.
func (b *providerBroker) executeWithRetries(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
) (completionAttemptResult, error) {
	provider := providerTypeForRoute(run.route)
	settings := resolveProviderRetrySettingsFor(b.cfg.Config, provider)
	settings.requestTimeout = resolveProviderRequestTimeoutFor(
		b.cfg.Config, b.routeTarget(run.routeID), provider,
	)
	run.circuit.retryAfterCap = settings.retryAfterCap
	current := permit
	attempts := 0
	for {
		if ctx.Err() != nil {
			b.abortCircuit(run.circuit, leaf.ProviderCancelled)
			return completionAttemptResult{}, b.recordTerminalFailure(
				ctx, call, current, run, leaf.ProviderCancelled,
			)
		}
		if !run.budget.take() {
			return completionAttemptResult{}, providerReasonErr(leaf.ProviderErrorReason)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		httpRes, sendErr := b.cfg.Sender.Send(sendCtx, current)
		sendCancel()
		run.sendStarted = run.sendStarted || sendMayHaveStarted(httpRes.StatusCode, httpRes.Stage, sendErr)
		attempts++
		decision := retryDecisionForRoute(
			run.route.Kind, httpRes.StatusCode, httpRes.RetryAfter, httpRes.RawErrorBody, sendErr,
		)
		if retryableDecision(ctx, decision, attempts, settings.maxAttempts) && run.budget.available() {
			if err := b.waitForRetryDecision(
				ctx, call, current, run, decision, attempts, settings,
			); err != nil {
				b.abortCircuit(run.circuit, providerReasonOf(err))
				return completionAttemptResult{}, err
			}
			nextPermit, err := b.prepareRetryOrdinal(ctx, call, current, run, run.ordinals.take())
			if err != nil {
				b.abortCircuit(run.circuit, providerReasonOf(err))
				return completionAttemptResult{}, err
			}
			current = nextPermit
			continue
		}
		if run.decision != nil {
			*run.decision = decision
		}
		eligible := fallbackEligible(decision, sendErr)
		result, err := b.finishSend(ctx, call, current, run, httpRes, decision)
		if err == nil {
			return completionAttemptResult{completion: result}, nil
		}
		eligible = eligible && decision.Failure.Reason != "" &&
			providerReasonOf(err) == decision.Failure.Reason
		return completionAttemptResult{completion: result, eligible: eligible}, err
	}
}

func (b *providerBroker) authorizeOrdinalOne(call AdmittedCompletion) (ordinalOnePlan, bool) {
	return b.authorizeOrdinal(call, initialPermitOrdinal)
}

func (b *providerBroker) authorizeOrdinal(call AdmittedCompletion, ordinal int) (ordinalOnePlan, bool) {
	return b.authorizeOrdinalForRoute(call, ordinal, b.cfg.Selection.RouteID, false)
}

func (b *providerBroker) authorizeOrdinalForRoute(
	call AdmittedCompletion, ordinal int, routeID l0.RouteID, managedHop bool,
) (ordinalOnePlan, bool) {
	denied := egressAuditPayload{
		AttemptID:        call.AttemptID,
		ConfigGeneration: b.activeConfigGeneration(),
		Purpose:          leaf.EgressPurposeGeneration,
	}
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	if call.Mode != attempt.WorkerModeSandboxed || !validAdmittedPrompt(task, call.Prompt) ||
		(classification != leaf.DataClassificationInternal && classification != leaf.DataClassificationRestricted) {
		return ordinalOnePlan{denied: denied, reason: leaf.ProviderScopeDenied}, false
	}
	denied.Classification = classification

	resolved, err := b.resolveRoute(routeID)
	if err != nil {
		return ordinalOnePlan{denied: denied, reason: mapRouteError(err)}, false
	}
	setDeniedRoute(&denied, resolved)
	chatReq, buildReason := b.buildAdmittedOrdinalRequest(
		call, &resolved, task, classification, routeID, managedHop,
	)
	if buildReason != "" {
		return ordinalOnePlan{denied: denied, reason: buildReason}, false
	}
	return b.authorizeOrdinalEgress(call.AttemptID, call.TraceID, resolved, classification, ordinal, chatReq, denied)
}

func (b *providerBroker) buildAdmittedOrdinalRequest(
	call AdmittedCompletion, resolved *l0.CompatibleRoute, task string,
	classification leaf.DataClassification, routeID l0.RouteID, managedHop bool,
) (l0.CompatibleChatRequest, leaf.ProviderReason) {
	if call.MaxTokens != nil {
		resolved.MaxCompletionTokens = *call.MaxTokens
	}
	if call.Temperature != nil {
		resolved.Temperature = schemas.Set(*call.Temperature)
	}
	if resolved.Kind == l0.RouteKindOpenRouter {
		chatReq, err := buildRouteRequest(
			b.cfg.Config, b.cfg.RoutePlan, routeID, *resolved,
			l0.RouteRequest{
				TraceID: call.TraceID, Classification: classification, Prompt: call.Prompt,
				MaxTokens: call.MaxTokens, Temperature: call.Temperature,
			},
			managedHop,
		)
		if err != nil {
			return l0.CompatibleChatRequest{}, mapBuildError(err)
		}
		return chatReq, ""
	}
	chatReq, err := buildAdmittedRequest(task, *resolved, call.Prompt)
	if err != nil {
		return l0.CompatibleChatRequest{}, mapBuildError(err)
	}
	return chatReq, ""
}

func (b *providerBroker) recordDenial(
	ctx context.Context, call AdmittedCompletion, payload egressAuditPayload, reason leaf.ProviderReason,
) error {
	payload.Reason = reason
	payload.Outcome = egressOutcomeDenied
	input, err := b.newJournalInput(call.TraceID, call.AttemptID, EventEgressDenied, payload)
	if err != nil {
		return b.auditUnavailable(call, EventEgressDenied)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{input})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return b.auditUnavailable(call, EventEgressDenied)
	}
	b.cfg.Logger.Warn(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOutcome, egressOutcomeDenied,
		fieldReason, string(reason),
	)
	return providerReasonErr(reason)
}

func (b *providerBroker) commitInitialPermit(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
) error {
	route := run.route
	permitInput, err := b.buildPermitInput(call, permit, run, true)
	if err != nil {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	startedPayload := l0.BuildCompatibleCallStarted(route, call.Prompt, call.TraceID)
	startedInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleCallStarted, startedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallStarted)
	}
	ack, err := b.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{permitInput, startedInput})
	if err != nil || !validJournalAck(ack, doubleRowAckCount) {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	return nil
}

func (b *providerBroker) buildPermitInput(
	call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	firstReservationPermit bool,
) (l1.JournalInput, error) {
	size := permit.BodyLen()
	route := run.route
	payload := egressAuditPayload{
		AttemptID:        call.AttemptID,
		ConfigGeneration: permit.ConfigGeneration(),
		DestinationID:    permit.DestinationID(),
		Origin:           permit.Origin(),
		Purpose:          permit.Purpose(),
		Classification:   permit.Classification(),
		PayloadBytes:     &size,
		PayloadDigest:    string(permit.BodySHA256()),
		ProviderID:       route.ProviderID,
		Model:            route.Model,
		CredentialRef:    permit.CredentialRef(),
		Ordinal:          permit.Ordinal(),
		Outcome:          egressOutcomeAllowed,
	}
	reservationFields(&payload, run.reservation, string(route.Profile), firstReservationPermit)
	return b.newJournalInput(call.TraceID, call.AttemptID, EventEgressAllowed, payload)
}

func (b *providerBroker) finishSend(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	httpRes ProviderHTTPResult,
	decision retryDecision,
) (attempt.ProviderCompletion, error) {
	if decision.Failure.Reason != "" {
		terminalErr := b.recordTerminalFailure(ctx, call, permit, run, decision.Failure.Reason)
		if circuitErr := b.recordCircuitDecision(ctx, call, run, decision); circuitErr != nil {
			return attempt.ProviderCompletion{}, circuitErr
		}
		return attempt.ProviderCompletion{}, terminalErr
	}
	completion := attempt.ProviderCompletion{
		Model:        httpRes.Result.Model,
		Content:      httpRes.Result.Content,
		FinishReason: httpRes.Result.FinishReason,
	}
	if _, err := encodeTaskReply(call.Task, completion); err != nil {
		terminalErr := b.recordTerminalFailure(ctx, call, permit, run, leaf.ProviderResponseInvalid)
		if circuitErr := b.recordCircuitOutcome(
			ctx, call, run, l0.CircuitResultNotCounted, leaf.ProviderResponseInvalid, 0,
		); circuitErr != nil {
			return attempt.ProviderCompletion{}, circuitErr
		}
		return attempt.ProviderCompletion{}, terminalErr
	}
	result, terminalErr := b.recordTerminalSuccess(
		ctx, call, permit, run, httpRes.Result, httpRes.ReportedCost, completion,
	)
	if circuitErr := b.recordCircuitDecision(ctx, call, run, decision); circuitErr != nil {
		return attempt.ProviderCompletion{}, circuitErr
	}
	if terminalErr != nil {
		return attempt.ProviderCompletion{}, terminalErr
	}
	return result, nil
}

func (b *providerBroker) recordTerminalSuccess(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	result l0.CompatibleChatResult,
	reportedCost *l0.ReportedCost,
	completion attempt.ProviderCompletion,
) (attempt.ProviderCompletion, error) {
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	reservedNUSD := run.reservation.estimate.EstimatedNUSD
	var costPtr *float64
	var costField schemas.Field[float64]
	var usagePayload l0.CompatibleUsagePayload
	var settlement callSettlement
	if route.Kind == l0.RouteKindOpenRouter {
		usageCost := l0.ResolveOpenRouterUsageCost(route.Model, result.Usage, reportedCost, reservedNUSD)
		costPtr = usageCost.CostUSD
		costField = openRouterCostField(costPtr)
		usagePayload = l0.BuildOpenRouterUsage(route, result, usageCost)
		settlement = openRouterSuccessSettlement(usageCost, reservedNUSD)
	} else {
		var source string
		costPtr, costField, source = b.priceCompatibleSuccess(run, result)
		usagePayload = l0.BuildCompatibleUsage(route, result, costPtr)
		usagePayload.CostSource = source
		settlement = successSettlement(costPtr, reservedNUSD, source, "")
	}
	defer run.reservation.settle()
	completedPayload := l0.BuildCompatibleCallCompleted(route, result, call.TraceID, elapsed, costPtr)
	completedPayload.CostSource = usagePayload.CostSource
	if route.Kind == l0.RouteKindOpenRouter {
		reserved := reservedNUSD
		completedPayload.CostStatus = settlement.CostStatus
		completedPayload.CostSource = settlement.CostSource
		completedPayload.ReservedNUSD = &reserved
	}
	completedInput, err := b.newJournalInput(
		call.TraceID, route.ProviderID, l0.CompatibleCallCompleted, completedPayload,
	)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	completedInput.PromptTokens = result.Usage.PromptTokens
	completedInput.CompletionTokens = result.Usage.CompletionTokens
	completedInput.CostUSD = costField
	completedInput.CacheReadTokens = result.Usage.CacheReadTokens
	completedInput.CacheCreationTokens = result.Usage.CacheCreationTokens

	usageInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleUsageRecorded, usagePayload)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleUsageRecorded)
	}

	inputs, err := b.withSettlement(
		call, run, []l1.JournalInput{completedInput, usageInput}, settlement,
	)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, EventProviderCallSettled)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleCallCompleted)
	}
	if ctx.Err() != nil {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
	}
	b.cfg.Logger.Info(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldProviderDest, permit.DestinationID(),
		fieldProviderOutcome, providerOutcomeCompleted,
	)
	unknownPrice := costPtr == nil &&
		(route.Kind != l0.RouteKindOpenRouter || settlement.CostSource == l0.UsageCostSourceUnknown)
	if unknownPrice && run.reservation.capped {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderPricingUnavailable)
	}
	return completion, nil
}

func openRouterCostField(cost *float64) schemas.Field[float64] {
	if cost == nil {
		return schemas.Null[float64]()
	}
	return schemas.Set(*cost)
}

func openRouterSuccessSettlement(cost l0.OpenRouterUsageCost, reservedNUSD int64) callSettlement {
	if cost.CostSource == l0.UsageCostSourcePartial {
		reserved := reservedNUSD
		return callSettlement{
			Outcome: l0.SettlementCharged, CostNUSD: &reserved,
			CostStatus: l0.UsageCostSourcePartial, CostSource: l0.UsageCostSourcePartial,
			ReservedNUSD: &reserved,
		}
	}
	return successSettlement(cost.CostUSD, reservedNUSD, cost.CostSource, cost.Status)
}

// priceCompatibleSuccess prices a delivered compatible reply. A paid reply that names no tokens
// cannot be priced from its usage, so it takes the reserved upper bound as an estimate.
func (b *providerBroker) priceCompatibleSuccess(
	run providerDispatch, result l0.CompatibleChatResult,
) (costUSD *float64, field schemas.Field[float64], source string) {
	cost, costField := b.priceCompatibleResult(run.route, result)
	if cost == nil || !run.reservation.capped || !result.Usage.HasNoTokens() {
		return cost, costField, ""
	}
	reserved := float64(run.reservation.estimate.EstimatedNUSD) / nanoUSDPerUSD
	return &reserved, schemas.Set(reserved), l0.UsageCostSourceEstimated
}

func (b *providerBroker) priceCompatibleResult(
	route l0.CompatibleRoute, result l0.CompatibleChatResult,
) (*float64, schemas.Field[float64]) {
	price, ok := b.prices[string(route.Profile)+":"+result.Model]
	if !ok {
		return nil, schemas.Null[float64]()
	}
	cost, priced := l0.PriceCompatibleUsage(route.Profile, result.Model, result.Usage, &price)
	if !priced {
		return nil, schemas.Null[float64]()
	}
	return &cost, schemas.Set(cost)
}

func (b *providerBroker) recordTerminalFailure(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	reason leaf.ProviderReason,
) error {
	if !reason.Valid() {
		reason = leaf.ProviderErrorReason
	}
	reservedNUSD := int64(0)
	if run.reservation != nil {
		reservedNUSD = run.reservation.estimate.EstimatedNUSD
	}
	settlement := failureSettlement(run.sendStarted, reason, reservedNUSD)
	defer run.reservation.finish(settlement.Outcome == l0.SettlementCharged)
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	failedPayload := l0.BuildCompatibleCallFailed(route, reason, call.TraceID, elapsed)
	failedInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleCallFailed, failedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	inputs, err := b.withSettlement(call, run, []l1.JournalInput{failedInput}, settlement)
	if err != nil {
		return b.auditUnavailable(call, EventProviderCallSettled)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return b.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	b.cfg.Logger.Warn(
		recordProviderCall,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldProviderDest, permit.DestinationID(),
		fieldProviderOutcome, providerOutcomeFailed,
		fieldReason, string(reason),
	)
	return providerReasonErr(reason)
}

func (b *providerBroker) terminalAuditContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), ProviderTerminalAuditBudget)
}

func (b *providerBroker) newJournalInput(traceID, target, action string, body any) (l1.JournalInput, error) {
	rowID, err := b.cfg.NewID()
	if err != nil {
		return l1.JournalInput{}, err
	}
	encoded, err := l1.MarshalJournalPayload(body)
	if err != nil {
		return l1.JournalInput{}, err
	}
	var targetPtr *string
	if target != "" {
		targetCopy := target
		targetPtr = &targetCopy
	}
	return l1.JournalInput{
		ID:         rowID,
		TraceID:    traceID,
		Actor:      daemonActor,
		ActionType: action,
		Target:     targetPtr,
		Payload:    encoded,
		Timestamp:  b.cfg.Clock().UTC(),
	}, nil
}

func (b *providerBroker) auditUnavailable(call AdmittedCompletion, action string) error {
	b.cfg.Logger.Error(
		recordProviderAuditDegraded,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldAction, action,
		fieldReason, string(leaf.ProviderAuditUnavailable),
	)
	return providerReasonErr(leaf.ProviderAuditUnavailable)
}

func validJournalAck(ack l1.JournalAck, wantRows int) bool {
	if wantRows < 1 || ack.Rows != wantRows || ack.FirstSequence < 1 {
		return false
	}
	if ack.LastSequence != ack.FirstSequence+int64(wantRows)-1 {
		return false
	}
	digest, err := leaf.ParseDigest(ack.HeadHash)
	return err == nil && digest != "" && string(digest) != zeroAckDigest
}

func mapRouteError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported), errors.Is(err, l0.ErrProviderUnsupported):
		return leaf.ProviderProfileUnsupported
	default:
		return leaf.ProviderProfileMismatch
	}
}

func mapBuildError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported):
		return leaf.ProviderProfileUnsupported
	case errors.Is(err, l0.ErrOpenRouterPrivacyUnenforceable):
		return leaf.ProviderFallbackPrivacyUnenforceable
	case errors.Is(err, l0.ErrOpenRouterToolsUnsupported):
		return leaf.ProviderUnsupportedCallOption
	case errors.Is(err, l0.ErrCompatiblePromptInvalid):
		return leaf.ProviderScopeDenied
	default:
		return leaf.ProviderProfileMismatch
	}
}

func providerReasonErr(reason leaf.ProviderReason) error {
	if err, ok := attempt.NewProviderError(reason); ok {
		return err
	}
	fallback, _ := attempt.NewProviderError(leaf.ProviderErrorReason)
	return fallback
}

func providerReasonOf(err error) leaf.ProviderReason {
	if providerErr, ok := errors.AsType[*attempt.ProviderError](err); ok {
		return providerErr.Reason()
	}
	return leaf.ProviderErrorReason
}

func validAdmittedPrompt(task, prompt string) bool {
	switch task {
	case AttemptTaskPlan, AttemptTaskQualityAssessment, AttemptTaskEnrichment, AttemptTaskRequestAnalysis:
		return leaf.ValidPlanningPrompt(prompt)
	default:
		return leaf.ValidCompletionPrompt(prompt)
	}
}

func buildAdmittedRequest(task string, route l0.CompatibleRoute, prompt string) (l0.CompatibleChatRequest, error) {
	switch task {
	case AttemptTaskPlan, AttemptTaskQualityAssessment, AttemptTaskEnrichment, AttemptTaskRequestAnalysis:
		return l0.BuildCompatiblePlanningRequest(route, prompt)
	default:
		return l0.BuildCompatibleChatRequest(route, prompt)
	}
}

// buildRouteRequest builds the pinned OpenRouter request from the shared route plan and request payload.
func buildRouteRequest(
	cfg schemas.Config,
	plan l0.ProviderRoutePlan,
	routeID l0.RouteID,
	route l0.CompatibleRoute,
	req l0.RouteRequest,
	managedHop bool,
) (l0.CompatibleChatRequest, error) {
	in, err := buildOpenRouterRequest(cfg, plan, routeID, route, req, managedHop)
	if err != nil {
		return l0.CompatibleChatRequest{}, err
	}
	return l0.EncodeOpenRouterRequest(in)
}

func buildOpenRouterRequest(
	cfg schemas.Config,
	plan l0.ProviderRoutePlan,
	routeID l0.RouteID,
	route l0.CompatibleRoute,
	req l0.RouteRequest,
	managedHop bool,
) (l0.OpenRouterRequest, error) {
	var openRouterCfg schemas.AIOpenRouterConfig
	var err error
	if target, ok := plan.Targets[routeID]; ok {
		openRouterCfg = target.OpenRouter
	} else {
		openRouterCfg, err = schemas.OpenRouterConfigFrom(cfg)
		if err != nil {
			return l0.OpenRouterRequest{}, err
		}
	}
	classification := req.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	var capability *l0.OpenRouterCapability
	if recorded, ok := l0.DefaultOpenRouterCapabilities().Lookup(route.Model); ok {
		capability = &recorded
	}
	maxTokens := route.MaxCompletionTokens
	if req.MaxTokens != nil {
		maxTokens = *req.MaxTokens
	}
	temperature := route.Temperature
	if req.Temperature != nil {
		temperature = schemas.Set(*req.Temperature)
	}
	in := l0.OpenRouterRequest{
		Model: route.Model, Prompt: req.Prompt, MaxTokens: maxTokens, Temperature: temperature,
		TraceID: req.TraceID, Config: openRouterCfg, Classification: classification,
		Capability: capability, ManagedHop: managedHop,
	}
	if req.Round != nil {
		round := req.Round
		in.Tools = round.Tools
		in.ToolChoice = round.ToolChoice
		in.ForcedToolName = round.ForcedToolName
		in.DisableParallel = round.DisableParallel
		in.NativeConversation = round.NativeConversation
		in.PriorRound = round.PriorRound
		in.JSONSchema = round.JSONSchema
		in.Effort = round.Effort
		in.Thinking = round.Thinking
		in.ThinkingBudget = round.ThinkingBudget
	}
	return in, nil
}
