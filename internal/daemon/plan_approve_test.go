package daemon_test

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planConflictPrefix = "Only plans with status='review' can be approved. Current status: "
	otherRunID         = "22222222-2222-4333-8444-555555555555"
	staleGrantA        = "grant-aaaaaaaa-0000-4000-8000-000000000000"
	staleGrantB        = "grant-bbbbbbbb-0000-4000-8000-000000000000"
	staleGrantC        = "grant-cccccccc-0000-4000-8000-000000000000"
)

func otherDigest() leaf.Digest { return daemon.PlanReplyDigest([]byte("other")) }

func TestApproveRecordsGrantConsumesOnceAndKeepsAwaitingState(t *testing.T) {
	f := newPlanFixture(t)
	result := f.approved()
	if result.State != leaf.RunStateAwaitingPlanApproval || f.journal.txCount != 1 {
		t.Errorf("result = %+v, transactions = %d", result, f.journal.txCount)
	}
	want := []string{
		"factory.grant.state_changed approved", "factory.grant.state_changed consumed", daemon.EventPlanApproved,
	}
	if !slices.Equal(f.journal.appended, want) {
		t.Errorf("appended = %v", f.journal.appended)
	}
	if state, err := l0.FoldRunState(planRunIDValue, f.journal.events); err != nil ||
		state != leaf.RunStateAwaitingPlanApproval {
		t.Errorf("state = %q %v", state, err)
	}
	if moved := f.journal.eventsOf(schemas.FactoryEventRunStateChanged); len(moved) != len(awaitingStates()) {
		t.Errorf("run state events = %d", len(moved))
	}
	rows := f.journal.rowsOf(daemon.EventPlanApproved)
	if len(rows) != 1 || len(f.views.calls) != 1 || len(f.grantSlots()) != 1 {
		t.Errorf("rows %d views %d slots %v", len(rows), len(f.views.calls), f.grantSlots())
	}
}

func TestApproveBindsEveryGrantField(t *testing.T) {
	cases := []struct {
		name, generation, policy string
		tenant, wantTenant       leaf.TenantID
	}{
		{"configured", planConfigGen, planConfigGen, "", "local"},
		{"fallbacks", "", "config-generation-unavailable", "tenant-a", "tenant-a"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) { s.tenant = tc.tenant })
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.generation })
			f.approved()
			validation := f.unapprovedResult().ValidationDigest
			id := func(n int) string { return fmt.Sprintf(planGrantUUIDFmt, n) }
			want := schemas.ApprovalGrant{
				GrantID: leaf.GrantID("grant-" + id(1)), OperationID: "plan.approve:" + planRunIDValue,
				ApprovalReceiptID: leaf.ApprovalReceiptID(id(2)), RequirementID: leaf.RequirementID(id(3)),
				ApproverSubjectID: planSubject, TenantID: tc.wantTenant, ResourceID: "portal/app",
				PolicyRevision: tc.policy, ContentDigest: f.planDigest, ExpiresAt: "2026-03-04T05:21:07Z",
				PlanDigest: f.planDigest, ValidationDigest: validation, RepositoryID: "portal/app",
				PortalGeneration: planGeneration, BaseRevision: planBaseSHA,
			}
			if got := f.grant("grant-" + id(1)); !reflect.DeepEqual(got, want) {
				t.Errorf("grant = %+v, want %+v", got, want)
			}
			if len(f.ids) != 6 || f.clockReads != 1 {
				t.Errorf("ids = %d, clock reads = %d", len(f.ids), f.clockReads)
			}
			assertShown(t, f.show(), *f.replayed().Plan)
		})
	}
}

func (f *planFixture) replayed() daemon.ControlResponse {
	f.t.Helper()
	resp := f.approve()
	if !resp.OK || resp.Plan == nil {
		f.t.Fatalf("replay = %+v", resp)
	}
	return resp
}

func TestApproveRefusesFailedOrMalformedID(t *testing.T) {
	for call := 1; call <= 6; call++ {
		for name, fault := range map[string]func() (string, error){
			"error":     func() (string, error) { return "", errors.New("entropy") },
			"malformed": func() (string, error) { return "NOT-A-UUID", nil },
		} {
			t.Run(fmt.Sprintf("call %d %s", call, name), func(t *testing.T) {
				f := newPlanFixture(t)
				f.idFailure = func(n int) (string, error, bool) {
					value, err := fault()
					return value, err, n == call
				}
				assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
				f.assertNoApproval()
			})
		}
	}
}

// changedVerification is a valid verification block, so only the validation digest of the portal changes.
func changedVerification() schemas.PortalVerification {
	return schemas.PortalVerification{
		Checks: []schemas.VerificationCheck{{
			Kind:     "deno_task",
			DenoTask: schemas.Set(schemas.DenoTaskCheck{Task: "test", Path: "deno.json"}),
		}},
		CheckTimeoutMs: 1000, OutputMaxChars: 1000,
	}
}

