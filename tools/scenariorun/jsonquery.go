package main

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"unicode/utf16"
)

const (
	queryMapAll  = "[]"
	queryMapStar = "[*]"
)

// queryValue is a json-query result. An undefined value is a missing key or index, as in JavaScript.
type queryValue struct {
	value   any
	defined bool
}

func defined(value any) queryValue { return queryValue{value: value, defined: true} }

// checkJSONQuery evaluates a json-query criterion against the step's stdout, as the reference runner does.
// Empty stdout reads as {}. Stdout that is not JSON makes the criterion an error.
func checkJSONQuery(criterion Criterion, stdout string) criterionCheck {
	if stdout == "" {
		stdout = emptyJSONDocument
	}
	var document any
	if err := json.Unmarshal([]byte(stdout), &document); err != nil {
		return criterionCheck{status: CriterionError, message: "stdout is not JSON: " + err.Error()}
	}
	result := runJSONQuery(document, criterion.Query)
	if ok, message := queryPasses(criterion, result); !ok {
		return failedf("JSON query %q %s", criterion.Query, message)
	}
	return passed()
}

// runJSONQuery walks dot-separated parts. [n] indexes an array; [] or [*] maps the later keys over an array.
func runJSONQuery(document any, query string) queryValue {
	result, mapped := defined(document), false
	for part := range strings.SplitSeq(query, ".") {
		switch {
		case part == "":
		case part == queryMapAll || part == queryMapStar:
			if _, isList := result.value.([]any); !isList || !result.defined {
				result = defined([]any{undefinedToNil(result)})
			}
			mapped = true
		case strings.HasPrefix(part, "[") && strings.HasSuffix(part, "]"):
			result = indexValue(result, part[1:len(part)-1])
		default:
			result = memberOrProjection(result, part, mapped)
		}
	}
	return result
}

// memberOrProjection reads a key, or after a map part, reads it from every item of the array.
func memberOrProjection(result queryValue, key string, mapped bool) queryValue {
	items, isList := result.value.([]any)
	if !mapped || !isList || !result.defined {
		return member(result, key)
	}
	projected := make([]any, 0, len(items))
	for _, item := range items {
		projected = append(projected, undefinedToNil(member(defined(item), key)))
	}
	return defined(projected)
}

func undefinedToNil(value queryValue) any {
	if !value.defined {
		return nil
	}
	return value.value
}

func indexValue(value queryValue, text string) queryValue {
	items, isList := value.value.([]any)
	index, err := strconv.Atoi(text)
	if !value.defined || !isList || err != nil || index < 0 || index >= len(items) {
		return queryValue{}
	}
	return defined(items[index])
}

// member reads a key of an object, or an index of an array named by a numeric key.
func member(value queryValue, key string) queryValue {
	if !value.defined {
		return queryValue{}
	}
	switch node := value.value.(type) {
	case map[string]any:
		if item, ok := node[key]; ok {
			return defined(item)
		}
	case []any:
		return indexValue(value, key)
	}
	return queryValue{}
}

// queryPasses applies the first check that the criterion sets: equals, contains, not_empty, min, max and
// unique_count_min. A criterion with none of them passes.
func queryPasses(criterion Criterion, result queryValue) (ok bool, problem string) {
	text, hasText := jsonText(undefinedToNil(result), result.defined)
	switch {
	case len(criterion.Equals) > 0:
		var want any
		wantText := ""
		if json.Unmarshal(criterion.Equals, &want) == nil {
			wantText, _ = jsonText(want, true)
		}
		return hasText && text == wantText, "returned " + text + ", expected " + string(criterion.Equals)
	case len(criterion.Contains) > 0:
		for _, wanted := range rawStrings(criterion.Contains) {
			if !strings.Contains(text, wanted) {
				return false, "does not contain " + strconv.Quote(wanted)
			}
		}
		return true, ""
	case criterion.NotEmpty != nil && *criterion.NotEmpty:
		return nonEmpty(result), "returned an empty value"
	case criterion.Min != nil:
		return comparableNumber(result) >= *criterion.Min, "returned fewer than the minimum"
	case criterion.Max != nil:
		return comparableNumber(result) <= *criterion.Max, "returned more than the maximum"
	}
	if minimum, ok := normalizeJSON(criterion.Raw[fieldUniqueCountMin]).(float64); ok {
		return uniqueCount(result) >= minimum, "returned too few unique items"
	}
	return true, ""
}

func nonEmpty(value queryValue) bool {
	if !value.defined || value.value == nil || value.value == "" {
		return false
	}
	items, isList := value.value.([]any)
	if !isList {
		return true
	}
	if len(items) == 0 {
		return false
	}
	for _, item := range items {
		if !nonEmpty(defined(item)) {
			return false
		}
	}
	return true
}

// comparableNumber is a number itself, the length of an array, or the UTF-16 length of a string; otherwise 0.
func comparableNumber(value queryValue) float64 {
	switch node := value.value.(type) {
	case float64:
		if !math.IsInf(node, 0) && !math.IsNaN(node) {
			return node
		}
	case []any:
		return float64(len(node))
	case string:
		return float64(len(utf16.Encode([]rune(node))))
	}
	return 0
}

func uniqueCount(value queryValue) float64 {
	items, isList := value.value.([]any)
	if !isList {
		return -1
	}
	unique := map[string]bool{}
	for _, item := range items {
		text, _ := jsonText(item, true)
		unique[text] = true
	}
	return float64(len(unique))
}
