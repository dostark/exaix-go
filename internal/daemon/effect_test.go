package daemon_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"reflect"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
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
		Config:           f.config.Current,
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
			Config:           f.config.Current,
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

func readEffectIntentSlot(t *testing.T, f *planFixture, effectID string) schemas.EffectIntent {
	t.Helper()
	slot, err := l1.NewRunSlot(l1.RunSlotEffect, effectID)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := f.directory().ReadRunContent(t.Context(), slot)
	if err != nil {
		t.Fatalf("ReadRunContent(%s): %v", effectID, err)
	}
	intent, err := schemas.DecodeEffectIntent(raw, schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeEffectIntent: %v", err)
	}
	return intent
}

func preconditionMapOf(t *testing.T, intent schemas.EffectIntent) map[string]string {
	t.Helper()
	values := map[string]string{}
	for _, precondition := range intent.Preconditions {
		values[precondition.Name] = precondition.Value
	}
	return values
}

//nolint:gocognit,gocyclo // The test checks IDs, preconditions and binding refusals together.
func TestIssueEffectIntentBindsPreconditions(t *testing.T) {
	f := newExecutorFixture(t)
	f.prog.progress = l1.StepProgress{
		Committed: 1, Round: 1, Head: executorBaseSHA1, Tree: executorBaseTree,
		PendingStep: 1, PendingRound: 1,
	}
	format := f.opts.format
	base := emptyBase(format)
	candidate := candidateForAction(t, format, "hello")
	candidateTree, err := l0.TreeObjectOID(candidate)
	if err != nil {
		t.Fatal(err)
	}
	outcome := outcomeForEffectTest(t, f, base, candidate, nil, 1, f.opts.resolved)
	state, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("IssueEffectIntent: %v", err)
	}
	effectID, _ := l1.EffectID(planRunIDValue, 1, 1)
	operationID, _ := l1.OperationID(planRunIDValue, 1, 1)
	if state.Action != l0.EffectActionExecute || state.Receipt == nil ||
		state.Status != leaf.EffectStatusIntended || state.Parked ||
		state.Progress.Committed != 1 || state.Progress.Head != executorBaseSHA1 ||
		state.Progress.Tree != executorBaseTree || state.Progress.EffectIntent == nil ||
		state.Progress.EffectStatus != leaf.EffectStatusIntended {
		t.Fatalf("state = %+v", state)
	}
	if state.Receipt.EffectID != effectID || state.Receipt.OperationID != string(operationID) ||
		state.Receipt.IntentDigest != state.Digest || state.Receipt.RowID == "" ||
		state.Receipt.Sequence <= 0 || len(state.Receipt.HeadHash) != 64 {
		t.Fatalf("receipt = %+v", state.Receipt)
	}
	intent := readEffectIntentSlot(t, f.f, string(effectID))
	if intent.EffectID != effectID || intent.RunID != planRunIDValue ||
		intent.OperationID != operationID || intent.Kind != leaf.EffectKindRefUpdate ||
		intent.PinnedCommitDate.Value != "2026-03-04T05:06:07Z" {
		t.Fatalf("intent = %+v", intent)
	}
	treeDigest, _ := l0.GitTreeDigest(format, candidateTree)
	wantKey, _ := l0.DeriveIdempotencyKey(planRunIDValue, operationID, leaf.EffectKindRefUpdate, treeDigest)
	if intent.IdempotencyKey != wantKey {
		t.Fatalf("idempotency key = %q, want %q", intent.IdempotencyKey, wantKey)
	}
	values := preconditionMapOf(t, intent)
	want := map[string]string{
		"base_commit":        string(f.opts.resolved),
		"candidate_tree_oid": string(candidateTree),
		"expected_old_ref":   string(l0.ZeroGitOID(format)),
		"plan_digest":        string(f.grant.PlanDigest),
		"portal_generation":  "7",
		"repository_id":      string(f.grant.RepositoryID),
		"target_ref":         "refs/heads/factory/" + string(planRunIDValue),
	}
	if !reflect.DeepEqual(values, want) {
		t.Fatalf("preconditions = %v, want %v", values, want)
	}
	if rows := f.f.journal.eventsOf(schemas.FactoryEventEffectIntended); len(rows) != 1 {
		t.Fatalf("intended rows = %d, want 1", len(rows))
	}
	if len(f.f.journal.readNames()) == 0 {
		t.Fatal("binding readers were not consulted")
	}

	bindingCases := map[string]func(*executorFixture, *schemas.ApprovalGrant){
		"missing approval": func(f *executorFixture, _ *schemas.ApprovalGrant) {
			f.f.journal.removeRows(daemon.EventPlanApproved)
		},
		"approval request mismatch": func(f *executorFixture, _ *schemas.ApprovalGrant) {
			editApprovalRow(t, f.f, func(s *l1.PlanApprovalState) { s.RequestID = "other-request" })
		},
		"missing submission": func(f *executorFixture, _ *schemas.ApprovalGrant) {
			f.f.journal.removeRows(daemon.EventRequestPortalBound)
		},
		"submission request mismatch": func(f *executorFixture, _ *schemas.ApprovalGrant) {
			f.f.bindSubmission(map[string]any{"request_id": "other-request"})
		},
		"empty grant policy revision": func(_ *executorFixture, g *schemas.ApprovalGrant) {
			g.PolicyRevision = ""
		},
		"empty grant id": func(_ *executorFixture, g *schemas.ApprovalGrant) {
			g.GrantID = ""
		},
	}
	for name, mutate := range bindingCases {
		t.Run(name, func(t *testing.T) {
			bf := newExecutorFixture(t)
			grant := bf.grant
			mutate(bf, &grant)
			out := outcomeForEffectTest(
				t, bf, emptyBase(bf.opts.format), candidateForAction(t, bf.opts.format, "hello"),
				nil, 1, bf.opts.resolved,
			)
			state, issueErr := bf.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, grant, out)
			if issueErr != nil {
				t.Fatalf("IssueEffectIntent: %v", issueErr)
			}
			if !state.Parked || state.Reason != daemon.PlanReasonApprovalBindingMissing {
				t.Fatalf("state = %+v, want parked approval_binding_missing", state)
			}
			if lastParkRunState(bf.f) != leaf.RunStateParked {
				t.Fatalf("run state = %q, want parked", lastParkRunState(bf.f))
			}
			securityRows := bf.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(securityRows))
			}
			assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeApprovalRequired,
				"run parked for an approval", "")
			if len(bf.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 {
				t.Fatal("binding park wrote an intent row")
			}
		})
	}
}

