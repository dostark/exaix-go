package schemas

import (
	"encoding/json"
	"fmt"
	"strconv"
)

const (
	// Config keys.
	keyWhenToUse    = "when_to_use"
	keyWhenNotToUse = "when_not_to_use"
	keyExample      = "example"
	keyAntiExample  = "anti_example"
	keyAciInput     = "input"
	keyAciOutput    = "output"
	keyAciRationale = "rationale"
	keyWhyWrong     = "why_wrong"

	// Limits.
	minAciGuidanceChars = 10
	minAciOutputChars   = 1
	maxAciSummaryChars  = 200
	maxAciGuidanceChars = 600
	maxAciOutputChars   = 1000
	maxAciRationale     = 400
	maxAciInputProps    = 16
	maxAciInputChars    = 1000
)

// AciDocExample is a worked valid call example in an ACI documentation block.
type AciDocExample struct {
	Input     map[string]Value
	Output    string
	Rationale string
}

// AciDocAntiExample is a worked invalid call example in an ACI documentation block.
type AciDocAntiExample struct {
	Input    map[string]Value
	WhyWrong string
}

// AciDoc is a bounded, schema-validated Agent-Computer Interface tool guidance block.
type AciDoc struct {
	Summary     string
	WhenToUse   string
	WhenNotUse  string
	Example     AciDocExample
	AntiExample AciDocAntiExample
}

func registerAciDocDecoders(registry map[string]Decoder) {
	registry["aci_doc.AciDocSchema"] = structuredDecoder(decodeAciDocValue)
}

func decodeAciDocValue(val Value, base Path) (AciDoc, error) {
	known := []string{keySummary, keyWhenToUse, keyWhenNotToUse, keyExample, keyAntiExample}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return AciDoc{}, &ValidationError{Issues: issues}
	}
	var out AciDoc
	out.Summary, issues = requireBounded(kept, keySummary, minAciGuidanceChars, maxAciSummaryChars, base, issues)
	out.WhenToUse, issues = requireBounded(kept, keyWhenToUse, minAciGuidanceChars, maxAciGuidanceChars, base, issues)
	out.WhenNotUse, issues = requireBounded(
		kept, keyWhenNotToUse, minAciGuidanceChars, maxAciGuidanceChars, base, issues,
	)
	out.Example, issues = decodeRequiredObject(kept, keyExample, base, decodeAciDocExampleValue, issues)
	out.AntiExample, issues = decodeRequiredObject(kept, keyAntiExample, base, decodeAciDocAntiExampleValue, issues)
	if len(issues) > 0 {
		return AciDoc{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAciDocExampleValue(val Value, base Path) (AciDocExample, error) {
	known := []string{keyAciInput, keyAciOutput, keyAciRationale}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return AciDocExample{}, &ValidationError{Issues: issues}
	}
	var out AciDocExample
	out.Input, issues = decodeAciDocInput(kept, keyAciInput, base, issues)
	out.Output, issues = requireBounded(kept, keyAciOutput, minAciOutputChars, maxAciOutputChars, base, issues)
	out.Rationale, issues = requireBounded(kept, keyAciRationale, minAciGuidanceChars, maxAciRationale, base, issues)
	if len(issues) > 0 {
		return AciDocExample{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAciDocAntiExampleValue(val Value, base Path) (AciDocAntiExample, error) {
	known := []string{keyAciInput, keyWhyWrong}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return AciDocAntiExample{}, &ValidationError{Issues: issues}
	}
	var out AciDocAntiExample
	out.Input, issues = decodeAciDocInput(kept, keyAciInput, base, issues)
	out.WhyWrong, issues = requireBounded(kept, keyWhyWrong, minAciGuidanceChars, maxAciRationale, base, issues)
	if len(issues) > 0 {
		return AciDocAntiExample{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeAciDocInput(
	kept map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]Value, []Issue) {
	v, ok := kept[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	if len(v.Fields) > maxAciInputProps {
		issues = append(issues, Issue{
			Path: p, Code: IssueCustom,
			Message: fmt.Sprintf("at most %d example-input properties", maxAciInputProps),
		})
	}
	encoded, err := json.Marshal(valueToAny(v))
	if err != nil || utf16Length(string(encoded)) > maxAciInputChars {
		issues = append(issues, Issue{
			Path: p, Code: IssueCustom,
			Message: fmt.Sprintf("serialized example input exceeds %d chars", maxAciInputChars),
		})
	}
	return v.Fields, issues
}

func valueToAny(v Value) any {
	switch v.Kind {
	case KindNull:
		return nil
	case KindBool:
		return v.Bool
	case KindString:
		return v.Text
	case KindInt, KindFloat:
		if f, err := strconv.ParseFloat(v.Number, floatBits); err == nil {
			return f
		}
		return v.Number
	case KindList:
		out := make([]any, 0, len(v.Items))
		for _, item := range v.Items {
			out = append(out, valueToAny(item))
		}
		return out
	case KindMap:
		out := make(map[string]any, len(v.Fields))
		for k, item := range v.Fields {
			out[k] = valueToAny(item)
		}
		return out
	default:
		return nil
	}
}
