package l1_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planRevisionDigestA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	planRevisionDigestB = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	planRevisionTime    = "2026-12-20T10:00:00.000Z"
)

func TestPlanSlotItemForRevision(t *testing.T) {
	for revision, want := range map[int]string{1: "plan-v1", 2: "plan-v2", 3: "plan-v3"} {
		got, err := l1.PlanSlotItemForRevision(revision)
		if err != nil || got != want {
			t.Errorf("PlanSlotItemForRevision(%d) = %q, %v; want %q", revision, got, err, want)
		}
	}
	for _, revision := range []int{0, -1, 4} {
		if item, err := l1.PlanSlotItemForRevision(revision); err == nil || item != "" {
			t.Errorf("PlanSlotItemForRevision(%d) = %q, %v; want an error", revision, item, err)
		}
	}
}

func TestDecodePlanRevisionStateStrict(t *testing.T) {
	want := l1.PlanRevisionState{
		RunID: "run-1", PlanDigest: planRevisionDigestA, PlanRevision: 1,
	}
	raw := `{"run_id":"run-1","plan_digest":"` + planRevisionDigestA + `","plan_revision":1}`
	got, err := l1.DecodePlanRevisionState([]byte(raw), schemas.DefaultLimits())
	if err != nil || got != want {
		t.Fatalf("decoded = %+v, %v; want %+v", got, err, want)
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != raw {
		t.Fatalf("encoded = %s, want %s", encoded, raw)
	}
	replace := func(oldValue, newValue string) string {
		return strings.Replace(raw, oldValue, newValue, 1)
	}
	cases := map[string]string{
		"unknown key":       replace(`"plan_revision":1}`, `"plan_revision":1,"extra":true}`),
		"missing run":       replace(`"run_id":"run-1",`, ``),
		"missing digest":    replace(`"plan_digest":"`+planRevisionDigestA+`",`, ``),
		"missing revision":  replace(`,"plan_revision":1`, ``),
		"invalid run":       replace(`"run_id":"run-1"`, `"run_id":" "`),
		"invalid digest":    replace(planRevisionDigestA, "abc"),
		"uppercase digest":  replace(planRevisionDigestA, strings.ToUpper(planRevisionDigestA)),
		"zero revision":     replace(`"plan_revision":1`, `"plan_revision":0`),
		"negative revision": replace(`"plan_revision":1`, `"plan_revision":-1`),
		"over max revision": replace(`"plan_revision":1`, `"plan_revision":4`),
		"fractional":        replace(`"plan_revision":1`, `"plan_revision":1.5`),
		"null payload":      `null`,
		"array payload":     `[]`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePlanRevisionState([]byte(input), schemas.DefaultLimits()); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", input)
			}
		})
	}
}

func validPlanRejectedJSON() string {
	return `{"run_id":"run-1","request_id":"request-1","replay_request_id":"replay-1",` +
		`"plan_digest":"` + planRevisionDigestA + `","plan_revision":2,"rejected_by":"uid:1000",` +
		`"rejected_at":"` + planRevisionTime + `"}`
}

