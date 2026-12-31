package schemas

import (
	"bytes"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const testControlPlanSubtask = `{"id":"s1","tier":"workhorse",` +
	`"owned_globs":["internal/foo/**"],"goal":"Implement it"}`

const testControlPlanEnvelope = `{"schema_version":1,"outcome":"code_delivery","summary":"Add the feature.",` +
	`"criteria":["C1: feature works"],"subtasks":[` + testControlPlanSubtask + `]}`

const testControlEscalationQuestion = `{"id":"q1","prompt":"Which mode?","kind":"single_select","options":["a","b"]}`

const testControlEscalationEnvelope = `{"schema_version":1,"reason":"ambiguity","questions":[` +
	testControlEscalationQuestion + `]}`

const testControlStepOutcomeEnvelope = `{"schema_version":1,"status":"ok","summary":"Done.",` +
	`"artifact_paths":["src/a.go"],"discoveries":["found it"],"requested_dependencies":[]}`

func planEnvelopeDecodeError(raw []byte) error {
	_, err := DecodePlanEnvelope(raw)
	return err
}

func escalationEnvelopeDecodeError(raw []byte) error {
	_, err := DecodeEscalationEnvelope(raw)
	return err
}

func stepOutcomeEnvelopeDecodeError(raw []byte) error {
	_, err := DecodeStepOutcomeEnvelope(raw)
	return err
}

type controlEnvelopeCase struct {
	name   string
	decode func([]byte) (any, error)
	doc    string
}

func controlEnvelopeCases() []controlEnvelopeCase {
	return []controlEnvelopeCase{
		{
			name: "plan envelope",
			decode: func(raw []byte) (any, error) {
				return DecodePlanEnvelope(raw)
			},
			doc: testControlPlanEnvelope,
		},
		{
			name: "escalation envelope",
			decode: func(raw []byte) (any, error) {
				return DecodeEscalationEnvelope(raw)
			},
			doc: testControlEscalationEnvelope,
		},
		{
			name: "step outcome envelope",
			decode: func(raw []byte) (any, error) {
				return DecodeStepOutcomeEnvelope(raw)
			},
			doc: testControlStepOutcomeEnvelope,
		},
	}
}

func TestPlanEnvelopeDecodeStrictly(t *testing.T) {
	t.Parallel()
	plan, err := DecodePlanEnvelope([]byte(testControlPlanEnvelope))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope: %v", err)
	}
	if plan.SchemaVersion != 1 || plan.Outcome != PlanEnvelopeOutcomeCodeDelivery ||
		plan.Summary != "Add the feature." || len(plan.Criteria) != 1 ||
		len(plan.Subtasks) != 1 || plan.Subtasks[0].Tier != PlanSubtaskTierWorkhorse {
		t.Fatalf("decoded plan envelope = %+v", plan)
	}
}

func TestEscalationEnvelopeDecodeStrictly(t *testing.T) {
	t.Parallel()
	escalation, err := DecodeEscalationEnvelope([]byte(testControlEscalationEnvelope))
	if err != nil {
		t.Fatalf("DecodeEscalationEnvelope: %v", err)
	}
	if escalation.SchemaVersion != 1 || escalation.Reason != EscalationReasonAmbiguity ||
		len(escalation.Questions) != 1 || escalation.Questions[0].Kind != EscalationQuestionSingleSelect ||
		len(escalation.Questions[0].Options) != 2 {
		t.Fatalf("decoded escalation envelope = %+v", escalation)
	}
}

func TestStepOutcomeEnvelopeDecodeStrictly(t *testing.T) {
	t.Parallel()
	outcome, err := DecodeStepOutcomeEnvelope([]byte(testControlStepOutcomeEnvelope))
	if err != nil {
		t.Fatalf("DecodeStepOutcomeEnvelope: %v", err)
	}
	if outcome.SchemaVersion != 1 || outcome.Status != StepOutcomeStatusOK || outcome.Summary != "Done." ||
		len(outcome.ArtifactPaths) != 1 || len(outcome.Discoveries) != 1 ||
		outcome.RequestedDependencies == nil {
		t.Fatalf("decoded step outcome envelope = %+v", outcome)
	}
}

