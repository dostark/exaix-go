package daemon

import (
	"context"
	"slices"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

func portalToolLimits(tools schemas.ToolsConfig) PortalToolLimits {
	grepMax := floorBoundedInt(tools.GrepSearch.MaxResults,
		toolLimitsMinGrep, toolLimitsMaxGrep, toolLimitsDefaultGrep)
	return PortalToolLimits{
		MaxResultBytes:  tools.MaxRoundReplayBytes,
		GrepMaxResults:  grepMax,
		GrepExcludeDirs: slices.Clone(tools.GrepSearch.ExcludeDirs),
	}
}

func guardrailEnabled(cfg schemas.Config) bool {
	return cfg.Guardrail != nil && cfg.Guardrail.Enabled
}

func planningGateGuardrailSkip(cfg schemas.Config) (leaf.PlanningToolsSkipReason, bool) {
	if !guardrailEnabled(cfg) {
		return "", false
	}
	return skipGuardrailUnported, true
}

func portedPlanningTools() []string {
	return []string{
		string(leaf.ToolReadFile), string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles), string(leaf.ToolGrepSearch),
		string(leaf.ToolSearchMemory),
	}
}

func freshPlanningToolsSpec(spec *PlanningToolsSpec) *PlanningToolsSpec {
	if spec == nil {
		return nil
	}
	copied := *spec
	copied.Loop.Offered = slices.Clone(spec.Loop.Offered)
	if spec.PromptBudget != nil {
		budget := *spec.PromptBudget
		copied.PromptBudget = &budget
	}
	return &copied
}

func normalizePlanningConfigs(cfg schemas.Config) (schemas.ToolsConfig, schemas.PlanningConfig) {
	tools := cfg.Tools
	if tools.ParallelCalls == "" {
		tools.ParallelCalls = leaf.ToolsRoundModeAuto
	}
	if tools.MaxCallsPerTurn == 0 {
		tools.MaxCallsPerTurn = leaf.DefaultToolsMaxCallsPerTurn
	}
	if tools.MaxConcurrentCalls == 0 {
		tools.MaxConcurrentCalls = leaf.DefaultToolsMaxConcurrentCalls
	}
	if tools.MaxResponseCalls == 0 {
		tools.MaxResponseCalls = leaf.DefaultToolsMaxResponseCalls
	}
	if tools.MaxCallArgumentBytes == 0 {
		tools.MaxCallArgumentBytes = leaf.DefaultToolsMaxCallArgumentBytes
	}
	if tools.MaxRoundReplayBytes == 0 {
		tools.MaxRoundReplayBytes = leaf.DefaultToolsMaxRoundReplayBytes
	}
	if tools.MaxResultTokens == 0 {
		tools.MaxResultTokens = leaf.DefaultToolsMaxResultTokens
	}
	planning := cfg.Planning
	planning.MaxToolRounds = float64(floorBoundedInt(planning.MaxToolRounds,
		minPlanningRounds, maxPlanningRounds, leaf.DefaultPlanningMaxToolRounds))
	planning.MaxToolResultTokens = float64(floorBoundedInt(planning.MaxToolResultTokens,
		minPlanningTokens, maxPlanningTokens, leaf.DefaultPlanningMaxToolResultTokens))
	planning.MaxToolCallsPerRound = float64(floorBoundedInt(planning.MaxToolCallsPerRound,
		minPlanningCalls, maxPlanningCalls, leaf.DefaultPlanningMaxToolCallsPerRound))
	return tools, planning
}

type planningGateState struct {
	snapshot    PlanningConfigSnapshot
	eligible    bool
	portalAlias string
	binding     PortalBinding
	skip        leaf.PlanningToolsSkipReason
}

func (c *PlanContinuation) configSnapshot() PlanningConfigSnapshot {
	if c.cfg.ConfigSource != nil {
		return c.cfg.ConfigSource()
	}
	return PlanningConfigSnapshot{}
}

