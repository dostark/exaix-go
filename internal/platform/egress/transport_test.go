package egress_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testFixtureSecret = "sk-synthetic-compat-secret-998877"
	testSetupLimit    = time.Minute // No test server reaches this connection-setup limit.
)

func newPermitForServer(t *testing.T, serverURL string, maxRespBytes int) broker.EgressPermit {
	t.Helper()
	override := &schemas.CompatibleChatOverride{
		Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
		Endpoint:              schemas.Set(serverURL + "/v1/chat/completions"),
		AllowInsecureLoopback: schemas.Set(true),
	}
	if maxRespBytes > 0 {
		override.MaxResponseBytes = schemas.Set(maxRespBytes)
	}
	route, err := l0.ResolveCompatibleRoute(&schemas.AiConfig{
		Provider:   string(leaf.ProviderOpenAIChat),
		Compatible: override,
	})
	if err != nil {
		t.Fatalf("ResolveCompatibleRoute(%s): %v", serverURL, err)
	}
	req, err := l0.BuildCompatibleChatRequest(route, "ping local fixture")
	if err != nil {
		t.Fatalf("BuildCompatibleChatRequest: %v", err)
	}
	hostPort := strings.TrimPrefix(route.Origin, "http://")
	permit, decision := broker.AuthorizeEgress(
		schemas.SecurityEgressConfig{
			MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
			Destinations: []schemas.EgressDestination{{
				ID:                "local-fixture",
				Origin:            route.Origin,
				Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
				MaxClassification: leaf.DataClassificationInternal,
			}},
		},
		[]string{hostPort},
		broker.EgressRequest{
			AttemptID:        "attempt-egress",
			TraceID:          "trace-egress",
			ConfigGeneration: "gen-egress",
			Route:            route,
			Purpose:          leaf.EgressPurposeGeneration,
			Classification:   leaf.DataClassificationInternal,
			Ordinal:          1,
			Body:             req.Body,
			BodySHA256:       req.SHA256,
		},
	)
	if !decision.Allowed || !permit.Valid() {
		t.Fatalf("AuthorizeEgress failed: %+v", decision)
	}
	return permit
}

func newTestSender(t *testing.T, logs *bytes.Buffer) *egress.Sender {
	t.Helper()
	t.Setenv(credential.EnvCompatTestAPIKey, testFixtureSecret)
	boot := platform.SnapshotBootEnvironment(credential.EnvCompatTestAPIKey)
	t.Setenv(credential.EnvCompatTestAPIKey, "mutated-after-boot-snapshot")

	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewResolver(credential.NewEnvSource(boot)),
		Logger:      logger,
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	return sender
}

func assertSendReason(t *testing.T, err error, want leaf.ProviderReason) *daemon.ProviderSendError {
	t.Helper()
	var sendErr *daemon.ProviderSendError
	if !errors.As(err, &sendErr) {
		t.Fatalf("error = %v (%T), want *daemon.ProviderSendError(%s)", err, err, want)
	}
	if sendErr.Reason != want {
		t.Fatalf("send error reason = %q, want %q", sendErr.Reason, want)
	}
	return sendErr
}

const (
	openRouterTestSecret  = "sk-synthetic-openrouter-secret-556677"
	openRouterTestHost    = "openrouter.ai"
	openRouterTestKeyEnv  = "MY_OPENROUTER_KEY"
	openRouterTestSite    = "Exaix Test"
	openRouterTestSiteURL = "https://example.test"
)

func openRouterTestConfig(t *testing.T) (l0.CompatibleRoute, l0.CompatibleChatRequest) {
	t.Helper()
	raw := fmt.Sprintf("[system]\nroot=\".\"\n[ai]\nprovider=\"openrouter\"\n"+
		"[ai_openrouter]\napi_key_env=%q\nsite_name=%q\nsite_url=%q\n",
		openRouterTestKeyEnv, openRouterTestSite, openRouterTestSiteURL)
	cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	route, err := l0.ResolveOpenRouterRoute(cfg, l0.ProviderSelection{Provider: leaf.ProviderOpenRouter})
	if err != nil {
		t.Fatal(err)
	}
	openRouterCfg, err := schemas.OpenRouterConfigFrom(cfg)
	if err != nil {
		t.Fatal(err)
	}
	req, err := l0.EncodeOpenRouterRequest(l0.OpenRouterRequest{
		Model: route.Model, Prompt: "ping openrouter", MaxTokens: 10, TraceID: "trace-openrouter",
		Config: openRouterCfg, Classification: leaf.DataClassificationInternal,
	})
	if err != nil {
		t.Fatal(err)
	}
	return route, req
}

func newOpenRouterPermit(t *testing.T, route l0.CompatibleRoute, body l0.CompatibleChatRequest) broker.EgressPermit {
	t.Helper()
	permit, decision := broker.AuthorizeEgress(
		schemas.SecurityEgressConfig{
			MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
			Destinations: []schemas.EgressDestination{{
				ID: "openrouter", Origin: l0.OpenRouterOrigin,
				Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
				MaxClassification: leaf.DataClassificationInternal,
			}},
		},
		[]string{openRouterTestHost},
		broker.EgressRequest{
			AttemptID: "attempt-openrouter", TraceID: "trace-openrouter",
			ConfigGeneration: "gen-openrouter", Route: route,
			Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
			Ordinal: 1, Body: body.Body, BodySHA256: body.SHA256,
		},
	)
	if !decision.Allowed || !permit.Valid() {
		t.Fatalf("openrouter permit setup refused: %+v", decision)
	}
	return permit
}

