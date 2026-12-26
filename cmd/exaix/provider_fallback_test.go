//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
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
	builtPrimaryHost         = "api.deepseek.com"
	builtOpenRouterHost      = "openrouter.ai"
	builtPrimaryIP           = "8.8.8.8"
	builtOpenRouterIP        = "8.8.4.4"
	builtDeepSeekModel       = "deepseek-flash"
	builtOpenRouterModel     = "openai/gpt-4o-mini"
	builtDeepSeekProviderID  = "openai-chat-" + builtDeepSeekModel
	builtOpenRouterProvider  = "openrouter-" + builtOpenRouterModel
	builtPinsRouting         = "[ai_openrouter.routing.provider]\nonly = [\"openai\"]\norder = [\"openai\"]\n"
	builtProviderGeneration  = "cutover-gen-1"
	builtTestSecret          = pricingTestSecret
	builtOpenRouterCostUSD   = 0.0001234
	builtOpenRouterCostNUSD  = int64(123400)
	builtFallbackPrompt      = "fallback fixture prompt"
	builtFallbackSuccessText = "fallback ok"
)

//nolint:gochecknoglobals // Fixed time keeps the built cutover fixture deterministic.
var builtFixedClock = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

type builtTLSReply struct {
	status int
	body   string
	abort  bool
	// retryAfter is the Retry-After header. An empty value sends no header.
	retryAfter string
}

type builtTLSReplyFunc func(call int, body []byte) builtTLSReply

// builtTLSHost counts every request that reaches the server in hits, before any check. It records
// only the bodies of accepted requests in seen.
type builtTLSHost struct {
	host string
	addr string
	cert []byte
	hits atomic.Int64
	mu   sync.Mutex
	seen []string
}

func (h *builtTLSHost) note(body []byte) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seen = append(h.seen, string(body))
	return len(h.seen)
}

func (h *builtTLSHost) count() int64 { return h.hits.Load() }

func (h *builtTLSHost) accepted() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.seen)
}

// firstBody returns the first accepted request body, or an empty string when there is none.
func (h *builtTLSHost) firstBody() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.seen) == 0 {
		return ""
	}
	return h.seen[0]
}

type builtTLSResolver map[string]string

func (r builtTLSResolver) LookupNetIP(
	_ context.Context, network, host string,
) ([]netip.Addr, error) {
	if network != "ip" {
		return nil, fmt.Errorf("unexpected DNS network %q", network)
	}
	ip, ok := r[host]
	if !ok {
		return nil, fmt.Errorf("unexpected DNS lookup %q", host)
	}
	return []netip.Addr{netip.MustParseAddr(ip)}, nil
}

type builtTLSMux struct {
	deepSeek         *builtTLSHost
	openRouter       *builtTLSHost
	opts             egress.SenderOptions
	failDeepSeekDial atomic.Bool
}

func startBuiltTLSMux(t *testing.T, deepSeek, openRouter builtTLSReplyFunc) *builtTLSMux {
	t.Helper()
	roots := x509.NewCertPool()
	deepSeekHost := startBuiltTLSHost(t, builtPrimaryHost, deepSeek, roots)
	openRouterHost := startBuiltTLSHost(t, builtOpenRouterHost, openRouter, roots)
	mux := &builtTLSMux{deepSeek: deepSeekHost, openRouter: openRouterHost}
	mux.opts = egress.SenderOptions{
		RootCAs: roots,
		LookupNetIP: builtTLSResolver{
			builtPrimaryHost: builtPrimaryIP, builtOpenRouterHost: builtOpenRouterIP,
		}.LookupNetIP,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if network != "tcp" {
				return nil, fmt.Errorf("unexpected dial network %q", network)
			}
			var target string
			switch address {
			case net.JoinHostPort(builtPrimaryIP, "443"):
				if mux.failDeepSeekDial.Load() {
					return nil, errors.New("synthetic primary dial failure")
				}
				target = deepSeekHost.addr
			case net.JoinHostPort(builtOpenRouterIP, "443"):
				target = openRouterHost.addr
			default:
				return nil, fmt.Errorf("unexpected dial target %q", address)
			}
			return (&net.Dialer{}).DialContext(ctx, network, target)
		},
	}
	return mux
}

func startBuiltTLSHost(
	t *testing.T, host string, reply builtTLSReplyFunc, roots *x509.CertPool,
) *builtTLSHost {
	t.Helper()
	return startBuiltTLSHostAt(t, host, "127.0.0.1:0", reply, roots)
}

func startBuiltTLSHostAt(
	t *testing.T, host, address string, reply builtTLSReplyFunc, roots *x509.CertPool,
) *builtTLSHost {
	t.Helper()
	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", address)
	if err != nil {
		t.Fatalf("listen for %s: %v", host, err)
	}
	cert, _ := pricingCertificate(t, host)
	roots.AddCert(cert.Leaf)
	recorder := &builtTLSHost{host: host, cert: cert.Certificate[0]}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != host {
			// The handshake counted this connection, so it can carry one request only.
			w.Header().Set("Connection", "close")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		recorder.hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+builtTestSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		call := recorder.note(body)
		response := reply(call, body)
		if response.abort {
			panic(http.ErrAbortHandler)
		}
		status := response.status
		if status == 0 {
			status = http.StatusOK
		}
		if response.retryAfter != "" {
			w.Header().Set("Retry-After", response.retryAfter)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, response.body)
	}))
	server.TLS = &tls.Config{
		MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert},
		// A client that verifies the certificate stops a misrouted request in the handshake, so the
		// HTTP handler never sees it. The count for a wrong server name is therefore made here.
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			if hello.ServerName != host {
				recorder.hits.Add(1)
			}
			return nil, nil //nolint:nilnil // A nil config keeps the server config.
		},
	}
	_ = server.Listener.Close()
	server.Listener = listener
	server.StartTLS()
	t.Cleanup(server.Close)
	recorder.addr = server.Listener.Addr().String()
	return recorder
}

func builtCompatibleSuccess(
	t *testing.T, model, content string, promptTokens, completionTokens int,
) builtTLSReply {
	t.Helper()
	return builtJSONReply(t, map[string]any{
		"model": model,
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": map[string]any{
			"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
			"total_tokens": promptTokens + completionTokens,
		},
	})
}

func builtOpenRouterSuccess(
	t *testing.T, model, content string, promptTokens, completionTokens int, costUSD *float64,
) builtTLSReply {
	t.Helper()
	usage := map[string]any{
		"prompt_tokens": promptTokens, "completion_tokens": completionTokens,
		"total_tokens": promptTokens + completionTokens,
	}
	if costUSD != nil {
		usage["cost"] = *costUSD
	}
	return builtJSONReply(t, map[string]any{
		"model": model,
		"choices": []any{map[string]any{
			"message":       map[string]any{"role": "assistant", "content": content},
			"finish_reason": "stop",
		}},
		"usage": usage,
	})
}

