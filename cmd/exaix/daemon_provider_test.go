//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/credential"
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
		l0.CompatibleCallStarted, l0.CompatibleCallFailed, daemon.EventAttemptFinished,
	}
	if !slices.Equal(actions, want) {
		t.Fatalf("public trace actions = %v, want %v", actions, want)
	}
}