func portalConfigured(portals []schemas.PortalPermissions, alias string) bool {
	return slices.ContainsFunc(portals, func(portal schemas.PortalPermissions) bool {
		return portal.Alias == alias
	})
}

func (c *PlanContinuation) prePlanningGate(
	ctx context.Context, admitted AdmittedIngress, snapshot PlanningConfigSnapshot,
	role string, parsed l0.ParsedRequestFile,
) planningGateState {
	state := planningGateState{snapshot: snapshot}
	planningCfg := snapshot.Config.Planning
	if !planningCfg.ToolsEnabled || int(planningCfg.MaxToolRounds) <= 1 {
		return state
	}
	replay := l0.RouteReplay(c.cfg.ProviderSelection)
	if replay != l0.ReplayGroupedRound && replay != l0.ReplayNativeConversation {
		state.skip = leaf.PlanningToolsSkipReasonProviderUnsupported
		return state
	}
	alias := ""
	if parsed.Frontmatter.Portal != nil {
		alias = *parsed.Frontmatter.Portal
	}
	if alias == "" || !portalConfigured(snapshot.Config.Portals, alias) {
		state.skip = leaf.PlanningToolsSkipReasonNoPortal
		return state
	}
	if c.cfg.Bindings == nil || c.cfg.BindingChecker == nil {
		state.skip = leaf.PlanningToolsSkipReasonPortalReadDenied
		return state
	}
	binding, found, err := c.cfg.Bindings(ctx, admitted.RequestSHA256, alias)
	if err != nil || !found || binding.Alias != alias ||
		c.cfg.BindingChecker(ctx, binding) != "" ||
		!l0.CheckPortalOperationAllowed(snapshot.Config.Portals, alias, role, leaf.PortalOperationRead) {
		state.skip = leaf.PlanningToolsSkipReasonPortalReadDenied
		return state
	}
	state.eligible = true
	state.portalAlias = alias
	state.binding = binding
	return state
}

func (c *PlanContinuation) engagePlanningTools(
	ctx context.Context, admitted AdmittedIngress, snapshot PlanningConfigSnapshot,
	gate planningGateState, run schemas.Run, loaded l1.LoadedBlueprint, prompt builtPrompt,
) (*PlanningToolsSpec, leaf.PlanningToolsSkipReason, error) {
	if reason, skipped := planningGateGuardrailSkip(snapshot.Config); skipped {
		return nil, reason, nil
	}
	grant := c.cfg.BlueprintGrant
	grant.Role = run.Agent.Blueprint
	grant.Generation = gate.binding.Generation
	grant.Read = true
	grant.Write = false
	access, err := l1.ResolveBlueprintAccess(&loaded, grant)
	if err != nil {
		//nolint:nilerr // A refused access keeps the existing no_granted_tools skip.
		return nil, skipNoGrantedTools, nil
	}
	offer := l0.ResolvePlanningToolOffer(access.PermittedTools, prompt.matchedTools, portedPlanningTools())
	if len(offer.Offered) == 0 {
		return nil, skipNoGrantedTools, nil
	}
	toolsCfg, planningCfg := normalizePlanningConfigs(snapshot.Config)
	policy, err := l0.ResolveToolsRoundPolicy(toolsCfg, planningCfg, leaf.ToolsRoundLoopPlanning)
	if err != nil {
		//nolint:nilerr // A refused policy keeps the existing no_granted_tools skip.
		return nil, skipNoGrantedTools, nil
	}
	if skip, denied := c.remoteDestinationSkip(snapshot); denied {
		return nil, skip, nil
	}
	if len(offer.Unported) > 0 {
		if err := c.appendRequired(ctx, EventPlanningToolsUnported, admitted,
			map[string]any{planningUnportedToolsField: offer.Unported}); err != nil {
			return nil, "", err
		}
	}
	maxRounds := floorBoundedInt(planningCfg.MaxToolRounds,
		minPlanningRounds, maxPlanningRounds, leaf.DefaultPlanningMaxToolRounds)
	budget := prompt.budget
	return &PlanningToolsSpec{
		Binding: gate.binding, PromptBudget: &budget,
		Loop: l0.PlanningLoopConfig{
			BasePrompt: prompt.text, Offered: offer.Offered, MaxRounds: maxRounds, Policy: policy,
			PortalAlias: gate.portalAlias, Replay: l0.RouteReplay(c.cfg.ProviderSelection),
			JSONSchema: planningLoopJSONSchema,
		},
	}, "", nil
}

