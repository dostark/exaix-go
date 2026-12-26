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

func (b *providerBroker) commitInitialPermitRows(
	ctx context.Context, call AdmittedCompletion, prompt string,
	permit broker.EgressPermit, run providerDispatch, pending []l1.JournalInput,
) error {
	permitInput, err := b.buildPermitInput(call, permit, run)
	if err != nil {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	startedPayload := l0.BuildCompatibleCallStarted(run.route, prompt, call.TraceID)
	startedInput, err := b.newJournalInput(call.TraceID, run.route.ProviderID, l0.CompatibleCallStarted, startedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallStarted)
	}
	inputs := make([]l1.JournalInput, 0, len(pending)+roundStartExtraRows)
	inputs = append(inputs, slices.Clone(pending)...)
	inputs = append(inputs, permitInput, startedInput)
	ack, err := b.cfg.Journal.AppendInputs(ctx, inputs)
	if err != nil || !validJournalAck(ack, len(inputs)) {
		return b.auditUnavailable(call, EventEgressAllowed)
	}
	return nil
}

func (b *providerBroker) buildPermitInput(
	call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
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
	reservationFields(&payload, run.reservation, string(route.Profile))
	return b.newJournalInput(call.TraceID, call.AttemptID, EventEgressAllowed, payload)
}

func (b *providerBroker) recordDispatchFailure(
	ctx context.Context, call AdmittedCompletion, permit broker.EgressPermit, run providerDispatch,
	reason leaf.ProviderReason,
) (attempt.ProviderCompletion, error) {
	err := b.recordTerminalFailure(ctx, call, permit, run, reason)
	if slices.Contains([]leaf.ProviderReason{
		leaf.ProviderOutcomeUnknown, leaf.ProviderResponseInvalid, leaf.ProviderResponseTooLarge,
	}, reason) {
		run.reservation.settle()
	}
	return attempt.ProviderCompletion{}, err
}

func (b *providerBroker) recordTerminalSuccess(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	run providerDispatch,
	result l0.CompatibleChatResult,
	completion attempt.ProviderCompletion,
) (attempt.ProviderCompletion, error) {
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	costPtr, costField := b.priceCompatibleResult(route.Profile, result)
	defer run.reservation.settle()
	completedPayload := l0.BuildCompatibleCallCompleted(route, result, call.TraceID, elapsed, costPtr)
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

	usagePayload := l0.BuildCompatibleUsage(route, result, costPtr)
	usageInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleUsageRecorded, usagePayload)
	if err != nil {
		return attempt.ProviderCompletion{}, b.auditUnavailable(call, l0.CompatibleUsageRecorded)
	}

	outcome, costNUSD := successSettlement(costPtr)
	inputs, err := b.withSettlement(call, run, []l1.JournalInput{completedInput, usageInput}, outcome, costNUSD)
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
	if costPtr == nil && run.reservation.capped {
		return attempt.ProviderCompletion{}, providerReasonErr(leaf.ProviderPricingUnavailable)
	}
	return completion, nil
}

func (b *providerBroker) priceCompatibleResult(
	profile schemas.CompatibleChatProfile, result l0.CompatibleChatResult,
) (*float64, schemas.Field[float64]) {
	price, ok := b.prices[string(profile)+":"+result.Model]
	if !ok {
		return nil, schemas.Null[float64]()
	}
	cost, priced := l0.PriceCompatibleUsage(profile, result.Model, result.Usage, &price)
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
	route := run.route
	elapsed := b.cfg.Clock().UTC().Sub(run.startedAt)
	failedPayload := l0.BuildCompatibleCallFailed(route, reason, call.TraceID, elapsed)
	failedInput, err := b.newJournalInput(call.TraceID, route.ProviderID, l0.CompatibleCallFailed, failedPayload)
	if err != nil {
		return b.auditUnavailable(call, l0.CompatibleCallFailed)
	}
	outcome, costNUSD := failureSettlement(reason)
	inputs, err := b.withSettlement(call, run, []l1.JournalInput{failedInput}, outcome, costNUSD)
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

func classifySendError(ctx context.Context, err error) leaf.ProviderReason {
	if sendErr, ok := errors.AsType[*ProviderSendError](err); ok {
		if sendErr.WriteMayHaveBegun || sendErr.Stage == ProviderSendStagePostWrite {
			switch sendErr.Reason {
			case leaf.ProviderRedirectRefused, leaf.ProviderResponseTooLarge, leaf.ProviderResponseInvalid:
				return sendErr.Reason
			default:
				return leaf.ProviderOutcomeUnknown
			}
		}
		if ctx.Err() != nil {
			return leaf.ProviderCancelled
		}
		if sendErr.Reason == leaf.ProviderCancelled {
			return leaf.ProviderErrorReason
		}
		if sendErr.Reason.Valid() {
			return sendErr.Reason
		}
		return leaf.ProviderErrorReason
	}
	if ctx.Err() != nil {
		return leaf.ProviderOutcomeUnknown
	}
	return leaf.ProviderErrorReason
}

func classifyHTTPStatus(code int) (leaf.ProviderReason, bool) {
	switch {
	case code >= httpStatusOKMin && code < httpStatusRedirectMin:
		return "", false
	case code >= httpStatusRedirectMin && code < httpStatusClientErrorMin:
		return leaf.ProviderRedirectRefused, true
	case code >= httpStatusServerErrorMin:
		return leaf.ProviderOutcomeUnknown, true
	default:
		return leaf.ProviderErrorReason, true
	}
}

func mapRouteError(err error) leaf.ProviderReason {
	if errors.Is(err, l0.ErrCompatibleProfileUnsupported) {
		return leaf.ProviderProfileUnsupported
	}
	return leaf.ProviderProfileMismatch
}

func mapBuildError(err error) leaf.ProviderReason {
	switch {
	case errors.Is(err, l0.ErrCompatibleProfileUnsupported):
		return leaf.ProviderProfileUnsupported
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

func providerReasonErr(reason leaf.ProviderReason) error {
	if err, ok := attempt.NewProviderError(reason); ok {
		return err
	}
	fallback, _ := attempt.NewProviderError(leaf.ProviderErrorReason)
	return fallback
}
