package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	pricingTestSecret      = "fixture-only-deepseek-pricing-key"
	pricingDeepSeekHost    = "api.deepseek.com"
	pricingPublicDialAddr  = "8.8.8.8:443"
	pricingPromptText      = "Price this completion."
	pricingDeepSeekFlash   = 0.0007824
	pricingDeepSeekPro     = 0.0027895999999999997
	pricingComparisonDelta = 1e-15
)

type pricingResolverFunc func(context.Context, string, string) ([]netip.Addr, error)

func (f pricingResolverFunc) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	return f(ctx, network, host)
}

type pricingServer struct {
	origin       string
	senderOpts   egress.SenderOptions
	lastReqModel atomic.Value
	hits         atomic.Int64
}

func startDeepSeekPricingTLS(t *testing.T, reply string) *pricingServer {
	t.Helper()
	return startPinnedPricingTLS(t, pricingDeepSeekHost, reply)
}

// startPinnedPricingTLS serves reply over TLS as the pinned public host, through a fake resolver and dialer.
func startPinnedPricingTLS(t *testing.T, host, reply string) *pricingServer {
	t.Helper()
	cert, roots := pricingCertificate(t, host)
	ps := &pricingServer{}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ps.hits.Add(1)
		if r.TLS == nil || r.TLS.ServerName != host ||
			r.Header.Get("Authorization") != "Bearer "+pricingTestSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var reqWire struct {
			Model string `json:"model"`
		}
		if body, err := io.ReadAll(io.LimitReader(r.Body, attempt.MaxCompletionFrameBytes)); err == nil {
			if json.Unmarshal(body, &reqWire) == nil {
				ps.lastReqModel.Store(reqWire.Model)
			}
		}
		_, _ = io.WriteString(w, reply)
	}))
	srv.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	ps.senderOpts = egress.SenderOptions{
		RootCAs: roots,
		Resolver: pricingResolverFunc(func(_ context.Context, network, lookup string) ([]netip.Addr, error) {
			if network != "ip" || lookup != host {
				return nil, fmt.Errorf("unexpected DNS lookup %s %s", network, lookup)
			}
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		}),
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			if network != "tcp" || addr != pricingPublicDialAddr {
				return nil, fmt.Errorf("unexpected dial %s %s", network, addr)
			}
			var dialer net.Dialer
			return dialer.DialContext(ctx, network, srv.Listener.Addr().String())
		},
	}
	return ps
}

func startLocalPricingHTTP(t *testing.T, returnedModel string) *pricingServer {
	t.Helper()
	reply := pricingCompletionJSON(returnedModel, 1000, 500, 400)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+pricingTestSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return &pricingServer{origin: srv.URL}
}

func pricingCompletionJSON(model string, prompt, completion, cached int) string {
	return fmt.Sprintf(
		`{"model":%q,"choices":[{"message":{"role":"assistant","content":"priced ok"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":%d,"completion_tokens":%d,"total_tokens":%d,`+
			`"prompt_tokens_details":{"cached_tokens":%d}}}`,
		model, prompt, completion, prompt+completion, cached,
	)
}

func pricingCertificate(t *testing.T, host string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), DNSNames: []string{host},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, IsCA: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, key)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(leafCert)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key, Leaf: leafCert}, roots
}

func deepSeekRealConfig(providerLine, modelLine string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
%s[ai.compatible]
profile = "deepseek"
%s[[security.egress.destinations]]
id = "deepseek"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, pricingDeepSeekHost, providerLine, modelLine, "https://"+pricingDeepSeekHost)
}

func localRealConfig(origin string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
[[security.egress.destinations]]
id = "local-fixture"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, strings.TrimPrefix(origin, "http://"), origin+"/v1/chat/completions", origin)
}

func unsetSelectionEnv(t *testing.T) {
	t.Helper()
	for _, key := range l0.SelectionEnvKeys() {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("Unsetenv(%s): %v", key, err)
		}
	}
}

type pricedCallCase struct {
	name, providerLine, modelLine, envModel, requested, returned string
	wantCost                                                     *float64
	wantReason                                                   leaf.ProviderReason
	zeroUsage                                                    bool
}

func TestPricedCallJournalsCost(t *testing.T) {
	const (
		flash              = "deepseek-flash"
		pro                = "deepseek-v4-pro"
		compatibleProvider = "provider = \"openai-chat\"\n"
	)
	for _, tc := range []pricedCallCase{
		{
			name: "default flash", providerLine: compatibleProvider, requested: flash, returned: flash,
			wantCost: new(pricingDeepSeekFlash),
		},
		{
			name: "pro from config", providerLine: compatibleProvider, modelLine: "model = \"deepseek-v4-pro\"\n",
			requested: pro, returned: pro, wantCost: new(pricingDeepSeekPro),
		},
		{
			name:         "provider and model from environment",
			providerLine: "provider = \"anthropic\"\nmodel = \"claude-sonnet-5\"\n",
			modelLine:    "model = \"deepseek-flash\"\n", envModel: pro,
			requested: pro, returned: pro, wantCost: new(pricingDeepSeekPro),
		},
		{
			name: "rate follows returned model", providerLine: compatibleProvider, requested: flash,
			returned: pro, wantCost: new(pricingDeepSeekPro),
		},
		{
			name: "zero tokens", providerLine: compatibleProvider, requested: flash, returned: flash,
			wantCost: new(0.0), zeroUsage: true,
		},
		{
			name: "unknown snapshot", providerLine: compatibleProvider, requested: flash,
			returned: "deepseek-flash-2026-12", wantReason: leaf.ProviderPricingUnavailable,
		},
	} {
		t.Run(tc.name, func(t *testing.T) { runPricedCallCase(t, tc) })
	}
	t.Run("local-test route journals unknown cost", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(credential.EnvCompatTestAPIKey, pricingTestSecret)
		ps := startLocalPricingHTTP(t, "compat-fixture-v1")
		rows, completeErr := runPricedProviderCompletion(t, localRealConfig(ps.origin), egress.SenderOptions{})
		if completeErr != nil {
			t.Fatalf("local-test Complete error = %v", completeErr)
		}
		assertJournaledCostRows(t, rows, nil)
	})
}

