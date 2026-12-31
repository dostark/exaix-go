package daemon

import (
	"encoding/json"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

// adaptMockPlanReply turns one kept mock pattern plan reply into the Surface A plan envelope contract.
func adaptMockPlanReply(content string) string {
	envelope := l0.ExtractXMLTags(content)
	plan, err := l0.ParsePlanReply(envelope.Content)
	if err != nil {
		return content
	}
	body, err := schemas.EncodePlan(plan)
	if err != nil {
		return content
	}
	summary, err := schemas.PlanToEnvelope(plan)
	if err != nil {
		return content
	}
	criteria := summary.Criteria
	if criteria == nil {
		criteria = []string{}
	}
	subtasks := make([]map[string]any, 0, len(summary.Subtasks))
	for _, subtask := range summary.Subtasks {
		globs := subtask.OwnedGlobs
		if globs == nil {
			globs = []string{}
		}
		subtasks = append(subtasks, map[string]any{
			"id": subtask.ID, "tier": string(subtask.Tier),
			"owned_globs": globs, "goal": subtask.Goal,
		})
	}
	raw, err := json.Marshal(map[string]any{
		plannerReplyEnvelopeKey: map[string]any{
			"schema_version": summary.SchemaVersion, "outcome": string(summary.Outcome),
			"summary": summary.Summary, "criteria": criteria, "subtasks": subtasks,
		},
		plannerReplyPlanKey: json.RawMessage(body),
	})
	if err != nil {
		return content
	}
	return string(raw)
}
