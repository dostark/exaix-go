//go:build linux

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform/workerconfine"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
)

const (
	probeTestToken    = "f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0f0"
	probeTestAttempt  = "6f1c2d3e-4a5b-4c6d-8e7f-0a1b2c3d4e5f"
	probeReadOnlyMode = 0o500
	probeOwnerMode    = 0o700
	probeMountInfo    = "mountinfo"
	probeReportError  = "report_rejected"
)

// probeMountLine is one /proc/self/mountinfo line for mountPoint with the given options.
func probeMountLine(mountPoint, options string) string {
	return fmt.Sprintf("36 35 0:41 / %s %s,relatime - tmpfs none %s\n", mountPoint, options, options)
}

// writeMountInfo writes a mountinfo fixture with the given lines and returns its path.
func writeMountInfo(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), probeMountInfo)
	if err := os.WriteFile(path, []byte(strings.Join(lines, "")), probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	return path
}

// writeNetDev writes a /proc/net/dev fixture with the given interface names.
func writeNetDev(t *testing.T, names ...string) string {
	t.Helper()
	var lines strings.Builder
	lines.WriteString("Inter-|   Receive                                                |  Transmit\n")
	lines.WriteString(" face |bytes packets errs drop fifo frame compressed multicast|bytes packets errs drop\n")
	for _, name := range names {
		fmt.Fprintf(&lines, "  %s: 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16\n", name)
	}
	path := filepath.Join(t.TempDir(), "dev")
	if err := os.WriteFile(path, []byte(lines.String()), probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	return path
}

func noopLandlockApply(workerconfine.Paths, int) (int, error) {
	return workerconfine.MinLandlockABI, nil
}

func testAgentCompletePaths(t *testing.T, assets, staging, socket string) agentCompletePaths {
	t.Helper()
	return agentCompletePaths{
		socket:         socket,
		assets:         assets,
		staging:        staging,
		mountinfo:      writeMountInfo(t, probeMountLine(rootMountPoint, "ro"), probeMountLine(assets, "ro")),
		netdev:         writeNetDev(t, agentLoopbackInterface),
		expectedMounts: []string{rootMountPoint, assets},
		confine:        noopLandlockApply,
	}
}

// probeHandler records what the worker channel accepted and refused.
type probeHandler struct {
	mu      sync.Mutex
	pings   int
	reports []attempt.WorkerReport
	refused []attempt.IPCRefusal
}

func (h *probeHandler) Complete(context.Context, string, *attempt.CallSite) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (h *probeHandler) Plan(context.Context, string) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, attempt.ErrInvalidCompletion
}

func (h *probeHandler) Ping(context.Context) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pings++
	return nil
}

func (h *probeHandler) ReportResult(_ context.Context, r attempt.WorkerReport) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.reports = append(h.reports, r)
	return nil
}

func (h *probeHandler) Refused(_ context.Context, r attempt.IPCRefusal) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refused = append(h.refused, r)
}

type probeFixture struct {
	paths   agentProbePaths
	files   map[string][]byte
	handler *probeHandler
}

