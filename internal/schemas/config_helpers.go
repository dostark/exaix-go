package schemas

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"time"
	"unicode/utf16"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Names.
	uuidLayout = "xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx"
	// DateTimePattern is the UTC date-time form with whole or fractional seconds.
	dateTimePattern = `^\d{4}-\d{2}-\d{2}T([01]\d|2[0-3]):[0-5]\d:[0-5]\d(\.\d+)?Z$`

	// Messages.
	msgInvalidDateTime   = "invalid datetime"
	msgMustBePositive    = "must be positive"
	msgMustBeNonNegative = "must be non-negative"

	// Other.
	// Schema.
	supportedSchemaVersion = 1
)

type intBounds struct {
	minVal int
	maxVal int
	hasMin bool
	hasMax bool
}

type floatBounds struct {
	minVal float64
	maxVal float64
	hasMin bool
	hasMax bool
	gtZero bool
}

func minInt(v int) intBounds {
	return intBounds{minVal: v, hasMin: true}
}

func rangeInt(lo, hi int) intBounds {
	return intBounds{minVal: lo, maxVal: hi, hasMin: true, hasMax: true}
}

func minFloat(v float64) floatBounds {
	return floatBounds{minVal: v, hasMin: true}
}

func posFloat() floatBounds {
	return floatBounds{gtZero: true}
}

func rangeFloat(lo, hi float64) floatBounds {
	return floatBounds{minVal: lo, maxVal: hi, hasMin: true, hasMax: true}
}

// sortedKeys returns the keys of m in ascending order. A decoder that ranges over a map uses it, so that the
// same input always produces the same issue order.
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

func decodeStructuredBytes(raw []byte, limits Limits) (Value, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) > 0 {
		switch trimmed[0] {
		case '{', '"':
			return DecodeJSON(raw, limits)
		case '[':
			val, err := DecodeJSON(raw, limits)
			if err == nil {
				return val, nil
			}
			if isSyntaxValidationError(err) {
				return DecodeTOML(raw, limits)
			}
			return Value{}, err
		}
		if bytes.Equal(trimmed, []byte("true")) ||
			bytes.Equal(trimmed, []byte("false")) ||
			bytes.Equal(trimmed, []byte("null")) {
			return DecodeJSON(raw, limits)
		}
	}
	return DecodeTOML(raw, limits)
}

func isSyntaxValidationError(err error) bool {
	verr, ok := errors.AsType[*ValidationError](err)
	return ok && len(verr.Issues) > 0 && verr.Issues[0].Code == IssueSyntaxError
}

func structuredDecoder[T any](fn func(Value, Path) (T, error)) Decoder {
	return func(raw []byte, limits Limits) (any, error) {
		val, err := decodeStructuredBytes(raw, limits)
		if err != nil {
			return nil, err
		}
		return fn(val, nil)
	}
}

func decodeOptionalPtr[T any](
	fields map[string]Value,
	key string,
	base Path,
	decode func(Value, Path) (T, error),
	issues []Issue,
) (*T, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	parsed, err := decode(v, base.Append(KeySeg(key)))
	if err != nil {
		return nil, append(issues, extractIssues(err)...)
	}
	return &parsed, issues
}

func decodeConfigBlock[T any](
	fields map[string]Value,
	key string,
	fallback T,
	base Path,
	issues []Issue,
	decode func(Value, T, Path, []Issue) (T, []Issue),
) (T, []Issue) {
	if value, ok := fields[key]; ok {
		return decode(value, fallback, base.Append(KeySeg(key)), issues)
	}
	return fallback, issues
}

func decodeObjectKeys(
	val Value,
	known []string,
	mode UnknownKeyMode,
	base Path,
) (map[string]Value, []Issue) {
	if val.Kind != KindMap {
		return nil, []Issue{{Path: base, Code: IssueInvalidType, Message: msgExpectedObject}}
	}
	return ValidateObjectKeys(val.Fields, known, mode, base)
}