//nolint:gocyclo // The test checks repair round execution and retry together.
func TestIssueEffectIntentSecondRoundExecutes(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	hexLen := hexLengthForFormat(format)
	firstCommit := l0.GitOID(strings.Repeat("7", hexLen))
	f.prog.progress = l1.StepProgress{
		Committed: 1, Round: 1, Head: string(firstCommit),
		Tree: strings.Repeat("8", hexLen), PendingStep: 1, PendingRound: 2,
	}
	base := emptyBase(format)
	candidate := candidateForAction(t, format, "second round")
	outcome := outcomeForEffectTest(t, f, base, candidate, nil, 2, firstCommit)
	candidateTree, err := l0.TreeObjectOID(candidate)
	if err != nil {
		t.Fatal(err)
	}
	commit2 := l0.GitOID(strings.Repeat("9", hexLen))
	f.broker.commitFn = completedCommitBroker(t, commit2, candidateTree)
	commitOutcome, err := f.exec.CommitAcceptedStep(
		t.Context(), planRunIDValue, 1, f.grant, outcome,
	)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if commitOutcome.Round != 2 || commitOutcome.Action != l0.EffectActionExecute ||
		commitOutcome.Commit != commit2 || commitOutcome.Parked {
		t.Fatalf("commit outcome = %+v", commitOutcome)
	}
	if len(f.broker.commitReqs) != 1 {
		t.Fatalf("broker commit calls = %d, want 1", len(f.broker.commitReqs))
	}
	req := f.broker.commitReqs[0]
	if req.ExpectedOldCommit != firstCommit || req.Base.Commit != firstCommit ||
		req.Intent.EffectID != mustEffectIDForTest(t, planRunIDValue, 1, 2) {
		t.Fatalf("commit request = %+v, want round 2 on round 1 commit", req)
	}
	values := preconditionMapOf(t, req.Intent)
	if values["base_commit"] != string(firstCommit) ||
		values["expected_old_ref"] != string(firstCommit) {
		t.Fatalf("round 2 preconditions = %v", values)
	}
	round1ID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
	if req.Intent.EffectID == round1ID {
		t.Fatal("round 2 reused the round 1 effect id")
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 {
		t.Fatal("first round 2 commit did not finish the effect")
	}
	retry, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("retry CommitAcceptedStep: %v", err)
	}
	if retry.Action != l0.EffectActionReturnRecorded || retry.EffectStatus != leaf.EffectStatusSucceeded ||
		retry.ObservedResult != string(commit2) || retry.Parked || len(f.broker.commitReqs) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 {
		t.Fatalf("retry outcome = %+v, commits=%d", retry, len(f.broker.commitReqs))
	}
}

//nolint:unparam // Test helper keeps explicit identity inputs.
func mustEffectIDForTest(t *testing.T, runID leaf.RunID, step, round int) leaf.EffectID {
	t.Helper()
	id, err := l1.EffectID(runID, step, round)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPinnedCommitDateFromApprovalTimestamp(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	state, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatal(err)
	}
	intent := readEffectIntentSlot(t, f.f, string(state.Intent.EffectID))
	if intent.PinnedCommitDate.Value != "2026-03-04T05:06:07Z" {
		t.Fatalf("pinned date = %q, want 2026-03-04T05:06:07Z", intent.PinnedCommitDate.Value)
	}
	slotCap, _ := l1.NewRunSlot(l1.RunSlotEffect, string(state.Intent.EffectID))
	firstBytes, err := f.f.directory().ReadRunContent(t.Context(), slotCap)
	if err != nil {
		t.Fatal(err)
	}
	// A second fixture with the same approval timestamp gives identical intent bytes.
	second := newExecutorFixture(t)
	outcome2 := outcomeForEffectTest(
		t, second, emptyBase(format), candidateForAction(t, format, "hello"),
		nil, 1, second.opts.resolved,
	)
	state2, err := second.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, second.grant, outcome2)
	if err != nil {
		t.Fatal(err)
	}
	slot2, _ := l1.NewRunSlot(l1.RunSlotEffect, string(state2.Intent.EffectID))
	secondBytes, err := second.f.directory().ReadRunContent(t.Context(), slot2)
	if err != nil {
		t.Fatal(err)
	}
	if string(firstBytes) != string(secondBytes) {
		t.Fatal("same approval timestamp produced different intent bytes")
	}

	invalid := newExecutorFixture(t)
	approval, found, err := approvalForTest(invalid.f)
	if err != nil || !found {
		t.Fatalf("approval lookup = %v, %t", err, found)
	}
	approval.ApprovedAt = "not-a-timestamp"
	cfg := invalid.cfg
	cfg.Approvals = &staticApprovalReader{state: approval, found: true}
	exec, err := daemon.NewStepExecutor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	invalidOutcome := outcomeForEffectTest(
		t, invalid, emptyBase(format), candidateForAction(t, format, "hello"),
		nil, 1, invalid.opts.resolved,
	)
	parked, err := exec.IssueEffectIntent(
		t.Context(), planRunIDValue, 1, invalid.grant, invalidOutcome,
	)
	if err != nil {
		t.Fatalf("IssueEffectIntent invalid timestamp: %v", err)
	}
	if !parked.Parked || parked.Reason != daemon.PlanReasonApprovalBindingMissing ||
		lastParkRunState(invalid.f) != leaf.RunStateParked {
		t.Fatalf("invalid timestamp outcome = %+v state=%q", parked, lastParkRunState(invalid.f))
	}
}

func approvalForTest(f *planFixture) (l1.PlanApprovalState, bool, error) {
	return f.journal.PlanApprovalByRun(context.Background(), planRunIDValue)
}

//nolint:gocognit,gocyclo // The test checks slot reuse, rollback and refusal together.
func TestEffectSlotReuseAndCleanupOnFailure(t *testing.T) {
	t.Run("equal slot bytes reused without rewrite", func(t *testing.T) {
		f := newExecutorFixture(t)
		format := f.opts.format
		candidate := candidateForAction(t, format, "hello")
		candidateTree, _ := l0.TreeObjectOID(candidate)
		intent := makeEffectIntent(
			t, planRunIDValue, 1, 1, f.grant, format, f.opts.resolved,
			candidateTree, l0.ZeroGitOID(format), "2026-03-04T05:06:07Z",
		)
		publishEffectSlotForTest(t, f.f, intent.effectID, intent.raw)
		f.f.store.resetOperations()
		outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
		state, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
		if err != nil {
			t.Fatalf("IssueEffectIntent: %v", err)
		}
		if state.Action != l0.EffectActionExecute {
			t.Fatalf("action = %q, want execute", state.Action)
		}
		for _, op := range f.f.store.operations() {
			if strings.HasPrefix(op, "write ") {
				t.Fatalf("reused slot was rewritten: %v", f.f.store.operations())
			}
		}
	})

	t.Run("failed transaction removes new slot and logs cleanup failure", func(t *testing.T) {
		f := newExecutorFixture(t)
		format := f.opts.format
		outcome := outcomeForEffectTest(
			t, f, emptyBase(format), candidateForAction(t, format, "hello"),
			nil, 1, f.opts.resolved,
		)
		f.f.journal.failAppend = string(schemas.FactoryEventEffectIntended)
		if _, err := f.exec.IssueEffectIntent(
			t.Context(), planRunIDValue, 1, f.grant, outcome,
		); err == nil {
			t.Fatal("failed intent transaction succeeded")
		}
		effectID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
		slot, _ := l1.NewRunSlot(l1.RunSlotEffect, string(effectID))
		if _, err := f.f.directory().ReadRunContent(t.Context(), slot); err == nil {
			t.Fatal("failed transaction left the new effect slot behind")
		}

		f2 := newExecutorFixture(t)
		outcome2 := outcomeForEffectTest(
			t, f2, emptyBase(format), candidateForAction(t, format, "hello"),
			nil, 1, f2.opts.resolved,
		)
		f2.f.journal.failAppend = string(schemas.FactoryEventEffectIntended)
		f2.f.store.failRemove = func(string) error { return kindedError{kind: "store_failed"} }
		if _, err := f2.exec.IssueEffectIntent(
			t.Context(), planRunIDValue, 1, f2.grant, outcome2,
		); err == nil {
			t.Fatal("failed cleanup transaction succeeded")
		}
		logs := f2.f.records(daemon.RecordExecutionEffectSlotCleanupFailed)
		if len(logs) != 1 || logs[0]["run_id"] != planRunIDValue ||
			logs[0]["item"] != string(effectID) || logs[0]["reason"] == "" {
			t.Fatalf("cleanup failure logs = %+v", logs)
		}
		if _, err := f2.f.directory().ReadRunContent(t.Context(), slot); err != nil {
			t.Fatalf("slot removed despite failed cleanup: %v", err)
		}
	})

	t.Run("different slot bytes refuse", func(t *testing.T) {
		f := newExecutorFixture(t)
		format := f.opts.format
		effectID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
		publishEffectSlotForTest(t, f.f, effectID, []byte("different"))
		outcome := outcomeForEffectTest(
			t, f, emptyBase(format), candidateForAction(t, format, "hello"),
			nil, 1, f.opts.resolved,
		)
		_, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
		if err == nil || err.Error() != "effect_preconditions_mismatch" {
			t.Fatalf("IssueEffectIntent error = %v, want effect_preconditions_mismatch", err)
		}
		if len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 {
			t.Fatal("slot mismatch wrote an intent row")
		}
	})
}