type unavailableOpenRouterSource struct{}

func (unavailableOpenRouterSource) Lookup(
	context.Context, string,
) (credential.LookupResult, error) {
	return credential.LookupResult{Source: credential.SourceKeychain}, credential.ErrUnavailable
}

func newOpenRouterCountingSender(
	t *testing.T, network *testPublicNetwork, credentials credential.Source, logs *bytes.Buffer,
) *egress.Sender {
	t.Helper()
	opts := egress.SenderOptions{
		Credentials: credentials,
		Logger:      slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		LookupNetIP: testResolver(func(context.Context, string, string) ([]netip.Addr, error) {
			network.lookups++
			return nil, errors.New("network lookup after credential refusal")
		}),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			network.dials++
			return nil, errors.New("network dial after credential refusal")
		},
	}
	sender, err := egress.NewSender(opts)
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	return sender
}

//nolint:gocognit // The test checks origin, path, key env and site header refusals with zero requests.
func TestOpenRouterTransportRejectsOtherOriginAndPath(t *testing.T) {
	route, req := openRouterTestConfig(t)
	cfg := schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "openrouter", Origin: l0.OpenRouterOrigin,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}},
	}
	cases := map[string]func(*l0.CompatibleRoute){
		"another public origin": func(r *l0.CompatibleRoute) {
			r.Origin = "https://api.openai.com"
			r.Endpoint = r.Origin + l0.OpenRouterChatPath
		},
		"altered path": func(r *l0.CompatibleRoute) {
			r.Endpoint = l0.OpenRouterOrigin + "/api/v1/other"
		},
		"wrong key env": func(r *l0.CompatibleRoute) { r.KeyEnv = "lowercase_key" },
		"changed site header": func(r *l0.CompatibleRoute) {
			r.OpenRouterSiteName = "Exaix\r\nX-Evil: 1"
		},
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := route
			mutate(&bad)
			network := &testPublicNetwork{answers: publicAnswers()}
			var logs bytes.Buffer
			sender := newOpenRouterCountingSender(t, network, credential.NewResolver(), &logs)
			for range 2 {
				permit, decision := broker.AuthorizeEgress(
					cfg, []string{openRouterTestHost}, broker.EgressRequest{
						AttemptID: "attempt-openrouter", TraceID: "trace-openrouter",
						ConfigGeneration: "gen-openrouter", Route: bad,
						Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
						Ordinal: 1, Body: req.Body, BodySHA256: req.SHA256,
					},
				)
				if decision.Allowed || permit.Valid() || decision.Reason != leaf.ProviderProfileMismatch {
					t.Fatalf("invalid transport route = %+v, permit valid=%t", decision, permit.Valid())
				}
				if evaluated := broker.EvaluateEgress(cfg, []string{openRouterTestHost}, broker.EgressRequest{
					AttemptID: "attempt-openrouter", TraceID: "trace-openrouter",
					ConfigGeneration: "gen-openrouter", Route: bad,
					Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
					Ordinal: 1, Body: req.Body, BodySHA256: req.SHA256,
				}); evaluated != decision {
					t.Fatalf("EvaluateEgress = %+v, want %+v", evaluated, decision)
				}
				_, err := sender.Send(t.Context(), permit, testSetupLimit)
				sendErr := assertSendReason(t, err, leaf.ProviderScopeDenied)
				if sendErr.WriteMayHaveBegun {
					t.Fatal("refused invalid route reached a write")
				}
			}
			if network.lookups != 0 || network.dials != 0 {
				t.Fatalf("refusal reached network: lookups=%d dials=%d", network.lookups, network.dials)
			}
		})
	}
}

func TestOpenRouterMissingKeyRefused(t *testing.T) {
	const apiKeyEnv = openRouterTestKeyEnv
	route, req := openRouterTestConfig(t)
	cases := map[string]struct {
		boot        func(*testing.T) platform.BootEnvironment
		credentials func(platform.BootEnvironment) credential.Source
		want        leaf.ProviderReason
		secret      string
	}{
		"missing configured api_key_env": {
			boot: func(t *testing.T) platform.BootEnvironment {
				t.Helper()
				t.Setenv(apiKeyEnv, "")
				return platform.SnapshotBootEnvironment(apiKeyEnv)
			},
			credentials: func(boot platform.BootEnvironment) credential.Source {
				return credential.NewProfileResolver(credential.NewEnvSource(boot, apiKeyEnv), nil, apiKeyEnv)
			},
			want: leaf.ProviderCredentialMissing,
		},
		"unavailable keychain": {
			boot: func(t *testing.T) platform.BootEnvironment {
				t.Helper()
				t.Setenv(apiKeyEnv, "")
				return platform.SnapshotBootEnvironment(apiKeyEnv)
			},
			credentials: func(boot platform.BootEnvironment) credential.Source {
				return credential.NewProfileResolver(
					credential.NewEnvSource(boot, apiKeyEnv), unavailableOpenRouterSource{}, apiKeyEnv,
				)
			},
			want: leaf.ProviderCredentialUnavailable,
		},
		"key set after boot": {
			boot: func(t *testing.T) platform.BootEnvironment {
				t.Helper()
				t.Setenv(apiKeyEnv, "")
				boot := platform.SnapshotBootEnvironment(apiKeyEnv)
				t.Setenv(apiKeyEnv, openRouterTestSecret)
				return boot
			},
			credentials: func(boot platform.BootEnvironment) credential.Source {
				return credential.NewProfileResolver(credential.NewEnvSource(boot, apiKeyEnv), nil, apiKeyEnv)
			},
			want:   leaf.ProviderCredentialMissing,
			secret: openRouterTestSecret,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			boot := tc.boot(t)
			network := &testPublicNetwork{answers: publicAnswers()}
			var logs bytes.Buffer
			sender := newOpenRouterCountingSender(t, network, tc.credentials(boot), &logs)
			permit := newOpenRouterPermit(t, route, req)
			_, err := sender.Send(t.Context(), permit, testSetupLimit)
			sendErr := assertSendReason(t, err, tc.want)
			if sendErr.WriteMayHaveBegun || network.lookups != 0 || network.dials != 0 {
				t.Fatalf("missing key reached the network: write=%v lookups=%d dials=%d",
					sendErr.WriteMayHaveBegun, network.lookups, network.dials)
			}
			if strings.Contains(logs.String(), openRouterTestSecret) ||
				(tc.secret != "" && strings.Contains(logs.String(), tc.secret)) {
				t.Fatalf("credential value leaked into logs: %s", logs.String())
			}
		})
	}
}

