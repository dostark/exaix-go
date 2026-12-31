package daemon_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestPlanResultJSONTags(t *testing.T) {
	workspace := daemon.PlanResult{
		RunID: "r", RequestID: "q", State: leaf.RunStatePlanning, PlanDigest: "d", RepositoryID: "workspace",
	}
	unapproved := workspace
	unapproved.State, unapproved.RepositoryID = leaf.RunStateAwaitingPlanApproval, "portal/app"
	unapproved.ValidationDigest, unapproved.BaseRevision = "v", "b"
	unapproved.PortalGeneration = new(planGeneration)
	approved := unapproved
	approved.ApprovalGrantID, approved.ApprovedBy, approved.ApprovedAt = "grant-1", "uid:1", "when"
	approved.Outcome, approved.Via = "approved", "cli"
	portal := unapproved
	portal.PortalGeneration = new(uint64(0))
	const common = `{"run_id":"r","request_id":"q","state":"awaiting_plan_approval","plan_digest":"d",` +
		`"validation_digest":"v","repository_id":"portal/app",`
	cases := []struct {
		name   string
		result daemon.PlanResult
		want   string
	}{
		{"workspace", workspace, `{"run_id":"r","request_id":"q","state":"planning","plan_digest":"d",` +
			`"repository_id":"workspace"}`},
		{"portal pointer keeps zero", portal, common + `"portal_generation":0,"base_revision":"b"}`},
		{"unapproved", unapproved, common + `"portal_generation":7,"base_revision":"b"}`},
		{"approved", approved, common + `"portal_generation":7,"base_revision":"b","approval_grant_id":"grant-1",` +
			`"approved_by":"uid:1","approved_at":"when","outcome":"approved","via":"cli"}`},
	}
	for _, tc := range cases {
		got, err := json.Marshal(tc.result)
		if err != nil || string(got) != tc.want {
			t.Errorf("%s: %s %v, want %s", tc.name, got, err, tc.want)
		}
	}
}

func (f *planFixture) unapprovedResult() daemon.PlanResult {
	f.t.Helper()
	validation, err := schemas.ValidationBindingDigest(f.config.snapshot.Config.Portals, planAlias, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return daemon.PlanResult{
		RunID: planRunIDValue, RequestID: planRequestID, State: leaf.RunStateAwaitingPlanApproval,
		PlanDigest: f.planDigest, ValidationDigest: validation, RepositoryID: "portal/" + planAlias,
		PortalGeneration: new(planGeneration), BaseRevision: planBaseSHA,
	}
}

func assertShown(t *testing.T, resp daemon.ControlResponse, want daemon.PlanResult) {
	t.Helper()
	if !resp.OK || resp.Plan == nil || resp.Reason != "" || resp.Message != "" ||
		resp.Version != daemon.ControlProtocolVersion {
		t.Fatalf("show = %+v", resp)
	}
	if !reflect.DeepEqual(*resp.Plan, want) {
		t.Errorf("plan = %+v, want %+v", *resp.Plan, want)
	}
}

func TestShowReturnsStoredPlanDigest(t *testing.T) {
	f := newPlanFixture(t)
	assertShown(t, f.show(), f.unapprovedResult())
	for _, op := range f.store.operations() {
		if !strings.HasPrefix(op, "read ") || strings.Contains(op, "/grant/") {
			t.Errorf("show operation %q", op)
		}
	}
	approved := f.approved()
	want := f.unapprovedResult()
	want.ApprovalGrantID = leaf.GrantID("grant-" + f.ids[0])
	want.ApprovedBy, want.ApprovedAt, want.Outcome, want.Via = planSubject, planApprovedAt, "approved", "cli"
	if !reflect.DeepEqual(approved, want) {
		t.Errorf("approve result = %+v, want %+v", approved, want)
	}
	f.views.calls, f.views.written = nil, nil
	assertShown(t, f.show(), want)
	if len(f.views.calls)+len(f.views.written) != 0 {
		t.Error("show used the view store")
	}
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
	want.State = leaf.RunStateExecuting
	assertShown(t, f.show(), want)
}

func TestShowRefusesMismatchedApprovalRow(t *testing.T) {
	cases := map[string]func(*l1.PlanApprovalState){
		"request":    func(s *l1.PlanApprovalState) { s.RequestID = "request-other" },
		"digest":     func(s *l1.PlanApprovalState) { s.PlanDigest = daemon.PlanReplyDigest([]byte("x")) },
		"validation": func(s *l1.PlanApprovalState) { s.ValidationDigest = daemon.PlanReplyDigest([]byte("x")) },
		"repository": func(s *l1.PlanApprovalState) { s.RepositoryID = "portal/other" },
		"generation": func(s *l1.PlanApprovalState) { s.PortalGeneration++ },
		"base":       func(s *l1.PlanApprovalState) { s.BaseRevision = "1111" },
		"grant":      func(s *l1.PlanApprovalState) { s.ApprovalGrantID = staleGrantA },
		"generic id": func(s *l1.PlanApprovalState) { s.ApprovalGrantID = "grant-1" },
		"approver":   func(s *l1.PlanApprovalState) { s.ApprovedBy = "uid:2000" },
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.approved()
			f.editApprovalRow(edit)
			assertRefused(t, f.show(), daemon.PlanReasonApprovalBindingMissing, "")
		})
	}
}

