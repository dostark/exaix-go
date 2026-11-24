package schemas

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

const repeatedDecodeCount = 40

func orderValue(t *testing.T, raw string) Value {
	t.Helper()
	val, err := DecodeJSON([]byte(raw), DefaultLimits())
	if err != nil {
		t.Fatalf("fixture %s: %v", raw, err)
	}
	return val
}

// TestMapValidationIssueOrder decodes an invalid map repeatedly. Go randomizes map iteration, so a decoder that
// ranges over the map reports its issues in a different order on some runs. Each case also names the expected order.
func TestMapValidationIssueOrder(t *testing.T) {
	t.Parallel()

	const bad = `{"c":1,"a":1,"b":1}`
	badObjects := `{"c":1,"a":1,"b":1}`
	kept := func(key, raw string) map[string]Value { return map[string]Value{key: orderValue(t, raw)} }
	root := Path{}
	cases := map[string]func() []Issue{
		"glob permissions": func() []Issue {
			_, err := decodeGlobPermissions(orderValue(t, `{"c":"x","a":"x","b":"x"}`), root)
			return extractIssues(err)
		},
		"opencode named entries": func() []Issue {
			_, err := decodeOpencodeMapValue(decodeOpencodeAgentValue)(orderValue(t, badObjects), root)
			return extractIssues(err)
		},
		"consensus weights": func() []Issue {
			_, issues := decodeConsensusWeights(kept("weights", `{"c":"x","a":"x","b":"x"}`), root, nil)
			return issues
		},
		"number map": func() []Issue {
			_, issues := requireNumberMap(kept("m", `{"c":"x","a":"x","b":"x"}`), "m", root, nil)
			return issues
		},
		"string map": func() []Issue {
			_, issues := optionalStringMap(kept("m", bad), "m", root, nil)
			return issues
		},
		"string list map": func() []Issue {
			_, issues := optionalStringSliceMap(kept("m", bad), "m", root, nil)
			return issues
		},
		"non-empty string map": func() []Issue {
			_, issues := requireNonEmptyStringMap(kept("m", `{"c":"","a":"","b":""}`), "m", root, nil)
			return issues
		},
		"explicit models": func() []Issue {
			doc := `{"c":{"provider":1},"a":{"provider":1},"b":{"provider":1}}`
			_, _, issues := decodeExplicitModels(kept("models", doc), root)
			return issues
		},
		"model sizes": func() []Issue {
			_, issues := decodeModelSizesMap(orderValue(t, `{"c":1,"a":1,"b":1}`), root, nil)
			return issues
		},
		"catalog models": func() []Issue {
			_, issues := decodeCatalogModelsMap(kept("models", `{"C!":{},"A!":{},"B!":{}}`), root, nil)
			return issues
		},
		"catalog services": func() []Issue {
			_, issues := decodeCatalogServicesMap(kept("services", `{"C!":{},"A!":{},"B!":{}}`), root, nil)
			return issues
		},
		"catalog preferences": func() []Issue {
			_, issues := decodeCatalogPreferencesMap(kept("preferences", `{"C!":[],"A!":[],"B!":[]}`), root, nil)
			return issues
		},
		"service headers": func() []Issue {
			_, err := decodeServiceHeadersValue(orderValue(t, `{"c d":"x","a b":"x","e f":"x"}`), root)
			return extractIssues(err)
		},
		"bindings table": func() []Issue {
			_, err := decodeBindingsTableValue(orderValue(t, `{"c d":{},"a b":{},"e f":{}}`), root)
			return extractIssues(err)
		},
		"binding sources": func() []Issue {
			_, issues := decodeBindingSources(kept("sources", `{"c":{},"a":{},"b":{}}`), root, nil)
			return issues
		},
		"benchmark map": func() []Issue {
			_, issues := decodeBenchmarkMap(orderValue(t, `{"c":["x"],"a":["x"],"b":["x"]}`), root, nil)
			return issues
		},
		"task type map": func() []Issue {
			_, issues := decodeTaskTypeMap(orderValue(t, `{"c":"x","a":"x","b":"x"}`), root, nil)
			return issues
		},
		"count map": func() []Issue {
			_, issues := decodeCountMap(kept("m", `{"c":"x","a":"x","b":"x"}`), "m", root, nil)
			return issues
		},
		"shape map": func() []Issue {
			return validateShape(orderValue(t, `{"c":1,"a":1,"b":1}`), root, mapShape(stringShape()))
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			first := renderIssueOrder(run())
			if len(first) < 2 {
				t.Fatalf("the fixture must produce at least two issues, got %v", first)
			}
			keys := fixtureKeys(name)
			got := keysInIssueOrder(run(), keys)
			if want := slices.Sorted(slices.Values(keys)); !slices.Equal(got, want) {
				t.Errorf("issues follow key order %v, want %v", got, want)
			}
			for range repeatedDecodeCount {
				if got := renderIssueOrder(run()); !slices.Equal(got, first) {
					t.Fatalf("issue order changed between identical decodes: %v then %v", first, got)
				}
			}
		})
	}
}

// fixtureKeys names the map keys that a case's fixture uses.
func fixtureKeys(name string) []string {
	switch name {
	case "catalog models", "catalog services", "catalog preferences":
		return []string{"C!", "A!", "B!"}
	case "service headers", "bindings table":
		return []string{"c d", "a b", "e f"}
	default:
		return []string{"c", "a", "b"}
	}
}

// keysInIssueOrder lists the fixture keys in the order that the issues first name them.
func keysInIssueOrder(issues []Issue, keys []string) []string {
	var order []string
	for _, issue := range issues {
		for segment := range strings.SplitSeq(issue.Path.String(), ".") {
			if slices.Contains(keys, segment) && !slices.Contains(order, segment) {
				order = append(order, segment)
			}
		}
	}
	return order
}

func renderIssueOrder(issues []Issue) []string {
	out := make([]string, 0, len(issues))
	for _, issue := range issues {
		out = append(out, fmt.Sprintf("%s %s", issue.Path.String(), issue.Code))
	}
	return out
}
