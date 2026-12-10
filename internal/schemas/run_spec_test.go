package schemas

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	specSHA      = "0123456789abcdef0123456789abcdef01234567"
	otherSpecSHA = "fedcba9876543210fedcba9876543210fedcba98"
	specDigest   = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	hiddenText   = "WHEN the vault is sealed THE SYSTEM SHALL refuse every read"
	fixturePath  = "holdouts/vault/sealed.yaml"
)

func runJSON(extra string) string {
	return runJSONWithFields(`,"deliverable":"code_change"` + extra)
}

func runJSONWithFields(extra string) string {
	return `{"schema_version":1,"run_id":"run-1","request_id":"req-1","requester":{"subject":"user-1","tenant":` +
		`"tenant-a"},` +
		`"agent":{"blueprint":"senior-coder","model":"anthropic/claude-sonnet-5-5","version":"1.0.0"},` +
		`"repository":{"id":"repo-1","base_ref":"main","base_sha":"` + specSHA + `"},"working_branch":"feat/x",` +
		`"workflow_version":"1.0.0"` + extra + `}`
}

func criterionJSON(id, text, visibility, extra string) string {
	return `{"schema_version":1,"criterion_id":"` + id + `","text":"` + text + `","check_kind":"holdout_scenario",` +
		`"visibility":"` + visibility + `","digest":"` + specDigest + `"` + extra + `}`
}