func TestApproveRechecksBindingInsideTransaction(t *testing.T) {
	type bindingCase struct {
		change func(*planFixture)
		reason string
	}
	changeRun := func(edit func(*schemas.Run)) bindingCase {
		return bindingCase{
			change: func(f *planFixture) { f.tamperRunDefinition(edit) },
			reason: daemon.PlanReasonApprovalBindingMissing,
		}
	}
	conflict := func(change func(*planFixture)) bindingCase {
		return bindingCase{change: change, reason: daemon.PlanReasonStateConflict}
	}
	cases := map[string]bindingCase{
		"request":     changeRun(func(r *schemas.Run) { r.RequestID = "request-other" }),
		"repository":  changeRun(func(r *schemas.Run) { r.Repository.ID = "portal/other" }),
		"base ref":    changeRun(func(r *schemas.Run) { r.Repository.BaseRef = "dev" }),
		"base":        changeRun(func(r *schemas.Run) { r.Repository.BaseSHA = strings.Repeat("1", 40) }),
		"deliverable": changeRun(func(r *schemas.Run) { r.Deliverable = leaf.DeliverableInvestigation }),
		"tenant":      changeRun(func(r *schemas.Run) { r.Requester.Tenant = schemas.Set(leaf.TenantID("t-2")) }),
		"validation": conflict(func(f *planFixture) {
			f.config.set(func(s *daemon.PlanningConfigSnapshot) {
				s.Config.Portals = []schemas.PortalPermissions{{
					Alias: planAlias, Verification: schemas.Set(changedVerification()),
				}}
			})
		}),
		"permission": conflict(func(f *planFixture) {
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Config.Portals = nil })
		}),
		"submission": conflict(func(f *planFixture) { f.bindSubmission(map[string]any{"generation": 8}) }),
		"submission grant": conflict(func(f *planFixture) {
			f.bindSubmission(map[string]any{"grant_id": "grant-portal-2"})
		}),
		"missing submission": conflict(func(f *planFixture) { f.journal.removeRows(daemon.EventRequestPortalBound) }),
		"grant bytes": conflict(func(f *planFixture) {
			f.editGrant(f.grantSlots()[0], func(g *schemas.ApprovalGrant) { g.TenantID = "tenant-b" })
		}),
		"grant removed": conflict(func(f *planFixture) { f.dropSlot(l1.RunSlotGrant, f.grantSlots()[0]) }),
	}
	changed, err := schemas.ValidationBindingDigest([]schemas.PortalPermissions{{
		Alias: planAlias, Verification: schemas.Set(changedVerification()),
	}}, planAlias, nil)
	if err != nil || changed == newPlanFixture(t).unapprovedResult().ValidationDigest {
		t.Fatalf("changed verification digest = %q %v", changed, err)
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.journal.beforeTx = func() { tc.change(f) }
			assertRefused(t, f.approve(), tc.reason, "")
			f.assertNoApproval()
		})
	}
}

func TestApproveRechecksPlanStateAndGrantInsideTransaction(t *testing.T) {
	cases := map[string]struct {
		change          func(*planFixture)
		reason, message string
	}{
		"changed plan": {func(f *planFixture) {
			f.publishPlanRevision(2, planWithTools("write_file"))
		}, daemon.PlanReasonStaleDigest, ""},
		"moved state": {func(f *planFixture) {
			f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateCancelled, f.planDigest))
		}, daemon.PlanReasonStateConflict, planConflictPrefix + "failed"},
		"corrupt grant": {func(f *planFixture) {
			f.rawSlot(l1.RunSlotGrant, f.grantSlots()[0], []byte("{"))
		}, daemon.PlanReasonApprovalBindingMissing, ""},
		"malformed grant": {func(f *planFixture) {
			f.replaceSlot(l1.RunSlotGrant, f.grantSlots()[0], []byte("{}"))
		}, daemon.PlanReasonApprovalBindingMissing, ""},
		"version one grant": {func(f *planFixture) {
			item := f.grantSlots()[0]
			f.replaceSlot(l1.RunSlotGrant, item, f.versionOneGrant(item))
		}, daemon.PlanReasonApprovalBindingMissing, ""},
		"run read": {func(f *planFixture) {
			f.store.failRead = func(string) error { return kindedError{kind: "unreadable"} }
		}, daemon.PlanReasonStoreError, ""},
		"replay read": {func(f *planFixture) {
			f.failJournalRead("tx_plan_decision_by_request")
		}, daemon.PlanReasonStoreError, ""},
		"approval read": {func(f *planFixture) {
			f.failJournalRead("tx_approval_by_run")
		}, daemon.PlanReasonStoreError, ""},
		"event read": {func(f *planFixture) { f.failJournalRead("tx_events") }, daemon.PlanReasonStoreError, ""},
		"submission read": {func(f *planFixture) {
			f.failJournalRead("tx_submission")
		}, daemon.PlanReasonStoreError, ""},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.journal.beforeTx = func() { tc.change(f) }
			assertRefused(t, f.approve(), tc.reason, tc.message)
			f.store.failRead = nil
			f.assertNoApproval()
		})
	}
}

func TestApproveRechecksPolicyRevisionInsideTransaction(t *testing.T) {
	cases := []struct{ name, before, after string }{
		{"reloaded", planConfigGen, "config-generation-2"},
		{"generation removed", planConfigGen, ""},
		{"fallback appears", "", "config-generation-2"},
		{"fallback text becomes a generation", "", "config-generation-unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.before })
			f.journal.beforeTx = func() {
				f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.after })
			}
			assertRefused(t, f.approve(), daemon.PlanReasonStateConflict, "")
			f.assertNoApproval()
		})
	}
}

func TestApproveRechecksWorkspaceNonCodePolicyRevisionInsideTransaction(t *testing.T) {
	for _, tc := range []struct {
		name, before, after string
	}{
		{"reloaded", planConfigGen, "config-generation-2"},
		{"generation removed", planConfigGen, ""},
		{"fallback appears", "", "config-generation-2"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.repository = workspaceRepository()
				s.deliverable = leaf.DeliverableInvestigation
				s.plan = lifecycleReportPlan()
			})
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.before })
			f.journal.beforeTx = func() {
				f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = tc.after })
			}
			assertRefused(t, f.approve(), daemon.PlanReasonStateConflict, "")
			f.assertNoApproval()
		})
	}
}

