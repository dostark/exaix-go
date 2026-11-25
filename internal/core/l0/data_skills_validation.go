package l0

import (
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// MatchedTriggers lists the trigger fields that a skill matched on.
type MatchedTriggers struct {
	Keywords     []string `json:"keywords,omitzero"`
	TaskTypes    []string `json:"task_types,omitzero"`
	FilePatterns []string `json:"file_patterns,omitzero"`
	Tags         []string `json:"tags,omitzero"`
}

// SkillReferenceFile is a reference file bundled with a skill.
type SkillReferenceFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Linked  bool   `json:"linked"`
}

// SkillMatch is one skill that matched a request, ready for prompt injection.
type SkillMatch struct {
	SkillID         string                `json:"skillId"`
	RevisionID      string                `json:"revisionId"`
	ContentSha256   string                `json:"contentSha256"`
	RootKind        leaf.SkillRootKind    `json:"rootKind"`
	SourcePath      string                `json:"sourcePath"`
	Name            string                `json:"name"`
	Description     string                `json:"description"`
	Content         string                `json:"content"`
	Confidence      float64               `json:"confidence"`
	MatchedTriggers MatchedTriggers       `json:"matchedTriggers"`
	Source          leaf.SkillMatchSource `json:"source"`
	Tags            []string              `json:"tags"`
	Critical        bool                  `json:"critical"`
	Effort          *schemas.EffortTier   `json:"effort,omitzero"`
	Thinking        *bool                 `json:"thinking,omitzero"`
	Examples        *string               `json:"examples,omitzero"`
	References      []SkillReferenceFile  `json:"references"`
}

// SkillsContext is the set of skills that matched a request.
type SkillsContext struct {
	Matched            []SkillMatch `json:"matched"`
	TotalAvailable     int64        `json:"totalAvailable"`
	RetrievalLatencyMs int64        `json:"retrievalLatencyMs"`
}

// ValidationIssue is one finding of a validation.
type ValidationIssue struct {
	Path     string  `json:"path"`
	Message  string  `json:"message"`
	Code     string  `json:"code"`
	Expected *string `json:"expected,omitzero"`
	Received *string `json:"received,omitzero"`
}

// ValidationResult is the outcome of validating and optionally repairing a raw value.
type ValidationResult[T any] struct {
	Success         bool              `json:"success"`
	Value           *T                `json:"value,omitzero"`
	Errors          []ValidationIssue `json:"errors,omitzero"`
	RepairAttempted bool              `json:"repairAttempted"`
	RepairSucceeded bool              `json:"repairSucceeded"`
	Raw             string            `json:"raw"`
	Parsed          *T                `json:"parsed,omitzero"`
}
