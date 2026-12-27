//layercheck:host-test reads the frozen admin conformance fixture from the repository testdata

package l1_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/schemas"
)

type adminRegistryFixture struct {
	Output struct {
		Count    int `json:"count"`
		Settings []struct {
			Key           string          `json:"key"`
			Default       json.RawMessage `json:"default"`
			DefaultAbsent bool            `json:"default_absent"`
			Type          string          `json:"type"`
			Description   string          `json:"description"`
			Swap          string          `json:"swap"`
			Edition       []string        `json:"edition"`
			Tier          string          `json:"tier"`
			Min           *float64        `json:"min"`
			Max           *float64        `json:"max"`
			Enum          []string        `json:"enum"`
		} `json:"settings"`
	} `json:"output"`
}

func loadAdminRegistryFixture(t *testing.T) adminRegistryFixture {
	t.Helper()
	// #nosec G304 -- The test reads the frozen fixture from its fixed repository path.
	data, err := os.ReadFile(filepath.Join("testdata", "registry-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	var document struct {
		Input struct {
			Content string `json:"content"`
		} `json:"input"`
	}
	if err = json.Unmarshal(data, &document); err != nil {
		t.Fatal(err)
	}
	var fixture adminRegistryFixture
	if err = json.Unmarshal([]byte(document.Input.Content), &fixture); err != nil {
		t.Fatal(err)
	}
	return fixture
}

func TestAdminConfigSettingsMatchKept(t *testing.T) {
	fixture := loadAdminRegistryFixture(t)
	registry := l1.NewAdminConfigRegistry()
	if fixture.Output.Count != len(fixture.Output.Settings) {
		t.Fatalf("fixture count %d, settings %d", fixture.Output.Count, len(fixture.Output.Settings))
	}
	for _, want := range fixture.Output.Settings {
		definition, found := registry.Definition(want.Key)
		if !found {
			t.Errorf("setting %s is not registered", want.Key)
			continue
		}
		if definition.Description != want.Description {
			t.Errorf("%s description = %q, want %q", want.Key, definition.Description, want.Description)
		}
		if definition.Swap != l1.SwapClass(want.Swap) {
			t.Errorf("%s swap = %q, want %q", want.Key, definition.Swap, want.Swap)
		}
		if definition.Sources != l1.SourceExplicitOverride {
			t.Errorf("%s sources = %v, want explicit override only",
				want.Key, definition.Sources)
		}
		if err := compareAdminDefault(definition.Value, want.Default, want.DefaultAbsent, want.Type); err != nil {
			t.Errorf("%s default: %v", want.Key, err)
		}
		compareAdminBounds(t, want.Key, definition, want.Min, want.Max)
		if !slices.Equal(definition.Allowed, want.Enum) {
			t.Errorf("%s allowed = %v, want %v", want.Key, definition.Allowed, want.Enum)
		}
	}
}

func compareAdminDefault(value l1.ConfigValue, raw json.RawMessage, absent bool, kind string) error {
	if absent {
		if !value.Null || value.Kind != l1.ConfigValueNumber {
			return errors.New("absent default must be a null number")
		}
		return nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	switch kind {
	case "number":
		return compareAdminNumber(value, decoder)
	case "boolean":
		return compareAdminBoolean(value, decoder)
	case "string":
		return compareAdminText(value, decoder)
	case "array":
		return compareAdminArray(value, decoder)
	default:
		return errors.New("unknown fixture type " + kind)
	}
}

func compareAdminNumber(value l1.ConfigValue, decoder *json.Decoder) error {
	var number json.Number
	if err := decoder.Decode(&number); err != nil {
		return err
	}
	parsed, err := number.Float64()
	if err != nil {
		return err
	}
	if value.Kind != l1.ConfigValueNumber || value.Null || value.Number != parsed {
		return errors.New("number default differs")
	}
	return nil
}

func compareAdminBoolean(value l1.ConfigValue, decoder *json.Decoder) error {
	var flag bool
	if err := decoder.Decode(&flag); err != nil {
		return err
	}
	if value.Kind != l1.ConfigValueBoolean || value.Boolean != flag {
		return errors.New("boolean default differs")
	}
	return nil
}

func compareAdminText(value l1.ConfigValue, decoder *json.Decoder) error {
	var text string
	if err := decoder.Decode(&text); err != nil {
		return err
	}
	if value.Kind != l1.ConfigValueText || value.Text != text {
		return errors.New("text default differs")
	}
	return nil
}

func compareAdminArray(value l1.ConfigValue, decoder *json.Decoder) error {
	var items []string
	if err := decoder.Decode(&items); err != nil {
		return err
	}
	if value.Kind != l1.ConfigValueArray || !slices.Equal(value.Items, items) {
		return errors.New("array default differs")
	}
	return nil
}

func compareAdminBounds(t *testing.T, key string, definition l1.ConfigDefinition, wantMin, wantMax *float64) {
	t.Helper()
	if wantMin == nil && wantMax == nil {
		if definition.HasBounds {
			t.Errorf("%s has bounds but the fixture records none", key)
		}
		return
	}
	if !definition.HasBounds {
		t.Errorf("%s has no bounds flag", key)
		return
	}
	minValue, maxValue := -math.MaxFloat64, math.MaxFloat64
	if wantMin != nil {
		minValue = *wantMin
	}
	if wantMax != nil {
		maxValue = *wantMax
	}
	if definition.Min != minValue || definition.Max != maxValue {
		t.Errorf("%s bounds = [%v, %v], want [%v, %v]", key, definition.Min, definition.Max, minValue, maxValue)
	}
}

func TestAdminConfigSettingsCount(t *testing.T) {
	fixture := loadAdminRegistryFixture(t)
	registry := l1.NewAdminConfigRegistry()
	found := 0
	for _, setting := range fixture.Output.Settings {
		if _, ok := registry.Definition(setting.Key); ok {
			found++
		}
	}
	if found != 294 || fixture.Output.Count != 294 {
		t.Fatalf("registered %d of %d settings, want 294", found, fixture.Output.Count)
	}
	var missing *l1.ConfigKeyNotFoundError
	if _, err := registry.Resolve("unregistered.key", l1.ConfigSources{}); !errors.As(err, &missing) {
		t.Fatalf("unregistered key error = %v, want ConfigKeyNotFoundError", err)
	}
	var duplicate *l1.DuplicateConfigKeyError
	if err := l1.RegisterAdminConfigSettings(registry); !errors.As(err, &duplicate) {
		t.Fatalf("duplicate registration error = %v, want DuplicateConfigKeyError", err)
	}
	guardrail, ok := registry.Definition("guardrail.screen_timeout_ms")
	if !ok || guardrail.Value.Number != 10_000 {
		t.Fatalf("guardrail definition = %+v, want default 10000", guardrail)
	}
}

func TestGoOnlyAdminSettingsRegistered(t *testing.T) {
	const key = "tools.max_file_bytes"
	if _, found := l1.NewAdminConfigRegistry().Definition(key); found {
		t.Fatalf("the generated registry has the Go-only key %s", key)
	}
	registry := l1.NewAdminConfigRegistryWithGoOnly()
	definition, found := registry.Definition(key)
	if !found {
		t.Fatalf("%s is not registered", key)
	}
	if definition.Swap != l1.SwapRestart || definition.Sources != l1.SourceExplicitOverride ||
		!definition.HasBounds || definition.Min != 1024 || definition.Max != 33554432 {
		t.Fatalf("definition = %+v", definition)
	}
	value, err := registry.Resolve(key, l1.ConfigSources{})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(value, l1.NumberValue(4194304)) {
		t.Fatalf("default = %+v, want 4194304", value)
	}
	for _, raw := range []string{"1023", "33554433", "2048.5"} {
		if _, err := registry.Resolve(key, l1.ConfigSources{
			Overrides: []l1.ConfigOverride{{Key: key, Value: &raw}},
		}); err == nil {
			t.Errorf("override %s was accepted", raw)
		}
	}
	for _, kept := range loadAdminRegistryFixture(t).Output.Settings {
		if _, ok := registry.Definition(kept.Key); !ok {
			t.Errorf("the wrapper lacks the kept key %s", kept.Key)
		}
	}
}

// TestReactAdminSettingsRefuseFractions keeps the bounds and the fraction rule of `config set` equal to the decoder
// of [react]. A stored value that the decoder refuses would stop each later start of the daemon.
func TestReactAdminSettingsRefuseFractions(t *testing.T) {
	registry := l1.NewAdminConfigRegistryWithGoOnly()
	for key, step := range map[string]float64{
		"react.max_tokens": 1, "react.tool_result_history_max_chars": 1, "react.temperature": 0.01,
	} {
		definition, found := registry.Definition(key)
		if !found || !definition.HasBounds {
			t.Fatalf("%s definition = %+v, want bounds", key, definition)
		}
		fraction := definition.Min + step/2
		for value, valid := range map[float64]bool{
			definition.Min: true, definition.Max: true, fraction: step < 1,
			definition.Min - step: false, definition.Max + step: false,
		} {
			raw := strconv.FormatFloat(value, 'f', -1, 64)
			_, err := registry.Resolve(key, l1.ConfigSources{Overrides: []l1.ConfigOverride{{Key: key, Value: &raw}}})
			if (err == nil) != valid {
				t.Errorf("override %s = %s error = %v, want valid %t", key, raw, err, valid)
			}
			document := "[system]\n[react]\n" + strings.TrimPrefix(key, "react.") + " = " + raw + "\n"
			if _, err = schemas.DecodeConfig([]byte(document), schemas.DefaultLimits()); (err == nil) != valid {
				t.Errorf("file value %s = %s error = %v, want valid %t", key, raw, err, valid)
			}
		}
	}
}
