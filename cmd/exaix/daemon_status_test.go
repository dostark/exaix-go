//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/daemonhost"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
)

const wantControlUnavailable = 5

// shortTempDir makes a directory with a short path and removes it after the test. A failed removal fails the test.
func shortTempDir(t *testing.T) string {
	t.Helper()
	// Short path so <dir>/.exa/daemon.sock stays under the 107-byte Linux sun_path limit.
	//nolint:usetesting // t.TempDir embeds the full test name, which can exceed the 107-byte Unix socket limit.
	dir, err := os.MkdirTemp("", "exd-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeKeptAttempt(t, dir) })
	return dir
}

func shortTempDirSocket(t *testing.T) string {
	t.Helper()
	dir := shortTempDir(t)
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	return dir
}

type statusJSONOutput struct {
	Status           string                      `json:"status"`
	PID              *int                        `json:"pid"`
	Uptime           *int64                      `json:"uptime"`
	InstanceID       *string                     `json:"instance_id"`
	ConfigGeneration *string                     `json:"config_generation"`
	Profile          *string                     `json:"profile"`
	Capabilities     *daemon.ProfileCapabilities `json:"capabilities"`
	Provider         *string                     `json:"provider"`
	ProviderSource   *string                     `json:"provider_source"`
}

func decodeStatusJSON(t *testing.T, raw string) statusJSONOutput {
	t.Helper()
	var out statusJSONOutput
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&out); err != nil {
		t.Fatalf("decode status JSON %q: %v", raw, err)
	}
	return out
}

func assertLiveCapabilities(t *testing.T, parsed statusJSONOutput) {
	t.Helper()
	if parsed.PID == nil || *parsed.PID <= 0 || parsed.InstanceID == nil || *parsed.InstanceID == "" {
		t.Fatalf("missing pid/instance_id in %+v", parsed)
	}
	if parsed.Profile == nil || *parsed.Profile != daemon.ProfileSoloLocalLinux || parsed.Capabilities == nil {
		t.Fatalf("missing profile/capabilities in %+v", parsed)
	}
	want := daemon.SoloLinuxCapabilities()
	want.PortalBroker = daemon.ControlEnabled
	want.WorkerIsolation = hostWorkerIsolation(t)
	if *parsed.Capabilities != want {
		t.Fatalf("capabilities=%+v, want %+v", *parsed.Capabilities, want)
	}
}

// hostWorkerIsolation is the worker_isolation value that a static release daemon reports on this host.
// The daemon inherits the test environment, so the same seam builder and attestation give the same answer.
// Only a profile that admits worker runs reports enabled.
func hostWorkerIsolation(t *testing.T) string {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	seams := openDaemonAttemptSeams(t.TempDir(), "", l1.StartupConfig{}, logger)
	if seams == nil {
		return daemon.ControlUnavailable
	}
	ctx, cancel := context.WithTimeout(t.Context(), daemon.AttemptAttestBudget)
	defer cancel()
	profile, err := seams.Runtime.Attest(ctx)
	if err != nil || attempt.AdmitWorker(profile) != nil {
		return daemon.ControlUnavailable
	}
	return daemon.ControlEnabled
}

