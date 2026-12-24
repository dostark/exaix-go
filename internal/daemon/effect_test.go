package daemon_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func parkFixture(t *testing.T) *planFixture {
	t.Helper()
	return newPlanFixture(t, func(s *planFixtureSpec) {
		s.plan = planWithTools("read_file")
		s.states = []leaf.RunState{leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting}
	})
}

func testExecutionRuntime(f *planFixture, logger *slog.Logger) daemon.ExecutionRuntime {
	if logger == nil {
		logger = slog.New(slog.NewJSONHandler(f.logs, nil))
	}
	return daemon.ExecutionRuntime{
		Journal: f.journal, Runs: fixtureRunDirectory(f), Clock: handoffClock, NewID: f.newID, Logger: logger,
	}
}

func newTestParkWriter(t *testing.T, f *planFixture) *daemon.ParkWriter {
	t.Helper()
	writer, err := daemon.NewParkWriter(daemon.ParkWriterConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Config:           f.config,
	})
	if err != nil {
		t.Fatalf("NewParkWriter: %v", err)
	}
	return writer
}

func escalationSlotID(reason string) string {
	return deterministicEscalationID(planRunIDValue, reason)
}

func deterministicEscalationID(runID leaf.RunID, reason string) string {
	return testEscalationID(string(runID), reason)
}

