//go:build linux

package main

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/daemon"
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
