//layercheck:host-test reads the frozen admin conformance fixture from the repository testdata

package l1_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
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
	matches, err := filepath.Glob("../../../testdata/conformance/admin/generations/*/cases/registry-settings.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(matches) != 1 {
		t.Fatalf("registry fixture matches = %v, want one", matches)
	}
	// #nosec G304 -- The test reads the frozen fixture from its fixed repository path.
	data, err := os.ReadFile(matches[0])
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
		if definition.Sources != l1.SourceExplicitOverride || definition.EnvKey != "" {
			t.Errorf("%s sources = %v env = %q, want explicit override only",
				want.Key, definition.Sources, definition.EnvKey)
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
	guardrail, ok := registry.Definition(l1.GuardrailScreenTimeoutKey)
	if !ok || guardrail.Value.Number != l1.GuardrailScreenTimeoutDefault {
		t.Fatalf("guardrail definition = %+v, want default %d", guardrail, l1.GuardrailScreenTimeoutDefault)
	}
}

func TestAdminRegistryTierMatchesSwapAndEdition(t *testing.T) {
	fixture := loadAdminRegistryFixture(t)
	registry := l1.NewAdminConfigRegistry()
	for _, want := range fixture.Output.Settings {
		definition, found := registry.Definition(want.Key)
		if !found {
			t.Errorf("setting %s is not registered", want.Key)
			continue
		}
		if !slices.Equal(definition.Edition, want.Edition) {
			t.Errorf("%s edition = %v, want %v", want.Key, definition.Edition, want.Edition)
		}
		wantTier := want.Tier
		if wantTier == "" {
			wantTier = derivedAdminTier(want.Swap, want.Edition)
		}
		if got := string(registry.ResolveTier(want.Key)); got != wantTier {
			t.Errorf("%s tier = %q, want %q", want.Key, got, wantTier)
		}
	}
}

func derivedAdminTier(swap string, edition []string) string {
	if swap == string(l1.SwapRestart) || slices.Contains(edition, "team") {
		return string(l1.ConfigTierDangerous)
	}
	return string(l1.ConfigTierLeaf)
}

func TestResolveTierUsesExplicitTierAndEdition(t *testing.T) {
	registry := l1.NewConfigRegistry()
	definitions := []l1.ConfigDefinition{
		{
			Key: "test.explicit", Description: "Explicit tier wins", Value: l1.BoolValue(false),
			Swap: l1.SwapRestart, Tier: l1.ConfigTierSafe,
		},
		{
			Key: "test.team", Description: "Team edition is dangerous", Value: l1.BoolValue(false),
			Swap: l1.SwapHot, Edition: []string{"team"},
		},
		{
			Key: "test.restart", Description: "Restart is dangerous", Value: l1.BoolValue(false),
			Swap: l1.SwapRestart,
		},
		{
			Key: "test.hot", Description: "Hot is leaf", Value: l1.BoolValue(false),
			Swap: l1.SwapHot,
		},
	}
	for _, definition := range definitions {
		if err := registry.Register(definition); err != nil {
			t.Fatal(err)
		}
	}
	want := map[string]l1.ConfigTier{
		"test.explicit": l1.ConfigTierSafe,
		"test.team":     l1.ConfigTierDangerous,
		"test.restart":  l1.ConfigTierDangerous,
		"test.hot":      l1.ConfigTierLeaf,
		"test.unknown":  l1.ConfigTierLeaf,
	}
	for key, tier := range want {
		if got := registry.ResolveTier(key); got != tier {
			t.Errorf("%s tier = %q, want %q", key, got, tier)
		}
	}
}
