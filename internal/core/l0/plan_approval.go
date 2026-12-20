package l0

import (
	"regexp"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	// PlanApprovalReasonUnsupportedExecutionPlan reports a plan with no steps.
	PlanApprovalReasonUnsupportedExecutionPlan = "unsupported_execution_plan"
	// PlanApprovalReasonUnsupportedExecutionTool reports a plan action tool outside the offered ten names.
	PlanApprovalReasonUnsupportedExecutionTool = "unsupported_execution_tool"
	planApprovalConflictPrefix                 = "Only plans with status='review' can be approved. Current status: "
)

var portalAliasPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// PlanApprovalError reports one pure plan approval refusal reason.
type PlanApprovalError struct{ Reason string }

// Error returns the bounded refusal reason.
func (e *PlanApprovalError) Error() string { return e.Reason }

// PlanStatusOfRunState maps a run state to the kept plan status text.
func PlanStatusOfRunState(state leaf.RunState) (string, error) {
	switch state {
	case leaf.RunStateQueued, leaf.RunStatePlanning:
		return "pending", nil
	case leaf.RunStateAwaitingPlanApproval:
		return "review", nil
	case leaf.RunStateExecuting, leaf.RunStateVerifying, leaf.RunStateAwaitingIntegrationApproval,
		leaf.RunStateIntegrating:
		return "approved", nil
	case leaf.RunStateIntegrated, leaf.RunStateCompleted:
		return "completed", nil
	case leaf.RunStateParked, leaf.RunStateEscalated, leaf.RunStateFailed, leaf.RunStateCancelled:
		return "failed", nil
	default:
		return "", invalidInput("unknown run state %q", state)
	}
}

// PlanApprovalConflictMessage returns the kept conflict text for one plan status.
func PlanApprovalConflictMessage(status string) string {
	return planApprovalConflictPrefix + status
}

// RepositoryAlias returns the portal alias of a portal repository identifier.
func RepositoryAlias(repositoryID leaf.ResourceID) (string, bool) {
	raw := string(repositoryID)
	const prefix = "portal/"
	if len(raw) <= len(prefix) || raw[:len(prefix)] != prefix {
		return "", false
	}
	alias := raw[len(prefix):]
	if len(alias) > leaf.MaxPortalAliasBytes || !portalAliasPattern.MatchString(alias) {
		return "", false
	}
	return alias, true
}

// ValidateApprovalPlan checks plan step presence and offered action tools.
func ValidateApprovalPlan(plan schemas.Plan) error {
	if !plan.Steps.IsSet() || len(plan.Steps.Value) == 0 {
		return &PlanApprovalError{Reason: PlanApprovalReasonUnsupportedExecutionPlan}
	}
	for _, step := range plan.Steps.Value {
		if !step.Actions.IsSet() {
			continue
		}
		for _, action := range step.Actions.Value {
			if action.Tool == "" {
				continue
			}
			canonical := CanonicalizeToolName(action.Tool)
			if !slices.Contains(offeredExecutionTools(), canonical) {
				return &PlanApprovalError{Reason: PlanApprovalReasonUnsupportedExecutionTool}
			}
		}
	}
	return nil
}

func offeredExecutionTools() []string {
	return []string{
		string(leaf.ToolReadFile), string(leaf.ToolWriteFile), string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles), string(leaf.ToolCreateDirectory), string(leaf.ToolGrepSearch),
		string(leaf.ToolMoveFile), string(leaf.ToolCopyFile), string(leaf.ToolDeleteFile),
		string(leaf.ToolPatchFile),
	}
}
