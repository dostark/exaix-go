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

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/egress"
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
