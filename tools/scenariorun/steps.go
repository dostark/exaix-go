package main

import (
	"fmt"
	"maps"
	"slices"
)

// Step types of the kept schema.
const (
	StepExactl            = "exactl"
	StepRunScript         = "run-script"
	StepTestRun           = "test-run"
	StepJudge             = "judge"
	StepManualReview      = "manual-review"
	StepCaptureResponse   = "capture-role-response"
	StepTrajectoryAssert  = "trajectory-assert"
	criterionKindLLMJudge = "llm-judge"
	exactlRequestCommand  = "request"
	inputCriteriaField    = "input_criteria"
	outputCriteriaField   = "output_criteria"
)

func decodeSteps(node any) ([]ScenarioStep, error) {
	items, ok := node.([]any)
	if !ok {
		return nil, rejectf(CategoryInvalidValue, "steps", "must be a list")
	}
	steps := make([]ScenarioStep, 0, len(items))
	for index, item := range items {
		step, err := decodeStep(item, fmt.Sprintf("steps[%d]", index))
		if err != nil {
			return nil, err
		}
		steps = append(steps, step)
	}
	return steps, nil
}

func decodeStep(item any, path string) (ScenarioStep, error) {
	object, ok := item.(map[string]any)
	if !ok {
		return ScenarioStep{}, rejectf(CategoryInvalidValue, path, "%v", errNotMapping)
	}
	var step ScenarioStep
	if err := remarshal(object, &step, path); err != nil {
		return ScenarioStep{}, err
	}
	if step.ID == "" {
		return ScenarioStep{}, rejectf(CategoryMissingField, path+".id", "the field is required")
	}
	step.Raw = maps.Clone(object)
	if !slices.Contains(stepTypes(), step.Type) {
		return ScenarioStep{}, rejectf(CategoryUnknownStepType, path+".type", "unknown step type %q", step.Type)
	}
	var err error
	if step.InputCriteria, err = decodeCriteria(object[inputCriteriaField], path+"."+inputCriteriaField); err != nil {
		return ScenarioStep{}, err
	}
	step.OutputCriteria, err = decodeCriteria(object[outputCriteriaField], path+"."+outputCriteriaField)
	if err != nil {
		return ScenarioStep{}, err
	}
	return step, validateStep(step, object, path)
}

func decodeCriteria(node any, path string) ([]Criterion, error) {
	if node == nil {
		return nil, nil
	}
	items, ok := node.([]any)
	if !ok {
		return nil, rejectf(CategoryInvalidValue, path, "must be a list")
	}
	criteria := make([]Criterion, 0, len(items))
	for index, item := range items {
		criterion, err := decodeCriterion(item, fmt.Sprintf("%s[%d]", path, index))
		if err != nil {
			return nil, err
		}
		criteria = append(criteria, criterion)
	}
	return criteria, nil
}

func decodeCriterion(item any, path string) (Criterion, error) {
	object, ok := item.(map[string]any)
	if !ok {
		return Criterion{}, rejectf(CategoryInvalidValue, path, "%v", errNotMapping)
	}
	kind, _ := object[fieldKind].(string)
	keys, known := criterionKindKeys()[kind]
	if !known {
		return Criterion{}, rejectf(CategoryUnknownCriterionKind, path+".kind", "unknown criterion kind %q", kind)
	}
	if err := checkKeys(object, slices.Concat(criterionBaseKeys(), keys.extra), path); err != nil {
		return Criterion{}, err
	}
	for _, field := range append([]string{fieldID}, keys.required...) {
		if _, present := object[field]; !present {
			return Criterion{}, rejectf(CategoryMissingField, joinPath(path, field), "the field is required")
		}
	}
	var criterion Criterion
	if err := remarshal(object, &criterion, path); err != nil {
		return Criterion{}, err
	}
	if criterion.ID == "" {
		return Criterion{}, rejectf(CategoryInvalidValue, path+".id", "must not be empty")
	}
	criterion.Raw = maps.Clone(object)
	return criterion, nil
}

func validateStep(step ScenarioStep, object map[string]any, path string) error {
	_, hasBindings := object[fieldBindings]
	rules := []struct {
		broken bool
		field  string
		reason string
	}{
		{
			step.Type == StepCaptureResponse && object["response_capture"] == nil,
			"response_capture", "capture-role-response requires response_capture",
		},
		{
			step.Type == StepManualReview && object["instructions"] == nil,
			"instructions", "manual-review steps require instructions",
		},
		{
			hasBindings && (step.Type != StepExactl || step.Command != exactlRequestCommand),
			fieldBindings, "bindings apply to an exactl request step only",
		},
		{
			step.Type == StepTrajectoryAssert && (object["source_step"] == nil || object["expected_sequence"] == nil),
			"source_step", "trajectory-assert steps require source_step and expected_sequence",
		},
	}
	if step.Type == StepExactl && step.Command == "" {
		return rejectf(CategoryExactlWithoutCommand, path+".command", "exactl steps require a command")
	}
	for _, rule := range rules {
		if rule.broken {
			return rejectf(CategoryStepRule, joinPath(path, rule.field), "%s", rule.reason)
		}
	}
	return validateStepCriteria(step, path)
}

func validateStepCriteria(step ScenarioStep, path string) error {
	for _, criterion := range slices.Concat(step.InputCriteria, step.OutputCriteria) {
		if criterion.Kind == criterionKindLLMJudge && criterion.Preset == "" && criterion.Rubric == "" {
			return rejectf(CategoryJudgeWithoutRubric, joinPath(path, criterion.ID),
				"llm-judge needs a preset or a rubric")
		}
		if slices.Contains(pathlessFileKinds(), criterion.Kind) && criterion.Path == "" && step.FilePattern == "" {
			return rejectf(CategoryPathlessFileCriterion, joinPath(path, criterion.ID),
				"%s criteria without a path require a step file_pattern", criterion.Kind)
		}
	}
	return nil
}
