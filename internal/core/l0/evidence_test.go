package l0

import (
	"errors"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	testBase = "base-1"
	testTree = "tree-1"
)

const (
	executable = leaf.EvidenceCheckExecutable
	holdout    = leaf.EvidenceCheckHoldoutScenario
	judged     = leaf.EvidenceCheckJudged
)

func criterion(id string, kind leaf.EvidenceCheckKind) schemas.AcceptanceCriterion {
	return schemas.AcceptanceCriterion{
		CriterionID: leaf.CriterionID(id), Text: "c", CheckKind: kind, Digest: testDigest,
	}
}

type recordSpec struct {
	id, criterion string
	kind          leaf.EvidenceCheckKind
	result        schemas.EvidenceResult
	base, tree    string
}

func record(spec recordSpec) schemas.Evidence {
	return schemas.Evidence{
		EvidenceID: leaf.EvidenceID(spec.id), RunID: testRunID, CriterionID: leaf.CriterionID(spec.criterion),
		CheckKind: spec.kind, TreeHash: spec.tree, ParentRevision: spec.base, Result: spec.result,
		VerifierSubjectID: "verifier-1",
	}
}

func passing(id, criterionID string, kind leaf.EvidenceCheckKind) schemas.Evidence {
	return record(recordSpec{
		id: id, criterion: criterionID, kind: kind, result: schemas.EvidenceResultPassed,
		base: testBase, tree: testTree,
	})
}

func boundTo(id, base, tree string) schemas.Evidence {
	return record(recordSpec{
		id: id, criterion: "c1", kind: executable, result: schemas.EvidenceResultPassed, base: base, tree: tree,
	})
}

func verify(
	t *testing.T, criteria []schemas.AcceptanceCriterion, evidence []schemas.Evidence,
) EvidenceVerdict {
	t.Helper()
	verdict, err := VerifyIntegrationEvidence(criteria, evidence, testBase, testTree)
	if err != nil {
		t.Fatalf("VerifyIntegrationEvidence: %v", err)
	}
	return verdict
}

func TestEvidenceMatchesExactBaseAndCandidateTree(t *testing.T) {
	criteria := []schemas.AcceptanceCriterion{
		criterion("c1", executable), criterion("c2", holdout), criterion("c3", judged),
	}
	evidence := []schemas.Evidence{
		passing("e1", "c1", executable), passing("e2", "c2", holdout), passing("e3", "c3", judged),
	}
	verdict := verify(t, criteria, evidence)
	if !verdict.Satisfied || len(verdict.Missing) != 0 || len(verdict.Stale) != 0 || verdict.JudgedOnly {
		t.Fatalf("got %+v", verdict)
	}
	extra := append(slices.Clone(evidence), passing("e4", "c1", executable))
	if !verify(t, criteria, extra).Satisfied {
		t.Error("a second passing record rejected the candidate")
	}
	unrelated := append(slices.Clone(evidence), record(recordSpec{
		id: "e5", criterion: "other", kind: executable, result: schemas.EvidenceResultPassed,
		base: "old-base", tree: "old-tree",
	}))
	if !verify(t, criteria, unrelated).Satisfied {
		t.Error("evidence of a criterion that is not required rejected the candidate")
	}
}

func TestEvidenceRejectsMissingFailedOrErroredCriteria(t *testing.T) {
	criteria := []schemas.AcceptanceCriterion{criterion("c1", executable), criterion("c2", executable)}
	withResult := func(result schemas.EvidenceResult) schemas.Evidence {
		return record(recordSpec{
			id: "e2", criterion: "c2", kind: executable, result: result, base: testBase, tree: testTree,
		})
	}
	first := passing("e1", "c1", executable)
	for name, evidence := range map[string][]schemas.Evidence{
		"no evidence":       nil,
		"one criterion":     {first},
		"a failed record":   {first, withResult(schemas.EvidenceResultFailed)},
		"an errored record": {first, withResult(schemas.EvidenceResultError)},
	} {
		if verdict := verify(t, criteria, evidence); verdict.Satisfied || len(verdict.Missing) == 0 {
			t.Errorf("%s: got %+v", name, verdict)
		}
	}
	missing := verify(t, criteria, []schemas.Evidence{first}).Missing
	if !slices.Equal(missing, []leaf.CriterionID{"c2"}) {
		t.Errorf("missing: %v", missing)
	}
}

