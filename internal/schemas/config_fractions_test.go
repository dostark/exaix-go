package schemas

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

const fractionStep = 0.5

type fractionProbe struct {
	Path     []any   `json:"path"`
	Value    float64 `json:"value"`
	Accepted bool    `json:"accepted"`
}

func cloneValue(v Value) Value {
	out := v
	if v.Items != nil {
		out.Items = make([]Value, len(v.Items))
		for i, item := range v.Items {
			out.Items[i] = cloneValue(item)
		}
	}
	if v.Fields != nil {
		out.Fields = make(map[string]Value, len(v.Fields))
		for key, item := range v.Fields {
			out.Fields[key] = cloneValue(item)
		}
	}
	return out
}

// setNumber replaces the number at path with number. It reports false when the path does not lead to a value.
func setNumber(root Value, path []any, number float64) bool {
	parent := root
	for _, segment := range path[:len(path)-1] {
		next, ok := member(parent, segment)
		if !ok {
			return false
		}
		parent = next
	}
	last := path[len(path)-1]
	if _, ok := member(parent, last); !ok {
		return false
	}
	replacement := Value{Kind: KindFloat, Number: strconv.FormatFloat(number, 'g', -1, floatBits)}
	switch key := last.(type) {
	case string:
		parent.Fields[key] = replacement
	case float64:
		parent.Items[int(key)] = replacement
	}
	return true
}

// member returns the child of node that a path segment names. The child shares its maps and lists with node.
func member(node Value, segment any) (Value, bool) {
	switch key := segment.(type) {
	case string:
		item, ok := node.Fields[key]
		return item, ok
	case float64:
		if index := int(key); index >= 0 && index < len(node.Items) {
			return node.Items[index], true
		}
	}
	return Value{}, false
}

// TestDecodeConfigAcceptsFractionalNumbers shifts each numeric leaf of the authored configuration by half a unit and
// requires that DecodeConfig accepts or rejects it as the pinned decoder does. A field that the pinned schema declares
// as a number accepts a fraction, and a field that it declares as an integer rejects one.
func TestDecodeConfigAcceptsFractionalNumbers(t *testing.T) {
	t.Parallel()

	dir := filepath.Join("testdata", "config", "generated")
	var probes []fractionProbe
	if err := json.Unmarshal([]byte(readFile(t, filepath.Join(dir, "fractions.json"))), &probes); err != nil {
		t.Fatal(err)
	}
	base, err := DecodeTOML([]byte(readFile(t, filepath.Join(dir, "authored.toml"))), DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if len(probes) == 0 {
		t.Fatal("no fraction probes loaded")
	}
	for _, probe := range probes {
		name := strings.Join(pathNames(probe.Path), ".")
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if accepted := acceptsFraction(t, base, probe); accepted != probe.Accepted {
				t.Errorf("%s: fraction accepted = %v, the pinned decoder gives %v", name, accepted, probe.Accepted)
			}
		})
	}
}

// acceptsFraction reports whether DecodeConfig accepts the leaf shifted by half a unit in either direction.
func acceptsFraction(t *testing.T, base Value, probe fractionProbe) bool {
	t.Helper()
	for _, delta := range []float64{fractionStep, -fractionStep} {
		doc := cloneValue(base)
		if !setNumber(doc, probe.Path, probe.Value+delta) {
			t.Fatalf("the authored configuration has no value at %v", probe.Path)
		}
		if _, err := decodeConfigValue(doc, nil); err == nil {
			return true
		}
	}
	return false
}

func pathNames(path []any) []string {
	names := make([]string, len(path))
	for i, segment := range path {
		names[i] = fmt.Sprint(segment)
	}
	return names
}