//nolint:gocognit // The test checks orphan cleanup and failure parking together.
func TestOrphanEffectSlotRemovedBeforeRetry(t *testing.T) {
	t.Run("event-less slot removed and slots with events kept", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		// Remove the intent event so the slot is an orphan, then seed a second slot with events.
		popLastFactoryEvent(t, state.fixture.f)
		keptID := mustEffectIDForTest(t, planRunIDValue, 1, 2)
		keptIntent := makeEffectIntent(
			t, planRunIDValue, 1, 2, state.fixture.grant, l0.GitObjectFormatSHA1,
			state.fixture.opts.resolved, state.candidateTree, l0.ZeroGitOID(l0.GitObjectFormatSHA1),
			"2026-03-04T05:06:07Z",
		)
		publishEffectSlotForTest(t, state.fixture.f, keptID, keptIntent.raw)
		appendFactoryEventForTest(t, state.fixture.f, schemas.FactoryEvent{
			Version: 1, Type: schemas.FactoryEventEffectIntended,
			RecordID: string(keptID), ContentDigest: keptIntent.digest,
		})
		state.fixture.prog.progress.EffectStatus = leaf.EffectStatusFailed
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusFailed {
			t.Fatalf("outcome = %+v, want failed recorded", outcome)
		}
		orphanSlot, _ := l1.NewRunSlot(l1.RunSlotEffect, string(state.intent.effectID))
		if _, err := state.fixture.f.directory().ReadRunContent(t.Context(), orphanSlot); err == nil {
			t.Fatal("orphan slot was not removed")
		}
		keptSlot, _ := l1.NewRunSlot(l1.RunSlotEffect, string(keptID))
		if _, err := state.fixture.f.directory().ReadRunContent(t.Context(), keptSlot); err != nil {
			t.Fatalf("event slot was removed: %v", err)
		}
	})

	t.Run("removal failure parks effect reconciliation", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		popLastFactoryEvent(t, state.fixture.f)
		state.fixture.f.store.failRemove = func(string) error { return kindedError{kind: "store_failed"} }
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
			t.Fatalf("outcome = %+v", outcome)
		}
		logs := state.fixture.f.records(daemon.RecordExecutionEffectSlotCleanupFailed)
		if len(logs) != 1 || logs[0]["reason"] != "remove_failed" {
			t.Fatalf("cleanup failure logs = %+v", logs)
		}
		securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 1 {
			t.Fatalf("security rows = %d, want 1", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
	})
}

//nolint:gocyclo // The test checks recorded retry and dispatch counts together.
func TestEffectIntentRetryReturnsRecordedWithoutSecondDispatch(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	candidateTree, _ := l0.TreeObjectOID(candidate)
	commit := l0.GitOID(strings.Repeat("d", hexLengthForFormat(format)))
	f.broker.commitFn = completedCommitBroker(t, commit, candidateTree)
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	first, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if first.Action != l0.EffectActionExecute || first.Commit != commit || len(f.broker.commitReqs) != 1 {
		t.Fatalf("first outcome = %+v commits=%d", first, len(f.broker.commitReqs))
	}
	second, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("retry CommitAcceptedStep: %v", err)
	}
	if second.Action != l0.EffectActionReturnRecorded || second.Commit != "" ||
		second.EffectStatus != leaf.EffectStatusSucceeded || second.ObservedResult != string(commit) ||
		second.Parked || len(f.broker.commitReqs) != 1 {
		t.Fatalf("second outcome = %+v commits=%d", second, len(f.broker.commitReqs))
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 ||
		len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 {
		t.Fatal("retry appended duplicate effect or commit rows")
	}
	if second.Progress.Committed != 0 && second.Progress.Committed != 1 {
		t.Fatalf("retry progress = %+v", second.Progress)
	}
}

func TestCommitAcceptedStepHoldsEffectLease(t *testing.T) {
	f := newExecutorFixture(t)
	inside := false
	lease := &trackingEffectLease{inside: &inside}
	f.cfg.Lease = lease
	exec, err := daemon.NewStepExecutor(f.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	candidateTree, _ := l0.TreeObjectOID(candidate)
	commit := l0.GitOID(strings.Repeat("e", hexLengthForFormat(format)))
	f.broker.commitFn = func(_ context.Context, _ broker.CommitRequest) (broker.CommitResult, error) {
		if !inside {
			t.Error("Broker.CommitStep ran outside the effect lease")
		}
		return broker.CommitResult{Commit: commit, TreeOID: candidateTree}, nil
	}
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	if _, err := exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome); err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if lease.calls != 1 || len(f.broker.commitReqs) != 1 {
		t.Fatalf("lease calls=%d broker calls=%d", lease.calls, len(f.broker.commitReqs))
	}
	cfg := f.cfg
	cfg.Lease = nil
	if _, err := daemon.NewStepExecutor(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("NewStepExecutor nil lease error = %v, want ErrInvalidStartup", err)
	}
	cfg = f.cfg
	cfg.Submissions = nil
	if _, err := daemon.NewStepExecutor(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("NewStepExecutor nil submissions error = %v, want ErrInvalidStartup", err)
	}
	cfg = f.cfg
	cfg.Portals = nil
	if _, err := daemon.NewStepExecutor(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("NewStepExecutor nil portals error = %v, want ErrInvalidStartup", err)
	}
	cfg = f.cfg
	cfg.Parks = nil
	if _, err := daemon.NewStepExecutor(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
		t.Fatalf("NewStepExecutor nil parks error = %v, want ErrInvalidStartup", err)
	}
}

func TestEffectSlotTamperRefused(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	effectID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
	otherIntent := makeEffectIntent(t, planRunIDValue, 1, 2, f.grant, format,
		f.opts.resolved, testHexOID(format, 'a'), l0.ZeroGitOID(format), "2026-03-04T05:06:07Z")
	publishEffectSlotForTest(t, f.f, effectID, otherIntent.raw)
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidateForAction(t, format, "hello"),
		nil, 1, f.opts.resolved)
	if _, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome); err == nil ||
		err.Error() != "effect_preconditions_mismatch" {
		t.Fatalf("tampered slot error = %v, want effect_preconditions_mismatch", err)
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 0 {
		t.Fatal("tampered slot wrote an intent row")
	}
}

