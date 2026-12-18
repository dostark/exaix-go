//go:build linux

package main

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
)

const fixtureCompletionKey = "fixture-only-phase259-key"

const fakeCompletionAgent = `#!/bin/sh
set -eu
dir=$(dirname "$0")
assets= staging= socket= agent= envfile= network= seccomp=
while [ "$#" -gt 3 ]; do
	case "$1" in
	--network=none) network=none ;;
	--security-opt=seccomp=*) seccomp=${1#--security-opt=seccomp=} ;;
	--userns=keep-id*) exit 9 ;;
	--env-file) shift; envfile=$1 ;;
	type=bind,source=*,target=/assets,readonly)
		assets=${1#type=bind,source=}; assets=${assets%,target=/assets,readonly} ;;
	type=bind,source=*,target=/staging)
		staging=${1#type=bind,source=}; staging=${staging%,target=/staging} ;;
	type=bind,source=*,target=/run/exaix/worker.sock)
		socket=${1#type=bind,source=}; socket=${socket%,target=/run/exaix/worker.sock} ;;
	type=bind,source=*,target=/opt/exaix/bin/exaix,readonly)
		agent=${1#type=bind,source=}; agent=${agent%,target=/opt/exaix/bin/exaix,readonly} ;;
	esac
	shift
done
[ "$#" -eq 3 ] && [ "$1" = "/opt/exaix/bin/exaix" ] && [ "$2" = agent ] && [ "$3" = complete ]
[ "$network" = none ] && [ "$agent" = "$dir/exaix" ]
[ -n "$seccomp" ] && [ -f "$seccomp" ] && [ "${seccomp##*/}" = seccomp.json ]
[ -d "$assets" ] && [ -d "$staging" ] && [ -S "$socket" ] && [ -f "$envfile" ]
token= timeout=
while IFS= read -r line; do
	case "$line" in
		EXA_ATTEMPT_TOKEN=*) [ -z "$token" ]; token=${line#*=} ;;
		EXA_ATTEMPT_COMPLETE_TIMEOUT_MS=*) [ -z "$timeout" ]; timeout=${line#*=} ;;
		*) exit 7 ;;
	esac
done < "$envfile"
[ -n "$token" ] && [ -n "$timeout" ]
fixture=$(mktemp -d)
trap 'rm -rf "$fixture"' EXIT
printf '36 35 0:41 / / ro,relatime - tmpfs none ro\n' > "$fixture/mountinfo"
printf '36 35 0:42 / %s ro,relatime - tmpfs none ro\n' "$assets" >> "$fixture/mountinfo"
printf 'Inter-|   Receive\n' > "$fixture/dev"
printf ' face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop\n' >> "$fixture/dev"
printf '  lo: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\n' >> "$fixture/dev"
env -i EXA_FAKE_OCI_ASSETS="$assets" EXA_FAKE_OCI_SOCKET="$socket" EXA_FAKE_OCI_STAGING="$staging" \
	EXA_FAKE_OCI_MOUNTINFO="$fixture/mountinfo" EXA_FAKE_OCI_NETDEV="$fixture/dev" \
	EXA_ATTEMPT_TOKEN="$token" EXA_ATTEMPT_COMPLETE_TIMEOUT_MS="$timeout" "$agent" agent complete
if [ -f "$dir/complete-artifact-mode" ]; then
	case "$(cat "$dir/complete-artifact-mode")" in
		missing) rm "$staging/completion.json" ;;
		changed) printf 'changed' > "$staging/completion.json" ;;
		extra) touch "$staging/extra.json" ;;
		extra-dir) mkdir "$staging/unexpected" ;;
		link) mv "$staging/completion.json" "$staging/other.json"
			ln -s other.json "$staging/completion.json" ;;
		*) exit 8 ;;
	esac
fi
`

type providerFixture struct {
	server   *httptest.Server
	requests chan string
	hits     atomic.Int32
	conns    atomic.Int32
}

func newProviderFixture(t *testing.T, model, content string) *providerFixture {
	t.Helper()
	return startProviderFixture(t, httptest.NewUnstartedServer(nil), fixtureCompletionKey, model, content)
}

