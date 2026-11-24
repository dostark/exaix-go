package schemas

import (
	"fmt"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyFallbackStep  = "fallbackStep"
	keyBackoffMs     = "backoffMs"
	keyCompensate    = "compensate"
	keyArgs          = "args"
	keyType2         = "type"
	keyExecutionMode = "execution_mode"
	keyDependsOn     = "dependsOn"
	keyInput         = "input"
	keySourceInput   = "source"
	keyTransform     = "transform"
	keyTransformArgs = "transformArgs"
	keyFeedbackStep  = "feedbackStepId"
	keyInputStepID   = "stepId"
	keyRetry         = "retry"
	keyMaxAttempts   = "maxAttempts"
	keyOnError       = "onError"
	keyEvaluate      = "evaluate"
	keyLoop          = "loop"
	keyDefaultBranch = "default"
	keyConsensus     = "consensus"
	keyVotingStep    = "voting"
	keyTier          = "tier"
	keyParallel      = "parallel"
	keyMergeFrom     = "mergeFromGroups"
	keyStrategy2     = "strategy"
	keyPin           = "pin"
	keyDelegateCycle = "delegateCycle"
	keyRequireChange = "requireChangedPaths"
	keyReview        = "review"

	// Defaults.
	defaultFlowTransform = "passthrough"

	// Names.
	fieldBranchDefault = "default"

	// Flow.
	defaultFlowMaxRetries = 1
	minFlowMaxRetries     = 1
	maxFlowMaxRetries     = 5
	// Flow steps.
	defaultFlowStepBackoffMs = 1000

	// Other.
	minGateRetryEvals = 2
)

// ToolCall is one compensating tool call.
type ToolCall struct {
	Tool        string
	Args        Field[map[string]Value]
	Params      Field[map[string]Value]
	Description Field[string]
}

// FlowStepOnError is the error policy of a flow step.
type FlowStepOnError struct {
	Action       leaf.FlowStepOnErrorAction
	FallbackStep Field[string]
	MaxRetries   int
	BackoffMs    int
	Compensate   Field[[]ToolCall]
}

// FlowStepInput tells where a step reads its input.
type FlowStepInput struct {
	Source         leaf.FlowInputSource
	StepID         Field[string]
	From           Field[[]string]
	Transform      string
	TransformArgs  Field[Value]
	FeedbackStepID Field[string]
}

// FlowStepRetry bounds the attempts of a step.
type FlowStepRetry struct {
	MaxAttempts int
	BackoffMs   int
}

// SessionDelegateCycleConfig configures a session_delegate_cycle step.
type SessionDelegateCycleConfig struct {
	RequireChangedPaths bool
	Review              GateEvaluate
}

// FlowStep is one step of a flow.
type FlowStep struct {
	ID              string
	Name            string
	Type            leaf.FlowStepType
	AgentRole       string
	ExecutionMode   leaf.FlowStepExecutionMode
	PermittedTools  Field[[]leaf.ToolName]
	DependsOn       []string
	Input           FlowStepInput
	Condition       Field[string]
	Timeout         Field[float64]
	Retry           FlowStepRetry
	OnError         Field[FlowStepOnError]
	Evaluate        Field[GateEvaluate]
	Loop            Field[FeedbackLoop]
	Branches        Field[[]BranchCondition]
	Default         Field[string]
	Consensus       Field[ConsensusConfig]
	Voting          Field[VotingGroupConfig]
	Skills          Field[[]string]
	OutputContract  Field[leaf.OutputContract]
	Tier            Field[leaf.ProviderCostTier]
	Namespace       Field[FlowStepNamespace]
	Parallel        Field[FlowParallelConfig]
	MergeFromGroups Field[[]string]
	MergeMode       Field[ParallelMergeMode]
	Strategy        Field[leaf.ExecutionStrategyName]
	Effort          Field[EffortDeclaration]
	Thinking        Field[ThinkingDeclaration]
	Binding         Field[BindingSpec]
	Pin             Field[StepPin]
	DelegateCycle   Field[SessionDelegateCycleConfig]
}

func registerFlowStepDecoders(registry map[string]Decoder) {
	registry["flow.FlowStepSchema"] = yamlStructuredDecoder(decodeFlowStepValue)
	registry["flow.ZFlowStepOnError"] = yamlStructuredDecoder(decodeFlowStepOnErrorValue)
}

