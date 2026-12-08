//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	liveMockScriptedReply = "Default mock response"
	liveMockSiteReply     = "call site reply"
	liveMockSitePrompt    = "Recorded call site prompt"
	liveMockSiteFile      = "call_site.json"
	liveMockSiteJSON      = `{"scenarioId":"smoke","stepId":"plan","callIndex":3}`
	// Output costs $0.50 per 1M tokens on the OpenAI route, so this limit estimates $0.005.
	// The DeepSeek leg leaves $0.0016 of the $1 cap.
	liveLunaMaxTokens = 10_000
	// Each record name marks a step that only a remote call takes.
	liveCredentialRecord = `"msg":"credential.lookup"`
	liveEgressRecord     = `"msg":"egress.request"`
	liveJournalDir       = ".exa"
	liveJournalFile      = "journal.db"
)

// liveMockCase is one mock strategy attempt and the result the strategy specifies.
type liveMockCase struct {
	name, config, prompt, content string
	reason                        leaf.ProviderReason
	callSite                      bool
	minDurationMS                 int64
}

func liveMockConfig(strategy leaf.MockStrategy, extra string) string {
	return fmt.Sprintf("[system]\nroot = \".\"\n[ai.mock]\nstrategy = %q\n%s", strategy, extra)
}

func liveMockCases(t *testing.T) []liveMockCase {
	t.Helper()
	mock, err := l0.NewMockProvider(l0.MockSettings{Strategy: leaf.MockStrategyPattern}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	pattern, err := mock.Reply(l0.MockRequest{Prompt: mockPatternPrompt})
	if err != nil {
		t.Fatal(err)
	}
	return []liveMockCase{
		{
			name: "pattern", config: liveMockConfig(leaf.MockStrategyPattern, ""), prompt: mockPatternPrompt,
			content: pattern.Content,
		},
		{
			name:   "recorded",
			config: liveMockConfig(leaf.MockStrategyRecorded, "fixtures_dir = \""+mockFixturesDir+"\"\n"),
			prompt: liveMockSitePrompt, content: liveMockSiteReply, callSite: true,
		},
		{
			name: "scripted", config: liveMockConfig(leaf.MockStrategyScripted, ""), prompt: livePrompt,
			content: liveMockScriptedReply,
		},
		{
			name: "failing", config: liveMockConfig(leaf.MockStrategyFailing, ""), prompt: livePrompt,
			reason: leaf.ProviderErrorReason,
		},
		{
			name: "slow", config: liveMockConfig(leaf.MockStrategySlow, ""), prompt: livePrompt,
			content: liveMockScriptedReply, minDurationMS: leaf.MockDelayMs,
		},
	}
}

// TestLiveMockStrategiesInAttempt runs every mock strategy in a real container of the CGO-free build.
// No provider key is set, so a credential lookup or a remote call would show in the daemon log.
func TestLiveMockStrategiesInAttempt(t *testing.T) {
	image := liveCompletionImage(t)
	unsetSelectionEnv(t)
	unsetLiveProviderKeys(t)
	t.Setenv(l0.EnvLLMProvider, string(leaf.ProviderMock))
	binary := buildBinary(t)
	assertStandaloneBuild(t, binary)
	for _, tc := range liveMockCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			root := shortTempDir(t)
			args := completionArgsFor(t, image, tc.prompt)
			if tc.callSite {
				args = append(args, "--call-site", writeLiveCallSite(t, root))
			}
			d := startAttemptDaemonConfig(t, binary, root, tc.config)
			got := d.run(t, append(args, "-o", "json")...)
			d.stop()
			out := decodeAttemptRunJSON(t, got)
			assertLiveMockResult(t, tc, got, out)
			assertLiveMockTrace(t, d, tc, out.TraceID)
			assertNoRemoteCall(t, d, out.TraceID)
			assertLiveJournalVerifies(t, d)
			assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
				[]attempt.CheckResult{{AttemptID: out.AttemptID}})
			t.Logf("receipt: strategy=%s exit=%d category=%s reason=%s trace=%s log_verify=ok",
				tc.name, got.code, out.Category, out.Reason, out.TraceID)
		})
	}
	t.Run("no network", func(t *testing.T) { checkMockWorkerHasNoNetwork(t, image) })
}

