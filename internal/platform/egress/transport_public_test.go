package egress_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"math/big"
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
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	publicFixtureHost = "api.openai.com"
	publicFixtureDial = "8.8.8.8:443"
)

type testResolver func(context.Context, string, string) ([]netip.Addr, error)

func (f testResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

type testPublicNetwork struct {
	lookups int
	dials   int
	answers []netip.Addr
}

func (n *testPublicNetwork) options(
	t *testing.T, srv *httptest.Server, roots *x509.CertPool, expectedHost, keyEnv string,
) egress.SenderOptions {
	t.Helper()
	t.Setenv(keyEnv, testFixtureSecret)
	boot := platform.SnapshotBootEnvironment(keyEnv)
	t.Setenv(keyEnv, "changed-after-daemon-boot")
	return egress.SenderOptions{
		Credentials: credential.NewResolver(credential.NewEnvSource(boot)),
		RootCAs:     roots,
		Resolver: testResolver(func(_ context.Context, network, host string) ([]netip.Addr, error) {
			n.lookups++
			if host != expectedHost || network != "ip" {
				return nil, fmt.Errorf("unexpected lookup %s %s", network, host)
			}
			return n.answers, nil
		}),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			n.dials++
			if network != "tcp" || addr != publicFixtureDial {
				return nil, fmt.Errorf("unexpected dial %s %s", network, addr)
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
}

func testPublicSender(
	t *testing.T, srv *httptest.Server, roots *x509.CertPool, network *testPublicNetwork, logs io.Writer,
) *egress.Sender {
	t.Helper()
	opts := network.options(t, srv, roots, publicFixtureHost, credential.EnvOpenAIAPIKey)
	opts.Logger = slog.New(slog.NewJSONHandler(logs, nil))
	sender, err := egress.NewSender(opts)
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

func publicAnswers() []netip.Addr {
	return []netip.Addr{netip.MustParseAddr("9.9.9.9"), netip.MustParseAddr("::ffff:8.8.8.8")}
}

func newPublicPermit(t *testing.T, capBytes int) broker.EgressPermit {
	t.Helper()
	route, err := l0.ResolveCompatibleRoute(&schemas.AiConfig{
		Provider: string(leaf.ProviderOpenAIChat),
		Compatible: &schemas.CompatibleChatOverride{
			Profile: schemas.Set(schemas.CompatibleProfileOpenAI), MaxResponseBytes: schemas.Set(capBytes),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return authorizePublicRoute(t, route)
}

func authorizePublicRoute(t *testing.T, route l0.CompatibleRoute) broker.EgressPermit {
	t.Helper()
	req, err := l0.BuildCompatibleChatRequest(route, "fixture prompt")
	if err != nil {
		t.Fatal(err)
	}
	permit, decision := broker.AuthorizeEgress(
		schemas.SecurityEgressConfig{Destinations: []schemas.EgressDestination{{
			ID: "remote-fixture", Origin: route.Origin,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}}},
		[]string{strings.TrimPrefix(route.Origin, "https://")},
		broker.EgressRequest{
			AttemptID: "attempt-egress", TraceID: "trace-egress", ConfigGeneration: "gen-egress",
			Route: route, Purpose: leaf.EgressPurposeGeneration, Classification: leaf.DataClassificationInternal,
			Ordinal: 1, Body: req.Body, BodySHA256: req.SHA256,
		},
	)
	if !decision.Allowed || !permit.Valid() {
		t.Fatalf("permit setup refused: %+v", decision)
	}
	return permit
}

func startPublicTLS(
	t *testing.T, certHost string, handler http.Handler,
) (*httptest.Server, *x509.CertPool) {
	t.Helper()
	cert, roots := fixtureCertificate(t, certHost)
	srv := httptest.NewUnstartedServer(handler)
	srv.EnableHTTP2 = true
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, roots
}

func fixtureCertificate(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: parsed}, roots
}

func TestTransportPinsCheckedAddress(t *testing.T) {
	var hits atomic.Int32
	body := validJSONReply("public reply")
	srv, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		assertPublicRequest(t, r)
		_, _ = io.WriteString(w, body)
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	var logs bytes.Buffer
	sender := testPublicSender(t, srv, roots, network, &logs)
	for range 2 {
		res, err := sender.Send(t.Context(), newPublicPermit(t, len(body)), testSetupLimit)
		if err != nil || res.Result.Content != "public reply" {
			t.Fatalf("public reply = %+v, %v", res, err)
		}
	}
	if hits.Load() != 2 || network.lookups != 2 || network.dials != 2 {
		t.Fatalf("POSTs %d, lookups %d, dials %d", hits.Load(), network.lookups, network.dials)
	}
	for _, want := range []string{`"msg":"egress.request"`, `"msg":"credential.lookup"`, `"trace_id":"trace-egress"`} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("logs lack %s: %s", want, logs.String())
		}
	}
	if strings.Contains(logs.String(), testFixtureSecret) || strings.Contains(logs.String(), "/v1/chat/completions") {
		t.Fatal("wire details leaked into logs")
	}
}

func assertPublicRequest(t *testing.T, r *http.Request) {
	t.Helper()
	if r.TLS == nil || r.TLS.ServerName != publicFixtureHost || r.Host != publicFixtureHost ||
		r.ProtoMajor != 1 || r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
		t.Error("public connection used the wrong TLS name, HTTP Host, protocol or request")
	}
	if r.Header.Get("Authorization") != "Bearer "+testFixtureSecret || r.Header.Get("Accept-Encoding") != "identity" {
		t.Error("expected scoped synthetic authorization and identity encoding")
	}
}

func TestTransportVerifiesHostname(t *testing.T) {
	t.Run("wrong name", func(t *testing.T) {
		assertTLSVerificationRefused(t, "wrong.fixture.invalid", true)
	})
	t.Run("untrusted issuer", func(t *testing.T) {
		assertTLSVerificationRefused(t, publicFixtureHost, false)
	})
}

func assertTLSVerificationRefused(t *testing.T, certHost string, trustIssuer bool) {
	t.Helper()
	var hits atomic.Int32
	srv, roots := startPublicTLS(t, certHost, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		hits.Add(1)
	}))
	if !trustIssuer {
		roots = x509.NewCertPool()
	}
	network := &testPublicNetwork{answers: publicAnswers()}
	var logs bytes.Buffer
	sender := testPublicSender(t, srv, roots, network, &logs)
	_, err := sender.Send(t.Context(), newPublicPermit(t, 4096), testSetupLimit)
	refusal := assertSendReason(t, err, leaf.ProviderAddressNotAllowed)
	if refusal.WriteMayHaveBegun || hits.Load() != 0 || network.dials != 1 {
		t.Fatal("TLS verification failure was not refused before the request")
	}
	if strings.Contains(logs.String(), "x509:") || strings.Contains(err.Error(), "x509:") {
		t.Fatal("response contains raw certificate diagnostics")
	}
}

func TestTransportIgnoresProxyEnvironment(t *testing.T) {
	var proxyHits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	t.Cleanup(proxy.Close)
	t.Setenv("HTTP_PROXY", proxy.URL)
	t.Setenv("HTTPS_PROXY", proxy.URL)
	t.Setenv("NO_PROXY", "")

	body := validJSONReply("direct reply")
	srv, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assertPublicRequest(t, r)
		_, _ = io.WriteString(w, body)
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	sender := testPublicSender(t, srv, roots, network, io.Discard)
	res, err := sender.Send(t.Context(), newPublicPermit(t, len(body)), testSetupLimit)
	if err != nil || res.Result.Content != "direct reply" || proxyHits.Load() != 0 || network.dials != 1 {
		t.Fatalf("direct result = %+v, %v, proxy hits %d, dials %d", res, err, proxyHits.Load(), network.dials)
	}
}

func TestTransportRefusesPublicRedirects(t *testing.T) {
	var firstHits, targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	first, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		firstHits.Add(1)
		assertPublicRequest(t, r)
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	sender := testPublicSender(t, first, roots, network, io.Discard)
	permit := newPublicPermit(t, 4096)
	_, err := sender.Send(t.Context(), permit, testSetupLimit)
	_ = assertSendReason(t, err, leaf.ProviderRedirectRefused)
	_, err = sender.Send(t.Context(), permit, testSetupLimit)
	_ = assertSendReason(t, err, leaf.ProviderScopeDenied)
	if firstHits.Load() != 1 || targetHits.Load() != 0 || network.dials != 1 || network.lookups != 1 {
		t.Fatalf("redirect followed or replayed: first %d, target %d, dials %d, lookups %d",
			firstHits.Load(), targetHits.Load(), network.dials, network.lookups)
	}
}

func TestTransportRejectsMixedPublicAnswersBeforeDial(t *testing.T) {
	srv, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("mixed answer reached the server")
	}))
	network := &testPublicNetwork{answers: append(publicAnswers(), netip.MustParseAddr("::ffff:127.0.0.1"))}
	sender := testPublicSender(t, srv, roots, network, io.Discard)
	_, err := sender.Send(t.Context(), newPublicPermit(t, 4096), testSetupLimit)
	refusal := assertSendReason(t, err, leaf.ProviderAddressNotAllowed)
	if refusal.WriteMayHaveBegun || network.dials != 0 || network.lookups != 1 {
		t.Fatalf("mixed answers reached the dial path: %d dials, %d lookups", network.dials, network.lookups)
	}
}