func newProbeFixture(t *testing.T) probeFixture {
	t.Helper()
	root := t.TempDir()
	ipc := filepath.Join(root, "ipc")
	assets := filepath.Join(root, "assets")
	staging := filepath.Join(root, "staging")
	files := map[string][]byte{
		"blueprints/coder.md":      []byte("# Coder\n"),
		"skills/go-rules/SKILL.md": []byte("---\nname: go-rules\n---\n"),
	}
	for name, data := range files {
		writeResolverFile(t, filepath.Join(assets, name), string(data))
	}
	if err := os.Mkdir(ipc, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(ipc, 0o711); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(staging, probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	lockTree(t, assets)
	ch, err := workeripc.NewChannel(workeripc.ChannelConfig{
		Dir: ipc, AttemptID: probeTestAttempt, Token: probeTestToken,
	})
	if err != nil {
		t.Fatal(err)
	}
	handler := &probeHandler{}
	ctx, cancel := context.WithCancel(t.Context())
	served := make(chan struct{})
	go func() {
		defer close(served)
		_ = ch.Serve(ctx, handler)
	}()
	t.Cleanup(func() {
		cancel()
		<-served
		_ = ch.Close()
	})
	complete := agentCompletePaths{
		socket:         ch.SocketPath(),
		assets:         assets,
		staging:        staging,
		mountinfo:      writeMountInfo(t, probeMountLine(rootMountPoint, "ro"), probeMountLine(assets, "ro")),
		netdev:         writeNetDev(t, agentLoopbackInterface),
		expectedMounts: []string{rootMountPoint, assets},
		confine:        noopLandlockApply,
	}
	return probeFixture{
		paths: agentProbePaths{
			agentCompletePaths: complete,
			token:              probeTestToken,
			hostname:           filepath.Join(root, "absent-hostname"),
			socketAllowed:      func() bool { return false },
			scanRoots:          []string{assets, staging, ipc},
			isolation:          isolatedFixture(t),
		},
		files:   files,
		handler: handler,
	}
}

// isolatedFixture returns isolation inputs that pass every check: loopback only, no route, clean environment.
func isolatedFixture(t *testing.T) agentIsolation {
	t.Helper()
	locked := t.TempDir()
	lockTree(t, locked)
	return agentIsolation{
		dialUDP:   func(context.Context) error { return errProbeNoRoute },
		environ:   []string{"PATH=/usr/bin", "HOME=/", attempt.EnvAttemptToken + "=" + probeTestToken},
		writeDirs: []string{locked},
		absent:    []string{filepath.Join(t.TempDir(), "podman.sock")},
	}
}

var errProbeNoRoute = errors.New("network is unreachable")

// lockTree makes every directory under root read-only and restores owner access at cleanup.
func lockTree(t *testing.T, root string) {
	t.Helper()
	var dirs []string
	_ = filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err == nil && entry.IsDir() {
			dirs = append(dirs, path)
		}
		return nil
	})
	slices.Reverse(dirs)
	for _, dir := range dirs {
		if err := os.Chmod(dir, probeReadOnlyMode); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, dir := range slices.Backward(dirs) {
			_ = os.Chmod(dir, probeOwnerMode)
		}
	})
}

func TestAgentProbeReportsAssetDigests(t *testing.T) {
	t.Parallel()
	fx := newProbeFixture(t)
	var stderr bytes.Buffer
	if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitOK {
		t.Fatalf("probe exit = %d, stderr %q", code, stderr.String())
	}
	h := fx.handler
	wantRefused := []attempt.IPCRefusal{{Op: attempt.IPCOpPing, Reason: attempt.IPCReasonUnauthorized}}
	if h.pings != 1 || !slices.Equal(h.refused, wantRefused) || len(h.reports) != 1 {
		t.Fatalf("handler saw pings=%d refused=%v reports=%d", h.pings, h.refused, len(h.reports))
	}
	report := h.reports[0]
	if !report.AssetsReadOnly || len(report.Assets) != len(fx.files) ||
		report.LandlockABI != workerconfine.MinLandlockABI {
		t.Fatalf("report = %+v, want read-only assets, %d digests and ABI %d", report, len(fx.files),
			workerconfine.MinLandlockABI)
	}
	for _, digest := range report.Assets {
		sum := sha256.Sum256(fx.files[digest.Path])
		if digest.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("digest of %q = %s, want the staged file digest", digest.Path, digest.SHA256)
		}
	}
	assertProbeResultFile(t, fx.paths.staging, len(fx.files))
}

// assertProbeResultFile checks that staging holds only probe.json with the expected summary.
func assertProbeResultFile(t *testing.T, staging string, assets int) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(staging, agentProbeResultName))
	if err != nil {
		t.Fatal(err)
	}
	var result agentProbeResult
	if decodeErr := json.Unmarshal(raw, &result); decodeErr != nil || result.Assets != assets ||
		!result.AssetsReadOnly || !result.UnauthorizedRefused {
		t.Fatalf("probe.json = %s, %v", raw, decodeErr)
	}
	entries, err := os.ReadDir(staging)
	if err != nil || len(entries) != 1 {
		t.Fatalf("staging holds %v, %v, want only probe.json", entries, err)
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAgentProbeFailsOnVisibleHostControlFiles(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"daemon.sock", "journal.db"} {
		t.Run(name, func(t *testing.T) {
			fx := newProbeFixture(t)
			if err := os.WriteFile(filepath.Join(fx.paths.staging, name), nil, probeOwnerMode); err != nil {
				t.Fatal(err)
			}
			var stderr bytes.Buffer
			if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitFailure ||
				len(fx.handler.reports) != 0 {
				t.Fatalf("probe exit = %d, reports %d, stderr %q, want a refusal before the report",
					code, len(fx.handler.reports), stderr.String())
			}
		})
	}
}

