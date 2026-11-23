package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyCriteria       = "criteria"
	keyThreshold      = "threshold"
	keyRequiredCrit   = "required"
	keyMaxIterations2 = "maxIterations"
	keyTargetScore    = "targetScore"
	keyBackTo         = "backTo"
	keyGoto           = "goto"
	keyMethod         = "method"
	keyJudge          = "judge"
	keyWeights        = "weights"

	// Other.
	defaultCriterionWeight = 1.0
	// Flow gates.
	maxCriterionWeight    = 10
	defaultGateMaxRetries = 3
	defaultGateThreshold  = 0.8
	maxLoopIterations     = 10
)

// EvaluationCategory names what a gate criterion judges.
type EvaluationCategory string

// EvaluationCategory values are the closed set of criterion categories.
const (
	EvaluationQuality      EvaluationCategory = "quality"
	EvaluationCorrectness  EvaluationCategory = "correctness"
	EvaluationCompleteness EvaluationCategory = "completeness"
	EvaluationSecurity     EvaluationCategory = "security"
	EvaluationStyle        EvaluationCategory = "style"
	EvaluationPerformance  EvaluationCategory = "performance"
)

// ParseEvaluationCategory validates an EvaluationCategory string.
func ParseEvaluationCategory(raw string) (EvaluationCategory, error) {
	return parseLocalEnum("evaluation category", raw,
		EvaluationQuality, EvaluationCorrectness, EvaluationCompleteness,
		EvaluationSecurity, EvaluationStyle, EvaluationPerformance,
	)
}

// EvaluationCriterion is one weighted check of a gate.
type EvaluationCriterion struct {
	Name        string
	Description string
	Weight      float64
	Required    bool
	Category    EvaluationCategory
}

// GateCriterion is either a plain text criterion or a structured one.
type GateCriterion struct {
	Text      Field[string]
	Criterion Field[EvaluationCriterion]
}

// GateEvaluate holds the evaluation that a gate step runs.
type GateEvaluate struct {
	AgentRole              string
	Criteria               []GateCriterion
	Threshold              float64
	OnFail                 leaf.FlowGateOnFail
	MaxRetries             int
	IncludeRequestCriteria bool
}

// FeedbackLoop bounds a repeating gate step.
type FeedbackLoop struct {
	MaxIterations Field[int]
	TargetScore   Field[float64]
	BackTo        Field[string]
}

// BranchCondition routes a branch step to a target step.
type BranchCondition struct {
	Condition string
	Goto      string
}

// ConsensusConfig tells how a consensus step combines results.
type ConsensusConfig struct {
	Method  leaf.FlowConsensusMethod
	Judge   Field[string]
	Weights Field[map[string]float64]
}

func registerFlowGateDecoders(registry map[string]Decoder) {
	registry["flow.GateEvaluateSchema"] = yamlStructuredDecoder(decodeGateEvaluateValue)
}