//nolint:gocognit,gocyclo // The headers test verifies the full request, reply, header set and log hygiene.
func TestOpenRouterHeadersSent(t *testing.T) {
	const apiKeyEnv = openRouterTestKeyEnv
	const siteName = openRouterTestSite
	const siteURL = openRouterTestSiteURL
	const reply = `{"model":"openai/gpt-4o-mini","choices":[{"message":{"role":"assistant",` +
		`"content":"openrouter reply"},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,` +
		`"completion_tokens":3,"total_tokens":8,"cost":0.00001}}`
	route, req := openRouterTestConfig(t)
	t.Setenv(credential.EnvOpenAIAPIKey, "decoy-openai-key")
	t.Setenv(credential.EnvDeepSeekAPIKey, "decoy-deepseek-key")
	t.Setenv(apiKeyEnv, openRouterTestSecret)
	boot := platform.SnapshotBootEnvironment(
		credential.EnvOpenAIAPIKey, credential.EnvDeepSeekAPIKey, apiKeyEnv,
	)
	t.Setenv(apiKeyEnv, "mutated-after-boot")

	type observedRequest struct {
		header http.Header
		path   string
		host   string
		body   string
	}
	observed := make(chan observedRequest, 1)
	srv, roots := startPublicTLS(t, openRouterTestHost, http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10))
			observed <- observedRequest{header: r.Header.Clone(), path: r.URL.Path, host: r.Host, body: string(body)}
			_, _ = io.WriteString(w, reply)
		},
	))
	network := &testPublicNetwork{answers: publicAnswers()}
	var logs bytes.Buffer
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(credential.NewEnvSource(boot, apiKeyEnv), nil, apiKeyEnv),
		Logger:      slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		RootCAs:     roots,
		LookupNetIP: testResolver(func(_ context.Context, lookupNetwork, host string) ([]netip.Addr, error) {
			network.lookups++
			if lookupNetwork != "ip" || host != openRouterTestHost {
				return nil, fmt.Errorf("unexpected lookup %s %s", lookupNetwork, host)
			}
			return publicAnswers(), nil
		}),
		DialContext: func(ctx context.Context, dialNetwork, addr string) (net.Conn, error) {
			network.dials++
			if dialNetwork != "tcp" || addr != "8.8.8.8:443" {
				return nil, fmt.Errorf("unexpected dial %s %s", dialNetwork, addr)
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, dialNetwork, srv.Listener.Addr().String())
		},
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	permit := newOpenRouterPermit(t, route, req)
	res, err := sender.Send(t.Context(), permit, testSetupLimit)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if res.StatusCode != http.StatusOK || res.Result.Content != "openrouter reply" || res.ReportedCost == nil {
		t.Fatalf("result = %+v", res)
	}
	got := <-observed
	if got.path != l0.OpenRouterChatPath || got.host != openRouterTestHost || got.body != string(req.Body) {
		t.Fatalf("request path=%q host=%q body=%q", got.path, got.host, got.body)
	}
	wantHeaders := map[string]string{
		"Authorization":   "Bearer " + openRouterTestSecret,
		"HTTP-Referer":    siteURL,
		"X-Title":         siteName,
		"Content-Type":    "application/json",
		"Accept":          "application/json",
		"Accept-Encoding": "identity",
	}
	for name, want := range wantHeaders {
		if got.header.Get(name) != want {
			t.Fatalf("%s = %q, want %q; headers=%v", name, got.header.Get(name), want, got.header)
		}
	}
	if got.header.Get("User-Agent") != "" {
		t.Fatalf("unexpected User-Agent header = %q", got.header.Get("User-Agent"))
	}
	if strings.Contains(logs.String(), openRouterTestSecret) ||
		strings.Contains(logs.String(), "decoy-openai-key") ||
		strings.Contains(logs.String(), "decoy-deepseek-key") {
		t.Fatalf("secret leaked into logs: %s", logs.String())
	}
}

