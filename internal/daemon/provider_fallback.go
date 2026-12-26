package daemon

import (
	"context"
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// EventProviderFallbackAttempted records one dispatched fallback hop.
	EventProviderFallbackAttempted = "provider.fallback.attempted"
	// EventProviderFallbackSkipped records one skipped fallback hop.
	EventProviderFallbackSkipped = "provider.fallback.skipped"

	recordProviderFallback    = "provider.fallback"
	fieldFallbackFrom         = "from"
	fieldFallbackTo           = "to"
	fieldFallbackReason       = "reason"
	fieldFallbackHopIndex     = "hop_index"
	fallbackOutcomeAttempted  = "attempted"
	fallbackOutcomeSkipped    = "skipped"
	defaultFallbackSkipReason = leaf.ProviderErrorReason
)

type fallbackAttemptedPayload struct {
	AttemptID string              `json:"attempt_id"`
	TraceID   string              `json:"trace_id"`
	From      string              `json:"from"`
	To        string              `json:"to"`
	Reason    leaf.ProviderReason `json:"reason"`
	HopIndex  int                 `json:"hop_index"`
	Ordinal   int                 `json:"ordinal"`
}

type fallbackSkippedPayload struct {
	AttemptID   string                `json:"attempt_id"`
	TraceID     string                `json:"trace_id"`
	From        string                `json:"from"`
	To          string                `json:"to"`
	Reason      leaf.ProviderReason   `json:"reason"`
	HopIndex    int                   `json:"hop_index"`
	Restriction leaf.RouteRestriction `json:"restriction,omitempty"`
}

// RouteAdmission carries one admitted fallback hop and its bound permit and reservation.
type RouteAdmission struct {
	Route       l0.CompatibleRoute
	Permit      broker.EgressPermit
	Reservation *providerReservation
	circuit     circuitAttempt
}

type logicalAttemptBudget struct {
	remaining int
}

func (b *logicalAttemptBudget) available() bool {
	return b != nil && b.remaining > 0
}

func (b *logicalAttemptBudget) take() bool {
	if !b.available() {
		return false
	}
	b.remaining--
	return true
}

type attemptOrdinalCounter struct {
	next int
}

func (c *attemptOrdinalCounter) peek() int {
	return c.next
}

func (c *attemptOrdinalCounter) advance() {
	c.next++
}

func (c *attemptOrdinalCounter) take() int {
	ordinal := c.next
	c.next++
	return ordinal
}

// logicalAttemptLimit returns the physical-send budget that retries and fallback hops share.
// A provider override bounds the attempts of that provider and never raises this budget.
func logicalAttemptLimit(cfg schemas.Config) int {
	return floorBoundedInt(
		cfg.AIRetry.MaxAttempts,
		schemas.MinAIRetryMaxAttempts, schemas.MaxAIRetryMaxAttempts, schemas.DefaultAIRetryMaxAttempts,
	)
}

// reservesSendForFallback reports whether the primary route must leave the last send of the shared
// budget to the fallback chain. It holds only when this failure can start a hop for this call.
func (b *providerBroker) reservesSendForFallback(
	call AdmittedCompletion, run providerDispatch, decision retryDecision, sendErr error,
) bool {
	if run.managedHop || run.budget.remaining > 1 || !fallbackEligible(decision, sendErr) {
		return false
	}
	candidates, err := l0.PlanFallback(
		b.cfg.RoutePlan.Chain, routeIDForRoute(run.route), completionRouteRequest(call),
	)
	return err == nil && len(candidates) > 0
}

// chainAllowsRetry reports whether the route can retry after delay and still leave a send and enough
// time for the fallback chain.
func (b *providerBroker) chainAllowsRetry(
	call AdmittedCompletion, run providerDispatch, decision retryDecision, delay time.Duration, sendErr error,
) bool {
	if !run.budget.available() || b.reservesSendForFallback(call, run, decision, sendErr) {
		return false
	}
	return !fallbackEligible(decision, sendErr) || run.share.allowsRetry(b.cfg.Clock(), delay)
}

// routeTimeShare is the part of the attempt time that a route can use before the fallback chain. The
// zero value sets no limit.
type routeTimeShare struct {
	retryBy time.Time
	end     time.Time
}