func TestControlEnvelopesRejectInvalidDocuments(t *testing.T) {
	t.Parallel()
	for _, tc := range controlEnvelopeCases() {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mutations := map[string]struct {
				doc  string
				code IssueCode
			}{
				"empty":         {"", IssueSyntaxError},
				"trailing data": {tc.doc + ` {}`, IssueSyntaxError},
				"array root":    {`[` + tc.doc + `]`, IssueInvalidType},
				"unknown key":   {strings.Replace(tc.doc, `{`, `{"extra":true,`, 1), IssueUnrecognizedKeys},
				"case variant": {
					strings.Replace(tc.doc, `"schema_version"`, `"Schema_Version"`, 1),
					IssueUnrecognizedKeys,
				},
				"missing version": {
					strings.Replace(tc.doc, `"schema_version":1,`, "", 1),
					IssueInvalidValue,
				},
				"wrong version": {
					strings.Replace(tc.doc, `"schema_version":1`, `"schema_version":2`, 1),
					IssueInvalidValue,
				},
				"oversized document": {
					strings.Repeat(" ", MaxControlEnvelopeBytes+1) + tc.doc, IssueLimitExceeded,
				},
			}
			for name, mutation := range mutations {
				t.Run(name, func(t *testing.T) {
					t.Parallel()
					_, decodeErr := tc.decode([]byte(mutation.doc))
					assertDecodeIssueCode(t, decodeErr, mutation.code)
				})
			}
		})
	}
}

func TestControlEnvelopesRejectMissingRequiredFields(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		decode func([]byte) error
		doc    string
		code   IssueCode
	}{
		"plan criteria": {
			planEnvelopeDecodeError,
			`{"schema_version":1,"outcome":"code_delivery","summary":"s","subtasks":[]}`,
			IssueInvalidType,
		},
		"plan subtasks": {
			planEnvelopeDecodeError,
			`{"schema_version":1,"outcome":"code_delivery","summary":"s","criteria":[]}`,
			IssueInvalidType,
		},
		"subtask owned_globs": {
			planEnvelopeDecodeError,
			`{"schema_version":1,"outcome":"code_delivery","summary":"s","criteria":[],` +
				`"subtasks":[{"id":"s1","tier":"fast","goal":"g"}]}`,
			IssueInvalidType,
		},
		"escalation questions": {
			escalationEnvelopeDecodeError,
			`{"schema_version":1,"reason":"ambiguity"}`,
			IssueInvalidType,
		},
		"question options": {
			escalationEnvelopeDecodeError,
			`{"schema_version":1,"reason":"ambiguity","questions":[` +
				`{"id":"q1","prompt":"p","kind":"free_text"}]}`,
			IssueInvalidType,
		},
		"step artifact_paths": {
			stepOutcomeEnvelopeDecodeError,
			`{"schema_version":1,"status":"ok","summary":"Done.",` +
				`"discoveries":[],"requested_dependencies":[]}`,
			IssueInvalidType,
		},
		"step discoveries": {
			stepOutcomeEnvelopeDecodeError,
			`{"schema_version":1,"status":"ok","summary":"Done.",` +
				`"artifact_paths":[],"requested_dependencies":[]}`,
			IssueInvalidType,
		},
		"step requested_dependencies": {
			stepOutcomeEnvelopeDecodeError,
			`{"schema_version":1,"status":"ok","summary":"Done.",` +
				`"artifact_paths":[],"discoveries":[]}`,
			IssueInvalidType,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertDecodeIssueCode(t, tc.decode([]byte(tc.doc)), tc.code)
		})
	}
}

func TestControlEnvelopesRejectArrayCaps(t *testing.T) {
	t.Parallel()
	planReplace := func(old, replacement string) string {
		return strings.Replace(testControlPlanEnvelope, old, replacement, 1)
	}
	escalationReplace := func(old, replacement string) string {
		return strings.Replace(testControlEscalationEnvelope, old, replacement, 1)
	}
	stepReplace := func(old, replacement string) string {
		return strings.Replace(testControlStepOutcomeEnvelope, old, replacement, 1)
	}
	cases := map[string]struct {
		decode func([]byte) error
		doc    string
	}{
		"plan criteria": {
			planEnvelopeDecodeError,
			planReplace(`"criteria":["C1: feature works"]`,
				`"criteria":`+repeatJSONItems("c", MaxPlanEnvelopeCriteria+1)),
		},
		"plan subtasks": {
			planEnvelopeDecodeError,
			planReplace(`"subtasks":[`+testControlPlanSubtask+`]`,
				`"subtasks":`+repeatPlanSubtasks(MaxPlanEnvelopeSubtasks+1)),
		},
		"plan owned_globs": {
			planEnvelopeDecodeError,
			planReplace(`"owned_globs":["internal/foo/**"]`,
				`"owned_globs":`+repeatJSONItems("a/**", MaxPlanEnvelopeGlobs+1)),
		},
		"escalation questions": {
			escalationEnvelopeDecodeError,
			escalationReplace(`"questions":[`+testControlEscalationQuestion+`]`,
				`"questions":`+repeatQuestions(MaxEscalationEnvelopeQuestions+1)),
		},
		"question options": {
			escalationEnvelopeDecodeError,
			escalationReplace(`"options":["a","b"]`,
				`"options":`+repeatJSONItems("o", MaxEscalationQuestionOptions+1)),
		},
		"step artifact_paths": {
			stepOutcomeEnvelopeDecodeError,
			stepReplace(`"artifact_paths":["src/a.go"]`,
				`"artifact_paths":`+repeatJSONItems("a.go", MaxStepOutcomeItems+1)),
		},
		"step discoveries": {
			stepOutcomeEnvelopeDecodeError,
			stepReplace(`"discoveries":["found it"]`,
				`"discoveries":`+repeatJSONItems("d", MaxStepOutcomeItems+1)),
		},
		"step requested_dependencies": {
			stepOutcomeEnvelopeDecodeError,
			stepReplace(`"requested_dependencies":[]`,
				`"requested_dependencies":`+repeatJSONItems("dep", MaxStepOutcomeItems+1)),
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			assertDecodeIssueCode(t, tc.decode([]byte(tc.doc)), IssueTooBig)
		})
	}
}