func TestTransportChecksCredentialBeforeDNS(t *testing.T) {
	srv, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("missing credential reached the server")
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	opts := network.options(t, srv, roots, publicFixtureHost, credential.EnvOpenAIAPIKey)
	opts.Credentials = credential.NewResolver()
	sender, err := egress.NewSender(opts)
	if err != nil {
		t.Fatal(err)
	}
	_, err = sender.Send(t.Context(), newPublicPermit(t, 4096), testSetupLimit)
	refusal := assertSendReason(t, err, leaf.ProviderCredentialMissing)
	if refusal.WriteMayHaveBegun || network.lookups != 0 || network.dials != 0 {
		t.Fatal("missing credential reached DNS or a connection")
	}
}

func TestTransportPublicResponseLimits(t *testing.T) {
	body := validJSONReply("public reply")
	for _, tc := range []struct {
		name, body string
		headers    http.Header
		capBytes   int
		want       leaf.ProviderReason
	}{
		{
			name: "over cap headers", body: body, capBytes: len(body), want: leaf.ProviderOutcomeUnknown,
			headers: http.Header{"X-Fixture-Limit": {strings.Repeat("a", egress.MaxResponseHeaderBytes+1)}},
		},
		{
			name: "unsupported encoding", body: body, capBytes: len(body), want: leaf.ProviderResponseInvalid,
			headers: http.Header{"Content-Encoding": {"gzip"}},
		},
		{
			name: "multiple encodings", body: body, capBytes: len(body), want: leaf.ProviderResponseInvalid,
			headers: http.Header{"Content-Encoding": {"identity", "gzip"}},
		},
		{name: "over cap body", body: body, capBytes: len(body) - 1, want: leaf.ProviderResponseTooLarge},
		{
			name: "credential reflected", body: validJSONReply(testFixtureSecret),
			capBytes: 4096, want: leaf.ProviderResponseInvalid,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assertPublicResponseRefused(t, tc.headers, tc.body, tc.capBytes, tc.want)
		})
	}
}