// startProviderFixture serves one fixed completion to requests that carry key and counts every connection.
func startProviderFixture(t *testing.T, server *httptest.Server, key, model, content string) *providerFixture {
	t.Helper()
	fixture := &providerFixture{server: server, requests: make(chan string, 8)}
	modelWire, err := json.Marshal(model)
	if err != nil {
		t.Fatal(err)
	}
	contentWire, err := json.Marshal(content)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"model":%s,"choices":[{"message":{"role":"assistant","content":%s},`+
		`"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`,
		modelWire, contentWire)
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			fixture.conns.Add(1)
		}
	}
	server.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fixture.hits.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" ||
			r.Header.Get("Authorization") != "Bearer "+key {
			t.Error("unexpected provider request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		wire, err := io.ReadAll(io.LimitReader(r.Body, attempt.MaxCompletionFrameBytes+1))
		if err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		fixture.requests <- string(wire)
		_, _ = io.WriteString(w, body)
	})
	server.Start()
	t.Cleanup(server.Close)
	return fixture
}

func completeConfig(origin string, registered bool) string {
	cfg := fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
`, strings.TrimPrefix(origin, "http://"), origin+"/v1/chat/completions")
	if !registered {
		return cfg
	}
	return cfg + fmt.Sprintf(`[[security.egress.destinations]]
id = "test-provider"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, origin)
}

func startCompletionDaemon(t *testing.T, fixture *providerFixture, registered bool) attemptDaemon {
	t.Helper()
	return startCompletionDaemonWithKey(t, fixture, registered, fixtureCompletionKey)
}

func startCompletionDaemonWithKey(t *testing.T, fixture *providerFixture, registered bool, key string) attemptDaemon {
	t.Helper()
	t.Setenv(credential.EnvCompatTestAPIKey, key)
	return startCompletionDaemonWithConfig(t, completeConfig(fixture.server.URL, registered))
}

func startCompletionDaemonWithConfig(t *testing.T, config string) attemptDaemon {
	t.Helper()
	return startCompletionDaemonIn(t, shortTempDir(t), config)
}

// startCompletionDaemonIn starts the fake OCI completion daemon with its workspace root at root.
func startCompletionDaemonIn(t *testing.T, root, config string) attemptDaemon {
	t.Helper()
	binary := buildFakeOCIBinary(t)
	dir := filepath.Dir(binary)
	for name, data := range map[string]string{
		fakePodmanName: fakePodmanScript, "run-completion-agent": fakeCompletionAgent,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), fakeOCIDirMode); err != nil {
			t.Fatal(err)
		}
	}
	return startAttemptDaemonConfig(t, binary, root, config)
}

func completionArgs(t *testing.T, prompt string) []string {
	t.Helper()
	return completionArgsFor(t, attemptRunImage, prompt)
}

// completionArgsFor writes the prompt file and returns the complete-task arguments for image.
func completionArgsFor(t *testing.T, image, prompt string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "prompt.txt")
	if err := os.WriteFile(path, []byte(prompt), 0o600); err != nil {
		t.Fatal(err)
	}
	return []string{"--image", image, "--task", "complete", "--prompt-file", path}
}

func TestAttemptRunCompleteLocalTest(t *testing.T) {
	fixture := newProviderFixture(t, "compat-fixture-v1", "fixture completion")
	d := startCompletionDaemon(t, fixture, true)
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Category != daemon.AttemptCategoryCompleted || out.StagedFiles != 1 ||
		out.Completion == nil || out.Completion.Content != "fixture completion" || fixture.hits.Load() != 1 {
		t.Fatalf("completion = %+v, hits = %d", got, fixture.hits.Load())
	}
	const wantBody = `{"model":"compat-fixture-v1","messages":[{"role":"user","content":"question"}]}`
	if received := <-fixture.requests; received != wantBody {
		t.Fatalf("provider request = %q, want %q", received, wantBody)
	}
	assertCompletionJournal(t, d, out.TraceID)
}