func decodeToolCallValue(val Value, base Path) (ToolCall, error) {
	known := []string{keyTool, keyArgs, keyParams, keyDescription}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ToolCall{}, &ValidationError{Issues: issues}
	}
	var out ToolCall
	out.Tool, issues = decodeCompensationTool(kept, base, issues)
	out.Args, issues = optionalJSONObject(kept, keyArgs, base, issues)
	out.Params, issues = optionalJSONObject(kept, keyParams, base, issues)
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	if len(issues) == 0 && !out.Args.IsSet() && !out.Params.IsSet() {
		issues = append(issues, Issue{Path: base, Code: IssueCustom, Message: "Tool call must provide args or params"})
	}
	if len(issues) > 0 {
		return ToolCall{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeCompensationTool(kept map[string]Value, base Path, issues []Issue) (string, []Issue) {
	name, next := requireString(kept, keyTool, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	canonical := canonicalizeToolName(name)
	if _, err := leaf.ParseMCPToolName(canonical); err != nil {
		return "", append(next, Issue{
			Path: base.Append(KeySeg(keyTool)), Code: IssueInvalidValue, Message: "unknown tool name " + name,
		})
	}
	return canonical, next
}

func optionalJSONObject(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[map[string]Value], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[map[string]Value](), issues
	}
	if v.Kind != KindMap {
		return Absent[map[string]Value](), append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedObject,
		})
	}
	return Set(v.Fields), issues
}