func TestEffectPreconditionsMismatchRefused(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		return broker.CommitResult{}, broker.ErrEffectPreconditionsMismatch
	}
	result, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if !result.Parked || result.Reason != "effect_failed" ||
		result.ObservedResult != "effect_preconditions_mismatch" {
		t.Fatalf("outcome = %+v", result)
	}
	finished := f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
	if len(finished) != 1 || finished[0].EffectStatus.Value != leaf.EffectStatusFailed ||
		finished[0].ObservedResult.Value != "effect_preconditions_mismatch" {
		t.Fatalf("finished events = %+v", finished)
	}
	if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 ||
		len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
		t.Fatal("precondition failure wrote commit or security rows")
	}
}

func TestEffectIntentJournalCommitAndReplay(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	candidateTree, _ := l0.TreeObjectOID(candidate)
	commit := l0.GitOID(strings.Repeat("a", hexLengthForFormat(format)))
	f.broker.commitFn = completedCommitBroker(t, commit, candidateTree)
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	result, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	effectID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
	folded, err := l0.FoldEffectState(effectID, f.f.journal.events)
	if err != nil || folded.Status != leaf.EffectStatusSucceeded ||
		folded.ObservedResult != string(commit) {
		t.Fatalf("folded = %+v, %v", folded, err)
	}
	rowsBefore := len(f.f.journal.rows)
	eventsBefore := len(f.f.journal.events)
	replay, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("replay CommitAcceptedStep: %v", err)
	}
	if replay.Action != l0.EffectActionReturnRecorded ||
		len(f.f.journal.rows) != rowsBefore || len(f.f.journal.events) != eventsBefore {
		t.Fatalf("replay = %+v rows=%d->%d events=%d->%d", replay,
			rowsBefore, len(f.f.journal.rows), eventsBefore, len(f.f.journal.events))
	}
	folded, err = l0.FoldEffectState(effectID, f.f.journal.events)
	if err != nil || folded.Status != leaf.EffectStatusSucceeded {
		t.Fatalf("replay folded = %+v, %v", folded, err)
	}
	if result.EffectStatus != leaf.EffectStatusSucceeded {
		t.Fatalf("result status = %q", result.EffectStatus)
	}
}

func countEffectEvents(f *planFixture) int {
	total := 0
	for _, event := range f.journal.events {
		if strings.HasPrefix(string(event.Type), "factory.effect.") {
			total++
		}
	}
	return total
}

func setReconcileRef(
	f *executorFixture, commit l0.GitOID, found bool, tree l0.GitOID, readErr error,
) {
	f.broker.readRefFn = func(context.Context, broker.PortalRef, string) (l0.GitOID, bool, error) {
		if readErr != nil {
			return "", false, readErr
		}
		return commit, found, nil
	}
	f.broker.treeOIDFn = func(context.Context, broker.PortalRef, l0.GitOID) (l0.GitOID, error) {
		return tree, nil
	}
}

//nolint:gocognit,gocyclo // The test checks every binding and precondition refusal together.
func TestReconcilePendingEffectUpdatesProgress(t *testing.T) {
	bindingCases := map[string]func(*reconcileTestState){
		"missing approval": func(s *reconcileTestState) {
			s.fixture.f.journal.removeRows(daemon.EventPlanApproved)
		},
		"approval request mismatch": func(s *reconcileTestState) {
			editApprovalRow(t, s.fixture.f, func(p *l1.PlanApprovalState) {
				p.RequestID = "other-request"
			})
		},
		"submission request mismatch": func(s *reconcileTestState) {
			s.fixture.f.bindSubmission(map[string]any{"request_id": "other-request"})
		},
		"missing submission": func(s *reconcileTestState) {
			s.fixture.f.journal.removeRows(daemon.EventRequestPortalBound)
		},
		"missing grant": func(s *reconcileTestState) {
			s.fixture.f.dropSlot(l1.RunSlotGrant, s.fixture.f.grantSlots()[0])
		},
		"malformed grant": func(s *reconcileTestState) {
			s.fixture.f.replaceSlot(l1.RunSlotGrant, s.fixture.f.grantSlots()[0], []byte("{"))
		},
	}
	for name, mutate := range bindingCases {
		t.Run(name, func(t *testing.T) {
			state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
			mutate(state)
			outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
			if err != nil {
				t.Fatalf("ReconcilePendingEffect: %v", err)
			}
			if !outcome.Parked || outcome.Reason != daemon.PlanReasonApprovalBindingMissing {
				t.Fatalf("outcome = %+v", outcome)
			}
			if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
				t.Fatalf("run state = %q", lastParkRunState(state.fixture.f))
			}
			securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(securityRows))
			}
			assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeApprovalRequired,
				"run parked for an approval", "")
			if len(state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 ||
				len(state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectReconciled)) != 0 ||
				len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
				t.Fatal("binding park wrote effect or commit rows")
			}
		})
	}

	t.Run("malformed preconditions park effect reconciliation", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		state.fixture.prog.progress.EffectIntent.Preconditions = nil
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
			t.Fatalf("outcome = %+v", outcome)
		}
		securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 1 {
			t.Fatalf("security rows = %d, want 1", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
		if len(state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 ||
			len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
			t.Fatal("malformed effect park wrote effect or commit rows")
		}
	})

	t.Run("reads run slot then approval grant and submission", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		setReconcileRef(state.fixture, "", false, "", errors.New("ref read down"))
		state.fixture.f.store.resetOperations()
		state.fixture.f.journal.resetReads()
		if _, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue); err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		ops := state.fixture.f.store.operations()
		runIndex, grantIndex := -1, -1
		for index, op := range ops {
			if strings.Contains(op, "slots/run/definition") && runIndex < 0 {
				runIndex = index
			}
			if strings.Contains(op, "slots/grant") && grantIndex < 0 {
				grantIndex = index
			}
		}
		if runIndex < 0 || grantIndex < 0 || runIndex > grantIndex {
			t.Fatalf("store operations = %v, want run definition before grant", ops)
		}
		reads := state.fixture.f.journal.readNames()
		approvalIndex, submissionIndex := -1, -1
		for index, name := range reads {
			if name == "approval_by_run" && approvalIndex < 0 {
				approvalIndex = index
			}
			if name == "submission" && submissionIndex < 0 {
				submissionIndex = index
			}
		}
		if approvalIndex < 0 || submissionIndex < 0 || approvalIndex > submissionIndex {
			t.Fatalf("journal reads = %v, want approval before submission", reads)
		}
	})
}

