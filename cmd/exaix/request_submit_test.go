//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

func startPortalPlanDaemon(t *testing.T) planDaemon {
	t.Helper()
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	config := fmt.Sprintf(`[system]
root = "."
[[portals]]
alias = "docs"
target_path = %q
[ai]
provider = "mock"
[ai.mock]
strategy = "pattern"
[planning]
image = %q
`, target, planTestImage)
	d := startPlanDaemonConfig(t, root, config)
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal activate = %+v", got)
	}
	return d
}

func createPortalRequest(t *testing.T, d planDaemon, alias, traceID, body string) result {
	t.Helper()
	input := filepath.Join(d.root, "portal-input.md")
	if err := os.WriteFile(input, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	args := []string{"request", "create", "--config", d.config, "--file", input, "--agent", leaf.DefaultAgentRole}
	if traceID != "" {
		args = append(args, "--trace-id", traceID)
	}
	return runExactl(t, d.binary, append(args, "--portal", alias, "-o", "json")...)
}

func TestRequestSubmitBindsBeforePublish(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPortalPlanDaemon(t)
	stopped := false
	defer func() {
		if !stopped {
			d.stop()
		}
	}()
	const trace = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	input := filepath.Join(d.root, "portal-input.md")
	if err := os.WriteFile(input, []byte("---\nportal: docs\n---\n\nImplement the login page."), 0o600); err != nil {
		t.Fatal(err)
	}
	got := runExactl(t, d.binary, "request", "create", "--config", d.config,
		"--file", input, "--agent", leaf.DefaultAgentRole, "--trace-id", trace, "-o", "json")
	if got.code != wantOK {
		t.Fatalf("portal request create = %+v", got)
	}
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventRequestPlanned, "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		d.stop()
		stopped = true
		t.Fatalf("request.planned wait = %+v", wait)
	}
	assertPortalBoundBeforeDetection(t, d, trace)

	missing := createPortalRequest(t, d, "missing", "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb", "Implement another page.")
	if missing.code == wantOK {
		t.Fatalf("an unconfigured alias succeeded: %+v", missing)
	}
	if _, err := os.Stat(filepath.Join(d.root, "Workspace", "Requests", "request-bbbbbbbb.md")); !os.IsNotExist(err) {
		t.Fatalf("refused request file = %v", err)
	}
	d.stop()
	stopped = true
	stoppedResult := createPortalRequest(t, d, "docs", "cccccccc-cccc-4ccc-8ccc-cccccccccccc",
		"Implement a third page.")
	if stoppedResult.code == wantOK || !strings.Contains(stoppedResult.stderr, "daemon_unavailable") {
		t.Fatalf("stopped daemon = %+v", stoppedResult)
	}
}

func assertPortalBoundBeforeDetection(t *testing.T, d planDaemon, trace string) {
	t.Helper()
	name := requestNameForTrace(trace)
	bound := false
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventRequestPortalBound && row.TraceID == trace {
			assertPortalBindingProvenance(t, row.Payload)
			bound = true
		}
		if row.ActionType == daemon.EventFileDetected && row.Target != nil && filepath.Base(*row.Target) == name {
			if !bound {
				t.Fatal("request was detected before its binding was recorded")
			}
			return
		}
	}
	t.Fatal("request detection was not recorded")
}

func assertPortalBindingProvenance(t *testing.T, raw string) {
	t.Helper()
	var payload journalstore.PortalSubmission
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	uid, ok := daemonhost.EffectiveUID()
	if !ok || payload.Alias != "docs" || payload.PeerUID == nil || *payload.PeerUID != uid {
		t.Fatalf("binding provenance = %+v", payload)
	}
}

func TestRequestSubmitRetryAndConflict(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPortalPlanDaemon(t)
	defer d.stop()
	trace := "dddddddd-dddd-4ddd-8ddd-dddddddddddd"
	first := createPortalRequest(t, d, "docs", trace, "Implement the login page.")
	if first.code != wantOK {
		t.Fatalf("first = %+v", first)
	}
	second := createPortalRequest(t, d, "docs", trace, "Implement the login page.")
	if second.code != wantOK || !strings.Contains(second.stdout, `"outcome":"unchanged"`) {
		t.Fatalf("second = %+v", second)
	}
	if countActionRows(t, d) != 1 {
		t.Fatal("a retry wrote a second binding")
	}
	conflict := createPortalRequest(t, d, "docs", trace, "Different bytes.")
	if conflict.code == wantOK || !strings.Contains(conflict.stderr, "request_conflict") {
		t.Fatalf("conflict = %+v", conflict)
	}
	firstPath := filepath.Join(d.root, "Workspace", "Requests", "request-dddddddd.md")
	before, err := os.ReadFile(firstPath)
	if err != nil {
		t.Fatal(err)
	}
	collision := createPortalRequest(t, d, "docs", "dddddddd-eeee-4eee-8eee-eeeeeeeeeeee", "Another request.")
	if collision.code == wantOK || !strings.Contains(collision.stderr, "request_filename_collision") {
		t.Fatalf("collision = %+v", collision)
	}
	after, err := os.ReadFile(firstPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("the first request changed: %v", err)
	}
}

func countActionRows(t *testing.T, d planDaemon) int {
	t.Helper()
	count := 0
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventRequestPortalBound {
			count++
		}
	}
	return count
}

type fakeGrantIssuer struct {
	grant broker.Grant
	ok    bool
}

func (f fakeGrantIssuer) IssueGrant(context.Context, uint32, string, *int64) broker.Reply {
	return broker.Reply{
		TraceID: "t", Portal: f.grant.Alias, Generation: f.grant.Generation,
		GrantID: f.grant.ID, ExpiresAt: f.grant.ExpiresAt,
	}
}

func (f fakeGrantIssuer) GrantInfo(leaf.GrantID) (broker.Grant, bool) { return f.grant, f.ok }

func (fakeGrantIssuer) RevokeGrant(context.Context, uint32, leaf.GrantID) broker.Reply {
	return broker.Reply{}
}

func TestPortalBindingUsesGrantDeadline(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	expires := now.Add(leaf.DefaultPortalGrantTTL)
	submitter := &daemonRequestSubmitter{
		broker: fakeGrantIssuer{grant: broker.Grant{
			ID: "grant-1", PrincipalID: "uid:1000", Alias: "docs", Generation: 3, ExpiresAt: expires,
		}, ok: true},
		principal: "uid:1000",
		clock:     func() time.Time { return now },
	}
	binding := daemon.PortalBinding{
		Alias: "docs", Generation: 3, GrantID: "grant-1", ExpiresAt: expires,
	}
	if !submitter.BindingLive(t.Context(), binding) {
		t.Fatal("a live binding was refused")
	}
	before := now.Add(leaf.DefaultPortalGrantTTL - time.Second)
	submitter.clock = func() time.Time { return before }
	if !submitter.BindingLive(t.Context(), binding) {
		t.Fatal("a binding just before the deadline was refused")
	}
	submitter.clock = func() time.Time { return expires }
	if submitter.BindingLive(t.Context(), binding) {
		t.Fatal("a binding at the deadline stayed live")
	}
	wrongGeneration := binding
	wrongGeneration.Generation = 4
	if submitter.BindingLive(t.Context(), wrongGeneration) {
		t.Fatal("a stale generation stayed live")
	}
}
