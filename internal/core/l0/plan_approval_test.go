package l0

import (
	"errors"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func TestPlanStateConflictStatusMappingAllStates(t *testing.T) {
	t.Parallel()
	want := map[leaf.RunState]string{
		leaf.RunStateQueued:                      "pending",
		leaf.RunStatePlanning:                    "pending",
		leaf.RunStateAwaitingPlanApproval:        "review",
		leaf.RunStateExecuting:                   "approved",
		leaf.RunStateHandover:                    "approved",
		leaf.RunStateVerifying:                   "approved",
		leaf.RunStateAwaitingIntegrationApproval: "approved",
		leaf.RunStateIntegrating:                 "approved",
		leaf.RunStateIntegrated:                  "completed",
		leaf.RunStateParked:                      "failed",
		leaf.RunStateEscalated:                   "failed",
		leaf.RunStateFailed:                      "failed",
		leaf.RunStateCancelled:                   "failed",
		leaf.RunStateCompleted:                   "completed",
	}
	for _, state := range leaf.RunStates() {
		got, err := PlanStatusOfRunState(state)
		if err != nil || got != want[state] {
			t.Errorf("PlanStatusOfRunState(%q) = %q, %v, want %q", state, got, err, want[state])
		}
	}
	for _, unknown := range []leaf.RunState{"unknown", ""} {
		if _, err := PlanStatusOfRunState(unknown); err == nil {
			t.Errorf("PlanStatusOfRunState(%q) accepted an unknown state", unknown)
		}
	}
}

func TestPlanApprovalConflictMessage(t *testing.T) {
	t.Parallel()
	for status, want := range map[string]string{
		"review":    "Only plans with status='review' can be approved. Current status: review",
		"pending":   "Only plans with status='review' can be approved. Current status: pending",
		"approved":  "Only plans with status='review' can be approved. Current status: approved",
		"completed": "Only plans with status='review' can be approved. Current status: completed",
		"failed":    "Only plans with status='review' can be approved. Current status: failed",
	} {
		if got := PlanApprovalConflictMessage(status); got != want {
			t.Errorf("status %q: message = %q, want %q", status, got, want)
		}
	}
}

func TestApprovalRepositoryClassification(t *testing.T) {
	t.Parallel()
	longAlias := strings.Repeat("a", leaf.MaxPortalAliasBytes)
	checked := []struct {
		id        leaf.ResourceID
		wantAlias string
		wantOK    bool
	}{
		{"portal/docs", "docs", true},
		{"portal/a-1", "a-1", true},
		{"portal/0", "0", true},
		{leaf.ResourceID("portal/" + longAlias), longAlias, true},
		{"workspace", "", false},
		{"none", "", false},
		{"", "", false},
		{"other/docs", "", false},
		{"portal/", "", false},
		{"portal/-x", "", false},
		{"portal/Bad", "", false},
		{"portal/a_b", "", false},
		{"portal/a.b", "", false},
		{"portal/a b", "", false},
		{"portal/a/b", "", false},
		{"portal/a\nb", "", false},
		{leaf.ResourceID("portal/" + longAlias + "a"), "", false},
	}
	for _, tc := range checked {
		got, ok := RepositoryAlias(tc.id)
		if got != tc.wantAlias || ok != tc.wantOK {
			t.Errorf("RepositoryAlias(%q) = %q, %t, want %q, %t", tc.id, got, ok, tc.wantAlias, tc.wantOK)
		}
	}
}

func TestValidateApprovalPlan(t *testing.T) {
	t.Parallel()
	toolPlan := func(tool string) schemas.Plan {
		return schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "t", Description: "d",
			Actions: schemas.Set([]schemas.PlanAction{testToolAction(tool)}),
		}})}
	}
	for _, plan := range []schemas.Plan{
		{},
		{Steps: schemas.Set([]schemas.PlanStep{})},
	} {
		err := ValidateApprovalPlan(plan)
		assertPlanApprovalReason(t, err, PlanApprovalReasonUnsupportedExecutionPlan)
	}
	for _, tool := range []string{
		"read_file", "write_file", "list_directory", "search_files", "create_directory",
		"search_text", "move_file", "copy_file", "delete_file", "patch_file",
	} {
		if err := ValidateApprovalPlan(toolPlan(tool)); err != nil {
			t.Errorf("canonical tool %q refused: %v", tool, err)
		}
	}
	for _, alias := range []string{
		"read", "write", "ls", "list", "glob", "find_files", "mkdir", "grep", "rg", "mv", "cp", "rm", "edit",
	} {
		if err := ValidateApprovalPlan(toolPlan(alias)); err != nil {
			t.Errorf("tool alias %q refused: %v", alias, err)
		}
	}
	for _, tool := range []string{
		"run_command", "fetch_url", "webfetch", "git_info", "run_deno_task", "query_relationships",
		"find_dependents", "query_symbols", "get_module_dependencies", "remember_fact", "search_memory",
		"unknown",
	} {
		err := ValidateApprovalPlan(toolPlan(tool))
		assertPlanApprovalReason(t, err, PlanApprovalReasonUnsupportedExecutionTool)
	}
	emptyActions := schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Title: "t", Description: "d",
	}})}
	if err := ValidateApprovalPlan(emptyActions); err != nil {
		t.Errorf("step without actions refused: %v", err)
	}
	setEmptyActions := schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Title: "t", Description: "d", Actions: schemas.Set([]schemas.PlanAction{}),
	}})}
	if err := ValidateApprovalPlan(setEmptyActions); err != nil {
		t.Errorf("step with empty actions refused: %v", err)
	}
	emptyTool := schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{{
		Step: 1, Title: "t", Description: "d", Actions: schemas.Set([]schemas.PlanAction{{Tool: ""}}),
	}})}
	if err := ValidateApprovalPlan(emptyTool); err != nil {
		t.Errorf("action with empty tool refused: %v", err)
	}
	mixed := schemas.Plan{Steps: schemas.Set([]schemas.PlanStep{
		{Step: 1, Title: "t", Description: "d", Actions: schemas.Set([]schemas.PlanAction{{Tool: "read_file"}})},
		{Step: 2, Title: "t", Description: "d", Actions: schemas.Set([]schemas.PlanAction{{Tool: "run_command"}})},
	})}
	assertPlanApprovalReason(t, ValidateApprovalPlan(mixed), PlanApprovalReasonUnsupportedExecutionTool)
}