func TestApproveRejectsPlanStateDigestMismatch(t *testing.T) {
	wrongLatest := func(f *planFixture) {
		f.journal.events[len(f.journal.events)-1].ContentDigest = otherDigest()
	}
	noEvents := func(f *planFixture) { f.journal.events = nil }
	cases := map[string]struct {
		change        func(*planFixture)
		reason        string
		message       string
		insideReason  string
		insideMessage string
	}{
		"latest event differs": {
			wrongLatest, daemon.PlanReasonStateConflict, "",
			daemon.PlanReasonStateConflict, "",
		},
		// A run without an admission event has no verified run definition digest.
		"no state event": {
			noEvents, daemon.PlanReasonApprovalBindingMissing, "",
			daemon.PlanReasonStateConflict, planConflictPrefix + "pending",
		},
	}
	for name, tc := range cases {
		for _, inside := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s inside=%t", name, inside), func(t *testing.T) {
				f := newPlanFixture(t)
				if inside {
					f.journal.beforeTx = func() { tc.change(f) }
				} else {
					tc.change(f)
				}
				reason, message := tc.reason, tc.message
				if inside {
					reason, message = tc.insideReason, tc.insideMessage
				}
				assertRefused(t, f.approve(), reason, message)
				f.assertNoApproval()
			})
		}
	}
	t.Run("earlier admission event differs", func(t *testing.T) {
		f := newPlanFixture(t)
		f.journal.events[0].ContentDigest = otherDigest()
		assertRefused(t, f.approve(), daemon.PlanReasonApprovalBindingMissing, "")
		f.assertNoApproval()
	})
}

func TestApproveRefusesRunIDMismatch(t *testing.T) {
	fault := slotFaults()["other run id"].fault
	for _, inside := range []bool{false, true} {
		t.Run(fmt.Sprintf("inside=%t", inside), func(t *testing.T) {
			f := newPlanFixture(t)
			if inside {
				f.journal.beforeTx = func() { fault(f) }
			} else {
				fault(f)
			}
			assertRefused(t, f.approve(), daemon.PlanReasonApprovalBindingMissing, "")
			f.assertNoApproval()
		})
	}
}

func TestApproveRefusesMalformedPlanSlot(t *testing.T) {
	for name, tc := range slotFaults() {
		for _, inside := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s inside=%t", name, inside), func(t *testing.T) {
				f := newPlanFixture(t)
				req := f.approveRequest()
				if inside {
					f.journal.beforeTx = func() { tc.fault(f) }
				} else {
					tc.fault(f)
					req = f.approveRequest()
				}
				assertRefused(t, f.controller.Approve(t.Context(), req), tc.reason, "")
				f.assertNoApproval()
			})
		}
	}
}

func TestApproveRefusesInvalidRunID(t *testing.T) {
	cases := showStoreFaults()
	cases["invalid run"] = func(f *planFixture) { f.runsErr = &l1.RunDirectoryError{Category: l1.RunErrorInvalidRun} }
	cases["replay lookup"] = func(f *planFixture) { f.failJournalRead("plan_decision_by_request") }
	cases["grant listing"] = func(f *planFixture) { f.store.failList = kindedError{kind: "unreadable"} }
	for name, fault := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			fault(f)
			assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
			f.assertNoApproval()
			writes := func(op string) bool { return strings.HasPrefix(op, "write ") }
			if slices.ContainsFunc(f.store.operations(), writes) {
				t.Errorf("operations = %v", f.store.operations())
			}
		})
	}
	t.Run("run id outside the directory pattern", func(t *testing.T) {
		f := newPlanFixture(t)
		req := f.approveRequest()
		req.RunID = "Upper"
		assertRefused(t, f.controller.Approve(t.Context(), req), daemon.PlanReasonStoreError, "")
		f.assertNoApproval()
	})
}

func TestApproveRefusesWrongState(t *testing.T) {
	const planning, awaiting = leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval
	executed := []leaf.RunState{planning, awaiting, leaf.RunStateExecuting}
	verified := append(slices.Clone(executed), leaf.RunStateVerifying)
	gated := append(slices.Clone(verified), leaf.RunStateAwaitingIntegrationApproval)
	cases := []struct {
		status  string
		states  []leaf.RunState
		reason  string
		message string
	}{
		{"pending", nil, daemon.PlanReasonApprovalBindingMissing, ""},
		{"pending", []leaf.RunState{planning}, daemon.PlanReasonStateConflict, planConflictPrefix + "pending"},
		{"approved", executed, daemon.PlanReasonStateConflict, planConflictPrefix + "approved"},
		{"approved", verified, daemon.PlanReasonStateConflict, planConflictPrefix + "approved"},
		{"approved", gated, daemon.PlanReasonStateConflict, planConflictPrefix + "approved"},
		{
			"approved", append(slices.Clone(gated), leaf.RunStateIntegrating),
			daemon.PlanReasonStateConflict, planConflictPrefix + "approved",
		},
		{
			"completed", append(slices.Clone(gated), leaf.RunStateIntegrating, leaf.RunStateIntegrated),
			daemon.PlanReasonStateConflict, planConflictPrefix + "completed",
		},
		{
			"completed",
			[]leaf.RunState{planning, leaf.RunStateCompleted},
			daemon.PlanReasonStateConflict, planConflictPrefix + "completed",
		},
		{
			"failed",
			[]leaf.RunState{planning, leaf.RunStateParked},
			daemon.PlanReasonStateConflict, planConflictPrefix + "failed",
		},
		{
			"failed",
			[]leaf.RunState{planning, leaf.RunStateParked, leaf.RunStateEscalated},
			daemon.PlanReasonStateConflict, planConflictPrefix + "failed",
		},
		{
			"failed",
			[]leaf.RunState{planning, leaf.RunStateFailed},
			daemon.PlanReasonStateConflict, planConflictPrefix + "failed",
		},
		{
			"failed",
			[]leaf.RunState{planning, awaiting, leaf.RunStateCancelled},
			daemon.PlanReasonStateConflict, planConflictPrefix + "failed",
		},
	}
	for _, tc := range cases {
		t.Run(fmt.Sprint(tc.states), func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) { s.states = tc.states })
			assertRefused(t, f.approve(), tc.reason, tc.message)
			f.assertNoApproval()
		})
	}
}

