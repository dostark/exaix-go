//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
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
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	openRouterPromptText = "price this openrouter completion"
	openRouterRepeats    = 2
)

type openRouterConfigSpec struct {
	APIKeyEnv     string
	AllowNet      bool
	Registered    bool
	Routing       string
	MaxTokens     int
	MaxCostPerDay float64
}

func openRouterConfigFromSpec(spec openRouterConfigSpec) string {
	var b strings.Builder
	b.WriteString("[system]\nroot = \".\"\n")
	if spec.AllowNet {
		b.WriteString("allow_net = [\"openrouter.ai\"]\n")
	}
	b.WriteString("[ai]\nprovider = \"openrouter\"\n")
	if spec.MaxTokens > 0 {
		fmt.Fprintf(&b, "max_tokens = %d\n", spec.MaxTokens)
	}
	b.WriteString("[ai_openrouter]\n")
	fmt.Fprintf(&b, "api_key_env = %q\n", spec.APIKeyEnv)
	b.WriteString(spec.Routing)
	if spec.MaxCostPerDay > 0 {
		fmt.Fprintf(&b, "[rate_limiting]\nmax_cost_per_day = %g\n", spec.MaxCostPerDay)
	}
	if spec.Registered {
		b.WriteString("[[security.egress.destinations]]\nid = \"openrouter\"\norigin = \"https://openrouter.ai\"\n" +
			"purposes = [\"generation\"]\nmax_classification = \"internal\"\n")
	}
	return b.String()
}

type openRouterDaemonResult struct {
	rows       []journalstore.ActivityRow
	completion attempt.ProviderCompletion
	err        error
	logs       string
}

func runOpenRouterThroughDaemon(
	t *testing.T, rawConfig string, senderOpts egress.SenderOptions, call daemon.AdmittedCompletion,
) openRouterDaemonResult {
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
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	startup := l1.StartupConfig{Config: decoded, Generation: "openrouter-gen-1"}
	provider, err := openDaemonProviderWithEgress(
		startup, dir, 0, store, logger, time.Now, senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
	}
	call = completeOpenRouterCall(t, call)
	completion, completeErr := provider.broker.Complete(t.Context(), call)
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
	return openRouterDaemonResult{rows: rows, completion: completion, err: completeErr, logs: logs.String()}
}

func completeOpenRouterCall(t *testing.T, call daemon.AdmittedCompletion) daemon.AdmittedCompletion {
	t.Helper()
	if call.AttemptID == "" {
		call.AttemptID = "attempt-openrouter"
	}
	if call.TraceID == "" {
		traceID, err := newUUIDv4()
		if err != nil {
			t.Fatal(err)
		}
		call.TraceID = traceID
	}
	if call.Mode == "" {
		call.Mode = attempt.WorkerModeSandboxed
	}
	if call.Prompt == "" {
		call.Prompt = openRouterPromptText
	}
	if call.Task == "" {
		call.Task = daemon.AttemptTaskComplete
	}
	return call
}

func TestBuiltBinaryPlansWithOpenRouter(t *testing.T) {
	t.Run("openrouter route", assertOpenRouterBuiltPlan)
	t.Run("compatible routes unchanged", func(t *testing.T) {
		t.Run("local-test", assertLocalCompatibleBuiltRoute)
		t.Run("deepseek", assertDeepSeekCompatibleBuiltRoute)
		t.Run("openai-chat", assertOpenAIChatCompatibleBuiltRoute)
	})
}

