package leaf

// ActorType is a closed kept vocabulary set.
type ActorType string

// ActorType values match the kept reference.
const (
	ActorTypeUser      ActorType = "user"
	ActorTypeService   ActorType = "service"
	ActorTypeMcpClient ActorType = "mcp-client"
	ActorTypeSystem    ActorType = "system"
	ActorTypeAgent     ActorType = "agent"
)

// ParseActorType validates an ActorType string.
func ParseActorType(raw string) (ActorType, error) {
	return parseEnum(
		"actor type", raw,
		ActorTypeUser, ActorTypeService, ActorTypeMcpClient, ActorTypeSystem, ActorTypeAgent,
	)
}

// CostGroupBy is a closed kept vocabulary set.
type CostGroupBy string

// CostGroupBy values match the kept reference.
const (
	CostGroupByModel   CostGroupBy = "model"
	CostGroupByPortal  CostGroupBy = "portal"
	CostGroupByService CostGroupBy = "service"
	CostGroupByRole    CostGroupBy = "role"
)

// ParseCostGroupBy validates a CostGroupBy string.
func ParseCostGroupBy(raw string) (CostGroupBy, error) {
	return parseEnum(
		"cost group by", raw,
		CostGroupByModel, CostGroupByPortal, CostGroupByService, CostGroupByRole,
	)
}

// MemoryType is a closed kept vocabulary set.
type MemoryType string

// MemoryType values match the kept reference.
const (
	MemoryTypeProject         MemoryType = "project"
	MemoryTypeExecution       MemoryType = "execution"
	MemoryTypeProposal        MemoryType = "proposal"
	MemoryTypeSystem          MemoryType = "system"
	MemoryTypeRelevant        MemoryType = "relevant"
	MemoryTypePattern         MemoryType = "pattern"
	MemoryTypeDecision        MemoryType = "decision"
	MemoryTypeLearning        MemoryType = "learning"
	MemoryTypeInsight         MemoryType = "insight"
	MemoryTypeAntiPattern     MemoryType = "anti-pattern"
	MemoryTypeTroubleshooting MemoryType = "troubleshooting"
)

// ParseMemoryType validates a MemoryType string.
func ParseMemoryType(raw string) (MemoryType, error) {
	return parseEnum(
		"memory type", raw,
		MemoryTypeProject, MemoryTypeExecution, MemoryTypeProposal, MemoryTypeSystem,
		MemoryTypeRelevant, MemoryTypePattern, MemoryTypeDecision, MemoryTypeLearning,
		MemoryTypeInsight, MemoryTypeAntiPattern, MemoryTypeTroubleshooting,
	)
}

// PlanningToolLoopStopReason is a closed kept vocabulary set.
type PlanningToolLoopStopReason string

// PlanningToolLoopStopReason values match the kept reference.
const (
	PlanningToolLoopStopReasonNoToolCalls      PlanningToolLoopStopReason = "no_tool_calls"
	PlanningToolLoopStopReasonRoundCap         PlanningToolLoopStopReason = "round_cap"
	PlanningToolLoopStopReasonGuardrailBlocked PlanningToolLoopStopReason = "guardrail_blocked"
	PlanningToolLoopStopReasonEmptyFinal       PlanningToolLoopStopReason = "empty_final"
)

// ParsePlanningToolLoopStopReason validates a PlanningToolLoopStopReason string.
func ParsePlanningToolLoopStopReason(raw string) (PlanningToolLoopStopReason, error) {
	return parseEnum(
		"planning tool loop stop reason", raw,
		PlanningToolLoopStopReasonNoToolCalls,
		PlanningToolLoopStopReasonRoundCap,
		PlanningToolLoopStopReasonGuardrailBlocked,
		PlanningToolLoopStopReasonEmptyFinal,
	)
}

// PlanningToolsSkipReason is a closed kept vocabulary set.
type PlanningToolsSkipReason string

// PlanningToolsSkipReason values match the kept reference.
const (
	PlanningToolsSkipReasonProviderUnsupported PlanningToolsSkipReason = "provider_unsupported"
	PlanningToolsSkipReasonNoPortal            PlanningToolsSkipReason = "no_portal"
	PlanningToolsSkipReasonNoRegistry          PlanningToolsSkipReason = "no_registry"
	PlanningToolsSkipReasonPortalReadDenied    PlanningToolsSkipReason = "portal_read_denied"
)

// ParsePlanningToolsSkipReason validates a PlanningToolsSkipReason string.
func ParsePlanningToolsSkipReason(raw string) (PlanningToolsSkipReason, error) {
	return parseEnum(
		"planning tools skip reason", raw,
		PlanningToolsSkipReasonProviderUnsupported,
		PlanningToolsSkipReasonNoPortal,
		PlanningToolsSkipReasonNoRegistry,
		PlanningToolsSkipReasonPortalReadDenied,
	)
}

// ToolCallEntryPoint is a closed kept vocabulary set.
type ToolCallEntryPoint string

// ToolCallEntryPoint values match the kept reference.
const (
	ToolCallEntryPointRegistry     ToolCallEntryPoint = "registry"
	ToolCallEntryPointPlanningLoop ToolCallEntryPoint = "planning_loop"
	ToolCallEntryPointReactLoop    ToolCallEntryPoint = "react_loop"
	ToolCallEntryPointMcp          ToolCallEntryPoint = "mcp"
)

// ParseToolCallEntryPoint validates a ToolCallEntryPoint string.
func ParseToolCallEntryPoint(raw string) (ToolCallEntryPoint, error) {
	return parseEnum(
		"tool call entry point", raw,
		ToolCallEntryPointRegistry,
		ToolCallEntryPointPlanningLoop,
		ToolCallEntryPointReactLoop,
		ToolCallEntryPointMcp,
	)
}
