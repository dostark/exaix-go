package schemas

import (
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
	for typeName, doc := range events {
		got, err := DecodeFactoryEvent([]byte(doc), DefaultLimits())
		if err != nil {
			t.Errorf("%s: %v", typeName, err)
			continue
		}
		if got.Version != 1 || string(got.Type) != typeName || got.ContentDigest != specDigest || got.RecordID == "" {
			t.Errorf("%s: event = %+v", typeName, got)
		}
		if !strings.HasPrefix(typeName, "factory.") {
			t.Errorf("%q is not a journal action type under factory.", typeName)
		}
		assertEventRejectsBadEnvelope(t, typeName, doc)
	}
	if len(events) != len(allFactoryEventTypes()) {
		t.Errorf("events cover %d types, the package names %d", len(events), len(allFactoryEventTypes()))
	}
	for _, name := range []string{"factory.run.moved", "run.state_changed", "", "FACTORY.RUN.STATE_CHANGED"} {
		doc := eventJSON(name, "run-1", `,"state":"queued"`)
		if _, err := DecodeFactoryEvent([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("event type %q must be rejected", name)
		}
	}
}

func allFactoryEventTypes() []FactoryEventType {
	return []FactoryEventType{
		FactoryEventRunStateChanged, FactoryEventDecisionRecorded, FactoryEventDecisionConsumed,
		FactoryEventGrantStateChanged, FactoryEventEffectIntended, FactoryEventEffectFinished,
		FactoryEventEffectOutcomeUnknown, FactoryEventEffectReconciled, FactoryEventEscalationResolved,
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

func collectGrantTransitions(
	t *testing.T,
	table []ApprovalGrantTransition,
) (seen map[ApprovalGrantTransition]bool, reachable map[leaf.ApprovalGrantState]bool) {
	t.Helper()
	terminal := map[leaf.ApprovalGrantState]bool{
		leaf.ApprovalGrantConsumed: true, leaf.ApprovalGrantRevoked: true, leaf.ApprovalGrantExpired: true,
	}
	seen = map[ApprovalGrantTransition]bool{}
	reachable = map[leaf.ApprovalGrantState]bool{leaf.ApprovalGrantPending: true}
	for _, tr := range table {
		if seen[tr] {
			t.Errorf("duplicate transition %+v", tr)
		}
		seen[tr] = true
		if terminal[tr.From] {
			t.Errorf("terminal state %q must have no outgoing transition: %+v", tr.From, tr)
		}
		if _, err := leaf.ParseApprovalGrantState(string(tr.From)); err != nil {
			t.Errorf("transition source %q: %v", tr.From, err)
		}
		if _, err := leaf.ParseApprovalGrantState(string(tr.To)); err != nil {
			t.Errorf("transition target %q: %v", tr.To, err)
		}
		reachable[tr.To] = true
	}
	return seen, reachable
}

func TestGrantStateTransitionsAreClosed(t *testing.T) {
	t.Parallel()

	table := ApprovalGrantStateTransitions()
	if len(table) == 0 {
		t.Fatal("the grant transition table is empty")
	}
	seen, reachable := collectGrantTransitions(t, table)
	for _, want := range []ApprovalGrantTransition{
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantApproved},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantConsumed},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantRevoked},
		{leaf.ApprovalGrantApproved, leaf.ApprovalGrantExpired},
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantExpired},
	} {
		if !seen[want] {
			t.Errorf("transition %+v is missing", want)
		}
	}
	for _, banned := range []ApprovalGrantTransition{
		{leaf.ApprovalGrantPending, leaf.ApprovalGrantConsumed},
		{leaf.ApprovalGrantConsumed, leaf.ApprovalGrantApproved},
		{leaf.ApprovalGrantRevoked, leaf.ApprovalGrantApproved},
	} {
		if seen[banned] {
			t.Errorf("transition %+v must not exist: a grant is consumed only after approval, and once", banned)
		}
	}
	for _, state := range []string{"pending", "approved", "consumed", "revoked", "expired"} {
		if !reachable[leaf.ApprovalGrantState(state)] {
			t.Errorf("state %q is not reachable from pending", state)
		}
	}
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
	for _, want := range []EffectTransition{
		{leaf.EffectStatusIntended, leaf.EffectStatusSucceeded, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusFailed, FactoryEventEffectFinished},
		{leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, FactoryEventEffectOutcomeUnknown},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded, FactoryEventEffectReconciled},
		{leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusFailed, FactoryEventEffectReconciled},
	} {
		if !seen[want] {
			t.Errorf("transition %+v is missing", want)
		}
	}
	if len(table) != len(seen) || len(seen) != 5 {
		t.Errorf("the effect table holds %d distinct moves, want exactly 5", len(seen))
	}
}