func TestPlanEnvelopeRejectsInvalidOwnedGlobs(t *testing.T) {
	t.Parallel()
	body := decodeTestControlPlan(t, testControlPlanBody)
	badGlobs := []string{
		"/etc/**", "../**", "src/../**", "C:/**", `src\**`, "src//**", "src/",
		".git/**", "src/.git/config", ".GIT/**",
	}
	for _, glob := range badGlobs {
		t.Run(glob, func(t *testing.T) {
			t.Parallel()
			doc := strings.Replace(testControlPlanEnvelope, `"internal/foo/**"`, strconv.Quote(glob), 1)
			assertDecodeIssueCode(t, planEnvelopeDecodeError([]byte(doc)), IssueInvalidString)
			envelope := PlanEnvelope{
				SchemaVersion: 1, Outcome: PlanEnvelopeOutcomeCodeDelivery, Summary: "Add.",
				Subtasks: []PlanSubtask{{
					ID: "s1", Tier: PlanSubtaskTierWorkhorse, OwnedGlobs: []string{glob}, Goal: "Implement",
				}},
			}
			if _, err := envelope.ToPlan(body); err == nil {
				t.Fatalf("ToPlan accepted owned_globs %q", glob)
			}
		})
	}
}

func TestPlanEnvelopeRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	replace := func(old, replacement string) string {
		return strings.Replace(testControlPlanEnvelope, old, replacement, 1)
	}
	cases := []string{
		replace(`"code_delivery"`, `"something_else"`),
		replace(`"workhorse"`, `"turbo"`),
		replace(`"Add the feature."`, `""`),
		replace(`"Add the feature."`, `"`+strings.Repeat("x", MaxControlEnvelopeTextChars+1)+`"`),
		replace(`"C1: feature works"`, `"`+strings.Repeat("x", MaxControlEnvelopeItemChars+1)+`"`),
		replace(`"Add the feature."`, `"line\nbreak"`),
		replace(`"Add the feature."`, `"bad\u0000text"`),
		replace(`"s1"`, `""`),
		replace(`"internal/foo/**"`, `"`+strings.Repeat("x", MaxControlEnvelopeItemChars+1)+`"`),
		replace(`"subtasks":[{`, `"subtasks":[{"id":"s1","tier":"fast","owned_globs":[],"goal":"dup"},{`),
		replace(`"goal":"Implement it"`, `"goal":"Implement it","unknown":1`),
	}
	for index, doc := range cases {
		if _, err := DecodePlanEnvelope([]byte(doc)); err == nil {
			t.Errorf("invalid plan envelope case %d was accepted", index)
		}
	}
}

func TestEscalationEnvelopeRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	replace := func(old, replacement string) string {
		return strings.Replace(testControlEscalationEnvelope, old, replacement, 1)
	}
	cases := []string{
		replace(`"ambiguity"`, `"panic"`),
		replace(`"single_select"`, `"slider"`),
		replace(`"Which mode?"`, `""`),
		replace(`"Which mode?"`, `"`+strings.Repeat("x", MaxControlEnvelopeItemChars+1)+`"`),
		replace(`"a"`, `"`+strings.Repeat("x", MaxControlEnvelopeItemChars+1)+`"`),
		replace(`"a"`, `"bad\u0000text"`),
		replace(`"id":"q1"`, `"id":"q1","unknown":1`),
	}
	for index, doc := range cases {
		if _, err := DecodeEscalationEnvelope([]byte(doc)); err == nil {
			t.Errorf("invalid escalation envelope case %d was accepted", index)
		}
	}
}