func builtJSONReply(t *testing.T, payload map[string]any) builtTLSReply {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return builtTLSReply{status: http.StatusOK, body: string(raw)}
}

type builtFallbackConfig struct {
	DefaultModel         string
	FallbackEnabled      bool
	Chain                string
	DeepSeekCeiling      string
	OpenRouterCeiling    string
	Routing              string
	RegisterDeepSeek     bool
	RegisterOpenRouter   bool
	DeepSeekMaxTokens    int
	OpenRouterMaxTokens  int
	MaxAttempts          int
	DeepSeekAttempts     int
	OpenRouterAttempts   int
	MaxCostPerDay        float64
	OpenRouterModel      string
	OpenRouterAPIKeyName string
}

func defaultBuiltFallbackConfig() builtFallbackConfig {
	return builtFallbackConfig{
		DefaultModel: "balanced", FallbackEnabled: true, Chain: `["deepseek", "openrouter"]`,
		DeepSeekCeiling: "restricted", OpenRouterCeiling: "restricted", Routing: builtPinsRouting,
		RegisterDeepSeek: true, RegisterOpenRouter: true,
		DeepSeekMaxTokens: 1000, OpenRouterMaxTokens: 1000,
		MaxAttempts: 2, DeepSeekAttempts: 1, OpenRouterAttempts: 1, MaxCostPerDay: 10,
		OpenRouterModel: builtOpenRouterModel, OpenRouterAPIKeyName: credential.EnvOpenRouterAPIKey,
	}
}

// builtFallbackConfigRaw renders spec. A zero MaxAttempts leaves every attempt limit at its default.
func builtFallbackConfigRaw(spec builtFallbackConfig) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[system]\nroot = \".\"\nallow_net = [\"%s\", \"%s\"]\n\n",
		builtPrimaryHost, builtOpenRouterHost)
	fmt.Fprintf(&b, "[agents]\ndefault_model = %q\n\n", spec.DefaultModel)
	fmt.Fprintf(&b, "[models.deepseek]\nprovider = \"openai-chat\"\nmax_tokens = %d\n\n",
		spec.DeepSeekMaxTokens)
	b.WriteString("[models.deepseek.compatible]\nprofile = \"deepseek\"\n\n")
	fmt.Fprintf(&b, "[models.openrouter]\nprovider = \"openrouter\"\nmodel = %q\nmax_tokens = %d\n\n",
		spec.OpenRouterModel, spec.OpenRouterMaxTokens)
	fmt.Fprintf(&b, "[ai_openrouter]\napi_key_env = %q\n\n", spec.OpenRouterAPIKeyName)
	b.WriteString(spec.Routing)
	b.WriteString("\n[provider_strategy]\n")
	fmt.Fprintf(&b, "fallback_enabled = %t\n\n", spec.FallbackEnabled)
	fmt.Fprintf(&b, "[provider_strategy.fallback_chains]\nbalanced = %s\n\n", spec.Chain)
	b.WriteString("[ai_retry]\nbackoff_base_ms = 100\nretry_after_max_ms = 3000\n")
	if spec.MaxAttempts > 0 {
		fmt.Fprintf(&b, "max_attempts = %d\n\n", spec.MaxAttempts)
		fmt.Fprintf(&b, "[ai_retry.providers.openai-chat]\nmax_attempts = %d\nbackoff_base_ms = 100\n\n",
			spec.DeepSeekAttempts)
		fmt.Fprintf(&b, "[ai_retry.providers.openrouter]\nmax_attempts = %d\nbackoff_base_ms = 100\n\n",
			spec.OpenRouterAttempts)
	}
	fmt.Fprintf(&b, "[rate_limiting]\nmax_cost_per_day = %g\n\n", spec.MaxCostPerDay)
	if spec.RegisterDeepSeek {
		fmt.Fprintf(&b, "[[security.egress.destinations]]\nid = \"deepseek\"\n"+
			"origin = \"https://%s\"\npurposes = [\"generation\"]\nmax_classification = %q\n\n",
			builtPrimaryHost, spec.DeepSeekCeiling)
	}
	if spec.RegisterOpenRouter {
		fmt.Fprintf(&b, "[[security.egress.destinations]]\nid = \"openrouter\"\n"+
			"origin = \"https://%s\"\npurposes = [\"generation\"]\nmax_classification = %q\n\n",
			builtOpenRouterHost, spec.OpenRouterCeiling)
	}
	return b.String()
}

type builtProviderRun struct {
	provider    daemonProvider
	config      schemas.Config
	store       *journalstore.Store
	journalPath string
	logs        *bytes.Buffer
	clock       time.Time
}

func openBuiltProvider(
	t *testing.T, raw string, opts egress.SenderOptions, clock time.Time,
) *builtProviderRun {
	t.Helper()
	decoded, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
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
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	startup := l1.StartupConfig{Config: decoded, Generation: builtProviderGeneration}
	provider, err := openDaemonProviderWithEgress(
		startup, dir, store, logger, func() time.Time { return clock }, opts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
	}
	return &builtProviderRun{
		provider: provider, config: decoded, store: store,
		journalPath: journalPath, logs: logs, clock: clock,
	}
}

func (r *builtProviderRun) rows(t *testing.T) []journalstore.ActivityRow {
	t.Helper()
	return fullJournalRows(t, r.journalPath)
}

func (r *builtProviderRun) usage(t *testing.T) l0.DailyUsage {
	t.Helper()
	day := r.clock.Format(time.DateOnly)
	year, month, date := r.clock.Date()
	start := time.Date(year, month, date, 0, 0, 0, 0, r.clock.Location()).UTC()
	end := time.Date(year, month, date+1, 0, 0, 0, 0, r.clock.Location()).UTC()
	usage, err := r.store.DailyUsage(t.Context(), day, start, end)
	if err != nil {
		t.Fatalf("DailyUsage: %v", err)
	}
	return usage
}

func setupBuiltFallback(
	t *testing.T, spec builtFallbackConfig, deepReply, openReply builtTLSReplyFunc,
) (*builtTLSMux, *builtProviderRun) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, builtTestSecret)
	if spec.OpenRouterAPIKeyName == "" {
		spec.OpenRouterAPIKeyName = credential.EnvOpenRouterAPIKey
	}
	t.Setenv(spec.OpenRouterAPIKeyName, builtTestSecret)
	mux := startBuiltTLSMux(t, deepReply, openReply)
	run := openBuiltProvider(t, builtFallbackConfigRaw(spec), mux.opts, builtFixedClock)
	return mux, run
}

