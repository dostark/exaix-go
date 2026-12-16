package l0

import (
	"encoding/json"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// MinRequestIdPrefixChars is the shortest trace id prefix that identifies a request for cancellation.
const MinRequestIdPrefixChars = 8 //nolint:staticcheck // The inventory check requires the reference derived name.

// RequestCancelResult is the outcome of cancelling a request.
type RequestCancelResult struct {
	TraceID        string             `json:"trace_id"`
	Filename       string             `json:"filename"`
	PreviousStatus leaf.RequestStatus `json:"previous_status"`
	Status         string             `json:"status"`
}

// RequestScope lists the paths that a request includes and excludes.
type RequestScope struct {
	Include []string `json:"include,omitzero"`
	Exclude []string `json:"exclude,omitzero"`
}

// RequestFrontmatter is the frontmatter of a request file after parsing. Skills and tags hold a list or a lone string.
// Thinking holds a boolean or the text "auto".
type RequestFrontmatter struct {
	TraceID                  string                     `json:"trace_id,omitzero"`
	Created                  string                     `json:"created,omitzero"`
	Status                   leaf.RequestStatus         `json:"status,omitzero"`
	Priority                 string                     `json:"priority,omitzero"`
	AgentRole                *string                    `json:"agent_role,omitzero"`
	Flow                     *string                    `json:"flow,omitzero"`
	Source                   string                     `json:"source,omitzero"`
	CreatedBy                string                     `json:"created_by,omitzero"`
	Portal                   *string                    `json:"portal,omitzero"`
	AllowDynamicRouting      *bool                      `json:"allow_dynamic_routing,omitzero"`
	TargetBranch             *string                    `json:"target_branch,omitzero"`
	Analyze                  *leaf.AnalysisMode         `json:"analyze,omitzero"`
	Model                    *string                    `json:"model,omitzero"`
	ModelSize                *string                    `json:"model_size,omitzero"`
	PreferredProvider        *string                    `json:"preferred_provider,omitzero"`
	Thinking                 json.RawMessage            `json:"thinking,omitzero"`
	Effort                   *schemas.EffortDeclaration `json:"effort,omitzero"`
	Characteristics          []string                   `json:"characteristics,omitzero"`
	Skills                   json.RawMessage            `json:"skills,omitzero"`
	Tags                     json.RawMessage            `json:"tags,omitzero"`
	Subject                  *string                    `json:"subject,omitzero"`
	AssessedAt               *string                    `json:"assessed_at,omitzero"`
	ClarificationSessionPath *string                    `json:"clarification_session_path,omitzero"`
	AcceptanceCriteria       []string                   `json:"acceptance_criteria,omitzero"`
	ExpectedOutcomes         []string                   `json:"expected_outcomes,omitzero"`
	Scope                    *RequestScope              `json:"scope,omitzero"`
	ScenarioID               *string                    `json:"scenario_id,omitzero"`
	StepID                   *string                    `json:"step_id,omitzero"`
	RecordingLanes           *bool                      `json:"recording_lanes,omitzero"`
	PlanContextRef           *string                    `json:"plan_context_ref,omitzero"`
}

// ParsedRequestFile is a request file split into its frontmatter and body, with the raw text and parse warnings.
type ParsedRequestFile struct {
	Frontmatter RequestFrontmatter `json:"frontmatter"`
	Body        string             `json:"body"`
	RawContent  string             `json:"rawContent"`
	Warnings    []string           `json:"warnings,omitzero"`
	// FlowDeclared reports a non-null flow key of any type. Frontmatter.Flow keeps only a string value,
	// so admission refuses a declared flow that the string field drops.
	FlowDeclared bool `json:"-"`
}