func TestStepOutcomeEnvelopeRejectsInvalidValues(t *testing.T) {
	t.Parallel()
	replace := func(old, replacement string) string {
		return strings.Replace(testControlStepOutcomeEnvelope, old, replacement, 1)
	}
	cases := []string{
		replace(`"ok"`, `"done"`),
		replace(`"Done."`, `""`),
		replace(`"Done."`, `"`+strings.Repeat("x", MaxControlEnvelopeTextChars+1)+`"`),
		replace(`"Done."`, `"bad\u0000text"`),
		replace(`"src/a.go"`, `"/etc/passwd"`),
		replace(`"src/a.go"`, `"src/../secret.go"`),
		replace(`"src/a.go"`, `"src\\main.go"`),
		replace(`"src/a.go"`, `".git/config"`),
		replace(`"found it"`, `"`+strings.Repeat("x", MaxControlEnvelopeItemChars+1)+`"`),
		replace(`"summary":"Done.",`, `"summary":"Done.","unknown":1,`),
	}
	for index, doc := range cases {
		if _, err := DecodeStepOutcomeEnvelope([]byte(doc)); err == nil {
			t.Errorf("invalid step outcome envelope case %d was accepted", index)
		}
	}
}

func TestEscalationEnvelopeRejectsDuplicateQuestionIDs(t *testing.T) {
	t.Parallel()
	const duplicate = `{"schema_version":1,"reason":"ambiguity","questions":[` +
		testControlEscalationQuestion + `,` + testControlEscalationQuestion + `]}`
	assertDecodeIssueAt(t, escalationEnvelopeDecodeError([]byte(duplicate)), IssueInvalidValue, "questions[1].id")
	envelope, err := DecodeEscalationEnvelope([]byte(testControlEscalationEnvelope))
	if err != nil {
		t.Fatalf("DecodeEscalationEnvelope: %v", err)
	}
	envelope.Questions = append(envelope.Questions, envelope.Questions[0])
	input := EscalationEnvelopeInput{
		EscalationID: leaf.EscalationID("esc-1"), RunID: leaf.RunID("run-1"),
		RequiredDecision: RequiredDecision{
			Gate: leaf.DecisionGatePlan, DecisionID: Set(leaf.DecisionID("dec-1")),
		},
		Context: "the request is ambiguous",
	}
	_, err = envelope.ToEscalation(input)
	assertDecodeIssueAt(t, err, IssueInvalidValue, "questions[1].id")
}

func assertDecodeIssueAt(t *testing.T, err error, code IssueCode, path string) {
	t.Helper()
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok || len(verr.Issues) == 0 {
		t.Fatalf("got %v, want a ValidationError with code %q at %q", err, code, path)
	}
	for _, issue := range verr.Issues {
		if issue.Code == code && issue.Path.String() == path {
			return
		}
	}
	t.Fatalf("got issues %+v, want code %q at %q", verr.Issues, code, path)
}

func assertDecodeIssueCode(t *testing.T, err error, code IssueCode) {
	t.Helper()
	verr, ok := errors.AsType[*ValidationError](err)
	if !ok || len(verr.Issues) == 0 {
		t.Fatalf("got %v, want a ValidationError with code %q", err, code)
	}
	for _, issue := range verr.Issues {
		if issue.Code == code {
			return
		}
	}
	t.Fatalf("got issues %+v, want code %q", verr.Issues, code)
}

func repeatJSONItems(item string, count int) string {
	items := make([]string, count)
	for index := range items {
		items[index] = `"` + item + `"`
	}
	return `[` + strings.Join(items, ",") + `]`
}

func repeatPlanSubtasks(count int) string {
	items := make([]string, count)
	for index := range items {
		items[index] = `{"id":"s` + strconv.Itoa(index+1) +
			`","tier":"fast","owned_globs":[],"goal":"g"}`
	}
	return `[` + strings.Join(items, ",") + `]`
}

func repeatQuestions(count int) string {
	items := make([]string, count)
	for index := range items {
		items[index] = `{"id":"q` + strconv.Itoa(index+1) +
			`","prompt":"p","kind":"free_text","options":[]}`
	}
	return `[` + strings.Join(items, ",") + `]`
}

const testControlPlanBody = `{"title":"Feature","description":"Add the feature.",` +
	`"steps":[{"step":1,"title":"Implement","description":"Implement it.",` +
	`"actions":[{"tool":"write_file","params":{"path":"src/a.go","content":"package a"}}],` +
	`"successCriteria":["C1: feature works"]}]}`

func decodeTestControlPlan(t *testing.T, raw string) Plan {
	t.Helper()
	plan, err := DecodePlan([]byte(raw), DefaultLimits())
	if err != nil {
		t.Fatalf("DecodePlan: %v", err)
	}
	return plan
}