func unsetCredentialEnv(t *testing.T, key string) {
	t.Helper()
	t.Setenv(key, "")
	if err := os.Unsetenv(key); err != nil {
		t.Fatalf("Unsetenv(%s): %v", key, err)
	}
}

func completeBuiltCall(
	t *testing.T, run *builtProviderRun, attemptID, traceID string,
	classification leaf.DataClassification, restriction leaf.RouteRestriction, task string,
) (attempt.ProviderCompletion, error) {
	t.Helper()
	return run.provider.broker.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: attemptID, TraceID: traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: builtFallbackPrompt, Task: task, Classification: classification,
		Restriction: restriction,
	})
}

type builtPermitPayload struct {
	AttemptID        string                  `json:"attempt_id"`
	TraceID          string                  `json:"trace_id"`
	ConfigGeneration string                  `json:"config_generation"`
	DestinationID    string                  `json:"destination_id"`
	Origin           string                  `json:"origin"`
	Purpose          leaf.EgressPurpose      `json:"purpose"`
	Classification   leaf.DataClassification `json:"classification"`
	PayloadBytes     *int                    `json:"payload_bytes"`
	PayloadDigest    string                  `json:"payload_digest"`
	ProviderID       string                  `json:"provider_id"`
	Model            string                  `json:"model"`
	CredentialRef    string                  `json:"credential_ref"`
	Ordinal          int                     `json:"ordinal"`
	CallID           string                  `json:"call_id"`
	Billing          string                  `json:"billing"`
	Profile          string                  `json:"profile"`
	EstimateNUSD     *int64                  `json:"estimate_nusd"`
	BudgetDay        string                  `json:"budget_day"`
	Outcome          string                  `json:"outcome"`
	Reason           leaf.ProviderReason     `json:"reason"`
}

type builtFallbackAttemptPayload struct {
	AttemptID string              `json:"attempt_id"`
	TraceID   string              `json:"trace_id"`
	From      string              `json:"from"`
	To        string              `json:"to"`
	Reason    leaf.ProviderReason `json:"reason"`
	HopIndex  int                 `json:"hop_index"`
	Ordinal   int                 `json:"ordinal"`
}

type builtFallbackSkippedPayload struct {
	AttemptID   string                `json:"attempt_id"`
	TraceID     string                `json:"trace_id"`
	From        string                `json:"from"`
	To          string                `json:"to"`
	Reason      leaf.ProviderReason   `json:"reason"`
	HopIndex    int                   `json:"hop_index"`
	Restriction leaf.RouteRestriction `json:"restriction"`
}

type builtSettlementPayload struct {
	CallID        string `json:"call_id"`
	DestinationID string `json:"destination_id"`
	Outcome       string `json:"outcome"`
	CostNUSD      *int64 `json:"cost_nusd"`
	CostStatus    string `json:"cost_status"`
	CostSource    string `json:"cost_source"`
	ReservedNUSD  *int64 `json:"reserved_nusd"`
}

func builtEgressPayloads(
	t *testing.T, rows []journalstore.ActivityRow, action string,
) []builtPermitPayload {
	t.Helper()
	matched := rowsWithAction(rows, action)
	payloads := make([]builtPermitPayload, 0, len(matched))
	for _, row := range matched {
		payloads = append(payloads, decodePricedPayload[builtPermitPayload](t, row.Payload))
	}
	return payloads
}

func builtPermitPayloads(t *testing.T, rows []journalstore.ActivityRow) []builtPermitPayload {
	t.Helper()
	payloads := builtEgressPayloads(t, rows, daemon.EventEgressAllowed)
	sort.SliceStable(payloads, func(left, right int) bool {
		return payloads[left].Ordinal < payloads[right].Ordinal
	})
	return payloads
}

func builtFallbackAttempts(
	t *testing.T, rows []journalstore.ActivityRow,
) []builtFallbackAttemptPayload {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventProviderFallbackAttempted)
	out := make([]builtFallbackAttemptPayload, 0, len(matched))
	for _, row := range matched {
		out = append(out, decodePricedPayload[builtFallbackAttemptPayload](t, row.Payload))
	}
	return out
}

func builtFallbackSkips(
	t *testing.T, rows []journalstore.ActivityRow,
) []builtFallbackSkippedPayload {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventProviderFallbackSkipped)
	out := make([]builtFallbackSkippedPayload, 0, len(matched))
	for _, row := range matched {
		out = append(out, decodePricedPayload[builtFallbackSkippedPayload](t, row.Payload))
	}
	return out
}

func builtSettlements(t *testing.T, rows []journalstore.ActivityRow) []builtSettlementPayload {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventProviderCallSettled)
	out := make([]builtSettlementPayload, 0, len(matched))
	for _, row := range matched {
		out = append(out, decodePricedPayload[builtSettlementPayload](t, row.Payload))
	}
	return out
}

func builtNormalizedPermits(t *testing.T, rows []journalstore.ActivityRow) []string {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventEgressAllowed)
	out := make([]string, 0, len(matched))
	for _, row := range matched {
		var payload map[string]any
		if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
			t.Fatalf("permit JSON: %v", err)
		}
		delete(payload, "call_id")
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("permit normalize: %v", err)
		}
		out = append(out, string(raw))
	}
	return out
}

// builtSecretLeak names the first place that holds the credential value, or returns an empty string.
// It scans each text column of a row and never returns the content of that place.
func builtSecretLeak(rows []journalstore.ActivityRow, logs, secret string) string {
	for _, row := range rows {
		if strings.Contains(row.ActionType, secret) {
			return "the action type of a row"
		}
		columns := []string{row.ID, row.TraceID, row.Payload, row.Timestamp}
		for _, column := range []*string{row.Actor, row.ActorType, row.AgentRole, row.RunnerKind, row.Target} {
			if column != nil {
				columns = append(columns, *column)
			}
		}
		if slices.ContainsFunc(columns, func(text string) bool { return strings.Contains(text, secret) }) {
			return row.ActionType + " row"
		}
	}
	if strings.Contains(logs, secret) {
		return "logs"
	}
	return ""
}

func assertBuiltNoSecret(t *testing.T, rows []journalstore.ActivityRow, logs string) {
	t.Helper()
	if leak := builtSecretLeak(rows, logs, builtTestSecret); leak != "" {
		t.Fatalf("credential value appeared in %s", leak)
	}
}

type builtPermitWant struct {
	Ordinal       int
	ProviderID    string
	Model         string
	Destination   string
	Origin        string
	CredentialRef string
	Profile       string
}

