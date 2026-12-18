package main

import (
	"log/slog"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func TestOpenReloadablePlanningConfigReadsOverrides(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[planning]\ntools_enabled = false\n")
	logger := slog.New(slog.DiscardHandler)
	plain, err := loadDaemonStartupConfigAtPath(t.Context(), configPath, l1.ConfigSourceDefaultFile, "trace", logger)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Config.Planning.ToolsEnabled {
		t.Fatal("plain startup enabled planning tools")
	}
	writeConfigOverride(t, root, "planning.tools_enabled", "true")
	withOverrides, err := loadDaemonStartupConfigWithOverrides(
		t.Context(), configPath, l1.ConfigSourceDefaultFile, "trace", root, logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	if !withOverrides.Config.Planning.ToolsEnabled {
		t.Fatal("startup override not applied")
	}
	source := openReloadablePlanningConfig(plain, configPath, root, nil, logger)
	if err = source.Reload(t.Context()); err != nil {
		t.Fatal(err)
	}
	current := source.Current()
	if !current.Config.Planning.ToolsEnabled {
		t.Fatal("reload override not applied")
	}
	if current.Generation == plain.Generation {
		t.Fatal("reload generation did not include the override")
	}
}
