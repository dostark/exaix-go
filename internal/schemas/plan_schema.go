package schemas

import (
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyParams  = "params"
	keyTimeout = "timeout"
)

const (
	// Config keys.
	keyRequestID           = "request_id"
	keyUpdatedAt           = "updated_at"
	keyTargetBranch        = "target_branch"
	keyTotalTokens         = "total_tokens"
	keyTokenProvider       = "token_provider"
	keyTokenModel          = "token_model"
	keyTokenCostUSD        = "token_cost_usd" //nolint:gosec // Schema field name, not a credential.
	keyApprovedBy          = "approved_by"
	keyApprovedAt          = "approved_at"
	keyRejectedBy          = "rejected_by"
	keyRejectedAt          = "rejected_at"
	keyRejectionReason     = "rejection_reason"
	keyReviewedBy          = "reviewed_by"
	keyResolvedSkills      = "resolved_skills"
	keyAmendmentID         = "amendment_id"
	keyAmendmentProposedAt = "amendment_proposed_at"
	keyActions             = "actions"
	keyStep                = "step"
	keySuccessCriteriaPlan = "successCriteria"
	keyDependencies        = "dependencies"
	keyRollback            = "rollback"
	keyEstimatedDuration   = "estimatedDuration"
	keyRisks               = "risks"
	keyAnalysis            = "analysis"
	keySecurity            = "security"
	keyQA                  = "qa"
	keyPerformance         = "performance"

	// Defaults.
	defaultPlanRequestID = "unknown"

	// MaxPlanSteps limits the number of steps in one execution plan.
	MaxPlanSteps = 50
	// Plans.
	maxPlanTitleLength = 200
)

// PlanAction is one tool call that a plan step performs.
type PlanAction struct {
	Tool        string
	Params      map[string]Value
	Description Field[string]
}

// PlanStep is one ordered step of an execution plan.
type PlanStep struct {
	Step            int
	Title           string
	Description     string
	Actions         Field[[]PlanAction]
	SuccessCriteria Field[[]string]
	Dependencies    Field[[]Value]
	Rollback        Field[string]
}

// Plan is a plan document body. Report plans carry the specialized sections instead of steps.
type Plan struct {
	Title             Field[string]
	Subject           Field[string]
	Description       string
	Steps             Field[[]PlanStep]
	EstimatedDuration Field[string]
	Risks             Field[[]string]
	Analysis          Field[Value]
	Security          Field[Value]
	QA                Field[Value]
	Performance       Field[Value]
	Extra             map[string]Value
}

// PlanFrontmatter holds the frontmatter of a plan file. The decoder never reads the clock or a
// random source, so an omitted trace_id or created_at stays absent. The caller supplies them.
type PlanFrontmatter struct {
	TraceID             Field[string]
	RequestID           string
	AgentRole           Field[string]
	Status              leaf.PlanStatus
	CreatedAt           Field[string]
	UpdatedAt           Field[string]
	Portal              Field[string]
	TargetBranch        Field[string]
	Priority            Field[Value]
	Timeout             Field[string]
	InputTokens         Field[Value]
	OutputTokens        Field[Value]
	TotalTokens         Field[Value]
	TokenProvider       Field[string]
	TokenModel          Field[string]
	TokenCostUSD        Field[Value]
	ApprovedBy          Field[string]
	ApprovedAt          Field[string]
	RejectedBy          Field[string]
	RejectedAt          Field[string]
	RejectionReason     Field[string]
	ReviewedBy          Field[string]
	Skills              Field[[]string]
	ResolvedSkills      Field[[]SkillPin]
	RequestAnalysis     Field[RequestAnalysis]
	Subject             Field[string]
	AmendmentID         Field[string]
	AmendmentProposedAt Field[string]
	Extra               map[string]Value
}

func registerPlanSchemaDecoders(registry map[string]Decoder) {
	registry["plan_schema.PlanActionSchema"] = yamlStructuredDecoder(decodePlanActionValue)
	registry["plan_schema.PlanStepSchema"] = yamlStructuredDecoder(decodePlanStepValue)
	registry["plan_schema.PlanSchema"] = yamlStructuredDecoder(decodePlanValue)
	registry["plan_schema.PlanFrontmatterSchema"] = yamlStructuredDecoder(decodePlanFrontmatterValue)
}