func assertOpenRouterBuiltPlan(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	const apiKeyEnv = "MY_OPENROUTER_KEY"
	t.Setenv(apiKeyEnv, pricingTestSecret)
	ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
	raw := openRouterConfigFromSpec(openRouterConfigSpec{
		APIKeyEnv: apiKeyEnv, AllowNet: true, Registered: true,
	})
	res := runOpenRouterThroughDaemon(
		t, raw, ps.senderOpts,
		daemon.AdmittedCompletion{Task: daemon.AttemptTaskPlan, Prompt: "plan openrouter"},
	)
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("openrouter completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
	if ps.lastReqModel.Load() != "openai/gpt-4o-mini" {
		t.Fatalf("openrouter request model = %v", ps.lastReqModel.Load())
	}
	var allowed *journalstore.ActivityRow
	for i := range res.rows {
		if strings.Contains(res.rows[i].Payload, pricingTestSecret) {
			t.Fatal("openrouter key appeared in journal row")
		}
		if res.rows[i].ActionType == daemon.EventEgressAllowed {
			allowed = &res.rows[i]
		}
	}
	if strings.Contains(res.logs, pricingTestSecret) {
		t.Fatal("openrouter key appeared in logs")
	}
	if allowed == nil {
		t.Fatal("openrouter call did not journal an allowed permit")
	}
	var payload struct {
		ProviderID    string `json:"provider_id"`
		CredentialRef string `json:"credential_ref"`
		Origin        string `json:"origin"`
		Billing       string `json:"billing"`
	}
	if err := json.Unmarshal([]byte(allowed.Payload), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.ProviderID != "openrouter-openai/gpt-4o-mini" || payload.CredentialRef != apiKeyEnv ||
		payload.Origin != l0.OpenRouterOrigin || payload.Billing != l0.PaidBilling {
		t.Fatalf("allowed permit payload = %+v", payload)
	}
}

func assertLocalCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvCompatTestAPIKey, pricingTestSecret)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+pricingTestSecret {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(pricingCompletionJSON("compat-fixture-v1", 10, 5, 0)))
	}))
	t.Cleanup(srv.Close)
	res := runOpenRouterThroughDaemon(t, localRealConfig(srv.URL), egress.SenderOptions{}, daemon.AdmittedCompletion{})
	if res.err != nil || res.completion.Content != "priced ok" || hits.Load() != 1 {
		t.Fatalf("local-test completion = %+v, %v, hits=%d", res.completion, res.err, hits.Load())
	}
}

func assertDeepSeekCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, pricingTestSecret)
	ps := startDeepSeekPricingTLS(t, pricingCompletionJSON("deepseek-flash", 10, 5, 0))
	res := runOpenRouterThroughDaemon(
		t, deepSeekRealConfig("provider = \"openai-chat\"\n", ""), ps.senderOpts,
		daemon.AdmittedCompletion{},
	)
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("deepseek completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
}

func assertOpenAIChatCompatibleBuiltRoute(t *testing.T) {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvOpenAIAPIKey, pricingTestSecret)
	ps := startPinnedPricingTLS(t, "api.openai.com", pricingCompletionJSON("gpt-6-luna", 10, 5, 0))
	raw := "[system]\nroot = \".\"\nallow_net = [\"api.openai.com\"]\n" +
		"[ai]\nprovider = \"openai-chat\"\nmodel = \"gpt-6-luna\"\n" +
		"[ai.compatible]\nprofile = \"openai\"\n" +
		"[[security.egress.destinations]]\nid = \"openai\"\norigin = \"https://api.openai.com\"\n" +
		"purposes = [\"generation\"]\nmax_classification = \"internal\"\n"
	res := runOpenRouterThroughDaemon(t, raw, ps.senderOpts, daemon.AdmittedCompletion{})
	if res.err != nil || res.completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("openai-chat completion = %+v, %v, hits=%d", res.completion, res.err, ps.hits.Load())
	}
}

func journalReasonRows(
	t *testing.T, rows []journalstore.ActivityRow, action string, want leaf.ProviderReason,
) []journalstore.ActivityRow {
	t.Helper()
	var matched []journalstore.ActivityRow
	for _, row := range rows {
		if row.ActionType != action {
			continue
		}
		if strings.Contains(row.Payload, `"reason":"`+string(want)+`"`) {
			matched = append(matched, row)
		}
	}
	return matched
}

func assertNoAllowedRows(t *testing.T, rows []journalstore.ActivityRow) {
	t.Helper()
	for _, row := range rows {
		if row.ActionType == daemon.EventEgressAllowed {
			t.Fatalf("refused request journaled an allowed permit: %s", row.Payload)
		}
	}
}

