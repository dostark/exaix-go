package schemas

import (
	"strings"
	"testing"
)

func evidenceJSON(extra string) string {
	return `{"schema_version":1,"evidence_id":"ev-1","run_id":"run-1","criterion_id":"c-1","check_kind":"executable",` +
		`"tree_hash":"` + specSHA + `","parent_revision":"` + otherSpecSHA + `","result":"passed",` +
		`"verifier_subject_id":"validator-1"` +
		extra + `}`
}

func TestEvidenceDefaultsAndRejections(t *testing.T) {
	t.Parallel()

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
