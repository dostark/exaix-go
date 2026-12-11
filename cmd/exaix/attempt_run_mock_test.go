//go:build linux

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	mockReferenceFile  = "../../internal/core/l0/testdata/reference/mock_provider.json"
	mockPatternPrompt  = "Implement the login page with tests."
	remoteOnlyAIConfig = "[system]\nroot = \".\"\n[ai]\nprovider = \"anthropic\"\n"
	mockFixturesDir    = "fixtures"
	recordedMockConfig = "[system]\nroot = \".\"\n[ai]\nprovider = \"mock\"\n[ai.mock]\n" +
		"strategy = \"recorded\"\nfixtures_dir = \"" + mockFixturesDir + "\"\n"
)

type mockTracedRow struct {
	Action  string          `json:"action"`
	Target  string          `json:"target"`
	Payload json.RawMessage `json:"payload"`
}

func loadTracedMockUsage(t *testing.T) mockTracedRow {
	t.Helper()
	data, err := os.ReadFile(mockReferenceFile)
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Traced map[string][]mockTracedRow `json:"traced"`
	}
	if err := json.Unmarshal(data, &fixture); err != nil {
		t.Fatal(err)
	}
	for _, row := range fixture.Traced["pattern"] {
		if row.Action == l0.CompatibleUsageRecorded {
			return row
		}
	}
	t.Fatal("mock reference lacks the traced pattern usage row")
	return mockTracedRow{}
}