func assertOpenRouterRefusalTwice(
	t *testing.T,
	raw string,
	senderOpts egress.SenderOptions,
	call daemon.AdmittedCompletion,
	ps *pricingServer,
	action string,
	want leaf.ProviderReason,
) {
	t.Helper()
	ids := make([]string, 0, openRouterRepeats)
	for range openRouterRepeats {
		res := runOpenRouterThroughDaemon(t, raw, senderOpts, call)
		if budgetReason(res.err) != want {
			t.Fatalf("refusal = %v, want %s", res.err, want)
		}
		assertNoAllowedRows(t, res.rows)
		matched := journalReasonRows(t, res.rows, action, want)
		if len(matched) != 1 {
			t.Fatalf("reason rows = %+v, want one %s row", matched, action)
		}
		ids = append(ids, matched[0].ID)
	}
	if ps.hits.Load() != 0 || ids[0] == ids[1] {
		t.Fatalf("hits=%d refusal ids=%v", ps.hits.Load(), ids)
	}
}

func TestOpenRouterRefusedDestinationSendsNothing(t *testing.T) {
	unsetSelectionEnv(t)
	ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
	t.Run("missing destination", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: false,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventEgressDenied, leaf.ProviderDestinationUnregistered,
		)
	})
	t.Run("missing allow_net", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: false, Registered: true,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventEgressDenied, leaf.ProviderNetPermissionDenied,
		)
	})
	t.Run("privacy refused", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: true,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts,
			daemon.AdmittedCompletion{Classification: leaf.DataClassificationRestricted},
			ps, daemon.EventEgressDenied, leaf.ProviderFallbackPrivacyUnenforceable,
		)
	})
	t.Run("paid cap cannot be bypassed", func(t *testing.T) {
		raw := openRouterConfigFromSpec(openRouterConfigSpec{
			APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: true,
			MaxTokens: 50_000, MaxCostPerDay: 0.01,
		})
		assertOpenRouterRefusalTwice(
			t, raw, ps.senderOpts, daemon.AdmittedCompletion{},
			ps, daemon.EventProviderAdmissionRefused, leaf.ProviderBudgetExceeded,
		)
	})
}

//nolint:gocognit // The denial test checks three refusal cases and their secret hygiene together.
func TestBuiltOpenRouterPrivacyAndDestinationDenials(t *testing.T) {
	cases := []struct {
		name string
		spec openRouterConfigSpec
		want leaf.ProviderReason
	}{
		{
			name: "restricted missing pins",
			spec: openRouterConfigSpec{
				APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: true,
			},
			want: leaf.ProviderFallbackPrivacyUnenforceable,
		},
		{
			name: "missing destination",
			spec: openRouterConfigSpec{
				APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: true, Registered: false,
				Routing: builtPinsRouting,
			},
			want: leaf.ProviderDestinationUnregistered,
		},
		{
			name: "missing allow-list",
			spec: openRouterConfigSpec{
				APIKeyEnv: credential.EnvOpenRouterAPIKey, AllowNet: false, Registered: true,
				Routing: builtPinsRouting,
			},
			want: leaf.ProviderNetPermissionDenied,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			unsetSelectionEnv(t)
			t.Setenv(tc.spec.APIKeyEnv, builtTestSecret)
			ps := startPinnedPricingTLS(
				t, pricingOpenRouterHost,
				pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0),
			)
			res := runOpenRouterThroughDaemon(
				t, openRouterConfigFromSpec(tc.spec), ps.senderOpts,
				daemon.AdmittedCompletion{Classification: leaf.DataClassificationRestricted},
			)
			if budgetReason(res.err) != tc.want {
				t.Fatalf("refusal = %v, want %s", res.err, tc.want)
			}
			if ps.hits.Load() != 0 {
				t.Fatalf("refusal sent %d requests, want 0", ps.hits.Load())
			}
			assertNoAllowedRows(t, res.rows)
			matched := journalReasonRows(t, res.rows, daemon.EventEgressDenied, tc.want)
			if len(matched) != 1 {
				t.Fatalf("denied rows = %+v, want one %s row", matched, tc.want)
			}
			if strings.Contains(res.logs, builtTestSecret) {
				t.Fatal("credential value appeared in logs")
			}
			for _, row := range res.rows {
				if strings.Contains(row.Payload, builtTestSecret) {
					t.Fatalf("credential value appeared in %s row", row.ActionType)
				}
			}
		})
	}
}

