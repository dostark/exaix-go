package l1_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestLoadStartupConfigWithOverrides(t *testing.T) {
	registry := l1.NewAdminConfigRegistry()
	const document = "[system]\nroot = \".\"\n[planning]\ntools_enabled = false\nmax_tool_rounds = 2\n"
	reader := fakeReader{name: "exa.config.toml", data: []byte(document)}
	plain, err := l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Config.Planning.ToolsEnabled {
		t.Fatal("plain config enabled planning tools")
	}
	digest := sha256.Sum256([]byte(document))
	if plain.Generation != hex.EncodeToString(digest[:]) {
		t.Fatalf("zero-override generation = %q, want SHA-256(TOML)", plain.Generation)
	}
	enabled := "true"
	merged, err := l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{{Key: "planning.tools_enabled", Value: &enabled}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if !merged.Config.Planning.ToolsEnabled {
		t.Fatal("override did not apply")
	}
	if merged.Generation == plain.Generation {
		t.Fatal("generation did not include the override")
	}
	repeated, err := l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{{Key: "planning.tools_enabled", Value: &enabled}},
	)
	if err != nil || repeated.Generation != merged.Generation {
		t.Fatalf("repeated generation = %q, %v, want %q", repeated.Generation, err, merged.Generation)
	}
	unknown := "value"
	skipped, err := l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{{Key: "unregistered.key", Value: &unknown}},
	)
	if err != nil {
		t.Fatal(err)
	}
	if skipped.Generation != plain.Generation {
		t.Fatal("unknown override changed the generation")
	}
	low := "5"
	_, err = l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{{Key: "guardrail.screen_timeout_ms", Value: &low}},
	)
	var invalid *l1.ConfigValueError
	if !errors.As(err, &invalid) || invalid.Category != l1.ConfigValueOutOfRange {
		t.Fatalf("out-of-range error = %v, want out_of_range", err)
	}
	fraction := "1.5"
	_, err = l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{{Key: "guardrail.screen_timeout_ms", Value: &fraction}},
	)
	if !errors.As(err, &invalid) || invalid.Category != l1.ConfigValueNotANumber {
		t.Fatalf("fraction error = %v, want not_a_number", err)
	}
}

func TestLoadStartupConfigWithOverridesAppliesConcretePatternKey(t *testing.T) {
	registry := l1.NewAdminConfigRegistry()
	const document = "[system]\nroot = \".\"\n[paths]\nruntime = \".exa\"\n" +
		"[models.default]\nprovider = \"mock\"\nmodel = \"old-model\"\n"
	reader := fakeReader{name: "exa.config.toml", data: []byte(document)}
	runtime := "alt-runtime"
	model := "new-model"
	loaded, err := l1.LoadStartupConfigWithOverrides(
		t.Context(), reader, "exa.config.toml", l1.ConfigSourceDefaultFile, "trace", nil, registry,
		[]l1.ConfigOverride{
			{Key: "paths.runtime", Value: &runtime},
			{Key: "models.default.model", Value: &model},
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Config.Paths.Runtime != runtime {
		t.Fatalf("paths.runtime = %q, want %q", loaded.Config.Paths.Runtime, runtime)
	}
	if loaded.Config.Models["default"].Model != model {
		t.Fatalf("models.default.model = %q, want %q", loaded.Config.Models["default"].Model, model)
	}
	if loaded.Generation == "" {
		t.Fatal("generation is empty")
	}
}
