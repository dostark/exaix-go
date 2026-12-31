//go:build linux

package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestDaemonStatusReportsRequestPlanningCapability(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	status := runExactl(t, d.binary, "daemon", "status", "--config", d.config, "-o", "json")
	if status.code != wantOK || !strings.Contains(status.stdout, `"request_planning": "factory_slice"`) {
		t.Fatalf("status = %+v", status)
	}
}

func TestPortalFileWithoutBindingRefused(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	const traceID = "11111111-1111-4111-8111-111111111111"
	writeHostileRequest(t, d.root, "request-aaaaaaaa.md",
		"---\ntrace_id: "+traceID+"\nagent_role: default\nportal: docs\n---\n\nDo it.\n")
	waitJournalRows(t, d, 1, func(row daemonActivityRow) bool { return row.TraceID == traceID },
		daemon.EventRequestInvalid)
	// Planning the next request proves that the single controller finished the refusal.
	next := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	waitJournalRows(t, d, 1, func(row daemonActivityRow) bool { return row.TraceID == next.TraceID },
		daemon.EventRequestPlanned)
	refused := false
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.TraceID != traceID {
			continue
		}
		if row.ActionType == daemon.EventAttemptStarted || row.ActionType == l0.CompatibleCallStarted ||
			row.ActionType == string(schemas.FactoryEventRunStateChanged) {
			t.Fatalf("refused portal file started %s", row.ActionType)
		}
		if row.ActionType == daemon.EventRequestInvalid &&
			strings.Contains(row.Payload, `"reason":"portal_binding_missing"`) {
			refused = true
		}
	}
	if !refused {
		t.Fatal("portal file without binding lacked a portal_binding_missing refusal")
	}
}

// TestRestartParksUnplannedPortalRequest parks a bound portal request after the daemon that issued its grant stops.
// Grants live only in the broker, so the restarted daemon refuses the binding before any attempt (D-261-13).
func TestRestartParksUnplannedPortalRequest(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	root := shortTempDir(t)
	target := filepath.Join(root, "portal-target")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	const traceID = "abababab-abab-4bab-8bab-abababababab"
	first := startActivatedPortalDaemon(t, root, portalPlanDaemonConfig(target, ""))
	got := createPortalRequest(t, first, "docs", traceID, "Review the portal docs.")
	if got.code != wantOK {
		first.stop()
		t.Fatalf("portal request = %+v", got)
	}
	skipped := runExactl(t, first.binary, "log", "wait", "--db", first.journal,
		"--event", daemon.EventRequestSkipped, "--since-rowid", "0", "--timeout", "30")
	first.stop()
	if skipped.code != wantOK {
		t.Fatalf("request.skipped wait = %+v", skipped)
	}
	restarted := startPlanDaemonConfig(t, root, portalPlanDaemonConfig(target, planTestImage))
	parked := runExactl(t, restarted.binary, "log", "wait", "--db", restarted.journal,
		"--event", l1.JournalActionSecurityEvaluated, "--since-rowid", "0", "--timeout", "30")
	restarted.stop()
	if parked.code != wantOK {
		t.Logf("daemon logs: %s", restarted.logs.String())
		t.Fatalf("park wait = %+v", parked)
	}
	assertPortalRequestParked(t, traceID, readDaemonActivityRows(t, restarted.journal))
	logs := restarted.logs.String()
	if !strings.Contains(logs, `"binding_refusal":"grant_not_found"`) ||
		!strings.Contains(logs, `"reason":"portal_binding_stale"`) {
		t.Fatalf("run.parked record lacks the broker reason: %s", logs)
	}
}

func assertPortalRequestParked(t *testing.T, traceID string, rows []daemonActivityRow) {
	t.Helper()
	var states []leaf.RunState
	for _, row := range rows {
		if row.TraceID != traceID {
			continue
		}
		switch row.ActionType {
		case daemon.EventAttemptStarted, l0.CompatibleCallStarted:
			t.Fatalf("refused request started %s", row.ActionType)
		case string(schemas.FactoryEventRunStateChanged):
			event, err := schemas.DecodeFactoryEvent([]byte(row.Payload), schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			states = append(states, event.RunState.Value)
		}
	}
	want := []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateParked}
	if !slices.Equal(states, want) {
		t.Fatalf("run states = %v, want %v", states, want)
	}
}

func TestPlanningPortalRequiresBoundGrantAndDestination(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPortalPlanDaemon(t)
	defer d.stop()
	got := createPortalRequest(t, d, "docs", "eeeeeeee-eeee-4eee-8eee-eeeeeeeeeeee",
		"Implement the portal page.")
	if got.code != wantOK {
		t.Fatalf("portal request = %+v", got)
	}
	wait := runExactl(t, d.binary, "log", "wait", "--db", d.journal,
		"--event", daemon.EventRequestPlanned, "--since-rowid", "0", "--timeout", "10")
	if wait.code != wantOK {
		d.stop()
		t.Logf("daemon logs: %s", d.logs.String())
		for _, row := range readDaemonActivityRows(t, d.journal) {
			t.Logf("%s %s %s", row.TraceID, row.ActionType, row.Payload)
		}
		t.Fatalf("request.planned wait = %+v", wait)
	}
	sawList, sawDenied, sawPlan := false, false, false
	for _, row := range readDaemonActivityRows(t, d.journal) {
		switch row.ActionType {
		case "broker.portal.list.completed":
			sawList = true
		case "broker.portal.list.denied":
			sawDenied = true
		case daemon.EventAttemptStarted:
			sawPlan = true
		}
	}
	if !sawList || sawDenied || !sawPlan {
		t.Fatalf("list=%t denied=%t plan=%t", sawList, sawDenied, sawPlan)
	}
}