const (
	builtPlanningTraceID = "11111111-1111-4111-8111-111111111111"
	builtPlanningRequest = "---\ntrace_id: " + builtPlanningTraceID +
		"\nagent_role: coder\nportal: docs\n---\n\nReview the docs.\n"
	builtPlanReplyJSON    = `{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`
	builtBlueprintContent = "---\npermitted_tools: [read_file]\n---\n\nYou are a planner.\n"
)

type builtBlueprintSource struct {
	role    string
	content string
}

func (s builtBlueprintSource) ScopeKey() string { return "built-planning" }

func (s builtBlueprintSource) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	if role != s.role {
		return nil, errors.New("blueprint not found")
	}
	return []byte(s.content), nil
}

func (s builtBlueprintSource) ListBlueprints(context.Context) ([]string, error) {
	return []string{s.role}, nil
}

type builtSkills struct{}

func (builtSkills) LoadSkills(context.Context, daemon.SkillLoadRequest) (daemon.SkillLoadResult, error) {
	return daemon.SkillLoadResult{}, nil
}

type builtTokenSummary struct{}

func (builtTokenSummary) RunTokenSummary(context.Context, string) (*l0.PlanTokenSummary, error) {
	//nolint:nilnil // No usage rows is a valid empty summary.
	return nil, nil
}

type builtPlanViews struct{}

func (builtPlanViews) WritePlanView(context.Context, string, []byte) error { return nil }

type builtRunMissingError struct{}

func (builtRunMissingError) Error() string    { return "missing run file" }
func (builtRunMissingError) ReadKind() string { return "missing" }

type builtRunStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

func newBuiltRunStore() *builtRunStore {
	return &builtRunStore{files: map[string][]byte{}}
}

func (s *builtRunStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[name]
	if !ok {
		return nil, builtRunMissingError{}
	}
	return append([]byte(nil), data...), nil
}

func (s *builtRunStore) ListRunFiles(_ context.Context, dir string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := []string{}
	for name := range s.files {
		if strings.HasPrefix(name, dir) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s *builtRunStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = append([]byte(nil), data...)
	return nil
}

func (s *builtRunStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *builtRunStore) RemoveRunFile(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[name]; !ok {
		return builtRunMissingError{}
	}
	delete(s.files, name)
	return nil
}

type builtPlanningPortal struct{}

func (builtPlanningPortal) PortalBinding(
	context.Context, leaf.Digest, string,
) (daemon.PortalBinding, bool, error) {
	return daemon.PortalBinding{Alias: "docs", Generation: 1, GrantID: "grant-1"}, true, nil
}

func (builtPlanningPortal) BindingRefusal(context.Context, daemon.PortalBinding) string {
	return ""
}

func (builtPlanningPortal) BuildListing(context.Context, daemon.PortalBinding) ([]string, error) {
	return []string{"README.md"}, nil
}

type builtPortalTools struct{}

func (builtPortalTools) ExecuteReadTools(
	_ context.Context, req daemon.PortalToolRequest,
) ([]l0.ToolCallResult, error) {
	results := make([]l0.ToolCallResult, 0, len(req.Calls))
	for _, call := range req.Calls {
		results = append(results, l0.ToolCallResult{
			ID: call.ID, Success: true, Data: json.RawMessage(`{"content":"portal read alpha"}`),
		})
	}
	return results, nil
}

type builtRecordedAttempts struct {
	inner daemon.PlanAttemptRunner
	mu    sync.Mutex
	specs []daemon.PlanAttemptSpec
}

func (r *builtRecordedAttempts) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	r.mu.Unlock()
	return r.inner.RunPlanAttempt(ctx, spec)
}