func decodeFlowStepOnErrorValue(val Value, base Path) (FlowStepOnError, error) {
	known := []string{keyAction, keyFallbackStep, keyMaxRetries, keyBackoffMs, keyCompensate}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowStepOnError{}, &ValidationError{Issues: issues}
	}
	var out FlowStepOnError
	out.Action, issues = requireEnum(kept, keyAction, leaf.ParseFlowStepOnErrorAction, base, issues)
	out.FallbackStep, issues = optionalStringField(kept, keyFallbackStep, base, issues)
	out.MaxRetries, issues = optionalIntDefault(
		kept, keyMaxRetries, defaultFlowMaxRetries, rangeInt(minFlowMaxRetries, maxFlowMaxRetries), base, issues,
	)
	out.BackoffMs, issues = optionalIntDefault(kept, keyBackoffMs, defaultFlowStepBackoffMs, minInt(1), base, issues)
	out.Compensate, issues = optionalDecodedList(kept, keyCompensate, base, decodeToolCallValue, issues)
	if len(issues) > 0 {
		return FlowStepOnError{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowStepInputValue(val Value, base Path) (FlowStepInput, error) {
	known := []string{keySourceInput, keyInputStepID, keyFrom, keyTransform, keyTransformArgs, keyFeedbackStep}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowStepInput{}, &ValidationError{Issues: issues}
	}
	var out FlowStepInput
	out.Source, issues = optionalEnumDefault(
		kept, keySourceInput, leaf.FlowInputSourceRequest, leaf.ParseFlowInputSource, base, issues,
	)
	out.StepID, issues = optionalStringField(kept, keyInputStepID, base, issues)
	out.From, issues = optionalStringList(kept, keyFrom, base, issues)
	out.Transform, issues = optionalNonEmptyOrDefault(kept, keyTransform, defaultFlowTransform, base, issues)
	if tv, ok := kept[keyTransformArgs]; ok {
		out.TransformArgs = Set(tv)
	}
	out.FeedbackStepID, issues = optionalStringField(kept, keyFeedbackStep, base, issues)
	if len(issues) > 0 {
		return FlowStepInput{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowStepRetryValue(val Value, base Path) (FlowStepRetry, error) {
	kept, issues := decodeObjectKeys(val, []string{keyMaxAttempts, keyBackoffMs}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowStepRetry{}, &ValidationError{Issues: issues}
	}
	var out FlowStepRetry
	out.MaxAttempts, issues = optionalIntDefault(kept, keyMaxAttempts, 1, minInt(1), base, issues)
	out.BackoffMs, issues = optionalIntDefault(kept, keyBackoffMs, defaultFlowStepBackoffMs, minInt(0), base, issues)
	if len(issues) > 0 {
		return FlowStepRetry{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeDelegateCycleValue(val Value, base Path) (SessionDelegateCycleConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyRequireChange, keyReview}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return SessionDelegateCycleConfig{}, &ValidationError{Issues: issues}
	}
	out := SessionDelegateCycleConfig{RequireChangedPaths: true}
	if rv, ok := kept[keyRequireChange]; ok && (rv.Kind != KindBool || !rv.Bool) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyRequireChange)), Code: IssueInvalidValue, Message: "expected true",
		})
	}
	out.Review, issues = decodeRequiredObject(kept, keyReview, base, decodeGateEvaluateValue, issues)
	if len(issues) == 0 && out.Review.OnFail != leaf.FlowGateOnFailHalt {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyReview)).Append(KeySeg(keyOnFail)), Code: IssueCustom,
			Message: fmt.Sprintf("session_delegate_cycle's review.onFail only supports %q", leaf.FlowGateOnFailHalt),
		})
	}
	if len(issues) > 0 {
		return SessionDelegateCycleConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func flowStepKeys() []string {
	return []string{
		keyID2, keyName, keyType2, keyAgentRole, keyExecutionMode, keyPermittedTools, keyDependsOn, keyInput,
		keyCondition, keyTimeout, keyRetry, keyOnError, keyEvaluate, keyLoop, keyBranches, keyDefaultBranch,
		keyConsensus, keyVotingStep, keySkills, keyOutputContract, keyTier, keyNamespaceStep, keyParallel,
		keyMergeFrom, keyMergeMode, keyStrategy2, keyEffort, keyThinking, keyBinding, keyPin, keyDelegateCycle,
	}
}

func decodeFlowStepValue(val Value, base Path) (FlowStep, error) {
	kept, issues := decodeObjectKeys(val, flowStepKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowStep{}, &ValidationError{Issues: issues}
	}
	var out FlowStep
	issues = decodeFlowStepIdentity(kept, &out, base, issues)
	issues = decodeFlowStepPolicies(kept, &out, base, issues)
	issues = decodeFlowStepRouting(kept, &out, base, issues)
	issues = decodeFlowStepModel(kept, &out, base, issues)
	issues = append(issues, validateFlowStep(out, base)...)
	if len(issues) > 0 {
		return FlowStep{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFlowStepIdentity(kept map[string]Value, out *FlowStep, base Path, issues []Issue) []Issue {
	out.ID, issues = requireBounded(kept, keyID2, 1, 0, base, issues)
	out.Name, issues = requireBounded(kept, keyName, 1, 0, base, issues)
	out.Type, issues = optionalEnumDefault(kept, keyType2, leaf.FlowStepTypeAgent, leaf.ParseFlowStepType, base, issues)
	out.AgentRole, issues = requireBounded(kept, keyAgentRole, 1, 0, base, issues)
	out.ExecutionMode, issues = optionalEnumDefault(
		kept, keyExecutionMode, leaf.FlowStepExecutionDeclared, leaf.ParseFlowStepExecutionMode, base, issues,
	)
	out.PermittedTools, issues = optionalDecoded(kept, keyPermittedTools, base, decodeSkillToolList, issues)
	out.DependsOn, issues = optionalStringSliceDefault(kept, keyDependsOn, []string{}, base, issues)
	out.Skills, issues = optionalStringList(kept, keySkills, base, issues)
	out.OutputContract, issues = optionalEnumField(kept, keyOutputContract, leaf.ParseOutputContract, base, issues)
	out.Tier, issues = optionalEnumField(kept, keyTier, leaf.ParseProviderCostTier, base, issues)
	return issues
}

func decodeFlowStepPolicies(kept map[string]Value, out *FlowStep, base Path, issues []Issue) []Issue {
	out.Input, issues = decodeDefaultedObject(kept, keyInput, base, decodeFlowStepInputValue, issues)
	out.Retry, issues = decodeDefaultedObject(kept, keyRetry, base, decodeFlowStepRetryValue, issues)
	out.Condition, issues = optionalStringField(kept, keyCondition, base, issues)
	out.Timeout, issues = optionalFloatField(kept, keyTimeout, posFloat(), base, issues)
	out.OnError, issues = optionalDecoded(kept, keyOnError, base, decodeFlowStepOnErrorValue, issues)
	out.Evaluate, issues = optionalDecoded(kept, keyEvaluate, base, decodeGateEvaluateValue, issues)
	out.Loop, issues = optionalDecoded(kept, keyLoop, base, decodeFeedbackLoopValue, issues)
	return issues
}

func decodeFlowStepRouting(kept map[string]Value, out *FlowStep, base Path, issues []Issue) []Issue {
	out.Branches, issues = optionalDecodedList(kept, keyBranches, base, decodeBranchConditionValue, issues)
	out.Default, issues = optionalStringField(kept, keyDefaultBranch, base, issues)
	out.Consensus, issues = optionalDecoded(kept, keyConsensus, base, decodeConsensusConfigValue, issues)
	out.Voting, issues = optionalDecoded(kept, keyVotingStep, base, decodeVotingGroupConfigValue, issues)
	out.Namespace, issues = optionalDecoded(kept, keyNamespaceStep, base, decodeFlowStepNamespaceValue, issues)
	out.Parallel, issues = optionalDecoded(kept, keyParallel, base, decodeFlowParallelConfigValue, issues)
	out.MergeFromGroups, issues = optionalStringList(kept, keyMergeFrom, base, issues)
	out.MergeMode, issues = optionalEnumField(kept, keyMergeMode, ParseParallelMergeMode, base, issues)
	return issues
}

func decodeFlowStepModel(kept map[string]Value, out *FlowStep, base Path, issues []Issue) []Issue {
	out.Strategy, issues = optionalEnumField(kept, keyStrategy2, leaf.ParseExecutionStrategyName, base, issues)
	out.Effort, issues = optionalEnumField(kept, keyEffort, ParseEffortDeclaration, base, issues)
	out.Thinking, issues = optionalDecoded(kept, keyThinking, base, adaptIssues(decodeThinkingDeclarationValue), issues)
	out.Binding, issues = optionalDecoded(kept, keyBinding, base, decodeBindingSpecValue, issues)
	out.Pin, issues = optionalDecoded(kept, keyPin, base, decodeStepPinValue, issues)
	out.DelegateCycle, issues = optionalDecoded(kept, keyDelegateCycle, base, decodeDelegateCycleValue, issues)
	return issues
}

// decodeDefaultedObject decodes a nested object that defaults to the decoding of an empty object.
func decodeDefaultedObject[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (T, []Issue) {
	v, ok := fields[key]
	if !ok {
		v = Value{Kind: KindMap, Fields: map[string]Value{}}
	}
	parsed, err := decode(v, base.Append(KeySeg(key)))
	if err != nil {
		var zero T
		return zero, append(issues, extractIssues(err)...)
	}
	return parsed, issues
}

func custom(base Path, field, message string) Issue {
	return Issue{Path: base.Append(KeySeg(field)), Code: IssueCustom, Message: message}
}

func validateFlowStep(step FlowStep, base Path) []Issue {
	checks := [][]Issue{
		validateGateLoopFields(step, base),
		validateBranchPolicies(step, base),
		validateStepAgentOnlyFields(step, base),
		validateDelegateCycleStep(step, base),
		validateStepBindingAndPin(step, base),
	}
	return slices.Concat(checks...)
}

func validateGateLoopFields(step FlowStep, base Path) []Issue {
	var issues []Issue
	isGate := step.Type == leaf.FlowStepTypeGate
	if step.Loop.IsSet() && !isGate {
		issues = append(issues, custom(base, keyLoop, "loop is valid on gate steps only"))
	}
	if isGate && step.Loop.IsSet() && (step.Loop.Value.MaxIterations.IsSet() || step.Loop.Value.TargetScore.IsSet()) {
		issues = append(issues, custom(base, keyLoop, "gate loops use evaluate.maxRetries and threshold"))
	}
	if isGate && step.Evaluate.IsSet() && step.Evaluate.Value.OnFail == leaf.FlowGateOnFailRetry &&
		step.Evaluate.Value.MaxRetries < minGateRetryEvals {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyEvaluate)).Append(KeySeg(keyMaxRetries)), Code: IssueCustom,
			Message: "a retrying gate needs maxRetries >= 2",
		})
	}
	return issues
}

func validateBranchPolicies(step FlowStep, base Path) []Issue {
	fields := controlPolicyFields(step)
	issues := make([]Issue, 0, len(fields))
	for _, field := range fields {
		issues = append(issues, custom(base, field, "Invalid control policy: "+field))
	}
	return issues
}

// controlPolicyFields names the fields that a step type may not set.
func controlPolicyFields(step FlowStep) []string {
	var fields []string
	if step.Type == leaf.FlowStepTypeBranch {
		fields = branchOnlyForbiddenFields(step)
	} else {
		if step.Branches.IsSet() {
			fields = append(fields, keyBranches)
		}
		if step.Default.IsSet() {
			fields = append(fields, fieldBranchDefault)
		}
	}
	if (step.Type == leaf.FlowStepTypeBranch || step.Type == leaf.FlowStepTypeGate) && step.Retry.MaxAttempts > 1 {
		fields = append(fields, keyRetry)
	}
	return fields
}

func branchOnlyForbiddenFields(step FlowStep) []string {
	var fields []string
	if step.ExecutionMode != leaf.FlowStepExecutionDeclared {
		fields = append(fields, keyExecutionMode)
	}
	if step.Condition.IsSet() {
		fields = append(fields, keyCondition)
	}
	if step.OnError.IsSet() {
		fields = append(fields, keyOnError)
	}
	return fields
}

func validateStepAgentOnlyFields(step FlowStep, base Path) []Issue {
	var issues []Issue
	if step.Strategy.IsSet() {
		if step.ExecutionMode == leaf.FlowStepExecutionDynamic {
			issues = append(issues, custom(base, keyStrategy2,
				"strategy is invalid on a DYNAMIC step — DYNAMIC already selects tools at runtime"))
		}
		if step.Type != leaf.FlowStepTypeAgent {
			issues = append(issues, custom(base, keyStrategy2, "strategy is only valid on an agent-type step"))
		}
	}
	if step.Effort.IsSet() && step.Type != leaf.FlowStepTypeAgent {
		issues = append(issues, custom(base, keyEffort, "effort is only valid on an agent-type step"))
	}
	if step.Thinking.IsSet() && step.Type != leaf.FlowStepTypeAgent {
		issues = append(issues, custom(base, keyThinking, "thinking is only valid on an agent-type step"))
	}
	return issues
}

func validateDelegateCycleStep(step FlowStep, base Path) []Issue {
	if step.Type != leaf.FlowStepTypeSessionDelegateCycle {
		if step.DelegateCycle.IsSet() {
			return []Issue{
				custom(base, keyDelegateCycle, "delegateCycle is only valid on a session_delegate_cycle step"),
			}
		}
		return nil
	}
	var issues []Issue
	if !step.DelegateCycle.IsSet() {
		issues = append(issues, custom(base, keyDelegateCycle,
			"delegateCycle config is required on a session_delegate_cycle step"))
	}
	if step.Strategy.IsSet() {
		issues = append(issues, custom(base, keyStrategy2, "strategy is invalid on a session_delegate_cycle step"))
	}
	if step.ExecutionMode == leaf.FlowStepExecutionDynamic {
		issues = append(issues, custom(base, keyExecutionMode,
			"execution_mode: dynamic is invalid on a session_delegate_cycle step"))
	}
	return issues
}

func bindingStepTypes() []leaf.FlowStepType {
	return []leaf.FlowStepType{
		leaf.FlowStepTypeAgent, leaf.FlowStepTypeGate, leaf.FlowStepTypeBranch, leaf.FlowStepTypeConsensus,
		leaf.FlowStepTypeSessionDelegateCycle,
	}
}

func validateStepBindingAndPin(step FlowStep, base Path) []Issue {
	var issues []Issue
	allowed := bindingStepTypes()
	if !slices.Contains(allowed, step.Type) && (step.Binding.IsSet() || step.Pin.IsSet()) {
		names := make([]string, len(allowed))
		for i, t := range allowed {
			names[i] = string(t)
		}
		issues = append(issues, custom(base, keyBinding,
			"binding and pin are only valid on "+strings.Join(names, ", ")+" step types"))
	}
	if step.Pin.IsSet() && !step.Binding.IsSet() {
		issues = append(issues, custom(base, keyPin, "pin requires a binding on the same step"))
	}
	if step.Pin.IsSet() && step.Binding.IsSet() {
		for _, field := range step.Pin.Value.Fields {
			if !step.Binding.Value.Has(field) {
				issues = append(issues, Issue{
					Path: base.Append(KeySeg(keyPin)).Append(KeySeg(keyFields)), Code: IssueCustom,
					Message: fmt.Sprintf("pinned field %q must be set in the step's binding", field),
				})
			}
		}
	}
	return issues
}