func encodeTestControlPlan(t *testing.T, plan Plan) []byte {
	t.Helper()
	raw, err := EncodePlan(plan)
	if err != nil {
		t.Fatalf("EncodePlan: %v", err)
	}
	return raw
}

func TestPlanEnvelopeToPlanPreservesBody(t *testing.T) {
	t.Parallel()
	body := decodeTestControlPlan(t, testControlPlanBody)
	before := encodeTestControlPlan(t, body)
	envelope, err := DecodePlanEnvelope([]byte(testControlPlanEnvelope))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope: %v", err)
	}
	converted, err := envelope.ToPlan(body)
	if err != nil {
		t.Fatalf("ToPlan: %v", err)
	}
	if after := encodeTestControlPlan(t, converted); !bytes.Equal(before, after) {
		t.Fatalf("conversion changed executable plan bytes:\nbefore %s\nafter  %s", before, after)
	}
}

func TestPlanToEnvelopeRoundTripPreservesBody(t *testing.T) {
	t.Parallel()
	body := decodeTestControlPlan(t, testControlPlanBody)
	before := encodeTestControlPlan(t, body)
	derived, err := PlanToEnvelope(body)
	if err != nil {
		t.Fatalf("PlanToEnvelope: %v", err)
	}
	if derived.Outcome != PlanEnvelopeOutcomeCodeDelivery || derived.Summary != "Add the feature." ||
		len(derived.Criteria) != 1 || derived.Criteria[0] != "C1: feature works" || len(derived.Subtasks) != 1 {
		t.Fatalf("PlanToEnvelope = %+v", derived)
	}
	roundTrip, err := derived.ToPlan(body)
	if err != nil {
		t.Fatalf("derived ToPlan: %v", err)
	}
	if after := encodeTestControlPlan(t, roundTrip); !bytes.Equal(before, after) {
		t.Fatalf("round trip plan bytes changed:\nbefore %s\nafter  %s", before, after)
	}
}

func TestPlanEnvelopeConversionsRefuseDisagreement(t *testing.T) {
	t.Parallel()
	report := decodeTestControlPlan(t, `{"description":"Findings.","analysis":{"metrics":[]}}`)
	codeEnvelope, err := DecodePlanEnvelope([]byte(testControlPlanEnvelope))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope: %v", err)
	}
	if _, convErr := codeEnvelope.ToPlan(report); convErr == nil {
		t.Fatal("code_delivery accepted a plan without steps")
	}
	const nonCodeDoc = `{"schema_version":1,"outcome":"non_code_deliverable","summary":"Report.",` +
		`"criteria":["C1: findings"],"subtasks":[]}`
	planEnvelope, err := DecodePlanEnvelope([]byte(nonCodeDoc))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope non-code: %v", err)
	}
	if _, convErr := planEnvelope.ToPlan(report); convErr != nil {
		t.Fatalf("non_code_deliverable refused a report plan: %v", convErr)
	}
	body := decodeTestControlPlan(t, testControlPlanBody)
	if _, convErr := planEnvelope.ToPlan(body); convErr == nil {
		t.Fatal("non_code_deliverable accepted a plan with steps")
	}
	if _, convErr := PlanToEnvelope(report); convErr != nil {
		t.Fatalf("PlanToEnvelope report: %v", convErr)
	}
}

func TestPlanEnvelopeConversionsValidatePlanBody(t *testing.T) {
	t.Parallel()
	const nonCodeDoc = `{"schema_version":1,"outcome":"non_code_deliverable","summary":"Report.",` +
		`"criteria":["C1: findings"],"subtasks":[]}`
	nonCode, err := DecodePlanEnvelope([]byte(nonCodeDoc))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope non-code: %v", err)
	}
	for name, body := range map[string]Plan{
		"empty plan":             {},
		"report-less plan":       {Description: "Findings."},
		"steps-less report text": {Description: "Findings.", EstimatedDuration: Set("1h")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, convErr := nonCode.ToPlan(body); convErr == nil {
				t.Fatalf("non_code_deliverable accepted invalid plan body %+v", body)
			}
			if _, convErr := PlanToEnvelope(body); convErr == nil {
				t.Fatalf("PlanToEnvelope accepted invalid plan body %+v", body)
			}
		})
	}
}