func TestShowRefusesPolicyRevisionDrift(t *testing.T) {
	cases := []struct{ name, before, after string }{
		{"reloaded", planConfigGen, "config-generation-2"},
		{"generation removed", planConfigGen, ""},
		{"fallback appears", "", "config-generation-2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.before })
			f.approved()
			rows := f.journal.rowsOf(daemon.EventPlanApproved)
			slots := f.grantSlots()
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.after })
			assertRefused(t, f.show(), daemon.PlanReasonApprovalBindingMissing, "")
			if got := f.journal.rowsOf(daemon.EventPlanApproved); !reflect.DeepEqual(got, rows) {
				t.Errorf("approval rows = %+v, want unchanged %+v", got, rows)
			}
			if got := f.grantSlots(); !reflect.DeepEqual(got, slots) {
				t.Errorf("grant slots = %v, want unchanged %v", got, slots)
			}
		})
	}
}

func TestShowPortalRunRefusesMissingSubmission(t *testing.T) {
	for name, edit := range portalBindingFaults() {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			edit(f)
			assertRefused(t, f.show(), daemon.PlanReasonApprovalBindingMissing, "")
		})
	}
	grantFaults := map[string]func(*planFixture, string){
		"missing": func(f *planFixture, item string) { f.dropSlot(l1.RunSlotGrant, item) },
		"corrupt": func(f *planFixture, item string) { f.rawSlot(l1.RunSlotGrant, item, []byte("{")) },
		"malformed": func(f *planFixture, item string) {
			f.replaceSlot(l1.RunSlotGrant, item, []byte("{}"))
		},
		"version one": func(f *planFixture, item string) {
			f.replaceSlot(l1.RunSlotGrant, item, f.versionOneGrant(item))
		},
		"other grant id": func(f *planFixture, item string) {
			f.editGrant(item, func(g *schemas.ApprovalGrant) { g.GrantID = "grant-other" })
		},
		"other tenant": func(f *planFixture, item string) {
			f.editGrant(item, func(g *schemas.ApprovalGrant) { g.TenantID = "tenant-b" })
		},
		"other operation": func(f *planFixture, item string) {
			f.editGrant(item, func(g *schemas.ApprovalGrant) { g.OperationID = "plan.approve:other" })
		},
		"other content": func(f *planFixture, item string) {
			f.editGrant(item, func(g *schemas.ApprovalGrant) {
				g.ContentDigest = daemon.PlanReplyDigest([]byte("x"))
			})
		},
	}
	for name, edit := range grantFaults {
		t.Run("grant "+name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.approved()
			edit(f, f.grantSlots()[0])
			assertRefused(t, f.show(), daemon.PlanReasonApprovalBindingMissing, "")
		})
	}
}

func TestShowWorkspaceRunReportsStateBeforeGrant(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.repository, s.states = workspaceRepository(), []leaf.RunState{leaf.RunStatePlanning}
	})
	f.journal.resetReads()
	assertShown(t, f.show(), daemon.PlanResult{
		RunID: planRunIDValue, RequestID: planRequestID, State: leaf.RunStatePlanning,
		PlanDigest: f.planDigest, RepositoryID: "workspace",
	})
	if got := f.journal.readNames(); !reflect.DeepEqual(got, []string{"events", "plan_revisions", "events"}) ||
		f.config.reads != 0 {
		t.Errorf("reads = %v, config reads = %d", got, f.config.reads)
	}
}

