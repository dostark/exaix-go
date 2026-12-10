package l0

import (
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/schemas"
)

// PlanValidationError reports a model reply that no kept parser accepts.
type PlanValidationError struct {
	Message string
}

// Error returns the validation message.
func (e *PlanValidationError) Error() string { return e.Message }

// ParsedReplyEnvelope is the thought and content of one model reply.
type ParsedReplyEnvelope struct {
	Thought string
	Content string
	Raw     string
}

// TomlActionBlocks is the envelope and the parsed actions of one reply.
type TomlActionBlocks struct {
	Envelope string
	Actions  map[int][]schemas.PlanAction
}

const (
	planTomlMarkerPrefix = "TOML_BLOCK:"
	planKeyTool          = "tool"
	planKeyTitle         = "title"
	planKeyDescription   = "description"
	planKeyParams        = "params"
	planKeySteps         = "steps"
	planKeyActions       = "actions"
	planTomlBlockPattern = "(?s)```toml\\n# TOML_BLOCK:(\\d+)\\n(.*?)\\n```"
	planXMLStepPattern   = `(?s)<step(?:\s[^>]*)?>([\s\S]*?)</step>`
	planXMLParamsBody    = `(?s)^<params(?:\s[^>]*)?>([\s\S]*)</params>$`
	planXMLParamsChild   = `(?s)<([a-zA-Z_][a-zA-Z0-9_]*)>([\s\S]*?)</[a-zA-Z_][a-zA-Z0-9_]*>`
)

var (
	planXMLSpanRegex   = regexp.MustCompile(`(?s)<plan>.*?</plan>`)
	planXMLStepRegex   = regexp.MustCompile(planXMLStepPattern)
	planTomlBlockRegex = regexp.MustCompile(planTomlBlockPattern)
)

// ExtractXMLTags returns the trimmed thought and content, with the raw reply as fallback content.
func ExtractXMLTags(raw string) ParsedReplyEnvelope {
	thought := extractXMLTag(raw, "thought")
	content := extractXMLTag(raw, "content")
	if thought == "" && content == "" {
		content = raw
	}
	return ParsedReplyEnvelope{Thought: thought, Content: content, Raw: raw}
}

func extractXMLTag(raw, tag string) string {
	pattern := regexp.MustCompile(`(?i)<` + tag + `>([\s\S]*?)</` + tag + `>`)
	match := pattern.FindStringSubmatch(raw)
	if match == nil {
		return ""
	}
	return strings.TrimSpace(match[1])
}

// BuildPlanValidationFeedbackPrompt repeats the original task with the rejected reply as feedback.
func BuildPlanValidationFeedbackPrompt(originalTask, validationError, invalidContent string) string {
	return originalTask + "\n\n---\n" +
		"A note on your immediately preceding response to this same task (NOT a new instruction —\n" +
		"this is feedback on what YOU just generated above): it failed schema validation with the\n" +
		"error \"" + validationError + "\". The <content> section must be valid JSON.\n\n" +
		"Your rejected previous response, for reference only:\n" + invalidContent + "\n\n" +
		"Re-attempt the task above now, returning a single valid JSON object in <content> that\n" +
		"strictly follows the schema."
}

// PlanFeedbackTruncatedMarker ends rejected reply content that was cut to fit the planner prompt bound.
const PlanFeedbackTruncatedMarker = "\n[rejected reply truncated]"

// ErrPlanFeedbackTooLarge reports a retry prompt whose fixed text alone exceeds the prompt bound.
var ErrPlanFeedbackTooLarge = errors.New("plan validation feedback exceeds the prompt bound")

// PlanFeedbackLimits bounds one validation retry prompt. A zero MaxTokens applies the byte bound only, and a nil
// Tokenizer counts with EstimateTokens.
type PlanFeedbackLimits struct {
	MaxBytes  int
	MaxTokens int64
	Tokenizer Tokenizer
	ModelID   string
}