func TestPlanEnvelopeConversionsRefuseClassificationMismatch(t *testing.T) {
	t.Parallel()
	body := decodeTestControlPlan(t, testControlPlanBody)
	report := decodeTestControlPlan(t, `{"description":"Findings.","analysis":{"metrics":[]}}`)
	codeMismatches := map[string]string{
		"unrelated criteria": strings.Replace(testControlPlanEnvelope,
			`"C1: feature works"`, `"C9: unrelated"`, 1),
		"missing criteria": strings.Replace(testControlPlanEnvelope,
			`"criteria":["C1: feature works"]`, `"criteria":[]`, 1),
		"unrelated subtask id": strings.Replace(testControlPlanEnvelope,
			`"id":"s1"`, `"id":"s2"`, 1),
		"missing subtask": strings.Replace(testControlPlanEnvelope,
			`"subtasks":[`+testControlPlanSubtask+`]`, `"subtasks":[]`, 1),
	}
	for name, doc := range codeMismatches {
		t.Run("code "+name, func(t *testing.T) {
			t.Parallel()
			envelope, err := DecodePlanEnvelope([]byte(doc))
			if err != nil {
				t.Fatalf("DecodePlanEnvelope: %v", err)
			}
			if _, convErr := envelope.ToPlan(body); convErr == nil {
				t.Fatalf("code_delivery accepted plan with %s", name)
			}
		})
	}
	const nonCodeWithSubtasks = `{"schema_version":1,"outcome":"non_code_deliverable","summary":"Report.",` +
		`"criteria":[],"subtasks":[` + testControlPlanSubtask + `]}`
	envelope, err := DecodePlanEnvelope([]byte(nonCodeWithSubtasks))
	if err != nil {
		t.Fatalf("DecodePlanEnvelope non-code with subtasks: %v", err)
	}
	if _, convErr := envelope.ToPlan(report); convErr == nil {
		t.Fatal("non_code_deliverable accepted subtasks on a report plan")
	}
}

func TestEscalationEnvelopeConversions(t *testing.T) {
	t.Parallel()
	escalationID := leaf.EscalationID("esc-1")
	runID := leaf.RunID("run-1")
	gate := leaf.DecisionGatePlan
	decisionID := leaf.DecisionID("dec-1")
	input := EscalationEnvelopeInput{
		EscalationID: escalationID, RunID: runID,
		RequiredDecision: RequiredDecision{Gate: gate, DecisionID: Set(decisionID)},
		Context:          "the request is ambiguous", NotDone: []string{"planning"},
	}
	wantKinds := map[EscalationReason]leaf.EscalationKind{
		EscalationReasonAmbiguity: leaf.EscalationKindInterviewRequired,
		EscalationReasonDrift:     leaf.EscalationKindBlocked,
		EscalationReasonPolicy:    leaf.EscalationKindApprovalRequired,
	}
	for reason, wantKind := range wantKinds {
		raw := strings.Replace(testControlEscalationEnvelope, `"ambiguity"`, `"`+string(reason)+`"`, 1)
		envelope, err := DecodeEscalationEnvelope([]byte(raw))
		if err != nil {
			t.Fatalf("DecodeEscalationEnvelope(%s): %v", reason, err)
		}
		result, err := envelope.ToEscalation(input)
		if err != nil {
			t.Fatalf("ToEscalation(%s): %v", reason, err)
		}
		if result.Escalation.Kind != wantKind || result.Escalation.RequiredDecision.Gate != gate ||
			result.Escalation.RequiredDecision.DecisionID.Value != decisionID ||
			result.Escalation.Context != input.Context || len(result.Escalation.Options) != 2 ||
			!reflect.DeepEqual(result.Questions, envelope.Questions) {
			t.Fatalf("converted escalation(%s) = %+v, questions = %+v", reason, result.Escalation, result.Questions)
		}
	}
	envelope, err := DecodeEscalationEnvelope([]byte(testControlEscalationEnvelope))
	if err != nil {
		t.Fatalf("DecodeEscalationEnvelope: %v", err)
	}
	missingDecision := input
	missingDecision.RequiredDecision.DecisionID = Absent[leaf.DecisionID]()
	if _, err := envelope.ToEscalation(missingDecision); err == nil {
		t.Fatal("interview_required accepted a missing decision ID")
	}
	badGate := input
	badGate.RequiredDecision.Gate = "unknown"
	if _, err := envelope.ToEscalation(badGate); err == nil {
		t.Fatal("conversion accepted an invalid gate")
	}
	emptyContext := input
	emptyContext.Context = ""
	if _, err := envelope.ToEscalation(emptyContext); err == nil {
		t.Fatal("conversion accepted an empty context")
	}
	badID := input
	badID.EscalationID = ""
	if _, err := envelope.ToEscalation(badID); err == nil {
		t.Fatal("conversion accepted an empty escalation ID")
	}
}