func TestApproveRefusesStaleDigest(t *testing.T) {
	f := newPlanFixture(t)
	req := f.approveRequest()
	req.PlanDigest = otherDigest()
	assertRefused(t, f.controller.Approve(t.Context(), req), daemon.PlanReasonStaleDigest, "")
	f.assertNoApproval()
}

func TestApproveReplayAndConflict(t *testing.T) {
	f := newPlanFixture(t)
	first := f.approved()
	rows, views := len(f.journal.rows), len(f.views.calls)
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
	f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = "reloaded" })
	f.store.resetOperations()
	f.journal.resetReads()
	configReads := f.config.reads
	want := first
	want.State = leaf.RunStateExecuting
	if replay := f.replayed(); !reflect.DeepEqual(*replay.Plan, want) {
		t.Errorf("replay = %+v, want %+v", *replay.Plan, want)
	}
	if got := f.journal.readNames(); !slices.Equal(got, []string{"plan_decision_by_request", "events"}) {
		t.Errorf("replay reads = %v", got)
	}
	conflicts := map[string]func(*daemon.ControlRequest){
		"other digest": func(r *daemon.ControlRequest) { r.PlanDigest = otherDigest() },
		"other run":    func(r *daemon.ControlRequest) { r.RunID = otherRunID },
		"other replay": func(r *daemon.ControlRequest) { r.RequestID = "approve-request-2" },
	}
	for name, edit := range conflicts {
		req := f.approveRequest()
		edit(&req)
		if resp := f.controller.Approve(t.Context(), req); resp.OK || resp.Plan != nil ||
			resp.Reason != daemon.PlanReasonStateConflict || resp.Message != "" {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	if len(f.journal.rows) != rows || len(f.views.calls) != views || f.journal.txCount != 1 ||
		len(f.store.operations()) != 0 || f.config.reads != configReads {
		t.Errorf("replay or conflict changed state: %v", f.store.operations())
	}
	f.failJournalRead("approval_by_run")
	req := f.approveRequest()
	req.RequestID = "approve-request-3"
	assertRefused(t, f.controller.Approve(t.Context(), req), daemon.PlanReasonStoreError, "")
}

func (f *planFixture) competingApproval() l1.PlanApprovalState {
	result := f.unapprovedResult()
	return l1.PlanApprovalState{
		RunID: planRunIDValue, TraceID: planRunIDValue, ReplayRequestID: planReplayID, RequestID: planRequestID,
		PlanDigest: f.planDigest, ValidationDigest: result.ValidationDigest, RepositoryID: "portal/app",
		PortalGeneration: planGeneration, BaseRevision: planBaseSHA,
		ApprovalGrantID: staleGrantC, ApprovedBy: planSubject, ApprovedAt: "2026-03-04T05:00:00.000Z",
		Outcome: "approved", Via: "cli",
	}
}

func TestApproveReplayLeavesNoGrantSlot(t *testing.T) {
	cases := map[string]struct {
		edit   func(*l1.PlanApprovalState)
		replay bool
	}{
		"exact replay":      {func(*l1.PlanApprovalState) {}, true},
		"other digest":      {func(s *l1.PlanApprovalState) { s.PlanDigest = otherDigest() }, false},
		"other replay id":   {func(s *l1.PlanApprovalState) { s.ReplayRequestID = "approve-request-9" }, false},
		"same id elsewhere": {func(s *l1.PlanApprovalState) { s.RunID, s.TraceID = otherRunID, otherRunID }, false},
	}
	for name, tc := range cases {
		for _, removeFails := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s removeFails=%t", name, removeFails), func(t *testing.T) {
				f := newPlanFixture(t)
				competing := f.competingApproval()
				tc.edit(&competing)
				f.journal.beforeTx = func() { f.journal.rows = append(f.journal.rows, approvalRow(t, competing)) }
				if removeFails {
					f.store.failRemove = func(string) error { return kindedError{kind: "unreadable"} }
				}
				resp := f.approve()
				assertRaceOutcome(t, resp, competing, tc.replay)
				if len(f.journal.rowsOf(daemon.EventPlanApproved)) != 1 || len(f.views.calls) != 0 ||
					len(f.journal.appended) != 0 {
					t.Errorf("race appended %v", f.journal.appended)
				}
				f.assertCleanupOutcome(removeFails)
			})
		}
	}
}

