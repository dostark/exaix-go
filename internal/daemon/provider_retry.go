package daemon

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	recordProviderRetry          = "provider.retry"
	fieldProviderDelayMs         = "delay_ms"
	httpStatusTooManyRequests    = 429
	defaultProviderMaxAttempts   = 3
	minProviderMaxAttempts       = 1
	maxProviderMaxAttempts       = 10
	defaultProviderBackoffBaseMs = 1000.0
	minProviderBackoffBaseMs     = 100.0
	maxProviderBackoffBaseMs     = 10000.0
	defaultProviderTimeoutMs     = 30000.0
	maxProviderTimeoutMs         = 300000.0
	defaultProviderRetryAfterMs  = 60000.0
	minProviderRetryAfterMs      = 1000.0
	maxProviderRetryAfterMs      = 3600000.0
	minWholeMilliseconds         = 1.0
)

type providerRetrySettings struct {
	maxAttempts    int
	policy         l0.RetryPolicyConfig
	retryAfterCap  time.Duration
	requestTimeout time.Duration
}

func resolveProviderRetrySettings(cfg schemas.Config) providerRetrySettings {
	maxAttempts := floorBoundedInt(
		cfg.AIRetry.MaxAttempts, minProviderMaxAttempts, maxProviderMaxAttempts, defaultProviderMaxAttempts,
	)
	backoffBase := floorBoundedMs(
		cfg.AIRetry.BackoffBaseMs, minProviderBackoffBaseMs, maxProviderBackoffBaseMs, defaultProviderBackoffBaseMs,
	)
	if ovr, ok := cfg.AIRetry.Providers[string(leaf.ProviderOpenAIChat)]; ok {
		maxAttempts = floorBoundedInt(ovr.MaxAttempts, minProviderMaxAttempts, maxProviderMaxAttempts, maxAttempts)
		backoffBase = floorBoundedMs(ovr.BackoffBaseMs, minProviderBackoffBaseMs, maxProviderBackoffBaseMs, backoffBase)
	}
	policy := l0.CreateLLMRetryPolicy()
	policy.InitialDelayMs = backoffBase

	retryAfterMs := floorBoundedMs(
		cfg.AIRetry.RetryAfterMaxMs, minProviderRetryAfterMs, maxProviderRetryAfterMs, defaultProviderRetryAfterMs,
	)
	return providerRetrySettings{
		maxAttempts:    maxAttempts,
		policy:         policy,
		retryAfterCap:  time.Duration(int64(retryAfterMs)) * time.Millisecond,
		requestTimeout: resolveProviderRequestTimeout(cfg),
	}
}

func resolveProviderRequestTimeout(cfg schemas.Config) time.Duration {
	perReqMs := clampOptionalTimeoutMs(cfg.AIRetry.TimeoutPerRequestMs, defaultProviderTimeoutMs)
	providerTimeoutMs := clampOptionalTimeoutMs(cfg.AITimeout.DefaultMs, defaultProviderTimeoutMs)
	if specific, ok := cfg.AITimeout.Providers[string(leaf.ProviderOpenAIChat)]; ok && specific > 0 {
		providerTimeoutMs = clampOptionalTimeoutMs(specific, providerTimeoutMs)
	}
	bestMs := math.Min(perReqMs, providerTimeoutMs)
	if cfg.AI != nil && cfg.AI.TimeoutMs.IsSet() && cfg.AI.TimeoutMs.Value > 0 &&
		!math.IsNaN(cfg.AI.TimeoutMs.Value) && !math.IsInf(cfg.AI.TimeoutMs.Value, 0) {
		clamped := math.Min(cfg.AI.TimeoutMs.Value, maxProviderTimeoutMs)
		floored := math.Floor(clamped)
		if floored >= minWholeMilliseconds && floored < bestMs {
			bestMs = floored
		}
	}
	return time.Duration(int64(bestMs)) * time.Millisecond
}

func clampOptionalTimeoutMs(raw, fallback float64) float64 {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return fallback
	}
	floored := math.Floor(math.Min(raw, maxProviderTimeoutMs))
	if floored < minWholeMilliseconds {
		return fallback
	}
	return floored
}

func floorBoundedInt(raw float64, minVal, maxVal, fallback int) int {
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return fallback
	}
	floored := int(math.Floor(raw))
	if floored < minVal || floored > maxVal {
		return fallback
	}
	return floored
}