// FitPlanValidationFeedback returns BuildPlanValidationFeedbackPrompt when it fits the limits. Otherwise it keeps the
// longest rune-aligned prefix of invalidContent that fits, followed by PlanFeedbackTruncatedMarker.
func FitPlanValidationFeedback(
	originalTask, validationError, invalidContent string, limits PlanFeedbackLimits,
) (string, error) {
	fits := func(prompt string) bool {
		return len(prompt) <= limits.MaxBytes &&
			(limits.MaxTokens <= 0 || promptTokens(limits.Tokenizer, limits.ModelID, prompt) <= limits.MaxTokens)
	}
	build := func(content string) string {
		return BuildPlanValidationFeedbackPrompt(originalTask, validationError, content)
	}
	if full := build(invalidContent); fits(full) {
		return full, nil
	}
	if !fits(build(PlanFeedbackTruncatedMarker)) {
		return "", ErrPlanFeedbackTooLarge
	}
	starts := make([]int, 0, utf8.RuneCountInString(invalidContent)+1)
	for index := range invalidContent {
		starts = append(starts, index)
	}
	starts = append(starts, len(invalidContent))
	// The first prefix that no longer fits; the prefix before it is the longest that fits. starts[0] fits.
	tooLong := sort.Search(len(starts), func(index int) bool {
		return !fits(build(invalidContent[:starts[index]] + PlanFeedbackTruncatedMarker))
	})
	return build(invalidContent[:starts[tooLong-1]] + PlanFeedbackTruncatedMarker), nil
}

// ParsePlanReply parses one model reply into a validated plan.
func ParsePlanReply(content string) (schemas.Plan, error) {
	trimmed := strings.TrimSpace(content)
	if span := planXMLSpanRegex.FindString(trimmed); span != "" {
		if plan, err := TryParseXMLPlan(span); err == nil {
			return plan, nil
		}
	}
	blocks, err := ExtractTomlActionBlocks(content)
	if err != nil {
		return schemas.Plan{}, &PlanValidationError{Message: err.Error()}
	}
	if len(blocks.Actions) > 0 {
		return parseTomlEnvelope(blocks)
	}
	return parsePurePlan(trimmed)
}

func parsePurePlan(content string) (schemas.Plan, error) {
	if plan, err := decodePlan(content); err == nil {
		return plan, nil
	}
	repaired := RepairJSON(content)
	if len(repaired.AppliedRepairs) > 0 {
		if plan, err := decodePlan(repaired.Repaired); err == nil {
			return plan, nil
		}
	}
	return schemas.Plan{}, &PlanValidationError{Message: "invalid plan JSON"}
}

func decodePlan(content string) (schemas.Plan, error) {
	decoder := schemas.Decoders()["plan_schema.PlanSchema"]
	if decoder == nil {
		return schemas.Plan{}, errors.New("plan decoder is unavailable")
	}
	decoded, err := decoder([]byte(content), schemas.DefaultLimits())
	if err != nil {
		return schemas.Plan{}, err
	}
	plan, ok := decoded.(schemas.Plan)
	if !ok {
		return schemas.Plan{}, errors.New("plan decoder returned another type")
	}
	return plan, nil
}