func assertBuiltPermit(t *testing.T, got builtPermitPayload, want builtPermitWant) {
	t.Helper()
	if got.Ordinal != want.Ordinal || got.ProviderID != want.ProviderID || got.Model != want.Model ||
		got.DestinationID != want.Destination || got.Origin != want.Origin ||
		got.CredentialRef != want.CredentialRef || got.Profile != want.Profile ||
		got.Billing != l0.PaidBilling || got.Outcome != "allowed" ||
		got.EstimateNUSD == nil || *got.EstimateNUSD <= 0 || got.PayloadDigest == "" {
		t.Fatalf("permit = %+v, want %+v", got, want)
	}
}

type builtProviderCall struct {
	completion attempt.ProviderCompletion
	err        error
}

func runBuiltDialFallback(t *testing.T) (*builtTLSMux, *builtProviderRun, builtProviderCall) {
	t.Helper()
	cost := builtOpenRouterCostUSD
	mux, run := setupBuiltFallback(t, defaultBuiltFallbackConfig(),
		func(int, []byte) builtTLSReply {
			return builtCompatibleSuccess(t, builtDeepSeekModel, "primary ok", 10, 5)
		},
		func(int, []byte) builtTLSReply {
			return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
		})
	mux.failDeepSeekDial.Store(true)
	completion, err := completeBuiltCall(
		t, run, "attempt-tls-fallback", "trace-tls-fallback",
		leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
	)
	return mux, run, builtProviderCall{completion: completion, err: err}
}

//nolint:gocognit,gocyclo // The permitted fixture checks permits, fallback rows, settlement and ledger together.
func assertBuiltPermittedFallback(
	t *testing.T, mux *builtTLSMux, run *builtProviderRun, call builtProviderCall,
) []journalstore.ActivityRow {
	t.Helper()
	result, err := call.completion, call.err
	if err != nil || result.Content != builtFallbackSuccessText || result.Model != builtOpenRouterModel {
		t.Fatalf("fallback result = %+v, %v", result, err)
	}
	if mux.deepSeek.count() != 0 || mux.openRouter.count() != 1 {
		t.Fatalf("sends deepseek=%d openrouter=%d, want 0 and 1",
			mux.deepSeek.count(), mux.openRouter.count())
	}
	rows := run.rows(t)
	permits := builtPermitPayloads(t, rows)
	if len(permits) != 2 {
		t.Fatalf("permits = %+v, want two", permits)
	}
	assertBuiltPermit(t, permits[0], builtPermitWant{
		Ordinal: 1, ProviderID: builtDeepSeekProviderID, Model: builtDeepSeekModel,
		Destination: "deepseek", Origin: "https://" + builtPrimaryHost,
		CredentialRef: credential.EnvDeepSeekAPIKey, Profile: string(schemas.CompatibleProfileDeepSeek),
	})
	assertBuiltPermit(t, permits[1], builtPermitWant{
		Ordinal: 2, ProviderID: builtOpenRouterProvider, Model: builtOpenRouterModel,
		Destination: "openrouter", Origin: l0.OpenRouterOrigin,
		CredentialRef: credential.EnvOpenRouterAPIKey, Profile: string(schemas.CompatibleProfileOpenRouter),
	})
	attempts := builtFallbackAttempts(t, rows)
	if len(attempts) != 1 || attempts[0].From != builtDeepSeekProviderID ||
		attempts[0].To != builtOpenRouterProvider || attempts[0].Reason != leaf.ProviderErrorReason ||
		attempts[0].HopIndex != 1 || attempts[0].Ordinal != 2 {
		t.Fatalf("fallback attempts = %+v", attempts)
	}
	if skips := builtFallbackSkips(t, rows); len(skips) != 0 {
		t.Fatalf("fallback skips = %+v, want none", skips)
	}
	settlements := builtSettlements(t, rows)
	var released, charged bool
	for _, settlement := range settlements {
		if settlement.Outcome == l0.SettlementReleased && settlement.CostNUSD != nil &&
			*settlement.CostNUSD == 0 {
			released = true
		}
		if settlement.Outcome == l0.SettlementCharged && settlement.CostNUSD != nil &&
			*settlement.CostNUSD == builtOpenRouterCostNUSD &&
			settlement.CostSource == l0.UsageCostSourceProviderReported &&
			settlement.DestinationID == "openrouter" && settlement.ReservedNUSD != nil &&
			*settlement.ReservedNUSD > 0 {
			charged = true
		}
	}
	if len(settlements) != 2 || !released || !charged {
		t.Fatalf("settlements = %+v, want released primary and charged fallback", settlements)
	}
	usage := run.usage(t)
	if usage.ChargedNUSD != builtOpenRouterCostNUSD || usage.UnknownCalls != 0 ||
		len(usage.Unresolved) != 0 || usage.ForDestination("openrouter").ChargedNUSD != builtOpenRouterCostNUSD {
		t.Fatalf("usage = %+v, want charged %d on openrouter", usage, builtOpenRouterCostNUSD)
	}
	assertBuiltNoSecret(t, rows, run.logs.String())
	return rows
}