//nolint:gocognit,gocyclo // The test checks success, failure and unknown reconciliation together.
func TestPendingIntentReconcilesAtStartup(t *testing.T) {
	t.Run("candidate tree match records success and commit row", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		commit := l0.GitOID(strings.Repeat("5", 40))
		setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
			t.Fatalf("outcome = %+v", outcome)
		}
		finished := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
		if len(finished) != 1 || finished[0].EffectStatus.Value != leaf.EffectStatusSucceeded ||
			finished[0].ObservedResult.Value != string(commit) {
			t.Fatalf("finished = %+v", finished)
		}
		commitRows := state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)
		if len(commitRows) != 1 {
			t.Fatalf("commit rows = %d, want 1", len(commitRows))
		}
		payload := decodeRowPayload(t, commitRows[0])
		if payload["run_id"] != planRunIDValue || payload["step"] != float64(1) ||
			payload["round"] != float64(1) || payload["commit"] != string(commit) ||
			payload["tree"] != string(state.candidateTree) {
			t.Fatalf("commit payload = %v", payload)
		}
		if len(state.fixture.broker.commitReqs) != 0 {
			t.Fatal("reconciliation dispatched the broker")
		}
	})

	t.Run("unchanged expected old ref records failure", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		setReconcileRef(state.fixture, "", false, "", nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusFailed || !outcome.Parked ||
			outcome.Reason != "effect_failed" {
			t.Fatalf("outcome = %+v", outcome)
		}
		finished := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
		if len(finished) != 1 || finished[0].EffectStatus.Value != leaf.EffectStatusFailed ||
			finished[0].ObservedResult.Value != string(l0.ZeroGitOID(l0.GitObjectFormatSHA1)) {
			t.Fatalf("finished = %+v", finished)
		}
		if len(state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("nil caller effect failure wrote a security row")
		}
		if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(state.fixture.f))
		}
	})

	t.Run("read failure records outcome unknown and parks", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		setReconcileRef(state.fixture, "", false, "", errors.New("git read failed"))
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusOutcomeUnknown || !outcome.Parked ||
			outcome.Reason != "effect_reconciliation_required" {
			t.Fatalf("outcome = %+v", outcome)
		}
		unknown := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectOutcomeUnknown)
		if len(unknown) != 1 {
			t.Fatalf("outcome_unknown events = %d, want 1", len(unknown))
		}
		securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 2 {
			t.Fatalf("security rows = %d, want 2", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"effect outcome is unknown", string(state.intent.effectID))
		assertSecurityRow(t, securityRows[1], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
	})
}

//nolint:gocognit,gocyclo // The test checks repair success, failure and no redispatch together.
func TestRepairRoundIntentCrashReconcilesOnRestart(t *testing.T) {
	hexLen := 40
	previous := l0.GitOID(strings.Repeat("2", hexLen))
	t.Run("round 2 tree match commits once", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 2)
		commit2 := l0.GitOID(strings.Repeat("6", hexLen))
		setReconcileRef(state.fixture, commit2, true, state.candidateTree, nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
			t.Fatalf("outcome = %+v", outcome)
		}
		finished := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
		if len(finished) != 1 || finished[0].RecordID != string(state.intent.effectID) ||
			finished[0].EffectStatus.Value != leaf.EffectStatusSucceeded ||
			finished[0].ObservedResult.Value != string(commit2) {
			t.Fatalf("finished = %+v", finished)
		}
		commitRows := state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)
		if len(commitRows) != 1 {
			t.Fatalf("commit rows = %d, want 1", len(commitRows))
		}
		payload := decodeRowPayload(t, commitRows[0])
		if payload["round"] != float64(2) || payload["commit"] != string(commit2) ||
			payload["tree"] != string(state.candidateTree) {
			t.Fatalf("commit payload = %v", payload)
		}
		if len(state.fixture.broker.commitReqs) != 0 {
			t.Fatal("reconciliation dispatched the broker")
		}
	})

	t.Run("round 2 unchanged old ref parks failed", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 2)
		setReconcileRef(state.fixture, previous, true, testHexOID(l0.GitObjectFormatSHA1, '3'), nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusFailed || !outcome.Parked {
			t.Fatalf("outcome = %+v", outcome)
		}
		finished := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
		if len(finished) != 1 || finished[0].RecordID != string(state.intent.effectID) ||
			finished[0].ObservedResult.Value != string(previous) {
			t.Fatalf("finished = %+v", finished)
		}
		if len(state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
			t.Fatal("nil caller repair failure wrote a security row")
		}
		if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q", lastParkRunState(state.fixture.f))
		}
	})
}

// equalTreeRounds are the rounds whose candidate tree can equal the tree of the expected old commit.
func equalTreeRounds() map[string][2]int {
	return map[string][2]int{"next step": {2, 1}, "repair round": {1, 2}}
}

func pendingEffectStatuses() []leaf.EffectStatus {
	return []leaf.EffectStatus{leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown}
}

// newEqualTreeState makes the candidate tree equal to the tree of the expected old commit.
func newEqualTreeState(t *testing.T, status leaf.EffectStatus, step, round int) *reconcileTestState {
	t.Helper()
	state := newReconcileStepState(t, status, step, round)
	state.fixture.prog.progress.Tree = string(state.candidateTree)
	return state
}

func settledEffectEvents(state *reconcileTestState) []schemas.FactoryEvent {
	journal := state.fixture.f.journal
	return append(journal.eventsOf(schemas.FactoryEventEffectFinished),
		journal.eventsOf(schemas.FactoryEventEffectReconciled)...)
}

//nolint:gocognit // The test checks each round and pending status with exact rows.
func TestReconcileUnmovedRefWithEqualTreeFails(t *testing.T) {
	for name, round := range equalTreeRounds() {
		for _, status := range pendingEffectStatuses() {
			t.Run(name+" "+string(status), func(t *testing.T) {
				state := newEqualTreeState(t, status, round[0], round[1])
				setReconcileRef(state.fixture, state.previous, true, state.candidateTree, nil)
				outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
				if err != nil {
					t.Fatalf("ReconcilePendingEffect: %v", err)
				}
				if outcome.Status != leaf.EffectStatusFailed || !outcome.Parked ||
					outcome.Reason != "effect_failed" {
					t.Fatalf("outcome = %+v, want a failed effect and its park", outcome)
				}
				settled := settledEffectEvents(state)
				if len(settled) != 1 || settled[0].EffectStatus.Value != leaf.EffectStatusFailed ||
					settled[0].ObservedResult.Value != string(state.previous) {
					t.Fatalf("settled events = %+v, want one failure", settled)
				}
				if rows := state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated); len(rows) != 0 {
					t.Fatalf("commit rows = %d, want none", len(rows))
				}
				if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
					t.Fatalf("run state = %q, want parked", lastParkRunState(state.fixture.f))
				}
			})
		}
	}
}

//nolint:gocognit // The test checks each round and pending status with exact rows.
func TestReconcileMovedRefWithEqualTreeSucceeds(t *testing.T) {
	commit := testHexOID(l0.GitObjectFormatSHA1, '6')
	for name, round := range equalTreeRounds() {
		for _, status := range pendingEffectStatuses() {
			t.Run(name+" "+string(status), func(t *testing.T) {
				state := newEqualTreeState(t, status, round[0], round[1])
				setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
				outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
				if err != nil {
					t.Fatalf("ReconcilePendingEffect: %v", err)
				}
				if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
					t.Fatalf("outcome = %+v, want success", outcome)
				}
				settled := settledEffectEvents(state)
				if len(settled) != 1 || settled[0].EffectStatus.Value != leaf.EffectStatusSucceeded ||
					settled[0].ObservedResult.Value != string(commit) {
					t.Fatalf("settled events = %+v, want one success", settled)
				}
				assertOneCommitRow(t, state, round, commit)
			})
		}
	}
}

func assertOneCommitRow(t *testing.T, state *reconcileTestState, round [2]int, commit l0.GitOID) {
	t.Helper()
	rows := state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)
	if len(rows) != 1 {
		t.Fatalf("commit rows = %d, want 1", len(rows))
	}
	payload := decodeRowPayload(t, rows[0])
	if payload["commit"] != string(commit) || payload["tree"] != string(state.candidateTree) ||
		payload["step"] != float64(round[0]) || payload["round"] != float64(round[1]) {
		t.Fatalf("commit payload = %v, want commit %s for step and round %v", payload, commit, round)
	}
}