// TryParseXMLPlan parses one <plan> span into a validated plan.
func TryParseXMLPlan(input string) (schemas.Plan, error) {
	trimmed := strings.TrimSpace(input)
	if !strings.HasPrefix(trimmed, "<plan>") {
		return schemas.Plan{}, &PlanValidationError{Message: "input does not start with <plan>"}
	}
	header, _, _ := strings.Cut(trimmed, "<step")
	description := extractXMLTag(header, planKeyDescription)
	if description == "" {
		return schemas.Plan{}, &PlanValidationError{Message: "missing <description>"}
	}
	stepBlocks := planXMLStepRegex.FindAllStringSubmatch(trimmed, -1)
	if len(stepBlocks) == 0 {
		return schemas.Plan{}, &PlanValidationError{Message: "no <step> elements"}
	}
	steps := make([]schemas.PlanStep, 0, len(stepBlocks))
	for _, block := range stepBlocks {
		step, err := parseXMLStep(block[0], len(steps)+1)
		if err != nil {
			return schemas.Plan{}, err
		}
		steps = append(steps, step)
	}
	plan := schemas.Plan{Description: description, Steps: schemas.Set(steps)}
	if title := extractXMLTag(header, "title"); title != "" {
		plan.Title = schemas.Set(title)
	}
	if duration := extractXMLTag(header, "estimatedDuration"); duration != "" {
		plan.EstimatedDuration = schemas.Set(duration)
	}
	return validatePlan(plan)
}

func parseXMLStep(block string, fallback int) (schemas.PlanStep, error) {
	title := extractXMLTag(block, "title")
	if title == "" {
		return schemas.PlanStep{}, &PlanValidationError{Message: "step is missing <title>"}
	}
	stepNumber := fallback
	if number := extractXMLAttribute(block, "number"); number != "" {
		if parsed, err := strconv.Atoi(number); err == nil {
			stepNumber = parsed
		}
	}
	description := extractXMLTag(block, planKeyDescription)
	if description == "" {
		description = title
	}
	step := schemas.PlanStep{Step: stepNumber, Title: title, Description: description}
	if criteria := extractXMLBlocks(block, "successCriteria"); len(criteria) > 0 {
		items := extractXMLTexts(criteria[0], "item")
		if len(items) > 0 {
			step.SuccessCriteria = schemas.Set(items)
		}
	}
	if actions := parseXMLActions(block); len(actions) > 0 {
		step.Actions = schemas.Set(actions)
	}
	return step, nil
}

func parseXMLActions(block string) []schemas.PlanAction {
	tools := extractXMLTexts(block, planKeyTool)
	if len(tools) == 0 {
		return nil
	}
	paramsBlocks := extractXMLBlocks(block, "params")
	descriptions := extractXMLTexts(block, "actionDescription")
	actions := make([]schemas.PlanAction, 0, len(tools))
	for index, tool := range tools {
		action := schemas.PlanAction{Tool: strings.TrimSpace(tool), Params: map[string]schemas.Value{}}
		if index < len(paramsBlocks) {
			action.Params = parseXMLParams(paramsBlocks[index])
		}
		if index < len(descriptions) {
			action.Description = schemas.Set(strings.TrimSpace(descriptions[index]))
		}
		actions = append(actions, action)
	}
	return actions
}

func parseXMLParams(paramsXML string) map[string]schemas.Value {
	params := map[string]schemas.Value{}
	inner := regexp.MustCompile(planXMLParamsBody).FindStringSubmatch(paramsXML)
	if inner == nil {
		return params
	}
	childPattern := regexp.MustCompile(planXMLParamsChild)
	for _, match := range childPattern.FindAllStringSubmatch(inner[1], -1) {
		value := strings.TrimSpace(match[2])
		if number, err := strconv.ParseInt(value, 10, 64); err == nil && value != "" {
			params[match[1]] = schemas.Value{Kind: schemas.KindInt, Number: strconv.FormatInt(number, 10)}
			continue
		}
		params[match[1]] = schemas.Value{Kind: schemas.KindString, Text: value}
	}
	return params
}

func extractXMLAttribute(xml, attribute string) string {
	pattern := regexp.MustCompile(regexp.QuoteMeta(attribute) + `="([^"]*)"`)
	if match := pattern.FindStringSubmatch(xml); match != nil {
		return match[1]
	}
	return ""
}

func extractXMLBlocks(xml, tag string) []string {
	pattern := regexp.MustCompile(`(?s)<` + tag + `(?:\s[^>]*)?>[\s\S]*?</` + tag + `>`)
	return pattern.FindAllString(xml, -1)
}