//nolint:gocognit,gocyclo // The fixture matrix checks each permitted and prohibited fallback case.
func assertBuiltFallbackTLSFixture(t *testing.T) {
	t.Helper()
	t.Run("pre-send dial failure falls back once with deterministic permits and totals",
		func(t *testing.T) {
			firstMux, firstRun, firstCall := runBuiltDialFallback(t)
			firstRows := assertBuiltPermittedFallback(t, firstMux, firstRun, firstCall)
			secondMux, secondRun, secondCall := runBuiltDialFallback(t)
			secondRows := assertBuiltPermittedFallback(t, secondMux, secondRun, secondCall)
			if !reflect.DeepEqual(builtNormalizedPermits(t, firstRows), builtNormalizedPermits(t, secondRows)) {
				t.Fatalf("repeated permits differ:\nfirst=%v\nsecond=%v",
					builtNormalizedPermits(t, firstRows), builtNormalizedPermits(t, secondRows))
			}
			firstUsage, secondUsage := firstRun.usage(t), secondRun.usage(t)
			if !reflect.DeepEqual(firstUsage, secondUsage) {
				t.Fatalf("repeated ledger totals differ: first=%+v second=%+v", firstUsage, secondUsage)
			}
		})
	t.Run("429 after retries falls back once", func(t *testing.T) {
		spec := defaultBuiltFallbackConfig()
		spec.MaxAttempts, spec.DeepSeekAttempts, spec.OpenRouterAttempts = 3, 2, 1
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, spec,
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		result, err := completeBuiltCall(
			t, run, "attempt-tls-429", "trace-tls-429",
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if err != nil || result.Content != builtFallbackSuccessText {
			t.Fatalf("429 fallback result = %+v, %v", result, err)
		}
		if mux.deepSeek.count() != 2 || mux.openRouter.count() != 1 {
			t.Fatalf("sends deepseek=%d openrouter=%d, want 2 and 1",
				mux.deepSeek.count(), mux.openRouter.count())
		}
		rows := run.rows(t)
		permits := builtPermitPayloads(t, rows)
		ordinals := make([]int, 0, len(permits))
		for _, permit := range permits {
			ordinals = append(ordinals, permit.Ordinal)
		}
		if len(permits) != 3 || !reflect.DeepEqual(ordinals, []int{1, 2, 3}) ||
			permits[1].ProviderID != builtDeepSeekProviderID ||
			permits[2].ProviderID != builtOpenRouterProvider {
			t.Fatalf("429 permits = %+v", permits)
		}
		attempts := builtFallbackAttempts(t, rows)
		if len(attempts) != 1 || attempts[0].From != builtDeepSeekProviderID ||
			attempts[0].To != builtOpenRouterProvider || attempts[0].Reason != leaf.ProviderErrorReason ||
			attempts[0].Ordinal != 3 {
			t.Fatalf("429 fallback attempts = %+v", attempts)
		}
		assertBuiltNoSecret(t, rows, run.logs.String())
	})
	t.Run("budget exhaustion at the last hop sends no fallback permit", func(t *testing.T) {
		spec := defaultBuiltFallbackConfig()
		spec.DeepSeekMaxTokens = 100
		spec.OpenRouterMaxTokens = 50_000
		spec.MaxCostPerDay = 0.01
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, spec,
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusInternalServerError} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		mux.failDeepSeekDial.Store(true)
		_, err := completeBuiltCall(
			t, run, "attempt-tls-budget", "trace-tls-budget",
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderFallbackBudget {
			t.Fatalf("budget hop error = %v, want fallback_budget", err)
		}
		if mux.deepSeek.count() != 0 || mux.openRouter.count() != 0 {
			t.Fatalf("budget hop sends deepseek=%d openrouter=%d",
				mux.deepSeek.count(), mux.openRouter.count())
		}
		rows := run.rows(t)
		if permits := builtPermitPayloads(t, rows); len(permits) != 1 || permits[0].Ordinal != 1 {
			t.Fatalf("budget permits = %+v, want only primary", permits)
		}
		skips := builtFallbackSkips(t, rows)
		if len(skips) != 1 || skips[0].Reason != leaf.ProviderFallbackBudget ||
			skips[0].To != builtOpenRouterProvider || skips[0].HopIndex != 1 {
			t.Fatalf("budget skips = %+v", skips)
		}
		if attempts := builtFallbackAttempts(t, rows); len(attempts) != 0 {
			t.Fatalf("budget attempts = %+v, want none", attempts)
		}
	})
	t.Run("prohibited downgrade sends zero extra sends", func(t *testing.T) {
		spec := defaultBuiltFallbackConfig()
		spec.OpenRouterCeiling = "internal"
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, spec,
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		mux.failDeepSeekDial.Store(true)
		_, err := completeBuiltCall(
			t, run, "attempt-tls-downgrade", "trace-tls-downgrade",
			leaf.DataClassificationRestricted, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderFallbackPolicyDowngrade {
			t.Fatalf("downgrade error = %v, want fallback_policy_downgrade", err)
		}
		if mux.openRouter.count() != 0 {
			t.Fatalf("downgrade sent %d fallback requests", mux.openRouter.count())
		}
		rows := run.rows(t)
		if permits := builtPermitPayloads(t, rows); len(permits) != 1 || permits[0].Ordinal != 1 {
			t.Fatalf("downgrade permits = %+v, want only primary", permits)
		}
		skips := builtFallbackSkips(t, rows)
		if len(skips) != 1 || skips[0].Reason != leaf.ProviderFallbackPolicyDowngrade ||
			skips[0].To != builtOpenRouterProvider {
			t.Fatalf("downgrade skips = %+v", skips)
		}
	})
	t.Run("restricted missing pins sends zero extra sends", func(t *testing.T) {
		spec := defaultBuiltFallbackConfig()
		spec.Routing = ""
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, spec,
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		mux.failDeepSeekDial.Store(true)
		_, err := completeBuiltCall(
			t, run, "attempt-tls-restricted", "trace-tls-restricted",
			leaf.DataClassificationRestricted, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderFallbackPrivacyUnenforceable {
			t.Fatalf("restricted missing pin error = %v, want fallback_privacy_unenforceable", err)
		}
		if mux.openRouter.count() != 0 {
			t.Fatalf("restricted missing pin sent %d fallback requests", mux.openRouter.count())
		}
		rows := run.rows(t)
		if permits := builtPermitPayloads(t, rows); len(permits) != 1 {
			t.Fatalf("restricted missing pin permits = %+v, want only primary", permits)
		}
		skips := builtFallbackSkips(t, rows)
		if len(skips) != 1 || skips[0].Reason != leaf.ProviderFallbackPrivacyUnenforceable ||
			skips[0].To != builtOpenRouterProvider {
			t.Fatalf("restricted missing pin skips = %+v", skips)
		}
	})
	t.Run("tool round sends zero extra sends", func(t *testing.T) {
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, defaultBuiltFallbackConfig(),
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		mux.failDeepSeekDial.Store(true)
		_, err := run.provider.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
			AttemptID: "attempt-tls-round", TraceID: "trace-tls-round",
			Mode: attempt.WorkerModeSandboxed, Task: daemon.AttemptTaskPlan,
			Classification: leaf.DataClassificationInternal,
			Request:        l0.ProviderRoundRequest{Prompt: builtFallbackPrompt},
		})
		if budgetReason(err) != leaf.ProviderErrorReason {
			t.Fatalf("tool round error = %v, want provider_error", err)
		}
		if mux.openRouter.count() != 0 {
			t.Fatalf("tool round sent %d fallback requests", mux.openRouter.count())
		}
		rows := run.rows(t)
		if permits := builtPermitPayloads(t, rows); len(permits) != 1 {
			t.Fatalf("tool round permits = %+v, want only primary", permits)
		}
		skips := builtFallbackSkips(t, rows)
		if len(skips) != 1 || skips[0].Reason != leaf.ProviderContentRestrictedToRoute ||
			skips[0].Restriction != leaf.RouteRestrictionPlanningToolRound {
			t.Fatalf("tool round skips = %+v", skips)
		}
	})
	t.Run("unknown restriction sends zero sends", func(t *testing.T) {
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, defaultBuiltFallbackConfig(),
			func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		_, err := completeBuiltCall(
			t, run, "attempt-tls-unknown", "trace-tls-unknown",
			leaf.DataClassificationInternal, leaf.RouteRestriction("unknown"), daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderScopeDenied {
			t.Fatalf("unknown restriction error = %v, want scope_denied", err)
		}
		if mux.deepSeek.count() != 0 || mux.openRouter.count() != 0 {
			t.Fatalf("unknown restriction sends deepseek=%d openrouter=%d",
				mux.deepSeek.count(), mux.openRouter.count())
		}
		rows := run.rows(t)
		if len(builtPermitPayloads(t, rows)) != 0 || len(builtFallbackAttempts(t, rows)) != 0 ||
			len(builtFallbackSkips(t, rows)) != 0 {
			t.Fatal("unknown restriction journaled a permit, attempt or skip")
		}
	})
	t.Run("unknown outcome sends zero extra sends", func(t *testing.T) {
		cost := builtOpenRouterCostUSD
		mux, run := setupBuiltFallback(t, defaultBuiltFallbackConfig(),
			func(int, []byte) builtTLSReply { return builtTLSReply{abort: true} },
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
			})
		_, err := completeBuiltCall(
			t, run, "attempt-tls-outcome", "trace-tls-outcome",
			leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
		)
		if budgetReason(err) != leaf.ProviderOutcomeUnknown {
			t.Fatalf("unknown outcome error = %v, want outcome_unknown", err)
		}
		if mux.deepSeek.count() != 1 || mux.openRouter.count() != 0 {
			t.Fatalf("unknown outcome sends deepseek=%d openrouter=%d",
				mux.deepSeek.count(), mux.openRouter.count())
		}
		rows := run.rows(t)
		if permits := builtPermitPayloads(t, rows); len(permits) != 1 {
			t.Fatalf("unknown outcome permits = %+v, want only primary", permits)
		}
		if attempts := builtFallbackAttempts(t, rows); len(attempts) != 0 {
			t.Fatalf("unknown outcome attempts = %+v", attempts)
		}
	})
}

type builtRawReply struct {
	status int
	closed bool
}

func sendBuiltRawRequest(t *testing.T, host *builtTLSHost, config *tls.Config, raw string) builtRawReply {
	t.Helper()
	dialer := &tls.Dialer{Config: config}
	conn, err := dialer.DialContext(t.Context(), "tcp", host.addr)
	if err != nil {
		t.Fatalf("dial test server: %v", err)
	}
	defer func() { _ = conn.Close() }()
	if _, err = io.WriteString(conn, raw); err != nil {
		t.Fatalf("write request: %v", err)
	}
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	defer func() { _ = response.Body.Close() }()
	return builtRawReply{status: response.StatusCode, closed: response.Close}
}

func builtRawRequest(authorization, bodyHeaders, body string) string {
	return "POST / HTTP/1.1\r\nHost: " + builtPrimaryHost + "\r\nAuthorization: " + authorization +
		"\r\n" + bodyHeaders + "\r\n\r\n" + body
}

func assertBuiltHandshakeRefused(t *testing.T, host *builtTLSHost, config *tls.Config) {
	t.Helper()
	dialer := &tls.Dialer{Config: config}
	if conn, err := dialer.DialContext(t.Context(), "tcp", host.addr); err == nil {
		_ = conn.Close()
		t.Fatal("handshake with the wrong server name succeeded")
	}
}

// assertBuiltRequestRejected sends raw and expects a 400 reply. An empty raw expects that the client
// refuses the handshake.
func assertBuiltRequestRejected(t *testing.T, host *builtTLSHost, config *tls.Config, raw string) {
	t.Helper()
	if raw == "" {
		assertBuiltHandshakeRefused(t, host, config)
		return
	}
	misrouted := config.ServerName != host.host
	config.InsecureSkipVerify = misrouted
	reply := sendBuiltRawRequest(t, host, config, raw)
	if reply.status != http.StatusBadRequest {
		t.Fatalf("rejected request status = %d, want %d", reply.status, http.StatusBadRequest)
	}
	if misrouted && !reply.closed {
		t.Fatal("connection with the wrong server name stays open for uncounted requests")
	}
}

func TestBuiltTLSHostCountsRejectedRequests(t *testing.T) {
	t.Parallel()
	const (
		validAuth   = "Bearer " + builtTestSecret
		plainBody   = "Content-Length: 2"
		chunkedBody = "Transfer-Encoding: chunked"
		wrongHost   = "wrong.example"
	)
	valid := builtRawRequest(validAuth, plainBody, "ok")
	for _, tc := range []struct {
		name       string
		serverName string
		raw        string
	}{
		{"wrong authorization", builtPrimaryHost, builtRawRequest("Bearer wrong", plainBody, "ok")},
		{"unreadable body", builtPrimaryHost, builtRawRequest(validAuth, chunkedBody, "not-a-chunk\r\n")},
		{"wrong server name", wrongHost, valid},
		{"server name refused by the client handshake", wrongHost, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			roots := x509.NewCertPool()
			var lastCall atomic.Int64
			host := startBuiltTLSHost(t, builtPrimaryHost, func(call int, _ []byte) builtTLSReply {
				lastCall.Store(int64(call))
				return builtTLSReply{}
			}, roots)
			config := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: tc.serverName}
			assertBuiltRequestRejected(t, host, config, tc.raw)
			if host.count() != 1 || host.accepted() != 0 || lastCall.Load() != 0 {
				t.Fatalf("rejected request count = %d with %d accepted, want 1 and 0",
					host.count(), host.accepted())
			}
			accepted := &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots, ServerName: builtPrimaryHost}
			if reply := sendBuiltRawRequest(t, host, accepted, valid); reply.status != http.StatusOK {
				t.Fatalf("accepted request status = %d, want %d", reply.status, http.StatusOK)
			}
			if host.count() != 2 || host.firstBody() != "ok" || lastCall.Load() != 1 {
				t.Fatalf("after one accepted request count = %d, reply call = %d, want 2 and 1",
					host.count(), lastCall.Load())
			}
		})
	}
}