func runPricedCallCase(t *testing.T, tc pricedCallCase) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, pricingTestSecret)
	if tc.envModel != "" {
		t.Setenv(l0.EnvLLMProvider, "openai-chat")
		t.Setenv(l0.EnvLLMModel, tc.envModel)
	}
	reply := pricingCompletionJSON(tc.returned, 1000, 500, 400)
	if tc.zeroUsage {
		reply = pricingCompletionJSON(tc.returned, 0, 0, 0)
	}
	ps := startDeepSeekPricingTLS(t, reply)
	config := deepSeekRealConfig(tc.providerLine, tc.modelLine)
	if tc.wantCost == nil {
		config += "\n[rate_limiting]\nenabled = false\n"
	}
	rows, completeErr := runPricedProviderCompletion(t, config, ps.senderOpts)
	var gotReason leaf.ProviderReason
	if providerErr, ok := errors.AsType[*attempt.ProviderError](completeErr); ok {
		gotReason = providerErr.Reason()
	}
	if gotReason != tc.wantReason || (tc.wantReason == "" && completeErr != nil) {
		t.Fatalf("Complete error = %v, want reason %q", completeErr, tc.wantReason)
	}
	if got := ps.lastReqModel.Load(); got != tc.requested {
		t.Fatalf("sent model = %v, want %s", got, tc.requested)
	}
	assertJournaledCostRows(t, rows, tc.wantCost)
}

func runPricedProviderCompletion(
	t *testing.T, rawConfig string, senderOpts egress.SenderOptions,
) ([]journalstore.ActivityRow, error) {
	t.Helper()
	decoded, err := schemas.DecodeConfig([]byte(rawConfig), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	dir := t.TempDir()
	journalPath := filepath.Join(dir, "journal.db")
	store, err := journalstore.Open(journalPath, journalstore.Options{Create: true})
	if err != nil {
		t.Fatalf("journalstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	startup := l1.StartupConfig{Config: decoded, Generation: "pricing-gen-1"}
	provider, err := openDaemonProviderWithSource(
		startup, dir, 0, newCheckpointedJournal(store, nil), slog.New(slog.DiscardHandler), time.Now, nil, senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithSource: %v", err)
	}
	if !provider.remoteEgress(decoded) {
		t.Fatal("remoteEgress = false, want true for qualified remote route")
	}
	traceID, err := newUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	res, completeErr := provider.broker.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-pricing", TraceID: traceID,
		Mode: attempt.WorkerModeSandboxed, Prompt: pricingPromptText,
	})
	if completeErr == nil && res.Content != "priced ok" {
		t.Fatalf("Complete = %+v, want priced ok", res)
	}
	if completeErr != nil && res.Content != "" {
		t.Fatalf("Complete error = %v with non-empty completion %+v", completeErr, res)
	}
	queryStore, err := journalstore.OpenQuery(t.Context(), journalPath, journalstore.QueryOptions{})
	if err != nil {
		t.Fatalf("OpenQuery: %v", err)
	}
	defer func() { _ = queryStore.Close() }()
	filter := journalstore.ActivityFilter{Limit: journalstore.DefaultListLimit}
	rows, err := queryStore.List(t.Context(), filter, journalstore.ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return rows, completeErr
}

func assertJournaledCostRows(t *testing.T, rows []journalstore.ActivityRow, wantCost *float64) {
	t.Helper()
	var completedRow, usageRow *journalstore.ActivityRow
	for i := range rows {
		switch rows[i].ActionType {
		case l0.CompatibleCallCompleted:
			completedRow = &rows[i]
		case l0.CompatibleUsageRecorded:
			usageRow = &rows[i]
		}
	}
	if completedRow == nil || usageRow == nil {
		t.Fatalf("missing completed or usage row in %d rows", len(rows))
	}
	assertCostColumn(t, completedRow.CostUSD, wantCost)
	assertPayloadCostFields(t, "completed", completedRow.Payload, wantCost)
	assertPayloadCostFields(t, "usage", usageRow.Payload, wantCost)
}

func assertCostColumn(t *testing.T, gotCost, wantCost *float64) {
	t.Helper()
	if wantCost == nil {
		if gotCost != nil {
			t.Fatalf("completed CostUSD column = %v, want nil", *gotCost)
		}
		return
	}
	if gotCost == nil || math.Abs(*gotCost-*wantCost) > pricingComparisonDelta {
		t.Fatalf("completed CostUSD column = %v, want %v", gotCost, *wantCost)
	}
}

func assertPayloadCostFields(t *testing.T, label, payloadText string, wantCost *float64) {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal([]byte(payloadText), &fields); err != nil {
		t.Fatalf("%s payload JSON: %v", label, err)
	}
	_, hasStatus := fields["cost_status"]
	gotCost, hasCost := fields["cost_usd"]
	if wantCost == nil {
		if hasCost || fields["cost_status"] != "unknown" {
			t.Fatalf("%s payload = %s, want cost_status unknown without cost_usd", label, payloadText)
		}
		return
	}
	costNum, ok := gotCost.(float64)
	if hasStatus || !hasCost || !ok || math.Abs(costNum-*wantCost) > pricingComparisonDelta {
		t.Fatalf("%s payload = %s, want cost_usd %v without cost_status", label, payloadText, *wantCost)
	}
}
