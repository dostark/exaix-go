package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func eventJSON(eventType, recordID, extra string) string {
	return `{"version":1,"type":"` + eventType + `","record_id":"` + recordID + `","content_digest":"` + specDigest +
		`"` + extra + `}`
}

// validEvents holds one well-formed event for each type that decision D43 names.
func validEvents() map[string]string {
	return map[string]string{
		"factory.run.state_changed":      eventJSON("factory.run.state_changed", "run-1", `,"state":"executing"`),
		"factory.decision.recorded":      eventJSON("factory.decision.recorded", "dec-1", ""),
		"factory.decision.consumed":      eventJSON("factory.decision.consumed", "dec-1", ""),
		"factory.grant.state_changed":    eventJSON("factory.grant.state_changed", "g-1", `,"state":"approved"`),
		"factory.effect.intended":        eventJSON("factory.effect.intended", "eff-1", ""),
		"factory.effect.outcome_unknown": eventJSON("factory.effect.outcome_unknown", "eff-1", ""),
		"factory.effect.finished": eventJSON(
			"factory.effect.finished", "eff-1", `,"status":"succeeded","observed_result":"ref moved"`,
		),
		"factory.effect.reconciled": eventJSON(
			"factory.effect.reconciled", "eff-1", `,"status":"failed","observed_result":"ref unchanged"`,
		),
		"factory.escalation.resolved": eventJSON(
			"factory.escalation.resolved", "esc-1", `,"outcome":"rejected","resolved_by":"user-2"`,
		),
		"factory.reachability.recorded": eventJSON(
			"factory.reachability.recorded", "internal/core/l0/decision.go:ConsumeDecision", `,"run_id":"run-1"`,
		),
		"factory.reachability.wired": eventJSON(
			"factory.reachability.wired", "internal/core/l0/decision.go:ConsumeDecision", `,"run_id":"run-1"`,
		),
	}
}

func TestContentFormsRejectStoredState(t *testing.T) {
	t.Parallel()

	for name, tc := range map[string]struct {
		doc    string
		key    string
		decode func(string) error
	}{
		"run state": {runJSON(`,"state":"queued"`), "state", func(d string) error {
			_, err := DecodeRun([]byte(d), DefaultLimits())
			return err
		}},
		"run claim": {runJSON(`,"claim_state":"claimed"`), "claim_state", func(d string) error {
			_, err := DecodeRun([]byte(d), DefaultLimits())
			return err
		}},
		"run outcome": {runJSON(`,"terminal_outcome":"integrated"`), "terminal_outcome", func(d string) error {
			_, err := DecodeRun([]byte(d), DefaultLimits())
			return err
		}},
		"decision consumed": {
			strings.Replace(planDecisionJSON(), `"decided_at"`, `"consumed":false,"decided_at"`, 1), "consumed",
			func(d string) error {
				_, err := DecodeDecision([]byte(d), DefaultLimits())
				return err
			},
		},
		"grant state": {grantJSON(`,"state":"approved"`), "state", func(d string) error {
			_, err := DecodeApprovalGrant([]byte(d), DefaultLimits())
			return err
		}},
		"effect status": {effectJSON(`,"status":"intended"`), "status", func(d string) error {
			_, err := DecodeEffectIntent([]byte(d), DefaultLimits())
			return err
		}},
		"effect result": {effectJSON(`,"observed_result":"ref moved"`), "observed_result", func(d string) error {
			_, err := DecodeEffectIntent([]byte(d), DefaultLimits())
			return err
		}},
		"escalation resolution": {
			escalationJSON(
				`,"resolution":{"outcome":"approved","resolved_by":"u","resolved_at":"2026-01-01T00:00:00Z"}`,
			),
			"resolution", func(d string) error {
				_, err := DecodeEscalation([]byte(d), DefaultLimits())
				return err
			},
		},
	} {
		err := tc.decode(tc.doc)
		if err == nil || !strings.Contains(err.Error(), tc.key) {
			t.Errorf("%s: a content form must reject the stored key %q: %v", name, tc.key, err)
		}
	}
}

func assertEventRejectsBadEnvelope(t *testing.T, typeName, doc string) {
	t.Helper()
	for name, bad := range map[string]string{
		"no digest":    dropStringField(doc, "content_digest"),
		"short digest": strings.Replace(doc, specDigest, "abc", 1),
		"no record":    dropStringField(doc, "record_id"),
		"no type":      dropStringField(doc, "type"),
		"new version":  strings.Replace(doc, `"version":1`, `"version":2`, 1),
		"extra field":  strings.Replace(doc, `"version":1`, `"version":1,"consumed":true`, 1),
	} {
		if _, err := DecodeFactoryEvent([]byte(bad), DefaultLimits()); err == nil {
			t.Errorf("%s: %s must be rejected", typeName, name)
		}
	}
}

