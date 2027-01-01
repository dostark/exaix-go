package schemas

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

const (
	emptyListMarker = "[]"
	emptyMapMarker  = "{}"
	// ProviderOptions holds the provider option sections ai_anthropic, ai_vertex and ai_openrouter.
	providerOptionsField = "ProviderOptions"
)

// goOnlyLeafPaths lists the settings of a shared section that the reference implementation does not have.
func goOnlyLeafPaths() []string {
	return []string{
		"paths.deps",
		"tools.maxfilebytes",
		"tools.runcommand.timeoutms",
		"tools.runcommand.stalltimeoutms",
		"tools.runcommand.maxoutputbytes",
		"tools.runcommand.memorylimit",
		"tools.runcommand.cpulimit",
		"tools.runcommand.pidslimit",
		"tools.runcommand.tmpfslimit",
		"tools.runcommand.workdisklimit",
	}
}

// goOnlyTopLevelSections lists the top-level blocks that the reference decoder does not have.
func goOnlyTopLevelSections() []string { return []string{"policy", "react", "security", "localapi"} }

// approvedDivergences lists the reference paths where Go deliberately differs from the pinned decoder. Each
// entry names its reason. Commit daf49c0 raised the default model size profiles to current model tiers.
//
// Only the defaults case applies them: the authored case sets every leaf, so Go must match it exactly.
func approvedDivergences() map[string]string {
	return map[string]string{
		"modelsizes.s.mincontextwindow":  "default size tiers follow current models",
		"modelsizes.m.mincontextwindow":  "default size tiers follow current models",
		"modelsizes.l.mincontextwindow":  "default size tiers follow current models",
		"modelsizes.l.maxcostpermtok":    "default size tiers follow current models",
		"modelsizes.xl.mincontextwindow": "default size tiers follow current models",
		"modelsizes.xl.maxcostpermtok":   "default size tiers follow current models",
	}
}

// providerOptionSections maps a ProviderOptions key to the configuration section that authored it.
func providerOptionSections() []string { return []string{"aianthropic", "aivertex", "aiopenrouter"} }

func providerOptionSectionKeys() map[string]string {
	return map[string]string{"anthropic": "aianthropic", "vertex-ai": "aivertex", "openrouter": "aiopenrouter"}
}

type generatedReference struct {
	Defaults map[string]any `json:"defaults"`
	Authored map[string]any `json:"authored"`
}

func readGeneratedReference(t *testing.T) generatedReference {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("testdata", "config", "generated", "reference.json"))
	if err != nil {
		t.Fatal(err)
	}
	var reference generatedReference
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	return reference
}

// TestDecodeConfigMatchesTypeScriptReference compares every decoded value of a configuration with the output
// of the pinned TypeScript decoder. The authored document sets each leaf that has a default to a different valid
// value, so a dropped or misrouted value shows as a path difference. See testdata/config/generated.
func TestDecodeConfigMatchesTypeScriptReference(t *testing.T) {
	t.Parallel()
	reference := readGeneratedReference(t)
	authored, err := os.ReadFile(filepath.Join("testdata", "config", "generated", "authored.toml"))
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]struct {
		toml []byte
		want map[string]any
	}{
		"defaults": {[]byte("[system]\nroot = \".\"\n"), reference.Defaults},
		"authored": {authored, reference.Authored},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			cfg := mustDecodeConfig(t, tc.toml)
			got := flattenConfig(cfg)
			want := flattenReference(tc.want)
			var divergences map[string]string
			if name == "defaults" {
				dropProviderOptionSections(want)
				divergences = approvedDivergences()
			}
			for _, diff := range diffFlattened(got, want, divergences) {
				t.Error(diff)
			}
		})
	}
}

// dropProviderOptionSections removes the provider option sections from a reference. Config keeps a provider
// option section only when the file authors it, and the typed accessors apply the defaults.
func dropProviderOptionSections(flat map[string]any) {
	for path := range flat {
		for _, section := range providerOptionSections() {
			if path == section || strings.HasPrefix(path, section+".") {
				delete(flat, path)
			}
		}
	}
}

func normalizeName(name string) string {
	return strings.ToLower(strings.NewReplacer("_", "", "-", "").Replace(name))
}

