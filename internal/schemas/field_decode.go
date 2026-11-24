package schemas

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// optionalDecoded decodes an optional nested value with decode. A present value that fails
// to decode adds its issues. A null value is a type error, as for any other optional field.
func optionalDecoded[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (Field[T], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[T](), issues
	}
	parsed, err := decode(v, base.Append(KeySeg(key)))
	if err != nil {
		return Absent[T](), append(issues, extractIssues(err)...)
	}
	return Set(parsed), issues
}

// optionalStringList reads an optional array of strings and keeps the presence state.
func optionalStringList(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[[]string], []Issue) {
	if _, ok := fields[key]; !ok {
		return Absent[[]string](), issues
	}
	list, next := optionalStringSlice(fields, key, base, issues)
	if len(next) > len(issues) {
		return Absent[[]string](), next
	}
	return Set(list), next
}

// optionalPatternList reads an optional array of strings that each match pattern.
func optionalPatternList(
	fields map[string]Value,
	key, pattern string,
	base Path,
	issues []Issue,
) (Field[[]string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[[]string](), issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindList {
		return Absent[[]string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]string, 0, len(v.Items))
	for i, item := range v.Items {
		s, errs := validatePatternString(item, pattern, p.Append(IndexSeg(i)))
		issues = append(issues, errs...)
		out = append(out, s)
	}
	return Set(out), issues
}

// boundedString checks the UTF-16 length of a string value against minLen and maxLen.
// A maxLen of zero means no upper bound.
func boundedString(v Value, p Path, minLen, maxLen int, issues []Issue) (string, []Issue) {
	if v.Kind != KindString {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	n := utf16Length(v.Text)
	if n < minLen {
		issues = append(
			issues, Issue{Path: p, Code: IssueTooSmall, Message: fmt.Sprintf("must have at least %d chars", minLen)},
		)
	}
	if maxLen > 0 && n > maxLen {
		issues = append(issues, Issue{Path: p, Code: IssueTooBig, Message: fmt.Sprintf("exceeds %d chars", maxLen)})
	}
	return v.Text, issues
}

// requireBounded reads a required string field with length bounds.
func requireBounded(
	fields map[string]Value,
	key string,
	minLen, maxLen int,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	return boundedString(v, p, minLen, maxLen, issues)
}

// optionalBounded reads an optional string field with length bounds.
func optionalBounded(
	fields map[string]Value,
	key string,
	minLen, maxLen int,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	if _, ok := fields[key]; !ok {
		return Absent[string](), issues
	}
	s, next := requireBounded(fields, key, minLen, maxLen, base, issues)
	if len(next) > len(issues) {
		return Absent[string](), next
	}
	return Set(s), next
}

// decodeList decodes every item of an array with decode and collects all issues.
func decodeList[T any](
	v Value,
	p Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) ([]T, []Issue) {
	if v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	out := make([]T, 0, len(v.Items))
	for i, item := range v.Items {
		parsed, err := decode(item, p.Append(IndexSeg(i)))
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		out = append(out, parsed)
	}
	return out, issues
}

// optionalDecodedList decodes an optional array of nested values.
func optionalDecodedList[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (Field[[]T], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[[]T](), issues
	}
	list, next := decodeList(v, base.Append(KeySeg(key)), decode, issues)
	if len(next) > len(issues) {
		return Absent[[]T](), next
	}
	return Set(list), next
}

// decodeEnumList decodes an array of strings through parse.
func decodeEnumList[T ~string](parse func(string) (T, error)) func(Value, Path) ([]T, error) {
	return func(val Value, p Path) ([]T, error) {
		items, issues := decodeList(val, p, func(item Value, ip Path) (T, error) {
			return parseEnumField(item, ip, parse)
		}, nil)
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return items, nil
	}
}

// parseLocalEnum validates raw against the closed set allowed. The label names the set in errors.
func parseLocalEnum[T ~string](label, raw string, allowed ...T) (T, error) {
	if value := T(raw); slices.Contains(allowed, value) {
		return value, nil
	}
	return "", fmt.Errorf("invalid %s %q", label, raw)
}

// optionalDateTime reads an optional ISO 8601 date-time string.
func optionalDateTime(fields map[string]Value, key string, base Path, issues []Issue) (Field[string], []Issue) {
	if _, ok := fields[key]; !ok {
		return Absent[string](), issues
	}
	s, next := requireDateTime(fields, key, base, issues)
	if len(next) > len(issues) {
		return Absent[string](), next
	}
	return Set(s), next
}

// patternDecoder builds a decoder for a bare JSON string that must match pattern.
func patternDecoder(pattern string) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeJSON(raw, limits)
		if err != nil {
			return nil, err
		}
		s, issues := validatePatternString(val, pattern, nil)
		if len(issues) > 0 {
			return nil, &ValidationError{Issues: issues}
		}
		return s, nil
	}
}

// yamlStructuredDecoder builds a decoder for authored YAML documents. JSON is valid YAML.
func yamlStructuredDecoder[T any](fn func(Value, Path) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := DecodeYAML(raw, limits)
		if err != nil {
			return nil, err
		}
		return fn(val, nil)
	}
}

// decodeRequiredList decodes a required array of nested values.
func decodeRequiredList[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) ([]T, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	return decodeList(v, p, decode, issues)
}

// decodeRequiredObject decodes a required nested object.
func decodeRequiredObject[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (T, []Issue) {
	var zero T
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return zero, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	parsed, err := decode(v, p)
	if err != nil {
		return zero, append(issues, extractIssues(err)...)
	}
	return parsed, issues
}

// boolDefault reads an optional bool and applies fallback when the key is absent.
func boolDefault(fields map[string]Value, key string, fallback bool, base Path, issues []Issue) (bool, []Issue) {
	field, next := optionalBoolField(fields, key, base, issues)
	return ApplyDefault(field, fallback), next
}

func itoa(n int) string { return strconv.Itoa(n) }

// optionalUUID reads an optional UUID string.
func optionalUUID(fields map[string]Value, key string, base Path, issues []Issue) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	return optionalUUIDField(v, base.Append(KeySeg(key)), issues)
}

// requireNumberMap reads a required object whose values are numbers.
func requireNumberMap(fields map[string]Value, key string, base Path, issues []Issue) (map[string]float64, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]float64, len(v.Fields))
	for _, name := range sortedKeys(v.Fields) {
		item := v.Fields[name]
		n, errs := parseNumber(item, p.Append(KeySeg(name)))
		issues = append(issues, errs...)
		out[name] = n
	}
	return out, issues
}

// oneOf builds a parser for a closed set of plain strings.
func oneOf(label string, values ...string) func(string) (string, error) {
	return func(raw string) (string, error) { return parseLocalEnum(label, raw, values...) }
}

// errAllowDefault rejects an allow outcome as a default: no rule means no grant.
var errAllowDefault = errors.New("a default outcome must not allow")

// errNotUUID rejects an identifier that must be a UUID.
var errNotUUID = errors.New("expected a UUID")