func TestStepOutcomeEnvelopeConversions(t *testing.T) {
	t.Parallel()
	result := StepAttemptResult{Outcome: "completed", Answer: "Done.", Files: []string{"src/a.go"}}
	terminal := StepTerminalResponse{Category: "completed"}
	ok, err := StepOutcomeFromAttempt(result, terminal)
	if err != nil {
		t.Fatalf("StepOutcomeFromAttempt ok: %v", err)
	}
	if ok.Status != StepOutcomeStatusOK || ok.Summary != "Done." ||
		!reflect.DeepEqual(ok.ArtifactPaths, result.Files) || len(ok.Discoveries) != 0 ||
		len(ok.RequestedDependencies) != 0 {
		t.Fatalf("ok outcome = %+v", ok)
	}
	cases := []struct {
		name     string
		result   StepAttemptResult
		terminal StepTerminalResponse
		want     StepOutcomeStatus
	}{
		{
			"failed attempt",
			StepAttemptResult{Outcome: "failed", Answer: "boom"},
			StepTerminalResponse{Category: "failed"},
			StepOutcomeStatusBlocked,
		},
		{
			"refused attempt",
			StepAttemptResult{Outcome: "completed", Answer: "refused"},
			StepTerminalResponse{Category: "refused"},
			StepOutcomeStatusBlocked,
		},
		{
			"quarantined attempt",
			StepAttemptResult{Outcome: "completed", Answer: "quarantined"},
			StepTerminalResponse{Category: "quarantined"},
			StepOutcomeStatusBlocked,
		},
		{
			"max iterations",
			StepAttemptResult{Outcome: "max_iterations_reached", Answer: "stopped"},
			StepTerminalResponse{Category: "completed"},
			StepOutcomeStatusBlocked,
		},
		{
			"dependency unavailable",
			StepAttemptResult{Outcome: "failed", Answer: "need dependency"},
			StepTerminalResponse{
				Category: "completed", Reason: "dependency_unavailable",
				RequestedDependencies: []string{"go"},
			},
			StepOutcomeStatusNeedsDependency,
		},
		{
			"needs dependency",
			StepAttemptResult{Outcome: "failed", Answer: "need dependency"},
			StepTerminalResponse{Category: "failed", Reason: "needs_dependency"},
			StepOutcomeStatusNeedsDependency,
		},
		{
			"quota handover",
			StepAttemptResult{Outcome: "failed", Answer: "quota"},
			StepTerminalResponse{Category: "failed", Reason: "quota_exceeded"},
			StepOutcomeStatusNeedsHandover,
		},
		{
			"provider calls per minute handover",
			StepAttemptResult{Outcome: "failed", Answer: "rate limited"},
			StepTerminalResponse{
				Category: "failed", Reason: string(leaf.ProviderCallsPerMinuteExceeded),
			},
			StepOutcomeStatusNeedsHandover,
		},
		{
			"provider tokens per hour handover",
			StepAttemptResult{Outcome: "failed", Answer: "rate limited"},
			StepTerminalResponse{
				Category: "failed", Reason: string(leaf.ProviderTokensPerHourExceeded),
			},
			StepOutcomeStatusNeedsHandover,
		},
		{
			"provider billing handover",
			StepAttemptResult{Outcome: "failed", Answer: "billing"},
			StepTerminalResponse{Category: "failed", Reason: string(leaf.ProviderBillingFailed)},
			StepOutcomeStatusNeedsHandover,
		},
		{
			"needs handover",
			StepAttemptResult{Outcome: "failed", Answer: "handover"},
			StepTerminalResponse{Category: "completed", Reason: "needs_handover"},
			StepOutcomeStatusNeedsHandover,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, convErr := StepOutcomeFromAttempt(tc.result, tc.terminal)
			if convErr != nil {
				t.Fatalf("StepOutcomeFromAttempt: %v", convErr)
			}
			if got.Status != tc.want || got.Summary == "" {
				t.Fatalf("outcome = %+v, want status %s", got, tc.want)
			}
			assertStepOutcomeRequestedDependencies(t, got, tc.terminal, tc.want)
		})
	}
}

func assertStepOutcomeRequestedDependencies(
	t *testing.T, got StepOutcomeEnvelope, terminal StepTerminalResponse, want StepOutcomeStatus,
) {
	t.Helper()
	if want != StepOutcomeStatusNeedsDependency {
		return
	}
	wantDeps := terminal.RequestedDependencies
	if wantDeps == nil {
		wantDeps = []string{}
	}
	if !reflect.DeepEqual(got.RequestedDependencies, wantDeps) {
		t.Fatalf("requested dependencies = %v, want %v", got.RequestedDependencies, wantDeps)
	}
}