func appendBuiltJournalRows(t *testing.T, store *journalstore.Store, prefix, payload string, count int) {
	t.Helper()
	inputs := make([]l1.JournalInput, 0, count)
	for index := range count {
		inputs = append(inputs, l1.JournalInput{
			ID: fmt.Sprintf("%s-%d", prefix, index), TraceID: "trace-journal-scan", Actor: "daemon",
			ActionType: prefix, Payload: []byte(payload), Timestamp: builtFixedClock,
		})
	}
	if _, err := store.AppendInputs(t.Context(), inputs); err != nil {
		t.Fatalf("AppendInputs: %v", err)
	}
}

// TestBuiltSecretLeakScansEachTextColumn plants the credential value in each text field of a row, so a
// new column that the scan does not read fails here.
func TestBuiltSecretLeakScansEachTextColumn(t *testing.T) {
	t.Parallel()
	const action = "fixture.row"
	clean := journalstore.ActivityRow{ID: "row-1", TraceID: "trace-1", ActionType: action, Payload: "{}"}
	if leak := builtSecretLeak([]journalstore.ActivityRow{clean}, "clean log", builtTestSecret); leak != "" {
		t.Fatalf("clean row and log reported a leak in %q", leak)
	}
	if leak := builtSecretLeak(nil, "log "+builtTestSecret, builtTestSecret); leak != "logs" {
		t.Fatalf("log leak = %q, want logs", leak)
	}
	planted := "before " + builtTestSecret + " after"
	columns := 0
	for index, field := range reflect.VisibleFields(reflect.TypeFor[journalstore.ActivityRow]()) {
		row := clean
		value := reflect.ValueOf(&row).Elem().Field(index)
		switch value.Interface().(type) {
		case string:
			value.SetString(planted)
		case *string:
			value.Set(reflect.ValueOf(&planted))
		default:
			continue
		}
		columns++
		leak := builtSecretLeak([]journalstore.ActivityRow{clean, row}, "", builtTestSecret)
		if leak == "" || strings.Contains(leak, builtTestSecret) {
			t.Errorf("leak in column %s = %q, want a place name without the value", field.Name, leak)
		}
	}
	if columns == 0 {
		t.Fatal("no text column was checked")
	}
}