// setupLimit returns the limit of the connection setup of a send that starts at now.
func (s routeTimeShare) setupLimit(now time.Time, sendLimit time.Duration) time.Duration {
	if s.end.IsZero() {
		return sendLimit
	}
	return min(sendLimit, s.end.Sub(now))
}

// allowsRetry reports whether a retry after delay keeps enough of the share for its connection setup.
func (s routeTimeShare) allowsRetry(now time.Time, delay time.Duration) bool {
	return s.end.IsZero() || !now.Add(delay).After(s.retryBy)
}

// fallbackTimeShare keeps the send limit of the next usable hop for the chain, up to half of the time
// that is left. It gives no share when no hop can follow run. It writes no row and claims nothing, and
// each hop admission repeats all of its checks.
func (b *providerBroker) fallbackTimeShare(
	ctx context.Context, call AdmittedCompletion, run providerDispatch,
) routeTimeShare {
	deadline, bounded := ctx.Deadline()
	if !bounded || run.budget.remaining <= 1 {
		return routeTimeShare{}
	}
	current := routeIDForRoute(run.route)
	if run.managedHop {
		current = run.routeID
	}
	req := completionRouteRequest(call)
	candidates, err := l0.PlanFallback(run.chain, current, req)
	if err != nil {
		return routeTimeShare{}
	}
	for _, candidate := range candidates {
		hop, reason := b.evaluateFallbackHop(ctx, candidate, req, run.ordinals.peek())
		if reason != "" || b.circuits.refuses(hop.circuitKey(), b.circuits.now()) {
			continue
		}
		hopLimit := resolveProviderRequestTimeoutFor(
			b.cfg.Config, b.routeTarget(candidate), providerTypeForRoute(hop.route),
		)
		now := b.cfg.Clock()
		left := deadline.Sub(now)
		if left <= 0 {
			return routeTimeShare{}
		}
		//nolint:mnd // The chain gets at most half of the time, and the second half of a share is for setup.
		share, half := left-min(hopLimit, left/2), time.Duration(2)
		return routeTimeShare{retryBy: now.Add(share / half), end: now.Add(share)}
	}
	return routeTimeShare{}
}

func routeIDForRoute(route l0.CompatibleRoute) l0.RouteID {
	return l0.RouteID{Provider: providerTypeForRoute(route), Model: route.Model}
}

func completionRouteRequest(call AdmittedCompletion) l0.RouteRequest {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	return l0.RouteRequest{
		AttemptID: call.AttemptID, TraceID: call.TraceID, Classification: classification,
		MaxTokens: call.MaxTokens, Temperature: call.Temperature, Task: task,
		Restriction: call.Restriction, Prompt: call.Prompt,
	}
}

func roundRouteRequest(call AdmittedRound) l0.RouteRequest {
	task := call.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := call.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	round := call.Request
	return l0.RouteRequest{
		AttemptID: call.AttemptID, TraceID: call.TraceID, Classification: classification,
		Task: task, Restriction: call.Restriction, Prompt: round.Prompt, Round: &round,
	}
}

func fallbackCompletion(req l0.RouteRequest) AdmittedCompletion {
	task := req.Task
	if task == "" {
		task = AttemptTaskComplete
	}
	classification := req.Classification
	if classification == "" {
		classification = leaf.DataClassificationInternal
	}
	return AdmittedCompletion{
		AttemptID: req.AttemptID, TraceID: req.TraceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: req.Prompt, Task: task, Classification: classification, Restriction: req.Restriction,
	}
}

func fallbackEligible(decision retryDecision, sendErr error) bool {
	if sendErr != nil {
		sendFailure, ok := errors.AsType[*ProviderSendError](sendErr)
		if !ok || sendFailure.WriteMayHaveBegun || sendFailure.Stage == ProviderSendStagePostWrite {
			return false
		}
		if sendFailure.Stage != ProviderSendStageDial && sendFailure.Stage != ProviderSendStagePolicy {
			return false
		}
		return sendFailure.Reason != leaf.ProviderCancelled
	}
	if !decision.Failure.Retryable {
		return false
	}
	return decision.Failure.Class == l0.OpenRouterFailureCooldown ||
		decision.Failure.Class == l0.OpenRouterFailureNotCounted
}

