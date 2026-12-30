package main

import (
	"encoding/json"
	"fmt"
	"testing"
)

type surfaceReplyStep struct {
	Step            int      `json:"step"`
	Title           string   `json:"title"`
	SuccessCriteria []string `json:"successCriteria"`
}

type surfaceReplyPlan struct {
	Steps []surfaceReplyStep `json:"steps"`
}

// surfaceAPlanReplyFromJSON wraps one executable plan body in a Surface A plan envelope.
func surfaceAPlanReplyFromJSON(t *testing.T, planJSON string) string {
	t.Helper()
	var plan surfaceReplyPlan
	if err := json.Unmarshal([]byte(planJSON), &plan); err != nil {
		t.Fatalf("surface plan reply: %v", err)
	}
	envelope := map[string]any{
		"schema_version": 1,
		"outcome":        "code_delivery",
		"summary":        "Plan",
		"criteria":       []string{},
		"subtasks":       []map[string]any{},
	}
	if len(plan.Steps) == 0 {
		envelope["outcome"] = "non_code_deliverable"
	}
	criteria := []string{}
	subtasks := make([]map[string]any, 0, len(plan.Steps))
	for index, step := range plan.Steps {
		number := step.Step
		if number <= 0 {
			number = index + 1
		}
		title := step.Title
		if title == "" {
			title = fmt.Sprintf("step %d", number)
		}
		criteria = append(criteria, step.SuccessCriteria...)
		subtasks = append(subtasks, map[string]any{
			"id": fmt.Sprintf("s%d", number), "tier": "workhorse",
			"owned_globs": []string{}, "goal": title,
		})
	}
	envelope["criteria"] = criteria
	envelope["subtasks"] = subtasks
	raw, err := json.Marshal(map[string]any{
		"envelope": envelope,
		"plan":     json.RawMessage(planJSON),
	})
	if err != nil {
		t.Fatalf("surface plan reply: %v", err)
	}
	return string(raw)
}