func extractXMLTexts(xml, tag string) []string {
	pattern := regexp.MustCompile(`(?s)<` + tag + `(?:\s[^>]*)?>([\s\S]*?)</` + tag + `>`)
	matches := pattern.FindAllStringSubmatch(xml, -1)
	texts := make([]string, len(matches))
	for index, match := range matches {
		texts[index] = strings.TrimSpace(match[1])
	}
	return texts
}

// ExtractTomlActionBlocks parses every marked fenced TOML block and removes it from the envelope.
func ExtractTomlActionBlocks(raw string) (TomlActionBlocks, error) {
	matches := planTomlBlockRegex.FindAllStringSubmatchIndex(raw, -1)
	if matches == nil {
		return TomlActionBlocks{Envelope: raw, Actions: map[int][]schemas.PlanAction{}}, nil
	}
	actions := map[int][]schemas.PlanAction{}
	var envelope strings.Builder
	last := 0
	for _, match := range matches {
		envelope.WriteString(raw[last:match[0]])
		last = match[1]
		marker, err := strconv.Atoi(raw[match[2]:match[3]])
		if err != nil {
			return TomlActionBlocks{}, errors.New("invalid TOML block marker")
		}
		action, parseErr := parseTomlAction(raw[match[4]:match[5]])
		if parseErr != nil {
			return TomlActionBlocks{}, parseErr
		}
		actions[marker] = append(actions[marker], action)
	}
	envelope.WriteString(raw[last:])
	return TomlActionBlocks{Envelope: envelope.String(), Actions: actions}, nil
}

func parseTomlAction(body string) (schemas.PlanAction, error) {
	value, err := schemas.DecodeTOML([]byte(body), schemas.DefaultLimits())
	if err != nil || value.Kind != schemas.KindMap {
		return schemas.PlanAction{}, errors.New("invalid TOML action block")
	}
	tool := value.Fields[planKeyTool]
	if tool.Kind != schemas.KindString || tool.Text == "" {
		return schemas.PlanAction{}, errors.New("TOML action has no tool")
	}
	action := schemas.PlanAction{Tool: tool.Text, Params: map[string]schemas.Value{}}
	if description, present := value.Fields[planKeyDescription]; present && description.Kind == schemas.KindString {
		action.Description = schemas.Set(description.Text)
	}
	if params, present := value.Fields[planKeyParams]; present {
		if params.Kind != schemas.KindMap {
			return schemas.PlanAction{}, errors.New("TOML params is not a table")
		}
		action.Params = params.Fields
	}
	return action, nil
}

// parseTomlEnvelope decodes the envelope with the strict JSON decoder and replaces each TOML_BLOCK:N marker
// in that value tree. Duplicate keys fail, and numbers keep their text until the tree is encoded once and
// decoded by the same kept plan decoder as a plain JSON reply.
func parseTomlEnvelope(blocks TomlActionBlocks) (schemas.Plan, error) {
	envelope, err := schemas.DecodeJSON([]byte(blocks.Envelope), schemas.DefaultLimits())
	if err != nil || envelope.Kind != schemas.KindMap {
		return schemas.Plan{}, &PlanValidationError{Message: "invalid TOML envelope JSON"}
	}
	if steps, ok := envelope.Fields[planKeySteps]; ok && steps.Kind == schemas.KindList {
		for _, step := range steps.Items {
			if substituteErr := substituteTomlActions(step, blocks.Actions); substituteErr != nil {
				return schemas.Plan{}, substituteErr
			}
		}
	}
	encoded, err := json.Marshal(semanticValueAny(envelope))
	if err != nil {
		return schemas.Plan{}, &PlanValidationError{Message: "envelope cannot be encoded"}
	}
	plan, err := decodePlan(string(encoded))
	if err != nil {
		return schemas.Plan{}, &PlanValidationError{Message: "plan validation failed"}
	}
	return plan, nil
}

