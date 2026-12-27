package daemon

import (
	"context"
	"errors"
	"slices"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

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
) (l0.ProviderRoundResponse, error) {
	circuit, err := b.enterCircuit(ctx, completion, plan)
	if err != nil {
		return l0.ProviderRoundResponse{}, err
	}
	target := admissionTarget{
		provider: plan.route.ProviderID, model: plan.route.Model, profile: plan.route.Profile,
		destinationID: plan.permit.DestinationID(),
	}
	if err = b.checkCallLimit(ctx, completion, target); err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return l0.ProviderRoundResponse{}, err
	}
	measure := b.measureRemoteInput(measureModelForRoute(plan.route), call.Request.Prompt, plan.permit.Body())
	b.logInputMeasure(ctx, completion, plan.route.ProviderID, plan.route.Model, measure)
	if call.overInputLimit(measure) {
		b.abortCircuit(circuit, leaf.ProviderContextBudgetExceeded)
		return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderContextBudgetExceeded)
	}
	reservation, err := b.admit(ctx, completion, target, measure.Tokens, plan.route.MaxCompletionTokens)
	if err != nil {
		b.abortCircuit(circuit, providerReasonOf(err))
		return l0.ProviderRoundResponse{}, err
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
		return l0.ProviderRoundResponse{}, err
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

//nolint:gocognit // The round retry state machine keeps alternate retries and the shared budget together.
func (b *providerBroker) executeRoundWithRetries(
	ctx context.Context, call AdmittedRound, completion AdmittedCompletion,
	permit broker.EgressPermit, run providerDispatch,
) (l0.ProviderRoundResponse, error) {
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
			return l0.ProviderRoundResponse{}, b.recordTerminalFailure(
				ctx, completion, current, run, leaf.ProviderCancelled,
			)
		}
		if !run.budget.take() {
			return l0.ProviderRoundResponse{}, providerReasonErr(leaf.ProviderErrorReason)
		}
		sendCtx, sendCancel := context.WithTimeout(ctx, settings.requestTimeout)
		httpRes, sendErr := b.cfg.Sender.SendRound(sendCtx, current)
		sendCancel()
		sendErr = cancelledBeforeWrite(ctx, sendErr)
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
				return l0.ProviderRoundResponse{}, permitErr
			}
			current = nextPermit
			continue
		}
		if retryableDecision(ctx, decision, attempts, settings.maxAttempts) && run.budget.available() {
			retry := b.nextRetryStep(decision, attempts, settings)
			if err := b.waitBeforeRetry(ctx, completion, current, run, retry); err != nil {
				b.abortCircuit(run.circuit, providerReasonOf(err))
				return l0.ProviderRoundResponse{}, err
			}
			nextPermit, permitErr := b.prepareRoundRetryOrdinal(
				ctx, call, completion, current, run, run.ordinals.take(), currentRequest,
			)
			if permitErr != nil {
				b.abortCircuit(run.circuit, providerReasonOf(permitErr))
				return l0.ProviderRoundResponse{}, permitErr
			}
			current = nextPermit
			continue
		}
		if run.decision != nil {
			*run.decision = decision
		}
		return b.finishRoundSend(ctx, call, completion, current, run, httpRes, decision)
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