func TestBuiltProviderRowsScanFullJournal(t *testing.T) {
	const oldestAction, fillerAction = "fixture.oldest", "fixture.filler"
	unsetSelectionEnv(t)
	run := openBuiltProvider(t, builtFallbackConfigRaw(defaultBuiltFallbackConfig()),
		egress.SenderOptions{}, builtFixedClock)
	appendBuiltJournalRows(t, run.store, oldestAction, `{"value":"`+builtTestSecret+`"}`, 1)
	appendBuiltJournalRows(t, run.store, fillerAction, `{}`, journalstore.DefaultListLimit)

	rows := run.rows(t)
	if got := rowsWithAction(rows, fillerAction); len(got) != journalstore.DefaultListLimit {
		t.Fatalf("filler rows = %d, want %d", len(got), journalstore.DefaultListLimit)
	}
	if got := rows[len(rows)-1].ActionType; got != oldestAction {
		t.Fatalf("last listed row = %s, want %s", got, oldestAction)
	}
	if leak := builtSecretLeak(rows, "", builtTestSecret); leak != oldestAction+" row" {
		t.Fatalf("secret scan result = %q, want the %s row", leak, oldestAction)
	}

	appendBuiltJournalRows(t, run.store, "fixture.overflow", `{}`, journalstore.MaxListLimit-len(rows))
	overflow, err := listFullJournal(t.Context(), run.journalPath)
	if err == nil {
		t.Fatalf("scan at the list limit returned %d rows, want a truncation error", len(overflow))
	}
	if !strings.Contains(err.Error(), "reached the limit") {
		t.Fatalf("scan at the list limit failed for another reason: %v", err)
	}
}

func TestInProcessFallbackTLSFixture(t *testing.T) {
	assertBuiltFallbackTLSFixture(t)
}

// TestBuiltBinaryDaemonFallbackCutover runs the compiled exaix daemon and submits requests with exactl.
// The daemon has no test seam for its provider egress, so the test runs again in its own user, network
// and mount namespaces. There the provider names resolve to local TLS servers on public addresses.
// The binary has the exaix_fakeoci build tag, which changes only the directory of the podman program.
func TestBuiltBinaryDaemonFallbackCutover(t *testing.T) {
	failRequiredCutoverSkip(t)
	if os.Getenv(cutoverChildEnv) == "" {
		t.Parallel()
		runCutoverInNamespace(t)
		return
	}
	prepareCutoverNetwork(t)
	t.Run("failed and cooled primary completes each plan through one fallback", assertCutoverFallback)
	t.Run("open primary circuit falls back before send", assertCutoverCircuit)
	t.Run("primary circuit open after an auth error refuses", assertCutoverAuthCircuit)
	t.Run("default gates complete through the fallback", assertCutoverDefaultGates)
	t.Run("portal content never falls back", assertCutoverPortalContent)
	t.Run("planning tool round never falls back", assertCutoverToolRound)
	t.Run("restricted request carries the forced privacy fields", assertCutoverForcedPrivacy)
	t.Run("restricted request without a pin is refused", assertCutoverPrivacyRefusal)
	t.Run("long Retry-After leaves the attempt to the fallback", assertCutoverLongRetryAfter)
	t.Run("dropped primary connections fall back", assertCutoverDroppedConnections)
	t.Run("stalled primary handshake falls back", assertCutoverStalledHandshake)
}

//nolint:gocyclo // The restricted test checks the tool round, portal content and unrestricted call together.
func TestInProcessRestrictedToolRoundSendsZeroFallback(t *testing.T) {
	cost := builtOpenRouterCostUSD
	mux, run := setupBuiltFallback(t, defaultBuiltFallbackConfig(),
		func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusTooManyRequests} },
		func(int, []byte) builtTLSReply {
			return builtOpenRouterSuccess(t, builtOpenRouterModel, builtFallbackSuccessText, 10, 5, &cost)
		})
	mux.failDeepSeekDial.Store(true)
	_, roundErr := run.provider.broker.CompleteRound(t.Context(), daemon.AdmittedRound{
		AttemptID: "attempt-restricted-round", TraceID: "trace-restricted-round",
		Mode: attempt.WorkerModeSandboxed, Task: daemon.AttemptTaskPlan,
		Classification: leaf.DataClassificationInternal,
		Request:        l0.ProviderRoundRequest{Prompt: builtFallbackPrompt},
	})
	if budgetReason(roundErr) != leaf.ProviderErrorReason || mux.openRouter.count() != 0 {
		t.Fatalf("tool round error=%v fallback sends=%d", roundErr, mux.openRouter.count())
	}
	_, portalErr := completeBuiltCall(
		t, run, "attempt-portal-content", "trace-portal-content",
		leaf.DataClassificationInternal, leaf.RouteRestrictionPortalContent, daemon.AttemptTaskPlan,
	)
	if budgetReason(portalErr) != leaf.ProviderErrorReason || mux.openRouter.count() != 0 {
		t.Fatalf("portal content error=%v fallback sends=%d", portalErr, mux.openRouter.count())
	}
	rows := run.rows(t)
	skips := builtFallbackSkips(t, rows)
	if len(skips) != 2 {
		t.Fatalf("restricted skips = %+v, want two", skips)
	}
	byRestriction := map[leaf.RouteRestriction]builtFallbackSkippedPayload{}
	for _, skip := range skips {
		byRestriction[skip.Restriction] = skip
	}
	for _, restriction := range []leaf.RouteRestriction{
		leaf.RouteRestrictionPlanningToolRound, leaf.RouteRestrictionPortalContent,
	} {
		skip, ok := byRestriction[restriction]
		if !ok || skip.Reason != leaf.ProviderContentRestrictedToRoute ||
			skip.From != builtDeepSeekProviderID || skip.To != builtOpenRouterProvider {
			t.Fatalf("restricted skip for %s = %+v (ok=%t)", restriction, skip, ok)
		}
	}
	result, err := completeBuiltCall(
		t, run, "attempt-unrestricted", "trace-unrestricted",
		leaf.DataClassificationInternal, leaf.RouteRestrictionNone, daemon.AttemptTaskPlan,
	)
	if err != nil || result.Content != builtFallbackSuccessText || mux.openRouter.count() != 1 {
		t.Fatalf("unrestricted fallback result=%+v err=%v sends=%d",
			result, err, mux.openRouter.count())
	}
	rows = run.rows(t)
	if got := builtFallbackAttempts(t, rows); len(got) != 1 || got[0].To != builtOpenRouterProvider ||
		got[0].Ordinal != 2 {
		t.Fatalf("unrestricted fallback attempts = %+v", got)
	}
	assertBuiltNoSecret(t, rows, run.logs.String())
}