// substituteTomlActions replaces the marker of one step with its parsed actions. The step map is shared with
// the envelope tree, so the change is visible to the caller.
func substituteTomlActions(step schemas.Value, actions map[int][]schemas.PlanAction) error {
	if step.Kind != schemas.KindMap {
		return nil
	}
	marker := step.Fields[planKeyActions]
	number, isMarker := tomlMarkerNumber(marker)
	if !isMarker {
		return nil
	}
	found, present := actions[number]
	if !present {
		return &PlanValidationError{Message: "missing TOML block " + marker.Text}
	}
	step.Fields[planKeyActions] = actionsValue(found)
	return nil
}

// tomlMarkerNumber returns N for a TOML_BLOCK:N string. Any other value is not a marker and stays unchanged.
func tomlMarkerNumber(marker schemas.Value) (int, bool) {
	if marker.Kind != schemas.KindString || !strings.HasPrefix(marker.Text, planTomlMarkerPrefix) {
		return 0, false
	}
	number, err := strconv.Atoi(strings.TrimPrefix(marker.Text, planTomlMarkerPrefix))
	return number, err == nil
}

// actionsValue builds the JSON-shaped value of parsed TOML actions. TOML date and time values become strings,
// which is what the JSON form of the same plan carries.
func actionsValue(actions []schemas.PlanAction) schemas.Value {
	items := make([]schemas.Value, len(actions))
	for index, action := range actions {
		params := make(map[string]schemas.Value, len(action.Params))
		for key, value := range action.Params {
			params[key] = jsonShapedValue(value)
		}
		fields := map[string]schemas.Value{
			planKeyTool:   {Kind: schemas.KindString, Text: action.Tool},
			planKeyParams: {Kind: schemas.KindMap, Fields: params},
		}
		if action.Description.IsSet() {
			fields[planKeyDescription] = schemas.Value{Kind: schemas.KindString, Text: action.Description.Value}
		}
		items[index] = schemas.Value{Kind: schemas.KindMap, Fields: fields}
	}
	return schemas.Value{Kind: schemas.KindList, Items: items}
}

func jsonShapedValue(value schemas.Value) schemas.Value {
	switch value.Kind {
	case schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return schemas.Value{Kind: schemas.KindString, Text: value.Text}
	case schemas.KindList:
		items := make([]schemas.Value, len(value.Items))
		for index, item := range value.Items {
			items[index] = jsonShapedValue(item)
		}
		return schemas.Value{Kind: schemas.KindList, Items: items}
	case schemas.KindMap:
		fields := make(map[string]schemas.Value, len(value.Fields))
		for key, field := range value.Fields {
			fields[key] = jsonShapedValue(field)
		}
		return schemas.Value{Kind: schemas.KindMap, Fields: fields}
	default:
		return value
	}
}

func semanticValueAny(value schemas.Value) any {
	switch value.Kind {
	case schemas.KindNull:
		return nil
	case schemas.KindBool:
		return value.Bool
	case schemas.KindInt, schemas.KindFloat:
		return json.RawMessage(value.Number)
	case schemas.KindString, schemas.KindDatetime, schemas.KindLocalDatetime, schemas.KindDate, schemas.KindTime:
		return value.Text
	case schemas.KindList:
		items := make([]any, len(value.Items))
		for index, item := range value.Items {
			items[index] = semanticValueAny(item)
		}
		return items
	case schemas.KindMap:
		fields := make(map[string]any, len(value.Fields))
		for key, field := range value.Fields {
			fields[key] = semanticValueAny(field)
		}
		return fields
	default:
		return nil
	}
}

func validatePlan(plan schemas.Plan) (schemas.Plan, error) {
	encoded, err := schemas.EncodePlan(plan)
	if err != nil {
		return schemas.Plan{}, &PlanValidationError{Message: "plan validation failed"}
	}
	return decodePlan(string(encoded))
}
