//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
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
		daemon.EventAttemptQualified, daemon.EventAttemptStarted, daemon.EventEgressAllowed,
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
func TestProviderBackoffSeams(t *testing.T) {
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
func TestStrictRecordedMockWithoutFixturesAnswersByPattern(t *testing.T) {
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