func TestPatternCompletionWithoutRemoteConfig(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startCompletionDaemonWithConfig(t, remoteOnlyAIConfig)
	defer d.stop()
	got := d.run(t, append(completionArgs(t, mockPatternPrompt), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	mock, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := mock.Reply(l0.MockRequest{Prompt: mockPatternPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.Completion == nil ||
		out.Completion.Content != reply.Content || out.Completion.Model != leaf.DefaultMockModel {
		t.Fatalf("mock completion = %+v", got)
	}
	usage := loadTracedMockUsage(t)
	var actions []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != out.TraceID {
			continue
		}
		actions = append(actions, row.ActionType)
		if row.ActionType == l0.CompatibleUsageRecorded {
			assertMockUsageRow(t, row, usage)
		}
	}
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted,
		l0.CompatibleCallStarted, l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded, daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("mock completion trace = %v, want %v", actions, want)
	}
}

func assertMockUsageRow(t *testing.T, row daemonActivityRow, want mockTracedRow) {
	t.Helper()
	var got, expected any
	if err := json.Unmarshal([]byte(row.Payload), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want.Payload, &expected); err != nil {
		t.Fatal(err)
	}
	if row.Target == nil || *row.Target != want.Target || !reflect.DeepEqual(got, expected) {
		t.Fatalf("usage row = %v %s, want %s %s", row.Target, row.Payload, want.Target, want.Payload)
	}
}

func TestDaemonStartRefusesUnroutedProviderSelection(t *testing.T) {
	binary := buildFakeOCIBinary(t)
	for name, tc := range map[string]struct {
		provider, config, fixture, reason string
	}{
		"unported config provider": {config: remoteOnlyAIConfig, reason: l0.ErrProviderUnsupported.Error()},
		"invalid fixture": {
			provider: string(leaf.ProviderMock), config: recordedMockConfig, fixture: `{"response":1}`,
			reason: string(l0.MockReasonFixtureInvalid),
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(l0.EnvLLMProvider, tc.provider)
			root := shortTempDir(t)
			if tc.fixture != "" {
				writeMockFixture(t, root, "bad.json", tc.fixture)
			}
			cfg := writeDaemonConfig(t, root, tc.config)
			got := runExaix(t, binary, "daemon", "--config", cfg)
			if got.code != exitFailure || !strings.Contains(got.stderr, daemonErrorPrefix+tc.reason) {
				t.Fatalf("daemon start = %+v, want refusal %s", got, tc.reason)
			}
		})
	}
}

func writeMockFixture(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, mockFixturesDir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// assertMockStatus checks the provider selection that the daemon status reports, in JSON and in text.
func assertMockStatus(t *testing.T, d attemptDaemon, source string) {
	t.Helper()
	status := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	snap := decodeStatusJSON(t, status.stdout)
	if status.code != exitOK || snap.Provider == nil || *snap.Provider != string(leaf.ProviderMock) ||
		snap.ProviderSource == nil || *snap.ProviderSource != source {
		t.Fatalf("status = %+v, want provider mock from %s", status, source)
	}
	text := runExactl(t, d.binary, "daemon", "status", "--config", d.config)
	if !strings.Contains(text.stdout, "Provider: mock ("+source+")") {
		t.Fatalf("status text = %q", text.stdout)
	}
}

func TestAttemptRunCompleteWithMockEnv(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	d := startCompletionDaemonWithConfig(t, remoteOnlyAIConfig)
	defer d.stop()
	got := d.run(t, completionArgs(t, mockPatternPrompt)...)
	mock, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	reply, err := mock.Reply(l0.MockRequest{Prompt: mockPatternPrompt})
	if err != nil {
		t.Fatal(err)
	}
	if got.code != exitOK || !strings.Contains(got.stdout, "Completion: "+escapeCompletionText(reply.Content)) {
		t.Fatalf("mock completion = %+v", got)
	}
	assertMockStatus(t, d, l0.SelectionSourceEnv)
}

const (
	recordedSitePrompt = "Recorded call site prompt"
	changedSitePrompt  = "Changed call site prompt"
)

// writeRecordedCallSite writes a fixture for the call site smoke/plan#3 and returns the call-site file.
func writeRecordedCallSite(t *testing.T, root string) string {
	t.Helper()
	writeMockFixture(t, root, "site.json", `{"promptHash":"`+l0.HashMockPrompt(recordedSitePrompt)+`",`+
		`"promptPreview":"Recorded","response":"call site reply","model":"recorded-model",`+
		`"tokens":{"input":1,"output":2},"recordedAt":"2026-12-01T00:00:00.000Z",`+
		`"callSite":{"scenarioId":"smoke","stepId":"plan","callIndex":3}}`)
	sitePath := filepath.Join(t.TempDir(), "call_site.json")
	site := []byte(`{"scenarioId":"smoke","stepId":"plan","callIndex":3}`)
	if err := os.WriteFile(sitePath, site, 0o600); err != nil {
		t.Fatal(err)
	}
	return sitePath
}

func TestAttemptRunCompleteReplaysCallSite(t *testing.T) {
	t.Parallel()
	const recordedPrompt, changedPrompt = recordedSitePrompt, changedSitePrompt
	root := shortTempDir(t)
	sitePath := writeRecordedCallSite(t, root)
	d := startCompletionDaemonIn(t, root, recordedMockConfig)
	defer d.stop()
	assertMockStatus(t, d, l0.SelectionSourceConfig)
	for prompt, wantDrift := range map[string]bool{recordedPrompt: false, changedPrompt: true} {
		got := d.run(t, append(completionArgs(t, prompt), "--call-site", sitePath, "-o", "json")...)
		out := decodeAttemptRunJSON(t, got)
		if got.code != exitOK || out.Completion == nil || out.Completion.Content != "call site reply" ||
			out.StagedFiles != 1 {
			t.Fatalf("%s: completion = %+v", prompt, got)
		}
		var drift []string
		for _, row := range readDaemonActivityRows(t, d.journal) {
			if row.TraceID == out.TraceID && row.ActionType == l0.EventMockFixtureDrift {
				drift = append(drift, row.Payload)
			}
		}
		if (len(drift) == 1) != wantDrift || (wantDrift && !strings.Contains(drift[0], `"call_site":"smoke/plan#3"`)) {
			t.Fatalf("%s: drift rows = %v, want drift %v", prompt, drift, wantDrift)
		}
	}
}

// TestMockDriftWarningInDaemonLog checks that the daemon logs one drift warning when every call-site hit drifts.
func TestMockDriftWarningInDaemonLog(t *testing.T) {
	t.Parallel()
	root := shortTempDir(t)
	sitePath := writeRecordedCallSite(t, root)
	d := startCompletionDaemonIn(t, root, recordedMockConfig)
	for range 2 {
		got := d.run(t, append(completionArgs(t, changedSitePrompt), "--call-site", sitePath, "-o", "json")...)
		if out := decodeAttemptRunJSON(t, got); got.code != exitOK || out.Completion == nil {
			t.Fatalf("drifted completion = %+v", got)
		}
	}
	d.stop()
	var warnings []map[string]any
	for line := range strings.SplitSeq(d.logs.String(), "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == "mock.drift.threshold" {
			warnings = append(warnings, record)
		}
	}
	if len(warnings) != 1 || warnings[0]["level"] != "WARN" || warnings[0]["drifted_calls"] != 1.0 ||
		!reflect.DeepEqual(warnings[0]["call_sites"], []any{"smoke/plan#3"}) {
		t.Fatalf("drift warnings = %v, want one warning for smoke/plan#3", warnings)
	}
}

// tokensWindowLimit is the smallest max_tokens_per_hour that the configuration accepts.
const tokensWindowLimit = 1000

// TestMockAttemptRefusedByRateWindows starts the built daemon with one rate window and runs mock attempts past it.
// The calls of each case run back to back, inside one window.
// A prompt holds at most MaxCompletionPromptBytes, so the tokens case fills the window with full prompts.
func TestMockAttemptRefusedByRateWindows(t *testing.T) {
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	fullPrompt := strings.Repeat("a", leaf.MaxCompletionPromptBytes)
	for name, tc := range map[string]struct {
		limit     string
		prompt    string
		admitted  int
		refusedBy leaf.ProviderReason
	}{
		"calls": {
			limit: "max_calls_per_minute = 1\n", prompt: mockPatternPrompt, admitted: 1,
			refusedBy: leaf.ProviderCallsPerMinuteExceeded,
		},
		"tokens": {
			limit: "max_tokens_per_hour = " + strconv.Itoa(tokensWindowLimit) + "\n", prompt: fullPrompt,
			admitted: tokensWindowLimit / l0.EstimateTokens(fullPrompt), refusedBy: leaf.ProviderTokensPerHourExceeded,
		},
	} {
		t.Run(name, func(t *testing.T) {
			d := startCompletionDaemonWithConfig(t, "[system]\nroot = \".\"\n[rate_limiting]\n"+tc.limit)
			defer d.stop()
			for range tc.admitted {
				got := d.run(t, append(completionArgs(t, tc.prompt), "-o", "json")...)
				if out := decodeAttemptRunJSON(t, got); got.code != exitOK || out.Completion == nil {
					t.Fatalf("admitted attempt = %+v", got)
				}
			}
			got := d.run(t, append(completionArgs(t, tc.prompt), "-o", "json")...)
			out := decodeAttemptRunJSON(t, got)
			if got.code != exitFailure || out.Reason != string(tc.refusedBy) || out.Completion != nil {
				t.Fatalf("attempt over the window = %+v (%+v), want refusal %s", got, out, tc.refusedBy)
			}
			assertWindowRefusal(t, d, out.TraceID, tc.refusedBy)
		})
	}
}

// assertWindowRefusal checks the one journaled refusal of the trace and that the mock never started a call for it.
func assertWindowRefusal(t *testing.T, d attemptDaemon, traceID string, reason leaf.ProviderReason) {
	t.Helper()
	var refusals []daemonActivityRow
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == traceID && row.ActionType == l0.CompatibleCallStarted {
			t.Fatalf("refused trace %s started a mock call", traceID)
		}
		if row.ActionType == daemon.EventProviderAdmissionRefused {
			refusals = append(refusals, row)
		}
	}
	if len(refusals) != 1 || refusals[0].TraceID != traceID ||
		!strings.Contains(refusals[0].Payload, `"reason":"`+string(reason)+`"`) {
		t.Fatalf("refusal rows = %+v, want one %s row for trace %s", refusals, reason, traceID)
	}
	list := runExactl(t, d.binary, "log", "list", "--db", d.journal,
		"--filter", daemon.EventProviderAdmissionRefused, "-o", "json")
	if list.code != wantOK || !strings.Contains(list.stdout, traceID) {
		t.Fatalf("log list of refusals = %+v, want trace %s", list, traceID)
	}
}