func TestAssetsReadOnlyRequiresReadOnlyMount(t *testing.T) {
	t.Parallel()
	assets := t.TempDir()
	lockTree(t, assets)
	cases := []struct {
		name   string
		mounts mountVerification
		want   bool
	}{
		{"rw mount", mountVerification{ReadOnly: map[string]bool{rootMountPoint: true, assets: false}}, false},
		{"ro mount", mountVerification{ReadOnly: map[string]bool{rootMountPoint: false, assets: true}}, true},
		{"no entry", mountVerification{ReadOnly: map[string]bool{rootMountPoint: true}}, false},
		{"remounted rw", mountVerification{ReadOnly: map[string]bool{assets: false}}, false},
		{"unreadable", mountVerification{}, false},
	}
	for _, tc := range cases {
		if got := assetsReadOnly(assets, tc.mounts); got != tc.want {
			t.Errorf("%s: assetsReadOnly = %v, want %v", tc.name, got, tc.want)
		}
	}
	if assetsReadOnly(t.TempDir(), mountVerification{ReadOnly: map[string]bool{assets: true}}) {
		t.Error("a writable directory reported read-only")
	}
}

// fakeWorkerSocket answers each request line through answer, one request per connection.
func fakeWorkerSocket(t *testing.T, answer func(workeripc.Request) workeripc.Response) string {
	t.Helper()
	path := filepath.Join(shortTempDir(t), workeripc.SocketName)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, acceptErr := listener.Accept()
			if acceptErr != nil {
				return
			}
			var req workeripc.Request
			line, _ := bufio.NewReader(conn).ReadBytes('\n')
			resp := workeripc.Response{Error: attempt.IPCReasonUnauthorized}
			if json.Unmarshal(line, &req) == nil {
				resp = answer(req)
			}
			resp.Version = workeripc.ProtocolVersion
			out, _ := json.Marshal(resp)
			_, _ = conn.Write(append(out, '\n'))
			_ = conn.Close()
		}
	}()
	t.Cleanup(func() {
		_ = listener.Close()
		<-done
	})
	return path
}

// acceptAll answers every request with OK, so the mangled token is accepted.
func acceptAll(workeripc.Request) workeripc.Response { return workeripc.Response{OK: true} }

// refuseAll refuses every request as unauthorized, so the real ping is refused.
func refuseAll(workeripc.Request) workeripc.Response {
	return workeripc.Response{Error: attempt.IPCReasonUnauthorized}
}

// tokenGate refuses a foreign token and otherwise answers with OK for the ops in accepted.
func tokenGate(accepted ...string) func(workeripc.Request) workeripc.Response {
	return func(req workeripc.Request) workeripc.Response {
		if req.Token != probeTestToken {
			return refuseAll(req)
		}
		if !slices.Contains(accepted, req.Op) {
			return workeripc.Response{Error: probeReportError}
		}
		return workeripc.Response{OK: true}
	}
}

