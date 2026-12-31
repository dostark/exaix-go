//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planWorkspaceRunID = leaf.RunID("99999999-8888-4777-8666-555555555555")
	planApprovedSource = "---\nstatus: review\nrequest_id: request-11111111\n---\nPlan.\n"
	planPreviousActive = "---\nstatus: approved\n---\nPrevious plan.\n"
)

var planGrantPattern = regexp.MustCompile(
	`^grant-[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

// planFixture is one workspace that holds a planned portal run and a planned workspace run.
type planFixture struct {
	binary  string
	root    string
	config  string
	body    string
	journal string
	startup l1.StartupConfig
	digest  leaf.Digest
}

func newPlanFixture(t *testing.T) planFixture {
	t.Helper()
	root := shortTempDir(t)
	body := fmt.Sprintf("[system]\nroot = \".\"\n[[portals]]\nalias = \"app\"\ntarget_path = %q\n", t.TempDir())
	f := planFixture{
		binary: buildFakeOCIBinary(t), root: root, body: body, config: writeDaemonConfig(t, root, body),
		journal: filepath.Join(root, planTestRuntime, "journal.db"),
	}
	runtimeDir, err := daemonhost.OpenRuntimeDir(root, planTestRuntime)
	if err != nil {
		t.Fatal(err)
	}
	if err = runtimeDir.Close(); err != nil {
		t.Fatal(err)
	}
	f.startup, _, err = loadDaemonStartupConfig(t.Context(), f.config, "plan-fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	f.withStore(t, func(store *journalstore.Store, runs daemon.RunDirectoryFactory) {
		if err = store.EnsureSchema(t.Context()); err != nil {
			t.Fatal(err)
		}
		f.digest = seedPlanRun(t, &planningSetup{journal: newCheckpointedJournal(store, nil)}, runs)
		seedWorkspaceRun(t, store, runs)
	})
	for _, dir := range []string{"Plans", "Active"} {
		if err = os.MkdirAll(f.path("Workspace", dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	f.writeView(t, "Plans", planApprovedSource)
	return f
}

// withStore opens the journal and the run root in this process for one setup or check.
func (f planFixture) withStore(t *testing.T, use func(*journalstore.Store, daemon.RunDirectoryFactory)) {
	t.Helper()
	store, err := journalstore.Open(f.journal, journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	runRoot, cleanup, err := openPlanningRunRoot(f.root, f.startup)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	use(store, func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	})
}

// seedWorkspaceRun stores a planned run that has no portal.
func seedWorkspaceRun(t *testing.T, store *journalstore.Store, runs daemon.RunDirectoryFactory) {
	t.Helper()
	run, err := schemas.EncodeRun(schemas.Run{
		RunID: planWorkspaceRunID, RequestID: "request-99999999", Deliverable: leaf.DeliverableCodeChange,
		Requester:     schemas.RunRequesterClaim{Subject: "local-operator"},
		Agent:         schemas.RunAgent{Blueprint: "coder", Model: "mock", Version: "1.0.0"},
		Repository:    schemas.RunRepository{ID: "workspace", BaseRef: "none", BaseSHA: strings.Repeat("0", 40)},
		WorkingBranch: "feat/request-99999999", WorkflowVersion: "1.0.0",
	})
	if err != nil {
		t.Fatal(err)
	}
	plan := planFixtureBytes(t)
	publishRunSlot(t, runs, planWorkspaceRunID, l1.RunSlotRun, "definition", run)
	publishRunSlot(t, runs, planWorkspaceRunID, l1.RunSlotPlan, daemon.PlanSlotItem, plan)
	seedPlanStatesWithRunDigest(t, newCheckpointedJournal(store, nil), planWorkspaceRunID,
		daemon.PlanReplyDigest(plan), daemon.PlanReplyDigest(run))
}

func planFixtureBytes(t *testing.T) []byte {
	t.Helper()
	plan, err := schemas.EncodePlan(schemas.Plan{
		Description: "Change one file.",
		Steps:       schemas.Set([]schemas.PlanStep{{Step: 1, Title: "Edit", Description: "Edit the file."}}),
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func (f planFixture) path(parts ...string) string {
	return filepath.Join(append([]string{f.root}, parts...)...)
}

func (f planFixture) writeView(t *testing.T, dir, content string) {
	t.Helper()
	if err := os.WriteFile(f.path("Workspace", dir, planControllerView), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f planFixture) readView(t *testing.T, parts ...string) string {
	t.Helper()
	data, err := os.ReadFile(f.path(append([]string{"Workspace"}, parts...)...))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func (f planFixture) start(t *testing.T) attemptDaemon {
	t.Helper()
	return startAttemptDaemonConfig(t, f.binary, f.root, f.body)
}

func (f planFixture) exactl(t *testing.T, args ...string) result {
	t.Helper()
	return runExactl(t, f.binary, append(append([]string{"plan"}, args...), "--config", f.config)...)
}

func (f planFixture) approveArgs(requestID string, digest leaf.Digest) []string {
	return []string{
		"approve", string(planControllerRunID), "--plan-digest", string(digest),
		"--request-id", requestID, "-o", "json",
	}
}

// approve runs a successful approval and returns the printed result.
func (f planFixture) approve(t *testing.T, requestID string) daemon.PlanResult {
	t.Helper()
	got := f.exactl(t, f.approveArgs(requestID, f.digest)...)
	if got.code != wantOK || got.stderr != "" {
		t.Fatalf("approve = %+v", got)
	}
	return decodePlanOutput(t, got.stdout)
}

func decodePlanOutput(t *testing.T, stdout string) daemon.PlanResult {
	t.Helper()
	var out daemon.PlanResult
	decoder := json.NewDecoder(strings.NewReader(stdout))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&out); err != nil || strings.Count(stdout, "\n") != 1 {
		t.Fatalf("plan JSON %q: %v", stdout, err)
	}
	return out
}

// shown is the result of the portal run before an approval.
func (f planFixture) shown(t *testing.T) daemon.PlanResult {
	t.Helper()
	validation, err := schemas.ValidationBindingDigest(f.startup.Config.Portals, "app", nil)
	if err != nil {
		t.Fatal(err)
	}
	generation := uint64(1)
	return daemon.PlanResult{
		RunID: planControllerRunID, RequestID: planControllerRequest, State: leaf.RunStateAwaitingPlanApproval,
		PlanDigest: f.digest, ValidationDigest: validation, RepositoryID: "portal/app",
		PortalGeneration: &generation, BaseRevision: planControllerBaseSHA,
	}
}

// requireApproved checks the approval members against the owner and returns the approval time.
func (f planFixture) requireApproved(t *testing.T, got daemon.PlanResult) time.Time {
	t.Helper()
	want := f.shown(t)
	want.ApprovedBy = leaf.SubjectID("uid:" + strconv.Itoa(os.Geteuid()))
	want.Outcome, want.Via = "approved", "cli"
	want.ApprovalGrantID, want.ApprovedAt = got.ApprovalGrantID, got.ApprovedAt
	approvedAt, err := time.Parse(daemon.PlanApprovalTimestampLayout, got.ApprovedAt)
	if err != nil || !planGrantPattern.MatchString(string(got.ApprovalGrantID)) || !reflect.DeepEqual(got, want) {
		t.Fatalf("approval = %+v, %v, want %+v", got, err, want)
	}
	return approvedAt
}

func (f planFixture) rows(t *testing.T) []daemonActivityRow {
	t.Helper()
	return readDaemonActivityRows(t, f.journal)
}

// runRows returns the rows of the portal run that follow the first skip rows.
func (f planFixture) runRows(t *testing.T, skip int) []daemonActivityRow {
	t.Helper()
	return slices.DeleteFunc(f.rows(t)[skip:], func(row daemonActivityRow) bool {
		return row.TraceID != string(planControllerRunID)
	})
}

func actionTypes(rows []daemonActivityRow) []string {
	types := make([]string, 0, len(rows))
	for _, row := range rows {
		types = append(types, row.ActionType)
	}
	return types
}

func (f planFixture) grantSlots(t *testing.T) []string {
	t.Helper()
	var items []string
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		directory, err := runs(planControllerRunID)
		if err != nil {
			t.Fatal(err)
		}
		slots, err := directory.ListRunContent(t.Context(), l1.RunSlotGrant)
		if err != nil {
			t.Fatal(err)
		}
		for _, slot := range slots {
			items = append(items, slot.Item)
		}
	})
	return items
}

func (f planFixture) grantBytes(t *testing.T, id leaf.GrantID) []byte {
	t.Helper()
	var raw []byte
	f.withStore(t, func(_ *journalstore.Store, runs daemon.RunDirectoryFactory) {
		directory, err := runs(planControllerRunID)
		if err != nil {
			t.Fatal(err)
		}
		slot, err := l1.NewRunSlot(l1.RunSlotGrant, string(id))
		if err != nil {
			t.Fatal(err)
		}
		if raw, err = directory.ReadRunContent(t.Context(), slot); err != nil {
			t.Fatal(err)
		}
	})
	return raw
}

func TestBuiltBinaryApprovesFixtureRun(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.writeView(t, "Active", planPreviousActive)
	d := f.start(t)

	show := f.exactl(t, "show", string(planControllerRunID), "-o", "json")
	if show.code != wantOK || !reflect.DeepEqual(decodePlanOutput(t, show.stdout), f.shown(t)) {
		t.Fatalf("show = %+v", show)
	}
	before := len(f.rows(t))
	approved := f.approve(t, "approve-1")
	approvedAt := f.requireApproved(t, approved)

	assertApprovalRows(t, f, f.runRows(t, before), approved)
	assertApprovalGrant(t, f, approved, approvedAt)
	assertApprovedViews(t, f, approved)

	after := f.exactl(t, "show", string(planControllerRunID), "-o", "json")
	if after.code != wantOK || !reflect.DeepEqual(decodePlanOutput(t, after.stdout), approved) {
		t.Fatalf("show after approval = %+v, want %+v", after, approved)
	}
	d.stop()
	requireDaemonRecord(t, d.logs.String(), daemon.RecordPlanApproved, map[string]string{
		"run_id": string(planControllerRunID), "request_id": string(planControllerRequest),
		"plan_digest": string(f.digest), "approved_by": string(approved.ApprovedBy),
		"approval_grant_id": string(approved.ApprovalGrantID),
	})
}

// assertApprovalRows requires the two grant events, then the exact approval row, and no state change.
func assertApprovalRows(t *testing.T, f planFixture, rows []daemonActivityRow, approved daemon.PlanResult) {
	t.Helper()
	want := []string{
		string(schemas.FactoryEventGrantStateChanged), string(schemas.FactoryEventGrantStateChanged),
		daemon.EventPlanApproved,
	}
	if got := actionTypes(rows); !slices.Equal(got, want) {
		t.Fatalf("approval rows = %q, want %q", got, want)
	}
	states := []leaf.ApprovalGrantState{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed}
	for index, state := range states {
		event, err := schemas.DecodeFactoryEvent([]byte(rows[index].Payload), schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		granted := event.GrantState
		if event.RecordID != string(approved.ApprovalGrantID) || event.ContentDigest != f.digest ||
			!granted.IsSet() || granted.Value != state {
			t.Errorf("grant event %d = %+v, want %s", index, event, state)
		}
	}
	payload := fmt.Sprintf(
		`{"run_id":%q,"trace_id":%q,"replay_request_id":"approve-1","request_id":%q,"plan_digest":%q,`+
			`"validation_digest":%q,"repository_id":"portal/app","portal_generation":1,"base_revision":%q,`+
			`"approval_grant_id":%q,"approved_by":%q,"approved_at":%q,"outcome":"approved","via":"cli"}`,
		planControllerRunID, planControllerRunID, planControllerRequest, f.digest, approved.ValidationDigest,
		approved.BaseRevision, approved.ApprovalGrantID, approved.ApprovedBy, approved.ApprovedAt,
	)
	if row := rows[2]; row.Payload != payload || row.Actor != "system" || row.Target != nil {
		t.Errorf("approval row = %+v, want payload %s", row, payload)
	}
}

func assertApprovalGrant(t *testing.T, f planFixture, approved daemon.PlanResult, approvedAt time.Time) {
	t.Helper()
	if got := f.grantSlots(t); !slices.Equal(got, []string{string(approved.ApprovalGrantID)}) {
		t.Fatalf("grant slots = %q", got)
	}
	raw := f.grantBytes(t, approved.ApprovalGrantID)
	grant, err := schemas.DecodeApprovalGrant(raw, schemas.DefaultLimits())
	if err != nil || !strings.Contains(string(raw), `"schema_version":2,`) {
		t.Fatalf("grant %s: %v", raw, err)
	}
	if grant.PlanDigest != f.digest || grant.ContentDigest != f.digest || grant.BaseRevision != approved.BaseRevision ||
		grant.ValidationDigest != approved.ValidationDigest || grant.ApproverSubjectID != approved.ApprovedBy ||
		grant.RepositoryID != approved.RepositoryID || grant.PortalGeneration != 1 ||
		grant.ExpiresAt != approvedAt.Add(daemon.ApprovalGrantTTL).Format(time.RFC3339) {
		t.Errorf("grant = %+v", grant)
	}
}

func assertApprovedViews(t *testing.T, f planFixture, approved daemon.PlanResult) {
	t.Helper()
	view := "---\nstatus: approved\nrequest_id: request-11111111\napproved_by: '" + string(approved.ApprovedBy) +
		"'\napproved_at: " + approved.ApprovedAt + "\n---\n\nPlan.\n"
	if got := f.readView(t, "Active", planControllerView); got != view {
		t.Errorf("active view = %q, want %q", got, view)
	}
	archive := "request-11111111_plan_archived_" + strings.NewReplacer(":", "-", ".", "-").Replace(
		approved.ApprovedAt) + ".md"
	if got := f.readView(t, "Archive", archive); got != planPreviousActive {
		t.Errorf("archived view = %q", got)
	}
	if _, err := os.Stat(f.path("Workspace", "Plans", planControllerView)); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("plans source = %v, want it removed", err)
	}
}

// requireDaemonRecord requires one log record with the message and these string fields.
func requireDaemonRecord(t *testing.T, logs, message string, fields map[string]string) {
	t.Helper()
	var found []map[string]any
	for line := range strings.SplitSeq(logs, "\n") {
		var record map[string]any
		if json.Unmarshal([]byte(line), &record) == nil && record["msg"] == message {
			found = append(found, record)
		}
	}
	if len(found) != 1 {
		t.Fatalf("%d %q records in %s", len(found), message, logs)
	}
	for key, want := range fields {
		if found[0][key] != want {
			t.Errorf("%s field %s = %v, want %q", message, key, found[0][key], want)
		}
	}
}

// requireRefusal requires an exit status, one reason line, and no change of journal rows or views.
func (f planFixture) requireRefusal(t *testing.T, code int, reason string, args ...string) {
	t.Helper()
	rows, views := f.rows(t), treeDigest(t, f.path("Workspace"))
	if got := f.exactl(t, args...); got != (result{code: code, stderr: reason + "\n"}) {
		t.Errorf("%q = %+v, want exit %d with %s", args, got, code, reason)
	}
	if after := f.rows(t); !reflect.DeepEqual(after, rows) {
		t.Errorf("%q changed the journal rows from %q to %q", args, actionTypes(rows), actionTypes(after))
	}
	if !sameTree(views, treeDigest(t, f.path("Workspace"))) {
		t.Errorf("%q changed a view", args)
	}
}

func TestBuiltBinaryRefusesStaleDigest(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.writeView(t, "Active", planPreviousActive)
	d := f.start(t)
	defer d.stop()

	stale := leaf.Digest(strings.Repeat("a", 64))
	rows, views := actionTypes(f.rows(t)), treeDigest(t, f.path("Workspace"))
	got := f.exactl(t, f.approveArgs("approve-1", stale)...)
	if got != (result{code: 4, stderr: daemon.PlanReasonStaleDigest + "\n"}) {
		t.Errorf("approve stale = %+v, want exit 4 with %s", got, daemon.PlanReasonStaleDigest)
	}
	after := f.rows(t)
	if types := actionTypes(after); !slices.Equal(types, append(rows, daemon.EventPlanDigestStale)) {
		t.Errorf("journal rows = %q, want one %s audit row", types, daemon.EventPlanDigestStale)
	}
	if !sameTree(views, treeDigest(t, f.path("Workspace"))) {
		t.Errorf("stale refusal changed a view")
	}
	if got := f.grantSlots(t); len(got) != 0 {
		t.Errorf("grant slots = %q", got)
	}
}

func TestBuiltBinaryReplaysApproval(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	d := f.start(t)
	defer d.stop()

	first := f.exactl(t, f.approveArgs("approve-1", f.digest)...)
	if first.code != wantOK {
		t.Fatalf("approve = %+v", first)
	}
	approved := decodePlanOutput(t, first.stdout)
	f.requireApproved(t, approved)
	rows, slots := f.rows(t), f.grantSlots(t)
	views := treeDigest(t, f.path("Workspace"))

	if replay := f.exactl(t, f.approveArgs("approve-1", f.digest)...); replay != first {
		t.Errorf("replay = %+v, want %+v", replay, first)
	}
	if after := f.rows(t); !reflect.DeepEqual(after, rows) {
		t.Errorf("a replay changed the journal rows to %q", actionTypes(after))
	}
	if after := f.grantSlots(t); !slices.Equal(after, slots) {
		t.Errorf("a replay changed the grant slots to %q", after)
	}
	if !sameTree(views, treeDigest(t, f.path("Workspace"))) {
		t.Error("a replay changed a view")
	}
	f.requireRefusal(t, 4, daemon.PlanReasonStateConflict, f.approveArgs("approve-2", f.digest)...)
	f.requireRefusal(t, 4, daemon.PlanReasonStateConflict,
		f.approveArgs("approve-1", leaf.Digest(strings.Repeat("a", 64)))...)
}

// planRefusalHandler answers like the daemon service: a foreign connection is unauthorized and a plan
// operation goes to the controller.
type planRefusalHandler struct {
	planCLIServer
	controller *daemon.PlanController
}

func (h *planRefusalHandler) HandleControl(ctx context.Context, req daemon.ControlRequest) daemon.ControlResponse {
	if !daemon.IsPlanControlOp(req.Op) {
		return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, Reason: daemon.ControlReasonUnauthorized}
	}
	_ = h.planCLIServer.HandleControl(ctx, req)
	if req.Op == daemon.ControlOpPlanShow {
		return h.controller.Show(ctx, req)
	}
	return h.controller.Approve(ctx, req)
}

// planController builds the production plan controller over the fixture stores.
func (f planFixture) planController(t *testing.T, owner uint32) *daemon.PlanController {
	t.Helper()
	store, err := journalstore.Open(f.journal, journalstore.Options{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	files, err := openPlanningFiles(f.root, f.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(files.Close)
	runRoot, cleanup, err := openPlanningRunRoot(f.root, f.startup)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(cleanup)
	controller, err := daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: store, Store: store, PublishApproved: files.PublishApproved,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), runRoot)
		},
		Config: daemon.StaticPlanningConfig(f.startup), OwnerUID: owner,
		Clock: time.Now, NewID: newUUIDv4, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

// The test process cannot connect as a second user, so it serves the daemon socket itself. It uses the
// production endpoint and the production plan controller over the fixture stores.
func TestBuiltBinaryRefusesForeignPeer(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name          string
		endpointOwner uint32
		controllerUID uint32
		dispatched    int
	}{
		{"the endpoint refuses the peer", 1, 0, 0},
		{"the controller refuses the peer", 0, 1, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPlanFixture(t)
			uid := currentUID(t)
			handler := &planRefusalHandler{controller: f.planController(t, uid+tc.controllerUID)}
			serveControlSocket(t, f.root, uid+tc.endpointOwner, handler)

			f.requireRefusal(t, 4, daemon.PlanReasonUnauthorized, "show", string(planControllerRunID))
			f.requireRefusal(t, 4, daemon.PlanReasonUnauthorized, f.approveArgs("approve-1", f.digest)...)
			if got := len(handler.requests()); got != tc.dispatched {
				t.Errorf("%d plan requests reached the handler, want %d", got, tc.dispatched)
			}
		})
	}
}

func TestBuiltBinaryApprovedRunSurvivesViewWriteFailure(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	if err := os.WriteFile(outside, []byte(planPreviousActive), 0o600); err != nil {
		t.Fatal(err)
	}
	active := f.path("Workspace", "Active", planControllerView)
	if err := os.Symlink(outside, active); err != nil {
		t.Fatal(err)
	}
	d := f.start(t)
	before := len(f.rows(t))

	approved := f.approve(t, "approve-1")
	f.requireApproved(t, approved)
	rows := f.runRows(t, before)
	want := []string{
		string(schemas.FactoryEventGrantStateChanged), string(schemas.FactoryEventGrantStateChanged),
		daemon.EventPlanApproved, daemon.EventPlanViewWriteFailed,
	}
	if got := actionTypes(rows); !slices.Equal(got, want) {
		t.Fatalf("rows = %q, want %q", got, want)
	}
	payload := fmt.Sprintf(`{"run_id":%q,"request_id":%q,"reason":%q}`,
		planControllerRunID, planControllerRequest, daemon.PlanViewReasonArchiveFailed)
	if rows[3].Payload != payload {
		t.Errorf("view failure payload = %s, want %s", rows[3].Payload, payload)
	}
	if target, err := os.Readlink(active); err != nil || target != outside {
		t.Errorf("active entry = %q, %v", target, err)
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != planPreviousActive {
		t.Errorf("the link target = %q, %v", data, err)
	}
	if got := f.readView(t, "Plans", planControllerView); got != planApprovedSource {
		t.Errorf("plans source = %q", got)
	}
	if replay := f.approve(t, "approve-1"); !reflect.DeepEqual(replay, approved) {
		t.Errorf("replay = %+v, want %+v", replay, approved)
	}
	d.stop()
	requireDaemonRecord(t, d.logs.String(), daemon.EventPlanViewWriteFailed, map[string]string{
		"run_id": string(planControllerRunID), "request_id": string(planControllerRequest),
		"reason": daemon.PlanViewReasonArchiveFailed,
	})
}

func TestBuiltBinaryPlanShowOutput(t *testing.T) {
	t.Parallel()
	f := newPlanFixture(t)
	f.requireRefusal(t, exitDaemonUnavailable, daemonhost.ErrNotRunning.Error(), "show", string(planControllerRunID))
	d := f.start(t)
	defer d.stop()
	f.requireRefusal(t, wantUsage, "usage: "+planShowSyntax, "show")

	portal := f.shown(t)
	workspaceDigest := daemon.PlanReplyDigest(planFixtureBytes(t))
	runs := []struct {
		id         leaf.RunID
		text, json string
	}{
		{
			planControllerRunID,
			fmt.Sprintf("run_id: %s\nrequest_id: request-11111111\nstate: awaiting_plan_approval\n"+
				"plan_digest: %s\nvalidation_digest: %s\nrepository_id: portal/app\nportal_generation: 1\n"+
				"base_revision: %s\n", planControllerRunID, f.digest, portal.ValidationDigest, portal.BaseRevision),
			fmt.Sprintf(`{"run_id":%q,"request_id":"request-11111111","state":"awaiting_plan_approval",`+
				`"plan_digest":%q,"validation_digest":%q,"repository_id":"portal/app","portal_generation":1,`+
				`"base_revision":%q}`+"\n", planControllerRunID, f.digest, portal.ValidationDigest,
				portal.BaseRevision),
		},
		{
			planWorkspaceRunID,
			fmt.Sprintf("run_id: %s\nrequest_id: request-99999999\nstate: awaiting_plan_approval\n"+
				"plan_digest: %s\nrepository_id: workspace\n", planWorkspaceRunID, workspaceDigest),
			fmt.Sprintf(`{"run_id":%q,"request_id":"request-99999999","state":"awaiting_plan_approval",`+
				`"plan_digest":%q,"repository_id":"workspace"}`+"\n", planWorkspaceRunID, workspaceDigest),
		},
	}
	for _, run := range runs {
		if got := f.exactl(t, "show", string(run.id)); got != (result{stdout: run.text}) {
			t.Errorf("show %s = %+v, want %q", run.id, got, run.text)
		}
		if got := f.exactl(t, "show", string(run.id), "-o", "json"); got != (result{stdout: run.json}) {
			t.Errorf("show %s as JSON = %+v, want %q", run.id, got, run.json)
		}
	}
	f.requireRefusal(t, 3, daemon.PlanReasonNotFound, "show", "00000000-0000-4000-8000-000000000000")
	f.requireRefusal(t, 4, daemon.PlanReasonUnsupportedRepository,
		"approve", string(planWorkspaceRunID), "--plan-digest", string(workspaceDigest))
}
