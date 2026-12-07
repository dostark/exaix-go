//go:build linux

package credential_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/credential"
)

const (
	liveSecretServiceEnv = "EXA_LIVE_SECRET_SERVICE"
	secretServiceName    = "org.freedesktop.secrets"
)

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

	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		t.Fatalf("ConnectSessionBus: %v", err)
	}
	defer func() { _ = conn.Close() }()
	owners := watchSecretServiceOwner(t, conn)

	ctx, cancel := context.WithCancel(t.Context())
	cmd := exec.CommandContext(
		ctx, keyringBin, "--foreground", "--components=secrets", "--unlock", "--control-directory="+ctrlDir,
	)
	cmd.Stdin = strings.NewReader("synthetic-unlock-pass\n")
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatalf("start gnome-keyring-daemon: %v", err)
	}
	keyring := &keyringExit{done: make(chan struct{})}
	go func() {
		keyring.err = cmd.Wait()
		close(keyring.done)
	}()
	stop := func() {
		cancel()
		<-keyring.done
	}
	if err := awaitSecretServiceOwner(t.Context(), conn, owners, keyring); err != nil {
		stop()
		t.Fatalf("gnome-keyring-daemon did not own the Secret Service name: %v", err)
	}
	return stop
}

// watchSecretServiceOwner subscribes to owner changes of the Secret Service name before the keyring starts.
func watchSecretServiceOwner(t *testing.T, conn *dbus.Conn) <-chan *dbus.Signal {
	t.Helper()
	if err := conn.AddMatchSignal(
		dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged"),
		dbus.WithMatchArg(0, secretServiceName),
	); err != nil {
		t.Fatalf("AddMatchSignal: %v", err)
	}
	owners := make(chan *dbus.Signal, 1)
	conn.Signal(owners)
	return owners
}

// keyringExit records the exit of the disposable keyring. Done closes after err is set.
type keyringExit struct {
	done chan struct{}
	err  error
}

// awaitSecretServiceOwner waits until the Secret Service name has an owner or the keyring exits.
// NameHasOwner does not activate the service, so no second keyring starts on the bus.
func awaitSecretServiceOwner(
	ctx context.Context, conn *dbus.Conn, owners <-chan *dbus.Signal, keyring *keyringExit,
) error {
	var hasOwner bool
	err := conn.BusObject().CallWithContext(ctx, "org.freedesktop.DBus.NameHasOwner", 0, secretServiceName).
		Store(&hasOwner)
	if err != nil || hasOwner {
		return err
	}
	for {
		select {
		case signal := <-owners:
			if len(signal.Body) == 3 && signal.Body[0] == secretServiceName && signal.Body[2] != "" {
				return nil
			}
		case <-keyring.done:
			return fmt.Errorf("keyring exited: %w", keyring.err)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func storeSecretToolItem(t *testing.T, secretToolBin, username, secret string) {
	t.Helper()
	cmd := exec.CommandContext(
		t.Context(), secretToolBin, "store", "--label=exaix-live-fixture",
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

	svc := conn.Object(secretServiceName, "/org/freedesktop/secrets")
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