func TestOpenRouterCredentialNameMismatchRefused(t *testing.T) {
	const apiKeyEnv = openRouterTestKeyEnv
	const otherSecret = "sk-synthetic-other-provider-secret-7788"
	route, req := openRouterTestConfig(t)
	t.Setenv(apiKeyEnv, "")
	t.Setenv(credential.EnvOpenAIAPIKey, otherSecret)
	boot := platform.SnapshotBootEnvironment(credential.EnvOpenAIAPIKey, apiKeyEnv)
	network := &testPublicNetwork{answers: publicAnswers()}
	var logs bytes.Buffer
	credentials := credential.NewProfileResolver(credential.NewEnvSource(boot, apiKeyEnv), nil, apiKeyEnv)
	sender := newOpenRouterCountingSender(t, network, credentials, &logs)
	permit := newOpenRouterPermit(t, route, req)
	_, err := sender.Send(t.Context(), permit, testSetupLimit)
	sendErr := assertSendReason(t, err, leaf.ProviderCredentialMissing)
	if sendErr.WriteMayHaveBegun || network.lookups != 0 || network.dials != 0 {
		t.Fatalf("credential mismatch reached the network: write=%v lookups=%d dials=%d",
			sendErr.WriteMayHaveBegun, network.lookups, network.dials)
	}
	if strings.Contains(logs.String(), otherSecret) {
		t.Fatalf("other provider secret leaked into logs: %s", logs.String())
	}
}

func validJSONReply(content string) string {
	return fmt.Sprintf(
		`{"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant","content":%q},`+
			`"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":3,"total_tokens":8}}`,
		content,
	)
}

func TestLocalTransportWithholdsUnauthorizedSend(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	sender := newTestSender(t, &logs)

	_, err := sender.Send(t.Context(), broker.EgressPermit{}, testSetupLimit)
	sendErr := assertSendReason(t, err, leaf.ProviderScopeDenied)
	if sendErr.WriteMayHaveBegun || hits.Load() != 0 {
		t.Fatalf("zero permit write=%v hits=%d", sendErr.WriteMayHaveBegun, hits.Load())
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = sender.Send(canceledCtx, newPermitForServer(t, srv.URL, 0), testSetupLimit)
	sendErr = assertSendReason(t, err, leaf.ProviderCancelled)
	if sendErr.WriteMayHaveBegun || hits.Load() != 0 {
		t.Fatalf("canceled permit write=%v hits=%d", sendErr.WriteMayHaveBegun, hits.Load())
	}

	remoteRoute := l0.CompatibleRoute{
		Kind:             l0.RouteKindCompatibleChat,
		Profile:          schemas.CompatibleProfileOpenAI,
		ProviderID:       "openai-chat-gpt-5",
		Model:            "gpt-5",
		Endpoint:         "https://api.openai.com/v1/chat/completions",
		Origin:           "https://api.openai.com",
		KeyEnv:           credential.EnvOpenAIAPIKey,
		MaxResponseBytes: 4096,
	}
	remotePermit, decision := broker.AuthorizeEgress(
		schemas.SecurityEgressConfig{
			MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
			Destinations: []schemas.EgressDestination{{
				ID:                "openai",
				Origin:            "https://api.openai.com",
				Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
				MaxClassification: leaf.DataClassificationInternal,
			}},
		},
		[]string{"api.openai.com"},
		broker.EgressRequest{
			AttemptID: "a-1", TraceID: "t-1", ConfigGeneration: "g-1",
			Route: remoteRoute, Purpose: leaf.EgressPurposeGeneration,
			Classification: leaf.DataClassificationInternal, Ordinal: 1,
			Body: []byte(`{"model":"gpt-5"}`),
		},
	)
	if !decision.Allowed {
		t.Fatalf("AuthorizeEgress remote setup: %+v", decision)
	}
	_, err = sender.Send(t.Context(), remotePermit, testSetupLimit)
	sendErr = assertSendReason(t, err, leaf.ProviderProfileMismatch)
	if sendErr.WriteMayHaveBegun || hits.Load() != 0 {
		t.Fatalf("unpinned public model write=%v hits=%d", sendErr.WriteMayHaveBegun, hits.Load())
	}
}

func TestTransportRefusesRedirects(t *testing.T) {
	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)

	var firstHits atomic.Int32
	first := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHits.Add(1)
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusFound)
	}))
	t.Cleanup(first.Close)

	var logs bytes.Buffer
	sender := newTestSender(t, &logs)
	permit := newPermitForServer(t, first.URL, 0)

	_, err := sender.Send(t.Context(), permit, testSetupLimit)
	sendErr := assertSendReason(t, err, leaf.ProviderRedirectRefused)
	if !sendErr.WriteMayHaveBegun {
		t.Error("expected WriteMayHaveBegun = true after redirect response")
	}
	copyOfPermit := permit
	_, err = sender.Send(t.Context(), copyOfPermit, testSetupLimit)
	sendErr = assertSendReason(t, err, leaf.ProviderScopeDenied)
	if sendErr.WriteMayHaveBegun {
		t.Error("reused permit reached the write path")
	}
	if firstHits.Load() != 1 || targetHits.Load() != 0 {
		t.Fatalf("firstHits = %d, targetHits = %d, want 1 and 0", firstHits.Load(), targetHits.Load())
	}
}

func TestTransportRecordsNoSecret(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(validJSONReply("clean reply")))
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	sender := newTestSender(t, &logs)
	permit := newPermitForServer(t, srv.URL, 0)

	res, err := sender.Send(t.Context(), permit, testSetupLimit)
	if err != nil {
		t.Fatalf("Send: %v", err)
	}
	if seenAuth != "Bearer "+testFixtureSecret {
		t.Fatalf("Authorization header = %q, want boot snapshot secret", seenAuth)
	}
	if res.StatusCode != http.StatusOK || res.Result.Content != "clean reply" {
		t.Fatalf("unexpected result: %+v", res)
	}
	if strings.Contains(logs.String(), testFixtureSecret) {
		t.Fatalf("secret leaked in logs: %s", logs.String())
	}
	if !strings.Contains(logs.String(), `"msg":"credential.lookup"`) ||
		!strings.Contains(logs.String(), `"msg":"egress.request"`) {
		t.Fatalf("expected lookup and request records in %s", logs.String())
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte("upstream echoed " + testFixtureSecret))
	}))
	t.Cleanup(errSrv.Close)

	errPermit := newPermitForServer(t, errSrv.URL, 0)
	errRes, err := sender.Send(t.Context(), errPermit, testSetupLimit)
	if err != nil {
		t.Fatalf("HTTP 401 should return numeric status result, got err %v", err)
	}
	if errRes.StatusCode != http.StatusUnauthorized {
		t.Fatalf("StatusCode = %d, want 401", errRes.StatusCode)
	}
	if strings.Contains(logs.String(), testFixtureSecret) {
		t.Fatalf("secret from non-2xx body leaked in logs: %s", logs.String())
	}
}