func parseSafeInt(val Value, path Path) (int, error) {
	if val.Kind != KindInt && val.Kind != KindFloat {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedInteger}}}
	}
	num, err := strconv.ParseFloat(val.Number, floatBits)
	if err != nil || math.IsInf(num, 0) || math.IsNaN(num) || math.Trunc(num) != num {
		return 0, &ValidationError{Issues: []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedInteger}}}
	}
	if num > maxSafeInteger {
		return 0, &ValidationError{Issues: []Issue{{
			Path: path, Code: IssueTooBig, Message: "exceeds safe integer range",
		}}}
	}
	if num < -maxSafeInteger {
		return 0, &ValidationError{Issues: []Issue{{
			Path: path, Code: IssueTooSmall, Message: "below safe integer range",
		}}}
	}
	return int(num), nil
}

func parseIntBounded(val Value, path Path, b intBounds) (int, []Issue) {
	n, err := parseSafeInt(val, path)
	if err != nil {
		return 0, extractIssues(err)
	}
	if b.hasMin && n < b.minVal {
		return 0, []Issue{{Path: path, Code: IssueTooSmall, Message: fmt.Sprintf("must be at least %d", b.minVal)}}
	}
	if b.hasMax && n > b.maxVal {
		return 0, []Issue{{Path: path, Code: IssueTooBig, Message: fmt.Sprintf("must be at most %d", b.maxVal)}}
	}
	return n, nil
}

func parseNumber(val Value, path Path) (float64, []Issue) {
	if val.Kind != KindInt && val.Kind != KindFloat {
		return 0, []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedNumber}}
	}
	num, err := strconv.ParseFloat(val.Number, floatBits)
	if err != nil || math.IsInf(num, 0) || math.IsNaN(num) {
		return 0, []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedNumber}}
	}
	return num, nil
}

func parseFloatBounded(val Value, path Path, b floatBounds) (float64, []Issue) {
	num, errs := parseNumber(val, path)
	if len(errs) > 0 {
		return 0, errs
	}
	if b.gtZero && num <= 0 {
		return 0, []Issue{{Path: path, Code: IssueTooSmall, Message: msgMustBePositive}}
	}
	if b.hasMin && num < b.minVal {
		return 0, []Issue{{Path: path, Code: IssueTooSmall, Message: fmt.Sprintf("must be at least %g", b.minVal)}}
	}
	if b.hasMax && num > b.maxVal {
		return 0, []Issue{{Path: path, Code: IssueTooBig, Message: fmt.Sprintf("must be at most %g", b.maxVal)}}
	}
	return num, nil
}

func optionalIntDefault(
	fields map[string]Value,
	key string,
	fallback int,
	b intBounds,
	base Path,
	issues []Issue,
) (int, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	n, errs := parseIntBounded(v, base.Append(KeySeg(key)), b)
	if len(errs) > 0 {
		return fallback, append(issues, errs...)
	}
	return n, issues
}

func optionalIntField(
	fields map[string]Value,
	key string,
	b intBounds,
	base Path,
	issues []Issue,
) (Field[int], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[int](), issues
	}
	n, errs := parseIntBounded(v, base.Append(KeySeg(key)), b)
	if len(errs) > 0 {
		return Absent[int](), append(issues, errs...)
	}
	return Set(n), issues
}

func optionalFloatDefault(
	fields map[string]Value,
	key string,
	fallback float64,
	b floatBounds,
	base Path,
	issues []Issue,
) (float64, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	n, errs := parseFloatBounded(v, base.Append(KeySeg(key)), b)
	if len(errs) > 0 {
		return fallback, append(issues, errs...)
	}
	return n, issues
}

func optionalFloatField(
	fields map[string]Value,
	key string,
	b floatBounds,
	base Path,
	issues []Issue,
) (Field[float64], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[float64](), issues
	}
	n, errs := parseFloatBounded(v, base.Append(KeySeg(key)), b)
	if len(errs) > 0 {
		return Absent[float64](), append(issues, errs...)
	}
	return Set(n), issues
}

func optionalBoolField(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[bool], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[bool](), issues
	}
	if v.Kind != KindBool {
		return Absent[bool](), append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedBool,
		})
	}
	return Set(v.Bool), issues
}

func optionalStringDefault(
	fields map[string]Value,
	key, fallback string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	if v.Kind != KindString {
		return fallback, append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedString,
		})
	}
	return v.Text, issues
}