func assertPublicResponseRefused(
	t *testing.T, headers http.Header, body string, capBytes int, want leaf.ProviderReason,
) {
	t.Helper()
	srv, roots := startPublicTLS(t, publicFixtureHost, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		maps.Copy(w.Header(), headers)
		_, _ = io.WriteString(w, body)
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	var logs bytes.Buffer
	sender := testPublicSender(t, srv, roots, network, &logs)
	res, err := sender.Send(t.Context(), newPublicPermit(t, capBytes), testSetupLimit)
	refusal := assertSendReason(t, err, want)
	if !refusal.WriteMayHaveBegun || res.Result.Content != "" || strings.Contains(logs.String(), testFixtureSecret) {
		t.Fatal("unsafe public response crossed the typed boundary")
	}
}

func TestTransportRefusesUnpinnedPublicHost(t *testing.T) {
	srv, roots := startPublicTLS(t, "fixture.invalid", http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("unpinned public host reached the server")
	}))
	network := &testPublicNetwork{answers: publicAnswers()}
	sender := testPublicSender(t, srv, roots, network, io.Discard)
	route := newPublicPermit(t, 4096).Route()
	route.Origin = "https://fixture.invalid"
	route.Endpoint = route.Origin + "/v1/chat/completions"
	_, err := sender.Send(t.Context(), authorizePublicRoute(t, route), testSetupLimit)
	refusal := assertSendReason(t, err, leaf.ProviderProfileMismatch)
	if refusal.WriteMayHaveBegun || network.dials != 0 || network.lookups != 0 {
		t.Fatal("unpinned host reached DNS or a connection")
	}
}

