package egress

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/schemas"
)

func internalTestOpenRouterRoute(t *testing.T) l0.CompatibleRoute {
	t.Helper()
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot=\".\"\n[ai]\nprovider=\"openrouter\"\n"+
		"[ai_openrouter]\napi_key_env=\"MY_OPENROUTER_KEY\"\nsite_name=\"Exaix Test\"\n"+
		"site_url=\"https://example.test\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	route, err := l0.ResolveOpenRouterRoute(cfg, l0.ProviderSelection{Provider: leaf.ProviderOpenRouter})
	if err != nil {
		t.Fatal(err)
	}
	return route
}

//nolint:gocognit // The test checks each altered route field and repeated zero-send refusal.
func TestOpenRouterPermitValidatorRejectsAlteredRoute(t *testing.T) {
	route := internalTestOpenRouterRoute(t)
	cases := map[string]struct {
		mutate        func(*l0.CompatibleRoute)
		credentialRef string
		want          leaf.ProviderReason
	}{
		"another public origin": {
			mutate: func(r *l0.CompatibleRoute) {
				r.Origin = "https://api.openai.com"
				r.Endpoint = r.Origin + l0.OpenRouterChatPath
			},
			want: leaf.ProviderAddressNotAllowed,
		},
		"another public origin with pinned path": {
			mutate: func(r *l0.CompatibleRoute) {
				r.Origin = "https://api.openai.com"
				r.Endpoint = r.Origin + l0.OpenRouterChatPath
			},
			want: leaf.ProviderAddressNotAllowed,
		},
		"altered path": {
			mutate: func(r *l0.CompatibleRoute) {
				r.Endpoint = l0.OpenRouterOrigin + "/api/v1/other"
			},
			want: leaf.ProviderProfileMismatch,
		},
		"wrong key env": {
			credentialRef: "DEEPSEEK_API_KEY",
			want:          leaf.ProviderProfileMismatch,
		},
		"changed site header": {
			mutate: func(r *l0.CompatibleRoute) {
				r.OpenRouterSiteName = "Exaix\r\nX-Evil: 1"
			},
			want: leaf.ProviderProfileMismatch,
		},
		"altered profile": {
			mutate: func(r *l0.CompatibleRoute) {
				r.Profile = schemas.CompatibleProfileOpenAI
			},
			want: leaf.ProviderProfileMismatch,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			got := route
			if tc.mutate != nil {
				tc.mutate(&got)
			}
			parsed, parseErr := leaf.ParseCanonicalEgressOrigin(got.Origin)
			if parseErr != nil {
				t.Fatalf("ParseCanonicalEgressOrigin(%q): %v", got.Origin, parseErr)
			}
			credentialRef := got.KeyEnv
			if tc.credentialRef != "" {
				credentialRef = tc.credentialRef
			}
			for range 2 {
				refusal := validatePermitRoute(got, parsed, credentialRef)
				if refusal == nil || refusal.Reason != tc.want || refusal.WriteMayHaveBegun {
					t.Fatalf("validatePermitRoute = %+v, want reason %s before write", refusal, tc.want)
				}
			}
		})
	}
	network := &testNetworkProbe{}
	sender, err := NewSender(SenderOptions{
		Credentials: credential.NewResolver(),
		Resolver: testResolverFunc(func(context.Context, string, string) ([]netip.Addr, error) {
			network.lookups++
			return nil, errors.New("unexpected resolver call")
		}),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			network.dials++
			return nil, errors.New("unexpected dial call")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		_, sendErr := sender.Send(t.Context(), broker.EgressPermit{}, time.Minute)
		var refusal *daemon.ProviderSendError
		if !errors.As(sendErr, &refusal) || refusal.Reason != leaf.ProviderScopeDenied {
			t.Fatalf("zero permit send = %v, want scope_denied", sendErr)
		}
	}
	if network.lookups != 0 || network.dials != 0 {
		t.Fatalf("refusal reached the network: lookups=%d dials=%d", network.lookups, network.dials)
	}
}

type testNetworkProbe struct {
	lookups int
	dials   int
}

type testResolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f testResolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}
