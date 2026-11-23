package schemas

const (
	// Flow.
	defaultFlowMaxGateEvals = 10
	minFlowGateEvals        = 2
	maxFlowGateEvals        = 100
	minFlowNsPromptBytes    = 1024
	maxFlowNsPromptBytes    = 65536
)

// FlowConfig holds the optional [flow] configuration section.
type FlowConfig struct {
	MaxGateEvaluations      int
	NamespacePromptMaxBytes Field[int]
}

func decodeFlowConfigValue(val Value, base Path) (FlowConfig, error) {
	known := []string{"max_gate_evaluations", "namespace_prompt_max_bytes"}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return FlowConfig{}, &ValidationError{Issues: issues}
	}
	out := FlowConfig{MaxGateEvaluations: defaultFlowMaxGateEvals}
	out.MaxGateEvaluations, issues = optionalIntDefault(
		kept, "max_gate_evaluations", out.MaxGateEvaluations,
		rangeInt(minFlowGateEvals, maxFlowGateEvals), base, issues,
	)
	out.NamespacePromptMaxBytes, issues = optionalIntField(
		kept, "namespace_prompt_max_bytes", rangeInt(minFlowNsPromptBytes, maxFlowNsPromptBytes), base, issues,
	)
	if len(issues) > 0 {
		return FlowConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}