// TestPlanValidationRefusesInvalidWriteAction checks that both plan checks refuse exactly the write actions
// that StepScopeOf refuses after an attempt.
func TestPlanValidationRefusesInvalidWriteAction(t *testing.T) {
	t.Parallel()
	move := func(overwrite schemas.Value) schemas.PlanAction {
		action := testParamAction("move_file", map[string]string{"from": "a", "to": "b"})
		action.Params["overwrite"] = overwrite
		return action
	}
	tests := map[string]struct {
		action  schemas.PlanAction
		refused bool
	}{
		"overwrite true":        {action: move(schemas.Value{Kind: schemas.KindBool, Bool: true})},
		"overwrite false":       {action: move(schemas.Value{Kind: schemas.KindBool})},
		"overwrite null":        {action: move(schemas.Value{Kind: schemas.KindNull})},
		"overwrite text true":   {action: move(schemas.Value{Kind: schemas.KindString, Text: "true"}), refused: true},
		"overwrite text false":  {action: move(schemas.Value{Kind: schemas.KindString, Text: "false"}), refused: true},
		"overwrite number":      {action: move(schemas.Value{Kind: schemas.KindInt, Number: "1"}), refused: true},
		"write without content": {action: testPathAction("write_file", "src/a.go")},
		"read without a path":   {action: schemas.PlanAction{Tool: "read_file"}},
		"search of the root":    {action: testPathAction("search_text", ".")},
		"write to the root":     {action: testPathAction("write_file", "."), refused: true},
		"path at the worker limit": {
			action: testPathAction("write_file", strings.Repeat("a", leaf.MaxPortalPathBytes)),
		},
		"path over the worker limit": {
			action: testPathAction("write_file", strings.Repeat("a", leaf.MaxPortalPathBytes+1)), refused: true,
		},
		"write without a path": {action: schemas.PlanAction{Tool: "write_file"}, refused: true},
		"move without to": {
			action: testParamAction("move_file", map[string]string{"from": "a"}), refused: true,
		},
		"two aliases of one path": {
			action: testParamAction("write", map[string]string{"file_path": "a", "directory": "b"}), refused: true,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			step := testScopeStep(t, tt.action)
			if _, err := StepScopeOf(step); (err != nil) != tt.refused {
				t.Fatalf("StepScopeOf error = %v, want refusal %t", err, tt.refused)
			}
			plan := testCorePlan(step)
			approval, persisted := ValidateApprovalPlan(plan), ValidateCoreExecutionPlan(plan)
			if !tt.refused {
				if approval != nil || persisted != nil {
					t.Fatalf("valid action refused: %v, %v", approval, persisted)
				}
				return
			}
			assertPlanApprovalReason(t, approval, PlanApprovalReasonInvalidWriteAction)
			assertPlanApprovalReason(t, persisted, PlanApprovalReasonInvalidWriteAction)
		})
	}
}

func assertPlanApprovalReason(t *testing.T, err error, want string) {
	t.Helper()
	if err == nil {
		t.Fatalf("error = nil, want %s", want)
	}
	var approvalErr *PlanApprovalError
	if !errors.As(err, &approvalErr) || approvalErr.Reason != want || err.Error() != want {
		t.Fatalf("error = %v (%T), want *PlanApprovalError{%s}", err, err, want)
	}
}