func TestShowRefusesMissingRunOrPlan(t *testing.T) {
	for name, tc := range slotFaults() {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			tc.fault(f)
			assertRefused(t, f.show(), tc.reason, "")
		})
	}
	for name, fault := range showStoreFaults() {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			fault(f)
			assertRefused(t, f.show(), daemon.PlanReasonStoreError, "")
		})
	}
}

func showStoreFaults() map[string]func(*planFixture) {
	return map[string]func(*planFixture){
		"run factory": func(f *planFixture) { f.runsErr = errors.New("no directory") },
		"run read": func(f *planFixture) {
			f.store.failRead = func(string) error { return kindedError{kind: "unreadable"} }
		},
		"plan read": func(f *planFixture) {
			f.store.failRead = func(name string) error {
				if strings.Contains(name, "/plan/") {
					return errors.New("disk")
				}
				return nil
			}
		},
		"events":     func(f *planFixture) { f.failJournalRead("events") },
		"submission": func(f *planFixture) { f.failJournalRead("submission") },
		"approval":   func(f *planFixture) { f.failJournalRead("approval_by_run") },
		"illegal state history": func(f *planFixture) {
			f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateQueued, f.planDigest))
		},
	}
}

func (f *planFixture) failJournalRead(name string) {
	f.journal.failReads = map[string]error{name: errors.New("journal unavailable")}
}

func TestShowRefusesForeignPeerAndBadRequest(t *testing.T) {
	f := newPlanFixture(t)
	f.journal.resetReads()
	foreign := f.showRequest()
	foreign.Peer.UID++
	assertRefused(t, f.controller.Show(t.Context(), foreign), daemon.PlanReasonUnauthorized, "")
	for _, id := range []leaf.RunID{"", " ", "a\x00b", "a\xffb"} {
		bad := f.showRequest()
		bad.RunID = id
		assertRefused(t, f.controller.Show(t.Context(), bad), daemon.PlanReasonBadRequest, "")
	}
	if len(f.journal.readNames())+len(f.store.operations()) != 0 {
		t.Errorf("refused show read state: %v %v", f.journal.readNames(), f.store.operations())
	}
	if f.controller.OwnerUID() != planOwnerUID {
		t.Errorf("owner = %d", f.controller.OwnerUID())
	}
}

// TestFixPlanControllerHandleRefusesUnknownOperation verifies an unknown operation never reaches approval.
func TestFixPlanControllerHandleRefusesUnknownOperation(t *testing.T) {
	f := newPlanFixture(t)
	req := f.approveRequest()
	req.Op = "plan.list"
	resp := f.controller.Handle(t.Context(), req)
	assertRefused(t, resp, daemon.PlanReasonBadRequest, "")
	if got := decisionRowCount(f); got != 0 {
		t.Fatalf("decision rows = %d, want none", got)
	}
	records := f.records(daemon.RecordPlanControlRefused)
	if len(records) != 1 || records[0]["reason"] != daemon.PlanReasonBadRequest {
		t.Fatalf("refusal log records = %v, want one bad_request record", records)
	}
}

func TestNewPlanControllerRequiresEveryDependency(t *testing.T) {
	f := newPlanFixture(t)
	cases := map[string]func(*daemon.PlanControllerConfig){
		"journal": func(c *daemon.PlanControllerConfig) { c.Journal = nil },
		"store":   func(c *daemon.PlanControllerConfig) { c.Store = nil },
		"runs":    func(c *daemon.PlanControllerConfig) { c.Runs = nil },
		"views":   func(c *daemon.PlanControllerConfig) { c.PublishApproved = nil },
		"config":  func(c *daemon.PlanControllerConfig) { c.Config = nil },
		"clock":   func(c *daemon.PlanControllerConfig) { c.Clock = nil },
		"ids":     func(c *daemon.PlanControllerConfig) { c.NewID = nil },
		"logger":  func(c *daemon.PlanControllerConfig) { c.Logger = nil },
	}
	for name, edit := range cases {
		cfg := f.controllerConfig()
		edit(&cfg)
		if controller, err := daemon.NewPlanController(cfg); !errors.Is(err, daemon.ErrInvalidStartup) ||
			controller != nil {
			t.Errorf("%s: %v %v", name, controller, err)
		}
	}
}

