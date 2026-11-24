package schemas

import (
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

func evidenceJSON(extra string) string {
	return `{"schema_version":1,"evidence_id":"ev-1","run_id":"run-1","criterion_id":"c-1","check_kind":"executable",` +
		`"tree_hash":"` + specSHA + `","parent_revision":"` + otherSpecSHA + `","result":"passed",` +
		`"verifier_subject_id":"validator-1"` +
		extra + `}`
}

func TestEvidenceRecordsCheckKindAndTestedRevision(t *testing.T) {
	t.Parallel()

	got, err := DecodeEvidence([]byte(evidenceJSON(`,"cost_usd":0.02,"journal_rows":[4,5]`)), DefaultLimits())
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if got.CheckKind != leaf.EvidenceCheckExecutable || got.TreeHash != specSHA || got.ParentRevision != otherSpecSHA ||
		got.CriterionID != "c-1" || got.Result != EvidenceResultPassed ||
		!slices.Equal(got.JournalRows, []int{4, 5}) || got.CostUSD != Set(0.02) {
		t.Errorf("evidence = %+v", got)
	}
	minimalDoc := []byte(evidenceJSON(""))
	if minimal, err := DecodeEvidence(minimalDoc, DefaultLimits()); err != nil || minimal.JournalRows == nil ||
		len(minimal.JournalRows) != 0 || minimal.CostUSD != Absent[float64]() {
		t.Errorf("journal rows default to an empty list: %v %+v", err, minimal)
	}
	for name, doc := range map[string]string{
		"no check kind": strings.Replace(evidenceJSON(""), `"check_kind":"executable",`, ``, 1),
		"bad check":     strings.Replace(evidenceJSON(""), `"executable"`, `"vibes"`, 1),
		"no tree":       strings.Replace(evidenceJSON(""), `"tree_hash":"`+specSHA+`",`, ``, 1),
		"branch tree":   strings.Replace(evidenceJSON(""), `"tree_hash":"`+specSHA+`"`, `"tree_hash":"main"`, 1),
		"no parent":     strings.Replace(evidenceJSON(""), `"parent_revision":"`+otherSpecSHA+`",`, ``, 1),
		"no criterion":  strings.Replace(evidenceJSON(""), `"criterion_id":"c-1",`, ``, 1),
		"bad result":    strings.Replace(evidenceJSON(""), `"passed"`, `"fine"`, 1),
		"no verifier":   strings.Replace(evidenceJSON(""), `,"verifier_subject_id":"validator-1"`, ``, 1),
		"negative cost": evidenceJSON(`,"cost_usd":-1`),
		"zero row":      evidenceJSON(`,"journal_rows":[0]`),
		"unknown key":   evidenceJSON(`,"note":"x"`),
	} {
		if _, err := DecodeEvidence([]byte(doc), DefaultLimits()); err == nil {
			t.Errorf("%s must be rejected", name)
		}
	}
}
