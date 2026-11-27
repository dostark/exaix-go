//layercheck:host-test writes real configuration files in temporary directories through a scoped writer

package l1_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	defaultConfigText  = "[system]\nroot = \".\"\nversion = \"1.0.0\"\nlog_level = \"info\""
	configFileName     = "exa.config.toml"
	existingConfigText = `[system]
root = "."
log_level = "warn"

[paths]
plans = "CustomPlans"
`
	writtenConfigText = existingConfigText + `
[[portals]]
alias = "live-portal"
target_path = "Portals/live"
created = "2026-11-26T00:00:00.000Z"
default_branch = "main"
`
)

func testCreatedTime() time.Time { return time.Date(2026, time.November, 26, 0, 0, 0, 0, time.UTC) }

func openScopedConfigStore(t *testing.T, dir string) *platform.ConfigFileWriter {
	t.Helper()
	roots := platform.NewScopedRoots()
	t.Cleanup(func() { _ = roots.Close() })
	grant := platform.RootGrant{
		Tenant: "tenant-a", Resource: "config", RootID: "config-root",
		Operations: []platform.Operation{platform.OperationRead, platform.OperationWrite},
		Generation: 1, Profile: platform.QualifiedProfile("private-fixture"),
	}
	if err := roots.Activate(grant, dir); err != nil {
		t.Fatal(err)
	}
	request := platform.AccessRequest{Tenant: "tenant-a", Resource: "config", Generation: 1}
	writer, err := roots.Writer(request, configFileName)
	if err != nil {
		t.Fatal(err)
	}
	return platform.NewConfigFileWriter(writer)
}

func readConfigText(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, configFileName))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestConfigFileWritesMatchReference(t *testing.T) {
	t.Run("bootstrap is idempotent", checkBootstrapWrite)
	t.Run("portal update preserves unrelated fields", checkPortalUpdate)
}

func checkBootstrapWrite(t *testing.T) {
	dir := t.TempDir()
	store := openScopedConfigStore(t, dir)
	if err := l1.EnsureConfigFile(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if got := readConfigText(t, dir); got != defaultConfigText {
		t.Errorf("got %q, want the pinned bootstrap bytes", got)
	}
	info, err := os.Stat(filepath.Join(dir, configFileName))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("mode %o, want 0600", info.Mode().Perm())
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("got %d entries, want one file", len(entries))
	}
	if err := l1.EnsureConfigFile(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if got := readConfigText(t, dir); got != defaultConfigText {
		t.Errorf("the second call changed the file to %q", got)
	}
}

func checkPortalUpdate(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, configFileName), []byte(existingConfigText), 0o600); err != nil {
		t.Fatal(err)
	}
	store := openScopedConfigStore(t, dir)
	entry := l1.PortalConfigEntry{Alias: "live-portal", TargetPath: "Portals/live", DefaultBranch: "main"}
	if err := l1.UpdatePortalConfig(t.Context(), store, entry, testCreatedTime()); err != nil {
		t.Fatal(err)
	}
	if got := readConfigText(t, dir); got != writtenConfigText {
		t.Errorf("got %q, want the pinned append bytes", got)
	}
	config, err := schemas.DecodeConfig([]byte(writtenConfigText), schemas.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if config.Paths.Plans != "CustomPlans" {
		t.Errorf("plans %q, want the preserved value", config.Paths.Plans)
	}
	if len(config.Portals) != 1 {
		t.Fatalf("got %d portals, want one", len(config.Portals))
	}
	portal := config.Portals[0]
	if portal.Alias != "live-portal" || portal.TargetPath != "Portals/live" || portal.DefaultBranch != "main" {
		t.Errorf("got %+v, want the appended portal", portal)
	}
	if portal.Created.Value != "2026-11-26T00:00:00.000Z" {
		t.Errorf("created %q, want the supplied UTC time", portal.Created.Value)
	}
}

type fakeConfigStore struct {
	data       []byte
	readErr    error
	replaceErr error
	replaced   [][]byte
}

func (f *fakeConfigStore) ReadConfigFile(context.Context) ([]byte, error) {
	if f.data != nil {
		return f.data, nil
	}
	if f.readErr != nil {
		return nil, f.readErr
	}
	return nil, nil
}

func (f *fakeConfigStore) ReplaceConfigFile(_ context.Context, content []byte) error {
	if f.replaceErr != nil {
		return f.replaceErr
	}
	f.data = append([]byte(nil), content...)
	f.replaced = append(f.replaced, append([]byte(nil), content...))
	return nil
}

