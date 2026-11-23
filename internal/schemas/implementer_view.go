package schemas

import (
	"encoding/json"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ImplementerCriterion is how the implementer sees one acceptance criterion. A hidden criterion
// exposes only its opaque reference: no text, no check kind, no digest and no fixture.
type ImplementerCriterion struct {
	ID     leaf.CriterionID
	Hidden bool
	Text   Field[string]
	Check  Field[leaf.EvidenceCheckKind]
}

// MarshalJSON writes the criterion without any field that a hidden criterion must not expose.
func (c ImplementerCriterion) MarshalJSON() ([]byte, error) {
	if c.Hidden {
		return json.Marshal(struct {
			ID     leaf.CriterionID `json:"id"`
			Hidden bool             `json:"hidden"`
		}{c.ID, true})
	}
	return json.Marshal(struct {
		ID     leaf.CriterionID       `json:"id"`
		Hidden bool                   `json:"hidden"`
		Text   string                 `json:"text"`
		Check  leaf.EvidenceCheckKind `json:"check_kind"`
	}{c.ID, false, c.Text.Value, c.Check.Value})
}

// ImplementerView is the projection of a run that the implementer may see.
type ImplementerView struct {
	RunID           leaf.RunID             `json:"run_id"`
	RequestID       leaf.RequestID         `json:"request_id"`
	Repository      RunRepository          `json:"repository"`
	WorkingBranch   string                 `json:"working_branch"`
	WorkflowVersion string                 `json:"workflow_version"`
	Criteria        []ImplementerCriterion `json:"criteria"`
}

// ProjectImplementerView builds the implementer projection of run and its criteria. It copies
// visible criteria and reduces each hidden criterion to its reference.
func ProjectImplementerView(run Run, criteria []AcceptanceCriterion) ImplementerView {
	view := ImplementerView{
		RunID:           run.RunID,
		RequestID:       run.RequestID,
		Repository:      run.Repository,
		WorkingBranch:   run.WorkingBranch,
		WorkflowVersion: run.WorkflowVersion,
		Criteria:        make([]ImplementerCriterion, 0, len(criteria)),
	}
	for _, c := range criteria {
		if c.Visibility == leaf.CriterionVisibilityHidden {
			view.Criteria = append(view.Criteria, ImplementerCriterion{ID: c.CriterionID, Hidden: true})
			continue
		}
		view.Criteria = append(view.Criteria, ImplementerCriterion{
			ID: c.CriterionID, Text: Set(c.Text), Check: Set(c.CheckKind),
		})
	}
	return view
}
