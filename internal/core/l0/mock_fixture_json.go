package l0

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"strconv"
)

// jsKind is the kind of a parsed JSON value, as the JavaScript typeof operator and Array.isArray see it.
type jsKind uint8

const (
	jsKindUndefined jsKind = iota
	jsKindNull
	jsKindBoolean
	jsKindNumber
	jsKindString
	jsKindArray
	jsKindObject
)

// jsMaxArrayIndex is the largest property name that JavaScript orders as an array index.
const jsMaxArrayIndex = math.MaxUint32 - 1

// parseJSValue checks the JSON syntax of a whole document and returns its value without surrounding white space.
func parseJSValue(data []byte) (json.RawMessage, error) {
	var value json.RawMessage
	if err := json.Unmarshal(data, &value); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(value), nil
}

// jsKindOf classifies a value that parseJSValue already checked. An absent member is undefined.
func jsKindOf(value json.RawMessage) jsKind {
	if len(value) == 0 {
		return jsKindUndefined
	}
	switch value[0] {
	case 'n':
		return jsKindNull
	case 't', 'f':
		return jsKindBoolean
	case '"':
		return jsKindString
	case '[':
		return jsKindArray
	case '{':
		return jsKindObject
	default:
		return jsKindNumber
	}
}

// jsTypeofObject reports the JavaScript test typeof value === "object" && value !== null.
func jsTypeofObject(value json.RawMessage) bool {
	kind := jsKindOf(value)
	return kind == jsKindArray || kind == jsKindObject
}

// jsFieldsOf returns the members of a typeof-object value. An array has no named members. A later duplicate wins.
func jsFieldsOf(value json.RawMessage) map[string]json.RawMessage {
	fields := map[string]json.RawMessage{}
	if jsKindOf(value) == jsKindObject {
		_ = json.Unmarshal(value, &fields)
	}
	return fields
}

// jsItemsOf returns the items of an array value.
func jsItemsOf(value json.RawMessage) []json.RawMessage {
	var items []json.RawMessage
	_ = json.Unmarshal(value, &items)
	return items
}

// jsStringOf returns a string value.
func jsStringOf(value json.RawMessage, present bool) (string, bool) {
	if !present || jsKindOf(value) != jsKindString {
		return "", false
	}
	var text string
	return text, json.Unmarshal(value, &text) == nil
}

// jsNumberOf returns a number value. A literal out of range becomes an infinity or zero, as in JSON.parse.
func jsNumberOf(value json.RawMessage, present bool) (float64, bool) {
	if !present || jsKindOf(value) != jsKindNumber {
		return 0, false
	}
	number, err := strconv.ParseFloat(string(value), 64)
	if err != nil && !errors.Is(err, strconv.ErrRange) {
		return 0, false
	}
	return number, true
}

// jsStringsOf returns an array whose every item is a string.
func jsStringsOf(value json.RawMessage) ([]string, bool) {
	if jsKindOf(value) != jsKindArray {
		return nil, false
	}
	items := jsItemsOf(value)
	texts := make([]string, 0, len(items))
	for _, item := range items {
		text, ok := jsStringOf(item, true)
		if !ok {
			return nil, false
		}
		texts = append(texts, text)
	}
	return texts, true
}

// jsOwnKeys returns the member names of an object in JavaScript property order.
// Array index names come first in ascending order, then the other names in order of first appearance.
func jsOwnKeys(value json.RawMessage) []string {
	decoder := json.NewDecoder(bytes.NewReader(value))
	if _, err := decoder.Token(); err != nil {
		return nil
	}
	var names []string
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return names
		}
		var member json.RawMessage
		if err := decoder.Decode(&member); err != nil {
			return names
		}
		if name, ok := token.(string); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	var indexes, others []string
	for _, name := range names {
		if _, ok := jsArrayIndex(name); ok {
			indexes = append(indexes, name)
		} else {
			others = append(others, name)
		}
	}
	slices.SortFunc(indexes, func(a, b string) int {
		left, _ := jsArrayIndex(a)
		right, _ := jsArrayIndex(b)
		return cmp.Compare(left, right)
	})
	return append(indexes, others...)
}

// jsArrayIndex parses a canonical array index name.
func jsArrayIndex(name string) (int64, bool) {
	if name == "" || (len(name) > 1 && name[0] == '0') {
		return 0, false
	}
	index, err := strconv.ParseUint(name, 10, 32)
	if err != nil || index > jsMaxArrayIndex {
		return 0, false
	}
	return int64(index), true
}

// jsNumberText formats a number like the JavaScript string conversion, including the infinities.
func jsNumberText(value float64) string {
	switch {
	case math.IsInf(value, 1):
		return "Infinity"
	case math.IsInf(value, -1):
		return "-Infinity"
	case math.IsNaN(value):
		return "NaN"
	default:
		return jsNumberString(value)
	}
}

// jsIsInteger reports the JavaScript Number.isInteger test.
func jsIsInteger(value float64) bool {
	return !math.IsInf(value, 0) && !math.IsNaN(value) && math.Trunc(value) == value
}