func executionToolNames() []string {
	return []string{
		string(leaf.ToolReadFile), string(leaf.ToolWriteFile), string(leaf.ToolListDirectory),
		string(leaf.ToolSearchFiles), string(leaf.ToolCreateDirectory), string(leaf.ToolRunCommand),
		string(leaf.ToolFetchURL), string(leaf.ToolGrepSearch), string(leaf.ToolMoveFile), string(leaf.ToolCopyFile),
		string(leaf.ToolDeleteFile), string(leaf.ToolGitInfo), string(leaf.ToolDenoTask), string(leaf.ToolPatchFile),
		string(leaf.ToolQueryRelationships), string(leaf.ToolWhoDependsOn), string(leaf.ToolQuerySymbols),
		string(leaf.ToolGetModuleDependencies), string(leaf.ToolRememberFact), string(leaf.ToolSearchMemory),
	}
}

func decodePlanActionValue(val Value, base Path) (PlanAction, error) {
	kept, issues := decodeObjectKeys(val, []string{keyTool, keyParams, keyDescription}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PlanAction{}, &ValidationError{Issues: issues}
	}
	var out PlanAction
	out.Tool, issues = requireBounded(kept, keyTool, 1, 0, base, issues)
	if out.Tool != "" && !slices.Contains(executionToolNames(), canonicalizeToolName(out.Tool)) {
		issues = append(issues, Issue{
			Path: base.Append(KeySeg(keyTool)), Code: IssueCustom,
			Message: "tool must be one of " + strings.Join(executionToolNames(), ", "),
		})
	}
	pv, ok := kept[keyParams]
	switch {
	case !ok || pv.Kind != KindMap:
		issues = append(
			issues, Issue{Path: base.Append(KeySeg(keyParams)), Code: IssueInvalidType, Message: msgExpectedObject},
		)
	default:
		out.Params = pv.Fields
	}
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	if len(issues) > 0 {
		return PlanAction{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePlanDependency(val Value, base Path) (Value, error) {
	switch val.Kind {
	case KindInt, KindFloat:
		if _, issues := parseIntBounded(val, base, minInt(1)); len(issues) > 0 {
			return Value{}, &ValidationError{Issues: issues}
		}
	case KindString:
		if val.Text == "" {
			return Value{}, &ValidationError{
				Issues: []Issue{{Path: base, Code: IssueTooSmall, Message: msgMustNotBeEmpty}},
			}
		}
	default:
		return Value{}, &ValidationError{
			Issues: []Issue{{Path: base, Code: IssueInvalidType, Message: "expected step number or id"}},
		}
	}
	return val, nil
}

func decodePlanStepValue(val Value, base Path) (PlanStep, error) {
	known := []string{
		keyStep, keyTitle, keyDescription, keyActions, keySuccessCriteriaPlan, keyDependencies, keyRollback,
	}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PlanStep{}, &ValidationError{Issues: issues}
	}
	var out PlanStep
	out.Step, issues = requireIntBounded(kept, keyStep, minInt(1), base, issues)
	out.Title, issues = requireBounded(kept, keyTitle, 1, maxPlanTitleLength, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Actions, issues = optionalDecodedList(kept, keyActions, base, decodePlanActionValue, issues)
	out.SuccessCriteria, issues = optionalStringList(kept, keySuccessCriteriaPlan, base, issues)
	out.Dependencies, issues = optionalDecodedList(kept, keyDependencies, base, decodePlanDependency, issues)
	out.Rollback, issues = optionalStringField(kept, keyRollback, base, issues)
	if len(issues) > 0 {
		return PlanStep{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func planKeys() []string {
	return []string{
		keyTitle, keySubject, keyDescription, keySteps, keyEstimatedDuration, keyRisks, keyAnalysis, keySecurity,
		keyQA, keyPerformance,
	}
}

func decodePlanValue(val Value, base Path) (Plan, error) {
	kept, issues := decodeObjectKeys(val, planKeys(), UnknownKeysPassthrough, base)
	if val.Kind != KindMap {
		return Plan{}, &ValidationError{Issues: issues}
	}
	var out Plan
	out.Title, issues = optionalBounded(kept, keyTitle, 1, maxPlanTitleLength, base, issues)
	out.Subject, issues = optionalBounded(kept, keySubject, 1, maxPlanTitleLength, base, issues)
	out.Description, issues = requireBounded(kept, keyDescription, 1, 0, base, issues)
	out.Steps, issues = decodePlanSteps(kept, base, issues)
	out.EstimatedDuration, issues = optionalStringField(kept, keyEstimatedDuration, base, issues)
	out.Risks, issues = optionalStringList(kept, keyRisks, base, issues)
	out.Analysis, issues = optionalShaped(kept, keyAnalysis, analysisShape(), base, issues)
	out.Security, issues = optionalShaped(kept, keySecurity, securityShape(), base, issues)
	out.QA, issues = optionalShaped(kept, keyQA, qaShape(), base, issues)
	out.Performance, issues = optionalShaped(kept, keyPerformance, performanceShape(), base, issues)
	out.Extra = extraFields(kept, planKeys())
	if len(issues) == 0 && !out.Steps.IsSet() && !out.Analysis.IsSet() && !out.Security.IsSet() &&
		!out.QA.IsSet() && !out.Performance.IsSet() {
		issues = append(issues, Issue{
			Path: base, Code: IssueCustom,
			Message: "Plan must contain either 'steps' for execution plans or at least one specialized field " +
				"(analysis, security, qa, performance) for analysis reports",
		})
	}
	if len(issues) > 0 {
		return Plan{}, &ValidationError{Issues: issues}
	}
	if !out.Title.IsSet() && out.Subject.IsSet() {
		out.Title = out.Subject
	}
	return out, nil
}

func decodePlanSteps(kept map[string]Value, base Path, issues []Issue) (Field[[]PlanStep], []Issue) {
	steps, next := optionalDecodedList(kept, keySteps, base, decodePlanStepValue, issues)
	if steps.IsSet() && len(next) == len(issues) {
		if n := len(steps.Value); n < 1 || n > MaxPlanSteps {
			next = append(
				next, Issue{Path: base.Append(KeySeg(keySteps)), Code: IssueTooBig, Message: "must hold 1 to 50 steps"},
			)
		}
	}
	return steps, next
}

func dateOrString(fields map[string]Value, key string, base Path, issues []Issue) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	switch v.Kind {
	case KindString, KindDatetime, KindLocalDatetime, KindDate:
		return Set(v.Text), issues
	default:
		return Absent[string](), append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedString,
		})
	}
}

func planFrontmatterKeys() []string {
	return []string{
		keyTraceID, keyRequestID, keyAgentRole, keyStatus, keyCreatedAt, keyUpdatedAt, keyPortal, keyTargetBranch,
		keyPriority, keyTimeout, keyInputTokens, keyOutputTokens, keyTotalTokens, keyTokenProvider, keyTokenModel,
		keyTokenCostUSD, keyApprovedBy, keyApprovedAt, keyRejectedBy, keyRejectedAt, keyRejectionReason,
		keyReviewedBy, keySkills, keyResolvedSkills, keyRequestAnalysis, keySubject, keyAmendmentID,
		keyAmendmentProposedAt,
	}
}

func decodePlanFrontmatterValue(val Value, base Path) (PlanFrontmatter, error) {
	kept, issues := decodeObjectKeys(val, planFrontmatterKeys(), UnknownKeysPassthrough, base)
	if val.Kind != KindMap {
		return PlanFrontmatter{}, &ValidationError{Issues: issues}
	}
	var out PlanFrontmatter
	out.RequestID, issues = optionalNonEmptyOrDefault(kept, keyRequestID, defaultPlanRequestID, base, issues)
	out.Status, issues = requireEnum(kept, keyStatus, leaf.ParsePlanStatus, base, issues)
	out.CreatedAt, issues = dateOrString(kept, keyCreatedAt, base, issues)
	out.UpdatedAt, issues = dateOrString(kept, keyUpdatedAt, base, issues)
	issues = decodePlanFrontmatterStrings(kept, &out, base, issues)
	issues = decodePlanFrontmatterNumbers(kept, &out, base, issues)
	out.Skills, issues = optionalStringList(kept, keySkills, base, issues)
	out.ResolvedSkills, issues = optionalDecoded(kept, keyResolvedSkills, base, decodeSkillPinVectorValue, issues)
	out.RequestAnalysis, issues = optionalDecoded(kept, keyRequestAnalysis, base, decodeRequestAnalysisValue, issues)
	if av, ok := kept[keyAmendmentID]; ok {
		out.AmendmentID, issues = optionalUUIDField(av, base.Append(KeySeg(keyAmendmentID)), issues)
	}
	out.Extra = extraFields(kept, planFrontmatterKeys())
	if len(issues) > 0 {
		return PlanFrontmatter{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func optionalNonEmptyOrDefault(
	fields map[string]Value,
	key, fallback string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	field, next := optionalStringField(fields, key, base, issues)
	return ApplyDefault(field, fallback), next
}

func optionalUUIDField(v Value, p Path, issues []Issue) (Field[string], []Issue) {
	if v.Kind != KindString {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if !isValidUUID(v.Text) {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidString, Message: msgInvalidUUID})
	}
	return Set(v.Text), issues
}

func decodePlanFrontmatterStrings(
	kept map[string]Value,
	out *PlanFrontmatter,
	base Path,
	issues []Issue,
) []Issue {
	targets := []struct {
		key string
		dst *Field[string]
	}{
		{keyTraceID, &out.TraceID},
		{keyAgentRole, &out.AgentRole},
		{keyPortal, &out.Portal},
		{keyTargetBranch, &out.TargetBranch},
		{keyTimeout, &out.Timeout},
		{keyTokenProvider, &out.TokenProvider},
		{keyTokenModel, &out.TokenModel},
		{keyApprovedBy, &out.ApprovedBy},
		{keyApprovedAt, &out.ApprovedAt},
		{keyRejectedBy, &out.RejectedBy},
		{keyRejectedAt, &out.RejectedAt},
		{keyRejectionReason, &out.RejectionReason},
		{keyReviewedBy, &out.ReviewedBy},
		{keySubject, &out.Subject},
		{keyAmendmentProposedAt, &out.AmendmentProposedAt},
	}
	for _, t := range targets {
		*t.dst, issues = optionalStringField(kept, t.key, base, issues)
	}
	return issues
}

func decodePlanFrontmatterNumbers(
	kept map[string]Value,
	out *PlanFrontmatter,
	base Path,
	issues []Issue,
) []Issue {
	targets := []struct {
		key string
		dst *Field[Value]
	}{
		{keyPriority, &out.Priority},
		{keyInputTokens, &out.InputTokens},
		{keyOutputTokens, &out.OutputTokens},
		{keyTotalTokens, &out.TotalTokens},
		{keyTokenCostUSD, &out.TokenCostUSD},
	}
	for _, t := range targets {
		*t.dst, issues = optionalShaped(kept, t.key, stringOrNumberShape(), base, issues)
	}
	return issues
}

// DecodePlan decodes one plan document under limits.
func DecodePlan(raw []byte, limits Limits) (Plan, error) {
	value, err := decodeStructuredBytes(raw, limits)
	if err != nil {
		return Plan{}, err
	}
	return decodePlanValue(value, nil)
}

// EncodePlan emits the canonical wire bytes of one plan.
func EncodePlan(in Plan) ([]byte, error) {
	fields := []encodeField{
		fieldOf(keyTitle, in.Title),
		fieldOf(keySubject, in.Subject),
		fieldValue(keyDescription, in.Description),
	}
	if in.Steps.IsSet() {
		fields = append(fields, fieldValue(keySteps, stepsPayload(in.Steps.Value)))
	}
	fields = append(fields, fieldOf(keyEstimatedDuration, in.EstimatedDuration))
	if in.Risks.IsSet() {
		fields = append(fields, fieldValue(keyRisks, nonNilStrings(in.Risks.Value)))
	}
	for _, report := range []struct {
		key   string
		value Field[Value]
	}{
		{keyAnalysis, in.Analysis}, {keySecurity, in.Security}, {keyQA, in.QA}, {keyPerformance, in.Performance},
	} {
		if report.value.IsSet() {
			fields = append(fields, fieldValue(report.key, valueToJSON(report.value.Value)))
		}
	}
	extraKeys := make([]string, 0, len(in.Extra))
	for key := range in.Extra {
		extraKeys = append(extraKeys, key)
	}
	sortStrings(extraKeys)
	for _, key := range extraKeys {
		fields = append(fields, fieldValue(key, valueToJSON(in.Extra[key])))
	}
	return encodeValidated(fields, func(raw []byte) error {
		_, err := DecodePlan(raw, DefaultLimits())
		return err
	})
}

func stepsPayload(steps []PlanStep) []map[string]any {
	payload := make([]map[string]any, len(steps))
	for index, step := range steps {
		fields := map[string]any{keyStep: step.Step, keyTitle: step.Title, keyDescription: step.Description}
		if step.Actions.IsSet() {
			fields[keyActions] = planActionsPayload(step.Actions.Value)
		}
		if step.SuccessCriteria.IsSet() {
			fields[keySuccessCriteriaPlan] = nonNilStrings(step.SuccessCriteria.Value)
		}
		if step.Dependencies.IsSet() {
			dependencies := make([]any, len(step.Dependencies.Value))
			for depIndex, dependency := range step.Dependencies.Value {
				dependencies[depIndex] = valueToJSON(dependency)
			}
			fields[keyDependencies] = dependencies
		}
		if step.Rollback.IsSet() {
			fields[keyRollback] = step.Rollback.Value
		}
		payload[index] = fields
	}
	return payload
}

func planActionsPayload(actions []PlanAction) []map[string]any {
	payload := make([]map[string]any, len(actions))
	for index, action := range actions {
		fields := map[string]any{keyTool: action.Tool, keyParams: paramsToJSON(action.Params)}
		if action.Description.IsSet() {
			fields[keyDescription] = action.Description.Value
		}
		payload[index] = fields
	}
	return payload
}

func paramsToJSON(params map[string]Value) map[string]any {
	payload := make(map[string]any, len(params))
	for key, value := range params {
		payload[key] = valueToJSON(value)
	}
	return payload
}