// writeManyAssets fills a new assets directory with count files.
func writeManyAssets(t *testing.T, count int) string {
	t.Helper()
	dir := t.TempDir()
	for i := range count {
		writeResolverFile(t, filepath.Join(dir, fmt.Sprintf("f%03d.md", i)), "x")
	}
	return dir
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAgentProbeFailureBranches(t *testing.T) {
	t.Parallel()
	cases := []struct {
		reason string
		answer func(workeripc.Request) workeripc.Response
		assets int
	}{
		{agentProbeMangledAccepted, acceptAll, 0},
		{agentProbePingRefused, refuseAll, 0},
		{agentProbeReportRefused, tokenGate(attempt.IPCOpPing), 0},
		{agentProbeAssetsInvalid, tokenGate(attempt.IPCOpPing, attempt.IPCOpReportResult), attempt.MaxAssetFiles + 1},
	}
	for _, tc := range cases {
		t.Run(tc.reason, func(t *testing.T) {
			fx := newProbeFixture(t)
			fx.paths.socket = fakeWorkerSocket(t, tc.answer)
			if tc.assets > 0 {
				fx.paths.assets = writeManyAssets(t, tc.assets)
			}
			var stderr bytes.Buffer
			code := runAgentProbe(t.Context(), fx.paths, &stderr)
			if code != exitFailure || stderr.String() != agentProbeErrPrefix+tc.reason+"\n" {
				t.Fatalf("probe exit = %d, stderr %q, want exit 1 with %s", code, stderr.String(), tc.reason)
			}
			if _, err := os.Stat(filepath.Join(fx.paths.staging, agentProbeResultName)); !os.IsNotExist(err) {
				t.Fatalf("probe.json exists after %s: %v", tc.reason, err)
			}
		})
	}
}

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestAgentProbeRequiresWorkerIsolation(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		reason string
		breaks func(t *testing.T, fx *probeFixture)
	}{
		{"non-loopback interface", agentProbeNetworkReachable, func(t *testing.T, fx *probeFixture) {
			t.Helper()
			fx.paths.netdev = writeNetDev(t, agentLoopbackInterface, "eth0")
		}},
		{"route to the network", agentProbeNetworkReachable, func(_ *testing.T, fx *probeFixture) {
			fx.paths.isolation.dialUDP = func(context.Context) error { return nil }
		}},
		{"writable root mount", agentProbeRootWritable, func(t *testing.T, fx *probeFixture) {
			t.Helper()
			fx.paths.mountinfo = writeMountInfo(t, probeMountLine("/", "rw"), probeMountLine(fx.paths.assets, "ro"))
		}},
		{"writable tmpfs mount", agentProbeRootWritable, func(t *testing.T, fx *probeFixture) {
			t.Helper()
			dir := fx.paths.isolation.writeDirs[0]
			fx.paths.mountinfo = writeMountInfo(t, probeMountLine("/", "ro"),
				probeMountLine(fx.paths.assets, "ro"), probeMountLine(dir, "rw"))
		}},
		{"creatable file", agentProbeRootWritable, func(t *testing.T, fx *probeFixture) {
			t.Helper()
			fx.paths.isolation.writeDirs = []string{t.TempDir()}
		}},
		{"host variable", agentProbeHostEnvVisible, func(_ *testing.T, fx *probeFixture) {
			fx.paths.isolation.environ = append(fx.paths.isolation.environ, "AWS_SECRET_ACCESS_KEY=x")
		}},
		{"runtime socket", agentProbeRuntimeSocketVisible, func(t *testing.T, fx *probeFixture) {
			t.Helper()
			if err := os.WriteFile(fx.paths.isolation.absent[0], nil, probeOwnerMode); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newProbeFixture(t)
			tc.breaks(t, &fx)
			var stderr bytes.Buffer
			code := runAgentProbe(t.Context(), fx.paths, &stderr)
			if code != exitFailure || stderr.String() != agentProbeErrPrefix+tc.reason+"\n" ||
				len(fx.handler.reports) != 0 {
				t.Fatalf("probe exit = %d, stderr %q, reports %d, want exit 1 with %s and no report",
					code, stderr.String(), len(fx.handler.reports), tc.reason)
			}
		})
	}
}

func TestAgentProbeFailsWhenLandlockNotEnforced(t *testing.T) {
	t.Parallel()
	fx := newProbeFixture(t)
	hostname := filepath.Join(t.TempDir(), "hostname")
	if err := os.WriteFile(hostname, []byte("worker\n"), probeOwnerMode); err != nil {
		t.Fatal(err)
	}
	fx.paths.hostname = hostname
	var stderr bytes.Buffer
	code := runAgentProbe(t.Context(), fx.paths, &stderr)
	if code != exitFailure || stderr.String() != agentProbeErrPrefix+agentProbeLandlockNotEnforced+"\n" ||
		len(fx.handler.reports) != 0 {
		t.Fatalf("probe exit = %d, stderr %q, reports %d, want landlock_not_enforced",
			code, stderr.String(), len(fx.handler.reports))
	}
}

func TestAgentProbeFailsWhenLandlockUnavailable(t *testing.T) {
	t.Parallel()
	fx := newProbeFixture(t)
	fx.paths.confine = func(workerconfine.Paths, int) (int, error) { return 0, workerconfine.ErrUnsupported }
	var stderr bytes.Buffer
	code := runAgentProbe(t.Context(), fx.paths, &stderr)
	if code != exitFailure || stderr.String() != agentProbeErrPrefix+agentProbeLandlockUnavailable+"\n" ||
		len(fx.handler.reports) != 0 {
		t.Fatalf("probe exit = %d, stderr %q, reports %d, want landlock_unavailable",
			code, stderr.String(), len(fx.handler.reports))
	}
}

