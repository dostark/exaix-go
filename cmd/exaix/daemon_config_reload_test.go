package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform/configstore"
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

func TestDaemonRefusesUnsafeConfigDBPath(t *testing.T) {
	logger := slog.New(slog.DiscardHandler)
	for _, tc := range unsafeConfigDBCases() {
		t.Run(tc.name, func(t *testing.T) {
			assertUnsafeConfigDBPath(t, logger, tc.setup, tc.want)
		})
	}
}

type unsafeConfigDBCase struct {
	name  string
	setup func(*testing.T, string)
	want  configstore.ErrorKind
}

func unsafeConfigDBCases() []unsafeConfigDBCase {
	return []unsafeConfigDBCase{
		{name: "symlink", setup: createConfigDBSymlink, want: configstore.Symlink},
		{name: "non-regular", setup: createConfigDBDirectory, want: configstore.NotRegular},
	}
}

func createConfigDBSymlink(t *testing.T, root string) {
	t.Helper()
	dir := ensureConfigRuntimeDir(t, root)
	if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(dir, "config.db")); err != nil {
		t.Fatal(err)
	}
}

func createConfigDBDirectory(t *testing.T, root string) {
	t.Helper()
	dir := ensureConfigRuntimeDir(t, root)
	if err := os.Mkdir(filepath.Join(dir, "config.db"), 0o700); err != nil {
		t.Fatal(err)
	}
}

func ensureConfigRuntimeDir(t *testing.T, root string) string {
	t.Helper()
	dir := filepath.Join(root, ".exa")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir
}

func assertUnsafeConfigDBPath(
	t *testing.T, logger *slog.Logger, setup func(*testing.T, string), want configstore.ErrorKind,
) {
	t.Helper()
	root := t.TempDir()
	configPath := filepath.Join(root, "exa.toml")
	writeConfigText(t, configPath, "[system]\nroot = \".\"\n[planning]\ntools_enabled = false\n")
	plain, err := loadDaemonStartupConfigAtPath(
		t.Context(), configPath, l1.ConfigSourceDefaultFile, "trace", logger,
	)
	if err != nil {
		t.Fatal(err)
	}
	setup(t, root)
	_, loadErr := loadDaemonStartupConfigWithOverrides(
		t.Context(), configPath, l1.ConfigSourceDefaultFile, "trace", root, logger,
	)
	if configstore.KindOf(loadErr) != want {
		t.Fatalf("load error = %v, kind = %s, want %s", loadErr, configstore.KindOf(loadErr), want)
	}
	source := openReloadablePlanningConfig(plain, configPath, root, nil, logger)
	reloadErr := source.Reload(t.Context())
	if configstore.KindOf(reloadErr) != want {
		t.Fatalf("reload error = %v, kind = %s, want %s", reloadErr, configstore.KindOf(reloadErr), want)
	}
}