// TestDaemonMeasuresRemoteCallWithTokenizer checks that the started daemon counts a remote call with the
// o200k_base tokenizer, and not with the length estimate.
func TestDaemonMeasuresRemoteCallWithTokenizer(t *testing.T) {
	const model, prompt = "compat-fixture-v1", "Hello, world!"
	const projection = `{"messages":[{"role":"user","content":"Hello, world!"}],"tools":[]}`
	want, err := tokenizer.NewO200k().CountTokens(projection, model)
	if err != nil || want == l0.EstimateTokens(projection) {
		t.Fatalf("o200k count %d, %v does not differ from the estimate", want, err)
	}
	fixture := newProviderFixture(t, model, "fixture completion")
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	config := strings.Replace(completeConfig(fixture.server.URL, true), "root = \".\"\n",
		"root = \".\"\nlog_level = \""+string(leaf.LogLevelDebug)+"\"\n", 1)
	d := startCompletionDaemonWithConfig(t, config)
	got := d.run(t, completionArgs(t, prompt)...)
	d.stop()
	if got.code != exitOK {
		t.Fatalf("completion = %+v", got)
	}
	var measures []string
	for line := range strings.SplitSeq(d.logs.String(), "\n") {
		var record struct {
			Msg         string `json:"msg"`
			Encoding    string `json:"encoding"`
			InputTokens int    `json:"input_tokens"`
		}
		if json.Unmarshal([]byte(line), &record) == nil && record.Msg == "provider.measure" {
			measures = append(measures, fmt.Sprintf("%s %d", record.Encoding, record.InputTokens))
		}
	}
	if wantMeasure := fmt.Sprintf("%s %d", l0.TokenEncodingO200kBase, want); len(measures) != 1 ||
		measures[0] != wantMeasure {
		t.Fatalf("measure records = %q, want [%s]", measures, wantMeasure)
	}
}

func assertCompletionJournal(t *testing.T, d attemptDaemon, trace string) {
	t.Helper()
	assertCompletionJournalWithout(t, d, trace, fixtureCompletionKey)
}

// assertCompletionJournalWithout checks the completion trace rows and that no payload holds key.
func assertCompletionJournalWithout(t *testing.T, d attemptDaemon, trace, key string) {
	t.Helper()
	agent, err := os.ReadFile(d.binary)
	if err != nil {
		t.Fatal(err)
	}
	var actions []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != trace {
			continue
		}
		if strings.Contains(row.Payload, key) {
			t.Fatal("provider credential in journal")
		}
		if row.ActionType == daemon.EventAttemptStarted {
			want := fmt.Sprintf(`"agent_sha256":"%x"`, sha256.Sum256(agent))
			if !strings.Contains(row.Payload, want) {
				t.Fatalf("attempt.started lacks the mounted agent digest: %s", row.Payload)
			}
		}
		actions = append(actions, row.ActionType)
	}
	want := []string{
		daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventEgressAllowed,
		l0.CompatibleCallStarted, l0.CompatibleCallCompleted, l0.CompatibleUsageRecorded, daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("completion trace = %v, want %v", actions, want)
	}
}

func TestAttemptRunCompleteUnregisteredDestination(t *testing.T) {
	fixture := newProviderFixture(t, "compat-fixture-v1", "unexpected")
	d := startCompletionDaemon(t, fixture, false)
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderDestinationUnregistered) ||
		out.Completion != nil || fixture.hits.Load() != 0 {
		t.Fatalf("unregistered destination = %+v, hits = %d", got, fixture.hits.Load())
	}
}