type fallbackCmdSender struct {
	mu    sync.Mutex
	calls []broker.EgressPermit
}

func (s *fallbackCmdSender) Send(
	_ context.Context, permit broker.EgressPermit, _ time.Duration,
) (daemon.ProviderHTTPResult, error) {
	s.mu.Lock()
	s.calls = append(s.calls, permit)
	s.mu.Unlock()
	if permit.Route().Model == "deepseek-flash" {
		return daemon.ProviderHTTPResult{}, &daemon.ProviderSendError{
			Reason: leaf.ProviderErrorReason, Stage: daemon.ProviderSendStageDial,
		}
	}
	return daemon.ProviderHTTPResult{
		StatusCode: 200, Stage: daemon.ProviderSendStagePostWrite,
		Result: l0.CompatibleChatResult{
			Model: permit.Route().Model, Content: "fallback ok", FinishReason: leaf.ProviderFinishStop,
			Usage: l0.CompatibleChatUsage{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15},
		},
	}, nil
}

func (s *fallbackCmdSender) CredentialAvailable(context.Context, string) bool { return true }

func (s *fallbackCmdSender) SendRound(
	context.Context, broker.EgressPermit,
) (daemon.ProviderRoundHTTPResult, error) {
	return daemon.ProviderRoundHTTPResult{}, errors.New("unexpected SendRound")
}

func (s *fallbackCmdSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.calls)
}

func fallbackCmdConfigRaw(enabled bool, defaultModel, chain string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["api.deepseek.com", "openrouter.ai"]

[agents]
default_model = %q

[models.deepseek]
provider = "openai-chat"
max_tokens = 50000

[models.deepseek.compatible]
profile = "deepseek"

[models.openrouter]
provider = "openrouter"
model = "openai/gpt-4o-mini"
max_tokens = 50000

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"

[ai_openrouter.routing.provider]
only = ["openai"]
order = ["openai"]

[provider_strategy]
fallback_enabled = %t

[provider_strategy.fallback_chains]
balanced = %s

[ai_retry]
max_attempts = 3
[ai_retry.providers.openai-chat]
max_attempts = 1
backoff_base_ms = 100

[rate_limiting]
max_cost_per_day = 1000

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "restricted"

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, defaultModel, enabled, chain)
}

func newFallbackCmdBroker(
	t *testing.T, cfg schemas.Config, sender *fallbackCmdSender,
) daemon.ProviderBroker {
	t.Helper()
	store, err := journalstore.Open(filepath.Join(t.TempDir(), "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatalf("journalstore.Open: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.EnsureSchema(t.Context()); err != nil {
		t.Fatalf("EnsureSchema: %v", err)
	}
	env := l0.NewSelectionEnv(func(string) (string, bool) { return "", false })
	plan, err := l0.ResolveProviderRoutePlan(cfg, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	selection := l0.PrimarySelection(plan, cfg.AI, env)
	nextID := 0
	provider, err := daemon.NewProviderBroker(daemon.ProviderConfig{
		Config: cfg, ConfigGeneration: "cfg-1", Sender: sender, Journal: store, Usage: store.DailyUsage,
		Clock: func() time.Time { return time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC) },
		NewID: func() (string, error) {
			nextID++
			return fmt.Sprintf("row-%d", nextID), nil
		},
		Logger: slog.New(slog.DiscardHandler), RoutePlan: plan, Selection: selection,
	})
	if err != nil {
		t.Fatalf("NewProviderBroker: %v", err)
	}
	return provider
}

//nolint:gocognit,gocyclo // The config test checks the two-hop, one-hop and disabled chain cases together.
func TestRealConfigFallbackEnabled(t *testing.T) {
	t.Parallel()

	t.Run("two-hop chain changes route and falls back once", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(true, "balanced", "[\"deepseek\", \"openrouter\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		result, err := provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-1", TraceID: "cmd-fallback-trace-1",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		if err != nil || result.Content != "fallback ok" {
			t.Fatalf("Complete = %+v, %v", result, err)
		}
		if sender.count() != 2 || sender.calls[0].Route().Model != "deepseek-flash" ||
			sender.calls[1].Route().Model != "openai/gpt-4o-mini" ||
			sender.calls[0].Route().ProviderID == sender.calls[1].Route().ProviderID {
			t.Fatalf("fallback routes = %d calls %+v", sender.count(), sender.calls)
		}
	})

	t.Run("one-hop chain sends once", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(true, "balanced", "[\"deepseek\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-2", TraceID: "cmd-fallback-trace-2",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderErrorReason ||
			sender.count() != 1 {
			t.Fatalf("one-hop failure = %v, sends=%d", err, sender.count())
		}
	})

	t.Run("fallback disabled does not send again", func(t *testing.T) {
		t.Parallel()
		raw := fallbackCmdConfigRaw(false, "deepseek", "[\"deepseek\", \"openrouter\"]")
		cfg, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
		if err != nil {
			t.Fatalf("DecodeConfig: %v", err)
		}
		sender := &fallbackCmdSender{}
		provider := newFallbackCmdBroker(t, cfg, sender)
		_, err = provider.Complete(t.Context(), daemon.AdmittedCompletion{
			AttemptID: "cmd-fallback-3", TraceID: "cmd-fallback-trace-3",
			Mode: attempt.WorkerModeSandboxed, Prompt: "summarize fixture",
		})
		var providerErr *attempt.ProviderError
		if !errors.As(err, &providerErr) || providerErr.Reason() != leaf.ProviderErrorReason ||
			sender.count() != 1 {
			t.Fatalf("disabled fallback failure = %v, sends=%d", err, sender.count())
		}
	})
}
