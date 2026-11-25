package l0

import (
	"errors"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrNoCriteria reports an integration check without any acceptance criterion. No criteria is never consent.
var ErrNoCriteria = errors.New("integration needs at least one acceptance criterion")

// EvidenceVerdict is the result of the integration evidence check.
// Missing lists the criteria without passing evidence on the exact base and tree.
// Stale lists the evidence of a required criterion that binds another base or tree.
// JudgedOnly is true when every satisfying record is a judged check.
type EvidenceVerdict struct {
	Satisfied  bool
	Missing    []leaf.CriterionID
	Stale      []leaf.EvidenceID
	JudgedOnly bool
}

// criterionEvidence summarizes the evidence of one criterion. Satisfied says that a passing record of the check kind
// of the criterion binds the exact base and tree. Stale lists the records that bind another base or tree.
type criterionEvidence struct {
	satisfied bool
	judged    bool
	stale     []leaf.EvidenceID
}

func summarizeCriterion(
	criterion schemas.AcceptanceCriterion, evidence []schemas.Evidence, targetBase, candidateTree string,
) criterionEvidence {
	var summary criterionEvidence
	for _, record := range evidence {
		switch {
		case record.CriterionID != criterion.CriterionID:
		case record.ParentRevision != targetBase || record.TreeHash != candidateTree:
			summary.stale = append(summary.stale, record.EvidenceID)
		case record.Result == schemas.EvidenceResultPassed && record.CheckKind == criterion.CheckKind:
			summary.satisfied = true
			summary.judged = record.CheckKind == leaf.EvidenceCheckJudged
		}
	}
	return summary
}

func validateCriteria(criteria []schemas.AcceptanceCriterion) error {
	if len(criteria) == 0 {
		return ErrNoCriteria
	}
	for _, criterion := range criteria {
		if criterion.CriterionID == "" {
			return invalidInput("criterion id must not be empty")
		}
		if _, err := leaf.ParseEvidenceCheckKind(string(criterion.CheckKind)); err != nil {
			return invalidInput("criterion check kind: %v", err)
		}
	}
	return nil
}

// VerifyIntegrationEvidence checks that every criterion has a passing evidence record of its own check kind
// for the exact target base and candidate tree. A record that binds another base or tree is stale, and any
// stale record rejects the candidate. A changed binding needs fresh checks.
// Judged checks alone never satisfy integration (F2).
func VerifyIntegrationEvidence(
	criteria []schemas.AcceptanceCriterion, evidence []schemas.Evidence, targetBase, candidateTree string,
) (EvidenceVerdict, error) {
	if err := validateCriteria(criteria); err != nil {
		return EvidenceVerdict{}, err
	}
	if targetBase == "" || candidateTree == "" {
		return EvidenceVerdict{}, invalidInput("target base and candidate tree must not be empty")
	}
	verdict := EvidenceVerdict{Missing: []leaf.CriterionID{}, Stale: []leaf.EvidenceID{}}
	satisfying, judged := 0, 0
	for _, criterion := range criteria {
		summary := summarizeCriterion(criterion, evidence, targetBase, candidateTree)
		for _, id := range summary.stale {
			if !slices.Contains(verdict.Stale, id) {
				verdict.Stale = append(verdict.Stale, id)
			}
		}
		if !summary.satisfied {
			verdict.Missing = append(verdict.Missing, criterion.CriterionID)
			continue
		}
		satisfying++
		if summary.judged {
			judged++
		}
	}
	verdict.JudgedOnly = satisfying > 0 && satisfying == judged
	verdict.Satisfied = len(verdict.Missing) == 0 && len(verdict.Stale) == 0 && !verdict.JudgedOnly
	return verdict, nil
}