func TestDecodePlanRejectedStateStrict(t *testing.T) {
	raw := validPlanRejectedJSON()
	want := l1.PlanRejectedState{
		RunID: "run-1", RequestID: "request-1", ReplayRequestID: "replay-1",
		PlanDigest: planRevisionDigestA, PlanRevision: 2, RejectedBy: "uid:1000",
		RejectedAt: planRevisionTime,
	}
	got, err := l1.DecodePlanRejectedState([]byte(raw), schemas.DefaultLimits())
	if err != nil || got != want {
		t.Fatalf("decoded = %+v, %v; want %+v", got, err, want)
	}
	withReason := strings.Replace(raw, `"rejected_at":"`+planRevisionTime+`"`,
		`"rejected_at":"`+planRevisionTime+`","reason":"operator cancelled"`, 1)
	got, err = l1.DecodePlanRejectedState([]byte(withReason), schemas.DefaultLimits())
	if err != nil || got.Reason != "operator cancelled" {
		t.Fatalf("decoded reason = %+v, %v", got, err)
	}
	replace := func(oldValue, newValue string) string {
		return strings.Replace(raw, oldValue, newValue, 1)
	}
	cases := map[string]string{
		"unknown key": replace(`"rejected_at":"`+planRevisionTime+`"}`,
			`"rejected_at":"`+planRevisionTime+`","extra":1}`),
		"missing replay id":   replace(`"replay_request_id":"replay-1",`, ``),
		"missing request id":  replace(`"request_id":"request-1",`, ``),
		"missing digest":      replace(`"plan_digest":"`+planRevisionDigestA+`",`, ``),
		"missing rejected by": replace(`"rejected_by":"uid:1000",`, ``),
		"missing rejected at": replace(`,"rejected_at":"`+planRevisionTime+`"`, ``),
		"invalid run":         replace(`"run_id":"run-1"`, `"run_id":" "`),
		"invalid replay id":   replace(`"replay_request_id":"replay-1"`, `"replay_request_id":" "`),
		"invalid request id":  replace(`"request_id":"request-1"`, `"request_id":" "`),
		"invalid digest":      replace(planRevisionDigestA, "abc"),
		"zero revision":       replace(`"plan_revision":2`, `"plan_revision":0`),
		"over max revision":   replace(`"plan_revision":2`, `"plan_revision":4`),
		"invalid rejected by": replace(`"rejected_by":"uid:1000"`, `"rejected_by":" "`),
		"bad timestamp":       replace(planRevisionTime, "2026-12-20T10:00:00Z"),
		"oversized reason": replace(`"rejected_at":"`+planRevisionTime+`"`,
			`"rejected_at":"`+planRevisionTime+`","reason":"`+strings.Repeat("a", l1.MaxPlanReasonBytes+1)+`"`),
		"control reason": replace(`"rejected_at":"`+planRevisionTime+`"`,
			`"rejected_at":"`+planRevisionTime+`","reason":"bad\nline"`),
		"null payload":  `null`,
		"array payload": `[]`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePlanRejectedState([]byte(input), schemas.DefaultLimits()); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", input)
			}
		})
	}
}

func validPlanRevisedJSON() string {
	return `{"run_id":"run-1","request_id":"request-1","replay_request_id":"replay-1",` +
		`"plan_digest":"` + planRevisionDigestA + `","plan_revision":1,"revised_by":"uid:1000",` +
		`"revised_at":"` + planRevisionTime + `","feedback":"split step two"}`
}

func TestDecodePlanRevisedStateStrict(t *testing.T) {
	raw := validPlanRevisedJSON()
	want := l1.PlanRevisedState{
		RunID: "run-1", RequestID: "request-1", ReplayRequestID: "replay-1",
		PlanDigest: planRevisionDigestA, PlanRevision: 1, RevisedBy: "uid:1000",
		RevisedAt: planRevisionTime, Feedback: "split step two",
	}
	got, err := l1.DecodePlanRevisedState([]byte(raw), schemas.DefaultLimits())
	if err != nil || got != want {
		t.Fatalf("decoded = %+v, %v; want %+v", got, err, want)
	}
	replace := func(oldValue, newValue string) string {
		return strings.Replace(raw, oldValue, newValue, 1)
	}
	cases := map[string]string{
		"unknown key":      replace(`"feedback":"split step two"}`, `"feedback":"split step two","extra":1}`),
		"missing feedback": replace(`,"feedback":"split step two"`, ``),
		"empty feedback":   replace(`"feedback":"split step two"`, `"feedback":""`),
		"oversized feedback": replace(`"feedback":"split step two"`,
			`"feedback":"`+strings.Repeat("a", l1.MaxPlanFeedbackBytes+1)+`"`),
		"control feedback":   replace(`"feedback":"split step two"`, `"feedback":"bad\nline"`),
		"invalid revised by": replace(`"revised_by":"uid:1000"`, `"revised_by":" "`),
		"bad timestamp":      replace(planRevisionTime, "not-a-time"),
		"over max revision":  replace(`"plan_revision":1`, `"plan_revision":4`),
		"missing digest":     replace(`"plan_digest":"`+planRevisionDigestA+`",`, ``),
		"null payload":       `null`,
		"array payload":      `[]`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePlanRevisedState([]byte(input), schemas.DefaultLimits()); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", input)
			}
		})
	}
}