func TestStepOutcomeEnvelopeConversionBoundsSummary(t *testing.T) {
	t.Parallel()
	longAnswer := strings.Repeat("x", MaxControlEnvelopeTextChars+50) + "\nmore"
	bounded, err := StepOutcomeFromAttempt(
		StepAttemptResult{Outcome: "completed", Answer: longAnswer},
		StepTerminalResponse{Category: "completed"},
	)
	if err != nil {
		t.Fatalf("bounded conversion: %v", err)
	}
	if runeLen(bounded.Summary) > MaxControlEnvelopeTextChars || strings.ContainsAny(bounded.Summary, "\n") {
		t.Fatalf("bounded summary length %d is not bounded plain text", runeLen(bounded.Summary))
	}
}

func TestStepOutcomeEnvelopeConversionRefusesInvalid(t *testing.T) {
	t.Parallel()
	tooManyFiles := make([]string, MaxStepOutcomeItems+1)
	for index := range tooManyFiles {
		tooManyFiles[index] = "src/file" + strconv.Itoa(index) + ".go"
	}
	tooManyDeps := make([]string, MaxStepOutcomeItems+1)
	for index := range tooManyDeps {
		tooManyDeps[index] = "dep" + strconv.Itoa(index)
	}
	for name, terminal := range map[string]StepTerminalResponse{
		"control dependency": {
			Category: "failed", Reason: "needs_dependency",
			RequestedDependencies: []string{"go\u0001"},
		},
		"blank dependency": {
			Category: "failed", Reason: "needs_dependency",
			RequestedDependencies: []string{""},
		},
		"too many dependencies": {
			Category: "failed", Reason: "needs_dependency",
			RequestedDependencies: tooManyDeps,
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, err := StepOutcomeFromAttempt(
				StepAttemptResult{Outcome: "failed"}, terminal,
			); err == nil {
				t.Fatal("StepOutcomeFromAttempt accepted an invalid requested dependency")
			}
		})
	}
	cases := map[string]struct {
		result   StepAttemptResult
		terminal StepTerminalResponse
	}{
		"unknown result outcome": {
			StepAttemptResult{Outcome: "unknown", Answer: "x"}, StepTerminalResponse{Category: "completed"},
		},
		"unknown category": {
			StepAttemptResult{Outcome: "completed", Answer: "x"}, StepTerminalResponse{Category: "lost"},
		},
		"invalid artifact path": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: []string{"../escape"}},
			StepTerminalResponse{Category: "completed"},
		},
		"too many artifact paths": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: tooManyFiles},
			StepTerminalResponse{Category: "completed"},
		},
		"artifact path over item cap": {
			StepAttemptResult{
				Outcome: "completed", Answer: "x",
				Files: []string{strings.Repeat("a", MaxControlEnvelopeItemChars+1)},
			},
			StepTerminalResponse{Category: "completed"},
		},
		"artifact path invalid utf8": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: []string{"src/\xff.go"}},
			StepTerminalResponse{Category: "completed"},
		},
		"artifact path format rune": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: []string{"src/a\u200b.go"}},
			StepTerminalResponse{Category: "completed"},
		},
		"artifact path line separator": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: []string{"src/a\u2028.go"}},
			StepTerminalResponse{Category: "completed"},
		},
		"artifact path git component": {
			StepAttemptResult{Outcome: "completed", Answer: "x", Files: []string{".git/config"}},
			StepTerminalResponse{Category: "completed"},
		},
		"invalid utf8 answer": {
			StepAttemptResult{Outcome: "completed", Answer: "bad\xff"}, StepTerminalResponse{Category: "completed"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if _, convErr := StepOutcomeFromAttempt(tc.result, tc.terminal); convErr == nil {
				t.Fatalf("%s was accepted", name)
			}
		})
	}
}

func runeLen(value string) int {
	return len([]rune(value))
}

func FuzzDecodeControlEnvelopes(f *testing.F) {
	f.Add([]byte(testControlPlanEnvelope))
	f.Add([]byte(testControlEscalationEnvelope))
	f.Add([]byte(testControlStepOutcomeEnvelope))
	f.Add([]byte("{}"))
	f.Add([]byte("{\"schema_version\":1,\"summary\":\"\\u0000\"}"))
	f.Add([]byte{0xff, 0xfe, '{'})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if plan, err := DecodePlanEnvelope(raw); err == nil && plan.SchemaVersion != 1 {
			t.Fatalf("plan envelope decoded with version %d", plan.SchemaVersion)
		}
		if escalation, err := DecodeEscalationEnvelope(raw); err == nil && escalation.SchemaVersion != 1 {
			t.Fatalf("escalation envelope decoded with version %d", escalation.SchemaVersion)
		}
		if outcome, err := DecodeStepOutcomeEnvelope(raw); err == nil && outcome.SchemaVersion != 1 {
			t.Fatalf("step outcome envelope decoded with version %d", outcome.SchemaVersion)
		}
	})
}