func assertRaceOutcome(t *testing.T, resp daemon.ControlResponse, stored l1.PlanApprovalState, replay bool) {
	t.Helper()
	if !replay {
		assertRefused(t, resp, daemon.PlanReasonStateConflict, "")
		return
	}
	if !resp.OK || resp.Plan == nil || resp.Plan.ApprovalGrantID != stored.ApprovalGrantID ||
		resp.Plan.ApprovedAt != stored.ApprovedAt || resp.Plan.State != leaf.RunStateAwaitingPlanApproval ||
		resp.Plan.PortalGeneration == nil || *resp.Plan.PortalGeneration != stored.PortalGeneration {
		t.Errorf("race replay = %+v", resp)
	}
}

// assertCleanupOutcome checks that the new grant slot is gone, or that its failed removal is logged.
func (f *planFixture) assertCleanupOutcome(removeFails bool) {
	f.t.Helper()
	records := f.records(daemon.RecordPlanGrantSlotCleanupFailed)
	if !removeFails {
		if len(f.grantSlots()) != 0 || len(records) != 0 {
			f.t.Errorf("slots = %v, cleanup records = %v", f.grantSlots(), records)
		}
		return
	}
	if len(records) != 1 || records[0]["level"] != "WARN" || records[0]["run_id"] != planRunIDValue ||
		records[0]["item"] != f.grantSlots()[0] || records[0]["reason"] != "remove_failed" {
		f.t.Errorf("cleanup records = %v", records)
	}
}

func TestApproveFailedTransactionCleansGrantSlotAndRetry(t *testing.T) {
	for _, removeFails := range []bool{false, true} {
		t.Run(fmt.Sprintf("removeFails=%t", removeFails), func(t *testing.T) {
			f := newPlanFixture(t)
			f.journal.failCommit = errors.New("commit")
			if removeFails {
				f.store.failRemove = func(string) error { return kindedError{kind: "unreadable"} }
			}
			assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
			f.assertCleanupOutcome(removeFails)
			leftover := f.grantSlots()
			f.journal.failCommit, f.store.failRemove = nil, nil
			f.store.resetOperations()
			result := f.approved()
			if got := f.grantSlots(); !slices.Equal(got, []string{string(result.ApprovalGrantID)}) {
				t.Errorf("slots = %v", got)
			}
			ops := f.store.operations()
			for _, item := range leftover {
				removed := slices.Index(ops, "remove "+slotName(l1.RunSlotGrant, item))
				written := slices.Index(ops, "write "+slotName(l1.RunSlotGrant, string(result.ApprovalGrantID)))
				if removed < 0 || written < removed {
					t.Errorf("operations = %v", ops)
				}
			}
		})
	}
}

func TestApproveFailedTransactionKeepsPreExistingGrantSlot(t *testing.T) {
	probe := newPlanFixture(t)
	result := probe.approved()
	item := string(result.ApprovalGrantID)
	slot, err := l1.NewRunSlot(l1.RunSlotGrant, item)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := probe.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatal(err)
	}
	f := newPlanFixture(t)
	f.journal.events = append(f.journal.events, schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: item,
		ContentDigest: f.planDigest, GrantState: schemas.Set(leaf.ApprovalGrantApproved),
	})
	f.publish(l1.RunSlotGrant, item, raw)
	f.journal.failCommit = errors.New("commit")
	assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
	if got := f.grantSlots(); !reflect.DeepEqual(got, []string{item}) {
		t.Errorf("slots = %v, want the pre-existing slot %s", got, item)
	}
	if removed := f.removals(); len(removed) != 0 {
		t.Errorf("removals = %v, want none", removed)
	}
	kept, err := f.directory().ReadRunContent(t.Context(), slot)
	if err != nil || string(kept) != string(raw) {
		t.Errorf("slot bytes = %q, err=%v; want the pre-existing bytes", kept, err)
	}
	if records := f.records(daemon.RecordPlanGrantSlotCleanupFailed); len(records) != 0 {
		t.Errorf("cleanup records = %v, want none", records)
	}
}

func TestApproveRollbackLeavesNoReplayRow(t *testing.T) {
	for _, action := range []string{daemon.EventPlanApproved, string(schemas.FactoryEventGrantStateChanged)} {
		t.Run(action, func(t *testing.T) {
			f := newPlanFixture(t)
			events := len(f.journal.events)
			f.journal.failAppend = action
			assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
			f.assertNoApproval()
			if len(f.journal.events) != events {
				t.Errorf("events = %v", f.journal.events)
			}
			if _, found, err := f.journal.PlanApprovalByRequestID(t.Context(), planReplayID); found || err != nil {
				t.Errorf("replay row found = %t %v", found, err)
			}
		})
	}
}

func TestApproveRefusesForeignPeer(t *testing.T) {
	f := newPlanFixture(t)
	f.journal.resetReads()
	req := f.approveRequest()
	req.Peer.UID++
	assertRefused(t, f.controller.Approve(t.Context(), req), daemon.PlanReasonUnauthorized, "")
	bad := map[string]func(*daemon.ControlRequest){
		"run":     func(r *daemon.ControlRequest) { r.RunID = "" },
		"digest":  func(r *daemon.ControlRequest) { r.PlanDigest = "abc" },
		"request": func(r *daemon.ControlRequest) { r.RequestID = " " },
	}
	for name, edit := range bad {
		req = f.approveRequest()
		edit(&req)
		if resp := f.controller.Approve(t.Context(), req); resp.Reason != daemon.PlanReasonBadRequest || resp.OK {
			t.Errorf("%s: %+v", name, resp)
		}
	}
	if len(f.journal.readNames())+len(f.store.operations())+f.config.reads != 0 {
		t.Errorf("refused approve read state: %v %v", f.journal.readNames(), f.store.operations())
	}
	f.assertNoApproval()
}