func TestTransitionEventCarriesContentDigest(t *testing.T) {
	t.Parallel()

	events := validEvents()
	want := map[string]FactoryEvent{
		"factory.run.state_changed":      {RecordID: "run-1", RunState: Set(leaf.RunState("executing"))},
		"factory.decision.recorded":      {RecordID: "dec-1"},
		"factory.decision.consumed":      {RecordID: "dec-1"},
		"factory.grant.state_changed":    {RecordID: "g-1", GrantState: Set(leaf.ApprovalGrantState("approved"))},
		"factory.effect.intended":        {RecordID: "eff-1"},
		"factory.effect.outcome_unknown": {RecordID: "eff-1"},
		"factory.effect.finished": {
			RecordID: "eff-1", EffectStatus: Set(leaf.EffectStatus("succeeded")),
			ObservedResult: Set("ref moved"),
		},
		"factory.effect.reconciled": {
			RecordID: "eff-1", EffectStatus: Set(leaf.EffectStatus("failed")),
			ObservedResult: Set("ref unchanged"),
		},
		"factory.escalation.resolved": {
			RecordID: "esc-1", Outcome: Set(leaf.DecisionOutcome("rejected")),
			ResolvedBy: Set(leaf.SubjectID("user-2")),
		},
		"factory.reachability.recorded": {
			RecordID: "internal/core/l0/decision.go:ConsumeDecision", RunID: Set(leaf.RunID("run-1")),
		},
		"factory.reachability.wired": {
			RecordID: "internal/core/l0/decision.go:ConsumeDecision", RunID: Set(leaf.RunID("run-1")),
		},
	}
	for typeName, expected := range want {
		expected.Type = FactoryEventType(typeName)
		expected.Version = 1
		expected.ContentDigest = specDigest
		doc, exists := events[typeName]
		if !exists {
			t.Errorf("missing wire fixture for %q", typeName)
			continue
		}
		got, err := DecodeFactoryEvent([]byte(doc), DefaultLimits())
		if err != nil || got != expected {
			t.Errorf("%s: got %+v, want %+v, error %v", typeName, got, expected, err)
		}
		assertEventRejectsBadEnvelope(t, typeName, doc)
	}
	for typeName := range events {
		if _, exists := want[typeName]; !exists {
			t.Errorf("unverified event type %q", typeName)
		}
	}
	for _, name := range []string{"factory.run.moved", "run.state_changed", "", "FACTORY.RUN.STATE_CHANGED"} {
		doc := eventJSON(name, "run-1", `,"state":"queued"`)
		if _, err := DecodeFactoryEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("event type %q must be rejected", name)
		}
	}
}