func listenUnixContext(t *testing.T, sockPath string) net.Listener {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func dialUnixContext(t *testing.T, sockPath string) net.Conn {
	t.Helper()
	dialer := net.Dialer{Timeout: 2 * time.Second}
	conn, err := dialer.DialContext(t.Context(), "unix", sockPath)
	if err != nil {
		t.Fatalf("dial %s: %v", sockPath, err)
	}
	return conn
}

func assertStoppedStatus(t *testing.T, binary, cfgPath string) {
	t.Helper()
	stoppedText := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if stoppedText.code != wantOK || !strings.Contains(stoppedText.stdout, "Status: Stopped ✗") {
		t.Fatalf("stopped text status: code=%d stdout=%q stderr=%q",
			stoppedText.code, stoppedText.stdout, stoppedText.stderr)
	}
	stoppedJSON := runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json")
	if stoppedJSON.code != wantOK {
		t.Fatalf("stopped json status: code=%d stderr=%q", stoppedJSON.code, stoppedJSON.stderr)
	}
	parsed := decodeStatusJSON(t, stoppedJSON.stdout)
	if parsed.Status != "stopped" || parsed.PID != nil || parsed.Capabilities != nil {
		t.Fatalf("unexpected stopped json: %+v", parsed)
	}
}

func TestDaemonStatusReportsState(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")

	assertStoppedStatus(t, binary, cfgPath)
	if _, err := os.Stat(filepath.Join(root, ".exa")); !os.IsNotExist(err) {
		t.Fatalf("status created .exa on clean workspace: err=%v", err)
	}

	proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonStarting(t, scanner)

	liveText := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if liveText.code != wantOK || !strings.Contains(liveText.stdout, "Profile: solo-local-linux") {
		t.Fatalf("live text status: code=%d stdout=%q stderr=%q", liveText.code, liveText.stdout, liveText.stderr)
	}
	liveJSON := runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json")
	if liveJSON.code != wantOK {
		t.Fatalf("live json status: code=%d stderr=%q", liveJSON.code, liveJSON.stderr)
	}
	parsedLive := decodeStatusJSON(t, liveJSON.stdout)
	if parsedLive.Status != "starting" && parsedLive.Status != "running" {
		t.Fatalf("live status=%q, want starting or running", parsedLive.Status)
	}
	assertLiveCapabilities(t, parsedLive)
	stopDaemonProcess(t, proc, scanner)

	ln := listenUnixContext(t, filepath.Join(root, ".exa", "daemon.sock"))
	if unixLn, ok := ln.(*net.UnixListener); ok {
		unixLn.SetUnlinkOnClose(false)
	}
	_ = ln.Close()
	assertStoppedStatus(t, binary, cfgPath)
}

type syncLogBuffer struct {
	mu       sync.Mutex
	buf      bytes.Buffer
	started  chan struct{}
	signaled bool
}

func (b *syncLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	n, err := b.buf.Write(p)
	if !b.signaled && strings.Contains(b.buf.String(), `"msg":"daemon.state"`) {
		b.signaled = true
		close(b.started)
	}
	return n, err
}

func (b *syncLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func assertRefusedJournalRow(t *testing.T, journalPath string) {
	t.Helper()
	rows := readDaemonActivityRows(t, journalPath)
	for _, row := range rows {
		if row.ActionType != "daemon.control.refused" {
			continue
		}
		if !strings.Contains(row.Payload, `"reason":"unauthorized"`) ||
			!strings.Contains(row.Payload, `"outcome":"denied"`) ||
			!strings.Contains(row.Payload, `"op":"connect"`) {
			t.Fatalf("unexpected refused payload: %s", row.Payload)
		}
		return
	}
	t.Fatalf("missing daemon.control.refused journal row in %+v", rows)
}

func TestDaemonControlRequiresLocalIdentity(t *testing.T) {
	t.Parallel()
	root := shortTempDir(t)
	rtDir, err := daemonhost.OpenRuntimeDir(root, ".exa")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rtDir.Close() }()

	store, err := journalstore.Open(rtDir.JournalPath(), journalstore.Options{Create: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()

	euid, ok := daemonhost.EffectiveUID()
	if !ok {
		t.Fatal("cannot read effective UID")
	}
	endpoint, err := rtDir.Listen(euid + 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = endpoint.Close() }()

	logBuf := &syncLogBuffer{started: make(chan struct{})}
	logger := slog.New(slog.NewJSONHandler(logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, runErr := daemon.Run(ctx, daemon.Startup{
			InstanceID:       "11111111-1111-4111-8111-111111111111",
			ConfigGeneration: "gen-1",
			ConfigSource:     l1.ConfigSourceExplicitFile,
			Journal:          store,
			Control:          endpoint,
			Logger:           logger,
			Clock:            time.Now,
			NewID:            newUUIDv4,
			PID:              os.Getpid(),
		})
		done <- runErr
	}()
	<-logBuf.started

	client, err := rtDir.Dial(t.Context())
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = client.Close() }()
	resp, err := client.Status(t.Context())
	if err != nil {
		t.Fatalf("Status RPC transport error: %v", err)
	}
	if resp.OK || resp.Reason != daemon.ControlReasonUnauthorized || resp.Status != nil {
		t.Fatalf("got resp=%+v, want ok=false reason=unauthorized status=nil", resp)
	}

	cancel()
	if err := <-done; err != nil {
		t.Fatalf("daemon.Run: %v", err)
	}
	if !hasDaemonRecord(parseDaemonLogLines(logBuf.String()), "daemon.control.refused", false) {
		t.Fatalf("missing daemon.control.refused slog record in %q", logBuf.String())
	}
	assertRefusedJournalRow(t, rtDir.JournalPath())
}

// assertSilentClientsEvicted reads each silent connection until the server ends it through the read deadline.
func assertSilentClientsEvicted(t *testing.T, conns []net.Conn) {
	t.Helper()
	for index, conn := range conns {
		reply, err := io.ReadAll(conn)
		_ = conn.Close()
		if err != nil || !strings.Contains(string(reply), `"reason":"bad_request"`) {
			t.Fatalf("silent connection %d: reply=%q err=%v, want bad_request and end of file", index, reply, err)
		}
	}
}

func TestDaemonControlBoundsInput(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")

	proc, scanner := startDaemonProcess(t, binary, "--config", cfgPath)
	waitForDaemonStarting(t, scanner)
	sockPath := filepath.Join(root, ".exa", "daemon.sock")

	conns := make([]net.Conn, 0, 8)
	for range 8 {
		conns = append(conns, dialUnixContext(t, sockPath))
	}
	ninth := dialUnixContext(t, sockPath)
	buf := make([]byte, 256)
	_ = ninth.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, _ := ninth.Read(buf)
	_ = ninth.Close()
	if !strings.Contains(string(buf[:n]), `"reason":"busy"`) {
		t.Fatalf("9th connection: got %q, want busy", string(buf[:n]))
	}
	assertSilentClientsEvicted(t, conns)

	badPayloads := []string{
		strings.Repeat("a", 2048) + "\n",
		`{"v":1,"op":"status","extra":true}` + "\n",
		`{"v":99,"op":"status"}` + "\n",
		`{"v":1,"op":"status"}`,
	}
	for _, payload := range badPayloads {
		conn := dialUnixContext(t, sockPath)
		_, _ = conn.Write([]byte(payload))
		if uConn, ok := conn.(*net.UnixConn); ok {
			_ = uConn.CloseWrite()
		}
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		reply, _ := io.ReadAll(conn)
		_ = conn.Close()
		if !strings.Contains(string(reply), `"ok":false`) {
			t.Fatalf("bad payload %q: got %q, want ok:false", payload[:min(len(payload), 32)], string(reply))
		}
	}

	after := runExactl(t, binary, "daemon", "status", "--config", cfgPath, "-o", "json")
	if after.code != wantOK {
		t.Fatalf("status after hostile inputs: code=%d stderr=%q", after.code, after.stderr)
	}
	stopDaemonProcess(t, proc, scanner)
}

func TestDaemonStatusUnavailable(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := shortTempDir(t)
	cfgPath := writeDaemonConfig(t, root, "[system]\nroot = \".\"\n")
	if err := os.Mkdir(filepath.Join(root, ".exa"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln := listenUnixContext(t, filepath.Join(root, ".exa", "daemon.sock"))
	defer func() { _ = ln.Close() }()
	clientDone := make(chan struct{})
	defer close(clientDone)
	go func() {
		conn, acceptErr := ln.Accept()
		if acceptErr == nil {
			<-clientDone
			_ = conn.Close()
		}
	}()

	got := runExactl(t, binary, "daemon", "status", "--config", cfgPath)
	if got.code != wantControlUnavailable {
		t.Fatalf("silent endpoint: code=%d stdout=%q stderr=%q, want exit %d",
			got.code, got.stdout, got.stderr, wantControlUnavailable)
	}
}

func setupUnsafeEndpointCase(t *testing.T, kind, root string) string {
	t.Helper()
	switch kind {
	case "regular":
		mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
		if err := os.WriteFile(filepath.Join(root, ".exa", "daemon.sock"), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		return "[system]\nroot = \".\"\n"
	case "symlink":
		mkdirChmod(t, filepath.Join(root, ".exa"), 0o700)
		target := filepath.Join(shortTempDir(t), "elsewhere.sock")
		if err := os.Symlink(target, filepath.Join(root, ".exa", "daemon.sock")); err != nil {
			t.Fatal(err)
		}
		return "[system]\nroot = \".\"\n"
	default:
		longRel := strings.Repeat("a", 50) + "/" + strings.Repeat("b", 50)
		return "[system]\nroot = \".\"\n[paths]\nruntime = \"" + longRel + "\"\n"
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestDaemonRefusesUnsafeEndpoint(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	cases := map[string]struct {
		kind   string
		reason string
	}{
		"regular file":   {kind: "regular", reason: "endpoint_unsafe"},
		"symlink":        {kind: "symlink", reason: "endpoint_unsafe"},
		"over-long path": {kind: "overlong", reason: "endpoint_path_too_long"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := shortTempDir(t)
			cfgPath := writeDaemonConfig(t, root, setupUnsafeEndpointCase(t, tc.kind, root))
			got := runExaix(t, binary, "daemon", "--config", cfgPath)
			if got.code != wantInvalid || !strings.Contains(got.stderr, "daemon error: "+tc.reason) {
				t.Fatalf("%s: code=%d stderr=%q, want %s", name, got.code, got.stderr, tc.reason)
			}
		})
	}
}