func TestEvidenceRejectsMovedBaseOrOtherCandidateTree(t *testing.T) {
	criteria := []schemas.AcceptanceCriterion{criterion("c1", executable)}
	cases := map[string]schemas.Evidence{
		"moved base":   boundTo("e1", "base-2", testTree),
		"other tree":   boundTo("e1", testBase, "tree-2"),
		"both changed": boundTo("e1", "base-2", "tree-2"),
	}
	for name, stale := range cases {
		verdict := verify(t, criteria, []schemas.Evidence{stale})
		if verdict.Satisfied || !slices.Equal(verdict.Stale, []leaf.EvidenceID{"e1"}) {
			t.Errorf("%s: got %+v", name, verdict)
		}
		mixed := verify(t, criteria, []schemas.Evidence{stale, passing("e2", "c1", executable)})
		if mixed.Satisfied || len(mixed.Stale) != 1 {
			t.Errorf("%s with fresh evidence: stale evidence must still reject, got %+v", name, mixed)
		}
	}
}

func TestEvidenceF2RejectsJudgedOnlyIntegration(t *testing.T) {
	both := []schemas.AcceptanceCriterion{criterion("c1", judged), criterion("c2", judged)}
	verdict := verify(t, both, []schemas.Evidence{passing("e1", "c1", judged), passing("e2", "c2", judged)})
	if verdict.Satisfied || !verdict.JudgedOnly {
		t.Fatalf("judged only: got %+v", verdict)
	}
	mixed := []schemas.AcceptanceCriterion{criterion("c1", executable), criterion("c2", judged)}
	wrongKind := verify(t, mixed, []schemas.Evidence{passing("e1", "c1", judged), passing("e2", "c2", judged)})
	if wrongKind.Satisfied {
		t.Fatalf("judged evidence for an executable criterion: got %+v", wrongKind)
	}
	three := []schemas.AcceptanceCriterion{
		criterion("c1", executable), criterion("c2", executable), criterion("c3", judged),
	}
	partial := verify(t, three, []schemas.Evidence{
		passing("e1", "c1", executable), passing("e2", "c2", judged), passing("e3", "c3", judged),
	})
	if partial.Satisfied || !slices.Equal(partial.Missing, []leaf.CriterionID{"c2"}) {
		t.Fatalf("a judged record for an executable criterion: got %+v", partial)
	}
	right := verify(t, mixed, []schemas.Evidence{passing("e1", "c1", executable), passing("e2", "c2", judged)})
	if !right.Satisfied {
		t.Fatalf("executable and judged evidence: got %+v", right)
	}
}

func TestEvidenceRejectsEmptyArguments(t *testing.T) {
	one := []schemas.AcceptanceCriterion{criterion("c1", executable)}
	evidence := []schemas.Evidence{passing("e1", "c1", executable)}
	verdict, err := VerifyIntegrationEvidence(nil, evidence, testBase, testTree)
	if !errors.Is(err, ErrNoCriteria) || verdict.Satisfied {
		t.Errorf("no criteria: got %+v %v", verdict, err)
	}
	for name, args := range map[string][2]string{"empty base": {"", testTree}, "empty tree": {testBase, ""}} {
		verdict, err := VerifyIntegrationEvidence(one, evidence, args[0], args[1])
		if !errors.Is(err, ErrInvalidFactoryEventInput) || verdict.Satisfied {
			t.Errorf("%s: got %+v %v", name, verdict, err)
		}
	}
}

func TestEvidenceRejectsEmptyOrUnknownCheckKind(t *testing.T) {
	cases := map[string]schemas.AcceptanceCriterion{
		"empty check kind":   criterion("c1", ""),
		"unknown check kind": criterion("c1", "bogus"),
		"empty criterion id": criterion("", executable),
	}
	for name, badCriterion := range cases {
		ev := passing("e1", string(badCriterion.CriterionID), badCriterion.CheckKind)
		verdict, err := VerifyIntegrationEvidence([]schemas.AcceptanceCriterion{badCriterion}, []schemas.Evidence{ev},
			testBase, testTree)
		if !errors.Is(err, ErrInvalidFactoryEventInput) || verdict.Satisfied {
			t.Errorf("%s: want invalid input, got %+v %v", name, verdict, err)
		}
	}
}
