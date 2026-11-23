package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEvidenceID      = "evidence_id"
	keyTreeHash        = "tree_hash"
	keyParentRevision  = "parent_revision"
	keyVerifierSubject = "verifier_subject_id"
	keyCostUSD         = "cost_usd"
	keyJournalRows     = "journal_rows"
	keyResultRecord    = "result"
	keyCriterionIDEvid = "criterion_id"
)

// EvidenceResult is the outcome of one check.
type EvidenceResult string

// EvidenceResult values are the closed set of check outcomes.
const (
	EvidenceResultPassed EvidenceResult = "passed"
	EvidenceResultFailed EvidenceResult = "failed"
	EvidenceResultError  EvidenceResult = "error"
)

// ParseEvidenceResult validates an EvidenceResult string.
func ParseEvidenceResult(raw string) (EvidenceResult, error) {
	return parseLocalEnum("evidence result", raw, EvidenceResultPassed, EvidenceResultFailed, EvidenceResultError)
}

// Evidence is the result of one check, bound to the exact tree that it judged.
type Evidence struct {
	EvidenceID        leaf.EvidenceID
	RunID             leaf.RunID
	CriterionID       leaf.CriterionID
	CheckKind         leaf.EvidenceCheckKind
	TreeHash          string
	ParentRevision    string
	Result            EvidenceResult
	VerifierSubjectID leaf.SubjectID
	CostUSD           Field[float64]
	JournalRows       []int
}

// DecodeEvidence decodes a persisted evidence record under limits.
func DecodeEvidence(raw []byte, limits Limits) (Evidence, error) {
	val, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Evidence{}, err
	}
	return decodeEvidenceValue(val, nil)
}

func evidenceKeys() []string {
	return []string{
		keySchemaVersion, keyEvidenceID, keyRunID, keyCriterionIDEvid, keyCheckKind, keyTreeHash, keyParentRevision,
		keyResultRecord, keyVerifierSubject, keyCostUSD, keyJournalRows,
	}
}

func decodeEvidenceValue(val Value, base Path) (Evidence, error) {
	kept, issues := decodeObjectKeys(val, evidenceKeys(), UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return Evidence{}, &ValidationError{Issues: issues}
	}
	var out Evidence
	_, issues = requireSchemaVersion(kept, keySchemaVersion, base, issues)
	out.EvidenceID, issues = requireEnum(kept, keyEvidenceID, leaf.ParseEvidenceID, base, issues)
	out.RunID, issues = requireEnum(kept, keyRunID, leaf.ParseRunID, base, issues)
	out.CriterionID, issues = requireEnum(kept, keyCriterionIDEvid, leaf.ParseCriterionID, base, issues)
	out.CheckKind, issues = requireEnum(kept, keyCheckKind, leaf.ParseEvidenceCheckKind, base, issues)
	out.TreeHash, issues = requirePatternString(kept, keyTreeHash, gitRevisionPattern, base, issues)
	out.ParentRevision, issues = requirePatternString(kept, keyParentRevision, gitRevisionPattern, base, issues)
	out.Result, issues = requireEnum(kept, keyResultRecord, ParseEvidenceResult, base, issues)
	out.VerifierSubjectID, issues = requireEnum(kept, keyVerifierSubject, leaf.ParseSubjectID, base, issues)
	out.CostUSD, issues = optionalFloatField(kept, keyCostUSD, minFloat(0), base, issues)
	out.JournalRows = []int{}
	if rv, ok := kept[keyJournalRows]; ok {
		out.JournalRows, issues = decodeList(rv, base.Append(KeySeg(keyJournalRows)), decodeJournalRow, issues)
	}
	if len(issues) > 0 {
		return Evidence{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeJournalRow(val Value, base Path) (int, error) {
	row, issues := parseIntBounded(val, base, minInt(1))
	if len(issues) > 0 {
		return 0, &ValidationError{Issues: issues}
	}
	return row, nil
}