// assertRefusedBeforePortal checks that no portal, configuration or grant slot was read.
func (f *planFixture) assertRefusedBeforePortal() {
	f.t.Helper()
	if slices.Contains(f.journal.readNames(), "submission") || f.config.reads != 0 {
		f.t.Errorf("reads = %v, config reads = %d", f.journal.readNames(), f.config.reads)
	}
	for _, op := range f.store.operations() {
		if strings.Contains(op, "/grant") {
			f.t.Errorf("grant slot operation %q", op)
		}
	}
	f.assertNoApproval()
}

func TestApproveRefusesWorkspaceRepository(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.repository = workspaceRepository() })
	assertRefused(t, f.approve(), daemon.PlanReasonUnsupportedRepository, "")
	f.assertRefusedBeforePortal()
}

func TestApproveRefusesMalformedRepository(t *testing.T) {
	cases := map[string][2]string{
		"no alias":       {"portal/", "main"},
		"upper alias":    {"portal/App", "main"},
		"leading hyphen": {"portal/-app", "main"},
		"long alias":     {"portal/" + strings.Repeat("a", 65), "main"},
		"no prefix":      {"app", "main"},
		"portal no ref":  {"portal/app", "none"},
		"workspace ref":  {"workspace", "main"},
	}
	for name, repository := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) {
				s.repository.ID, s.repository.BaseRef = leaf.ResourceID(repository[0]), repository[1]
			})
			assertRefused(t, f.approve(), daemon.PlanReasonUnsupportedRepository, "")
			f.assertRefusedBeforePortal()
			assertRefused(t, f.show(), daemon.PlanReasonApprovalBindingMissing, "")
			if slices.Contains(f.journal.readNames(), "submission") {
				t.Errorf("reads = %v", f.journal.readNames())
			}
		})
	}
}

func TestApproveRefusesMissingPortalSubmission(t *testing.T) {
	for name, fault := range portalBindingFaults() {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			fault(f)
			assertRefused(t, f.approve(), daemon.PlanReasonApprovalBindingMissing, "")
			f.assertNoApproval()
			for _, op := range f.store.operations() {
				if strings.HasPrefix(op, "write ") {
					t.Errorf("operation %q", op)
				}
			}
		})
	}
}

func TestApproveRefusesPlanWithoutSteps(t *testing.T) {
	// A stored plan without steps is an analysis report. The plan schema refuses an empty step list.
	report := schemas.Plan{Description: "Report.", Analysis: schemas.Set(schemas.Value{
		Kind: schemas.KindMap, Fields: map[string]schemas.Value{
			"totalFiles": {Kind: schemas.KindInt, Number: "12"},
		},
	})}
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.plan = report })
	assertRefused(t, f.approve(), daemon.PlanReasonUnsupportedExecutionPlan, "")
	f.assertNoApproval()
}

func TestApproveRefusesUnsupportedActionTool(t *testing.T) {
	for _, tool := range []string{"run_command", "fetch_url", "git_info", "remember_fact"} {
		t.Run(tool, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) { s.plan = planWithTools("read_file", tool) })
			assertRefused(t, f.approve(), daemon.PlanReasonUnsupportedExecutionTool, "")
			f.assertNoApproval()
		})
	}
	t.Run("aliases are offered", func(t *testing.T) {
		f := newPlanFixture(t, func(s *planFixtureSpec) { s.plan = planWithTools("edit", "ls", "grep", "write") })
		f.approved()
	})
}

func TestFixApproveRefusesInvalidWriteAction(t *testing.T) {
	for name, action := range invalidWriteActions() {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t, func(s *planFixtureSpec) { s.plan = planWithActions(action) })
			assertRefused(t, f.approve(), daemon.PlanReasonInvalidWriteAction, "")
			f.assertNoApproval()
		})
	}
}

func (f *planFixture) objects() []string {
	return f.store.names("runs/" + planRunIDValue + "/objects/")
}

func (f *planFixture) removals() []string {
	removed := []string{}
	for _, op := range f.store.operations() {
		if name, ok := strings.CutPrefix(op, "remove "+slotName(l1.RunSlotGrant, "")); ok {
			removed = append(removed, name)
		}
	}
	return removed
}

func TestApproveCleanupPreservesReferencedGrantSlot(t *testing.T) {
	f := newPlanFixture(t)
	for _, item := range []string{staleGrantC, staleGrantB, staleGrantA} {
		f.publish(l1.RunSlotGrant, item, []byte(item))
	}
	f.rawSlot(l1.RunSlotGrant, "grant-NOT-A-UUID", []byte("x"))
	f.journal.events = append(f.journal.events, schemas.FactoryEvent{
		Version: 1, Type: schemas.FactoryEventGrantStateChanged, RecordID: staleGrantB,
		ContentDigest: f.planDigest, GrantState: schemas.Set(leaf.ApprovalGrantApproved),
	})
	// Another writer commits the approval that names grant C after the replay and run pre-reads.
	f.journal.onRead = func(name string) {
		if name == "events" {
			competing := f.competingApproval()
			competing.ReplayRequestID = "approve-request-9"
			f.journal.rows = append(f.journal.rows, approvalRow(t, competing))
		}
	}
	objects := f.objects()
	f.store.resetOperations()
	assertRefused(t, f.approve(), daemon.PlanReasonStateConflict, "")
	got := f.grantSlots()
	if !slices.Equal(got, []string{"grant-NOT-A-UUID", staleGrantB, staleGrantC}) {
		t.Errorf("slots = %v", got)
	}
	if removed := f.removals(); len(removed) != 2 || removed[0] != staleGrantA {
		t.Errorf("removals = %v", removed)
	}
	for _, object := range objects {
		if !slices.Contains(f.objects(), object) {
			t.Errorf("object %s removed", object)
		}
	}
}