func (c *PlanContinuation) remoteDestinationSkip(
	snapshot PlanningConfigSnapshot,
) (leaf.PlanningToolsSkipReason, bool) {
	selection := c.cfg.ProviderSelection
	if selection.Provider == leaf.ProviderMock {
		return "", false
	}
	if selection.Provider == "" {
		ai := snapshot.Config.AI
		if ai == nil || (ai.Provider != string(leaf.ProviderOpenAIChat) &&
			ai.Provider != string(leaf.ProviderOpenRouter)) {
			return "", false
		}
	}
	route, err := l0.ResolveRouteForSelection(snapshot.Config, c.cfg.RoutePlan, selection)
	if err != nil || c.cfg.RemoteCeiling == nil {
		return skipClassificationExceedsDestination, true
	}
	if route.Kind != l0.RouteKindOpenRouter && route.Kind != l0.RouteKindCompatibleChat {
		return skipClassificationExceedsDestination, true
	}
	ceiling, ok := c.cfg.RemoteCeiling(route)
	if !ok || leaf.DataClassificationRestricted.Exceeds(ceiling) {
		return skipClassificationExceedsDestination, true
	}
	return "", false
}

func (c *PlanContinuation) engagedPlanningTools(
	ctx context.Context, admitted AdmittedIngress, gate planningGateState,
	run schemas.Run, loaded l1.LoadedBlueprint, prompt builtPrompt, planning *planContextOutcome,
) (*PlanningToolsSpec, error) {
	if !gate.eligible {
		//nolint:nilnil // An ineligible gate uses the base single call.
		return nil, nil
	}
	toolsSpec, skip, err := c.engagePlanningTools(ctx, admitted, gate.snapshot, gate, run, loaded, prompt)
	if err != nil {
		return nil, err
	}
	if skip != "" {
		if err := c.journalPlanningToolsSkip(ctx, admitted, skip); err != nil {
			return nil, err
		}
	}
	if toolsSpec != nil {
		planning.classification = leaf.DataClassificationRestricted
	}
	return toolsSpec, nil
}

func (c *PlanContinuation) journalPlanningToolsSkip(
	ctx context.Context, admitted AdmittedIngress, reason leaf.PlanningToolsSkipReason,
) error {
	if err := c.appendRequired(ctx, EventPlanningToolsSkipped, admitted,
		map[string]any{fieldReasonCode: string(reason)}); err != nil {
		return err
	}
	c.cfg.Logger.Info(RecordRunGateSkipped, fieldRunID, string(admitted.RunID),
		fieldGate, "planning_tools", fieldReasonCode, string(reason))
	return nil
}

func (c *PlanContinuation) retryGateRefusal(
	ctx context.Context, snapshot PlanningConfigSnapshot, run schemas.Run, toolsSpec *PlanningToolsSpec,
) string {
	if c.cfg.BindingChecker == nil {
		return string(leaf.ProviderPortalBindingStale)
	}
	if refusal := c.cfg.BindingChecker(ctx, toolsSpec.Binding); refusal != "" {
		return refusal
	}
	if !l0.CheckPortalOperationAllowed(snapshot.Config.Portals, toolsSpec.Binding.Alias,
		run.Agent.Blueprint, leaf.PortalOperationRead) {
		return string(leaf.PlanningToolsSkipReasonPortalReadDenied)
	}
	return ""
}