func TestReconcileOutcomeUnknownSucceeded(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusOutcomeUnknown, 1)
	commit := l0.GitOID(strings.Repeat("4", 40))
	setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
	outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("ReconcilePendingEffect: %v", err)
	}
	if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
		t.Fatalf("outcome = %+v", outcome)
	}
	reconciled := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectReconciled)
	if len(reconciled) != 1 || reconciled[0].EffectStatus.Value != leaf.EffectStatusSucceeded ||
		reconciled[0].ObservedResult.Value != string(commit) {
		t.Fatalf("reconciled = %+v", reconciled)
	}
	rows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(rows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(rows))
	}
	assertSecurityRow(t, rows[0], schemas.SecurityOutcomeApproved,
		"reconciliation receipt settled the effect", string(state.intent.effectID))
	if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 {
		t.Fatal("reconciled success did not append one commit row")
	}
	folded, foldErr := l0.FoldEffectState(state.intent.effectID, state.fixture.f.journal.events)
	if foldErr != nil || folded.Status != leaf.EffectStatusSucceeded {
		t.Fatalf("folded = %+v, %v", folded, foldErr)
	}
}

func TestReconcileOutcomeUnknownFailed(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusOutcomeUnknown, 2)
	setReconcileRef(state.fixture, state.previous, true, testHexOID(l0.GitObjectFormatSHA1, '3'), nil)
	outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("ReconcilePendingEffect: %v", err)
	}
	if outcome.Status != leaf.EffectStatusFailed || !outcome.Parked ||
		outcome.Reason != "effect_failed" {
		t.Fatalf("outcome = %+v", outcome)
	}
	reconciled := state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectReconciled)
	if len(reconciled) != 1 || reconciled[0].EffectStatus.Value != leaf.EffectStatusFailed ||
		reconciled[0].ObservedResult.Value != string(state.previous) {
		t.Fatalf("reconciled = %+v", reconciled)
	}
	rows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(rows) != 1 {
		t.Fatalf("security rows = %d, want 1 denied caller row", len(rows))
	}
	assertSecurityRow(t, rows[0], schemas.SecurityOutcomeDenied,
		"reconciliation receipt settled the effect", string(state.intent.effectID))
	if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
		t.Fatalf("run state = %q, want parked", lastParkRunState(state.fixture.f))
	}
	if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
		t.Fatal("reconciled failure wrote a commit row")
	}
}

func TestReconcileUnknownUnsettledStaysParked(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusOutcomeUnknown, 1)
	setReconcileRef(state.fixture, testHexOID(l0.GitObjectFormatSHA1, '9'), true,
		testHexOID(l0.GitObjectFormatSHA1, '8'), nil)
	effectEventsBefore := countEffectEvents(state.fixture.f)
	outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("ReconcilePendingEffect: %v", err)
	}
	if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
		t.Fatalf("outcome = %+v", outcome)
	}
	if countEffectEvents(state.fixture.f) != effectEventsBefore {
		t.Fatalf("unsettled reconciliation appended effect events: %d -> %d",
			effectEventsBefore, countEffectEvents(state.fixture.f))
	}
	rows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(rows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(rows))
	}
	assertSecurityRow(t, rows[0], schemas.SecurityOutcomeUnknown,
		"run parked for an unknown effect outcome", "")
	rowCount := len(state.fixture.f.journal.rows)
	eventCount := len(state.fixture.f.journal.events)
	second, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("repeated ReconcilePendingEffect: %v", err)
	}
	if !second.Parked || len(state.fixture.f.journal.rows) != rowCount ||
		len(state.fixture.f.journal.events) != eventCount {
		t.Fatalf("repeated reconcile appended rows: second=%+v rows=%d->%d events=%d->%d",
			second, rowCount, len(state.fixture.f.journal.rows), eventCount,
			len(state.fixture.f.journal.events))
	}
}

func TestCrashAfterCommitBeforeOutcomeReconcilesSuccess(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
	commit := l0.GitOID(strings.Repeat("7", 40))
	setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
	if _, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue); err != nil {
		t.Fatalf("first reconcile: %v", err)
	}
	rowCount := len(state.fixture.f.journal.rows)
	eventCount := len(state.fixture.f.journal.events)
	state.fixture.prog.progress.EffectStatus = leaf.EffectStatusSucceeded
	state.fixture.prog.progress.Committed = 1
	state.fixture.prog.progress.Round = 1
	state.fixture.prog.progress.Head = string(commit)
	state.fixture.prog.progress.Tree = string(state.candidateTree)
	outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("second reconcile: %v", err)
	}
	if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked ||
		len(state.fixture.f.journal.rows) != rowCount ||
		len(state.fixture.f.journal.events) != eventCount ||
		len(state.fixture.broker.commitReqs) != 0 {
		t.Fatalf("outcome=%+v rows=%d->%d events=%d->%d commits=%d",
			outcome, rowCount, len(state.fixture.f.journal.rows), eventCount,
			len(state.fixture.f.journal.events), len(state.fixture.broker.commitReqs))
	}
}

//nolint:gocognit,gocyclo // The test checks outcome unknown rows and park together.
func TestOutcomeUnknownParksAndStops(t *testing.T) {
	t.Run("unknown outcome rows and park", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		setReconcileRef(state.fixture, "", false, "", errors.New("git read failed"))
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
			t.Fatalf("outcome = %+v", outcome)
		}
		securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 2 {
			t.Fatalf("security rows = %d, want 2", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"effect outcome is unknown", string(state.intent.effectID))
		assertSecurityRow(t, securityRows[1], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
		if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
			t.Fatalf("run state = %q, want parked", lastParkRunState(state.fixture.f))
		}
	})

	t.Run("IssueEffectIntent park reconciliation branch", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
		outcome := outcomeForEffectTest(
			t, state.fixture, emptyBase(l0.GitObjectFormatSHA1), state.candidate, nil, 1,
			state.fixture.opts.resolved,
		)
		rowsBefore := len(state.fixture.f.journal.rows)
		eventsBefore := len(state.fixture.f.journal.events)
		issue, err := state.fixture.exec.IssueEffectIntent(
			t.Context(), planRunIDValue, 1, state.fixture.grant, outcome,
		)
		if err != nil {
			t.Fatalf("IssueEffectIntent: %v", err)
		}
		if issue.Action != l0.EffectActionParkReconciliation || issue.Receipt != nil ||
			!issue.Parked || issue.Reason != "effect_reconciliation_required" ||
			issue.Security == nil || issue.Security.Outcome != schemas.SecurityOutcomeUnknown ||
			issue.Security.Cause != "effect outcome is unknown and needs reconciliation" ||
			!issue.Security.EffectRef.IsSet() ||
			issue.Security.EffectRef.Value != state.intent.effectID {
			t.Fatalf("park reconciliation state = %+v", issue)
		}
		if len(state.fixture.f.journal.rows) != rowsBefore ||
			len(state.fixture.f.journal.events) != eventsBefore {
			t.Fatal("park reconciliation intent appended rows")
		}
		if issue.Progress.Committed != 0 || issue.Progress.Head != "" {
			t.Fatalf("progress not preserved: %+v", issue.Progress)
		}
	})
}

