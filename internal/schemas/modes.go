package schemas

import (
	"fmt"
	"slices"
)

// UnknownKeyMode controls how an object decoder handles keys outside its schema.
type UnknownKeyMode string

// UnknownKeyMode values match Zod's strip, strict, and passthrough behaviors.
const (
	UnknownKeysStrip       UnknownKeyMode = "strip"
	UnknownKeysStrict      UnknownKeyMode = "strict"
	UnknownKeysPassthrough UnknownKeyMode = "passthrough"
)

// ValidateObjectKeys filters or rejects unknown object keys according to mode.
func ValidateObjectKeys(
	obj map[string]Value,
	known []string,
	mode UnknownKeyMode,
	base Path,
) (map[string]Value, []Issue) {
	kept := make(map[string]Value, len(obj))
	var unknown []string
	for key, val := range obj {
		if slices.Contains(known, key) {
			kept[key] = val
			continue
		}
		if mode == UnknownKeysPassthrough {
			kept[key] = val
			continue
		}
		if mode == UnknownKeysStrict {
			unknown = append(unknown, key)
		}
	}
	if len(unknown) == 0 {
		return kept, nil
	}
	slices.Sort(unknown)
	issues := make([]Issue, 0, len(unknown))
	for _, key := range unknown {
		issues = append(issues, Issue{
			Path:    base.Append(KeySeg(key)),
			Code:    IssueUnrecognizedKeys,
			Message: fmt.Sprintf("unrecognized key %q", key),
		})
	}
	return kept, issues
}