func isFallbackSkipReason(reason leaf.ProviderReason) bool {
	switch reason {
	case leaf.ProviderContentRestrictedToRoute, leaf.ProviderFallbackPolicyDowngrade,
		leaf.ProviderFallbackDestinationUnregistered, leaf.ProviderFallbackCredentialMissing,
		leaf.ProviderFallbackBudget, leaf.ProviderFallbackCircuitOpen,
		leaf.ProviderFallbackPrivacyUnenforceable, leaf.ProviderFallbackUnsupported:
		return true
	default:
		return false
	}
}

func fallbackHopIndex(chain []l0.RouteID, candidate l0.RouteID) int {
	for index, id := range chain {
		if id == candidate {
			return index
		}
	}
	return 0
}

func fallbackRestrictionHop(
	chain []l0.RouteID, failed l0.RouteID,
) (l0.RouteID, int, bool) {
	for index, id := range chain {
		if id != failed {
			continue
		}
		if index+1 >= len(chain) {
			return l0.RouteID{}, 0, false
		}
		return chain[index+1], index + 1, true
	}
	return l0.RouteID{}, 0, false
}

type fallbackCallState struct {
	call     AdmittedCompletion
	req      l0.RouteRequest
	chain    []l0.RouteID
	budget   *logicalAttemptBudget
	ordinals *attemptOrdinalCounter
}

type fallbackLoopState struct {
	fromRoute      l0.RouteID
	previousReason leaf.ProviderReason
	skipped        []leaf.ProviderReason
	dispatched     bool
	lastTerminal   error
}

func (b *providerBroker) finishCompletionFallback(
	ctx context.Context, state *fallbackCallState, failedRoute l0.RouteID,
	originalErr error, eligible bool,
) (attempt.ProviderCompletion, error) {
	if state.req.Restriction != leaf.RouteRestrictionNone {
		return b.restrictedFallback(ctx, state, failedRoute, originalErr)
	}
	if !eligible || len(state.chain) == 0 {
		return attempt.ProviderCompletion{}, originalErr
	}
	candidates, err := l0.PlanFallback(state.chain, failedRoute, state.req)
	if err != nil || len(candidates) == 0 {
		return attempt.ProviderCompletion{}, originalErr
	}
	previousReason := providerReasonOf(originalErr)
	if !previousReason.Valid() {
		previousReason = defaultFallbackSkipReason
	}
	loop := fallbackLoopState{
		fromRoute: failedRoute, previousReason: previousReason, lastTerminal: originalErr,
		skipped: make([]leaf.ProviderReason, 0, len(candidates)),
	}
	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderCancelled)
		}
		if !state.budget.available() {
			break
		}
		result, done, err := b.tryFallbackCompletionCandidate(ctx, state, &loop, candidate)
		if done {
			return result, err
		}
	}
	if reason := fallbackSkipResult(candidates, &loop); reason != "" {
		return attempt.ProviderCompletion{}, providerReasonErr(reason)
	}
	if loop.lastTerminal == nil {
		loop.lastTerminal = originalErr
	}
	return attempt.ProviderCompletion{}, loop.lastTerminal
}

func (b *providerBroker) restrictedFallback(
	ctx context.Context, state *fallbackCallState, failedRoute l0.RouteID, originalErr error,
) (attempt.ProviderCompletion, error) {
	if to, hopIndex, ok := fallbackRestrictionHop(state.chain, failedRoute); ok {
		if err := b.recordFallbackSkipped(
			ctx, state.req, failedRoute, to, leaf.ProviderContentRestrictedToRoute, hopIndex,
		); err != nil {
			return attempt.ProviderCompletion{}, err
		}
	}
	return attempt.ProviderCompletion{}, originalErr
}

func fallbackSkipResult(candidates []l0.RouteID, loop *fallbackLoopState) leaf.ProviderReason {
	if loop.dispatched || len(loop.skipped) != len(candidates) || len(loop.skipped) == 0 {
		return ""
	}
	reason := loop.skipped[0]
	allCircuit := true
	for _, skip := range loop.skipped {
		if skip != leaf.ProviderFallbackCircuitOpen {
			allCircuit = false
			break
		}
	}
	if allCircuit {
		return leaf.ProviderFallbackCircuitOpen
	}
	return reason
}