func TestTransportLimitsResponseBody(t *testing.T) {
	body := validJSONReply(strings.Repeat("a", 400))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	sender := newTestSender(t, &logs)
	permit := newPermitForServer(t, srv.URL, 128)

	_, err := sender.Send(t.Context(), permit, testSetupLimit)
	_ = assertSendReason(t, err, leaf.ProviderResponseTooLarge)
}

func TestTransportRejectsReflectedSecret(t *testing.T) {
	escapedSecret := `\u0073` + testFixtureSecret[1:]
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "raw response metadata contains secret bytes",
			raw: fmt.Sprintf(
				`{"id":%q,"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant","content":"safe"},`+
					`"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
				testFixtureSecret,
			),
		},
		{
			name: "decoded content contains json-escaped secret",
			raw: `{"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant","content":"prefix ` +
				escapedSecret + ` suffix"},"finish_reason":"stop"}],` +
				`"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		},
		{
			name: "decoded model contains json-escaped secret",
			raw: `{"model":"` + escapedSecret + `","choices":[{"message":{"role":"assistant","content":"safe"},` +
				`"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.raw))
			}))
			t.Cleanup(srv.Close)

			var logs bytes.Buffer
			sender := newTestSender(t, &logs)
			permit := newPermitForServer(t, srv.URL, 0)

			res, err := sender.Send(t.Context(), permit, testSetupLimit)
			_ = assertSendReason(t, err, leaf.ProviderResponseInvalid)
			if res.Result.Content != "" || res.Result.Model != "" {
				t.Fatalf("reflected secret was not withheld: %+v", res)
			}
			if strings.Contains(logs.String(), testFixtureSecret) {
				t.Fatalf("secret leaked in logs: %s", logs.String())
			}
		})
	}
}

func TestTransportSendStagesAndRetryAfter(t *testing.T) {
	t.Run("transient dial failure reports pre-send dial stage", testTransportPreSendDialStage)
	t.Run("broken round trip reports post-write unknown outcome", testTransportBrokenRoundTripStage)
	t.Run("retry-after header parses nonnegative delta seconds", testTransportParsesRetryAfter)
}

func testTransportPreSendDialStage(t *testing.T) {
	t.Helper()
	t.Setenv(credential.EnvCompatTestAPIKey, testFixtureSecret)
	boot := platform.SnapshotBootEnvironment(credential.EnvCompatTestAPIKey)
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewResolver(credential.NewEnvSource(boot)),
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return nil, errors.New("connection refused")
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	permit := newPermitForServer(t, "http://127.0.0.1:43211", 0)
	_, err = sender.Send(t.Context(), permit, testSetupLimit)
	sendErr := assertSendReason(t, err, leaf.ProviderErrorReason)
	if sendErr.WriteMayHaveBegun || sendErr.Stage != daemon.ProviderSendStageDial {
		t.Fatalf(
			"dial failure stage=%q write=%v, want pre_send_dial and false",
			sendErr.Stage, sendErr.WriteMayHaveBegun,
		)
	}
}

func testTransportBrokenRoundTripStage(t *testing.T) {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			_ = conn.Close()
		}
	}()
	var logs bytes.Buffer
	sender := newTestSender(t, &logs)
	permit := newPermitForServer(t, "http://"+ln.Addr().String(), 0)
	_, err = sender.Send(t.Context(), permit, testSetupLimit)
	sendErr := assertSendReason(t, err, leaf.ProviderOutcomeUnknown)
	if !sendErr.WriteMayHaveBegun || sendErr.Stage != daemon.ProviderSendStagePostWrite {
		t.Fatalf("round trip failure stage=%q write=%v", sendErr.Stage, sendErr.WriteMayHaveBegun)
	}
}

func testTransportParsesRetryAfter(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		header string
		want   time.Duration
	}{
		{header: "5", want: 5 * time.Second},
		{header: "0", want: 0},
		{header: "-4", want: 0},
		{header: "Wed, 21 Oct 2026 07:28:00 GMT", want: 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Retry-After", tc.header)
			w.WriteHeader(http.StatusTooManyRequests)
		}))
		var logs bytes.Buffer
		sender := newTestSender(t, &logs)
		res, err := sender.Send(t.Context(), newPermitForServer(t, srv.URL, 0), testSetupLimit)
		srv.Close()
		if err != nil {
			t.Fatalf("Retry-After %q returned error: %v", tc.header, err)
		}
		if res.StatusCode != http.StatusTooManyRequests || res.RetryAfter != tc.want ||
			res.Stage != daemon.ProviderSendStagePostWrite {
			t.Fatalf("Retry-After %q = %+v, want %v", tc.header, res, tc.want)
		}
	}
}