func optionalStringField(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	if v.Kind != KindString {
		return Absent[string](), append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedString,
		})
	}
	return Set(v.Text), issues
}

func optionalEnumDefault[T ~string](
	fields map[string]Value,
	key string,
	fallback T,
	parse func(string) (T, error),
	base Path,
	issues []Issue,
) (T, []Issue) {
	v, ok := fields[key]
	if !ok {
		return fallback, issues
	}
	parsed, err := parseEnumField(v, base.Append(KeySeg(key)), parse)
	if err != nil {
		return fallback, append(issues, extractIssues(err)...)
	}
	return parsed, issues
}

func optionalEnumField[T ~string](
	fields map[string]Value,
	key string,
	parse func(string) (T, error),
	base Path,
	issues []Issue,
) (Field[T], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[T](), issues
	}
	parsed, err := parseEnumField(v, base.Append(KeySeg(key)), parse)
	if err != nil {
		return Absent[T](), append(issues, extractIssues(err)...)
	}
	return Set(parsed), issues
}

func optionalStringSliceDefault(
	fields map[string]Value,
	key string,
	fallback []string,
	base Path,
	issues []Issue,
) ([]string, []Issue) {
	if _, ok := fields[key]; !ok {
		out := make([]string, len(fallback))
		copy(out, fallback)
		return out, issues
	}
	return optionalStringSlice(fields, key, base, issues)
}

func optionalStringMap(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]string, len(v.Fields))
	for _, k := range sortedKeys(v.Fields) {
		item := v.Fields[k]
		if item.Kind != KindString {
			issues = append(issues, Issue{
				Path: p.Append(KeySeg(k)), Code: IssueInvalidType, Message: msgExpectedString,
			})
			continue
		}
		out[k] = item.Text
	}
	return out, issues
}

func optionalStringSliceMap(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string][]string, []Issue) {
	v, ok := fields[key]
	if !ok {
		return nil, issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string][]string, len(v.Fields))
	for _, k := range sortedKeys(v.Fields) {
		item := v.Fields[k]
		kp := p.Append(KeySeg(k))
		if item.Kind != KindList {
			issues = append(issues, Issue{Path: kp, Code: IssueInvalidType, Message: msgExpectedArray})
			continue
		}
		slice := make([]string, 0, len(item.Items))
		for i, elem := range item.Items {
			if elem.Kind != KindString {
				issues = append(issues, Issue{
					Path: kp.Append(IndexSeg(i)), Code: IssueInvalidType, Message: msgExpectedString,
				})
				continue
			}
			slice = append(slice, elem.Text)
		}
		out[k] = slice
	}
	return out, issues
}

func isValidURL(raw string) bool {
	parsed, err := url.ParseRequestURI(raw)
	return err == nil && parsed.Scheme != "" && parsed.Host != ""
}

func isValidUUID(raw string) bool {
	if len(raw) != len(uuidLayout) {
		return false
	}
	for i := range len(raw) {
		ch := raw[i]
		if uuidLayout[i] == '-' {
			if ch != '-' {
				return false
			}
			continue
		}
		isHex := (ch >= '0' && ch <= '9') || (ch >= 'a' && ch <= 'f') || (ch >= 'A' && ch <= 'F')
		if !isHex {
			return false
		}
	}
	return true
}

// isValidDateTime accepts an ISO 8601 date-time in UTC with whole or fractional seconds and a four-digit year.
// It rejects numeric offsets, comma fractions, lower-case designators and dates that do not exist.
func isValidDateTime(raw string) bool {
	if !matchesPattern(dateTimePattern, raw) {
		return false
	}
	_, err := time.Parse(time.DateOnly, raw[:len(time.DateOnly)])
	return err == nil
}

func matchesPattern(pattern, raw string) bool {
	ok, err := regexp.MatchString(pattern, raw)
	return err == nil && ok
}

func validatePatternString(val Value, pattern string, path Path) (string, []Issue) {
	if val.Kind != KindString {
		return "", []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedString}}
	}
	if !matchesPattern(pattern, val.Text) {
		return "", []Issue{{Path: path, Code: IssueInvalidString, Message: msgInvalidPattern}}
	}
	return val.Text, nil
}

