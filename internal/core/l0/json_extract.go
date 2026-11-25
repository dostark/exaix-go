package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

const jsonPathSeparator = "."

// ErrInvalidJSONInput reports that the input of JSONExtract is not valid JSON.
var ErrInvalidJSONInput = errors.New("invalid JSON input")

// ErrFieldNotFound reports that a field path does not select a value.
var ErrFieldNotFound = errors.New("field not found")

func isIndexSegment(segment string) bool {
	if segment == "" {
		return false
	}
	for _, r := range segment {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// JSONExtract selects the value at a dot-separated field path from a JSON document.
// A numeric segment indexes an array. A missing key, an index past the end and a step into a scalar or null
// return ErrFieldNotFound. Only own keys are found.
func JSONExtract(input, fieldPath string) (json.RawMessage, error) {
	decoder := json.NewDecoder(strings.NewReader(input))
	decoder.UseNumber()
	var current any
	if err := decoder.Decode(&current); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidJSONInput, err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: trailing data", ErrInvalidJSONInput)
	}
	for segment := range strings.SplitSeq(fieldPath, jsonPathSeparator) {
		next, ok := step(current, segment)
		if !ok {
			return nil, fmt.Errorf("%w: field %q", ErrFieldNotFound, fieldPath)
		}
		current = next
	}
	var out bytes.Buffer
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(current); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(out.Bytes()), nil
}

func step(current any, segment string) (any, bool) {
	switch typed := current.(type) {
	case []any:
		if !isIndexSegment(segment) {
			return nil, false
		}
		index, err := strconv.Atoi(segment)
		if err != nil || index >= len(typed) {
			return nil, false
		}
		return typed[index], true
	case map[string]any:
		next, ok := typed[segment]
		return next, ok
	default:
		return nil, false
	}
}