func flattenConfig(cfg Config) map[string]any {
	out := map[string]any{}
	root := reflect.ValueOf(cfg)
	for i := range root.NumField() {
		field := root.Type().Field(i)
		switch {
		case slices.Contains(goOnlyTopLevelSections(), normalizeName(field.Name)):
		case field.Name == providerOptionsField:
			for _, key := range slices.Sorted(maps.Keys(cfg.ProviderOptions)) {
				flattenValue(reflect.ValueOf(cfg.ProviderOptions[key]), providerOptionSectionKeys()[key], out)
			}
		default:
			flattenValue(root.Field(i), normalizeName(field.Name), out)
		}
	}
	return out
}

func flattenReference(doc map[string]any) map[string]any {
	out := map[string]any{}
	for key, value := range doc {
		flattenJSONValue(value, normalizeName(key), out)
	}
	return out
}

func flattenJSONValue(value any, path string, out map[string]any) {
	switch v := value.(type) {
	case map[string]any:
		if len(v) == 0 {
			out[path] = emptyMapMarker
		}
		for key, item := range v {
			flattenJSONValue(item, path+"."+normalizeName(key), out)
		}
	case []any:
		if len(v) == 0 {
			out[path] = emptyListMarker
		}
		for i, item := range v {
			flattenJSONValue(item, fmt.Sprintf("%s.%d", path, i), out)
		}
	case nil:
	default:
		out[path] = v
	}
}

func flattenValue(v reflect.Value, path string, out map[string]any) {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if !v.IsNil() {
			flattenValue(v.Elem(), path, out)
		}
	case reflect.Struct:
		flattenStruct(v, path, out)
	case reflect.Map:
		if v.Len() == 0 {
			out[path] = emptyMapMarker
		}
		for _, key := range v.MapKeys() {
			flattenValue(v.MapIndex(key), path+"."+normalizeName(key.String()), out)
		}
	case reflect.Slice:
		if v.Len() == 0 {
			out[path] = emptyListMarker
		}
		for i := range v.Len() {
			flattenValue(v.Index(i), fmt.Sprintf("%s.%d", path, i), out)
		}
	case reflect.Bool:
		out[path] = v.Bool()
	case reflect.String:
		out[path] = v.String()
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		out[path] = float64(v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		out[path] = float64(v.Uint())
	case reflect.Float32, reflect.Float64:
		out[path] = v.Float()
	default:
		out[path] = fmt.Sprintf("unsupported kind %s", v.Kind())
	}
}

func flattenStruct(v reflect.Value, path string, out map[string]any) {
	if value, ok := reflect.TypeAssert[Value](v); ok {
		flattenJSONValue(valueToAny(value), path, out)
		return
	}
	if strings.HasPrefix(v.Type().Name(), "Field[") {
		if v.FieldByName("State").Uint() == uint64(StateSet) {
			flattenValue(v.FieldByName("Value"), path, out)
		}
		return
	}
	for i := range v.NumField() {
		field := v.Type().Field(i)
		if !field.IsExported() || isPresenceCompanion(v.Type(), field.Name) {
			continue
		}
		if field.Anonymous {
			flattenValue(v.Field(i), path, out)
			continue
		}
		flattenValue(v.Field(i), path+"."+normalizeName(field.Name), out)
	}
}

// isPresenceCompanion reports a HasX bool that records whether the sibling field X was authored.
func isPresenceCompanion(t reflect.Type, name string) bool {
	if !strings.HasPrefix(name, "Has") {
		return false
	}
	_, ok := t.FieldByName(strings.TrimPrefix(name, "Has"))
	return ok
}

func isZeroLeaf(value any) bool {
	switch v := value.(type) {
	case bool:
		return !v
	case float64:
		return v == 0
	case string:
		return v == "" || v == emptyListMarker || v == emptyMapMarker
	}
	return false
}

func diffFlattened(got, want map[string]any, divergences map[string]string) []string {
	var diffs []string
	for _, path := range slices.Sorted(maps.Keys(want)) {
		gotValue, ok := got[path]
		if _, approved := divergences[path]; approved {
			continue
		}
		switch {
		case !ok:
			diffs = append(diffs, fmt.Sprintf("%s: decoded value is missing, want %v", path, want[path]))
		case gotValue != want[path]:
			diffs = append(diffs, fmt.Sprintf("%s: got %v, want %v", path, gotValue, want[path]))
		}
	}
	for _, path := range slices.Sorted(maps.Keys(got)) {
		if slices.Contains(goOnlyLeafPaths(), path) {
			continue
		}
		if _, ok := want[path]; !ok && !isZeroLeaf(got[path]) {
			diffs = append(diffs, fmt.Sprintf("%s: decoded %v has no reference value", path, got[path]))
		}
	}
	return diffs
}
