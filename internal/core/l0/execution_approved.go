package l0

import (
	"encoding/json"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	approvedLineStart     = "\n   "
	approvedTruncatedMark = "[truncated]"
)

// approvedAction holds the text of one action. The head is always complete.
type approvedAction struct {
	head   string
	values []approvedValue
}

// approvedValue is one parameter that can be cut. The line starts with label.
type approvedValue struct {
	label, line string
	// text is the value of a string parameter. Nil is another JSON value, which has no cut form.
	text *string
}

// RenderApprovedActions writes the approved actions of a step for the execution prompt. The tool, the paths and
// overwrite of each action are always complete. The other parameters share valueBytes bytes, and truncated
// reports that one of them is cut or left out. Each name that the tool does not define and each value is JSON,
// so that no plan text can start a line.
func RenderApprovedActions(step schemas.PlanStep, valueBytes int) (text string, truncated bool, err error) {
	if !step.Actions.IsSet() {
		return "", false, nil
	}
	actions := make([]approvedAction, 0, len(step.Actions.Value))
	var sizes []int
	for index, planned := range step.Actions.Value {
		action, actionErr := newApprovedAction(index+1, planned)
		if actionErr != nil {
			return "", false, actionErr
		}
		actions = append(actions, action)
		for _, value := range action.values {
			sizes = append(sizes, len(value.line))
		}
	}
	limit := sharedLimit(sizes, valueBytes)
	var builder strings.Builder
	for _, action := range actions {
		builder.WriteString(action.head)
		omitted := false
		for _, value := range action.values {
			line := value.fit(limit)
			builder.WriteString(line)
			omitted = omitted || line == ""
			truncated = truncated || line != value.line
		}
		if omitted {
			builder.WriteString(approvedLineStart + approvedTruncatedMark)
		}
	}
	return strings.TrimPrefix(builder.String(), "\n"), truncated, nil
}

func newApprovedAction(number int, planned schemas.PlanAction) (approvedAction, error) {
	raw, err := PlanParamsJSON(planned.Params)
	if err != nil {
		return approvedAction{}, err
	}
	var params ToolParams
	if decodeErr := json.Unmarshal(raw, &params); decodeErr != nil {
		return approvedAction{}, decodeErr
	}
	// The canonical names are the ones that the tools and the prompt use.
	call, err := CanonicalizeCoreExecutionCall(planned.Tool, params)
	if err != nil {
		return approvedAction{}, err
	}
	tool, _ := coreExecutionToolByName(call.Name)
	accepted := toolParamNames(tool)
	action := approvedAction{head: "\n" + strconv.Itoa(number) + ". tool: " + encodeJSONString(call.Name)}
	exact := []string{
		toolParamPath, toolParamFrom, toolParamTo, toolParamSource, toolParamDestination, toolParamOverwrite,
	}
	exact = slices.DeleteFunc(exact, func(key string) bool {
		_, accepts := accepted[key]
		return !accepts
	})
	for _, key := range exact {
		line, lineErr := exactApprovedLine(key, call.Params)
		if lineErr != nil {
			return approvedAction{}, lineErr
		}
		action.head += line
	}
	for _, param := range call.Params {
		if slices.Contains(exact, param.Key) {
			continue
		}
		name := param.Key
		if _, accepts := accepted[name]; !accepts {
			name = encodeJSONString(name)
		}
		action.values = append(action.values, newApprovedValue(name, param.Value))
	}
	return action, nil
}

// exactApprovedLine returns the complete line of a path or of overwrite. A move or a copy without overwrite shows
// the value that the tool uses.
func exactApprovedLine(key string, params ToolParams) (string, error) {
	if key == toolParamOverwrite {
		overwrite, err := toolOverwrite(params)
		return approvedLineStart + key + ": " + strconv.FormatBool(overwrite), err
	}
	for _, param := range params {
		if param.Key == key {
			return newApprovedValue(key, param.Value).line, nil
		}
	}
	return "", nil
}

func newApprovedValue(name string, raw json.RawMessage) approvedValue {
	value := approvedValue{label: approvedLineStart + name + ": "}
	if json.Unmarshal(raw, &value.text) == nil && value.text != nil {
		value.line = value.label + encodeJSONString(*value.text)
	} else {
		value.text, value.line = nil, value.label+string(raw)
	}
	return value
}

// fit returns the line with at most limit bytes. It cuts a string before it is encoded, so that the result is a
// complete JSON string and a mark. The result is empty when the line has no such form.
func (v approvedValue) fit(limit int) string {
	if len(v.line) <= limit {
		return v.line
	}
	if v.text == nil {
		return ""
	}
	const suffix = " " + approvedTruncatedMark
	room := limit - len(v.label) - len(suffix)
	if room < len(`""`) {
		return ""
	}
	// An encoded text is never shorter than the text. The search finds the first cut that is too long.
	encodedCut := func(size int) string { return encodeJSONString((*v.text)[:runeStart(*v.text, size)]) }
	tooLong := sort.Search(min(room, len(*v.text))+1, func(size int) bool { return len(encodedCut(size)) > room })
	return v.label + encodedCut(tooLong-1) + suffix
}

// runeStart returns the last rune boundary of text that is not after size.
func runeStart(text string, size int) int {
	for size > 0 && size < len(text) && !utf8.RuneStart(text[size]) {
		size--
	}
	return size
}

// sharedLimit returns the largest size that each part can have when all parts use at most total bytes. A part
// that needs less than its share leaves the rest to the larger ones. The function sorts sizes.
func sharedLimit(sizes []int, total int) int {
	slices.Sort(sizes)
	for index, size := range sizes {
		share := max(total, 0) / (len(sizes) - index)
		if size > share {
			return share
		}
		total -= size
	}
	return math.MaxInt
}