func TestHostileRequestFilesFailClosedWithoutAttempt(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	cases := map[string]string{
		"request-bbbbbbbb.md": "---\ntrace_id: [\n---\n\nBroken.\n",
		"request-cccccccc.md": "---\nagent_role: default\n---\n\nMissing trace.\n",
	}
	flowTraversal := "---\ntrace_id: 22222222-2222-4222-8222-222222222222\nflow: nope\n---\n\nFlow.\n"
	roleTraversal := "---\ntrace_id: 33333333-3333-4333-8333-333333333333\nagent_role: ../secret\n---\n\nTraversal.\n"
	portalTraversal := "---\ntrace_id: 44444444-4444-4444-8444-444444444444\n" +
		"agent_role: default\nportal: ../secret\n---\n\nTraversal.\n"
	cases["request-dddddddd.md"], cases["request-eeeeeeee.md"], cases["request-ffffffff.md"] =
		flowTraversal, roleTraversal, portalTraversal
	for name, body := range cases {
		writeHostileRequest(t, d.root, name, body)
	}
	oversized := strings.Repeat("x", schemas.MaxDocumentBytes+1)
	writeHostileRequest(t, d.root, "request-99999999.md", oversized)
	waitJournalRows(t, d, len(cases)+1, func(daemonActivityRow) bool { return true }, requestRefusalEvents()...)
	for _, row := range readDaemonActivityRows(t, d.journal) {
		if row.ActionType == daemon.EventAttemptStarted {
			t.Fatalf("a hostile request started an attempt: %s", row.Payload)
		}
	}

	requestsDir, _, err := platform.OpenLocalDir(d.root, "Workspace", "Requests")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = requestsDir.Close() }()
	requests := daemonRequestFiles{requestsRoot: requestsDir}
	symlinkPath := filepath.Join(d.root, "Workspace", "Requests", "request-77777777.md")
	if symlinkErr := os.Symlink(filepath.Join(d.root, "request-input.md"), symlinkPath); symlinkErr != nil {
		t.Fatal(symlinkErr)
	}
	_, err = requests.ReadRequestFile(t.Context(), "request-77777777.md")
	if !errors.Is(err, daemon.ErrRequestSymlink) {
		t.Fatalf("symlink read = %v, want ErrRequestSymlink", err)
	}
}

func TestPlanViewNeverReadBackAsTruth(t *testing.T) {
	t.Setenv("EXA_LLM_PROVIDER", string(leaf.ProviderMock))
	d := startPlanDaemon(t)
	defer d.stop()
	created := d.createRequest(t, "Implement the login page with tests.", leaf.DefaultAgentRole)
	d.waitPlanned(t)
	digest := stateDigest(t, d, created.TraceID)
	before := readPlanObject(t, d, created.TraceID, digest)
	viewPath := filepath.Join(d.root, "Workspace", "Plans", created.RequestID+"_plan.md")
	if err := os.WriteFile(viewPath, []byte("tampered"), 0o600); err != nil {
		t.Fatal(err)
	}
	after := readPlanObject(t, d, created.TraceID, digest)
	if string(before) != string(after) {
		t.Fatal("the plan object changed when the view changed")
	}
	if err := os.Remove(viewPath); err != nil {
		t.Fatal(err)
	}
	if got := stateDigest(t, d, created.TraceID); got != digest {
		t.Fatalf("state digest = %q, want %q", got, digest)
	}

	requestsRoot, _, err := platform.OpenLocalDir(d.root, "Workspace", "Requests")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = requestsRoot.Close() }()
	plansRoot, _, err := platform.OpenLocalDir(d.root, "Workspace", "Plans")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = plansRoot.Close() }()
	plans := filepath.Join(d.root, "Workspace", "Plans")
	target := filepath.Join(d.root, "other-plans")
	if err := os.Mkdir(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(plans); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, plans); err != nil {
		t.Fatal(err)
	}
	files := daemonRequestFiles{requestsRoot: requestsRoot, plansRoot: plansRoot}
	_ = files.WritePlanView(t.Context(), "x_plan.md", []byte("x"))
	if _, statErr := os.Stat(filepath.Join(target, "x_plan.md")); !os.IsNotExist(statErr) {
		t.Fatal("the retained Plans root followed the replacement symlink")
	}
}

// requestRefusalEvents returns the journal actions that refuse a watched request file.
func requestRefusalEvents() []string {
	return []string{
		daemon.EventRequestInvalid, daemon.EventFrontmatterInvalid, daemon.EventFrontmatterMissingTraceID,
		daemon.EventFileParseFailed,
	}
}

func writeHostileRequest(t *testing.T, root, name, body string) {
	t.Helper()
	dir := filepath.Join(root, "Workspace", "Requests")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// waitJournalRows returns when want rows with one of events satisfy keep.
// Each round blocks in `exactl log wait` for the next row with one of events, so the test waits for
// journaled events and has no sleep or poll interval of its own.
func waitJournalRows(t *testing.T, d planDaemon, want int, keep func(daemonActivityRow) bool, events ...string) {
	t.Helper()
	for {
		matched, since := 0, int64(0)
		for _, row := range readDaemonActivityRows(t, d.journal) {
			if !slices.Contains(events, row.ActionType) {
				continue
			}
			since = max(since, row.RowID)
			if keep(row) {
				matched++
			}
		}
		if matched >= want {
			return
		}
		args := []string{"log", "wait", "--db", d.journal, "--since-rowid", strconv.FormatInt(since, 10)}
		for _, event := range events {
			args = append(args, "--event", event)
		}
		if got := runExactl(t, d.binary, args...); got.code != wantOK {
			t.Fatalf("log wait for %v after rowid %d = %+v (matched %d of %d)", events, since, got, matched, want)
		}
	}
}