func (b *providerBroker) tryFallbackCompletionCandidate(
	ctx context.Context, state *fallbackCallState, loop *fallbackLoopState, candidate l0.RouteID,
) (attempt.ProviderCompletion, bool, error) {
	hopIndex := fallbackHopIndex(state.chain, candidate)
	ordinal := state.ordinals.peek()
	admission, reason := b.admitFallbackHop(ctx, candidate, state.req, ordinal)
	if reason != "" {
		if !isFallbackSkipReason(reason) {
			return attempt.ProviderCompletion{}, true, providerReasonErr(reason)
		}
		if err := b.recordFallbackSkipped(
			ctx, state.req, loop.fromRoute, candidate, reason, hopIndex,
		); err != nil {
			return attempt.ProviderCompletion{}, true, err
		}
		loop.skipped = append(loop.skipped, reason)
		return attempt.ProviderCompletion{}, false, nil
	}
	state.ordinals.advance()
	outcome, hopErr := b.executeFallbackCompletionHop(
		ctx, state, loop, candidate, admission, hopIndex, ordinal,
	)
	if hopErr == nil {
		loop.dispatched = true
		return outcome.completion, true, nil
	}
	loop.dispatched = true
	loop.lastTerminal = hopErr
	if !outcome.eligible {
		return attempt.ProviderCompletion{}, true, hopErr
	}
	loop.fromRoute = candidate
	loop.previousReason = providerReasonOf(hopErr)
	if !loop.previousReason.Valid() {
		loop.previousReason = defaultFallbackSkipReason
	}
	return attempt.ProviderCompletion{}, false, nil
}

func (b *providerBroker) executeFallbackCompletionHop(
	ctx context.Context, state *fallbackCallState, loop *fallbackLoopState,
	candidate l0.RouteID, admission RouteAdmission, hopIndex, ordinal int,
) (completionAttemptResult, error) {
	if err := b.recordFallbackAttempted(
		ctx, state.req, loop.fromRoute, candidate, loop.previousReason, hopIndex, ordinal,
	); err != nil {
		admission.Reservation.release()
		b.abortCircuit(admission.circuit, providerReasonOf(err))
		return completionAttemptResult{}, err
	}
	run := providerDispatch{
		route: admission.Route, routeID: candidate, startedAt: b.cfg.Clock().UTC(),
		reservation: admission.Reservation, decision: &retryDecision{}, circuit: admission.circuit,
		budget: state.budget, ordinals: state.ordinals, managedHop: true, chain: state.chain,
	}
	if err := b.commitInitialPermit(ctx, state.call, admission.Permit, run); err != nil {
		admission.Reservation.release()
		b.abortCircuit(admission.circuit, providerReasonOf(err))
		return completionAttemptResult{}, err
	}
	outcome, hopErr := b.executeWithRetries(ctx, state.call, admission.Permit, run)
	admission.Reservation.release()
	return outcome, hopErr
}

func (b *providerBroker) finishRoundFallback(
	ctx context.Context, req l0.RouteRequest, chain []l0.RouteID,
	failedRoute l0.RouteID, originalErr error,
) (l0.ProviderRoundResponse, error) {
	if req.Restriction != leaf.RouteRestrictionNone {
		if to, hopIndex, ok := fallbackRestrictionHop(chain, failedRoute); ok {
			if err := b.recordFallbackSkipped(
				ctx, req, failedRoute, to, leaf.ProviderContentRestrictedToRoute, hopIndex,
			); err != nil {
				return l0.ProviderRoundResponse{}, err
			}
		}
	}
	return l0.ProviderRoundResponse{}, originalErr
}

