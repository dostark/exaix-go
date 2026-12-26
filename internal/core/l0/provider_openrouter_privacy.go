package l0

import (
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// OpenRouterPrivacyPlan applies the forced privacy fields and upstream pin rules.
// A classification of confidential or restricted forces zdr, deny collection and no fallbacks;
// a managed hop always pins one upstream provider. A direct call at those classifications
// sets only or order, or both as that same one-provider pin.
func OpenRouterPrivacyPlan(
	cfg schemas.AIOpenRouterConfig, classification leaf.DataClassification, managedHop bool,
) (schemas.OpenRouterRoutingConfig, error) {
	if !classification.Valid() {
		return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
	}
	out := cloneOpenRouterRouting(cfg.Routing)
	if openRouterProviderPinsBlank(out.Provider) {
		return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
	}
	highPrivacy := classification == leaf.DataClassificationConfidential ||
		classification == leaf.DataClassificationRestricted
	if !highPrivacy && !managedHop {
		return out, nil
	}
	if out.Provider == nil {
		out.Provider = &schemas.OpenRouterProviderRouting{}
	}
	if err := forceOpenRouterPrivacyProvider(out.Provider, highPrivacy, managedHop); err != nil {
		return schemas.OpenRouterRoutingConfig{}, err
	}
	if highPrivacy {
		if !forceOpenRouterFieldBool(&out.ZDR, true) {
			return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
		}
		if !forceOpenRouterFieldString(&out.DataCollection, "deny") {
			return schemas.OpenRouterRoutingConfig{}, ErrOpenRouterPrivacyUnenforceable
		}
	}
	return out, nil
}

func openRouterProviderPinsBlank(provider *schemas.OpenRouterProviderRouting) bool {
	if provider == nil {
		return false
	}
	for _, values := range [][]string{provider.Order, provider.Only, provider.Ignore} {
		for _, value := range values {
			if strings.TrimSpace(value) == "" {
				return true
			}
		}
	}
	return false
}

func forceOpenRouterPrivacyProvider(
	provider *schemas.OpenRouterProviderRouting, highPrivacy, managedHop bool,
) error {
	if provider.AllowFallbacks.IsSet() && provider.AllowFallbacks.Value {
		return ErrOpenRouterPrivacyUnenforceable
	}
	if !forceOpenRouterFieldBool(&provider.AllowFallbacks, false) {
		return ErrOpenRouterPrivacyUnenforceable
	}
	if managedHop {
		if !openRouterPinsOneProvider(provider) || len(provider.Ignore) > 0 {
			return ErrOpenRouterPrivacyUnenforceable
		}
		return nil
	}
	if highPrivacy {
		onlyPinned := len(provider.Only) > 0
		orderPinned := len(provider.Order) > 0
		if onlyPinned == orderPinned && !openRouterPinsOneProvider(provider) {
			return ErrOpenRouterPrivacyUnenforceable
		}
	}
	return nil
}

// openRouterPinsOneProvider reports whether only and order are singletons naming one non-blank provider.
func openRouterPinsOneProvider(provider *schemas.OpenRouterProviderRouting) bool {
	return len(provider.Only) == 1 && len(provider.Order) == 1 &&
		strings.TrimSpace(provider.Only[0]) != "" && provider.Only[0] == provider.Order[0]
}

func forceOpenRouterFieldBool(field *schemas.Field[bool], value bool) bool {
	if !field.IsAbsent() && (!field.IsSet() || field.Value != value) {
		return false
	}
	*field = schemas.Set(value)
	return true
}

func forceOpenRouterFieldString(field *schemas.Field[string], value string) bool {
	if !field.IsAbsent() && (!field.IsSet() || field.Value != value) {
		return false
	}
	*field = schemas.Set(value)
	return true
}

func cloneOpenRouterRouting(routing *schemas.OpenRouterRoutingConfig) schemas.OpenRouterRoutingConfig {
	if routing == nil {
		return schemas.OpenRouterRoutingConfig{}
	}
	out := *routing
	if routing.Provider != nil {
		provider := *routing.Provider
		provider.Order = slices.Clone(routing.Provider.Order)
		provider.Only = slices.Clone(routing.Provider.Only)
		provider.Ignore = slices.Clone(routing.Provider.Ignore)
		provider.Quantizations = slices.Clone(routing.Provider.Quantizations)
		if routing.Provider.MaxPrice != nil {
			maxPrice := *routing.Provider.MaxPrice
			provider.MaxPrice = &maxPrice
		}
		out.Provider = &provider
	}
	return out
}