func TestMovedRefFailsEffect(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		return broker.CommitResult{}, broker.ErrEffectPreconditionsMismatch
	}
	result, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if !result.Parked || result.Reason != "effect_failed" ||
		result.ObservedResult != "effect_preconditions_mismatch" {
		t.Fatalf("result = %+v", result)
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 4 ||
		len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
		t.Fatalf("journal intents=%d finished=%d states=%d commits=%d",
			len(f.f.journal.eventsOf(schemas.FactoryEventEffectIntended)),
			len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)),
			len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)),
			len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)))
	}
}

//nolint:gocyclo // The test checks dispatch, park and restart idempotence together.
func TestParkReconciliationParksOnce(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
	f := state.fixture
	outcome := outcomeForEffectTest(
		t, f, emptyBase(f.opts.format), state.candidate, nil, 1, f.opts.resolved,
	)
	// Dispatch decision before the park transaction writes neither park nor security rows.
	rowsBefore := len(f.f.journal.rows)
	eventsBefore := len(f.f.journal.events)
	issue, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil || !issue.Parked || issue.Action != l0.EffectActionParkReconciliation {
		t.Fatalf("IssueEffectIntent = %+v, %v", issue, err)
	}
	if len(f.f.journal.rows) != rowsBefore || len(f.f.journal.events) != eventsBefore {
		t.Fatal("dispatch decision wrote rows before the park transaction")
	}
	first, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if !first.Parked || first.Reason != "effect_reconciliation_required" ||
		len(f.broker.commitReqs) != 0 {
		t.Fatalf("outcome = %+v commits=%d", first, len(f.broker.commitReqs))
	}
	securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(securityRows) != 1 {
		t.Fatalf("security rows = %d, want 1 caller row", len(securityRows))
	}
	assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
		"effect outcome is unknown and needs reconciliation", string(state.intent.effectID))
	if lastParkRunState(f.f) != leaf.RunStateParked {
		t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
	}
	rowCount := len(f.f.journal.rows)
	eventCount := len(f.f.journal.events)
	second, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("repeated CommitAcceptedStep: %v", err)
	}
	if !second.Parked || len(f.f.journal.rows) != rowCount ||
		len(f.f.journal.events) != eventCount {
		t.Fatalf("restart after park appended rows: %+v", second)
	}
}

func TestFailedEffectParksRun(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		return broker.CommitResult{}, errors.New("broker unavailable")
	}
	result, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil {
		t.Fatalf("CommitAcceptedStep: %v", err)
	}
	if !result.Parked || result.Reason != "effect_failed" ||
		result.ObservedResult != "commit_failed" {
		t.Fatalf("result = %+v", result)
	}
	finished := f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)
	if len(finished) != 1 || finished[0].EffectStatus.Value != leaf.EffectStatusFailed ||
		finished[0].ObservedResult.Value != "commit_failed" {
		t.Fatalf("finished = %+v", finished)
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 4 ||
		lastParkRunState(f.f) != leaf.RunStateParked {
		t.Fatalf("run state = %q, events = %d", lastParkRunState(f.f),
			len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)))
	}
	if len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 ||
		len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 ||
		len(f.broker.commitReqs) != 1 {
		t.Fatalf("security=%d commits=%d broker=%d",
			len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)),
			len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)), len(f.broker.commitReqs))
	}
	escalation := stateEscalation(t, f.f, "effect_failed")
	if escalated, err := schemas.DecodeEscalation(escalation, schemas.DefaultLimits()); err != nil ||
		escalated.Kind != leaf.EscalationKindBlocked {
		t.Fatalf("escalation = %+v, %v", escalated, err)
	}
}

func stateEscalation(t *testing.T, f *planFixture, reason string) []byte {
	t.Helper()
	return mustEscalation(t, f, reason)
}

func TestFailedEffectOutcomeAndParkAtomic(t *testing.T) {
	f := newExecutorFixture(t)
	format := f.opts.format
	candidate := candidateForAction(t, format, "hello")
	outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, nil, 1, f.opts.resolved)
	f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
		return broker.CommitResult{}, errors.New("broker unavailable")
	}
	f.f.journal.failAppend = string(schemas.FactoryEventRunStateChanged)
	if _, err := f.exec.CommitAcceptedStep(
		t.Context(), planRunIDValue, 1, f.grant, outcome,
	); err == nil {
		t.Fatal("failed park transaction succeeded")
	}
	if lastParkRunState(f.f) == leaf.RunStateParked {
		t.Fatal("run state parked despite failed transaction")
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 ||
		len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 ||
		len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
		t.Fatal("failed transaction left terminal effect, security or commit rows")
	}
	effectID := mustEffectIDForTest(t, planRunIDValue, 1, 1)
	folded, err := l0.FoldEffectState(effectID, f.f.journal.events)
	if err != nil || folded.Status != leaf.EffectStatusIntended {
		t.Fatalf("effect after rollback = %+v, %v", folded, err)
	}
	f.f.journal.failAppend = ""

	intent := readEffectIntentSlot(t, f.f, string(effectID))
	f.prog.progress = l1.StepProgress{
		PendingStep: 1, PendingRound: 1, EffectIntent: &intent,
		EffectStatus: leaf.EffectStatusIntended,
	}
	setReconcileRef(f, "", false, "", nil)
	result, err := f.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("ReconcilePendingEffect retry: %v", err)
	}
	if result.Status != leaf.EffectStatusFailed || !result.Parked {
		t.Fatalf("retry result = %+v", result)
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 1 ||
		len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)) != 4 ||
		len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
		t.Fatalf("retry rows finished=%d states=%d security=%d",
			len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)),
			len(f.f.journal.eventsOf(schemas.FactoryEventRunStateChanged)),
			len(f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)))
	}
	if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
		t.Fatal("failed retry wrote a commit row")
	}
}

func mustTreeOID(t *testing.T, manifest l0.TreeManifest) l0.GitOID {
	t.Helper()
	oid, err := l0.TreeObjectOID(manifest)
	if err != nil {
		t.Fatal(err)
	}
	return oid
}

//nolint:gocognit,gocyclo // The test checks missing commit row and mismatch parking together.
func TestSucceededEffectWithoutCommitRowReconciles(t *testing.T) {
	t.Run("matching ref appends missing commit row once", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusSucceeded, 1)
		commit := l0.GitOID(strings.Repeat("8", 40))
		setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
			t.Fatalf("outcome = %+v", outcome)
		}
		rows := state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)
		if len(rows) != 1 {
			t.Fatalf("commit rows = %d, want 1", len(rows))
		}
		payload := decodeRowPayload(t, rows[0])
		if payload["commit"] != string(commit) ||
			payload["tree"] != string(state.candidateTree) {
			t.Fatalf("commit payload = %v", payload)
		}
		state.fixture.prog.progress.Committed = 1
		state.fixture.prog.progress.Round = 1
		state.fixture.prog.progress.Head = string(commit)
		state.fixture.prog.progress.Tree = string(state.candidateTree)
		if _, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue); err != nil {
			t.Fatalf("second reconcile: %v", err)
		}
		if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 {
			t.Fatal("missing commit row was appended twice")
		}
	})

	t.Run("repair round with an equal tree appends its own commit row", func(t *testing.T) {
		state := newEqualTreeState(t, leaf.EffectStatusSucceeded, 1, 2)
		commit := testHexOID(l0.GitObjectFormatSHA1, '8')
		setReconcileRef(state.fixture, commit, true, state.candidateTree, nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil || outcome.Status != leaf.EffectStatusSucceeded || outcome.Parked {
			t.Fatalf("outcome = %+v, %v, want success", outcome, err)
		}
		assertOneCommitRow(t, state, [2]int{1, 2}, commit)
	})

	t.Run("unmoved ref with an equal tree parks effect reconciliation", func(t *testing.T) {
		state := newEqualTreeState(t, leaf.EffectStatusSucceeded, 2, 1)
		setReconcileRef(state.fixture, state.previous, true, state.candidateTree, nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil || !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
			t.Fatalf("outcome = %+v, %v, want an effect reconciliation park", outcome, err)
		}
		if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
			t.Fatal("an unmoved ref appended a commit row")
		}
	})

	t.Run("mismatched ref parks effect reconciliation", func(t *testing.T) {
		state := newReconcileTestState(t, leaf.EffectStatusSucceeded, 1)
		setReconcileRef(state.fixture, testHexOID(l0.GitObjectFormatSHA1, '9'), true,
			testHexOID(l0.GitObjectFormatSHA1, '8'), nil)
		outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
		if err != nil {
			t.Fatalf("ReconcilePendingEffect: %v", err)
		}
		if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" ||
			outcome.Status != leaf.EffectStatusSucceeded {
			t.Fatalf("outcome = %+v", outcome)
		}
		securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
		if len(securityRows) != 1 {
			t.Fatalf("security rows = %d, want 1", len(securityRows))
		}
		assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
			"run parked for an unknown effect outcome", "")
		if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
			t.Fatal("mismatched succeeded effect appended a commit row")
		}
	})
}

