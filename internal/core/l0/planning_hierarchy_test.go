package l0

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func hierarchyDigest(content string) leaf.Digest {
	sum := sha256.Sum256([]byte(content))
	return leaf.Digest(hex.EncodeToString(sum[:]))
}

func hierarchyRevision(
	specificationID, requestID string, previous leaf.Digest, content string,
) SpecificationRevision {
	raw := `{"schema_version":1,"specification_id":"` + specificationID + `","request_id":"` +
		requestID + `","problem":"` + content + `","scope":{"includes":[],"excludes":[]},` +
		`"decisions":[],"criterion_ids":["c-1"]`
	if previous != "" {
		raw += `,"supersedes_digest":"` + string(previous) + `"`
	}
	raw += `}`
	specification, err := schemas.DecodeSpecification([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		panic(err)
	}
	return SpecificationRevision{
		Content: []byte(raw), ContentDigest: hierarchyDigest(raw), Specification: specification,
	}
}

func TestResolveSpecificationHead(t *testing.T) {
	t.Parallel()

	root := hierarchyRevision("spec-1", "req-1", "", "root")
	second := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "second")
	third := hierarchyRevision("spec-1", "req-1", second.ContentDigest, "third")
	head, err := ResolveSpecificationHead([]SpecificationRevision{root, second, third})
	if err != nil || head.Problem != "third" {
		t.Fatalf("head = %+v, %v", head, err)
	}
	head, err = ResolveSpecificationHead([]SpecificationRevision{third, root, second})
	if err != nil || head.Problem != "third" {
		t.Fatalf("unordered head = %+v, %v", head, err)
	}

	fork := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "fork")
	otherRoot := hierarchyRevision("spec-2", "req-1", "", "other root")
	otherRequest := hierarchyRevision("spec-1", "req-2", root.ContentDigest, "other request")
	cycle := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "cycle")
	cyclicRoot := hierarchyRevision("spec-1", "req-1", cycle.ContentDigest, "cyclic root")
	missing := hierarchyRevision("spec-1", "req-1", hierarchyDigest("absent"), "missing")
	selfLink := hierarchyRevision("spec-1", "req-1", "", "self")
	selfLink.Specification.SupersedesDigest = schemas.Set(selfLink.ContentDigest)
	mismatched := hierarchyRevision("spec-1", "req-1", root.ContentDigest, "mismatched")
	mismatched.ContentDigest = hierarchyDigest("changed")

	for _, test := range []struct {
		name      string
		revisions []SpecificationRevision
		want      error
	}{
		{"empty batch", nil, ErrSpecificationHistory},
		{"too many", make([]SpecificationRevision, schemas.MaxCollectionEntries+1), ErrSpecificationHistory},
		{"mixed specification", []SpecificationRevision{root, otherRoot}, ErrSpecificationHistory},
		{"mixed request", []SpecificationRevision{root, otherRequest}, ErrSpecificationHistory},
		{"fork", []SpecificationRevision{root, second, fork}, ErrSpecificationHistory},
		{"multiple roots", []SpecificationRevision{
			root, second, hierarchyRevision("spec-1", "req-1", "", "second root"),
		}, ErrSpecificationHistory},
		{"missing link", []SpecificationRevision{root, missing}, ErrSpecificationHistory},
		{"cycle", []SpecificationRevision{cycle, cyclicRoot}, ErrSpecificationHistory},
		{"self link", []SpecificationRevision{selfLink}, ErrSpecificationHistory},
		{"duplicate revision", []SpecificationRevision{root, second, second}, ErrSpecificationHistory},
		{"digest mismatch", []SpecificationRevision{root, mismatched}, ErrSpecificationDigestMismatch},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			head, err := ResolveSpecificationHead(test.revisions)
			if !errors.Is(err, test.want) || head.SpecificationID != "" {
				t.Fatalf("head = %+v, error = %v, want %v", head, err, test.want)
			}
		})
	}
}

func hierarchyPhase(id string, dependencies ...string) schemas.Phase {
	phase := schemas.Phase{
		PhaseID: leaf.PhaseID(id), SpecificationID: "spec-1",
		SpecificationDigest: testDigest, Owner: "user-1", ParentRequestID: "req-1",
	}
	for _, dependency := range dependencies {
		phase.DependsOn = append(phase.DependsOn, leaf.PhaseID(dependency))
	}
	return phase
}