// versionOneGrant returns the eleven-key form of a published grant.
func (f *planFixture) versionOneGrant(item string) []byte {
	f.t.Helper()
	raw, err := schemas.EncodeApprovalGrant(f.grant(item))
	if err != nil {
		f.t.Fatal(err)
	}
	head, _, found := bytes.Cut(raw, []byte(`,"plan_digest"`))
	legacy := bytes.Replace(append(head, '}'), []byte(`"schema_version":2`), []byte(`"schema_version":1`), 1)
	if _, err = schemas.DecodeApprovalGrant(legacy, schemas.DefaultLimits()); !found || err != nil {
		f.t.Fatalf("version one grant %s: %v", legacy, err)
	}
	return legacy
}

func (f *planFixture) editGrant(item string, edit func(*schemas.ApprovalGrant)) {
	f.t.Helper()
	grant := f.grant(item)
	edit(&grant)
	raw, err := schemas.EncodeApprovalGrant(grant)
	if err != nil {
		f.t.Fatal(err)
	}
	f.replaceSlot(l1.RunSlotGrant, item, raw)
}

func (f *planFixture) editApprovalRow(edit func(*l1.PlanApprovalState)) {
	f.t.Helper()
	rows := f.journal.rowsOf(daemon.EventPlanApproved)
	if len(rows) != 1 {
		f.t.Fatalf("approval rows = %d", len(rows))
	}
	state, err := l1.DecodePlanApprovalState(rows[0].Payload, schemas.DefaultLimits())
	if err != nil {
		f.t.Fatal(err)
	}
	edit(&state)
	f.journal.removeRows(daemon.EventPlanApproved)
	f.journal.rows = append(f.journal.rows, approvalRow(f.t, state))
}

func approvalRow(t *testing.T, state l1.PlanApprovalState) l1.JournalInput {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	return l1.JournalInput{
		ID: "competing-row", TraceID: string(state.RunID), Actor: "system",
		ActionType: daemon.EventPlanApproved, Payload: raw, Timestamp: planClockValue(),
	}
}

// portalBindingFaults are the ways a portal run can lose its submission or permission binding.
func portalBindingFaults() map[string]func(*planFixture) {
	rebind := func(changes map[string]any) func(*planFixture) {
		return func(f *planFixture) { f.bindSubmission(changes) }
	}
	portals := func(list ...schemas.PortalPermissions) func(*planFixture) {
		return func(f *planFixture) {
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Config.Portals = list })
		}
	}
	return map[string]func(*planFixture){
		"no submission":    func(f *planFixture) { f.journal.removeRows(daemon.EventRequestPortalBound) },
		"other alias":      rebind(map[string]any{"alias": "other"}),
		"other request":    rebind(map[string]any{"request_id": "request-other"}),
		"other trace":      rebind(map[string]any{"trace_id": "22222222-2222-4333-8444-555555555555"}),
		"no permission":    portals(),
		"other permission": portals(schemas.PortalPermissions{Alias: "other"}),
		"ambiguous permissions": portals(
			schemas.PortalPermissions{Alias: planAlias}, schemas.PortalPermissions{Alias: planAlias},
		),
	}
}

type slotFault struct {
	fault  func(*planFixture)
	reason string
}

// slotFaults are the run and plan slot faults that show and approve map the same way.
func slotFaults() map[string]slotFault {
	missing, binding := daemon.PlanReasonNotFound, daemon.PlanReasonApprovalBindingMissing
	return map[string]slotFault{
		"missing run":  {func(f *planFixture) { f.dropSlot(l1.RunSlotRun, "definition") }, missing},
		"missing plan": {func(f *planFixture) { f.dropSlot(l1.RunSlotPlan, daemon.PlanSlotItem) }, missing},
		"corrupt run":  {func(f *planFixture) { f.rawSlot(l1.RunSlotRun, "definition", []byte("{")) }, binding},
		"corrupt plan": {func(f *planFixture) {
			f.rawSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("{"))
		}, binding},
		"malformed run": {func(f *planFixture) { f.replaceSlot(l1.RunSlotRun, "definition", []byte("{}")) }, binding},
		"other run id": {func(f *planFixture) {
			run := f.run
			run.RunID = "22222222-2222-4333-8444-555555555555"
			f.replaceSlot(l1.RunSlotRun, "definition", f.encodeRun(run))
		}, binding},
		"malformed plan": {func(f *planFixture) {
			f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("not a plan"))
			f.planDigest = daemon.PlanReplyDigest([]byte("not a plan"))
		}, binding},
	}
}