func utf16Length(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

func optionalPatternField(
	fields map[string]Value,
	key, pattern string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	s, errs := validatePatternString(v, pattern, base.Append(KeySeg(key)))
	if len(errs) > 0 {
		return Absent[string](), append(issues, errs...)
	}
	return Set(s), issues
}

func requirePatternString(
	fields map[string]Value,
	key, pattern string,
	base Path,
	issues []Issue,
) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	s, errs := validatePatternString(v, pattern, p)
	return s, append(issues, errs...)
}

func optionalURLField(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (Field[string], []Issue) {
	v, ok := fields[key]
	if !ok {
		return Absent[string](), issues
	}
	p := base.Append(KeySeg(key))
	if v.Kind != KindString {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if !isValidURL(v.Text) {
		return Absent[string](), append(issues, Issue{Path: p, Code: IssueInvalidString, Message: msgInvalidURL})
	}
	return Set(v.Text), issues
}

func requireNonEmptyStringMap(
	fields map[string]Value,
	key string,
	base Path,
	issues []Issue,
) (map[string]string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindMap {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedObject})
	}
	out := make(map[string]string, len(v.Fields))
	for _, k := range sortedKeys(v.Fields) {
		item := v.Fields[k]
		s, errs := nonEmptyString(item, p.Append(KeySeg(k)), nil)
		if len(errs) > 0 {
			issues = append(issues, errs...)
			continue
		}
		out[k] = s
	}
	return out, issues
}

// requireSchemaVersion requires the schema version that every persisted record of this package carries.
func requireSchemaVersion(fields map[string]Value, key string, base Path, issues []Issue) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	msg := fmt.Sprintf("expected %d", supportedSchemaVersion)
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidValue, Message: msg})
	}
	n, err := parseSafeInt(v, p)
	if err != nil {
		return 0, append(issues, extractIssues(err)...)
	}
	if n != supportedSchemaVersion {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidValue, Message: msg})
	}
	return n, issues
}

func requireString(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindString {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	return v.Text, issues
}

func requireBool(fields map[string]Value, key string, base Path, issues []Issue) (bool, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok || v.Kind != KindBool {
		return false, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedBool})
	}
	return v.Bool, issues
}

func requireStringSlice(fields map[string]Value, key string, base Path, issues []Issue) ([]string, []Issue) {
	if _, ok := fields[key]; !ok {
		return nil, append(issues, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidType, Message: msgExpectedArray,
		})
	}
	return optionalStringSlice(fields, key, base, issues)
}

func requireIntBounded(
	fields map[string]Value,
	key string,
	b intBounds,
	base Path,
	issues []Issue,
) (int, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return 0, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedInteger})
	}
	n, errs := parseIntBounded(v, p, b)
	return n, append(issues, errs...)
}

func requireUUID(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	s, next := requireString(fields, key, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	if !isValidUUID(s) {
		return "", append(next, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidString, Message: msgInvalidUUID,
		})
	}
	return s, next
}

func requireDateTime(fields map[string]Value, key string, base Path, issues []Issue) (string, []Issue) {
	s, next := requireString(fields, key, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	if !isValidDateTime(s) {
		return "", append(next, Issue{
			Path: base.Append(KeySeg(key)), Code: IssueInvalidString, Message: msgInvalidDateTime,
		})
	}
	return s, next
}

func parseDigestValue(val Value, path Path) (leaf.Digest, []Issue) {
	if val.Kind != KindString {
		return "", []Issue{{Path: path, Code: IssueInvalidType, Message: msgExpectedString}}
	}
	d, err := leaf.ParseDigest(val.Text)
	if err != nil {
		return "", []Issue{{Path: path, Code: IssueInvalidString, Message: err.Error()}}
	}
	return d, nil
}

func requireDigest(fields map[string]Value, key string, base Path, issues []Issue) (leaf.Digest, []Issue) {
	v, ok := fields[key]
	p := base.Append(KeySeg(key))
	if !ok {
		return "", append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	d, errs := parseDigestValue(v, p)
	return d, append(issues, errs...)
}