//nolint:gocognit,gocyclo // The test checks every park reason, security row and rollback path.
func TestParkStepRunWritesDurableTransition(t *testing.T) {
	t.Run("NewParkWriter refuses nil dependencies", func(t *testing.T) {
		f := parkFixture(t)
		base := daemon.ParkWriterConfig{
			ExecutionRuntime: testExecutionRuntime(f, nil),
			Config:           f.config,
		}
		cases := map[string]func(*daemon.ParkWriterConfig){
			"journal": func(c *daemon.ParkWriterConfig) { c.Journal = nil },
			"runs":    func(c *daemon.ParkWriterConfig) { c.Runs = nil },
			"config":  func(c *daemon.ParkWriterConfig) { c.Config = nil },
			"clock":   func(c *daemon.ParkWriterConfig) { c.Clock = nil },
			"new id":  func(c *daemon.ParkWriterConfig) { c.NewID = nil },
			"logger":  func(c *daemon.ParkWriterConfig) { c.Logger = nil },
		}
		for name, edit := range cases {
			cfg := base
			edit(&cfg)
			if _, err := daemon.NewParkWriter(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
				t.Errorf("%s nil dependency error = %v, want ErrInvalidStartup", name, err)
			}
		}
		if _, err := daemon.NewParkWriter(base); err != nil {
			t.Fatalf("valid config: %v", err)
		}
		if _, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{}); !errors.Is(err, daemon.ErrInvalidStartup) {
			t.Errorf("NewStepScheduler nil Parks error = %v, want ErrInvalidStartup", err)
		}
		if _, err := daemon.NewStepExecutor(daemon.StepExecutorConfig{}); !errors.Is(err, daemon.ErrInvalidStartup) {
			t.Errorf("NewStepExecutor nil Parks error = %v, want ErrInvalidStartup", err)
		}
	})

	reasons := []struct {
		reason  string
		kind    leaf.EscalationKind
		rows    int
		outcome schemas.SecurityOutcome
		cause   string
	}{
		{
			"approval_binding_missing", leaf.EscalationKindApprovalRequired, 1,
			schemas.SecurityOutcomeApprovalRequired, "run parked for an approval",
		},
		{
			"effect_reconciliation_required", leaf.EscalationKindOutcomeUnknown, 1,
			schemas.SecurityOutcomeUnknown, "run parked for an unknown effect outcome",
		},
		{"effect_failed", leaf.EscalationKindBlocked, 0, "", ""},
		{"out_of_scope_change", leaf.EscalationKindBlocked, 0, "", ""},
	}
	for _, tc := range reasons {
		t.Run(tc.reason, func(t *testing.T) {
			f := parkFixture(t)
			f.config.set(func(s *daemon.PlanningConfigSnapshot) { s.Generation = "" })
			writer := newTestParkWriter(t, f)
			beforeEvents := len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged))
			if err := writer.ParkStepRun(
				t.Context(), planRunIDValue, tc.reason, schemas.ApprovalGrant{}, nil,
			); err != nil {
				t.Fatalf("ParkStepRun: %v", err)
			}
			events := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
			if len(events) != beforeEvents+1 {
				t.Fatalf("state events = %d, want %d", len(events), beforeEvents+1)
			}
			park := events[len(events)-1]
			if park.RunState.Value != leaf.RunStateParked || !park.EscalationID.IsSet() ||
				!park.EscalationDigest.IsSet() {
				t.Fatalf("park event = %+v", park)
			}
			escID := escalationSlotID(tc.reason)
			if string(park.EscalationID.Value) != escID {
				t.Fatalf("escalation ID = %q, want %q", park.EscalationID.Value, escID)
			}
			slot, err := l1.NewRunSlot(l1.RunSlotEscalation, escID)
			if err != nil {
				t.Fatal(err)
			}
			raw, err := f.directory().ReadRunContent(t.Context(), slot)
			if err != nil {
				t.Fatalf("escalation slot: %v", err)
			}
			if string(park.EscalationDigest.Value) != string(daemon.PlanReplyDigest(raw)) {
				t.Fatalf("escalation digest = %q, want slot digest %q",
					park.EscalationDigest.Value, daemon.PlanReplyDigest(raw))
			}
			escalation, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
			if err != nil {
				t.Fatal(err)
			}
			if escalation.Kind != tc.kind || escalation.Context != tc.reason ||
				escalation.RunID != planRunIDValue || escalation.EscalationID != leaf.EscalationID(escID) ||
				escalation.RequiredDecision.Gate != leaf.DecisionGatePlan {
				t.Fatalf("escalation = %+v", escalation)
			}
			runDigest := daemon.PlanReplyDigest(f.encodeRun(f.run))
			if park.ContentDigest != runDigest {
				t.Fatalf("park content digest = %q, want run digest %q", park.ContentDigest, runDigest)
			}
			env := f.journal.envelopes[len(f.journal.envelopes)-1]
			if env.Actor != "system" || env.TraceID != planRunIDValue ||
				!env.Timestamp.Equal(handoffClock()) || env.ID == "" {
				t.Fatalf("park envelope = %+v", env)
			}
			securityRows := f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != tc.rows {
				t.Fatalf("security rows = %d, want %d: %+v", len(securityRows), tc.rows, securityRows)
			}
			if tc.rows == 1 {
				assertSecurityRow(t, securityRows[0], tc.outcome, tc.cause, "")
				event, err := schemas.DecodeSecurityEvent(securityRows[0].Payload, schemas.DefaultLimits())
				if err != nil {
					t.Fatal(err)
				}
				if event.PolicyRevision != "config-generation-unavailable" {
					t.Errorf("fallback policy revision = %q", event.PolicyRevision)
				}
			}
			assertParkedLogRecord(t, f, tc.reason, escID, tc.kind)

			rows := len(f.journal.rows)
			eventCount := len(f.journal.events)
			if err := writer.ParkStepRun(
				t.Context(), planRunIDValue, tc.reason, schemas.ApprovalGrant{}, nil,
			); err != nil {
				t.Fatalf("repeated ParkStepRun: %v", err)
			}
			if len(f.journal.rows) != rows || len(f.journal.events) != eventCount ||
				len(f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != tc.rows ||
				len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != len(events) {
				t.Fatal("already parked run appended rows")
			}
		})
	}

	t.Run("extra events and caller security commit in order", func(t *testing.T) {
		f := parkFixture(t)
		writer := newTestParkWriter(t, f)
		extraA := schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectFinished,
			RecordID: "effect-run-step-1-round-1", ContentDigest: f.planDigest,
			EffectStatus: schemas.Set(leaf.EffectStatusFailed), ObservedResult: schemas.Set("moved ref"),
		}
		extraB := schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectFinished,
			RecordID: "effect-run-step-1-round-2", ContentDigest: f.planDigest,
			EffectStatus: schemas.Set(leaf.EffectStatusFailed), ObservedResult: schemas.Set("failed"),
		}
		caller := schemas.SecurityEvent{
			Version: 1, DecisionRef: "dec-caller", PolicyRevision: "rev-caller",
			Outcome: schemas.SecurityOutcomeUnknown, Cause: "effect outcome is unknown and needs reconciliation",
			EffectRef: schemas.Set(leaf.EffectID("effect-run-step-1-round-2")),
		}
		grant := schemas.ApprovalGrant{PolicyRevision: "grant-policy"}
		if err := writer.ParkStepRun(t.Context(), planRunIDValue, "effect_reconciliation_required",
			grant, &caller, extraA, extraB); err != nil {
			t.Fatalf("ParkStepRun: %v", err)
		}
		events := f.journal.events
		if len(events) < 4 {
			t.Fatalf("events = %+v", events)
		}
		tail := events[len(events)-3:]
		if tail[0].Type != schemas.FactoryEventEffectFinished || tail[0].RecordID != extraA.RecordID ||
			tail[1].Type != schemas.FactoryEventEffectFinished || tail[1].RecordID != extraB.RecordID ||
			tail[2].Type != schemas.FactoryEventRunStateChanged ||
			tail[2].RunState.Value != leaf.RunStateParked {
			t.Fatalf("tail events = %+v", tail)
		}
		securityRows := f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 1 {
			t.Fatalf("security rows = %d, want one caller row", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			caller.Cause, "effect-run-step-1-round-2")
		decoded, err := schemas.DecodeSecurityEvent(securityRows[0].Payload, schemas.DefaultLimits())
		if err != nil {
			t.Fatal(err)
		}
		if decoded.DecisionRef != "dec-caller" || decoded.PolicyRevision != "rev-caller" {
			t.Fatalf("caller security row = %+v", decoded)
		}
		if rows := f.journal.rowsOf("git.commit.created"); len(rows) != 0 {
			t.Fatalf("park appended git.commit.created: %+v", rows)
		}
	})

	t.Run("failed transaction rolls back and retry reuses escalation", func(t *testing.T) {
		f := parkFixture(t)
		writer := newTestParkWriter(t, f)
		extra := schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectFinished,
			RecordID: "effect-run-step-1-round-1", ContentDigest: f.planDigest,
			EffectStatus: schemas.Set(leaf.EffectStatusFailed), ObservedResult: schemas.Set("failed"),
		}
		f.journal.failAppend = string(schemas.FactoryEventRunStateChanged)
		err := writer.ParkStepRun(t.Context(), planRunIDValue, "effect_failed",
			schemas.ApprovalGrant{}, nil, extra)
		if err == nil {
			t.Fatal("failed transaction succeeded")
		}
		if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 3 ||
			len(f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 ||
			len(f.journal.rowsOf("git.commit.created")) != 0 {
			t.Fatal("failed transaction left park rows behind")
		}
		slot, err := l1.NewRunSlot(l1.RunSlotEscalation, escalationSlotID("effect_failed"))
		if err != nil {
			t.Fatal(err)
		}
		before, err := f.directory().ReadRunContent(t.Context(), slot)
		if err != nil {
			t.Fatalf("escalation slot after failed park: %v", err)
		}
		f.journal.failAppend = ""
		if retryErr := writer.ParkStepRun(t.Context(), planRunIDValue, "effect_failed",
			schemas.ApprovalGrant{}, nil, extra); retryErr != nil {
			t.Fatalf("retry ParkStepRun: %v", retryErr)
		}
		after, err := f.directory().ReadRunContent(t.Context(), slot)
		if err != nil || string(after) != string(before) {
			t.Fatalf("escalation bytes changed: %v", err)
		}
		if len(f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 4 {
			t.Fatal("retry did not append the park event")
		}
	})
}

