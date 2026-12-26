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
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestDaemonReportsProviderEgressCapability(t *testing.T) {
	fixture := newProviderFixture(t, "compat-fixture-v1", "unexpected")
	for _, tc := range []struct {
		want       string
		registered bool
	}{
		{want: daemon.ControlUnavailable},
		{want: daemon.ProviderEgressBrokered, registered: true},
	} {
		t.Run(tc.want, func(t *testing.T) {
			d := startCompletionDaemon(t, fixture, tc.registered)
			defer d.stop()
			assertProviderPosture(t, d, tc.want)
		})
	}
	testPublicProviderPostures(t)
	if hits := fixture.hits.Load(); hits != 0 {
		t.Fatalf("status reached provider %d times", hits)
	}
}

func assertProviderPosture(t *testing.T, d attemptDaemon, want string) {
	t.Helper()
	status := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	snap := decodeStatusJSON(t, status.stdout)
	if status.code != exitOK || snap.Capabilities == nil || snap.Capabilities.ProviderEgress != want {
		t.Fatalf("status = %+v, want provider posture %s", status, want)
	}
	if !slices.ContainsFunc(d.startup, func(log daemonLogLine) bool {
		return log.Msg == "daemon.profile" && log.ProviderEgress == want
	}) {
		t.Fatalf("profile log lacks provider posture %s", want)
	}
	found := false
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventDaemonStarting {
			var start struct {
				Capabilities daemon.ProfileCapabilities `json:"capabilities"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &start); err != nil {
				t.Fatal(err)
			}
			if start.Capabilities.ProviderEgress != want {
				t.Fatalf("startup journal provider posture = %s, want %s", start.Capabilities.ProviderEgress, want)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("startup journal missing")
	}
}

func testPublicProviderPostures(t *testing.T) {
	t.Helper()
	t.Setenv(credential.EnvOpenAIAPIKey, "")
	t.Setenv(credential.EnvDeepSeekAPIKey, "")
	const (
		openAI   = "api.openai.com"
		deepSeek = "api.deepseek.com"
		invalid  = "fixture.invalid"
	)
	for _, tc := range []struct {
		name, profile, host, registered, allowed, want string
	}{
		{"openai active", "openai", openAI, openAI, openAI, daemon.ProviderEgressBrokered},
		{"deepseek active", "deepseek", deepSeek, deepSeek, deepSeek, daemon.ProviderEgressBrokered},
		{"absent registry", "openai", openAI, "", openAI, daemon.ControlUnavailable},
		{"network mismatch", "deepseek", deepSeek, deepSeek, openAI, daemon.ControlUnavailable},
		{"invalid route", "openai", invalid, invalid, invalid, daemon.ControlUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := publicProviderConfig(tc.profile, tc.host, tc.registered, tc.allowed)
			d := startCompletionDaemonWithConfig(t, cfg)
			defer d.stop()
			assertProviderPosture(t, d, tc.want)
		})
	}
}

func publicProviderConfig(profile, host, registered, allowed string) string {
	cfg := fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
[ai.compatible]
profile = %q
endpoint = %q
`, allowed, profile, "https://"+host)
	if registered == "" {
		return cfg
	}
	return cfg + fmt.Sprintf(`[[security.egress.destinations]]
id = "test-provider"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, "https://"+registered)
}

func TestDaemonProviderRemotePolicy(t *testing.T) {
	t.Setenv(credential.EnvOpenAIAPIKey, "")
	t.Setenv(credential.EnvDeepSeekAPIKey, "")
	t.Setenv(credential.EnvDBusSessionBusAddress, "")
	const host = "api.deepseek.com"
	d := startCompletionDaemonWithConfig(t, publicProviderConfig("deepseek", host, host, host))
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderCredentialUnavailable) ||
		out.Completion != nil || out.TraceID == "" {
		t.Fatalf("public route did not reach keychain fallback: %+v", got)
	}
	var actions []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == out.TraceID {
			actions = append(actions, row.ActionType)
		}
	}
	want := []string{
		daemon.EventAttemptStarted, daemon.EventEgressAllowed,
		l0.CompatibleCallStarted, l0.CompatibleCallFailed, daemon.EventProviderCallSettled,
		daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("public trace actions = %v, want %v", actions, want)
	}
}

const (
	jitterSampleCount = 1024
	// A wait of unreachedBackoffDelay never elapses, so only the context can end it.
	unreachedBackoffDelay = time.Duration(math.MaxInt64)
)

// TestProviderBackoffSeams checks the production retry wait and jitter that the daemon composes.
//
//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestProviderBackoffSeams(t *testing.T) {
	t.Parallel()
	t.Run("jitter_range", checkJitterRange)
	t.Run("canceled_wait", checkCanceledWait)
	t.Run("cancel_during_wait", checkCancelDuringWait)
	t.Run("nonpositive_delay", checkNonpositiveDelay)
}

func checkJitterRange(t *testing.T) {
	seen := map[float64]bool{}
	for range jitterSampleCount {
		sample := sampleProviderJitter()
		if sample < 0 || sample >= 1 || math.IsNaN(sample) {
			t.Fatalf("jitter sample %v is outside [0, 1)", sample)
		}
		seen[sample] = true
	}
	if len(seen) < 2 {
		t.Fatalf("jitter returned one value over %d samples", jitterSampleCount)
	}
}

func checkCanceledWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitProviderBackoff(ctx, unreachedBackoffDelay); !errors.Is(err, context.Canceled) {
		t.Fatalf("wait on a canceled context = %v, want %v", err, context.Canceled)
	}
}

func checkCancelDuringWait(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- waitProviderBackoff(ctx, unreachedBackoffDelay) }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("wait canceled during the delay = %v, want %v", err, context.Canceled)
	}
}

func checkNonpositiveDelay(t *testing.T) {
	for _, delay := range []time.Duration{0, -time.Millisecond} {
		if err := waitProviderBackoff(t.Context(), delay); err != nil {
			t.Fatalf("wait(%v) = %v, want nil", delay, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := waitProviderBackoff(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("zero wait on a canceled context = %v, want %v", err, context.Canceled)
	}
}

// TestStrictRecordedMockWithoutFixturesAnswersByPattern checks that the mock answers with its effective strategy.
//
//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestStrictRecordedMockWithoutFixturesAnswersByPattern(t *testing.T) {
	t.Parallel()
	for name, dir := range map[string]schemas.Field[string]{
		"no fixtures_dir":     {},
		"missing fixture dir": schemas.Set("fixtures"),
	} {
		t.Run(name, func(t *testing.T) {
			ai := &schemas.AiConfig{Mock: &schemas.MockConfig{
				Strategy: leaf.MockStrategyRecorded, FixturesDir: dir, Strict: schemas.Set(true),
			}}
			selection, err := l0.ResolveProviderSelection(ai, l0.SelectionEnv{})
			if err != nil {
				t.Fatal(err)
			}
			selection, mock, err := openMockProvider(selection, t.TempDir(), slog.New(slog.DiscardHandler))
			if err != nil {
				t.Fatal(err)
			}
			if selection.ID != "mock-pattern-mock-model" {
				t.Fatalf("selection id = %s", selection.ID)
			}
			if _, err := mock.Reply(l0.MockRequest{Prompt: mockPatternPrompt}); err != nil {
				t.Fatalf("reply = %v, want the pattern reply", err)
			}
		})
	}
}

// selectionRecord is the decoded provider.selection or mock.fixtures.loaded log record.
type selectionRecord struct {
	Level     string `json:"level"`
	Msg       string `json:"msg"`
	Provider  string `json:"provider"`
	Source    string `json:"source"`
	FellBack  *bool  `json:"fell_back"`
	Count     *int   `json:"count"`
	DirDigest string `json:"dir_digest"`
}

const recordedMockLines = "[ai.mock]\nstrategy = \"recorded\"\nfixtures_dir = \"" + mockFixturesDir + "\"\n"

func TestProviderSelectionRecords(t *testing.T) {
	mock := string(leaf.ProviderMock)
	for name, tc := range map[string]struct {
		env, config, wantLevel string
		fellBack, fixtures     bool
	}{
		"unknown name falls back": {env: "nosuch", wantLevel: "WARN", fellBack: true},
		"mock from the env":       {env: mock, wantLevel: "INFO"},
		"recorded fixtures":       {env: mock, config: recordedMockLines, wantLevel: "INFO", fixtures: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(l0.EnvLLMProvider, tc.env)
			journal := newBudgetJournal(t)
			if tc.fixtures {
				writeSelectionFixtures(t, journal.dir)
			}
			logs := openProviderLogs(t, journal, tc.config)
			selection, loaded := decodeSelectionRecords(t, logs)
			want := selectionRecord{
				Level: tc.wantLevel, Msg: recordProviderSelection, Provider: mock, Source: l0.SelectionSourceEnv,
				FellBack: &tc.fellBack,
			}
			if len(selection) != 1 || selection[0].FellBack == nil || *selection[0].FellBack != tc.fellBack {
				t.Fatalf("provider.selection = %+v, want one record with fell_back %t", selection, tc.fellBack)
			}
			selection[0].FellBack = want.FellBack
			if selection[0] != want {
				t.Fatalf("provider.selection = %+v, want %+v", selection[0], want)
			}
			assertFixturesLoaded(t, loaded, tc.fixtures)
		})
	}
}

// writeSelectionFixtures writes two recorded fixtures into the fixture directory of root.
func writeSelectionFixtures(t *testing.T, root string) {
	t.Helper()
	for _, prompt := range []string{"First recorded prompt", "Second recorded prompt"} {
		hash := l0.HashMockPrompt(prompt)
		writeMockFixture(t, root, hash+".json", `{"promptHash":"`+hash+`","promptPreview":"Recorded",`+
			`"response":"recorded reply","model":"recorded-model","tokens":{"input":1,"output":2},`+
			`"recordedAt":"2026-12-01T00:00:00.000Z"}`)
	}
}

// openProviderLogs opens the daemon provider over the journal and returns its JSON log.
// No record may name the workspace root.
func openProviderLogs(t *testing.T, journal *budgetJournal, aiLines string) string {
	t.Helper()
	raw := "[system]\nroot = \".\"\n[ai]\n" + aiLines
	decoded, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	startup := l1.StartupConfig{Config: decoded, Generation: "records-gen-1"}
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	if _, err = openDaemonProviderWithSource(
		startup, journal.dir, 0, newCheckpointedJournal(journal.store, nil),
		logger, journal.clock, nil, egress.SenderOptions{},
	); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(logs.String(), journal.dir) {
		t.Fatalf("a provider record names the workspace root: %s", logs.String())
	}
	return logs.String()
}

// decodeSelectionRecords returns the provider.selection and mock.fixtures.loaded records of a JSON log.
func decodeSelectionRecords(t *testing.T, logs string) (selection, loaded []selectionRecord) {
	t.Helper()
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		var record selectionRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		switch record.Msg {
		case recordProviderSelection:
			selection = append(selection, record)
		case recordMockFixturesLoaded:
			loaded = append(loaded, record)
		}
	}
	return selection, loaded
}

// assertFixturesLoaded checks the one fixture record with its count and directory digest, or no record.
func assertFixturesLoaded(t *testing.T, loaded []selectionRecord, fixtures bool) {
	t.Helper()
	if !fixtures {
		if len(loaded) != 0 {
			t.Fatalf("mock.fixtures.loaded = %+v, want none", loaded)
		}
		return
	}
	digest := sha256.Sum256([]byte(mockFixturesDir))
	if len(loaded) != 1 || loaded[0].Count == nil || *loaded[0].Count != 2 {
		t.Fatalf("mock.fixtures.loaded = %+v, want one record with count 2", loaded)
	}
	loaded[0].Count = nil
	want := selectionRecord{Level: "INFO", Msg: recordMockFixturesLoaded, DirDigest: hex.EncodeToString(digest[:])}
	if loaded[0] != want {
		t.Fatalf("mock.fixtures.loaded = %+v, want %+v", loaded[0], want)
	}
}

// credentialRecord is one decoded provider.credential.environment record.
type credentialRecord struct {
	Level     string   `json:"level"`
	Msg       string   `json:"msg"`
	Variables []string `json:"variables"`
}

func TestFixProviderWarnsOnEnvironmentCredential(t *testing.T) {
	const envValue = "exaix-g5-test-value"
	for name, tc := range map[string]struct {
		deepseek, openai, local string
		want                    []string
	}{
		"deepseek key": {deepseek: envValue, want: []string{credential.EnvDeepSeekAPIKey}},
		"both remote": {
			deepseek: envValue, openai: envValue,
			want: []string{credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey},
		},
		"local-test only": {local: envValue},
		"none":            {},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(credential.EnvDeepSeekAPIKey, tc.deepseek)
			t.Setenv(credential.EnvOpenAIAPIKey, tc.openai)
			t.Setenv(credential.EnvCompatTestAPIKey, tc.local)
			boot := platform.SnapshotBootEnvironment(
				credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey, credential.EnvCompatTestAPIKey,
			)
			var logs bytes.Buffer
			warnEnvironmentCredentials(boot, slog.New(slog.NewJSONHandler(&logs, nil)))
			if strings.Contains(logs.String(), envValue) {
				t.Fatalf("a record names the credential value: %s", logs.String())
			}
			assertCredentialRecords(t, decodeCredentialRecords(t, logs.String()), tc.want)
		})
	}
}

// decodeCredentialRecords decodes every JSON log line.
func decodeCredentialRecords(t *testing.T, logs string) []credentialRecord {
	t.Helper()
	var records []credentialRecord
	for line := range strings.SplitSeq(strings.TrimSpace(logs), "\n") {
		if line == "" {
			continue
		}
		var record credentialRecord
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatal(err)
		}
		records = append(records, record)
	}
	return records
}

// assertCredentialRecords wants no record for no variable, otherwise one warning that names the variables.
func assertCredentialRecords(t *testing.T, records []credentialRecord, want []string) {
	t.Helper()
	if len(want) == 0 {
		if len(records) != 0 {
			t.Fatalf("records = %+v, want none", records)
		}
		return
	}
	wantRecord := credentialRecord{Level: "WARN", Msg: recordProviderCredentialEnvironment, Variables: want}
	if len(records) != 1 || records[0].Level != wantRecord.Level || records[0].Msg != wantRecord.Msg ||
		!slices.Equal(records[0].Variables, wantRecord.Variables) {
		t.Fatalf("records = %+v, want [%+v]", records, wantRecord)
	}
}

func TestWarnEnvironmentCredentialsIncludesConfiguredOpenRouterKeyEnv(t *testing.T) {
	const envValue = "synthetic-openrouter-env-value"
	cases := map[string]struct {
		deepseek, openai, openrouter, configured string
		want                                     []string
	}{
		"configured only": {
			openrouter: envValue, configured: "MY_OPENROUTER_KEY",
			want: []string{"MY_OPENROUTER_KEY"},
		},
		"default openrouter": {
			openrouter: envValue, configured: credential.EnvOpenRouterAPIKey,
			want: []string{credential.EnvOpenRouterAPIKey},
		},
		"deepseek openai and configured": {
			deepseek: envValue, openai: envValue, openrouter: envValue, configured: "MY_OPENROUTER_KEY",
			want: []string{credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey, "MY_OPENROUTER_KEY"},
		},
		"absent": {configured: "MY_OPENROUTER_KEY"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(credential.EnvDeepSeekAPIKey, tc.deepseek)
			t.Setenv(credential.EnvOpenAIAPIKey, tc.openai)
			t.Setenv(tc.configured, tc.openrouter)
			boot := platform.SnapshotBootEnvironment(
				credential.EnvDeepSeekAPIKey, credential.EnvOpenAIAPIKey, tc.configured,
			)
			var logs bytes.Buffer
			warnEnvironmentCredentials(boot, slog.New(slog.NewJSONHandler(&logs, nil)), tc.configured)
			if strings.Contains(logs.String(), envValue) {
				t.Fatalf("warning names the credential value: %s", logs.String())
			}
			assertCredentialRecords(t, decodeCredentialRecords(t, logs.String()), tc.want)
		})
	}
}

func openTestProvider(
	t *testing.T, rawConfig string, senderOpts egress.SenderOptions,
) (daemonProvider, *bytes.Buffer) {
	t.Helper()
	decoded, err := schemas.DecodeConfig([]byte(rawConfig), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	journal := newBudgetJournal(t)
	logs := &bytes.Buffer{}
	startup := l1.StartupConfig{Config: decoded, Generation: "provider-test-gen"}
	provider, err := openDaemonProviderWithEgress(
		startup, journal.dir, journal.store,
		slog.New(slog.NewJSONHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})), journal.clock,
		senderOpts,
	)
	if err != nil {
		t.Fatalf("openDaemonProviderWithEgress: %v", err)
	}
	return provider, logs
}

func completeTestProviderCall(t *testing.T, provider daemonProvider) error {
	t.Helper()
	traceID, err := newUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	_, err = provider.broker.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-provider-test", TraceID: traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: "summarize fixture",
	})
	return err
}

func TestBootSnapshotIncludesConfiguredOpenRouterKeyEnv(t *testing.T) {
	const apiKeyEnv = "MY_OPENROUTER_KEY"
	config := openRouterConfigFromSpec(openRouterConfigSpec{
		APIKeyEnv: apiKeyEnv, AllowNet: true, Registered: true,
	})
	t.Run("captures configured variable", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(apiKeyEnv, pricingTestSecret)
		ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
		provider, logs := openTestProvider(t, config, ps.senderOpts)
		t.Setenv(apiKeyEnv, "changed-after-daemon-boot")
		if err := completeTestProviderCall(t, provider); err != nil {
			t.Fatalf("Complete with snapshotted key = %v", err)
		}
		if ps.hits.Load() != 1 || strings.Contains(logs.String(), pricingTestSecret) {
			t.Fatalf("hits=%d secret in logs=%t", ps.hits.Load(), strings.Contains(logs.String(), pricingTestSecret))
		}
	})
	t.Run("unrelated variable is not captured", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(apiKeyEnv, "")
		t.Setenv(credential.EnvOpenRouterAPIKey, pricingTestSecret)
		t.Setenv(credential.EnvDBusSessionBusAddress, "")
		ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
		provider, logs := openTestProvider(t, config, ps.senderOpts)
		err := completeTestProviderCall(t, provider)
		if budgetReason(err) != leaf.ProviderCredentialUnavailable {
			t.Fatalf("unrelated key error = %v, want credential_unavailable", err)
		}
		if ps.hits.Load() != 0 || strings.Contains(logs.String(), pricingTestSecret) {
			t.Fatalf("hits=%d secret in logs=%t", ps.hits.Load(), strings.Contains(logs.String(), pricingTestSecret))
		}
	})
	t.Run("key set after boot is not captured", func(t *testing.T) {
		unsetSelectionEnv(t)
		t.Setenv(apiKeyEnv, "")
		t.Setenv(credential.EnvDBusSessionBusAddress, "")
		ps := startPinnedPricingTLS(t, "openrouter.ai", pricingCompletionJSON("openai/gpt-4o-mini", 10, 5, 0))
		provider, logs := openTestProvider(t, config, ps.senderOpts)
		t.Setenv(apiKeyEnv, pricingTestSecret)
		err := completeTestProviderCall(t, provider)
		if budgetReason(err) != leaf.ProviderCredentialUnavailable {
			t.Fatalf("post-boot key error = %v, want credential_unavailable", err)
		}
		if ps.hits.Load() != 0 || strings.Contains(logs.String(), pricingTestSecret) {
			t.Fatalf("hits=%d secret in logs=%t", ps.hits.Load(), strings.Contains(logs.String(), pricingTestSecret))
		}
	})
}

//nolint:gocognit,gocyclo // The boot test checks config, plan, selection, send and planning wiring.
func TestBootNamedModelSelectionWithoutAI(t *testing.T) {
	unsetSelectionEnv(t)
	t.Setenv(credential.EnvDeepSeekAPIKey, pricingTestSecret)
	t.Setenv(credential.EnvDBusSessionBusAddress, "")
	raw := `[system]
root = "."
allow_net = ["api.deepseek.com"]

[agents]
default_model = "balanced"

[models.deepseek]
provider = "openai-chat"

[models.deepseek.compatible]
profile = "deepseek"

[models.openrouter]
provider = "openrouter"
model = "openai/gpt-4o-mini"

[provider_strategy]
fallback_enabled = true

[provider_strategy.fallback_chains]
balanced = ["deepseek", "openrouter"]

[[security.egress.destinations]]
id = "deepseek"
origin = "https://api.deepseek.com"
purposes = ["generation"]
max_classification = "internal"
`
	decoded, err := schemas.DecodeConfig([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	env := l0.NewSelectionEnv(noEnvironment)
	plan, err := l0.ResolveProviderRoutePlan(decoded, env)
	if err != nil {
		t.Fatalf("ResolveProviderRoutePlan: %v", err)
	}
	wantChain := []l0.RouteID{
		{Provider: leaf.ProviderOpenAIChat, Model: "deepseek-flash"},
		{Provider: leaf.ProviderOpenRouter, Model: "openai/gpt-4o-mini"},
	}
	if !slices.Equal(plan.Chain, wantChain) || !plan.ActiveChain || plan.Name != "balanced" {
		t.Fatalf("route plan = %+v, want chain %+v", plan, wantChain)
	}
	openRouterTarget := plan.Targets[wantChain[1]]
	if openRouterTarget.OpenRouter.APIKeyEnv != "OPENROUTER_API_KEY" ||
		openRouterTarget.OpenRouter.SiteName != "Exaix" {
		t.Fatalf("openrouter chain target = %+v", openRouterTarget)
	}
	selection := l0.PrimarySelection(plan, decoded.AI, env)
	if selection.Provider != leaf.ProviderOpenAIChat || selection.Model != "deepseek-flash" ||
		selection.ID != "openai-chat-deepseek-flash" || selection.RouteID != wantChain[0] ||
		selection.FellBack {
		t.Fatalf("primary selection = %+v", selection)
	}
	ps := startDeepSeekPricingTLS(t, pricingCompletionJSON("deepseek-flash", 10, 5, 0))
	provider, logs := openTestProvider(t, raw, ps.senderOpts)
	if provider.selection != selection {
		t.Fatalf("provider selection = %+v, want %+v", provider.selection, selection)
	}
	if !slices.EqualFunc(provider.routePlan.Chain, plan.Chain, func(a, b l0.RouteID) bool { return a == b }) ||
		provider.routePlan.Name != plan.Name || !provider.routePlan.ActiveChain {
		t.Fatalf("provider route plan = %+v, want %+v", provider.routePlan, plan)
	}
	if !provider.remoteEgress(decoded) {
		t.Fatal("remoteEgress = false for the named-model route")
	}
	traceID, err := newUUIDv4()
	if err != nil {
		t.Fatal(err)
	}
	completion, err := provider.broker.Complete(t.Context(), daemon.AdmittedCompletion{
		AttemptID: "attempt-named-chain", TraceID: traceID, Mode: attempt.WorkerModeSandboxed,
		Prompt: "plan the named model", Task: daemon.AttemptTaskPlan,
		Classification: leaf.DataClassificationInternal,
	})
	if err != nil || completion.Content != "priced ok" || ps.hits.Load() != 1 {
		t.Fatalf("named model completion = %+v, %v, hits=%d", completion, err, ps.hits.Load())
	}
	if ps.lastReqModel.Load() != "deepseek-flash" {
		t.Fatalf("primary request model = %v, want deepseek-flash", ps.lastReqModel.Load())
	}
	if strings.Contains(logs.String(), pricingTestSecret) {
		t.Fatal("credential value appeared in daemon provider logs")
	}
	startup := l1.StartupConfig{Config: decoded, Generation: "planning-gen"}
	planning := planningConfig(startup, provider.selection, provider.routePlan, nil, noEnvironment)
	if planning.ProviderSelection != provider.selection ||
		l0.RouteReplay(planning.ProviderSelection) != l0.ReplayNativeConversation {
		t.Fatalf("planning config selection/replay = %+v / %q",
			planning.ProviderSelection, l0.RouteReplay(planning.ProviderSelection))
	}
}

// openDaemonProviderWithEgress opens the daemon provider over a plain test store with the startup generation.
func openDaemonProviderWithEgress(
	startup l1.StartupConfig, root string, store *journalstore.Store, logger *slog.Logger,
	clock func() time.Time, senderOpts egress.SenderOptions,
) (daemonProvider, error) {
	return openDaemonProviderWithSource(
		startup, root, 0, newCheckpointedJournal(store, nil), logger, clock, nil, senderOpts,
	)
}
