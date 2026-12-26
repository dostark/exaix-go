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

// PlanningToolLoopStopReason is a closed kept vocabulary set.
type PlanningToolLoopStopReason string

// PlanningToolLoopStopReason values match the kept reference.
const (
	PlanningToolLoopStopReasonNoToolCalls      PlanningToolLoopStopReason = "no_tool_calls"
	PlanningToolLoopStopReasonRoundCap         PlanningToolLoopStopReason = "round_cap"
	PlanningToolLoopStopReasonGuardrailBlocked PlanningToolLoopStopReason = "guardrail_blocked"
	PlanningToolLoopStopReasonEmptyFinal       PlanningToolLoopStopReason = "empty_final"
)

// PlanningToolsSkipReason is a closed kept vocabulary set.
type PlanningToolsSkipReason string

// PlanningToolsSkipReason values match the kept reference.
const (
	PlanningToolsSkipReasonProviderUnsupported PlanningToolsSkipReason = "provider_unsupported"
	PlanningToolsSkipReasonNoPortal            PlanningToolsSkipReason = "no_portal"
	PlanningToolsSkipReasonNoRegistry          PlanningToolsSkipReason = "no_registry"
	PlanningToolsSkipReasonPortalReadDenied    PlanningToolsSkipReason = "portal_read_denied"
)

// ToolCallEntryPoint is a closed kept vocabulary set.
type ToolCallEntryPoint string

// ToolCallEntryPoint values match the kept reference.
const (
	ToolCallEntryPointRegistry     ToolCallEntryPoint = "registry"
	ToolCallEntryPointPlanningLoop ToolCallEntryPoint = "planning_loop"
	ToolCallEntryPointReactLoop    ToolCallEntryPoint = "react_loop"
	ToolCallEntryPointMcp          ToolCallEntryPoint = "mcp"
)

// CircuitState is a closed kept vocabulary set.
type CircuitState string

// CircuitState values match the kept reference.
const (
	CircuitStateClosed   CircuitState = "closed"
	CircuitStateOpen     CircuitState = "open"
	CircuitStateHalfOpen CircuitState = "half-open"
)
