package l0

import (
	"errors"
	"fmt"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const assessorPromptPlaceholder = "{requestText}"

// ErrAssessorResponse reports an assessor response outside the documented result shape.
var ErrAssessorResponse = errors.New("assessor response invalid")

// assessorPromptTemplate is the kept LLM assessor prompt. The request text replaces the placeholder once.
const assessorPromptTemplate = `You are a technical product manager assessing whether an AI agent task request is` +
	` specific enough to act on.

## Request to Assess

{requestText}

## Your Task

Analyze the request and return a JSON object with the following structure:
{
  "score": <integer 0-100 — overall quality score>,
  "level": "one of: excellent, good, acceptable, poor, unactionable",
  "issues": [
    {
      "type": "one of: vague, ambiguous, missing_context, conflicting, too_broad, no_acceptance_criteria",
      "description": "<specific description of this issue>",
      "severity": "one of: blocker, major, minor",
      "suggestion": "<actionable suggestion to fix this issue>"
    }
  ],
  "recommendation": "one of: proceed, auto-enrich, needs-clarification, reject",
  "enrichedBody": "<optional: improved version of the request body, only if significant improvement is possible>"
}

## Scoring Guidance

- 85-100 (excellent): Specific, actionable, has acceptance criteria, well-structured
- 70-84 (good): Clear intent, some specifics, minor gaps
- 50-69 (acceptable): Workable with some inference, limited specifics
- 20-49 (poor): Vague, multiple gaps, needs enrichment or clarification
- 0-19 (unactionable): Too vague to process meaningfully

Return ONLY the JSON object. No explanation, no markdown, no additional text.`

// AssessorPrompt returns the kept assessor prompt with one literal substitution of the request text.
// The literal form keeps the D-275-16 replacement patterns in the request from changing the template.
func AssessorPrompt(body string) string {
	return strings.Replace(assessorPromptTemplate, assessorPromptPlaceholder, body, 1)
}

// ParseAssessorResponse parses one assessor response against the documented result shape. The caller stamps the
// metadata time and mode.
func ParseAssessorResponse(raw string) (schemas.RequestQualityAssessment, error) {
	assessment, err := schemas.DecodeRequestQualityAssessmentResponse([]byte(raw))
	if err != nil {
		return schemas.RequestQualityAssessment{}, fmt.Errorf("%w: %w", ErrAssessorResponse, err)
	}
	return assessment, nil
}