//nolint:gocognit // The test checks both timeout carrier kinds and exact rows together.
func TestCommitAcceptedStepTimeoutRecordsUnknownOutcome(t *testing.T) {
	for name, tc := range map[string]struct {
		err         error
		wantObserve string
	}{
		"deadline exceeded": {context.DeadlineExceeded, "deadline_exceeded"},
		"wrapped commit deadline": {
			errors.Join(broker.ErrCommitFailed, context.DeadlineExceeded), "deadline_exceeded",
		},
		"unknown broker": {broker.ErrCommitOutcomeUnknown, "commit_outcome_unknown"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t)
			format := f.opts.format
			candidate := candidateForAction(t, format, "hello")
			ws := workspaceForEffectTest("aaaaaaaa-0000-4000-8000-000000000001")
			outcome := outcomeForEffectTest(t, f, emptyBase(format), candidate, ws, 1, f.opts.resolved)
			f.broker.commitFn = func(context.Context, broker.CommitRequest) (broker.CommitResult, error) {
				return broker.CommitResult{}, tc.err
			}
			result, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
			if err != nil {
				t.Fatalf("CommitAcceptedStep: %v", err)
			}
			if !result.Parked || result.Reason != "effect_reconciliation_required" ||
				result.EffectStatus != leaf.EffectStatusOutcomeUnknown ||
				result.ObservedResult != tc.wantObserve {
				t.Fatalf("result = %+v", result)
			}
			if len(f.f.journal.eventsOf(schemas.FactoryEventEffectOutcomeUnknown)) != 1 ||
				len(f.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 ||
				len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
				t.Fatal("timeout did not record the unknown outcome without a terminal failure")
			}
			securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 2 {
				t.Fatalf("security rows = %d, want 2", len(securityRows))
			}
			assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
				"effect outcome is unknown", string(mustEffectIDForTest(t, planRunIDValue, 1, 1)))
			assertSecurityRow(t, securityRows[1], schemas.SecurityOutcomeUnknown,
				"run parked for an unknown effect outcome", "")
			if lastParkRunState(f.f) != leaf.RunStateParked {
				t.Fatalf("run state = %q, want parked", lastParkRunState(f.f))
			}
			if !reflect.DeepEqual(ws.released, []bool{false}) {
				t.Fatalf("workspace releases = %v, want [false]", ws.released)
			}
		})
	}
}

func TestReconcileRejectsTamperedEffectSlotDigest(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
	format := l0.GitObjectFormatSHA1
	tampered := makeEffectIntent(
		t, planRunIDValue, 1, 1, state.fixture.grant, format, state.baseCommit,
		testHexOID(format, 'b'), state.expectedOld, "2026-03-04T05:06:07Z",
	)
	state.fixture.f.replaceSlot(l1.RunSlotEffect, string(tampered.effectID), tampered.raw)
	progress := state.fixture.prog.progress
	progress.EffectIntent = &tampered.intent
	state.fixture.prog.progress = progress
	setReconcileRef(
		state.fixture, testHexOID(format, 'c'), true, testHexOID(format, 'b'), nil,
	)
	outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
	if err != nil {
		t.Fatalf("ReconcilePendingEffect: %v", err)
	}
	if !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
		t.Fatalf("outcome = %+v, want effect reconciliation park", outcome)
	}
	if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 ||
		len(state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectFinished)) != 0 ||
		len(state.fixture.f.journal.eventsOf(schemas.FactoryEventEffectReconciled)) != 0 {
		t.Fatal("tampered slot forged an effect outcome or commit row")
	}
	securityRows := state.fixture.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
	if len(securityRows) != 1 {
		t.Fatalf("security rows = %d, want 1", len(securityRows))
	}
	assertSecurityRow(t, securityRows[0], schemas.SecurityOutcomeUnknown,
		"run parked for an unknown effect outcome", "")
	if lastParkRunState(state.fixture.f) != leaf.RunStateParked {
		t.Fatalf("run state = %q, want parked", lastParkRunState(state.fixture.f))
	}
}

type recordingParkNotifier struct {
	runs []leaf.RunID
	err  error
}

func (n *recordingParkNotifier) NotifyParked(_ context.Context, runID leaf.RunID) error {
	n.runs = append(n.runs, runID)
	return n.err
}

func TestParkStepRunNotifiesOnceOnParkedNow(t *testing.T) {
	f := parkFixture(t)
	writer := newTestParkWriter(t, f)
	notifier := &recordingParkNotifier{}
	writer.SetParkNotifier(notifier)
	if err := writer.ParkStepRun(
		t.Context(), planRunIDValue, "effect_failed", schemas.ApprovalGrant{}, nil,
	); err != nil {
		t.Fatalf("ParkStepRun: %v", err)
	}
	if len(notifier.runs) != 1 || notifier.runs[0] != planRunIDValue {
		t.Fatalf("notified runs = %v, want one notification for the parked run", notifier.runs)
	}
	if err := writer.ParkStepRun(
		t.Context(), planRunIDValue, "effect_failed", schemas.ApprovalGrant{}, nil,
	); err != nil {
		t.Fatalf("repeated ParkStepRun: %v", err)
	}
	if len(notifier.runs) != 1 {
		t.Fatalf("notified runs = %v, want no second ping for an already-parked run", notifier.runs)
	}
}

func TestParkStepRunNotifierFailureNeverFailsPark(t *testing.T) {
	f := parkFixture(t)
	writer := newTestParkWriter(t, f)
	writer.SetParkNotifier(&recordingParkNotifier{err: errors.New("ping down")})
	if err := writer.ParkStepRun(
		t.Context(), planRunIDValue, "effect_failed", schemas.ApprovalGrant{}, nil,
	); err != nil {
		t.Fatalf("ParkStepRun with a failing notifier: %v", err)
	}
	if lastParkRunState(f) != leaf.RunStateParked {
		t.Fatalf("run state = %q, want parked despite the ping failure", lastParkRunState(f))
	}
}