func validPlanDigestStaleJSON() string {
	return `{"run_id":"run-1","request_id":"request-1","replay_request_id":"replay-1",` +
		`"operation":"plan.revise","presented_plan_digest":"` + planRevisionDigestA + `",` +
		`"current_plan_digest":"` + planRevisionDigestB + `","current_plan_revision":2,` +
		`"refused_at":"` + planRevisionTime + `"}`
}

func TestDecodePlanDigestStaleStateStrict(t *testing.T) {
	raw := validPlanDigestStaleJSON()
	want := l1.PlanDigestStaleState{
		RunID: "run-1", RequestID: "request-1", ReplayRequestID: "replay-1",
		Operation: "plan.revise", PresentedPlanDigest: planRevisionDigestA,
		CurrentPlanDigest: planRevisionDigestB, CurrentPlanRevision: 2,
		RefusedAt: planRevisionTime,
	}
	got, err := l1.DecodePlanDigestStaleState([]byte(raw), schemas.DefaultLimits())
	if err != nil || got != want {
		t.Fatalf("decoded = %+v, %v; want %+v", got, err, want)
	}
	replace := func(oldValue, newValue string) string {
		return strings.Replace(raw, oldValue, newValue, 1)
	}
	cases := map[string]string{
		"unknown key": replace(`"refused_at":"`+planRevisionTime+`"}`,
			`"refused_at":"`+planRevisionTime+`","extra":1}`),
		"missing operation":      replace(`"operation":"plan.revise",`, ``),
		"invalid operation":      replace(`"operation":"plan.revise"`, `"operation":"plan.other"`),
		"missing presented":      replace(`"presented_plan_digest":"`+planRevisionDigestA+`",`, ``),
		"invalid presented":      replace(planRevisionDigestA, "abc"),
		"invalid current":        replace(planRevisionDigestB, "abc"),
		"missing current":        replace(`"current_plan_digest":"`+planRevisionDigestB+`",`, ``),
		"over max revision":      replace(`"current_plan_revision":2`, `"current_plan_revision":4`),
		"zero revision":          replace(`"current_plan_revision":2`, `"current_plan_revision":0`),
		"missing refused at":     replace(`,"refused_at":"`+planRevisionTime+`"`, ``),
		"bad refused at":         replace(planRevisionTime, "2026-12-20T10:00:00Z"),
		"missing replay request": replace(`"replay_request_id":"replay-1",`, ``),
		"missing run":            replace(`"run_id":"run-1",`, ``),
		"null payload":           `null`,
		"array payload":          `[]`,
	}
	for name, input := range cases {
		t.Run(name, func(t *testing.T) {
			if _, decodeErr := l1.DecodePlanDigestStaleState([]byte(input), schemas.DefaultLimits()); decodeErr == nil {
				t.Fatalf("payload was accepted: %s", input)
			}
		})
	}
}

func TestPlanRevisionSlotItemValidation(t *testing.T) {
	for _, item := range []string{"plan-v1", "plan-v2", "plan-v3"} {
		if _, err := l1.NewRunSlot(l1.RunSlotPlan, item); err != nil {
			t.Errorf("NewRunSlot(plan, %q) = %v", item, err)
		}
	}
	for _, item := range []string{"", "plan-v0", "plan-v4", "plan-1", "other", "../plan-v1"} {
		if _, err := l1.NewRunSlot(l1.RunSlotPlan, item); err == nil {
			t.Errorf("NewRunSlot(plan, %q) succeeded, want invalid_slot", item)
		}
	}
}

func TestPlanSlotItemDecodesAsValidDigest(t *testing.T) {
	state := l1.PlanRevisionState{
		RunID: leaf.RunID("run-1"), PlanDigest: leaf.Digest(planRevisionDigestA), PlanRevision: 1,
	}
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	got, err := l1.DecodePlanRevisionState(raw, schemas.DefaultLimits())
	if err != nil || got != state {
		t.Fatalf("decoded = %+v, %v; want %+v", got, err, state)
	}
}