func mustDecodeRun(t *testing.T, doc string) Run {
	t.Helper()
	run, err := DecodeRun([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode run: %v", err)
	}
	return run
}

func TestRunStateOutsideTheClosedSetIsRejected(t *testing.T) {
	t.Parallel()

	for _, state := range []string{
		"queued", "planning", "awaiting_plan_approval", "executing", "verifying",
		"awaiting_integration_approval", "integrating", "integrated", "parked", "escalated", "failed", "cancelled",
		"completed",
	} {
		doc := eventJSON("factory.run.state_changed", "run-1", `,"state":"`+state+`"`)
		got, err := DecodeFactoryEvent([]byte(doc), DefaultLimits())
		if err != nil || got.RunState.Value != leaf.RunState(state) {
			t.Errorf("state %q must decode: %v %+v", state, err, got)
		}
	}
	for _, state := range []string{"vanished", "Queued", "", "done"} {
		doc := eventJSON("factory.run.state_changed", "run-1", `,"state":"`+state+`"`)
		_, err := DecodeFactoryEvent([]byte(doc), DefaultLimits())
		if err == nil || !strings.Contains(err.Error(), "state") {
			t.Errorf("state %q must be rejected: %v", state, err)
		}
	}
	noState := eventJSON("factory.run.state_changed", "run-1", "")
	if _, err := DecodeFactoryEvent([]byte(noState), DefaultLimits()); err == nil {
		t.Error("a run state changed event without its state must be rejected")
	}
}

func TestRunStateTransitionTableIsClosed(t *testing.T) {
	t.Parallel()

	// The Factory lifecycle diagram defines these edges. Empty targets denote terminal states.
	want := map[leaf.RunState][]leaf.RunState{
		"queued":                        {"planning"},
		"planning":                      {"awaiting_plan_approval", "parked", "completed", "failed"},
		"awaiting_plan_approval":        {"executing", "cancelled", "planning", "completed"},
		"executing":                     {"verifying", "parked", "failed"},
		"verifying":                     {"executing", "awaiting_integration_approval", "parked"},
		"awaiting_integration_approval": {"integrating", "executing"},
		"integrating":                   {"integrated", "executing"},
		"parked":                        {"executing", "cancelled", "planning", "escalated"},
		"integrated":                    {},
		"cancelled":                     {},
		"completed":                     {},
		"escalated":                     {},
		"failed":                        {},
	}
	got := make(map[leaf.RunState][]leaf.RunState)
	for _, edge := range RunStateTransitions() {
		got[edge.From] = append(got[edge.From], edge.To)
	}
	assertStateGraph(t, got, want, leaf.RunState("queued"))
}

func TestTerminalRunStatesAreDerived(t *testing.T) {
	t.Parallel()

	want := []leaf.RunState{"cancelled", "completed", "escalated", "failed", "integrated"}
	got := TerminalRunStates()
	if !slices.Equal(slices.Sorted(slices.Values(got)), want) {
		t.Errorf("terminal states: got %v, want %v", got, want)
	}
}

func TestRunDecodesRequesterAsClaimAndRejectsBadForms(t *testing.T) {
	t.Parallel()

	run := mustDecodeRun(t, runJSON(""))
	if run.Requester.Subject != "user-1" || run.Requester.Tenant.Value != "tenant-a" {
		t.Errorf("run = %+v", run)
	}
	if run.ChildRunIDs == nil || run.ParentRunID.IsSet() {
		t.Errorf("optional links must stay absent: %+v", run)
	}
	linked := mustDecodeRun(t, runJSON(`,"parent_run_id":"run-0","child_run_ids":["run-2","run-3"]`))
	if linked.ParentRunID.Value != "run-0" || len(linked.ChildRunIDs) != 2 {
		t.Errorf("links = %+v", linked)
	}
	cases := map[string]string{
		"unknown key":        runJSON(`,"admin":true`),
		"bad schema version": strings.Replace(runJSON(""), `"schema_version":1`, `"schema_version":2`, 1),
		"missing run id":     strings.Replace(runJSON(""), `"run_id":"run-1",`, ``, 1),
		"bad base sha":       strings.Replace(runJSON(""), specSHA, `abc`, 1),
		"padded id":          strings.Replace(runJSON(""), `"run-1"`, `" run-1"`, 1),
		"missing agent": strings.Replace(
			runJSON(""),
			`"agent":{"blueprint":"senior-coder","model":"anthropic/claude-sonnet-5-5","version":"1.0.0"},`,
			``,
			1,
		),
	}
	for name, doc := range cases {
		if _, err := DecodeRun([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestHiddenCriterionIsMarkedHiddenInItsPersistedForm(t *testing.T) {
	t.Parallel()

	hidden, err := DecodeAcceptanceCriterion([]byte(criterionJSON("c-hidden", hiddenText, "hidden",
		`,"fixtures":["`+fixturePath+`"]`)), DefaultLimits())
	if err != nil {
		t.Fatalf("hidden: %v", err)
	}
	if hidden.Visibility != leaf.CriterionVisibilityHidden || len(hidden.Fixtures.Value) != 1 {
		t.Errorf("hidden criterion = %+v", hidden)
	}
	noVisibility := strings.Replace(criterionJSON("c-1", hiddenText, "hidden", ""), `"visibility":"hidden",`, ``, 1)
	if _, err := DecodeAcceptanceCriterion([]byte(noVisibility), DefaultLimits()); err == nil {
		t.Error("a criterion without visibility must be rejected, never defaulted to visible")
	}
	for name, doc := range map[string]string{
		"bad visibility": criterionJSON("c-1", hiddenText, "secret", ""),
		"bad check kind": strings.Replace(
			criterionJSON("c-1", hiddenText, "visible", ""), `holdout_scenario`, `vibes`, 1,
		),
		"not EARS":    criterionJSON("c-1", "the system is nice", "visible", ""),
		"empty text":  criterionJSON("c-1", "", "visible", ""),
		"bad digest":  strings.Replace(criterionJSON("c-1", hiddenText, "visible", ""), specDigest, `zz`, 1),
		"unknown key": criterionJSON("c-1", hiddenText, "visible", `,"owner":"x"`),
	} {
		if _, err := DecodeAcceptanceCriterion([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	for _, text := range []string{
		"THE SYSTEM SHALL log each run", "WHILE parked THE SYSTEM SHALL hold the lock",
		"IF the base moves THEN THE SYSTEM SHALL re-test", "WHERE a holdout exists THE SYSTEM SHALL run it",
	} {
		doc := criterionJSON("c-1", text, "visible", "")
		if _, err := DecodeAcceptanceCriterion([]byte(doc), DefaultLimits()); err != nil {
			t.Errorf("EARS text %q: %v", text, err)
		}
	}
}

func TestMissingWorkflowPolicyDecodesWithoutAnImplicitGrant(t *testing.T) {
	t.Parallel()

	cfg := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n"))
	if len(cfg.Policy.Rules) != 0 || cfg.Policy.DefaultOutcome != leaf.PolicyOutcomeAsk {
		t.Errorf("a missing policy must hold no rule and ask by default: %+v", cfg.Policy)
	}
	empty := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n[policy]\n"))
	if len(empty.Policy.Rules) != 0 || empty.Policy.DefaultOutcome != leaf.PolicyOutcomeAsk {
		t.Errorf("an empty policy section must not grant: %+v", empty.Policy)
	}
	explicit := mustDecodeConfig(t, []byte("[system]\nroot = \"/w\"\n[policy.integration]\nrequired_checks = "+
		"[\"test\"]\n"+
		"[[policy.rules]]\nnamespace = \"repository\"\noutcome = \"allow\"\naction = \"read\"\nresource = "+
		"\"docs/*\"\n"))
	if len(explicit.Policy.Rules) != 1 || explicit.Policy.Rules[0].Outcome != leaf.PolicyOutcomeAllow ||
		explicit.Policy.Integration.RequiredChecks[0] != "test" {
		t.Errorf("an explicit rule must be kept as written: %+v", explicit.Policy)
	}
	for name, doc := range map[string]string{
		"operator default allow": "[policy]\ndefault_outcome = \"allow\"\n",
		"bad outcome": "[[policy.rules]]\nnamespace = \"repository\"\noutcome = \"permit\"\naction = " +
			"\"read\"\nresource = \"x\"\n",
		"bad namespace": "[[policy.rules]]\nnamespace = \"global\"\noutcome = \"deny\"\naction = " +
			"\"read\"\nresource = \"x\"\n",
		"bad action": "[[policy.rules]]\nnamespace = \"security\"\noutcome = \"deny\"\naction = " +
			"\"fly\"\nresource = \"x\"\n",
		"empty resource": "[[policy.rules]]\nnamespace = \"security\"\noutcome = \"deny\"\naction = " +
			"\"read\"\nresource = \"\"\n",
		"unknown rule key": "[[policy.rules]]\nnamespace = \"security\"\noutcome = \"deny\"\naction = " +
			"\"read\"\nresource = \"x\"\nbypass = true\n",
		"unknown policy key": "[policy]\nallow_all = true\n",
	} {
		if _, err := DecodeConfig([]byte("[system]\nroot = \"/w\"\n"+doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}

func TestPersistedPolicyNeverGrantsByDefault(t *testing.T) {
	t.Parallel()

	doc := `{"schema_version":1,"policy_id":"pol-1","digest":"` + specDigest + `","default_outcome":"ask",` +
		`"rules":[{"namespace":"integration","outcome":"ask","action":"integrate","resource":"main"}],` +
		`"integration":{"required_checks":["test","lint"]}}`
	policy, err := DecodePolicy([]byte(doc), DefaultLimits())
	if err != nil || policy.PolicyID != "pol-1" || policy.Integration.RequiredChecks[1] != "lint" {
		t.Fatalf("policy: %v %+v", err, policy)
	}
	for name, bad := range map[string]string{
		"default allow":   strings.Replace(doc, `"default_outcome":"ask"`, `"default_outcome":"allow"`, 1),
		"missing default": strings.Replace(doc, `"default_outcome":"ask",`, ``, 1),
		"missing digest":  strings.Replace(doc, `"digest":"`+specDigest+`",`, ``, 1),
		"missing id":      strings.Replace(doc, `"policy_id":"pol-1",`, ``, 1),
		"bad check":       strings.Replace(doc, `"test"`, `""`, 1),
	} {
		if _, err := DecodePolicy([]byte(bad), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
	deny := strings.Replace(doc, `"ask","rules"`, `"deny","rules"`, 1)
	if got, err := DecodePolicy([]byte(deny), DefaultLimits()); err != nil ||
		got.DefaultOutcome != leaf.PolicyOutcomeDeny {
		t.Errorf("a deny default must decode: %v %+v", err, got)
	}
}

func TestImplementerViewHasNoHoldoutDigest(t *testing.T) {
	t.Parallel()

	run := mustDecodeRun(t, runJSON(""))
	visible, err := DecodeAcceptanceCriterion(
		[]byte(criterionJSON("c-visible", "WHEN asked THE SYSTEM SHALL answer", "visible", "")), DefaultLimits(),
	)
	if err != nil {
		t.Fatalf("visible: %v", err)
	}
	hidden, err := DecodeAcceptanceCriterion([]byte(criterionJSON("c-hidden", hiddenText, "hidden",
		`,"fixtures":["`+fixturePath+`"]`)), DefaultLimits())
	if err != nil {
		t.Fatalf("hidden: %v", err)
	}
	view := ProjectImplementerView(run, []AcceptanceCriterion{visible, hidden})
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal view: %v", err)
	}
	text := string(raw)
	for _, secret := range []string{hiddenText, "vault", fixturePath, specDigest} {
		if strings.Contains(text, secret) {
			t.Errorf("the implementer view leaks %q: %s", secret, text)
		}
	}
	if !strings.Contains(text, "c-hidden") || !strings.Contains(text, "WHEN asked THE SYSTEM SHALL answer") {
		t.Errorf("the view must keep the hidden reference and the visible text: %s", text)
	}
	want := `{"run_id":"run-1","request_id":"req-1",` +
		`"repository":{"id":"repo-1","base_ref":"main","base_sha":"` + specSHA + `"},` +
		`"working_branch":"feat/x","workflow_version":"1.0.0","criteria":[` +
		`{"id":"c-visible","hidden":false,"text":"WHEN asked THE SYSTEM SHALL answer",` +
		`"check_kind":"holdout_scenario"},{"id":"c-hidden","hidden":true}]}`
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal([]byte(want), &wantFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &gotFields); err != nil || !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("implementer payload = %s, want %s, error %v", raw, want, err)
	}
}

func TestRunDecodersHonorTheLimits(t *testing.T) {
	t.Parallel()

	_, err := DecodeRun([]byte(runJSON("")), Limits{MaxDocumentBytes: 64})
	var verr *ValidationError
	if !errors.As(err, &verr) || verr.Issues[0].Code != IssueLimitExceeded {
		t.Errorf("error = %v, want a limit_exceeded issue", err)
	}
}

func TestRunRequiresDeliverable(t *testing.T) {
	for _, kind := range []string{"code_change", "specification", "brief", "plan", "investigation"} {
		raw := runJSONWithFields(`,"deliverable":"` + kind + `"`)
		run := mustDecodeRun(t, raw)
		if string(run.Deliverable) != kind {
			t.Errorf("deliverable got %q, want %q", run.Deliverable, kind)
		}
	}
	for _, suffix := range []string{"", `,"deliverable":null`, `,"deliverable":""`, `,"deliverable":"patch"`} {
		_, err := DecodeRun([]byte(runJSONWithFields(suffix)), DefaultLimits())
		if err == nil || !strings.Contains(err.Error(), "deliverable") {
			t.Errorf("accepted invalid deliverable %s: %v", suffix, err)
		}
	}
}

func TestRunHierarchyLinks(t *testing.T) {
	t.Parallel()

	bare := mustDecodeRun(t, runJSON(""))
	if !bare.SpecificationID.IsAbsent() || !bare.PhaseID.IsAbsent() {
		t.Errorf("absent links = %+v", bare)
	}
	linked := mustDecodeRun(t, runJSON(`,"specification_id":"spec-1","phase_id":"phase-1"`))
	if linked.SpecificationID.Value != "spec-1" || linked.PhaseID.Value != "phase-1" {
		t.Errorf("links = %+v", linked)
	}
	specificationOnly := mustDecodeRun(t, runJSON(`,"specification_id":"spec-1"`))
	if specificationOnly.SpecificationID.Value != "spec-1" || !specificationOnly.PhaseID.IsAbsent() {
		t.Errorf("specification link = %+v", specificationOnly)
	}
	for name, suffix := range map[string]string{
		"null specification":          `,"specification_id":null`,
		"empty specification":         `,"specification_id":""`,
		"null phase":                  `,"specification_id":"spec-1","phase_id":null`,
		"empty phase":                 `,"specification_id":"spec-1","phase_id":""`,
		"phase without specification": `,"phase_id":"phase-1"`,
	} {
		if _, err := DecodeRun([]byte(runJSON(suffix)), DefaultLimits()); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
}
