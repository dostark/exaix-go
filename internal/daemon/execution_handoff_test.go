package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type handoffScanner struct {
	runs []leaf.RunID
	err  error
}

func (s *handoffScanner) ApprovedUnexecutedRuns(context.Context) ([]leaf.RunID, error) {
	return append([]leaf.RunID(nil), s.runs...), s.err
}

func handoffClock() time.Time { return time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC) }

func corePlanFixture(t *testing.T) *planFixture {
	t.Helper()
	return newPlanFixture(t, func(s *planFixtureSpec) { s.plan = planWithTools("read_file", "write_file") })
}

func newTestHandoff(
	t *testing.T, f *planFixture, scanner l1.ApprovalRunScanner, logger *slog.Logger,
) *daemon.ExecutionHandoff {
	t.Helper()
	if scanner == nil {
		scanner = &handoffScanner{}
	}
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(f.logs, nil))
	}
	handoff, err := daemon.NewExecutionHandoff(daemon.ExecutionHandoffConfig{
		ExecutionRuntime: testExecutionRuntime(f, logger),
		Approvals:        f.journal, Scanner: scanner,
	})
	if err != nil {
		t.Fatalf("NewExecutionHandoff: %v", err)
	}
	return handoff
}

func fixtureRunDirectory(f *planFixture) daemon.RunDirectoryFactory {
	return func(runID leaf.RunID) (*l1.RunDirectory, error) {
		if f.runsErr != nil {
			return nil, f.runsErr
		}
		return l1.NewRunDirectory(string(runID), f.store)
	}
}

//nolint:gocyclo // The test checks transition, log, idempotence and replay together.
func TestExecutionHandoffTransitionsOnce(t *testing.T) {
	f := corePlanFixture(t)
	f.approved()
	stateEvents := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
	handoff := newTestHandoff(t, f, nil, nil)
	if err := handoff.StartApprovedRun(t.Context(), planRunIDValue); err != nil {
		t.Fatalf("StartApprovedRun: %v", err)
	}
	stateEventsAfter := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(stateEventsAfter) != stateEvents+1 {
		t.Fatalf("state events = %d, want %d", len(stateEventsAfter), stateEvents+1)
	}
	last := stateEventsAfter[len(stateEventsAfter)-1]
	if last.RunState.Value != leaf.RunStateExecuting || last.ContentDigest != f.planDigest {
		t.Fatalf("executing event = %+v", last)
	}
	env := f.journal.envelopes[len(f.journal.envelopes)-1]
	if env.Actor != "system" || env.TraceID != planRunIDValue || !env.Timestamp.Equal(handoffClock()) ||
		env.ID == "" {
		t.Fatalf("executing envelope = %+v", env)
	}
	records := f.records(daemon.RecordExecutionRunStarted)
	if len(records) != 1 {
		t.Fatalf("run started records = %v", records)
	}
	record := records[0]
	if record["level"] != "INFO" || record["run_id"] != planRunIDValue ||
		record["request_id"] != planRequestID || record["plan_digest"] != string(f.planDigest) ||
		record["step_count"] != float64(1) {
		t.Fatalf("run started record = %v", record)
	}
	rows := len(f.journal.rows)
	if err := handoff.StartApprovedRun(t.Context(), planRunIDValue); err != nil {
		t.Fatalf("repeated handoff: %v", err)
	}
	if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != len(stateEventsAfter) ||
		len(f.journal.rows) != rows || len(f.records(daemon.RecordExecutionRunStarted)) != 1 {
		t.Fatalf("already executing handoff appended a row or record")
	}
}