func TestMountAndNetworkCaptureReadsRealProc(t *testing.T) {
	t.Parallel()
	mounts, err := captureMountVerification(agentMountInfoPath, []string{rootMountPoint})
	if err != nil || len(mounts.MountInfoSHA256) != sha256.Size*2 || len(mounts.ReadOnly) == 0 ||
		!slices.Equal(mounts.MountSet, []string{rootMountPoint}) {
		t.Fatalf("real mountinfo capture = %+v, %v", mounts, err)
	}
	if _, ok := mounts.ReadOnly[rootMountPoint]; !ok {
		t.Fatalf("real mountinfo snapshot lacks root mount: %+v", mounts.ReadOnly)
	}
	staleSet := []string{rootMountPoint, attempt.ContainerStagingDir}
	if staleErr := verifyMountSet(mounts, staleSet); !errors.Is(staleErr, ErrStaleMountVerification) {
		t.Fatalf("real proc stale mount set error = %v, want ErrStaleMountVerification", staleErr)
	}
	if _, err = captureMountVerification(
		agentMountInfoPath, []string{"/exaix-test-missing-mount"},
	); !errors.Is(err, ErrStaleMountVerification) {
		t.Fatalf("real proc mismatched mount set error = %v, want ErrStaleMountVerification", err)
	}
	names, err := readNetworkInterfaces(agentNetDevPath)
	if err != nil || len(names) == 0 || !slices.Contains(names, agentLoopbackInterface) {
		t.Fatalf("real net dev capture = (%q, %v), want at least loopback", names, err)
	}
	nonLoopback := slices.ContainsFunc(names, func(name string) bool { return name != agentLoopbackInterface })
	if networkReachableNonNetlink(names, nil) != nonLoopback {
		t.Fatalf("real net dev reachable = %t, names = %q, want %t",
			networkReachableNonNetlink(names, nil), names, nonLoopback)
	}
}

func TestMountVerificationBeforeLandlock(t *testing.T) {
	t.Parallel()
	base := t.TempDir()
	assets := filepath.Join(base, "assets")
	writeResolverFile(t, filepath.Join(assets, "blueprints", "coder.md"), "# Coder\n")
	lockTree(t, assets)
	mountinfo := writeMountInfo(t, probeMountLine(rootMountPoint, "ro"), probeMountLine(assets, "ro"))
	netdev := writeNetDev(t, agentLoopbackInterface)
	expected := []string{rootMountPoint, assets}
	mounts, err := captureMountVerification(mountinfo, expected)
	if err != nil || len(mounts.MountInfoSHA256) != sha256.Size*2 ||
		!mounts.ReadOnly[rootMountPoint] || !mounts.ReadOnly[assets] {
		t.Fatalf("captureMountVerification = %+v, %v", mounts, err)
	}
	staleSet := []string{rootMountPoint, assets, attempt.ContainerStagingDir}
	if err := verifyMountSet(mounts, staleSet); !errors.Is(err, ErrStaleMountVerification) {
		t.Fatalf("verifyMountSet stale error = %v, want ErrStaleMountVerification", err)
	}

	fx := newProbeFixture(t)
	fx.paths.mountinfo = mountinfo
	fx.paths.netdev = netdev
	fx.paths.expectedMounts = expected
	applied := false
	fx.paths.confine = func(workerconfine.Paths, int) (int, error) {
		applied = true
		if err := os.Remove(mountinfo); err != nil {
			return 0, err
		}
		if err := os.Remove(netdev); err != nil {
			return 0, err
		}
		return workerconfine.MinLandlockABI, nil
	}
	var stderr bytes.Buffer
	if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitOK || !applied {
		t.Fatalf("probe after capture = %d, stderr %q, applied=%v; want success", code, stderr.String(), applied)
	}

	stale := newProbeFixture(t)
	stale.paths.mountinfo = writeMountInfo(
		t, probeMountLine(rootMountPoint, "ro"), probeMountLine(stale.paths.assets, "ro"),
	)
	stale.paths.expectedMounts = []string{rootMountPoint, stale.paths.assets, attempt.ContainerStagingDir}
	staleApplied := false
	stale.paths.confine = func(workerconfine.Paths, int) (int, error) {
		staleApplied = true
		return workerconfine.MinLandlockABI, nil
	}
	stderr.Reset()
	if code := runAgentProbe(t.Context(), stale.paths, &stderr); code != exitFailure || staleApplied {
		t.Fatalf("stale probe = %d, stderr %q, applied=%v; want refusal before Landlock",
			code, stderr.String(), staleApplied)
	}
}