func TestAttemptRunCompleteEscapesOutput(t *testing.T) {
	content := "first\nsecond\x1b\u202e"
	fixture := newProviderFixture(t, "compat-fixture-v1", content)
	d := startCompletionDaemon(t, fixture, true)
	defer d.stop()
	args := completionArgs(t, "question")
	if got := d.run(t, args...); got.code != exitOK ||
		!strings.Contains(got.stdout, `Completion: first\nsecond\u001b\u202e`) {
		t.Fatalf("text output = %+v", got)
	}
	got := d.run(t, append(args, "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Completion == nil || out.Completion.Content != content {
		t.Fatalf("JSON output = %+v", got)
	}
}

func TestAttemptRunCompleteQuarantinesInvalidResult(t *testing.T) {
	fixture := newProviderFixture(t, "compat-fixture-v1", "fixture completion")
	d := startCompletionDaemon(t, fixture, true)
	defer d.stop()
	mode := filepath.Join(filepath.Dir(d.binary), "complete-artifact-mode")
	for _, value := range []string{"missing", "changed", "extra", "extra-dir", "link"} {
		t.Run(value, func(t *testing.T) {
			if err := os.WriteFile(mode, []byte(value), 0o600); err != nil {
				t.Fatal(err)
			}
			got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
			out := decodeAttemptRunJSON(t, got)
			if out.KeptDir != "" {
				defer removeKeptAttempt(t, out.KeptDir)
			}
			if got.code != exitFailure || out.Category != daemon.AttemptCategoryQuarantined ||
				out.Completion != nil || out.KeptDir == "" {
				t.Fatalf("invalid result was not quarantined: %+v", got)
			}
		})
	}
}

func TestAttemptRunCompletePreservesRefusal(t *testing.T) {
	fixture := newProviderFixture(t, "compat-fixture-v1", "unexpected")
	d := startCompletionDaemonWithKey(t, fixture, true, "")
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderCredentialMissing) ||
		out.Completion != nil || fixture.hits.Load() != 0 {
		t.Fatalf("missing credential = %+v, hits = %d", got, fixture.hits.Load())
	}
}

