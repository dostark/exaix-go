//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

func startPortalPlanDaemon(t *testing.T) planDaemon {
	t.Helper()
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	return startActivatedPortalDaemon(t, root, portalPlanDaemonConfig(target, planTestImage))
}

// portalPlanDaemonConfig names one docs portal. An empty image leaves planning unavailable.
func portalPlanDaemonConfig(target, image string) string {
	config := fmt.Sprintf(`[system]
root = "."
[quality_gate]
enabled = false
[[portals]]
alias = "docs"
target_path = %q
[ai]
provider = "mock"
[ai.mock]
strategy = "pattern"
`, target)
	if image != "" {
		config += fmt.Sprintf("[planning]\nimage = %q\n", image)
	}
	return config
}

var portalTargetPathPattern = regexp.MustCompile(`target_path = "([^"]+)"`)

func ensurePortalGitRepo(t *testing.T, config string) {
	t.Helper()
	for _, match := range portalTargetPathPattern.FindAllStringSubmatch(config, -1) {
		target := match[1]
		if _, err := os.Stat(filepath.Join(target, ".git")); err == nil {
			continue
		}
		for _, args := range [][]string{
			{"init", "-q"},
			{"symbolic-ref", "HEAD", "refs/heads/main"},
			{"config", "user.name", "Exaix Test"},
			{"config", "user.email", "exaix@example.invalid"},
			{"commit", "-q", "--allow-empty", "-m", "base"},
		} {
			cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", target}, args...)...)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v: %v\n%s", args, err, out)
			}
		}
	}
}

func startActivatedPortalDaemon(t *testing.T, root, config string) planDaemon {
	t.Helper()
	ensurePortalGitRepo(t, config)
	d := startPlanDaemonConfig(t, root, config)
	got := runExactl(t, d.binary, "portal", "activate", "docs", "--config", d.config, "-o", "json")
	if got.code != wantOK {
		d.stop()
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
	expectedBase := portalConfigBaseSHA(t, d.config)
	name := requestNameForTrace(trace)
	bound := false
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventRequestPortalBound && row.TraceID == trace {
			assertPortalBindingProvenance(t, row.Payload, expectedBase)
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

func assertPortalBindingProvenance(t *testing.T, raw, expectedBase string) {
	t.Helper()
	var payload journalstore.PortalSubmission
	if err := json.Unmarshal([]byte(raw), &payload); err != nil {
		t.Fatal(err)
	}
	uid, ok := daemonhost.EffectiveUID()
	if !ok || payload.Alias != "docs" || payload.PeerUID == nil || *payload.PeerUID != uid ||
		payload.SubmittedBaseSHA != expectedBase {
		t.Fatalf("binding provenance = %+v, want submitted base %s", payload, expectedBase)
	}
}

func portalConfigBaseSHA(t *testing.T, configPath string) string {
	t.Helper()
	raw, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	match := portalTargetPathPattern.FindStringSubmatch(string(raw))
	if len(match) != 2 {
		t.Fatalf("config %s lacks one portal target path", configPath)
	}
	out, err := exec.CommandContext(t.Context(), "git", "-C", match[1], "rev-parse", "refs/heads/main").
		CombinedOutput()
	if err != nil {
		t.Fatalf("git rev-parse main: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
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

func (f fakeGrantIssuer) BindingRefusal(_ uint32, grantID leaf.GrantID, alias string, generation uint64) broker.Reason {
	if !f.ok || grantID != f.grant.ID || alias != f.grant.Alias || generation != f.grant.Generation {
		return broker.ReasonGrantNotFound
	}
	return ""
}

func (fakeGrantIssuer) RevokeGrant(context.Context, uint32, leaf.GrantID) broker.Reply {
	return broker.Reply{}
}

// TestPortalBindingUsesGrantDeadline checks one durable binding against the real broker rule.
// Expiry, revocation and reactivation each report their own broker reason.
func TestPortalBindingUsesGrantDeadline(t *testing.T) {
	t.Parallel()
	const uid uint32 = 1000
	now := time.Unix(100, 0).UTC()
	portal := openBindingTestPortal(t, func() time.Time { return now })
	submitter := &daemonRequestSubmitter{broker: portal, uid: uid}
	activate := func() {
		t.Helper()
		if reply := portal.Activate(t.Context(), uid, "docs"); reply.Reason != "" {
			t.Fatalf("activate: %+v", reply)
		}
	}
	issue := func() daemon.PortalBinding {
		t.Helper()
		reply := portal.IssueGrant(t.Context(), uid, "docs", nil)
		if reply.Reason != "" {
			t.Fatalf("issue: %+v", reply)
		}
		return daemon.PortalBinding{
			Alias: reply.Portal, Generation: reply.Generation, GrantID: reply.GrantID, ExpiresAt: reply.ExpiresAt,
		}
	}
	activate()
	binding := issue()
	assertBindingRefusal(t, submitter, binding, "")
	now = binding.ExpiresAt.Add(-time.Second)
	assertBindingRefusal(t, submitter, binding, "")
	now = binding.ExpiresAt
	assertBindingRefusal(t, submitter, binding, broker.ReasonGrantExpired)
	now = time.Unix(100, 0).UTC()
	wrongGeneration := binding
	wrongGeneration.Generation++
	assertBindingRefusal(t, submitter, wrongGeneration, broker.ReasonStaleGeneration)
	if reply := portal.RevokeGrant(t.Context(), uid, binding.GrantID); reply.Reason != "" {
		t.Fatalf("revoke: %+v", reply)
	}
	assertBindingRefusal(t, submitter, binding, broker.ReasonGrantRevoked)
	binding = issue()
	if reply := portal.Deactivate(t.Context(), uid, "docs"); reply.Reason != "" {
		t.Fatalf("deactivate: %+v", reply)
	}
	activate()
	assertBindingRefusal(t, submitter, binding, broker.ReasonStaleGeneration)
}

func assertBindingRefusal(
	t *testing.T, submitter *daemonRequestSubmitter, binding daemon.PortalBinding, want broker.Reason,
) {
	t.Helper()
	if got := submitter.BindingRefusal(t.Context(), binding); got != string(want) {
		t.Fatalf("BindingRefusal = %q, want %q", got, want)
	}
}

func openBindingTestPortal(t *testing.T, clock func() time.Time) *broker.Broker {
	t.Helper()
	root := t.TempDir()
	store, err := journalstore.Open(filepath.Join(root, "journal.db"), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if schemaErr := store.EnsureSchema(t.Context()); schemaErr != nil {
		t.Fatal(schemaErr)
	}
	startup := l1.StartupConfig{Config: schemas.Config{
		Portals: []schemas.PortalPermissions{{Alias: "docs", TargetPath: root}},
	}}
	portal, err := openDaemonPortalWithGitTrustedDirs(startup, "instance", store, nil, clock,
		testGitTrustedDirs(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = portal.Close() })
	return portal.broker
}