//nolint:gocognit // The table checks each grant and approval binding refusal.
func TestExecutionHandoffValidatesGrantAndReplay(t *testing.T) {
	cases := map[string]func(*planFixture){
		"missing approval": func(f *planFixture) { f.journal.removeRows(daemon.EventPlanApproved) },
		"mismatched approval request": func(f *planFixture) {
			editApprovalRow(t, f, func(s *l1.PlanApprovalState) { s.RequestID = "other-request" })
		},
		"plan digest mismatch": func(f *planFixture) {
			f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, []byte("different plan"))
		},
		"v1 grant": func(f *planFixture) {
			grant := f.grant(f.grantSlots()[0])
			v1 := `{"schema_version":1,"grant_id":"` + string(grant.GrantID) +
				`","operation_id":"` + string(grant.OperationID) +
				`","approval_receipt_id":"` + string(grant.ApprovalReceiptID) +
				`","requirement_id":"` + string(grant.RequirementID) +
				`","approver_subject_id":"` + string(grant.ApproverSubjectID) +
				`","tenant_id":"` + string(grant.TenantID) +
				`","resource_id":"` + string(grant.ResourceID) +
				`","policy_revision":"` + grant.PolicyRevision +
				`","content_digest":"` + string(grant.ContentDigest) +
				`","expires_at":"` + grant.ExpiresAt + `"}`
			f.replaceSlot(l1.RunSlotGrant, f.grantSlots()[0], []byte(v1))
		},
		"malformed grant": func(f *planFixture) {
			f.replaceSlot(l1.RunSlotGrant, f.grantSlots()[0], []byte("{"))
		},
		"wrong grant plan digest": func(f *planFixture) {
			editGrant(t, f, func(g *schemas.ApprovalGrant) { g.PlanDigest = otherDigest() })
		},
		"wrong grant repository": func(f *planFixture) {
			editGrant(t, f, func(g *schemas.ApprovalGrant) { g.RepositoryID = "portal/other" })
		},
		"wrong grant generation": func(f *planFixture) {
			editGrant(t, f, func(g *schemas.ApprovalGrant) { g.PortalGeneration = planGeneration + 1 })
		},
		"wrong grant base": func(f *planFixture) {
			editGrant(t, f, func(g *schemas.ApprovalGrant) { g.BaseRevision = strings.Repeat("1", 40) })
		},
		"missing grant policy revision": func(f *planFixture) {
			item := f.grantSlots()[0]
			grant := f.grant(item)
			raw, err := schemas.EncodeApprovalGrant(grant)
			if err != nil {
				t.Fatal(err)
			}
			replaced := strings.Replace(string(raw), `"policy_revision":"`+grant.PolicyRevision+`"`,
				`"policy_revision":""`, 1)
			if replaced == string(raw) {
				t.Fatal("policy revision not replaced")
			}
			f.replaceSlot(l1.RunSlotGrant, item, []byte(replaced))
		},
		"missing grant": func(f *planFixture) {
			f.dropSlot(l1.RunSlotGrant, f.grantSlots()[0])
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := corePlanFixture(t)
			f.approved()
			edit(f)
			before := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			handoff := newTestHandoff(t, f, nil, nil)
			err := handoff.StartApprovedRun(t.Context(), planRunIDValue)
			if err == nil {
				t.Fatal("invalid handoff succeeded")
			}
			if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != before {
				t.Fatal("invalid handoff appended a transition")
			}
		})
	}
	t.Run("already executing", func(t *testing.T) {
		f := corePlanFixture(t)
		f.approved()
		f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
		before := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
		rows := len(f.journal.rows)
		handoff := newTestHandoff(t, f, nil, nil)
		if err := handoff.StartApprovedRun(t.Context(), planRunIDValue); err != nil {
			t.Fatalf("already executing: %v", err)
		}
		if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != before || len(f.journal.rows) != rows {
			t.Fatal("already executing handoff appended a row")
		}
	})
}

