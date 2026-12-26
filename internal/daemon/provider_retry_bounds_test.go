package daemon

import (
	"fmt"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type retryBoundCase struct {
	name  string
	toml  string
	check func(providerRetrySettings) bool
}

// TestProviderRetrySettingsUseSchemaBounds decodes each retry and timeout bound and checks the broker settings.
func TestProviderRetrySettingsUseSchemaBounds(t *testing.T) {
	for _, tc := range retryBoundCases() {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"+tc.toml), schemas.DefaultLimits())
			if err != nil {
				t.Fatalf("decode %q: %v", tc.toml, err)
			}
			if got := resolveProviderRetrySettings(cfg); !tc.check(got) {
				t.Fatalf("settings for %q = %+v", tc.toml, got)
			}
		})
	}
}

func retryBoundCases() []retryBoundCase {
	attempts := func(n int) retryBoundCase {
		return retryBoundCase{
			name: fmt.Sprintf("max_attempts_%d", n), toml: fmt.Sprintf("[ai_retry]\nmax_attempts = %d\n", n),
			check: func(s providerRetrySettings) bool { return s.maxAttempts == n },
		}
	}
	backoff := func(ms float64) retryBoundCase {
		return retryBoundCase{
			name: fmt.Sprintf("backoff_base_ms_%v", ms), toml: fmt.Sprintf("[ai_retry]\nbackoff_base_ms = %v\n", ms),
			check: func(s providerRetrySettings) bool { return s.policy.InitialDelayMs == ms },
		}
	}
	retryAfter := func(ms float64) retryBoundCase {
		return retryBoundCase{
			name:  fmt.Sprintf("retry_after_max_ms_%v", ms),
			toml:  fmt.Sprintf("[ai_retry]\nretry_after_max_ms = %v\n", ms),
			check: func(s providerRetrySettings) bool { return s.retryAfterCap == msDuration(ms) },
		}
	}
	perRequest := func(ms float64) retryBoundCase {
		return retryBoundCase{
			name: fmt.Sprintf("timeout_per_request_ms_%v", ms),
			toml: fmt.Sprintf("[ai_retry]\ntimeout_per_request_ms = %v\n[ai_timeout]\ndefault_ms = %v\n",
				ms, schemas.MaxAITimeoutMs),
			check: func(s providerRetrySettings) bool { return s.requestTimeout == msDuration(ms) },
		}
	}
	providerTimeout := func(ms float64) retryBoundCase {
		return retryBoundCase{
			name: fmt.Sprintf("ai_timeout_default_ms_%v", ms),
			toml: fmt.Sprintf("[ai_retry]\ntimeout_per_request_ms = %v\n[ai_timeout]\ndefault_ms = %v\n",
				schemas.MaxAIRetryTimeoutPerReqMs, ms),
			check: func(s providerRetrySettings) bool { return s.requestTimeout == msDuration(ms) },
		}
	}
	return []retryBoundCase{
		attempts(schemas.MinAIRetryMaxAttempts), attempts(schemas.MaxAIRetryMaxAttempts),
		backoff(schemas.MinAIRetryBackoffBaseMs), backoff(schemas.MaxAIRetryBackoffBaseMs),
		retryAfter(schemas.MinAIRetryAfterMaxMs), retryAfter(schemas.MaxAIRetryAfterMaxMs),
		perRequest(schemas.MinAIRetryTimeoutPerReqMs), perRequest(schemas.MaxAIRetryTimeoutPerReqMs),
		providerTimeout(schemas.MinAITimeoutMs), providerTimeout(schemas.MaxAITimeoutMs),
		{name: "defaults", toml: "", check: func(s providerRetrySettings) bool {
			return s.maxAttempts == schemas.DefaultAIRetryMaxAttempts &&
				s.policy.InitialDelayMs == schemas.DefaultAIRetryBackoffBaseMs &&
				s.retryAfterCap == msDuration(schemas.DefaultAIRetryAfterMaxMs) &&
				s.requestTimeout == msDuration(min(schemas.DefaultAIRetryTimeoutPerReqMs, schemas.DefaultAITimeoutMs))
		}},
	}
}

func msDuration(ms float64) time.Duration {
	return time.Duration(int64(ms)) * time.Millisecond
}

// resolveProviderRetrySettings adds the send limit of a route without its own limit, as the broker does.
func resolveProviderRetrySettings(cfg schemas.Config) providerRetrySettings {
	settings := resolveProviderRetrySettingsFor(cfg, leaf.ProviderOpenAIChat)
	settings.requestTimeout = resolveProviderRequestTimeoutFor(cfg, l0.RouteTarget{}, leaf.ProviderOpenAIChat)
	return settings
}
