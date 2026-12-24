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
			name: "zero tokens take the reserved bound", providerLine: compatibleProvider,
			requested: flash, returned: flash, zeroUsage: true,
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
	if tc.wantCost == nil && !tc.zeroUsage {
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
	wantCost := tc.wantCost
	if tc.zeroUsage {
		wantCost = new(reservedCostUSD(t, rows))
	}
	assertJournaledCostRows(t, rows, wantCost)
}

// reservedCostUSD returns the upper bound that the paid permit reserved.
func reservedCostUSD(t *testing.T, rows []journalstore.ActivityRow) float64 {
	t.Helper()
	for i := range rows {
		if rows[i].ActionType != daemon.EventEgressAllowed {
			continue
		}
		var permit struct {
			EstimateNUSD int64 `json:"estimate_nusd"`
		}
		if err := json.Unmarshal([]byte(rows[i].Payload), &permit); err != nil {
			t.Fatalf("permit payload JSON: %v", err)
		}
		if permit.EstimateNUSD > 0 {
			return float64(permit.EstimateNUSD) / 1e9
		}
	}
	t.Fatalf("no paid permit reservation in %d rows", len(rows))
	return 0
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
	provider, err := openDaemonProviderWithEgress(
		startup, dir, 0, store, slog.New(slog.DiscardHandler), time.Now, senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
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

const pricingOpenRouterHost = "openrouter.ai"

func pricingOpenRouterConfig(maxCostPerDay float64, maxTokens int) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]

[ai]
provider = "openrouter"
max_tokens = %d

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[rate_limiting]
max_cost_per_day = %g

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "internal"
`, pricingOpenRouterHost, maxTokens, maxCostPerDay)
}

func pricingOpenRouterReply(
	t *testing.T, model string, promptTokens, completionTokens int64, credits float64, byok bool,
) string {
	t.Helper()
	usage := map[string]any{
		"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
		"total_tokens": promptTokens + completionTokens,
		"cost":         credits, "is_byok": byok,
	}
	if byok {
		usage["cost_details"] = map[string]any{"upstream_inference_cost": 0.00021}
		usage["cache_discount"] = 0.00003
	}
	raw, err := json.Marshal(map[string]any{
		"model": model,
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": "priced ok"},
			"finish_reason": "stop",
		}},
		"usage": usage,
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func runPricedOpenRouterCalls(
	t *testing.T, rawConfig string, senderOpts egress.SenderOptions, calls int,
) ([]journalstore.ActivityRow, []error) {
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
	startup := l1.StartupConfig{Config: decoded, Generation: "openrouter-pricing-gen-1"}
	provider, err := openDaemonProviderWithEgress(
		startup, dir, 0, store, slog.New(slog.DiscardHandler), time.Now, senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
	}
	if !provider.remoteEgress(decoded) {
		t.Fatal("remoteEgress = false, want true for OpenRouter route")
	}
	errs := make([]error, calls)
	for index := range calls {
		traceID, traceErr := newUUIDv4()
		if traceErr != nil {
			t.Fatal(traceErr)
		}
		_, errs[index] = provider.broker.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: fmt.Sprintf("openrouter-pricing-%d", index+1), TraceID: traceID,
			Mode: attempt.WorkerModeSandboxed, Prompt: pricingPromptText,
		})
	}
	queryStore, err := journalstore.OpenQuery(t.Context(), journalPath, journalstore.QueryOptions{})
	if err != nil {
		t.Fatalf("OpenQuery: %v", err)
	}
	defer func() { _ = queryStore.Close() }()
	rows, err := queryStore.List(
		t.Context(), journalstore.ActivityFilter{Limit: journalstore.DefaultListLimit},
		journalstore.ListOptions{},
	)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	return rows, errs
}

func rowsWithAction(rows []journalstore.ActivityRow, action string) []journalstore.ActivityRow {
	var matched []journalstore.ActivityRow
	for _, row := range rows {
		if row.ActionType == action {
			matched = append(matched, row)
		}
	}
	return matched
}

type pricedOpenRouterCompletedPayload struct {
	CostUSD      *float64 `json:"cost_usd"`
	CostStatus   string   `json:"cost_status"`
	CostSource   string   `json:"cost_source"`
	ReservedNUSD *int64   `json:"reserved_nusd"`
}

type pricedOpenRouterUsagePayload struct {
	CostUSD                  *float64 `json:"cost_usd"`
	CostStatus               string   `json:"cost_status"`
	CostSource               string   `json:"cost_source"`
	ReportedCreditsUSD       *float64 `json:"reported_credits_usd"`
	UpstreamInferenceCostUSD *float64 `json:"upstream_inference_cost_usd"`
	CacheDiscountUSD         *float64 `json:"cache_discount_usd"`
	EstimatedUSD             *float64 `json:"estimated_usd"`
	DeltaUSD                 *float64 `json:"delta_usd"`
}

type pricedOpenRouterSettledPayload struct {
	CallID       string `json:"call_id"`
	Outcome      string `json:"outcome"`
	CostNUSD     *int64 `json:"cost_nusd"`
	CostStatus   string `json:"cost_status"`
	CostSource   string `json:"cost_source"`
	ReservedNUSD *int64 `json:"reserved_nusd"`
}

func decodePricedPayload[T any](t *testing.T, payload string) T {
	t.Helper()
	var decoded T
	if err := json.Unmarshal([]byte(payload), &decoded); err != nil {
		t.Fatalf("payload JSON: %v", err)
	}
	return decoded
}

func pricedPayloadFloat(t *testing.T, label string, got, want *float64) {
	t.Helper()
	if want == nil {
		if got != nil {
			t.Fatalf("%s = %v, want nil", label, *got)
		}
		return
	}
	if got == nil || math.Abs(*got-*want) > 1e-12 {
		t.Fatalf("%s = %v, want %v", label, got, *want)
	}
}

func assertCostRowsHideSecret(t *testing.T, rows []journalstore.ActivityRow) {
	t.Helper()
	for _, row := range rows {
		if strings.Contains(row.Payload, pricingTestSecret) {
			t.Fatalf("secret appeared in %s payload", row.ActionType)
		}
	}
}

//nolint:gocognit,gocyclo // The built path checks vendor reported and own-key partial settlement together.
func TestOpenRouterReportedCostJournaledAndCapped(t *testing.T) {
	const model = "openai/gpt-4o-mini"
	t.Run("vendor reported cost journaled and capped", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(credential.EnvOpenRouterAPIKey, pricingTestSecret)
		ps := startPinnedPricingTLS(
			t, pricingOpenRouterHost, pricingOpenRouterReply(t, model, 10, 5, 0.0123, false),
		)
		rows, errs := runPricedOpenRouterCalls(t, pricingOpenRouterConfig(0.0124, 100), ps.senderOpts, 3)
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("first two calls = %v, %v, want admitted", errs[0], errs[1])
		}
		if got := budgetReason(errs[2]); got != leaf.ProviderBudgetExceeded {
			t.Fatalf("third call reason = %q, want %s", got, leaf.ProviderBudgetExceeded)
		}
		if ps.hits.Load() != 2 {
			t.Fatalf("TLS server hits = %d, want 2", ps.hits.Load())
		}
		assertCostRowsHideSecret(t, rows)
		settled := rowsWithAction(rows, daemon.EventProviderCallSettled)
		if len(settled) != 2 {
			t.Fatalf("settlement rows = %d, want 2", len(settled))
		}
		for index, row := range settled {
			payload := decodePricedPayload[pricedOpenRouterSettledPayload](t, row.Payload)
			if payload.CallID == "" || payload.Outcome != l0.SettlementCharged ||
				payload.CostNUSD == nil || *payload.CostNUSD != 12_300_000 ||
				payload.CostSource != l0.UsageCostSourceProviderReported ||
				payload.ReservedNUSD == nil || *payload.ReservedNUSD <= 0 {
				t.Fatalf("settlement %d = %+v, want reported charge 12300000", index, payload)
			}
		}
		usageRows := rowsWithAction(rows, l0.CompatibleUsageRecorded)
		if len(usageRows) != 2 {
			t.Fatalf("usage rows = %d, want 2", len(usageRows))
		}
		for index, row := range usageRows {
			payload := decodePricedPayload[pricedOpenRouterUsagePayload](t, row.Payload)
			if payload.CostSource != l0.UsageCostSourceProviderReported || payload.CostStatus != "" {
				t.Fatalf("usage %d source/status = %q/%q", index, payload.CostSource, payload.CostStatus)
			}
			pricedPayloadFloat(t, "usage cost_usd", payload.CostUSD, new(0.0123))
			pricedPayloadFloat(t, "usage reported_credits_usd", payload.ReportedCreditsUSD, new(0.0123))
			if payload.EstimatedUSD == nil || *payload.EstimatedUSD <= 0 {
				t.Fatalf("usage %d estimated_usd = %v, want reserved estimate", index, payload.EstimatedUSD)
			}
			pricedPayloadFloat(t, "usage delta_usd", payload.DeltaUSD, new(0.0123-*payload.EstimatedUSD))
		}
		completedRows := rowsWithAction(rows, l0.CompatibleCallCompleted)
		if len(completedRows) != 2 {
			t.Fatalf("completed rows = %d, want 2", len(completedRows))
		}
		for index, row := range completedRows {
			payload := decodePricedPayload[pricedOpenRouterCompletedPayload](t, row.Payload)
			if payload.CostSource != l0.UsageCostSourceProviderReported ||
				payload.ReservedNUSD == nil || *payload.ReservedNUSD <= 0 {
				t.Fatalf("completed %d = %+v, want provider_reported with reserved bound", index, payload)
			}
			pricedPayloadFloat(t, "completed cost_usd", payload.CostUSD, new(0.0123))
		}
	})

	t.Run("own-key partial settlement journaled and capped", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(credential.EnvOpenRouterAPIKey, pricingTestSecret)
		ps := startPinnedPricingTLS(
			t, pricingOpenRouterHost, pricingOpenRouterReply(t, model, 10, 5, 0.0002, true),
		)
		rows, errs := runPricedOpenRouterCalls(t, pricingOpenRouterConfig(0.01, 6000), ps.senderOpts, 3)
		if errs[0] != nil || errs[1] != nil {
			t.Fatalf("first two calls = %v, %v, want admitted", errs[0], errs[1])
		}
		if got := budgetReason(errs[2]); got != leaf.ProviderBudgetExceeded {
			t.Fatalf("third call reason = %q, want %s", got, leaf.ProviderBudgetExceeded)
		}
		if ps.hits.Load() != 2 {
			t.Fatalf("TLS server hits = %d, want 2", ps.hits.Load())
		}
		assertCostRowsHideSecret(t, rows)
		settled := rowsWithAction(rows, daemon.EventProviderCallSettled)
		if len(settled) != 2 {
			t.Fatalf("settlement rows = %d, want 2", len(settled))
		}
		for index, row := range settled {
			payload := decodePricedPayload[pricedOpenRouterSettledPayload](t, row.Payload)
			if payload.Outcome != l0.SettlementCharged || payload.CostNUSD == nil ||
				payload.ReservedNUSD == nil || *payload.CostNUSD != *payload.ReservedNUSD ||
				payload.CostSource != l0.UsageCostSourcePartial ||
				payload.CostStatus != l0.UsageCostSourcePartial {
				t.Fatalf("own-key settlement %d = %+v, want reserved partial charge", index, payload)
			}
			if *payload.CostNUSD == 200_000 {
				t.Fatalf("own-key settlement %d used exact reported credits", index)
			}
		}
		usageRows := rowsWithAction(rows, l0.CompatibleUsageRecorded)
		if len(usageRows) != 2 {
			t.Fatalf("usage rows = %d, want 2", len(usageRows))
		}
		for index, row := range usageRows {
			payload := decodePricedPayload[pricedOpenRouterUsagePayload](t, row.Payload)
			if payload.CostUSD != nil || payload.CostSource != l0.UsageCostSourcePartial ||
				payload.CostStatus != l0.UsageCostSourcePartial {
				t.Fatalf("own-key usage %d = %+v, want partial without cost_usd", index, payload)
			}
			pricedPayloadFloat(t, "own-key reported_credits_usd", payload.ReportedCreditsUSD, new(0.0002))
			pricedPayloadFloat(t, "own-key upstream_inference_cost_usd", payload.UpstreamInferenceCostUSD, new(0.00021))
			pricedPayloadFloat(t, "own-key cache_discount_usd", payload.CacheDiscountUSD, new(0.00003))
			if payload.EstimatedUSD == nil || *payload.EstimatedUSD <= 0 {
				t.Fatalf("own-key usage %d estimated_usd = %v, want reserved estimate", index, payload.EstimatedUSD)
			}
			var fields map[string]json.RawMessage
			if err := json.Unmarshal([]byte(row.Payload), &fields); err != nil {
				t.Fatal(err)
			}
			if _, present := fields["cost_usd"]; present {
				t.Fatalf("own-key usage %d payload contains cost_usd: %s", index, row.Payload)
			}
		}
		completedRows := rowsWithAction(rows, l0.CompatibleCallCompleted)
		if len(completedRows) != 2 {
			t.Fatalf("completed rows = %d, want 2", len(completedRows))
		}
		for index, row := range completedRows {
			payload := decodePricedPayload[pricedOpenRouterCompletedPayload](t, row.Payload)
			if payload.CostUSD != nil || payload.CostSource != l0.UsageCostSourcePartial ||
				payload.CostStatus != l0.UsageCostSourcePartial ||
				payload.ReservedNUSD == nil || *payload.ReservedNUSD <= 0 {
				t.Fatalf("own-key completed %d = %+v, want partial with reserved bound", index, payload)
			}
		}
	})
}