func decodeEvaluationCriterionValue(val Value, base Path) (EvaluationCriterion, error) {
	known := []string{keyName, keyDescription, keyWeight, keyRequiredCrit, keyCategory}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return EvaluationCriterion{}, &ValidationError{Issues: issues}
	}
	var out EvaluationCriterion
	out.Name, issues = requireString(kept, keyName, base, issues)
	out.Description, issues = requireString(kept, keyDescription, base, issues)
	weight, next := optionalFloatField(kept, keyWeight, rangeFloat(0, maxCriterionWeight), base, issues)
	issues = next
	out.Weight = ApplyDefault(weight, defaultCriterionWeight)
	required, next := optionalBoolField(kept, keyRequiredCrit, base, issues)
	issues = next
	out.Required = ApplyDefault(required, false)
	out.Category, issues = requireEnum(kept, keyCategory, ParseEvaluationCategory, base, issues)
	if len(issues) > 0 {
		return EvaluationCriterion{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeGateCriterionValue(val Value, base Path) (GateCriterion, error) {
	if val.Kind == KindString {
		return GateCriterion{Text: Set(val.Text)}, nil
	}
	if val.Kind == KindMap {
		criterion, err := decodeEvaluationCriterionValue(val, base)
		if err != nil {
			return GateCriterion{}, err
		}
		return GateCriterion{Criterion: Set(criterion)}, nil
	}
	return GateCriterion{}, &ValidationError{Issues: []Issue{{
		Path: base, Code: IssueInvalidType, Message: "expected a criterion text or object",
	}}}
}

func decodeGateEvaluateValue(val Value, base Path) (GateEvaluate, error) {
	known := []string{keyAgentRole, keyCriteria, keyThreshold, keyOnFail, keyMaxRetries, keyIncludeRequestCrit}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return GateEvaluate{}, &ValidationError{Issues: issues}
	}
	var out GateEvaluate
	out.AgentRole, issues = requireString(kept, keyAgentRole, base, issues)
	out.Criteria, issues = decodeRequiredList(kept, keyCriteria, base, decodeGateCriterionValue, issues)
	threshold, next := optionalFloatField(kept, keyThreshold, rangeFloat(0, 1), base, issues)
	issues = next
	out.Threshold = ApplyDefault(threshold, defaultGateThreshold)
	out.OnFail, issues = optionalEnumDefault(
		kept, keyOnFail, leaf.FlowGateOnFailHalt, leaf.ParseFlowGateOnFail, base, issues,
	)
	out.MaxRetries, issues = optionalIntDefault(
		kept, keyMaxRetries, defaultGateMaxRetries, rangeInt(1, defaultFlowMaxGateEvals), base, issues,
	)
	include, next := optionalBoolField(kept, keyIncludeRequestCrit, base, issues)
	issues = next
	out.IncludeRequestCriteria = ApplyDefault(include, false)
	if len(issues) > 0 {
		return GateEvaluate{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeFeedbackLoopValue(val Value, base Path) (FeedbackLoop, error) {
	kept, issues := decodeObjectKeys(
		val, []string{keyMaxIterations2, keyTargetScore, keyBackTo}, UnknownKeysStrip, base,
	)
	if val.Kind != KindMap {
		return FeedbackLoop{}, &ValidationError{Issues: issues}
	}
	var out FeedbackLoop
	out.MaxIterations, issues = optionalIntField(kept, keyMaxIterations2, rangeInt(1, maxLoopIterations), base, issues)
	out.TargetScore, issues = optionalFloatField(kept, keyTargetScore, rangeFloat(0, 1), base, issues)
	out.BackTo, issues = optionalStringField(kept, keyBackTo, base, issues)
	if len(issues) > 0 {
		return FeedbackLoop{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeBranchConditionValue(val Value, base Path) (BranchCondition, error) {
	kept, issues := decodeObjectKeys(val, []string{keyCondition, keyGoto}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return BranchCondition{}, &ValidationError{Issues: issues}
	}
	var out BranchCondition
	out.Condition, issues = requireString(kept, keyCondition, base, issues)
	out.Goto, issues = requireString(kept, keyGoto, base, issues)
	if len(issues) > 0 {
		return BranchCondition{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeConsensusConfigValue(val Value, base Path) (ConsensusConfig, error) {
	kept, issues := decodeObjectKeys(val, []string{keyMethod, keyJudge, keyWeights}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return ConsensusConfig{}, &ValidationError{Issues: issues}
	}
	var out ConsensusConfig
	out.Method, issues = optionalEnumDefault(
		kept, keyMethod, leaf.FlowConsensusJudge, leaf.ParseFlowConsensusMethod, base, issues,
	)
	out.Judge, issues = optionalStringField(kept, keyJudge, base, issues)
	out.Weights, issues = decodeConsensusWeights(kept, base, issues)
	if len(issues) > 0 {
		return ConsensusConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeConsensusWeights(kept map[string]Value, base Path, issues []Issue) (Field[map[string]float64], []Issue) {
	wv, ok := kept[keyWeights]
	if !ok {
		return Absent[map[string]float64](), issues
	}
	p := base.Append(KeySeg(keyWeights))
	if wv.Kind != KindMap {
		return Absent[map[string]float64](), append(
			issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject},
		)
	}
	out := make(map[string]float64, len(wv.Fields))
	for k, item := range wv.Fields {
		n, errs := parseNumber(item, p.Append(KeySeg(k)))
		issues = append(issues, errs...)
		out[k] = n
	}
	return Set(out), issues
}
