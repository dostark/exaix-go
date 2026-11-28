package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func phaseJSON(extra string) string {
	return `{"schema_version":1,"phase_id":"phase-1","specification_id":"spec-1",` +
		`"specification_digest":"` + specificationRevisionDigest + `","depends_on":["phase-0"],` +
		`"owner":"user-1","parent_request_id":"req-1"` + extra + `}`
}

func mustDecodePhase(t *testing.T, doc string) Phase {
	t.Helper()
	phase, err := DecodePhase([]byte(doc), DefaultLimits())
	if err != nil {
		t.Fatalf("decode phase: %v", err)
	}
	return phase
}

func TestPhaseStrictDecode(t *testing.T) {
	t.Parallel()

	decoder, ok := Decoders()["factory.Phase"]
	if !ok {
		t.Fatal("the registry has no factory.Phase decoder")
	}
	decoded, err := decoder([]byte(phaseJSON("")), DefaultLimits())
	if err != nil {
		t.Fatalf("registry decode: %v", err)
	}
	if _, ok := decoded.(Phase); !ok {
		t.Fatalf("registry returned %T, want schemas.Phase", decoded)
	}
	minimal := mustDecodePhase(t, phaseJSON(""))
	if minimal.PhaseID != "phase-1" || minimal.SpecificationID != "spec-1" ||
		minimal.Owner != "user-1" || minimal.ParentRequestID != "req-1" {
		t.Errorf("identity fields = %+v", minimal)
	}
	if !slices.Equal(minimal.DependsOn, []leaf.PhaseID{"phase-0"}) || !minimal.DesignRefs.IsAbsent() {
		t.Errorf("links = %+v", minimal)
	}
	withRefs := mustDecodePhase(t, phaseJSON(`,"design_refs":["ADR-1","design@1.2.0"]`))
	if !slices.Equal(withRefs.DesignRefs.Value, []string{"ADR-1", "design@1.2.0"}) {
		t.Errorf("design refs = %+v", withRefs.DesignRefs)
	}

	digestField := `"specification_digest":"` + specificationRevisionDigest + `"`
	replaced := func(name, old, fresh, path string) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			_, err := DecodePhase([]byte(strings.Replace(phaseJSON(""), old, fresh, 1)), DefaultLimits())
			if err == nil || !strings.Contains(err.Error(), path) {
				t.Errorf("accepted %s: %v", name, err)
			}
		})
	}
	for _, test := range []struct {
		name, old, fresh, path string
	}{
		{"no version", `"schema_version":1,`, ``, "schema_version"},
		{"bad version", `"schema_version":1`, `"schema_version":2`, "schema_version"},
		{"no phase", `"phase_id":"phase-1",`, ``, "phase_id"},
		{"null phase", `"phase_id":"phase-1"`, `"phase_id":null`, "phase_id"},
		{"no specification", `"specification_id":"spec-1",`, ``, "specification_id"},
		{"null specification", `"specification_id":"spec-1"`, `"specification_id":null`, "specification_id"},
		{"no digest", digestField + `,`, ``, "specification_digest"},
		{"short digest", digestField, `"specification_digest":"short"`, "specification_digest"},
		{"no dependencies", `"depends_on":["phase-0"],`, ``, "depends_on"},
		{"null dependencies", `"depends_on":["phase-0"]`, `"depends_on":null`, "depends_on"},
		{"duplicate dependency", `"depends_on":["phase-0"]`, `"depends_on":["phase-0","phase-0"]`, "depends_on"},
		{"self link", `"depends_on":["phase-0"]`, `"depends_on":["phase-1"]`, "depends_on"},
		{"no owner", `"owner":"user-1",`, ``, "owner"},
		{"null owner", `"owner":"user-1"`, `"owner":null`, "owner"},
		{"no parent", `"parent_request_id":"req-1"`, `"parent_request_id":null`, "parent_request_id"},
		{"null refs", `"parent_request_id":"req-1"`, `"parent_request_id":"req-1","design_refs":null`, "design_refs"},
		{"unknown key", `"owner":`, `"admin":true,"owner":`, "admin"},
	} {
		replaced(test.name, test.old, test.fresh, test.path)
	}
	t.Run("duplicate key", func(t *testing.T) {
		t.Parallel()
		doc := strings.Replace(phaseJSON(""), `"owner":`, `"owner":"dup","owner":`, 1)
		if _, err := DecodePhase([]byte(doc), DefaultLimits()); err == nil {
			t.Error("accepted a duplicate key")
		}
	})
}