func (r *builtRecordedAttempts) recorded() []daemon.PlanAttemptSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.specs)
}

func builtPlanningAdmitted(t *testing.T, raw string) daemon.AdmittedIngress {
	t.Helper()
	parsed, err := l0.ParseRequestFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	admitted, err := l0.BuildAdmittedRun(parsed, l0.LocalIngressFacts{
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Filename: "request-12345678.md", FileSHA256: leaf.Digest(hex.EncodeToString(sum[:])),
		Model: "built/model", Blueprint: "coder", WorkflowVer: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	return daemon.AdmittedIngress{
		RunID: admitted.RunID, RequestID: admitted.FactoryRequest.RequestID,
		TraceID: string(admitted.RunID), Parsed: parsed,
		RequestSHA256: admitted.FileSHA256, IngressKey: admitted.IngressKey,
		RequestJSON: admitted.RequestJSON, RunJSON: admitted.RunJSON,
	}
}

func builtOpenRouterToolReply(t *testing.T, model, callID, toolName, arguments string) builtTLSReply {
	t.Helper()
	usage := map[string]any{"prompt_tokens": 10, "completion_tokens": 4, "total_tokens": 14, "cost": 0.0001}
	return builtJSONReply(t, map[string]any{
		"model": model,
		"choices": []any{map[string]any{
			"message": map[string]any{
				"role": "assistant", "content": nil,
				"tool_calls": []any{map[string]any{
					"id": callID, "type": "function",
					"function": map[string]any{"name": toolName, "arguments": arguments},
				}},
			},
			"finish_reason": "tool_calls",
		}},
		"usage": usage,
	})
}

func builtOpenRouterPlanningConfig(model, routing string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = ["openrouter.ai"]

[planning]
image = %q
tools_enabled = true
max_tool_rounds = 2

[agents]
default_model = "default"

[ai]
provider = "openrouter"
model = %q
max_tokens = 1000

[ai_openrouter]
api_key_env = "OPENROUTER_API_KEY"
%s
[[portals]]
alias = "docs"
target_path = "/srv/docs"
operations = ["read"]

[request_analysis]
enabled = false

[rate_limiting]
max_cost_per_day = 10

[[security.egress.destinations]]
id = "openrouter"
origin = "https://openrouter.ai"
purposes = ["generation"]
max_classification = "restricted"
`, planTestImage, model, routing)
}

type builtPlanningResult struct {
	mux      *builtTLSMux
	run      *builtProviderRun
	attempts *builtRecordedAttempts
	err      error
}

func runBuiltOpenRouterPlanning(
	t *testing.T, model, routing string, reply builtTLSReplyFunc,
) builtPlanningResult {
	t.Helper()
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvOpenRouterAPIKey, builtTestSecret)
	mux := startBuiltTLSMux(t,
		func(int, []byte) builtTLSReply { return builtTLSReply{status: http.StatusInternalServerError} },
		reply)
	run := openBuiltProvider(t, builtOpenRouterPlanningConfig(model, routing), mux.opts, builtFixedClock)
	startup := l1.StartupConfig{Config: run.config, Generation: builtProviderGeneration}
	env := l0.NewSelectionEnv(noEnvironment)
	plan, err := l0.ResolveProviderRoutePlan(run.config, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	selection := l0.PrimarySelection(plan, run.config.AI, env)
	source := daemon.NewStaticPlanningConfig(startup)
	continuationCfg := planningConfig(startup, selection, plan, source, noEnvironment)
	seams := &daemon.AttemptSeams{
		Runtime: &daemonWorkerRuntime{}, Assets: daemonAttemptAssets{},
		Workspaces: daemonAttemptWorkspaces{}, Channels: daemonAttemptChannels{}, NewToken: newAttemptToken,
	}
	nextID := 0
	newID := func() (string, error) {
		nextID++
		return fmt.Sprintf("built-row-%d", nextID), nil
	}
	coordinator, err := daemon.NewAttemptCoordinator(daemon.Startup{
		Journal: run.store, Provider: run.provider.broker, PortalTools: builtPortalTools{},
		PlanningConfig: source, Tokenizer: tokenizer.NewO200k(), BindingChecker: builtPlanningPortal{},
		ProviderSelection: selection, RoutePlan: plan,
		Clock: func() time.Time { return builtFixedClock }, NewID: newID,
		Attempts: seams, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	attempts := &builtRecordedAttempts{inner: daemonPlanAttempts{coordinator: coordinator}}
	runStore := newBuiltRunStore()
	continuationCfg.Journal = run.store
	continuationCfg.Runs = func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runStore)
	}
	continuationCfg.Blueprints = builtBlueprintSource{role: "coder", content: builtBlueprintContent}
	continuationCfg.Skills = builtSkills{}
	continuationCfg.Attempts = attempts
	continuationCfg.Tokens = builtTokenSummary{}
	continuationCfg.Views = builtPlanViews{}
	continuationCfg.Bindings = builtPlanningPortal{}
	continuationCfg.BindingChecker = builtPlanningPortal{}
	continuationCfg.PortalContext = builtPlanningPortal{}
	continuationCfg.Logger = slog.New(slog.DiscardHandler)
	continuation, err := daemon.NewPlanContinuation(continuationCfg)
	if err != nil {
		t.Fatalf("NewPlanContinuation: %v", err)
	}
	seedBuiltPlanningRunState(t, run, builtPlanningTraceID)
	err = continuation.ContinueAdmitted(t.Context(), builtPlanningAdmitted(t, builtPlanningRequest))
	return builtPlanningResult{mux: mux, run: run, attempts: attempts, err: err}
}

func seedBuiltPlanningRunState(t *testing.T, run *builtProviderRun, traceID string) {
	t.Helper()
	runID := leaf.RunID(traceID)
	sum := sha256.Sum256([]byte(builtPlanningRequest))
	event, err := l0.TransitionRunState(
		runID, leaf.Digest(hex.EncodeToString(sum[:])), nil, leaf.RunStatePlanning,
	)
	if err != nil {
		t.Fatalf("seed run state event: %v", err)
	}
	_, err = run.store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
		return tx.AppendFactoryEvents(runID, []l1.FactoryJournalEntry{{
			Envelope: l1.JournalEnvelope{
				ID: "built-seed-state", TraceID: traceID, Actor: "daemon", Timestamp: builtFixedClock,
			},
			Event: event,
		}})
	})
	if err != nil {
		t.Fatalf("seed run planning state: %v", err)
	}
}

func builtPlanningSkipReasons(t *testing.T, rows []journalstore.ActivityRow) []string {
	t.Helper()
	matched := rowsWithAction(rows, daemon.EventPlanningToolsSkipped)
	reasons := make([]string, 0, len(matched))
	for _, row := range matched {
		payload := decodePricedPayload[struct {
			Reason string `json:"reason"`
		}](t, row.Payload)
		reasons = append(reasons, payload.Reason)
	}
	return reasons
}

func builtRequestToolNames(t *testing.T, body string) []string {
	t.Helper()
	var request struct {
		Model string `json:"model"`
		Tools []struct {
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
		Provider map[string]any `json:"provider"`
	}
	if err := json.Unmarshal([]byte(body), &request); err != nil {
		t.Fatalf("OpenRouter request body: %v", err)
	}
	if request.Model == "" {
		t.Fatal("OpenRouter request body has no model")
	}
	names := make([]string, 0, len(request.Tools))
	for _, tool := range request.Tools {
		names = append(names, tool.Function.Name)
	}
	zdr, zdrOK := request.Provider["zdr"].(bool)
	allowFallbacks, fallbacksOK := request.Provider["allow_fallbacks"].(bool)
	if !zdrOK || !zdr || !fallbacksOK || allowFallbacks ||
		request.Provider["data_collection"] != "deny" {
		t.Fatalf("OpenRouter request provider policy = %+v", request.Provider)
	}
	return names
}

//nolint:gocognit,gocyclo // The planning replay test checks the eligible tool round and noneligible skip together.
func TestBuiltOpenRouterPlanningReplayStaysOnRoute(t *testing.T) {
	t.Run("eligible model commits preflight and sends one tool round on route", func(t *testing.T) {
		cost := 0.0001
		result := runBuiltOpenRouterPlanning(
			t, builtOpenRouterModel, builtPinsRouting,
			func(call int, _ []byte) builtTLSReply {
				if call == 1 {
					return builtOpenRouterToolReply(
						t, builtOpenRouterModel, "call_read_1", string(leaf.ToolReadFile), `{"path":"README.md"}`,
					)
				}
				return builtOpenRouterSuccess(t, builtOpenRouterModel, builtPlanReplyJSON, 20, 10, &cost)
			},
		)
		if result.err != nil {
			t.Fatalf("ContinueAdmitted: %v", result.err)
		}
		mux, run, attempts := result.mux, result.run, result.attempts
		specs := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools == nil ||
			specs[0].RouteRestriction != leaf.RouteRestrictionPortalContent {
			t.Fatalf("planning specs = %+v, want one portal restricted tool attempt", specs)
		}
		if mux.openRouter.count() != 2 {
			t.Fatalf("OpenRouter requests = %d, want one tool round and final reply", mux.openRouter.count())
		}
		tools := builtRequestToolNames(t, mux.openRouter.body(0))
		if !slices.Contains(tools, string(leaf.ToolReadFile)) {
			t.Fatalf("tool offer = %v, want read_file", tools)
		}
		rows := run.rows(t)
		if skips := builtPlanningSkipReasons(t, rows); len(skips) != 0 {
			t.Fatalf("planning skip reasons = %v, want none", skips)
		}
		if completed := rowsWithAction(rows, daemon.EventPlanningToolLoopCompleted); len(completed) != 1 {
			t.Fatalf("planning.tools.completed rows = %d, want 1", len(completed))
		}
		if calls := rowsWithAction(rows, "dynamic_tool_call"); len(calls) != 1 {
			t.Fatalf("dynamic_tool_call rows = %d, want 1", len(calls))
		}
		permits := builtPermitPayloads(t, rows)
		if len(permits) != 2 || permits[0].ProviderID != builtOpenRouterProvider ||
			permits[1].ProviderID != builtOpenRouterProvider ||
			permits[0].Ordinal != 1 || permits[1].Ordinal != 1 {
			t.Fatalf("planning permits = %+v", permits)
		}
		assertBuiltNoSecret(t, rows, run.logs.String())
	})
	t.Run("noneligible model gets provider_unsupported before tool offer", func(t *testing.T) {
		cost := 0.0001
		result := runBuiltOpenRouterPlanning(
			t, "nvidia/switchyard", builtPinsRouting,
			func(int, []byte) builtTLSReply {
				return builtOpenRouterSuccess(t, "nvidia/switchyard", builtPlanReplyJSON, 20, 10, &cost)
			},
		)
		if result.err != nil {
			t.Fatalf("ContinueAdmitted: %v", result.err)
		}
		mux, run, attempts := result.mux, result.run, result.attempts
		specs := attempts.recorded()
		if len(specs) != 1 || specs[0].PlanningTools != nil {
			t.Fatalf("planning specs = %+v, want one offer-free attempt", specs)
		}
		rows := run.rows(t)
		skips := builtPlanningSkipReasons(t, rows)
		if !slices.Contains(skips, string(leaf.PlanningToolsSkipReasonProviderUnsupported)) {
			t.Fatalf("planning skip reasons = %v, want provider_unsupported", skips)
		}
		if len(builtPermitPayloads(t, rows)) != 0 || mux.openRouter.count() != 0 {
			t.Fatalf("noneligible model sent permits=%d requests=%d",
				len(builtPermitPayloads(t, rows)), mux.openRouter.count())
		}
	})
}