func newOpenRouterTLSSender(
	t *testing.T, handler http.Handler, logs *bytes.Buffer,
) *egress.Sender {
	t.Helper()
	t.Setenv(openRouterTestKeyEnv, openRouterTestSecret)
	boot := platform.SnapshotBootEnvironment(openRouterTestKeyEnv)
	t.Setenv(openRouterTestKeyEnv, "mutated-after-boot")
	srv, roots := startPublicTLS(t, openRouterTestHost, handler)
	return openRouterTLSSenderWithServer(t, boot, srv, roots, logs)
}

func openRouterTLSSenderWithServer(
	t *testing.T, boot platform.BootEnvironment, srv *httptest.Server, roots *x509.CertPool, logs *bytes.Buffer,
) *egress.Sender {
	t.Helper()
	sender, err := egress.NewSender(egress.SenderOptions{
		Credentials: credential.NewProfileResolver(
			credential.NewEnvSource(boot, openRouterTestKeyEnv), nil, openRouterTestKeyEnv,
		),
		Logger:  slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		RootCAs: roots,
		LookupNetIP: testResolver(func(_ context.Context, network, host string) ([]netip.Addr, error) {
			if network != "ip" || host != openRouterTestHost {
				return nil, fmt.Errorf("unexpected lookup %s %s", network, host)
			}
			return publicAnswers(), nil
		}),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != "8.8.8.8:443" {
				return nil, fmt.Errorf("unexpected dial %s %s", network, addr)
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, srv.Listener.Addr().String())
		},
	})
	if err != nil {
		t.Fatalf("NewSender: %v", err)
	}
	return sender
}

func openRouterTestRouteAndConfig(t *testing.T) (l0.CompatibleRoute, l0.CompatibleChatRequest) {
	t.Helper()
	route, req := openRouterTestConfig(t)
	return route, req
}

//nolint:gocognit,gocyclo // The screening matrix drives every hostile body and error path together.
func TestOpenRouterResponseScreening(t *testing.T) {
	route, plainReq := openRouterTestRouteAndConfig(t)
	secret := openRouterTestSecret
	escapedSecret := "\\u0073" + secret[1:]
	successBody := `{"model":"openai/gpt-4o-mini","choices":[{"message":{"role":"assistant",` +
		`"content":"hello"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,` +
		`"completion_tokens":1,"total_tokens":2}}`
	refusalBody := `{"model":"openai/gpt-4o-mini","choices":[{"message":{"role":"assistant",` +
		`"content":null},"finish_reason":"content_filter","native_finish_reason":"refusal"}]}`
	longModel := "openai/gpt-4o-mini" + strings.Repeat("A", l0.OpenRouterModelIDMaxChars+50)
	cleanedModelBody := `{"model":"` + longModel + `","choices":[{"message":{"role":"assistant",` +
		`"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`
	secretBody := `{"model":"openai/gpt-4o-mini","choices":[{"message":{"role":"assistant",` +
		`"content":"` + escapedSecret + `"},"finish_reason":"stop"}]}`
	errorIn200 := `{"error":{"code":402,"message":"Credits exhausted","metadata":{"limit_source":"account"}},` +
		`"choices":[{"message":{"content":"should not pass"},"finish_reason":"stop"}]}`
	invalidUTF8Body := []byte("{\"model\":\"openai/gpt-4o-mini\",\"choices\":[{\"message\":{\"content\":\"\xff\"}," +
		"\"finish_reason\":\"stop\"}]}")
	cases := []struct {
		name            string
		body            []byte
		wantErr         leaf.ProviderReason
		wantContent     string
		wantModel       string
		wantFinish      string
		checkCleanModel bool
	}{
		{
			name: "valid text", body: []byte(successBody), wantContent: "hello",
			wantModel: "openai/gpt-4o-mini", wantFinish: "stop",
		},
		{name: "invalid utf8", body: invalidUTF8Body, wantErr: leaf.ProviderResponseInvalid},
		{name: "control text", body: []byte(`{"model":"openai/gpt-4o-mini","choices":[` +
			`{"message":{"content":"bad\u0001"},"finish_reason":"stop"}]}`), wantErr: leaf.ProviderResponseInvalid},
		{name: "bidi text", body: []byte(`{"model":"openai/gpt-4o-mini","choices":[` +
			`{"message":{"content":"bad\u202e"},"finish_reason":"stop"}]}`), wantErr: leaf.ProviderResponseInvalid},
		{
			name: "oversized model mismatch rejected", body: []byte(cleanedModelBody),
			wantErr: leaf.ProviderResponseInvalid,
		},
		{name: "model mismatch", body: []byte(`{"model":"other/model","choices":[` +
			`{"message":{"content":"hi"},"finish_reason":"stop"}]}`), wantErr: leaf.ProviderResponseInvalid},
		{
			name: "stream shaped body", body: []byte("data: {\"model\":\"openai/gpt-4o-mini\"}\n\n"),
			wantErr: leaf.ProviderResponseInvalid,
		},
		{
			name: "reflected secret nested key", body: []byte(secretBody),
			wantErr: leaf.ProviderResponseInvalid,
		},
		{name: "error in 200", body: []byte(errorIn200), wantErr: leaf.ProviderResponseInvalid},
		{
			name: "native refusal", body: []byte(refusalBody), wantFinish: "refusal",
			wantModel: "openai/gpt-4o-mini",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var logs bytes.Buffer
			sender := newOpenRouterTLSSender(t, http.HandlerFunc(
				func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write(tc.body)
				},
			), &logs)
			permit := newOpenRouterPermit(t, route, plainReq)
			result, err := sender.Send(t.Context(), permit, testSetupLimit)
			if tc.wantErr != "" {
				sendErr := assertSendReason(t, err, tc.wantErr)
				if !sendErr.WriteMayHaveBegun {
					t.Fatal("response refusal did not record a post-write stage")
				}
				if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), openRouterTestSecret) {
					t.Fatalf("secret leaked into logs: %s", logs.String())
				}
				return
			}
			if err != nil {
				t.Fatalf("Send: %v", err)
			}
			if result.StatusCode != http.StatusOK || result.Result.Content != tc.wantContent ||
				result.Result.FinishReason != tc.wantFinish {
				t.Fatalf("result = %+v", result)
			}
			if tc.checkCleanModel {
				if len(result.Result.Model) > l0.OpenRouterModelIDMaxChars ||
					result.Result.Model == "" {
					t.Fatalf("cleaned model = %q", result.Result.Model)
				}
			} else if result.Result.Model != tc.wantModel {
				t.Fatalf("model = %q, want %q", result.Result.Model, tc.wantModel)
			}
			if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), openRouterTestSecret) {
				t.Fatalf("secret leaked into logs: %s", logs.String())
			}
		})
	}
	t.Run("bounded error body is never logged", func(t *testing.T) {
		rawSentinel := "RAW-UPSTREAM-PAYLOAD-SENTINEL"
		body := []byte(`{"error":{"code":400,"message":"` + rawSentinel + ` ` + secret + `",` +
			`"metadata":{"raw":"` + rawSentinel + `"}}}`)
		var logs bytes.Buffer
		sender := newOpenRouterTLSSender(t, http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write(body)
			},
		), &logs)
		permit := newOpenRouterPermit(t, route, plainReq)
		result, err := sender.Send(t.Context(), permit, testSetupLimit)
		if err != nil {
			t.Fatalf("Send error = %v", err)
		}
		if result.StatusCode != http.StatusBadRequest ||
			!bytes.Equal(result.RawErrorBody, body) ||
			len(result.RawErrorBody) > l0.OpenRouterErrorBodyMaxBytes {
			t.Fatalf("bad error result = code %d, body %d bytes", result.StatusCode, len(result.RawErrorBody))
		}
		text := logs.String()
		if strings.Contains(text, rawSentinel) || strings.Contains(text, secret) ||
			strings.Contains(text, openRouterTestSecret) {
			t.Fatalf("error body or secret leaked into logs: %s", text)
		}
	})
}