func TestOrderPhases(t *testing.T) {
	t.Parallel()

	diamond := []schemas.Phase{
		hierarchyPhase("a"), hierarchyPhase("b", "a"), hierarchyPhase("c", "a"),
		hierarchyPhase("d", "b", "c"),
	}
	order, err := OrderPhases(diamond)
	if err != nil || !slices.Equal(order, []leaf.PhaseID{"a", "b", "c", "d"}) {
		t.Fatalf("diamond order = %v, %v", order, err)
	}
	tie, err := OrderPhases([]schemas.Phase{hierarchyPhase("z"), hierarchyPhase("m")})
	if err != nil || !slices.Equal(tie, []leaf.PhaseID{"m", "z"}) {
		t.Errorf("tie order = %v, %v, want byte order", tie, err)
	}

	mixed := diamond
	mixed[0].SpecificationID = "spec-2"
	for name, phases := range map[string][]schemas.Phase{
		"empty":               nil,
		"too many":            make([]schemas.Phase, schemas.MaxCollectionEntries+1),
		"mixed specification": mixed,
		"duplicate phase":     {hierarchyPhase("a"), hierarchyPhase("a")},
		"duplicate dependency": {
			hierarchyPhase("a"), hierarchyPhase("b", "a", "a"),
		},
		"missing endpoint": {hierarchyPhase("a", "absent")},
		"self link":        {hierarchyPhase("a", "a")},
		"cycle":            {hierarchyPhase("a", "b"), hierarchyPhase("b", "a")},
	} {
		if _, err := OrderPhases(phases); !errors.Is(err, ErrPhaseOrder) {
			t.Errorf("%s: %v, want no order", name, err)
		}
	}
}

func TestPhasePlanIsStale(t *testing.T) {
	t.Parallel()

	phase := hierarchyPhase("a")
	stale, err := PhasePlanIsStale(phase, "spec-1", testDigest)
	if err != nil || stale {
		t.Errorf("equal head: stale=%v, %v", stale, err)
	}
	stale, err = PhasePlanIsStale(phase, "spec-1", testOtherDigest)
	if err != nil || !stale {
		t.Errorf("other head: stale=%v, %v", stale, err)
	}
	phase.SpecificationDigest = "short"
	if _, err := PhasePlanIsStale(phase, "spec-1", testDigest); err == nil {
		t.Error("accepted an invalid phase digest")
	}
	if _, err := PhasePlanIsStale(hierarchyPhase("a"), "spec-1", "short"); err == nil {
		t.Error("accepted an invalid head digest")
	}
	if _, err := PhasePlanIsStale(hierarchyPhase("a"), "spec-2", testDigest); err == nil {
		t.Error("accepted a head of another specification")
	}
}

func FuzzOrderPhases(f *testing.F) {
	f.Add([]byte{1, 0, 1, 2, 3, 0})
	f.Add([]byte{0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		phases := fuzzPhases(data)
		order, err := OrderPhases(phases)
		if err != nil {
			return
		}
		assertFuzzOrder(t, phases, order)
	})
}

func fuzzPhases(data []byte) []schemas.Phase {
	phases := make([]schemas.Phase, 0, len(data))
	for index, link := range data {
		phase := hierarchyPhase(fmt.Sprintf("p%04d", index))
		if link%2 == 1 && index > 0 {
			target := int(link) % index
			phase.DependsOn = []leaf.PhaseID{leaf.PhaseID(fmt.Sprintf("p%04d", target))}
		}
		phases = append(phases, phase)
	}
	return phases
}

func assertFuzzOrder(t *testing.T, phases []schemas.Phase, order []leaf.PhaseID) {
	t.Helper()
	if len(order) != len(phases) {
		t.Fatalf("order has %d phases, want %d", len(order), len(phases))
	}
	position := make(map[leaf.PhaseID]int, len(order))
	for index, phaseID := range order {
		position[phaseID] = index
	}
	for _, phase := range phases {
		if _, found := position[phase.PhaseID]; !found {
			t.Fatalf("phase %q is missing from the order", phase.PhaseID)
		}
		for _, dependency := range phase.DependsOn {
			if position[dependency] >= position[phase.PhaseID] {
				t.Fatalf("%q precedes its dependency %q", phase.PhaseID, dependency)
			}
		}
	}
}

func TestResolveSpecificationHeadRejectsMismatchedStruct(t *testing.T) {
	t.Parallel()
	revision := hierarchyRevision("spec-1", "req-1", "", "root")
	revision.Specification.Problem = "another problem"
	if _, err := ResolveSpecificationHead([]SpecificationRevision{revision}); !errors.Is(err, ErrSpecificationHistory) {
		t.Errorf("got %v, want a struct and content mismatch", err)
	}
}
