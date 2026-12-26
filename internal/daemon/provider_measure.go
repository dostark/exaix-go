package daemon

import (
	"context"
	"log/slog"

	"github.com/dostark/exaix-go/internal/core/l0"
)

const (
	recordProviderMeasure = "provider.measure"
	fieldMeasureProvider  = "provider"
	fieldMeasureModel     = "model"
	fieldMeasureEncoding  = "encoding"
	fieldInputTokens      = "input_tokens"
)

// measureRemoteInput counts the prompt and the projection of the built request body.
// A body without a projection is measured by the prompt estimate, like a tokenizer error.
func (b *providerBroker) measureRemoteInput(model, prompt string, body []byte) l0.InputMeasure {
	measure, err := l0.MeasureCompatibleInput(b.cfg.Tokenizer, model, prompt, body)
	if err != nil {
		return l0.InputMeasure{
			Tokens: int64(l0.EstimateTokens(prompt)), Encoding: l0.TokenEncodingHeuristic, TokenizerErr: err,
		}
	}
	return measure
}

// logInputMeasure records one input measurement. A fallback to the estimate records a warning.
func (b *providerBroker) logInputMeasure(
	ctx context.Context, call AdmittedCompletion, providerID, model string, measure l0.InputMeasure,
) {
	level := slog.LevelDebug
	if measure.TokenizerErr != nil {
		level = slog.LevelWarn
	}
	b.cfg.Logger.Log(ctx, level, recordProviderMeasure,
		fieldAttemptID, call.AttemptID,
		fieldMeasureProvider, providerID,
		fieldMeasureModel, model,
		fieldMeasureEncoding, string(measure.Encoding),
		fieldInputTokens, measure.Tokens,
	)
}

// measureModelForRoute selects the estimator model of one resolved route.
func measureModelForRoute(route l0.CompatibleRoute) string {
	if route.Kind == l0.RouteKindOpenRouter {
		if capability, ok := l0.DefaultOpenRouterCapabilities().Lookup(route.Model); ok {
			return capability.EstimatorModel(route.Model)
		}
	}
	return route.Model
}