func TestAttemptRunCompleteFrameBounds(t *testing.T) {
	model := strings.Repeat("\x00", attempt.MaxCompletionModelBytes)
	content := strings.Repeat("\x00", attempt.MaxCompletionContentBytes)
	fixture := newProviderFixture(t, model, content)
	d := startCompletionDaemon(t, fixture, true)
	defer d.stop()
	prompt := strings.Repeat("\x00", attempt.MaxCompletionPromptBytes)
	got := d.run(t, append(completionArgs(t, prompt), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Completion == nil ||
		out.Completion.Model != model || out.Completion.Content != content {
		t.Fatalf("escaped maximum frame was refused: code=%d stderr=%s", got.code, got.stderr)
	}
	for _, invalid := range []string{"", prompt + "x", "\xff"} {
		bad := d.run(t, completionArgs(t, invalid)...)
		if bad.code != exitUsage || !strings.Contains(bad.stderr, attemptPromptInvalid) {
			t.Fatalf("invalid prompt = %+v, want exit usage", bad)
		}
	}
	if hits := fixture.hits.Load(); hits != 1 {
		t.Fatalf("provider saw %d requests, want one", hits)
	}
}

func TestAttemptRunCompleteRetriesAndStops(t *testing.T) {
	t.Run("retries 429 via real config", testAttemptRunRetries429)
	t.Run("http 503 stops after one send", testAttemptRun503StopsUnknown)
	t.Run("lost post-send reply stops after one send", testAttemptRunLostReplyStopsUnknown)
	t.Run("one-attempt opt-out disables retries", testAttemptRunOneAttemptOptOut)
	t.Run("effective timeout stops blocked fixture IO", testAttemptRunBlockedFixtureTimeout)
}

func completeRetryConfig(origin, extraAI, retryBlock string) string {
	return fmt.Sprintf(`[system]
root = "."
allow_net = [%q]
[ai]
provider = "openai-chat"
%s[ai.compatible]
profile = "local-test"
endpoint = %q
allow_insecure_loopback = true
%s[[security.egress.destinations]]
id = "test-provider"
origin = %q
purposes = ["generation"]
max_classification = "internal"
`, strings.TrimPrefix(origin, "http://"), extraAI, origin+"/v1/chat/completions", retryBlock, origin)
}

func testAttemptRunRetries429(t *testing.T) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		call := hits.Add(1)
		if call < 3 {
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_, _ = io.WriteString(w, `{"model":"compat-fixture-v1","choices":[{"message":{"role":"assistant",`+
			`"content":"retried ok"},"finish_reason":"stop"}],`+
			`"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	retryBlock := "[ai_retry]\nmax_attempts = 3\nbackoff_base_ms = 100\nretry_after_max_ms = 1000\n"
	d := startCompletionDaemonWithConfig(t, completeRetryConfig(srv.URL, "", retryBlock))
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitOK || out.Completion == nil || out.Completion.Content != "retried ok" || hits.Load() != 3 {
		t.Fatalf("retried completion = %+v, hits = %d", got, hits.Load())
	}
	assertRetriedJournalOrdinals(t, d, out.TraceID, []int{1, 2, 3})
}

func assertRetriedJournalOrdinals(t *testing.T, d attemptDaemon, trace string, wantOrdinals []int) {
	t.Helper()
	var ordinals []int
	var actions []string
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != trace {
			continue
		}
		actions = append(actions, row.ActionType)
		if row.ActionType == daemon.EventEgressAllowed {
			var payload struct {
				Ordinal int `json:"ordinal"`
			}
			if err := json.Unmarshal([]byte(row.Payload), &payload); err != nil {
				t.Fatal(err)
			}
			ordinals = append(ordinals, payload.Ordinal)
		}
	}
	if !slices.Equal(ordinals, wantOrdinals) {
		t.Fatalf("trace ordinals = %v, want %v (actions=%v)", ordinals, wantOrdinals, actions)
	}
}

func testAttemptRun503StopsUnknown(t *testing.T) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	retryBlock := "[ai_retry]\nmax_attempts = 3\nbackoff_base_ms = 100\n"
	d := startCompletionDaemonWithConfig(t, completeRetryConfig(srv.URL, "", retryBlock))
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderOutcomeUnknown) || hits.Load() != 1 {
		t.Fatalf("503 outcome = %+v, hits = %d", got, hits.Load())
	}
}

func testAttemptRunLostReplyStopsUnknown(t *testing.T) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		hj, ok := w.(http.Hijacker)
		if !ok {
			t.Error("hijacking unsupported")
			return
		}
		conn, _, err := hj.Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	retryBlock := "[ai_retry]\nmax_attempts = 3\nbackoff_base_ms = 100\n"
	d := startCompletionDaemonWithConfig(t, completeRetryConfig(srv.URL, "", retryBlock))
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderOutcomeUnknown) || hits.Load() != 1 {
		t.Fatalf("lost reply outcome = %+v, hits = %d", got, hits.Load())
	}
}

func testAttemptRunOneAttemptOptOut(t *testing.T) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	retryBlock := "[ai_retry]\nmax_attempts = 1\nbackoff_base_ms = 100\n"
	d := startCompletionDaemonWithConfig(t, completeRetryConfig(srv.URL, "", retryBlock))
	defer d.stop()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderErrorReason) || hits.Load() != 1 {
		t.Fatalf("one-attempt outcome = %+v, hits = %d", got, hits.Load())
	}
}

func testAttemptRunBlockedFixtureTimeout(t *testing.T) {
	t.Helper()
	var hits atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})
	t.Setenv(credential.EnvCompatTestAPIKey, fixtureCompletionKey)
	retryBlock := "[ai_retry]\nmax_attempts = 3\nbackoff_base_ms = 100\ntimeout_per_request_ms = 5000\n" +
		"[ai_timeout]\ndefault_ms = 5000\n"
	d := startCompletionDaemonWithConfig(t, completeRetryConfig(srv.URL, "timeout_ms = 150\n", retryBlock))
	defer d.stop()
	started := time.Now()
	got := d.run(t, append(completionArgs(t, "question"), "-o", "json")...)
	elapsed := time.Since(started)
	out := decodeAttemptRunJSON(t, got)
	if got.code != exitFailure || out.Reason != string(leaf.ProviderOutcomeUnknown) ||
		hits.Load() != 1 || elapsed > 5*time.Second {
		t.Fatalf("blocked timeout = %+v, hits=%d, elapsed=%v", got, hits.Load(), elapsed)
	}
}