func testEscalationID(runID, reason string) string {
	sum := sha256.Sum256([]byte(runID + "\x00" + reason))
	return "esc-" + strings.ToLower(hex.EncodeToString(sum[:]))
}

func assertSecurityRow(
	t *testing.T, row l1.JournalInput, outcome schemas.SecurityOutcome, cause, effectRef string,
) {
	t.Helper()
	event, err := schemas.DecodeSecurityEvent(row.Payload, schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if event.Version != 1 || event.Outcome != outcome || event.Cause != cause {
		t.Fatalf("security event = %+v, want outcome %q cause %q", event, outcome, cause)
	}
	if effectRef == "" {
		if event.EffectRef.IsSet() {
			t.Fatalf("security event unexpectedly carries effect ref %q", event.EffectRef.Value)
		}
	} else if !event.EffectRef.IsSet() || string(event.EffectRef.Value) != effectRef {
		t.Fatalf("security effect ref = %+v, want %q", event.EffectRef, effectRef)
	}
	if row.ID == "" || row.TraceID != planRunIDValue || row.Actor != "system" ||
		row.Target != nil || !row.Timestamp.Equal(handoffClock()) ||
		row.ActionType != l1.JournalActionSecurityEvaluated {
		t.Fatalf("security row envelope = %+v", row)
	}
}

func assertParkedLogRecord(
	t *testing.T, f *planFixture, reason, escalationID string, kind leaf.EscalationKind,
) {
	t.Helper()
	records := f.records(daemon.RecordRunParked)
	if len(records) != 1 {
		t.Fatalf("run.parked records = %v", records)
	}
	record := records[0]
	if record["level"] != "WARN" || record["run_id"] != planRunIDValue ||
		record["escalation_id"] != escalationID || record["kind"] != string(kind) ||
		record["reason"] != reason {
		t.Fatalf("run.parked record = %v", record)
	}
}
