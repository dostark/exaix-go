package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	specificationRevisionDigest = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	specificationDecisionEntry  = `{"key":"d-1","status":"fact","text":"a fact"}`
	specificationScopeEntry     = `"scope":{"includes":["a"],"excludes":[]},`
	specificationCriterionEntry = `"criterion_ids":["c-1"]`
)

func specificationJSON(extra string) string {
	return `{"schema_version":1,"specification_id":"spec-1","request_id":"req-1",` +
		`"problem":"the problem",` + specificationScopeEntry +
		`"decisions":[` + specificationDecisionEntry + `],` + specificationCriterionEntry + extra + `}`
}

func mustDecodeSpecification(t *testing.T, doc string) Specification {
	t.Helper()
	specification, err := DecodeSpecification([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode specification: %v", err)
	}
	return specification
}

func TestSpecificationStrictDecode(t *testing.T) {
	t.Parallel()

	decoder, ok := Decoders()["factory.Specification"]
	if !ok {
		t.Fatal("the registry has no factory.Specification decoder")
	}
	decoded, err := decoder([]byte(specificationJSON("")), DefaultLimits())
	if err != nil {
		t.Fatalf("registry decode: %v", err)
	}
	if _, ok := decoded.(Specification); !ok {
		t.Fatalf("registry returned %T, want schemas.Specification", decoded)
	}
	assertMinimalSpecification(t, mustDecodeSpecification(t, specificationJSON("")))

	revision := specificationJSON(`,"supersedes_digest":"` + specificationRevisionDigest + `",` +
		`"adr_candidates":["ADR-1"]`)
	decodedRevision := mustDecodeSpecification(t, revision)
	if decodedRevision.SupersedesDigest.Value != specificationRevisionDigest {
		t.Errorf("supersedes = %+v", decodedRevision.SupersedesDigest)
	}
	if !slices.Equal(decodedRevision.ADRCandidates.Value, []string{"ADR-1"}) {
		t.Errorf("adr candidates = %+v", decodedRevision.ADRCandidates)
	}
}

func assertMinimalSpecification(t *testing.T, specification Specification) {
	t.Helper()
	if specification.SpecificationID != "spec-1" || specification.RequestID != "req-1" ||
		specification.Problem != "the problem" {
		t.Errorf("identity fields = %+v", specification)
	}
	if !slices.Equal(specification.Scope.Includes, []string{"a"}) || len(specification.Scope.Excludes) != 0 {
		t.Errorf("scope = %+v", specification.Scope)
	}
	if len(specification.Decisions) != 1 || specification.Decisions[0].Key != "d-1" ||
		specification.Decisions[0].Status != SpecificationDecisionFact ||
		specification.Decisions[0].Text != "a fact" {
		t.Errorf("decisions = %+v", specification.Decisions)
	}
	if !slices.Equal(specification.CriterionIDs, []leaf.CriterionID{"c-1"}) {
		t.Errorf("criterion ids = %v", specification.CriterionIDs)
	}
	if !specification.SupersedesDigest.IsAbsent() || !specification.ADRCandidates.IsAbsent() {
		t.Errorf("optional fields are present: %+v", specification)
	}
}

type specificationRejection struct {
	name string
	doc  string
	path string
}

func TestSpecificationStrictDecodeRejects(t *testing.T) {
	t.Parallel()

	for _, test := range specificationRejections() {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodeSpecification([]byte(test.doc), DefaultLimits())
			if err == nil {
				t.Fatalf("decoded an invalid specification: %s", test.doc)
			}
			if test.path != "" && !strings.Contains(err.Error(), test.path) {
				t.Errorf("error %q does not name %q", err, test.path)
			}
		})
	}
}

func specificationRejections() []specificationRejection {
	decisions := `"decisions":[` + specificationDecisionEntry + `]`
	scopeless := strings.TrimSuffix(specificationScopeEntry, ",")
	replaced := func(name, old, fresh, path string) specificationRejection {
		return specificationRejection{
			name: name, doc: strings.Replace(specificationJSON(""), old, fresh, 1), path: path,
		}
	}
	return []specificationRejection{
		replaced("no version", `"schema_version":1,`, ``, "schema_version"),
		replaced("bad version", `"schema_version":1`, `"schema_version":2`, "schema_version"),
		replaced("no specification", `"specification_id":"spec-1",`, ``, "specification_id"),
		replaced("null specification", `"specification_id":"spec-1"`, `"specification_id":null`, "specification_id"),
		replaced("no request", `"request_id":"req-1",`, ``, "request_id"),
		replaced("null request", `"request_id":"req-1"`, `"request_id":null`, "request_id"),
		replaced("no problem", `"problem":"the problem",`, ``, "problem"),
		replaced("null problem", `"problem":"the problem"`, `"problem":null`, "problem"),
		replaced("empty problem", `"problem":"the problem"`, `"problem":""`, "problem"),
		replaced("no scope", specificationScopeEntry, ``, "scope"),
		replaced("null scope", scopeless, `"scope":null`, "scope"),
		replaced("scope unknown key", specificationScopeEntry,
			`"scope":{"includes":[],"excludes":[],"goal":"x"},`, "scope"),
		replaced("no decisions", decisions+`,`, ``, "decisions"),
		replaced("null decisions", decisions, `"decisions":null`, "decisions"),
		replaced("no criterion ids", `,`+specificationCriterionEntry, ``, "criterion_ids"),
		replaced("null criterion ids", specificationCriterionEntry, `"criterion_ids":null`, "criterion_ids"),
		replaced("empty criterion ids", specificationCriterionEntry, `"criterion_ids":[]`, "criterion_ids"),
		replaced("unknown key", `"problem":`, `"admin":true,"problem":`, "admin"),
		replaced("duplicate key", `"problem":`, `"problem":"duplicate","problem":`, ""),
		replaced("bad status", `"status":"fact"`, `"status":"guess"`, "status"),
		replaced("decision without text", `,"text":"a fact"`, ``, "text"),
		replaced("duplicate decision keys", specificationDecisionEntry,
			specificationDecisionEntry+`,{"key":"d-1","status":"decision","text":"other"}`, "decisions"),
		replaced("duplicate criterion ids", specificationCriterionEntry,
			`"criterion_ids":["c-1","c-1"]`, "criterion_ids"),
		replaced("null supersedes", specificationCriterionEntry,
			`"supersedes_digest":null,`+specificationCriterionEntry, "supersedes_digest"),
		replaced("bad supersedes", specificationCriterionEntry,
			`"supersedes_digest":"short",`+specificationCriterionEntry, "supersedes_digest"),
		replaced("null adr candidates", specificationCriterionEntry,
			`"adr_candidates":null,`+specificationCriterionEntry, "adr_candidates"),
	}
}