func unsetLiveProviderKeys(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		credential.EnvOpenAIAPIKey, credential.EnvDeepSeekAPIKey, credential.EnvDBusSessionBusAddress,
	} {
		t.Setenv(key, "")
	}
}

// writeLiveCallSite writes the recorded fixture for the call site and returns the call-site file.
func writeLiveCallSite(t *testing.T, root string) string {
	t.Helper()
	writeMockFixture(t, root, "site.json", `{"promptHash":"`+l0.HashMockPrompt(liveMockSitePrompt)+`",`+
		`"promptPreview":"Recorded","response":"`+liveMockSiteReply+`","model":"recorded-model",`+
		`"tokens":{"input":1,"output":2},"recordedAt":"2026-12-01T00:00:00.000Z","callSite":`+liveMockSiteJSON+`}`)
	path := filepath.Join(t.TempDir(), liveMockSiteFile)
	if err := os.WriteFile(path, []byte(liveMockSiteJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func assertLiveMockResult(t *testing.T, tc liveMockCase, got result, out attemptRunJSON) {
	t.Helper()
	if tc.reason != "" {
		if got.code != exitFailure || out.Reason != string(tc.reason) || out.Completion != nil {
			t.Fatalf("%s attempt = %+v (%+v), want refusal %s", tc.name, got, out, tc.reason)
		}
		return
	}
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.StagedFiles != 1 ||
		out.Completion == nil || out.Completion.Content != tc.content {
		t.Fatalf("%s attempt = %+v (%+v), want content %q", tc.name, got, out, tc.content)
	}
}

// assertLiveMockTrace checks the qualified profile and the strategy's own call row.
func assertLiveMockTrace(t *testing.T, d attemptDaemon, tc liveMockCase, traceID string) {
	t.Helper()
	var qualified bool
	var completed, failed []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		switch {
		case row.TraceID != traceID:
		case row.ActionType == daemon.EventAttemptQualified:
			qualified = strings.Contains(row.Payload, `"qualified":true`)
		case row.ActionType == l0.CompatibleCallCompleted:
			completed = append(completed, row.Payload)
		case row.ActionType == l0.CompatibleCallFailed:
			failed = append(failed, row.Payload)
		}
	}
	if !qualified {
		t.Fatalf("%s: the trace has no qualified attempt profile", tc.name)
	}
	if tc.reason != "" {
		if len(failed) != 1 || !strings.Contains(failed[0], `"providerReasonCode":"`+string(tc.reason)+`"`) {
			t.Fatalf("%s: failed rows = %v", tc.name, failed)
		}
		return
	}
	if len(completed) != 1 {
		t.Fatalf("%s: completed rows = %v", tc.name, completed)
	}
	var payload l0.MockCallCompletedPayload
	if err := json.Unmarshal([]byte(completed[0]), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.DurationMS < tc.minDurationMS {
		t.Fatalf("%s call took %d ms, want at least %d ms", tc.name, payload.DurationMS, tc.minDurationMS)
	}
}

// assertNoRemoteCall checks that the trace holds no egress permit and that the daemon looked up no credential.
func assertNoRemoteCall(t *testing.T, d attemptDaemon, traceID string) {
	t.Helper()
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID == traceID && row.ActionType == daemon.EventEgressAllowed {
			t.Fatalf("trace %s holds an egress permit: %s", traceID, row.Payload)
		}
	}
	if logs := d.logs.String(); strings.Contains(logs, liveCredentialRecord) ||
		strings.Contains(logs, liveEgressRecord) {
		t.Fatalf("the daemon logged a credential lookup or an egress request:\n%s", logs)
	}
}

// checkMockWorkerHasNoNetwork runs the inspection build under the mock route. Its worker dials a host listener.
func checkMockWorkerHasNoNetwork(t *testing.T, image string) {
	t.Helper()
	binary := buildTaggedPrograms(t, liveInspectTag, cgoDisabled)
	listener, hostAddr := listenAllInterfaces(t)
	server := httptest.NewUnstartedServer(nil)
	_ = server.Listener.Close()
	server.Listener = listener
	server.Start()
	t.Cleanup(server.Close)
	d := startAttemptDaemonConfig(t, binary, shortTempDir(t), liveMockConfig(leaf.MockStrategyScripted, ""))
	got := d.run(t, append(completionArgsFor(t, image, liveDialPrefix+hostAddr), "-o", "json")...)
	d.stop()
	out := decodeAttemptRunJSON(t, got)
	if out.KeptDir != "" {
		defer removeKeptAttempt(t, out.KeptDir)
	}
	if out.Category != daemon.AttemptCategoryQuarantined || out.KeptDir == "" {
		t.Fatalf("inspection attempt = %+v (%+v)", got, out)
	}
	_, inspection := readLiveInspection(t, out.KeptDir)
	assertDirectDialFailed(t, inspection.DirectDial, hostAddr)
	assertNoRemoteCall(t, d, out.TraceID)
	t.Logf("receipt: category=%s trace=%s direct_dial=%q", out.Category, out.TraceID, inspection.DirectDial)
}

// TestLiveDailyCapAcrossRestart journals paid spend in one run, then refuses a paid attempt of a new daemon.
// The first run reaches a pinned TLS fake. No run reaches a real provider, because no provider key is set.
func TestLiveDailyCapAcrossRestart(t *testing.T) {
	image := liveCompletionImage(t)
	unsetSelectionEnv(t)
	binary := buildBinary(t)
	root := shortTempDir(t)
	journalDir := filepath.Join(root, liveJournalDir)
	if err := os.MkdirAll(journalDir, 0o700); err != nil {
		t.Fatal(err)
	}
	journal := openBudgetJournal(t, root, filepath.Join(journalDir, liveJournalFile), time.Now)
	server := deepSeekBudgetServer(t, budgetNearCap)
	if err := journal.run(deepSeekBudgetConfig(budgetCapLine), server); err != nil {
		t.Fatalf("DeepSeek run: %v", err)
	}
	if usage := journal.usage(); usage.ChargedNUSD != budgetNearCapNUSD || server.hits.Load() != 1 {
		t.Fatalf("DeepSeek run journaled %+v after %d sends, want $0.9984 after one send", usage, server.hits.Load())
	}
	if err := journal.store.Close(); err != nil {
		t.Fatal(err)
	}
	unsetLiveProviderKeys(t)
	refused, d := runLivePaidAttempt(t, binary, root, image)
	if refused.Reason != string(leaf.ProviderBudgetExceeded) || server.hits.Load() != 1 {
		t.Fatalf("restarted OpenAI attempt = %+v after %d sends, want budget_exceeded", refused, server.hits.Load())
	}
	assertNoRemoteCall(t, d, refused.TraceID)
	list := runExactl(t, binary, "log", "list", "--db", filepath.Join(journalDir, liveJournalFile),
		"--filter", daemon.EventProviderAdmissionRefused, "-o", "json")
	if list.code != wantOK || !strings.Contains(list.stdout, refused.TraceID) ||
		!strings.Contains(list.stdout, string(leaf.ProviderBudgetExceeded)) {
		t.Fatalf("log list of refusals = %+v, want trace %s", list, refused.TraceID)
	}
	control, controlDaemon := runLivePaidAttempt(t, binary, shortTempDir(t), image)
	if control.Reason != string(leaf.ProviderCredentialUnavailable) ||
		!strings.Contains(controlDaemon.logs.String(), liveCredentialRecord) {
		t.Fatalf("empty-ledger OpenAI attempt = %+v, want admission, a credential lookup and %s",
			control, leaf.ProviderCredentialUnavailable)
	}
	t.Logf("receipt: deepseek_sends=1 charged_nusd=%d refused=%s trace=%s control=%s",
		budgetNearCapNUSD, refused.Reason, refused.TraceID, control.Reason)
}

// runLivePaidAttempt runs one capped OpenAI attempt in a new daemon on root and returns its result.
func runLivePaidAttempt(t *testing.T, binary, root, image string) (attemptRunJSON, attemptDaemon) {
	t.Helper()
	d := startAttemptDaemonConfig(t, binary, root, openAIBudgetConfig(liveLunaMaxTokens)+liveOneAttemptRetry)
	got := d.run(t, append(completionArgsFor(t, image, livePrompt), "-o", "json")...)
	d.stop()
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Completion != nil {
		t.Fatalf("paid attempt = %+v (%+v), want a refusal", got, out)
	}
	assertLiveJournalVerifies(t, d)
	assertNoLeftoverAttemptContainers(t, string(attempt.BackendPodman),
		[]attempt.CheckResult{{AttemptID: out.AttemptID}})
	return out, d
}