func TestDecisionConsumedEventNamesItsDecision(t *testing.T) {
	t.Parallel()

	got, err := DecodeFactoryEvent([]byte(validEvents()["factory.decision.consumed"]), DefaultLimits())
	if err != nil || got.Type != FactoryEventDecisionConsumed || got.RecordID != "dec-1" {
		t.Fatalf("consumed event: %v %+v", err, got)
	}
	for name, doc := range map[string]string{
		"no decision":      dropStringField(validEvents()["factory.decision.consumed"], "record_id"),
		"padded decision":  strings.Replace(validEvents()["factory.decision.consumed"], `"dec-1"`, `" dec-1"`, 1),
		"copied outcome":   eventJSON("factory.decision.consumed", "dec-1", `,"outcome":"approved"`),
		"copied state":     eventJSON("factory.decision.consumed", "dec-1", `,"state":"consumed"`),
		"copied flag":      eventJSON("factory.decision.consumed", "dec-1", `,"consumed":true`),
		"recorded outcome": eventJSON("factory.decision.recorded", "dec-1", `,"outcome":"approved"`),
	} {
		if _, err := DecodeFactoryEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestEffectFinishedEventCarriesObservedResult(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		eventType string
		status    string
	}{
		{"factory.effect.finished", "succeeded"},
		{"factory.effect.finished", "failed"},
		{"factory.effect.reconciled", "succeeded"},
		{"factory.effect.reconciled", "failed"},
	} {
		doc := eventJSON(tc.eventType, "eff-1", `,"status":"`+tc.status+`","observed_result":"seen"`)
		got, err := DecodeFactoryEvent([]byte(doc), DefaultLimits())
		if err != nil || got.EffectStatus.Value != leaf.EffectStatus(tc.status) || got.ObservedResult.Value != "seen" {
			t.Errorf("%s %s: %v %+v", tc.eventType, tc.status, err, got)
		}
		for name, bad := range map[string]string{
			"no result":    eventJSON(tc.eventType, "eff-1", `,"status":"`+tc.status+`"`),
			"empty result": eventJSON(tc.eventType, "eff-1", `,"status":"`+tc.status+`","observed_result":""`),
			"no status":    eventJSON(tc.eventType, "eff-1", `,"observed_result":"seen"`),
			"intended":     eventJSON(tc.eventType, "eff-1", `,"status":"intended","observed_result":"seen"`),
			"unknown":      eventJSON(tc.eventType, "eff-1", `,"status":"outcome_unknown","observed_result":"seen"`),
			"bad status":   eventJSON(tc.eventType, "eff-1", `,"status":"done","observed_result":"seen"`),
		} {
			if _, err := DecodeFactoryEvent([]byte(bad), DefaultLimits()); err == nil {
				t.Errorf("%s %s: %s must be rejected", tc.eventType, tc.status, name)
			}
		}
	}
}

func assertStateGraph[S ~string](t *testing.T, got, want map[S][]S, start S) {
	t.Helper()
	for from, targets := range want {
		if !slices.Equal(slices.Sorted(slices.Values(got[from])), slices.Sorted(slices.Values(targets))) {
			t.Errorf("edges from %s: got %v, want %v", from, got[from], targets)
		}
	}
	for from := range got {
		if _, ok := want[from]; !ok {
			t.Errorf("unknown state %q has outgoing edges", from)
		}
	}
	seen := map[S]bool{start: true}
	pending := []S{start}
	for len(pending) > 0 {
		from := pending[0]
		pending = pending[1:]
		for _, to := range got[from] {
			if !seen[to] {
				seen[to] = true
				pending = append(pending, to)
			}
		}
	}
	for state := range want {
		if !seen[state] {
			t.Errorf("state %s is unreachable from %s", state, start)
		}
	}
}

func TestGrantStateTransitionsAreClosed(t *testing.T) {
	t.Parallel()
	want := map[leaf.ApprovalGrantState][]leaf.ApprovalGrantState{
		"pending":  {"approved", "revoked", "expired"},
		"approved": {"consumed", "revoked", "expired"},
		"consumed": {},
		"revoked":  {},
		"expired":  {},
	}
	got := make(map[leaf.ApprovalGrantState][]leaf.ApprovalGrantState)
	for _, edge := range ApprovalGrantStateTransitions() {
		got[edge.From] = append(got[edge.From], edge.To)
	}
	assertStateGraph(t, got, want, leaf.ApprovalGrantState("pending"))
}

func assertEffectTransitionInvariants(t *testing.T, tr EffectTransition) {
	t.Helper()
	if tr.From == leaf.EffectStatusSucceeded || tr.From == leaf.EffectStatusFailed {
		t.Errorf("a finished effect must have no outgoing transition: %+v", tr)
	}
	if tr.From == leaf.EffectStatusOutcomeUnknown && tr.Event != FactoryEventEffectReconciled {
		t.Errorf("an unknown outcome may leave only through reconciliation: %+v", tr)
	}
	if tr.To == leaf.EffectStatusOutcomeUnknown &&
		(tr.From != leaf.EffectStatusIntended || tr.Event != FactoryEventEffectOutcomeUnknown) {
		t.Errorf("only an intended effect may become unknown, by its own event: %+v", tr)
	}
}

func TestEffectOutcomeUnknownLeavesOnlyByReconciliation(t *testing.T) {
	t.Parallel()

	table := EffectStatusTransitions()
	if len(table) == 0 {
		t.Fatal("the effect transition table is empty")
	}
	seen := map[EffectTransition]bool{}
	for _, tr := range table {
		if seen[tr] {
			t.Errorf("duplicate transition %+v", tr)
		}
		seen[tr] = true
		assertEffectTransitionInvariants(t, tr)
	}
	want := []EffectTransition{
		{leaf.EffectStatusIntended, leaf.EffectStatusSucceeded, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusFailed, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, FactoryEventEffectOutcomeUnknown},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded, FactoryEventEffectReconciled},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusFailed, FactoryEventEffectReconciled},
	}
	for _, edge := range want {
		if !seen[edge] {
			t.Errorf("transition %+v is missing", edge)
		}
	}
	for edge := range seen {
		if !slices.Contains(want, edge) {
			t.Errorf("unexpected effect transition %+v", edge)
		}
	}
}