func TestNetworkIsolationProbeWithoutNetlink(t *testing.T) {
	t.Parallel()
	assertNetDevParsing(t)
	assertNetDevRefusals(t)
	assertNetDevCapturedBeforeApply(t)
}

func assertNetDevParsing(t *testing.T) {
	t.Helper()
	loOnly := writeNetDev(t, agentLoopbackInterface)
	names, err := readNetworkInterfaces(loOnly)
	if err != nil || len(names) != 1 || names[0] != agentLoopbackInterface ||
		networkReachableNonNetlink(names, nil) {
		t.Fatalf("lo-only probe = (%q, %v), want isolated", names, err)
	}
	extra := writeNetDev(t, agentLoopbackInterface, "eth0")
	names, err = readNetworkInterfaces(extra)
	if err != nil || len(names) != 2 || !networkReachableNonNetlink(names, nil) {
		t.Fatalf("extra interface probe = (%q, %v), want reachable", names, err)
	}
	missing := filepath.Join(t.TempDir(), "missing")
	names, err = readNetworkInterfaces(missing)
	if err == nil || !networkReachableNonNetlink(names, err) {
		t.Fatalf("missing /proc/net/dev = (%q, %v), want fail closed", names, err)
	}
	malformed := filepath.Join(t.TempDir(), "malformed")
	if writeErr := os.WriteFile(malformed, []byte("header\nno colon\n"), probeOwnerMode); writeErr != nil {
		t.Fatal(writeErr)
	}
	names, err = readNetworkInterfaces(malformed)
	if err == nil || !networkReachableNonNetlink(names, err) {
		t.Fatalf("malformed /proc/net/dev = (%q, %v), want fail closed", names, err)
	}
}

func assertNetDevRefusals(t *testing.T) {
	t.Helper()
	cases := map[string]func(t *testing.T) string{
		"extra interface": func(t *testing.T) string {
			t.Helper()
			return writeNetDev(t, agentLoopbackInterface, "eth0")
		},
		"malformed": func(t *testing.T) string {
			t.Helper()
			malformed := filepath.Join(t.TempDir(), "malformed")
			if err := os.WriteFile(malformed, []byte("header\nno colon\n"), probeOwnerMode); err != nil {
				t.Fatal(err)
			}
			return malformed
		},
		"missing": func(t *testing.T) string {
			t.Helper()
			return filepath.Join(t.TempDir(), "missing")
		},
	}
	for name, netdev := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			fx := newProbeFixture(t)
			fx.paths.netdev = netdev(t)
			applied := false
			fx.paths.confine = func(workerconfine.Paths, int) (int, error) {
				applied = true
				return workerconfine.MinLandlockABI, nil
			}
			var stderr bytes.Buffer
			code := runAgentProbe(t.Context(), fx.paths, &stderr)
			if code != exitFailure || applied ||
				stderr.String() != agentProbeErrPrefix+agentProbeNetworkReachable+"\n" {
				t.Fatalf("probe = %d, stderr %q, applied=%v; want network_reachable before Landlock",
					code, stderr.String(), applied)
			}
		})
	}
}

func assertNetDevCapturedBeforeApply(t *testing.T) {
	t.Helper()
	fx := newProbeFixture(t)
	netdev := writeNetDev(t, agentLoopbackInterface)
	fx.paths.netdev = netdev
	fx.paths.confine = func(workerconfine.Paths, int) (int, error) {
		return workerconfine.MinLandlockABI, os.Remove(netdev)
	}
	var stderr bytes.Buffer
	if code := runAgentProbe(t.Context(), fx.paths, &stderr); code != exitOK {
		t.Fatalf("probe with captured netdev = %d, stderr %q; want success", code, stderr.String())
	}
}

func TestAgentProbeFailsWhenInetSocketAllowed(t *testing.T) {
	t.Parallel()
	if !inetSocketAllowed() {
		t.Skip("host seccomp blocks AF_INET; cannot exercise an allowed socket")
	}
	fx := newProbeFixture(t)
	fx.paths.socketAllowed = inetSocketAllowed
	var stderr bytes.Buffer
	code := runAgentProbe(t.Context(), fx.paths, &stderr)
	if code != exitFailure || stderr.String() != agentProbeErrPrefix+agentProbeSeccompNotTight+"\n" ||
		len(fx.handler.reports) != 0 {
		t.Fatalf("probe exit = %d, stderr %q, reports %d, want seccomp_not_tight",
			code, stderr.String(), len(fx.handler.reports))
	}
}