func (b *providerBroker) recordFallbackSkipped(
	ctx context.Context, req l0.RouteRequest, from, to l0.RouteID,
	reason leaf.ProviderReason, hopIndex int,
) error {
	if !reason.Valid() {
		reason = defaultFallbackSkipReason
	}
	payload := fallbackSkippedPayload{
		AttemptID: req.AttemptID, TraceID: req.TraceID,
		From: from.Key(), To: to.Key(), Reason: reason, HopIndex: hopIndex,
		Restriction: req.Restriction,
	}
	if err := b.appendFallbackRow(ctx, req, to, EventProviderFallbackSkipped, payload); err != nil {
		return err
	}
	b.logFallback(req, from.Key(), to.Key(), reason, hopIndex, fallbackOutcomeSkipped)
	return nil
}

func (b *providerBroker) recordFallbackAttempted(
	ctx context.Context, req l0.RouteRequest, from, to l0.RouteID,
	reason leaf.ProviderReason, hopIndex, ordinal int,
) error {
	if !reason.Valid() {
		reason = defaultFallbackSkipReason
	}
	payload := fallbackAttemptedPayload{
		AttemptID: req.AttemptID, TraceID: req.TraceID,
		From: from.Key(), To: to.Key(), Reason: reason, HopIndex: hopIndex, Ordinal: ordinal,
	}
	if err := b.appendFallbackRow(ctx, req, to, EventProviderFallbackAttempted, payload); err != nil {
		return err
	}
	b.logFallback(req, from.Key(), to.Key(), reason, hopIndex, fallbackOutcomeAttempted)
	return nil
}

func (b *providerBroker) appendFallbackRow(
	ctx context.Context, req l0.RouteRequest, to l0.RouteID, event string, payload any,
) error {
	input, err := b.newJournalInput(req.TraceID, to.Key(), event, payload)
	if err != nil {
		return b.auditUnavailable(fallbackCompletion(req), event)
	}
	auditCtx, cancel := b.terminalAuditContext(ctx)
	defer cancel()
	ack, err := b.cfg.Journal.AppendInputs(auditCtx, []l1.JournalInput{input})
	if err != nil || !validJournalAck(ack, singleRowAckCount) {
		return b.auditUnavailable(fallbackCompletion(req), event)
	}
	return nil
}

func (b *providerBroker) logFallback(
	req l0.RouteRequest, from, to string, reason leaf.ProviderReason,
	hopIndex int, outcome string,
) {
	args := []any{
		fieldAttemptID, req.AttemptID,
		fieldTraceID, req.TraceID,
		fieldFallbackFrom, from,
		fieldFallbackTo, to,
		fieldFallbackReason, string(reason),
		fieldFallbackHopIndex, hopIndex,
		fieldProviderOutcome, outcome,
	}
	if outcome == fallbackOutcomeSkipped {
		b.cfg.Logger.Warn(recordProviderFallback, args...)
		return
	}
	b.cfg.Logger.Info(recordProviderFallback, args...)
}

func fallbackTargetSupported(route l0.RouteID, plan l0.ProviderRoutePlan) bool {
	provider := route.Provider
	if target, ok := plan.Targets[route]; ok && target.Provider != "" {
		provider = target.Provider
	}
	return provider == leaf.ProviderOpenRouter || provider == leaf.ProviderOpenAIChat
}

func fallbackDestinationSkipReason(reason leaf.ProviderReason) leaf.ProviderReason {
	if reason == leaf.ProviderClassificationDenied {
		return leaf.ProviderFallbackPolicyDowngrade
	}
	return leaf.ProviderFallbackDestinationUnregistered
}

func fallbackAdmissionSkipReason(reason leaf.ProviderReason) (leaf.ProviderReason, bool) {
	switch reason {
	case leaf.ProviderBudgetExceeded, leaf.ProviderDestinationBudgetExceeded,
		leaf.ProviderCallsPerMinuteExceeded, leaf.ProviderTokensPerHourExceeded:
		return leaf.ProviderFallbackBudget, true
	default:
		return reason, false
	}
}

// evaluatedHop is a fallback hop that passed each check before its circuit claim.
type evaluatedHop struct {
	route         l0.CompatibleRoute
	request       broker.EgressRequest
	destinationID string
}

func (h evaluatedHop) circuitKey() circuitKey {
	return circuitKey{
		DestinationID: h.destinationID, ProviderID: h.route.ProviderID, Model: h.route.Model,
	}
}