func TestEscalationReferenceShape(t *testing.T) {
	id := `,"escalation_id":"esc-1"`
	digest := `,"escalation_digest":"` + specDigest + `"`
	for _, state := range []string{"parked", "escalated"} {
		shape := `,"state":"` + state + `"`
		for _, pair := range []string{"", id + digest} {
			raw := eventJSON("factory.run.state_changed", "run-1", shape+pair)
			if _, err := DecodeFactoryEvent([]byte(raw), DefaultLimits()); err != nil {
				t.Errorf("%s: %v", raw, err)
			}
		}
	}
	for _, fields := range []string{
		`,"state":"parked"` + id, `,"state":"escalated"` + digest,
		`,"state":"planning"` + id + digest, `,"state":"parked","escalation_id":null` + digest,
		`,"state":"parked","escalation_digest":"short"` + id,
	} {
		raw := eventJSON("factory.run.state_changed", "run-1", fields)
		if _, err := DecodeFactoryEvent([]byte(raw), DefaultLimits()); err == nil {
			t.Errorf("accepted %s", fields)
		}
	}
}

func TestReachabilityEventShape(t *testing.T) {
	t.Parallel()

	key := "internal/core/l0/decision.go:ConsumeDecision"
	for _, eventType := range []FactoryEventType{
		FactoryEventReachabilityRecorded, FactoryEventReachabilityWired,
	} {
		raw := eventJSON(string(eventType), key, `,"run_id":"run-1"`)
		event, err := DecodeFactoryEvent([]byte(raw), DefaultLimits())
		if err != nil {
			t.Fatalf("%s: %v", eventType, err)
		}
		if event.RecordID != key || !event.RunID.IsSet() || event.RunID.Value != "run-1" {
			t.Errorf("%s payload = %+v", eventType, event)
		}
		for name, bad := range map[string]string{
			"no run":        eventJSON(string(eventType), key, ""),
			"null run":      eventJSON(string(eventType), key, `,"run_id":null`),
			"duplicate run": eventJSON(string(eventType), key, `,"run_id":"run-1","run_id":"run-2"`),
			"unknown field": eventJSON(string(eventType), key, `,"run_id":"run-1","step":1`),
			"no symbol":     eventJSON(string(eventType), "internal/core/l0/decision.go", `,"run_id":"run-1"`),
			"not go":        eventJSON(string(eventType), "internal/core/l0/decision.txt:S", `,"run_id":"run-1"`),
			"absolute":      eventJSON(string(eventType), "/internal/core/l0/decision.go:S", `,"run_id":"run-1"`),
			"parent":        eventJSON(string(eventType), "internal/../decision.go:S", `,"run_id":"run-1"`),
			"dot":           eventJSON(string(eventType), "internal/./decision.go:S", `,"run_id":"run-1"`),
			"backslash":     eventJSON(string(eventType), `internal\\decision.go:S`, `,"run_id":"run-1"`),
			"bad symbol":    eventJSON(string(eventType), "internal/core/l0/decision.go:1bad", `,"run_id":"run-1"`),
			"empty symbol":  eventJSON(string(eventType), "internal/core/l0/decision.go:", `,"run_id":"run-1"`),
			"bad run":       eventJSON(string(eventType), key, `,"run_id":" "`),
			"bad digest": strings.Replace(
				eventJSON(string(eventType), key, `,"run_id":"run-1"`), specDigest, "short", 1,
			),
		} {
			if _, err := DecodeFactoryEvent([]byte(bad), DefaultLimits()); err == nil {
				t.Errorf("%s %s: accepted", eventType, name)
			}
		}
	}

	types := FactoryEventTypes()
	if len(types) == 0 || slices.Contains(types, FactoryEventType("factory.security.evaluated")) {
		t.Errorf("transition types = %v, want a non-empty set and no security action", types)
	}
}

func TestFactoryEventTypesParse(t *testing.T) {
	t.Parallel()
	for _, eventType := range FactoryEventTypes() {
		parsed, err := ParseFactoryEventType(string(eventType))
		if err != nil || parsed != eventType {
			t.Errorf("ParseFactoryEventType(%q) = %q, %v", eventType, parsed, err)
		}
	}
	if _, err := ParseFactoryEventType("factory.unknown"); err == nil {
		t.Error("accepted an unknown Factory event type")
	}
}