func TestApproveCleanupRemovalErrorLogsAndContinues(t *testing.T) {
	cases := map[string]error{
		"remove_failed":     kindedError{kind: "unreadable"},
		"canceled":          context.Canceled,
		"deadline_exceeded": context.DeadlineExceeded,
		"write_failed":      errors.New("broken"),
	}
	for reason, failure := range cases {
		t.Run(reason, func(t *testing.T) {
			f := newPlanFixture(t)
			for _, item := range []string{staleGrantB, staleGrantA} {
				f.publish(l1.RunSlotGrant, item, []byte(item))
			}
			f.store.failRemove = func(name string) error {
				if strings.HasSuffix(name, staleGrantA) {
					return failure
				}
				return nil
			}
			f.store.resetOperations()
			result := f.approved()
			if removed := f.removals(); !slices.Equal(removed, []string{staleGrantA, staleGrantB}) {
				t.Errorf("removals = %v", removed)
			}
			want := []string{string(result.ApprovalGrantID), staleGrantA}
			slices.Sort(want)
			if got := f.grantSlots(); !slices.Equal(got, want) {
				t.Errorf("slots = %v, want %v", got, want)
			}
			f.assertRemovalRecord(staleGrantA, reason)
		})
	}
}

func (f *planFixture) assertRemovalRecord(item, reason string) {
	f.t.Helper()
	records := f.records(daemon.RecordPlanGrantSlotCleanupFailed)
	if len(records) != 1 || records[0]["reason"] != reason || records[0]["item"] != item ||
		records[0]["run_id"] != planRunIDValue {
		f.t.Errorf("records = %v", records)
	}
}

func TestApproveJournalPayloadExact(t *testing.T) {
	f := newPlanFixture(t)
	f.approved()
	rows := f.journal.rowsOf(daemon.EventPlanApproved)
	if len(rows) != 1 {
		t.Fatalf("rows = %d", len(rows))
	}
	validation := f.unapprovedResult().ValidationDigest
	want := `{"run_id":"` + planRunIDValue + `","trace_id":"` + planRunIDValue +
		`","replay_request_id":"approve-request-1","request_id":"request-11111111","plan_digest":"` +
		string(f.planDigest) + `","validation_digest":"` + string(validation) +
		`","repository_id":"portal/app","portal_generation":7,"base_revision":"` + planBaseSHA +
		`","approval_grant_id":"grant-00000000-0000-4000-8000-000000000001","approved_by":"uid:1000",` +
		`"approved_at":"2026-03-04T05:06:07.891Z","outcome":"approved","via":"cli"}`
	row := rows[0]
	if string(row.Payload) != want {
		t.Errorf("payload = %s, want %s", row.Payload, want)
	}
	approvedAt := planClockValue()
	if row.ID != f.ids[5] || row.Actor != "system" || row.TraceID != planRunIDValue || row.Target != nil ||
		!row.Timestamp.Equal(approvedAt) {
		t.Errorf("row = %+v", row)
	}
	f.assertGrantEvents()
}

// assertGrantEvents checks the approved and consumed events and their envelopes.
func (f *planFixture) assertGrantEvents() {
	f.t.Helper()
	events := f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)
	states := []leaf.ApprovalGrantState{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed}
	if len(events) != len(states) || len(f.journal.envelopes) != len(states) {
		f.t.Fatalf("events = %v", events)
	}
	for i, event := range events {
		if event.RecordID != "grant-"+f.ids[0] || event.ContentDigest != f.planDigest ||
			event.GrantState.Value != states[i] {
			f.t.Errorf("event %d = %+v", i, event)
		}
		want := l1.JournalEnvelope{
			ID: f.ids[3+i], TraceID: planRunIDValue, Actor: "system", Timestamp: planClockValue(),
		}
		envelope := f.journal.envelopes[i]
		envelope.Timestamp = envelope.Timestamp.In(want.Timestamp.Location())
		if !reflect.DeepEqual(envelope, want) {
			f.t.Errorf("envelope %d = %+v, want %+v", i, envelope, want)
		}
	}
}

func TestApproveUsesRunRequestIDForView(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.requestID = "request-persisted" })
	f.approved()
	want := []publishedView{{
		requestID: "request-persisted", approvedBy: planSubject, approvedAt: planClockValue().UTC(),
	}}
	if !reflect.DeepEqual(f.views.calls, want) {
		t.Errorf("publications = %+v, want %+v", f.views.calls, want)
	}
}

func TestApproveViewFailureLogsAndPreservesDecision(t *testing.T) {
	cases := map[string]struct {
		failure error
		reason  string
	}{
		"bounded":      {&daemon.PlanViewError{Reason: daemon.PlanViewReasonActiveFailed}, "active_failed"},
		"wrapped":      {fmt.Errorf("view: %w", &daemon.PlanViewError{Reason: "render_failed"}), "render_failed"},
		"unknown":      {&daemon.PlanViewError{Reason: "/home/secret"}, "write_failed"},
		"unclassified": {errors.New("open /home/secret"), "write_failed"},
		"canceled":     {context.Canceled, "canceled"},
		"deadline":     {context.DeadlineExceeded, "deadline_exceeded"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.views.err = tc.failure
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			f.views.during = cancel
			resp := f.controller.Approve(ctx, f.approveRequest())
			if !resp.OK || resp.Plan == nil || resp.Plan.Outcome != "approved" {
				t.Fatalf("approve = %+v", resp)
			}
			f.assertViewFailure(tc.reason)
		})
	}
}