// evaluateFallbackHop checks the target, request, destination and credential of one hop. It changes no
// state and writes no row.
func (b *providerBroker) evaluateFallbackHop(
	ctx context.Context, route l0.RouteID, req l0.RouteRequest, ordinal int,
) (evaluatedHop, leaf.ProviderReason) {
	if !fallbackTargetSupported(route, b.cfg.RoutePlan) {
		return evaluatedHop{}, leaf.ProviderFallbackUnsupported
	}
	resolved, err := b.resolveRoute(route)
	if err != nil {
		return evaluatedHop{}, leaf.ProviderFallbackUnsupported
	}
	if req.MaxTokens != nil {
		resolved.MaxCompletionTokens = *req.MaxTokens
	}
	if req.Temperature != nil {
		resolved.Temperature = schemas.Set(*req.Temperature)
	}
	chatReq, reason := b.fallbackHopRequest(route, resolved, req)
	if reason != "" {
		return evaluatedHop{}, reason
	}
	egressReq := b.fallbackEgressRequest(resolved, req, fallbackCompletion(req), chatReq, ordinal)
	egressDecision := broker.EvaluateEgress(
		b.cfg.Config.Security.Egress, b.fallbackAllowNet(), egressReq,
	)
	if !egressDecision.Allowed {
		return evaluatedHop{}, fallbackDestinationSkipReason(egressDecision.Reason)
	}
	if skip := b.checkFallbackCredential(ctx, resolved.KeyEnv); skip != "" {
		return evaluatedHop{}, skip
	}
	return evaluatedHop{
		route: resolved, request: egressReq, destinationID: egressDecision.DestinationID,
	}, ""
}

func (b *providerBroker) admitFallbackHop(
	ctx context.Context, route l0.RouteID, req l0.RouteRequest, ordinal int,
) (RouteAdmission, leaf.ProviderReason) {
	if req.Restriction != leaf.RouteRestrictionNone {
		return RouteAdmission{}, leaf.ProviderContentRestrictedToRoute
	}
	if ctx.Err() != nil {
		return RouteAdmission{}, leaf.ProviderCancelled
	}
	hop, skip := b.evaluateFallbackHop(ctx, route, req, ordinal)
	if skip != "" {
		return RouteAdmission{}, skip
	}
	resolved, completion := hop.route, fallbackCompletion(req)
	circuit, skip := b.claimFallbackCircuit(ctx, completion, hop.circuitKey())
	if skip != "" {
		return RouteAdmission{}, skip
	}
	measure := b.measureRemoteInput(measureModelForRoute(resolved), req.Prompt, hop.request.Body)
	target := admissionTarget{
		provider: resolved.ProviderID, model: resolved.Model, profile: resolved.Profile,
		destinationID: hop.destinationID,
	}
	reservation, skip := b.reserveFallbackHop(
		ctx, target, measure, resolved.MaxCompletionTokens, circuit,
	)
	if skip != "" {
		return RouteAdmission{}, skip
	}
	permit, authDecision := broker.AuthorizeEgress(
		b.cfg.Config.Security.Egress, b.fallbackAllowNet(), hop.request,
	)
	if !authDecision.Allowed || !permit.Valid() {
		reservation.release()
		b.abortCircuit(circuit, authDecision.Reason)
		return RouteAdmission{}, fallbackDestinationSkipReason(authDecision.Reason)
	}
	b.logInputMeasure(ctx, completion, resolved.ProviderID, resolved.Model, measure)
	b.logAdmission(ctx, target, reservation.estimate, admissionAllowed)
	return RouteAdmission{
		Route: resolved, Permit: permit, Reservation: reservation,
		circuit: circuit,
	}, ""
}

// checkFallbackCredential skips a hop without a resolvable credential before any circuit probe or permit.
func (b *providerBroker) checkFallbackCredential(ctx context.Context, keyEnv string) leaf.ProviderReason {
	available := b.cfg.Sender.CredentialAvailable(ctx, keyEnv)
	if ctx.Err() != nil {
		return leaf.ProviderCancelled
	}
	if !available {
		return leaf.ProviderFallbackCredentialMissing
	}
	return ""
}

