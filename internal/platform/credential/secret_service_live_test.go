//go:build linux

package credential_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const liveSecretServiceEnv = "EXA_LIVE_SECRET_SERVICE"

func TestLiveSecretServiceReadsSecretToolItem(t *testing.T) {
	if os.Getenv(liveSecretServiceEnv) != "1" {
		t.Skip("set EXA_LIVE_SECRET_SERVICE=1 under dbus-run-session to run live Secret Service test")
	}
	keyringBin, err := exec.LookPath("gnome-keyring-daemon")
	if err != nil {
		t.Fatalf("gnome-keyring-daemon required for live Secret Service receipt: %v", err)
	}
	secretToolBin, err := exec.LookPath("secret-tool")
	if err != nil {
		t.Fatalf("secret-tool required for live Secret Service receipt: %v", err)
	}
	if os.Getenv(credential.EnvDBusSessionBusAddress) == "" {
		t.Fatal("DBUS_SESSION_BUS_ADDRESS must be set by dbus-run-session")
	}

	stopKeyring := startDisposableGnomeKeyring(t, keyringBin)
	defer stopKeyring()

	const syntheticKey = "sk-live-secret-service-synthetic-4455"
	storeSecretToolItem(t, secretToolBin, credential.EnvOpenAIAPIKey, syntheticKey)

	euid := os.Geteuid()
	if euid < 0 {
		t.Fatalf("invalid euid %d", euid)
	}
	boot := platform.SnapshotBootEnvironment(credential.EnvDBusSessionBusAddress)
	src := credential.NewKeychainSource(boot, uint32(euid))

	res, err := src.Lookup(t.Context(), credential.EnvOpenAIAPIKey)
	if err != nil || res.Source != credential.SourceKeychain {
		t.Fatalf("unlocked Lookup = %+v, %v", res, err)
	}
	var got string
	if withErr := res.Secret.WithBytes(func(b []byte) error {
		got = string(b)
		return nil
	}); withErr != nil || got != syntheticKey {
		t.Fatalf("readback secret = %q, err = %v", got, withErr)
	}

	lockDefaultCollection(t)
	lockedRes, err := src.Lookup(t.Context(), credential.EnvOpenAIAPIKey)
	if !errors.Is(err, credential.ErrUnavailable) || lockedRes.Source != credential.SourceKeychain {
		t.Fatalf("locked Lookup = %+v, %v, want ErrUnavailable", lockedRes, err)
	}
}

func startDisposableGnomeKeyring(t *testing.T, keyringBin string) func() {
	t.Helper()
	base := t.TempDir()
	dataDir := filepath.Join(base, "data")
	runDir := filepath.Join(base, "run")
	ctrlDir := filepath.Join(base, "ctrl")
	for _, dir := range []string{dataDir, runDir, ctrlDir} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("XDG_DATA_HOME", dataDir)
	t.Setenv("XDG_RUNTIME_DIR", runDir)

	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(
		ctx, keyringBin, "--foreground", "--components=secrets", "--unlock", "--control-directory="+ctrlDir,
	)
	cmd.Stdin = strings.NewReader("synthetic-unlock-pass\n")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start gnome-keyring-daemon: %v", err)
	}
	waitForSecretServiceBusName(t)
	return func() {
		cancel()
		_ = cmd.Wait()
	}
}

func waitForSecretServiceBusName(t *testing.T) {
	t.Helper()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatalf("ConnectSessionBus: %v", err)
	}
	defer func() { _ = conn.Close() }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var hasOwner bool
		call := conn.BusObject().CallWithContext(
			t.Context(), "org.freedesktop.DBus.NameHasOwner", 0, "org.freedesktop.secrets",
		)
		if call.Store(&hasOwner) == nil && hasOwner {
			return
		}
		timer := time.NewTimer(50 * time.Millisecond)
		<-timer.C
	}
	t.Fatal("org.freedesktop.secrets did not appear on session bus")
}

func storeSecretToolItem(t *testing.T, secretToolBin, username, secret string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(
		ctx, secretToolBin, "store", "--label=exaix-live-fixture",
		"service", credential.KeychainServiceName, "username", username,
	)
	cmd.Stdin = strings.NewReader(secret)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("secret-tool store: %v (%s)", err, string(out))
	}
}

func lockDefaultCollection(t *testing.T) {
	t.Helper()
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatalf("ConnectSessionBus: %v", err)
	}
	defer func() { _ = conn.Close() }()

	svc := conn.Object("org.freedesktop.secrets", "/org/freedesktop/secrets")
	var collection dbus.ObjectPath
	if err := svc.CallWithContext(
		t.Context(), "org.freedesktop.Secret.Service.ReadAlias", 0, "default",
	).Store(&collection); err != nil {
		t.Fatalf("ReadAlias(default): %v", err)
	}
	var locked []dbus.ObjectPath
	var prompt dbus.ObjectPath
	if err := svc.CallWithContext(
		t.Context(), "org.freedesktop.Secret.Service.Lock", 0, []dbus.ObjectPath{collection},
	).Store(&locked, &prompt); err != nil {
		t.Fatalf("Service.Lock: %v", err)
	}
}