func editApprovalRow(t *testing.T, f *planFixture, edit func(*l1.PlanApprovalState)) {
	t.Helper()
	for index := range f.journal.rows {
		if f.journal.rows[index].ActionType != daemon.EventPlanApproved {
			continue
		}
		state, err := l1.DecodePlanApprovalState(f.journal.rows[index].Payload, schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		edit(&state)
		raw, err := json.Marshal(state)
		if err != nil {
			t.Fatal(err)
		}
		f.journal.rows[index].Payload = raw
		return
	}
	t.Fatal("no approval row")
}

func editGrant(t *testing.T, f *planFixture, edit func(*schemas.ApprovalGrant)) {
	t.Helper()
	item := f.grantSlots()[0]
	grant := f.grant(item)
	edit(&grant)
	raw, err := schemas.EncodeApprovalGrant(grant)
	if err != nil {
		t.Fatal(err)
	}
	f.replaceSlot(l1.RunSlotGrant, item, raw)
}

// swapApprovedPlan replaces the plan of an approved run and binds the approval to the new digest. Approval
// refuses such a plan, so this is the state of a run that another build approved.
func swapApprovedPlan(t *testing.T, f *planFixture, plan schemas.Plan) {
	t.Helper()
	raw := f.encodePlan(plan)
	previous, digest := f.planDigest, daemon.PlanReplyDigest(raw)
	f.replaceSlot(l1.RunSlotPlan, daemon.PlanSlotItem, raw)
	editGrant(t, f, func(grant *schemas.ApprovalGrant) { grant.PlanDigest, grant.ContentDigest = digest, digest })
	editApprovalRow(t, f, func(state *l1.PlanApprovalState) { state.PlanDigest = digest })
	for index := range f.journal.events {
		if f.journal.events[index].ContentDigest == previous {
			f.journal.events[index].ContentDigest = digest
		}
	}
}

//nolint:gocognit // The test checks every deferred tool refusal.
func TestExecutionHandoffRejectsDeferredPlanTool(t *testing.T) {
	type refusedPlan struct {
		plan   schemas.Plan
		reason string
	}
	cases := map[string]refusedPlan{}
	for _, tool := range []string{"run_command", "fetch_url", "git_info"} {
		cases[tool] = refusedPlan{plan: planWithTools(tool), reason: "unsupported_execution_tool"}
	}
	for name, action := range invalidWriteActions() {
		cases[name] = refusedPlan{plan: planWithActions(action), reason: "invalid_write_action"}
	}
	for name, tt := range cases {
		t.Run(name, func(t *testing.T) {
			f := corePlanFixture(t)
			f.approved()
			swapApprovedPlan(t, f, tt.plan)
			before := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			scanner := &handoffScanner{runs: []leaf.RunID{planRunIDValue}}
			handoff := newTestHandoff(t, f, scanner, nil)
			err := handoff.StartApprovedRun(t.Context(), planRunIDValue)
			refusal, ok := errors.AsType[*daemon.HandoffRefusal](err)
			if !ok || refusal.Reason != tt.reason {
				t.Fatalf("handoff error = %v, want refusal %s", err, tt.reason)
			}
			if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != before {
				t.Fatal("a refused plan appended a transition")
			}
			if err := handoff.ReconcileApproved(t.Context()); err != nil {
				t.Fatalf("ReconcileApproved: %v", err)
			}
			if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != before {
				t.Fatal("ReconcileApproved transitioned a refused plan")
			}
			records := f.records(daemon.RecordExecutionHandoffFailed)
			if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
				records[0]["reason"] != tt.reason || records[0]["level"] != "WARN" {
				t.Fatalf("handoff failed records = %v", records)
			}
		})
	}
}

func TestExecutionHandoffRecoversApprovedRun(t *testing.T) {
	f := corePlanFixture(t)
	f.approved()
	scanner := &handoffScanner{runs: []leaf.RunID{planRunIDValue}}
	handoff := newTestHandoff(t, f, scanner, nil)
	before := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
	if err := handoff.ReconcileApproved(t.Context()); err != nil {
		t.Fatalf("ReconcileApproved: %v", err)
	}
	events := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) != before+1 || events[len(events)-1].RunState.Value != leaf.RunStateExecuting {
		t.Fatalf("events = %+v", events)
	}
	if err := handoff.ReconcileApproved(t.Context()); err != nil {
		t.Fatalf("second ReconcileApproved: %v", err)
	}
	if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != len(events) {
		t.Fatal("second reconcile appended another transition")
	}
	scanner.err = errors.New("scanner failed")
	if err := handoff.ReconcileApproved(t.Context()); err == nil {
		t.Fatal("scanner error was swallowed")
	}
}

func TestPlanControllerApproveInvokesHandoffAfterCommit(t *testing.T) {
	f := corePlanFixture(t)
	var calls int
	var committedInside bool
	cfg := f.controllerConfig()
	cfg.OnApproved = func(_ context.Context, runID leaf.RunID) error {
		calls++
		committedInside = len(f.journal.rowsOf(daemon.EventPlanApproved)) == 1 && runID == planRunIDValue
		return &daemon.HandoffRefusal{Reason: "unsupported_execution_tool"}
	}
	f.controller = f.newController(cfg)
	f.views.err = errors.New("view failed")
	resp := f.approve()
	if !resp.OK || resp.Plan == nil {
		t.Fatalf("approval with failing hook = %+v", resp)
	}
	if calls != 1 || !committedInside {
		t.Fatalf("hook calls = %d, committedInside = %t", calls, committedInside)
	}
	records := f.records(daemon.RecordExecutionHandoffFailed)
	if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
		records[0]["reason"] != "unsupported_execution_tool" || records[0]["level"] != "WARN" {
		t.Fatalf("handoff failed records = %v", records)
	}
	if strings.Contains(f.logs.String(), "/home") {
		t.Fatalf("logs carry a host path: %s", f.logs)
	}
}

func TestPlanApproveReplayRunsHandoffAndReportsCurrentState(t *testing.T) {
	f := corePlanFixture(t)
	f.approved()
	rowsBefore := len(f.journal.rowsOf(daemon.EventPlanApproved))
	var replayCalls int
	cfg := f.controllerConfig()
	cfg.OnApproved = func(context.Context, leaf.RunID) error {
		replayCalls++
		return nil
	}
	f.controller = f.newController(cfg)
	before := f.replayed()
	if before.Plan.State != leaf.RunStateAwaitingPlanApproval || replayCalls != 1 {
		t.Fatalf("replay before transition = %+v, calls=%d", before.Plan, replayCalls)
	}
	handoff := newTestHandoff(t, f, nil, nil)
	cfg.OnApproved = handoff.StartApprovedRun
	f.controller = f.newController(cfg)
	after := f.replayed()
	if after.Plan.State != leaf.RunStateExecuting || replayCalls != 1 {
		t.Fatalf("replay after transition = %+v, calls=%d", after.Plan, replayCalls)
	}
	if len(f.journal.rowsOf(daemon.EventPlanApproved)) != rowsBefore {
		t.Fatal("replay appended an approval row")
	}
}