func (b *providerBroker) fallbackAllowNet() []string {
	if !b.cfg.Config.System.HasAllowNet {
		return nil
	}
	return b.cfg.Config.System.AllowNet
}

func (b *providerBroker) fallbackEgressRequest(
	resolved l0.CompatibleRoute, req l0.RouteRequest, completion AdmittedCompletion,
	chatReq l0.CompatibleChatRequest, ordinal int,
) broker.EgressRequest {
	return broker.EgressRequest{
		AttemptID: req.AttemptID, TraceID: req.TraceID, ConfigGeneration: b.activeConfigGeneration(),
		Route: resolved, Purpose: leaf.EgressPurposeGeneration, Classification: completion.Classification,
		Ordinal: ordinal, Body: chatReq.Body, BodySHA256: chatReq.SHA256,
	}
}

func (b *providerBroker) claimFallbackCircuit(
	ctx context.Context, completion AdmittedCompletion, key circuitKey,
) (circuitAttempt, leaf.ProviderReason) {
	now := b.circuits.now()
	decision, transition, token := b.circuits.AllowTicket(key, now)
	switch decision {
	case l0.CircuitDecisionAllowedClosed:
		return circuitAttempt{key: key, active: true, token: token}, ""
	case l0.CircuitDecisionAllowedHalfOpenProbe:
		return b.claimFallbackProbe(ctx, completion, key, transition, token, now)
	default:
		return circuitAttempt{}, leaf.ProviderFallbackCircuitOpen
	}
}

func (b *providerBroker) claimFallbackProbe(
	ctx context.Context, completion AdmittedCompletion, key circuitKey,
	transition l0.CircuitTransition, token l0.CircuitToken, now time.Time,
) (circuitAttempt, leaf.ProviderReason) {
	probe := circuitAttempt{key: key, active: true, probe: true, token: token}
	if !transition.Changed {
		return probe, ""
	}
	if err := b.appendCircuitTransition(
		ctx, completion, key, EventProviderCircuitHalfOpened, transition, 0,
	); err != nil {
		b.circuits.RecordTicket(
			key, token, l0.CircuitResultProbeReleased, leaf.ProviderAuditUnavailable, now, 0,
		)
		return circuitAttempt{}, providerReasonOf(err)
	}
	return probe, ""
}

func (b *providerBroker) reserveFallbackHop(
	ctx context.Context, target admissionTarget,
	measure l0.InputMeasure, maxOutput int64, circuit circuitAttempt,
) (*providerReservation, leaf.ProviderReason) {
	estimate := l0.Admission{EstimatedTokens: measure.Tokens}
	priced := false
	if target.paid() {
		estimate.EstimatedNUSD, priced = b.estimatePaidCost(target, measure.Tokens, maxOutput)
	}
	reservation, reason := b.reserveAdmission(ctx, target, estimate, priced)
	if reason != "" {
		b.abortCircuit(circuit, reason)
		if skipReason, ok := fallbackAdmissionSkipReason(reason); ok {
			return nil, skipReason
		}
		return nil, reason
	}
	return reservation, ""
}

func (b *providerBroker) fallbackHopRequest(
	routeID l0.RouteID, resolved l0.CompatibleRoute, req l0.RouteRequest,
) (l0.CompatibleChatRequest, leaf.ProviderReason) {
	var (
		chatReq l0.CompatibleChatRequest
		err     error
	)
	switch {
	case resolved.Kind == l0.RouteKindOpenRouter:
		chatReq, err = buildRouteRequest(b.cfg.Config, b.cfg.RoutePlan, routeID, resolved, req, true)
	case req.Round != nil:
		chatReq, err = l0.BuildCompatibleChatToolRequest(resolved, *req.Round)
	default:
		chatReq, err = buildAdmittedRequest(req.Task, resolved, req.Prompt)
	}
	if err == nil {
		return chatReq, ""
	}
	if errors.Is(err, l0.ErrOpenRouterPrivacyUnenforceable) {
		return l0.CompatibleChatRequest{}, leaf.ProviderFallbackPrivacyUnenforceable
	}
	return l0.CompatibleChatRequest{}, leaf.ProviderFallbackUnsupported
}