func TestTransportPinsDeepSeekModels(t *testing.T) {
	const deepSeekHost = "api.deepseek.com"
	body := validJSONReply("deepseek reply")
	network := &testPublicNetwork{answers: publicAnswers()}
	sender := newDeepSeekPinnedSender(t, deepSeekHost, body, network)
	for _, model := range []schemas.Field[string]{
		schemas.Absent[string](),
		schemas.Set("deepseek-flash"),
		schemas.Set("deepseek-v4-pro"),
	} {
		route, routeErr := l0.ResolveCompatibleRoute(&schemas.AiConfig{
			Provider: string(leaf.ProviderOpenAIChat),
			Compatible: &schemas.CompatibleChatOverride{
				Profile: schemas.Set(schemas.CompatibleProfileDeepSeek), Model: model,
			},
		})
		if routeErr != nil {
			t.Fatalf("ResolveCompatibleRoute(%v): %v", model, routeErr)
		}
		res, sendErr := sender.Send(t.Context(), authorizePublicRoute(t, route), testSetupLimit)
		if sendErr != nil || res.Result.Content != "deepseek reply" {
			t.Fatalf("Send(%s) = %+v, %v", route.Model, res, sendErr)
		}
	}
	beforeLookups, beforeDials := network.lookups, network.dials
	unaccepted := l0.CompatibleRoute{
		Kind:             l0.RouteKindCompatibleChat,
		Profile:          schemas.CompatibleProfileDeepSeek,
		ProviderID:       "openai-chat-deepseek-v4-flash",
		Model:            "deepseek-v4-flash",
		Endpoint:         "https://" + deepSeekHost + "/v1/chat/completions",
		Origin:           "https://" + deepSeekHost,
		KeyEnv:           credential.EnvDeepSeekAPIKey,
		MaxResponseBytes: len(body),
	}
	_, err := sender.Send(t.Context(), authorizePublicRoute(t, unaccepted), testSetupLimit)
	refusal := assertSendReason(t, err, leaf.ProviderProfileMismatch)
	if refusal.WriteMayHaveBegun || network.lookups != beforeLookups || network.dials != beforeDials {
		t.Fatalf("unaccepted deepseek model reached DNS or dial: lookups=%d dials=%d", network.lookups, network.dials)
	}
}

func newDeepSeekPinnedSender(
	t *testing.T, deepSeekHost, body string, network *testPublicNetwork,
) *egress.Sender {
	t.Helper()
	srv, roots := startPublicTLS(t, deepSeekHost, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS == nil || r.TLS.ServerName != deepSeekHost || r.Host != deepSeekHost {
			t.Error("unexpected TLS server name or Host header")
		}
		_, _ = io.WriteString(w, body)
	}))
	sender, err := egress.NewSender(network.options(t, srv, roots, deepSeekHost, credential.EnvDeepSeekAPIKey))
	if err != nil {
		t.Fatal(err)
	}
	return sender
}