func floorBoundedMs(raw, minVal, maxVal, fallback float64) float64 {
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw < minVal || raw > maxVal {
		return fallback
	}
	return math.Floor(raw)
}

func (s providerRetrySettings) nextDelay(ordinal int, jitterSample float64, retryAfter time.Duration) time.Duration {
	sample := jitterSample
	if math.IsNaN(sample) || math.IsInf(sample, 0) || sample < 0 {
		sample = 0
	} else if sample >= 1 {
		sample = math.Nextafter(1, 0)
	}
	delayMs := l0.CalculateRetryDelay(s.policy, ordinal, sample)
	delay := time.Duration(delayMs) * time.Millisecond
	if retryAfter > 0 {
		capped := min(retryAfter, s.retryAfterCap)
		delay = max(delay, capped)
	}
	return delay
}

func retryableSendFailure(httpRes ProviderHTTPResult, sendErr error) (time.Duration, bool) {
	if sendErr == nil {
		if httpRes.StatusCode == httpStatusTooManyRequests {
			return httpRes.RetryAfter, true
		}
		return 0, false
	}
	if sErr, ok := errors.AsType[*ProviderSendError](sendErr); ok {
		return 0, !sErr.WriteMayHaveBegun && sErr.Stage == ProviderSendStageDial
	}
	return 0, false
}

func (b *providerBroker) prepareRetryOrdinal(
	ctx context.Context,
	call AdmittedCompletion,
	current broker.EgressPermit,
	route l0.CompatibleRoute,
	startedAt time.Time,
	ordinal int,
) (broker.EgressPermit, error) {
	if ctx.Err() != nil {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, call, current, route, startedAt, leaf.ProviderCancelled,
		)
	}
	nextPlan, ok := b.authorizeOrdinal(call, ordinal)
	if !ok {
		return broker.EgressPermit{}, b.recordTerminalFailure(
			ctx, call, current, route, startedAt, nextPlan.reason,
		)
	}
	if err := b.commitLaterPermit(ctx, call, nextPlan.permit, route, startedAt); err != nil {
		return broker.EgressPermit{}, err
	}
	return nextPlan.permit, nil
}

func (b *providerBroker) commitLaterPermit(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	startedAt time.Time,
) error {
	permitInput, err := b.buildPermitInput(call, permit, route)
	if err != nil {
		return b.failLaterPermitAudit(ctx, call, permit, route, startedAt)
	}
	ack, err := b.cfg.Journal.AppendInputs(ctx, []l1.JournalInput{permitInput})
	if err == nil && validJournalAck(ack, singleRowAckCount) {
		return nil
	}
	if ctx.Err() != nil {
		return b.recordTerminalFailure(ctx, call, permit, route, startedAt, leaf.ProviderCancelled)
	}
	return b.failLaterPermitAudit(ctx, call, permit, route, startedAt)
}

func (b *providerBroker) failLaterPermitAudit(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	startedAt time.Time,
) error {
	_ = b.auditUnavailable(call, EventEgressAllowed)
	_ = b.recordTerminalFailure(ctx, call, permit, route, startedAt, leaf.ProviderAuditUnavailable)
	return providerReasonErr(leaf.ProviderAuditUnavailable)
}

func (b *providerBroker) waitBeforeRetry(
	ctx context.Context,
	call AdmittedCompletion,
	permit broker.EgressPermit,
	route l0.CompatibleRoute,
	startedAt time.Time,
	delay time.Duration,
) error {
	b.cfg.Logger.Warn(
		recordProviderRetry,
		fieldAttemptID, call.AttemptID,
		fieldTraceID, call.TraceID,
		fieldProviderOrdinal, permit.Ordinal(),
		fieldReason, string(leaf.ProviderErrorReason),
		fieldProviderDelayMs, delay.Milliseconds(),
	)
	waitErr := b.cfg.Wait(ctx, delay)
	if ctx.Err() != nil || errors.Is(waitErr, context.Canceled) || errors.Is(waitErr, context.DeadlineExceeded) {
		return b.recordTerminalFailure(ctx, call, permit, route, startedAt, leaf.ProviderCancelled)
	}
	if waitErr != nil {
		return b.recordTerminalFailure(ctx, call, permit, route, startedAt, leaf.ProviderErrorReason)
	}
	return nil
}