func TestConfigFileWriteFailurePreservesOriginal(t *testing.T) {
	t.Run("update replace fault", checkUpdateReplaceFault)
	t.Run("invalid existing document", checkInvalidExisting)
	t.Run("hostile portal fields", checkHostilePortalFields)
	t.Run("ensure fault", checkEnsureFault)
	t.Run("ensure missing writes once", checkEnsureMissingWritesOnce)
	t.Run("ensure rejects an invalid existing document", checkEnsureInvalidExisting)
}

func checkUpdateReplaceFault(t *testing.T) {
	fault := errors.New("injected fault")
	store := &fakeConfigStore{data: []byte(existingConfigText), replaceErr: fault}
	entry := l1.PortalConfigEntry{Alias: "live-portal", TargetPath: "Portals/live"}
	if err := l1.UpdatePortalConfig(t.Context(), store, entry, testCreatedTime()); !errors.Is(err, fault) {
		t.Fatalf("got %v, want the injected fault", err)
	}
	if string(store.data) != existingConfigText || len(store.replaced) != 0 {
		t.Error("a failed replace changed the file")
	}
}

func checkInvalidExisting(t *testing.T) {
	store := &fakeConfigStore{data: []byte("[system\nroot =")}
	entry := l1.PortalConfigEntry{Alias: "live-portal", TargetPath: "Portals/live"}
	if err := l1.UpdatePortalConfig(t.Context(), store, entry, testCreatedTime()); err == nil {
		t.Fatal("an invalid document was accepted")
	}
	if string(store.data) != "[system\nroot =" || len(store.replaced) != 0 {
		t.Error("the invalid document changed")
	}
}

func checkHostilePortalFields(t *testing.T) {
	hostile := map[string]l1.PortalConfigEntry{
		"alias quote":      {Alias: "a\"\n[[portals]]", TargetPath: "Portals/x"},
		"alias newline":    {Alias: "a\nb", TargetPath: "Portals/x"},
		"target backslash": {Alias: "ok", TargetPath: `Portals\x`},
		"branch quote":     {Alias: "ok", TargetPath: "Portals/x", DefaultBranch: "m\"ain"},
	}
	for name, candidate := range hostile {
		t.Run(name, func(t *testing.T) {
			store := &fakeConfigStore{data: []byte(existingConfigText)}
			err := l1.UpdatePortalConfig(t.Context(), store, candidate, testCreatedTime())
			if _, ok := errors.AsType[*l1.PortalConfigError](err); !ok {
				t.Fatalf("got %v, want a portal config error", err)
			}
			if string(store.data) != existingConfigText || len(store.replaced) != 0 {
				t.Error("a rejected entry changed the file")
			}
		})
	}
}

func checkEnsureFault(t *testing.T) {
	fault := errors.New("injected fault")
	store := &fakeConfigStore{readErr: fault}
	if err := l1.EnsureConfigFile(t.Context(), store); !errors.Is(err, fault) {
		t.Fatalf("got %v, want the injected fault", err)
	}
	if len(store.replaced) != 0 {
		t.Error("a failed read wrote a file")
	}
}

func checkEnsureMissingWritesOnce(t *testing.T) {
	store := &fakeConfigStore{readErr: &platform.FileReadError{Kind: platform.FileReadMissing}}
	if err := l1.EnsureConfigFile(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if err := l1.EnsureConfigFile(t.Context(), store); err != nil {
		t.Fatal(err)
	}
	if len(store.replaced) != 1 || string(store.data) != defaultConfigText {
		t.Errorf("got %d writes and %q, want one bootstrap write", len(store.replaced), store.data)
	}
}

func checkEnsureInvalidExisting(t *testing.T) {
	store := &fakeConfigStore{data: []byte("[system\nroot =")}
	if err := l1.EnsureConfigFile(t.Context(), store); err == nil {
		t.Fatal("an invalid document was accepted")
	}
	if len(store.replaced) != 0 {
		t.Error("an invalid document was replaced")
	}
}

func TestConfigWriteRejectsNilStore(t *testing.T) {
	if err := l1.EnsureConfigFile(t.Context(), nil); err == nil {
		t.Error("EnsureConfigFile(nil) succeeded; want error")
	}
	entry := l1.PortalConfigEntry{Alias: "app", TargetPath: "Portals/app"}
	if err := l1.UpdatePortalConfig(t.Context(), nil, entry, testCreatedTime()); err == nil {
		t.Error("UpdatePortalConfig(nil) succeeded; want error")
	}
}