func (f *planFixture) assertViewFailure(reason string) {
	f.t.Helper()
	rows := f.journal.rowsOf(daemon.EventPlanViewWriteFailed)
	want := `{"run_id":"` + planRunIDValue + `","request_id":"request-11111111","reason":"` + reason + `"}`
	if len(rows) != 1 || string(rows[0].Payload) != want || rows[0].Actor != "system" || rows[0].Target != nil ||
		rows[0].TraceID != planRunIDValue || !rows[0].Timestamp.Equal(planClockValue()) || rows[0].ID != f.ids[6] {
		f.t.Errorf("view failure rows = %+v", rows)
	}
	f.assertViewRecord(reason)
	if len(f.journal.rowsOf(daemon.EventPlanApproved)) != 1 || len(f.grantSlots()) != 1 ||
		len(f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)) != 2 {
		f.t.Error("view failure changed the committed approval")
	}
	if strings.Contains(f.logs.String(), "secret") {
		f.t.Errorf("logs = %s", f.logs)
	}
}

func (f *planFixture) assertViewRecord(reason string) {
	f.t.Helper()
	records := f.records(daemon.RecordPlanViewWriteFailed)
	if len(records) != 1 || records[0]["level"] != "ERROR" || records[0]["run_id"] != planRunIDValue ||
		records[0]["request_id"] != planRequestID || records[0]["reason"] != reason {
		f.t.Errorf("records = %v", records)
	}
}

func TestApproveViewFailureWithoutRowStillSucceeds(t *testing.T) {
	cases := map[string]func(*planFixture){
		"append refused": func(f *planFixture) { f.journal.failAppend = daemon.EventPlanViewWriteFailed },
		"no id": func(f *planFixture) {
			f.idFailure = func(call int) (string, error, bool) { return "", errors.New("entropy"), call == 7 }
		},
	}
	for name, fault := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			f.views.err = errors.New("broken")
			fault(f)
			f.approved()
			if len(f.journal.rowsOf(daemon.EventPlanViewWriteFailed)) != 0 ||
				len(f.records(daemon.RecordPlanViewWriteFailed)) != 1 ||
				len(f.records("daemon.audit.degraded")) != 1 {
				t.Errorf("logs = %s", f.logs)
			}
		})
	}
}

func TestApproveRecordsApprovalLog(t *testing.T) {
	f := newPlanFixture(t)
	result := f.approved()
	f.replayed()
	records := f.records(daemon.RecordPlanApproved)
	if len(records) != 1 {
		t.Fatalf("records = %v", records)
	}
	record := records[0]
	delete(record, "time")
	want := map[string]any{
		"level": "INFO", "msg": daemon.RecordPlanApproved, "run_id": planRunIDValue,
		"request_id": planRequestID, "plan_digest": string(f.planDigest), "approved_by": planSubject,
		"approval_grant_id": string(result.ApprovalGrantID),
	}
	if !reflect.DeepEqual(record, want) {
		t.Errorf("record = %v, want %v", record, want)
	}
}

func TestApproveGrantSlotPublishFailure(t *testing.T) {
	cases := map[string]func(*planFixture){
		"object write": func(f *planFixture) {
			f.store.failWrite = func(string) error { return errors.New("full") }
		},
		"slot write": func(f *planFixture) {
			f.store.failWrite = func(name string) error {
				if strings.Contains(name, "/grant/") {
					return errors.New("full")
				}
				return nil
			}
		},
		"read back": func(f *planFixture) {
			f.store.failRead = func(name string) error {
				if _, published := f.store.files[name]; published && strings.Contains(name, "/grant/") {
					return errors.New("disk")
				}
				return nil
			}
		},
	}
	for name, fault := range cases {
		t.Run(name, func(t *testing.T) {
			f := newPlanFixture(t)
			fault(f)
			assertRefused(t, f.approve(), daemon.PlanReasonStoreError, "")
			f.assertNoApproval()
			if f.journal.txCount != 0 || len(f.journal.rowsOf(daemon.EventPlanViewWriteFailed)) != 0 {
				t.Errorf("transactions = %d", f.journal.txCount)
			}
		})
	}
}

// A second approval must not clean the grant slot that the first one published but has not committed.
func TestApproveSerializesConcurrentApprovals(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := newPlanFixture(t)
		release := make(chan struct{})
		f.journal.beforeTx = func() { <-release }
		first := make(chan daemon.ControlResponse, 1)
		go func() { first <- f.approve() }()
		synctest.Wait()
		f.journal.resetReads()
		second := make(chan daemon.ControlResponse, 1)
		req := f.approveRequest()
		req.RequestID = "approve-request-2"
		go func() { second <- f.controller.Approve(t.Context(), req) }()
		synctest.Wait()
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		assertRefused(t, f.controller.Approve(ctx, f.approveRequest()), daemon.PlanReasonStoreError, "")
		if reads := f.journal.readNames(); len(reads) != 0 || len(f.grantSlots()) != 1 {
			t.Errorf("waiting approval read %v, slots %v", reads, f.grantSlots())
		}
		close(release)
		if resp := <-first; !resp.OK {
			t.Errorf("first = %+v", resp)
		}
		assertRefused(t, <-second, daemon.PlanReasonStateConflict, "")
		if len(f.grantSlots()) != 1 {
			t.Errorf("slots = %v", f.grantSlots())
		}
	})
}