func openRouterRoundTestConfig(t *testing.T) (l0.CompatibleRoute, l0.CompatibleChatRequest) {
	t.Helper()
	route, _ := openRouterTestConfig(t)
	cfg := schemas.AIOpenRouterConfig{
		APIKeyEnv: openRouterTestKeyEnv, SiteName: openRouterTestSite,
		SiteURL: openRouterTestSiteURL, CacheControl: true,
	}
	req, err := l0.EncodeOpenRouterRequest(l0.OpenRouterRequest{
		Model: route.Model, Prompt: "read the file", MaxTokens: 50,
		TraceID: "trace-openrouter", Config: cfg, Classification: leaf.DataClassificationInternal,
		Tools: []l0.Tool{{
			Name: "read_file", Description: "Read a file.",
			Parameters: l0.ToolSchema{Type: "object", Properties: map[string]l0.ToolParameterSchema{
				"path": {Type: "string"},
			}, Required: []string{"path"}},
		}},
		ToolChoice: "auto",
	})
	if err != nil {
		t.Fatalf("EncodeOpenRouterRequest: %v", err)
	}
	return route, req
}

//nolint:gocognit,gocyclo // The TLS matrix covers plain, tool-round, capped and oversized bodies together.
func TestOpenRouterTLSRequestAndBoundedErrorBody(t *testing.T) {
	route, plainReq := openRouterTestConfig(t)
	roundRoute, roundReq := openRouterRoundTestConfig(t)
	roundReply := `{"model":"openai/gpt-4o-mini","choices":[{"message":{"role":"assistant",` +
		`"content":null,"tool_calls":[{"id":"call_1","type":"function",` +
		`"function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},` +
		`"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":2,"completion_tokens":1,"total_tokens":3}}`
	t.Run("plain and tool round requests are byte stable", func(t *testing.T) {
		var bodyLog [][]byte
		var logs bytes.Buffer
		sender := newOpenRouterTLSSender(t, http.HandlerFunc(
			func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				bodyLog = append(bodyLog, body)
				if len(bodyLog) <= 2 {
					_, _ = io.WriteString(w, `{"model":"openai/gpt-4o-mini","choices":[{"message":`+
						`{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,`+
						`"completion_tokens":1,"total_tokens":2}}`)
					return
				}
				_, _ = io.WriteString(w, roundReply)
			},
		), &logs)
		first, err := sender.Send(t.Context(), newOpenRouterPermit(t, route, plainReq), testSetupLimit)
		if err != nil || first.Result.Content != "ok" {
			t.Fatalf("first Send = %+v, %v", first, err)
		}
		second, err := sender.Send(t.Context(), newOpenRouterPermit(t, route, plainReq), testSetupLimit)
		if err != nil || second.Result.Content != "ok" {
			t.Fatalf("second Send = %+v, %v", second, err)
		}
		if len(bodyLog) < 2 || !bytes.Equal(bodyLog[0], plainReq.Body) ||
			!bytes.Equal(bodyLog[0], bodyLog[1]) {
			t.Fatalf("plain bodies = %d, equal=%t", len(bodyLog),
				len(bodyLog) > 1 && bytes.Equal(bodyLog[0], bodyLog[1]))
		}
		sum := sha256.Sum256(plainReq.Body)
		if string(plainReq.SHA256) != hex.EncodeToString(sum[:]) {
			t.Fatalf("plain digest = %s", plainReq.SHA256)
		}
		round, err := sender.SendRound(t.Context(), newOpenRouterPermit(t, roundRoute, roundReq))
		if err != nil || len(round.Result.ToolCalls) != 1 || round.Result.ToolCalls[0].ID != "call_1" {
			t.Fatalf("SendRound = %+v, %v", round, err)
		}
		if len(bodyLog) != 3 || !bytes.Equal(bodyLog[2], roundReq.Body) {
			t.Fatalf("round body mismatch: logged %d", len(bodyLog))
		}
		sum = sha256.Sum256(roundReq.Body)
		if string(roundReq.SHA256) != hex.EncodeToString(sum[:]) {
			t.Fatalf("round digest = %s", roundReq.SHA256)
		}
		if strings.Contains(logs.String(), openRouterTestSecret) {
			t.Fatal("secret leaked into logs")
		}
	})
	t.Run("503 routing refusal body up to the cap keeps the exact class", func(t *testing.T) {
		const rawSentinel = "RAW-UPSTREAM-PAYLOAD-SENTINEL"
		prefix := `{"error":{"code":503,"message":"No endpoints found that can handle the requested parameters. `
		suffix := `","metadata":{"routing_funnel":true,"raw":"` + rawSentinel + `"}}}`
		padding := strings.Repeat("p", l0.OpenRouterErrorBodyMaxBytes-len(prefix)-len(suffix))
		body := []byte(prefix + padding + suffix)
		if len(body) != l0.OpenRouterErrorBodyMaxBytes {
			t.Fatalf("body length = %d", len(body))
		}
		var logs bytes.Buffer
		sender := newOpenRouterTLSSender(t, http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(body)
			},
		), &logs)
		result, err := sender.Send(t.Context(), newOpenRouterPermit(t, route, plainReq), testSetupLimit)
		if err != nil {
			t.Fatalf("Send error = %v", err)
		}
		if result.StatusCode != http.StatusServiceUnavailable ||
			len(result.RawErrorBody) != l0.OpenRouterErrorBodyMaxBytes {
			t.Fatalf("error result = code %d, body %d bytes", result.StatusCode, len(result.RawErrorBody))
		}
		failure := l0.DecodeOpenRouterError(503, 0, result.RawErrorBody)
		if failure.Class != l0.OpenRouterFailureNotCounted || !failure.Retryable ||
			failure.Reason != leaf.ProviderErrorReason ||
			len(failure.Message) > l0.OpenRouterErrorFieldMaxChars+len("HTTP 503 ") ||
			strings.Contains(failure.Message, rawSentinel) {
			t.Fatalf("failure = %+v", failure)
		}
		if strings.Contains(logs.String(), rawSentinel) || strings.Contains(logs.String(), openRouterTestSecret) {
			t.Fatalf("raw error body leaked into logs: %s", logs.String())
		}
	})
	t.Run("oversized error body is capped", func(t *testing.T) {
		rawSentinel := "OVERSIZE-RAW-SENTINEL"
		body := append(
			[]byte(`{"error":{"message":"`+rawSentinel+` `),
			bytes.Repeat([]byte("x"), l0.OpenRouterErrorBodyMaxBytes)...,
		)
		body = append(body, []byte(`"}}`)...)
		var logs bytes.Buffer
		sender := newOpenRouterTLSSender(t, http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write(body)
			},
		), &logs)
		result, err := sender.Send(t.Context(), newOpenRouterPermit(t, route, plainReq), testSetupLimit)
		if err != nil {
			t.Fatalf("Send error = %v", err)
		}
		if len(result.RawErrorBody) != l0.OpenRouterErrorBodyMaxBytes ||
			len(result.RawErrorBody) > l0.OpenRouterErrorBodyMaxBytes {
			t.Fatalf("capped body = %d bytes", len(result.RawErrorBody))
		}
		if strings.Contains(logs.String(), rawSentinel) || strings.Contains(logs.String(), openRouterTestSecret) {
			t.Fatalf("raw error body leaked into logs: %s", logs.String())
		}
	})
}

func TestCredentialAvailableReturnsAvailabilityOnly(t *testing.T) {
	const apiKeyEnv = openRouterTestKeyEnv
	t.Setenv(apiKeyEnv, openRouterTestSecret)
	boot := platform.SnapshotBootEnvironment(apiKeyEnv)
	var logs bytes.Buffer
	sender := newOpenRouterCountingSender(t, &testPublicNetwork{answers: publicAnswers()},
		credential.NewProfileResolver(credential.NewEnvSource(boot, apiKeyEnv), nil, apiKeyEnv), &logs)
	if !sender.CredentialAvailable(t.Context(), apiKeyEnv) {
		t.Fatal("present credential reported unavailable")
	}
	for name, keyEnv := range map[string]string{"missing": "DEEPSEEK_API_KEY", "mismatch": "OTHER_PROVIDER_KEY"} {
		if sender.CredentialAvailable(t.Context(), keyEnv) {
			t.Fatalf("%s credential reported available", name)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if sender.CredentialAvailable(cancelled, apiKeyEnv) {
		t.Fatal("cancelled lookup reported available")
	}
	if strings.Contains(logs.String(), openRouterTestSecret) {
		t.Fatalf("availability check logged the secret: %s", logs.String())
	}
}
