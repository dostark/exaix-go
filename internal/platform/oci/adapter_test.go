package oci_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	testDigest    = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testImage     = "docker.io/library/alpine@sha256:" + testDigest
	testAttemptID = "11111111-2222-4333-8444-555555555555"

	podmanInfoJSON = `{"version":{"Version":"5.2.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.8.0",` +
		`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":true,"apparmorEnabled":true}}}`
	dockerInfoJSON = `{"ServerVersion":"27.1.0","KernelVersion":"6.8.0","OSType":"linux","Architecture":"x86_64",` +
		`"CgroupVersion":"2","SwapLimit":true,"SecurityOptions":["name=apparmor","name=seccomp,profile=builtin"]}`
)

type fakeRunner struct {
	runFn func(ctx context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error)
	calls []oci.ProcessRequest
}

func (f *fakeRunner) Run(ctx context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
	f.calls = append(f.calls, req)
	if f.runFn != nil {
		return f.runFn(ctx, req)
	}
	return oci.RawProcessOutput{}, nil
}

func validWorkerSpec(t *testing.T) attempt.WorkerRunSpec {
	t.Helper()
	fx := newWorkerFixture(t, resolvedTestExecutable(t))
	return fx.spec(fx.mounts)
}

func validSpec() attempt.AttemptSpec {
	return attempt.AttemptSpec{
		AttemptID:    testAttemptID,
		ImageDigest:  testImage,
		Command:      []string{"sh", "-c", "echo ok"},
		ScratchLimit: attempt.DefaultScratchLimit,
		PIDsLimit:    attempt.DefaultPIDsLimit,
		MemoryLimit:  attempt.DefaultMemoryLimit,
		CPUsLimit:    attempt.DefaultCPUsLimit,
		NofileLimit:  attempt.DefaultNofileLimit,
		Timeout:      attempt.DefaultQualifyTimeout,
	}
}

func attestWithRunner(
	t *testing.T, runFn func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error),
) attempt.ProfileAttestation {
	t.Helper()
	adapter, err := oci.NewAdapter((&fakeRunner{runFn: runFn}).Run, attempt.BackendAuto)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	prof, err := adapter.Attest(context.Background(), attempt.BackendAuto)
	if err != nil {
		t.Fatalf("Attest: %v", err)
	}
	return prof
}

func TestAdapterSelectsPodmanOverDocker(t *testing.T) {
	t.Parallel()

	t.Run("auto prefers podman over docker", func(t *testing.T) {
		t.Parallel()
		prof := attestWithRunner(t, func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if req.Executable == "podman" {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			}
			return oci.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
		})
		if !prof.Qualified || prof.Backend != attempt.BackendPodman ||
			prof.ProfileClass != attempt.ProfileClassLinuxRootless {
			t.Fatalf("got profile %+v, want qualified podman rootless", prof)
		}
	})

	t.Run("auto falls back to docker when podman absent", func(t *testing.T) {
		t.Parallel()
		prof := attestWithRunner(t, func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if req.Executable == "podman" {
				return oci.RawProcessOutput{}, oci.ErrUnknownExecutable
			}
			return oci.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
		})
		if !prof.Qualified || prof.Backend != attempt.BackendDocker ||
			prof.ProfileClass != attempt.ProfileClassLinuxRootful || !prof.SwapLimit || !prof.CgroupsV2 {
			t.Fatalf("got profile %+v, want qualified docker rootful with SwapLimit/CgroupsV2", prof)
		}
	})

	t.Run("fails closed when neither backend responds", func(t *testing.T) {
		t.Parallel()
		prof := attestWithRunner(t, func(_ context.Context, _ oci.ProcessRequest) (oci.RawProcessOutput, error) {
			return oci.RawProcessOutput{}, errors.New("unreachable")
		})
		if prof.Qualified || !slices.Contains(prof.Reasons, attempt.ReasonUnqualifiedBackend) {
			t.Fatalf("got profile %+v, want unqualified_backend", prof)
		}
	})
}

// podmanNoReadOnlyTmpfs stops Podman from mounting writable tmpfs on /run, /var/tmp and /dev/shm under --read-only.
const podmanNoReadOnlyTmpfs = "--read-only-tmpfs=false"

func TestResolveTrustedBinaryRejectsSymlinkEscape(t *testing.T) {
	t.Parallel()
	trustedDir := t.TempDir()
	evilDir := t.TempDir()

	evilBin := filepath.Join(evilDir, "docker")
	if err := os.WriteFile(evilBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(evilBin, filepath.Join(trustedDir, "docker")); err != nil {
		t.Fatal(err)
	}
	if path, ok := oci.ResolveTrustedBinary("docker", []string{trustedDir}); ok {
		t.Fatalf("ResolveTrustedBinary accepted symlink escape to %q", path)
	}

	// Partial-prefix directory (/tmp/...-evil vs /tmp/...) must not match.
	prefixEvilDir := trustedDir + "-evil"
	if err := os.MkdirAll(prefixEvilDir, 0o750); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(prefixEvilDir) })
	prefixEvilBin := filepath.Join(prefixEvilDir, "podman")
	if err := os.WriteFile(prefixEvilBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(prefixEvilBin, filepath.Join(trustedDir, "podman")); err != nil {
		t.Fatal(err)
	}
	if path, ok := oci.ResolveTrustedBinary("podman", []string{trustedDir}); ok {
		t.Fatalf("ResolveTrustedBinary accepted partial-prefix escape to %q", path)
	}

	// Valid regular executable inside trustedDir succeeds.
	goodDir := t.TempDir()
	goodBin := filepath.Join(goodDir, "podman")
	if err := os.WriteFile(goodBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if path, ok := oci.ResolveTrustedBinary("podman", []string{goodDir}); !ok || path == "" {
		t.Fatalf("ResolveTrustedBinary rejected valid executable in trustedDir")
	}
}

func TestResolveTrustedChownAllowlist(t *testing.T) {
	t.Parallel()
	goodDir := t.TempDir()
	resolvedGood, err := filepath.EvalSymlinks(goodDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"podman", "docker", "chown", "find"} {
		writeFile(t, filepath.Join(goodDir, name), "#!/bin/sh\n", 0o755)
		path, ok := oci.ResolveTrustedBinary(name, []string{goodDir})
		if !ok || path != filepath.Join(resolvedGood, name) {
			t.Fatalf("ResolveTrustedBinary(%q) = %q, %v; want %q", name, path, ok, filepath.Join(resolvedGood, name))
		}
	}
	writeFile(t, filepath.Join(goodDir, "sh"), "#!/bin/sh\n", 0o755)
	if path, ok := oci.ResolveTrustedBinary("sh", []string{goodDir}); ok {
		t.Fatalf("ResolveTrustedBinary accepted arbitrary binary %q", path)
	}

	evilDir := t.TempDir()
	evilChown := writeFile(t, filepath.Join(evilDir, "chown"), "#!/bin/sh\n", 0o755)
	linkedDir := t.TempDir()
	if err := os.Symlink(evilChown, filepath.Join(linkedDir, "chown")); err != nil {
		t.Fatal(err)
	}
	if path, ok := oci.ResolveTrustedBinary("chown", []string{linkedDir}); ok {
		t.Fatalf("ResolveTrustedBinary accepted symlink escape %q", path)
	}

	writableDir := t.TempDir()
	writableFind := writeFile(t, filepath.Join(writableDir, "find"), "#!/bin/sh\n", 0o775)
	if err := os.Chmod(writableFind, 0o775); err != nil {
		t.Fatal(err)
	}
	if path, ok := oci.ResolveTrustedBinary("find", []string{writableDir}); ok {
		t.Fatalf("ResolveTrustedBinary accepted writable helper %q", path)
	}
}

func TestResolveTrustedChownUutilsProviderLayout(t *testing.T) {
	t.Parallel()
	if !slices.Contains(oci.DefaultTrustedDirs(), "/usr/lib/cargo/bin/coreutils") {
		t.Fatal("DefaultTrustedDirs lacks the uutils coreutils provider directory")
	}
	provider := t.TempDir()
	providerRoot, err := filepath.EvalSymlinks(provider)
	if err != nil {
		t.Fatal(err)
	}
	chown := writeFile(t, filepath.Join(provider, "chown"), "#!/bin/sh\n", 0o755)
	bin := t.TempDir()
	if err := os.Symlink(chown, filepath.Join(bin, "chown")); err != nil {
		t.Fatal(err)
	}
	path, ok := oci.ResolveTrustedBinary("chown", []string{bin, provider})
	if !ok || path != filepath.Join(providerRoot, "chown") {
		t.Fatalf("ResolveTrustedBinary(chown) = %q, %v; want %q", path, ok, filepath.Join(providerRoot, "chown"))
	}
}

func TestStagingOwnershipArgvAndTrustedChown(t *testing.T) {
	t.Parallel()
	chownPath, ok := oci.ResolveTrustedBinary("chown", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted chown binary found")
	}
	findPath, ok := oci.ResolveTrustedBinary("find", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted find binary found")
	}
	staging := filepath.Join(resolvedTempDir(t), "staging")
	if err := os.MkdirAll(staging, 0o700); err != nil {
		t.Fatal(err)
	}
	handover, reclaim, inspect := assertStagingArgvs(t, chownPath, findPath, staging)
	assertStagingArgvRefusals(t, chownPath, staging)
	assertStagingOwnershipParse(t)

	runner := &fakeRunner{}
	runner.runFn = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		if len(req.Args) > 0 && req.Args[0] == "info" {
			return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		}
		if len(req.Args) > 3 && req.Args[0] == "unshare" && req.Args[3] == "-xdev" {
			return oci.RawProcessOutput{ExitCode: 0, Stdout: "daemon\x00"}, nil
		}
		return oci.RawProcessOutput{ExitCode: 0}, nil
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(t.Context(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	assertStagingAdapterCalls(t, runner, adapter, staging, [][]string{handover, inspect, reclaim})
}

func assertStagingArgvs(
	t *testing.T, chownPath, findPath, staging string,
) (handover, reclaim, inspect []string) {
	t.Helper()
	handover, handoverErr := oci.HandOverStagingArgv(chownPath, staging)
	if handoverErr != nil {
		t.Fatalf("HandOverStagingArgv: %v", handoverErr)
	}
	if want := []string{"unshare", chownPath, "65532:65532", staging}; !slices.Equal(handover, want) {
		t.Fatalf("hand-over argv = %q, want %q", handover, want)
	}
	reclaim, reclaimErr := oci.ReclaimStagingArgv(chownPath, staging)
	if reclaimErr != nil {
		t.Fatalf("ReclaimStagingArgv: %v", reclaimErr)
	}
	if want := []string{"unshare", chownPath, "-R", "-h", "-P", "0:0", staging}; !slices.Equal(reclaim, want) {
		t.Fatalf("reclaim argv = %q, want %q", reclaim, want)
	}
	inspect, inspectErr := oci.InspectStagingOwnershipArgv(findPath, staging)
	if inspectErr != nil {
		t.Fatalf("InspectStagingOwnershipArgv: %v", inspectErr)
	}
	wantInspect := wantInspectionArgv(findPath, staging)
	if !slices.Equal(inspect, wantInspect) {
		t.Fatalf("inspection argv = %q, want %q", inspect, wantInspect)
	}
	return handover, reclaim, inspect
}

func wantInspectionArgv(findPath, dir string) []string {
	return []string{
		"unshare", findPath, dir, "-xdev", "-depth", "-samefile", dir, "-printf", "end\\0",
		"-o", "-uid", "0", "-printf", "daemon\\0", "-quit",
	}
}

func assertStagingArgvRefusals(t *testing.T, chownPath, staging string) {
	t.Helper()
	_, stagingErr := oci.HandOverStagingArgv(chownPath, "relative/staging")
	_, chownErr := oci.ReclaimStagingArgv("relative/chown", staging)
	for name, argvErr := range map[string]error{"relative staging": stagingErr, "relative chown": chownErr} {
		if !errors.Is(argvErr, oci.ErrMountRefused) {
			t.Fatalf("%s error = %v, want ErrMountRefused", name, argvErr)
		}
	}
}

func assertStagingOwnershipParse(t *testing.T) {
	t.Helper()
	for output, daemonOwned := range map[string]bool{"end\x00": false, "daemon\x00": true} {
		report, err := oci.ParseStagingOwnershipOutput([]byte(output), 1000)
		if err != nil || report.HostUID != 1000 || report.DaemonOwned != daemonOwned {
			t.Fatalf("parsed ownership of %q = %+v, %v", output, report, err)
		}
	}
	for _, output := range []string{"", "e", "end", "daemo", "daemon", "end\x00end\x00", "daemon\x00end\x00"} {
		_, err := oci.ParseStagingOwnershipOutput([]byte(output), 1000)
		if !errors.Is(err, oci.ErrStagingInspection) {
			t.Fatalf("parse error of %q = %v, want ErrStagingInspection", output, err)
		}
	}
}

// TestFixOwnershipInspectionProvesCompleteness runs the inspection command of the argv on a real tree. The
// answer has the same size for each tree, and a failed or cut inspection is never a complete one.
func TestFixOwnershipInspectionProvesCompleteness(t *testing.T) {
	t.Parallel()
	_, findPath := resolveWorkBinaries(t)
	dir := resolvedTempDir(t)
	for index := range 300 {
		if err := os.MkdirAll(filepath.Join(dir, strconv.Itoa(index), strings.Repeat("n", 200)), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	argv, err := oci.InspectStagingOwnershipArgv(findPath, dir)
	if err != nil {
		t.Fatal(err)
	}
	runner, err := oci.NewProcessRunner(oci.ProcessPolicy{Approved: []string{"find"}},
		map[string]string{"find": findPath})
	if err != nil {
		t.Fatal(err)
	}
	inspect := func(uid string) attempt.StagingOwnershipReport {
		args := slices.Clone(argv[2:])
		args[slices.Index(args, "-uid")+1] = uid
		out, runErr := runner.Run(t.Context(), oci.ProcessRequest{Executable: "find", Args: args})
		if runErr != nil || out.ExitCode != 0 {
			t.Fatalf("find %q = %+v, %v", args, out, runErr)
		}
		report, parseErr := oci.ParseStagingOwnershipOutput([]byte(out.Stdout), 1000)
		if parseErr != nil {
			t.Fatalf("inspection output %q: %v", out.Stdout, parseErr)
		}
		return report
	}
	owner := strconv.Itoa(os.Geteuid())
	if !inspect(owner).DaemonOwned {
		t.Fatal("inspection missed the entries of the searched UID")
	}
	if inspect("4294967000").DaemonOwned {
		t.Fatal("inspection found entries of an unused UID")
	}
}

// TestFixCutOwnershipOutputRefused cuts the output exactly after a complete record.
func TestFixCutOwnershipOutputRefused(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		if req.Args[0] == "info" {
			return oci.RawProcessOutput{Stdout: podmanInfoJSON}, nil
		}
		return oci.RawProcessOutput{Stdout: "end\x00", StdoutCut: true}, nil
	}}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.Attest(t.Context(), attempt.BackendPodman); err != nil {
		t.Fatal(err)
	}
	_, err = adapter.InspectWorkOwnership(t.Context(), resolvedTempDir(t))
	if !errors.Is(err, oci.ErrStagingInspection) {
		t.Fatalf("cut inspection error = %v, want ErrStagingInspection", err)
	}
}

// TestFixCutBackendInfoRefused gives a complete information document that the runner reports as cut.
func TestFixCutBackendInfoRefused(t *testing.T) {
	t.Parallel()
	for _, cut := range []bool{false, true} {
		runner := &fakeRunner{runFn: func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
			return oci.RawProcessOutput{Stdout: podmanInfoJSON, StdoutCut: cut}, nil
		}}
		adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
		if err != nil {
			t.Fatal(err)
		}
		prof, err := adapter.Attest(t.Context(), attempt.BackendPodman)
		if err != nil || prof.Qualified == cut {
			t.Fatalf("Attest with cut output %t = %+v, %v", cut, prof, err)
		}
	}
}

func assertStagingAdapterCalls(
	t *testing.T, runner *fakeRunner, adapter *oci.Adapter, staging string, wantArgs [][]string,
) {
	t.Helper()
	runner.calls = nil
	for _, check := range []struct {
		name string
		run  func() error
	}{
		{"hand-over", func() error { return adapter.HandOverStaging(t.Context(), staging) }},
		{"inspect", func() error {
			_, inspectErr := adapter.InspectStagingOwnership(t.Context(), staging)
			return inspectErr
		}},
		{"open mode", func() error { return os.Chmod(staging, 0o777) }},
		{"reclaim", func() error { return adapter.ReclaimStaging(t.Context(), staging) }},
	} {
		if err := check.run(); err != nil {
			t.Fatalf("%s: %v", check.name, err)
		}
	}
	if info, err := os.Lstat(staging); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("reclaimed staging error = %v, want a directory with mode 0700", err)
	}
	if len(runner.calls) != len(wantArgs) {
		t.Fatalf("unshare calls = %d, want %d", len(runner.calls), len(wantArgs))
	}
	for i, call := range runner.calls {
		if call.Executable != string(attempt.BackendPodman) || !slices.Equal(call.Args, wantArgs[i]) {
			t.Fatalf("call %d = %q %q, want podman %q", i, call.Executable, call.Args, wantArgs[i])
		}
	}
}

type recordingRunner struct {
	inner       oci.ProcessRunFunc
	mu          sync.Mutex
	calls       []oci.ProcessRequest
	failUnshare bool
}

func (r *recordingRunner) Run(ctx context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	fail := r.failUnshare && len(req.Args) > 0 && req.Args[0] == "unshare"
	r.mu.Unlock()
	if fail {
		return oci.RawProcessOutput{}, errors.New("unshare failed")
	}
	return r.inner(ctx, req)
}

func (r *recordingRunner) snapshot() []oci.ProcessRequest {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.calls)
}

func (r *recordingRunner) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = nil
}

func (r *recordingRunner) setFailUnshare(fail bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failUnshare = fail
}

type livePodmanHarness struct {
	adapter   *oci.Adapter
	runner    *recordingRunner
	inner     oci.ProcessRunFunc
	env       []oci.ProcessEnvironment
	chownPath string
	findPath  string
}

func newLivePodmanHarness(t *testing.T) *livePodmanHarness {
	t.Helper()
	podmanPath, ok := oci.ResolveTrustedBinary(string(attempt.BackendPodman), oci.DefaultTrustedDirs())
	if !ok {
		t.Skip("no trusted podman binary found")
	}
	findPath, ok := oci.ResolveTrustedBinary("find", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted find binary found")
	}
	chownPath, ok := oci.ResolveTrustedBinary("chown", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted chown binary found")
	}
	inner, err := oci.NewProcessRunner(
		oci.ProcessPolicy{Approved: []string{string(attempt.BackendPodman)}},
		map[string]string{string(attempt.BackendPodman): podmanPath},
	)
	if err != nil {
		t.Fatalf("NewRunner: %v", err)
	}
	boot := platform.SnapshotBootEnvironment("HOME", "XDG_RUNTIME_DIR")
	env, err := oci.BuildHostCLIEnv(boot)
	if err != nil {
		t.Fatalf("BuildHostCLIEnv: %v", err)
	}
	recording := &recordingRunner{inner: inner.Run}
	adapter, err := oci.NewAdapter(recording.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	adapter.SetHostEnv(env)
	profile, attestErr := adapter.Attest(t.Context(), attempt.BackendPodman)
	if attestErr != nil || !profile.Qualified || profile.ProfileClass != attempt.ProfileClassLinuxRootless {
		t.Skipf("rootless podman unavailable: profile=%+v err=%v", profile, attestErr)
	}
	if !podmanUnshareAvailable(t, inner.Run, env) {
		t.Skip("rootless podman unshare unavailable")
	}
	return &livePodmanHarness{
		adapter: adapter, runner: recording, inner: inner.Run, env: env,
		chownPath: chownPath, findPath: findPath,
	}
}

func createStagingFixture(t *testing.T) (staging, workerDir string) {
	t.Helper()
	staging = filepath.Join(resolvedTempDir(t), "staging")
	workerDir = filepath.Join(staging, "worker-owned")
	if err := os.MkdirAll(workerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(staging, "daemon.txt"), []byte("daemon"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workerDir, "out.txt"), []byte("worker"), 0o600); err != nil {
		t.Fatal(err)
	}
	return staging, workerDir
}

func TestStagingOwnershipInspectionUsesUnshare(t *testing.T) {
	h := newLivePodmanHarness(t)
	staging, workerDir := createStagingFixture(t)
	t.Cleanup(func() {
		h.runner.setFailUnshare(false)
		reclaimErr := h.adapter.ReclaimStaging(context.Background(), staging)
		if reclaimErr != nil {
			t.Errorf("ReclaimStaging cleanup: %v", reclaimErr)
		}
	})
	runPodmanChown(t, h.inner, h.env, h.chownPath, workerDir, "-R", "65532:65532")
	runPodmanChown(t, h.inner, h.env, h.chownPath, staging, "65532:65532")
	if _, readErr := os.ReadDir(staging); readErr == nil {
		t.Fatal("staging root is daemon-readable; fixture is not subordinate-owned")
	}
	h.runner.reset()
	report, err := h.adapter.InspectStagingOwnership(t.Context(), staging)
	if err != nil {
		t.Fatalf("InspectStagingOwnership: %v", err)
	}
	assertInspectionCallAndReport(t, h, staging, report)
	assertInspectionFailures(t, h, staging)
}

func assertInspectionCallAndReport(
	t *testing.T, h *livePodmanHarness, staging string, report attempt.StagingOwnershipReport,
) {
	t.Helper()
	calls := h.runner.snapshot()
	wantArgs, err := oci.InspectStagingOwnershipArgv(h.findPath, staging)
	if err != nil {
		t.Fatalf("InspectStagingOwnershipArgv: %v", err)
	}
	if len(calls) != 1 || calls[0].Executable != string(attempt.BackendPodman) ||
		!slices.Equal(calls[0].Args, wantArgs) {
		t.Fatalf("inspection calls = %+v, want one podman %q", calls, wantArgs)
	}
	if got, want := strconv.FormatUint(uint64(report.HostUID), 10), strconv.Itoa(os.Geteuid()); got != want {
		t.Fatalf("HostUID = %s, want host euid %s", got, want)
	}
	if !report.DaemonOwned {
		t.Fatalf("report = %+v, want a daemon-owned entry", report)
	}
}

func podmanUnshareAvailable(t *testing.T, runner oci.ProcessRunFunc, env []oci.ProcessEnvironment) bool {
	t.Helper()
	out, err := runner(t.Context(), oci.ProcessRequest{
		Executable: string(attempt.BackendPodman), Args: []string{"unshare", "true"},
		Environment: env, MaxOutputBytes: oci.MaxProcessOutputBytes, Timeout: attempt.DefaultCleanupTimeout,
	})
	return err == nil && out.ExitCode == 0
}

func runPodmanChown(
	t *testing.T, runner oci.ProcessRunFunc, env []oci.ProcessEnvironment,
	chownPath, target string, args ...string,
) {
	t.Helper()
	argv := append([]string{"unshare", chownPath}, args...)
	argv = append(argv, target)
	out, err := runner(t.Context(), oci.ProcessRequest{
		Executable: string(attempt.BackendPodman), Args: argv,
		Environment: env, MaxOutputBytes: oci.MaxProcessOutputBytes, Timeout: attempt.DefaultCleanupTimeout,
	})
	if err != nil || out.ExitCode != 0 {
		t.Fatalf("podman %q: %v %+v", argv, err, out)
	}
}

func assertInspectionFailures(t *testing.T, h *livePodmanHarness, staging string) {
	t.Helper()
	missing := filepath.Join(resolvedTempDir(t), "missing")
	if _, err := h.adapter.InspectStagingOwnership(t.Context(), missing); !errors.Is(err, oci.ErrStagingInspection) {
		t.Fatalf("missing staging error = %v, want ErrStagingInspection", err)
	}
	h.runner.setFailUnshare(true)
	if _, err := h.adapter.InspectStagingOwnership(t.Context(), staging); !errors.Is(err, oci.ErrStagingInspection) {
		t.Fatalf("unshare failure error = %v, want ErrStagingInspection", err)
	}
	h.runner.setFailUnshare(false)
}

func TestValidateSocketURI(t *testing.T) {
	t.Parallel()
	regularFile := filepath.Join(t.TempDir(), "not-a-socket")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name    string
		uri     string
		wantErr bool
	}{
		{name: "valid nonexistent unix socket", uri: "unix:///run/user/1000/podman/podman.sock", wantErr: false},
		{name: "tcp rejected", uri: "tcp://127.0.0.1:2375", wantErr: true},
		{name: "http rejected", uri: "http://localhost:2375", wantErr: true},
		{name: "relative unix rejected", uri: "unix://relative.sock", wantErr: true},
		{name: "traversal rejected", uri: "unix:///tmp/../var/run/docker.sock", wantErr: true},
		{name: "query rejected", uri: "unix:///var/run/docker.sock?x=1", wantErr: true},
		{name: "fragment rejected", uri: "unix:///var/run/docker.sock#frag", wantErr: true},
		{name: "nul byte rejected", uri: "unix:///var/run/docker.sock\x00", wantErr: true},
		{name: "existing regular file rejected", uri: "unix://" + regularFile, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := oci.ValidateSocketURI(tc.uri)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ValidateSocketURI(%q) err = %v, wantErr = %v", tc.uri, err, tc.wantErr)
			}
		})
	}
}

func podmanCleanupRunner() *fakeRunner {
	return &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if len(req.Args) == 0 {
				return oci.RawProcessOutput{}, nil
			}
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			default:
				return oci.RawProcessOutput{ExitCode: 1, Stdout: "hello", Stderr: "denied"}, nil
			}
		},
	}
}

func TestAdapterRunWorkerMapsExitAndOutput(t *testing.T) {
	t.Parallel()
	runner := podmanCleanupRunner()
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	outcome, err := adapter.RunWorker(context.Background(), validWorkerSpec(t))
	if err != nil {
		t.Fatalf("RunWorker: %v", err)
	}
	if outcome.ExitCode != 1 || outcome.Stdout != "hello" || outcome.Stderr != "denied" {
		t.Fatalf("unexpected output fields: %+v", outcome)
	}
	if outcome.Category != attempt.OutcomeFailed || !outcome.CleanedUp || outcome.Quarantined {
		t.Fatalf("unexpected status fields: %+v", outcome)
	}
	if len(runner.calls) != 4 || runner.calls[1].Args[0] != "run" ||
		runner.calls[2].Args[0] != "rm" || runner.calls[3].Args[0] != "inspect" {
		t.Fatalf("unexpected runner call sequence: %+v", runner.calls)
	}
}

func TestRunWorkerQuarantinesWhenRemovalUnverified(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "device busy"}, nil
			case "inspect":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: `[{"Id":"still-there"}]`}, nil
			default:
				return oci.RawProcessOutput{ExitCode: 0, Stdout: "ok"}, nil
			}
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	outcome, err := adapter.RunWorker(context.Background(), validWorkerSpec(t))
	if err != nil {
		t.Fatalf("RunWorker unexpected err: %v", err)
	}
	if !outcome.Quarantined || outcome.CleanedUp || outcome.Category != attempt.OutcomeQuarantined {
		t.Fatalf("got outcome %+v, want quarantined and CleanedUp=false", outcome)
	}
}

func TestRunWorkerFailsClosedOnBackendLoss(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "run":
				return oci.RawProcessOutput{
					ExitCode: 125,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			case "rm":
				return oci.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			default:
				return oci.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			}
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	_, err = adapter.RunWorker(context.Background(), validWorkerSpec(t))
	if !errors.Is(err, attempt.ErrBackendUnqualified) {
		t.Fatalf("RunWorker err = %v, want %v", err, attempt.ErrBackendUnqualified)
	}
}

func assertUnqualifiedProfile(t *testing.T, name string, backend attempt.BackendKind, stdout string) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, _ oci.ProcessRequest) (oci.RawProcessOutput, error) {
			return oci.RawProcessOutput{ExitCode: 0, Stdout: stdout}, nil
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, backend)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	prof, err := adapter.Attest(context.Background(), backend)
	if err != nil {
		t.Fatalf("Attest: %v", err)
	}
	if prof.Qualified || prof.ProfileClass != attempt.ProfileClassUnsupported {
		t.Fatalf("Attest(%s) = {Qualified:%v ProfileClass:%q}, want false / %q",
			name, prof.Qualified, prof.ProfileClass, attempt.ProfileClassUnsupported)
	}
	if len(prof.Reasons) == 0 || prof.Reasons[0] != attempt.ReasonUnsupportedProfile {
		t.Errorf("Reasons = %v, want [%q]", prof.Reasons, attempt.ReasonUnsupportedProfile)
	}
}

func TestAttestFailsClosedWithoutCgroupsV2OrSeccomp(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name    string
		backend attempt.BackendKind
		stdout  string
	}{
		{
			name:    "podman cgroups v1",
			backend: attempt.BackendPodman,
			stdout: `{"version":{"Version":"5.2.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.8.0",` +
				`"cgroupVersion":"v1","security":{"rootless":true,"seccompEnabled":true}}}`,
		},
		{
			name:    "podman seccomp disabled",
			backend: attempt.BackendPodman,
			stdout: `{"version":{"Version":"5.2.0"},"host":{"os":"linux","arch":"amd64","kernel":"6.8.0",` +
				`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":false}}}`,
		},
		{
			name:    "podman non-linux os",
			backend: attempt.BackendPodman,
			stdout: `{"version":{"Version":"5.2.0"},"host":{"os":"darwin","arch":"arm64","kernel":"24.0",` +
				`"cgroupVersion":"v2","security":{"rootless":true,"seccompEnabled":true}}}`,
		},
		{
			name:    "docker cgroups v1",
			backend: attempt.BackendDocker,
			stdout: `{"ServerVersion":"27.3.1","KernelVersion":"6.8.0","OSType":"linux","Architecture":"x86_64",` +
				`"CgroupVersion":"1","SwapLimit":true,"SecurityOptions":["name=seccomp,profile=builtin"]}`,
		},
		{
			name:    "docker seccomp unconfined",
			backend: attempt.BackendDocker,
			stdout: `{"ServerVersion":"27.3.1","KernelVersion":"6.8.0","OSType":"linux","Architecture":"x86_64",` +
				`"CgroupVersion":"2","SwapLimit":true,"SecurityOptions":["name=seccomp,profile=unconfined"]}`,
		},
		{
			name:    "docker seccomp missing",
			backend: attempt.BackendDocker,
			stdout: `{"ServerVersion":"27.3.1","KernelVersion":"6.8.0","OSType":"linux","Architecture":"x86_64",` +
				`"CgroupVersion":"2","SwapLimit":true,"SecurityOptions":["name=apparmor"]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertUnqualifiedProfile(t, tc.name, tc.backend, tc.stdout)
		})
	}
}

func attestedDockerAdapter(t *testing.T, runner *fakeRunner) *oci.Adapter {
	t.Helper()
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendDocker)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendDocker); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	return adapter
}

func attestedPodmanAdapter(t *testing.T, runner *fakeRunner) *oci.Adapter {
	t.Helper()
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	return adapter
}

func assertMissingImageRun(t *testing.T) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "run":
				return oci.RawProcessOutput{
					ExitCode: 125,
					Stderr:   "Unable to find image 'alpine@sha256:0123...' locally",
				}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 0}, nil
			default:
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			}
		},
	}
	adapter := attestedPodmanAdapter(t, runner)
	_, err := adapter.RunWorker(context.Background(), validWorkerSpec(t))
	if !errors.Is(err, attempt.ErrImageNotPresent) {
		t.Fatalf("RunWorker err = %v, want %v", err, attempt.ErrImageNotPresent)
	}
}

func assertStderrDoesNotSpoofBackendLoss(t *testing.T) {
	t.Helper()
	var sawInspect bool
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "run":
				return oci.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "wget: can't connect to remote host: connection refused",
				}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				sawInspect = true
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such container"}, nil
			default:
				return oci.RawProcessOutput{}, nil
			}
		},
	}
	adapter := attestedPodmanAdapter(t, runner)
	outcome, err := adapter.RunWorker(context.Background(), validWorkerSpec(t))
	if err != nil {
		t.Fatalf("RunWorker unexpected err: %v", err)
	}
	if outcome.ExitCode != 1 || !outcome.CleanedUp || !sawInspect {
		t.Fatalf("outcome=%+v sawInspect=%v, want ExitCode=1 CleanedUp=true sawInspect=true", outcome, sawInspect)
	}
}

func TestFinalizeAttemptImageNotPresentAndStderrSpoofing(t *testing.T) {
	t.Parallel()
	t.Run("oci exit 125 missing image returns ErrImageNotPresent", func(t *testing.T) {
		t.Parallel()
		assertMissingImageRun(t)
	})
	t.Run("container exit 1 with connection refused stderr does not spoof backend loss", func(t *testing.T) {
		t.Parallel()
		assertStderrDoesNotSpoofBackendLoss(t)
	})
}

func assertBuildHostCLIEnvCases(t *testing.T) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "docker.sock")
	t.Setenv("HOME", "/home/test")
	t.Setenv("DOCKER_HOST", "unix://"+sock)
	env, err := oci.BuildHostCLIEnv(platform.SnapshotBootEnvironment("HOME", "DOCKER_HOST"))
	if err != nil || len(env) < 3 {
		t.Fatalf("BuildHostCLIEnv valid = (%+v, %v), want >=3 entries and nil err", env, err)
	}
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:2375")
	if _, err = oci.BuildHostCLIEnv(platform.SnapshotBootEnvironment("DOCKER_HOST")); err == nil {
		t.Fatal("BuildHostCLIEnv accepted tcp:// DOCKER_HOST, want error")
	}
}

func assertWritableBinaryRejected(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	binPath := filepath.Join(dir, "docker")
	if err := os.WriteFile(binPath, []byte("#!/bin/sh\n"), 0o777); err != nil {
		t.Fatalf("write binary: %v", err)
	}
	if err := os.Chmod(binPath, 0o777); err != nil {
		t.Fatalf("chmod binary: %v", err)
	}
	if _, ok := oci.ResolveTrustedBinary("docker", []string{dir}); ok {
		t.Fatal("ResolveTrustedBinary accepted world-writable binary, want false")
	}
}

func assertVerifyRemovedFailsOnNonNotFound(t *testing.T) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if req.Args[0] == "info" {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			}
			return oci.RawProcessOutput{ExitCode: 1, Stderr: "permission denied"}, nil
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), ""); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	removed, verifyErr := adapter.VerifyRemoved(context.Background(), validSpec().AttemptID)
	if removed || verifyErr == nil {
		t.Fatalf("VerifyRemoved = (%v, %v), want (false, non-nil error)", removed, verifyErr)
	}
}

func resolveWorkBinaries(t *testing.T) (chownPath, findPath string) {
	t.Helper()
	chownPath, ok := oci.ResolveTrustedBinary("chown", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted chown binary found")
	}
	findPath, ok = oci.ResolveTrustedBinary("find", oci.DefaultTrustedDirs())
	if !ok {
		t.Fatal("no trusted find binary found")
	}
	return chownPath, findPath
}

func TestWorkHandoverReclaimArgv(t *testing.T) {
	t.Parallel()
	chownPath, findPath := resolveWorkBinaries(t)
	work := filepath.Join(resolvedTempDir(t), "work")
	if err := os.MkdirAll(work, 0o700); err != nil {
		t.Fatal(err)
	}
	handover, reclaim := assertWorkArgvs(t, chownPath, work)
	expectedInspect := wantInspectionArgv(findPath, work)
	runner := &fakeRunner{}
	runner.runFn = workRunnerFunc()
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.Attest(t.Context(), attempt.BackendPodman); err != nil {
		t.Fatal(err)
	}
	if err = assertWorkAdapterCalls(t.Context(), adapter, work); err != nil {
		t.Fatal(err)
	}
	assertWorkUnshareCalls(t, runner, [][]string{handover, expectedInspect, reclaim})
	runner.runFn = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		if req.Args[0] == "info" {
			return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		}
		return oci.RawProcessOutput{ExitCode: 1}, nil
	}
	if err = adapter.HandOverWork(t.Context(), work); err == nil {
		t.Fatal("HandOverWork failure succeeded")
	}
}

func assertWorkArgvs(t *testing.T, chownPath, work string) (handover, reclaim []string) {
	t.Helper()
	handover, err := oci.HandOverWorkArgv(chownPath, work)
	if err != nil {
		t.Fatalf("HandOverWorkArgv: %v", err)
	}
	wantHandover := []string{"unshare", chownPath, "-R", "-h", "-P", "65532:65532", work}
	if !slices.Equal(handover, wantHandover) {
		t.Fatalf("work hand-over argv = %q, want %q", handover, wantHandover)
	}
	reclaim, err = oci.ReclaimWorkArgv(chownPath, work)
	if err != nil {
		t.Fatalf("ReclaimWorkArgv: %v", err)
	}
	wantReclaim := []string{"unshare", chownPath, "-R", "-h", "-P", "0:0", work}
	if !slices.Equal(reclaim, wantReclaim) {
		t.Fatalf("work reclaim argv = %q, want %q", reclaim, wantReclaim)
	}
	if _, err = oci.HandOverWorkArgv(chownPath, "relative/work"); !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("relative work error = %v, want ErrMountRefused", err)
	}
	if _, err = oci.ReclaimWorkArgv("relative/chown", work); !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("relative chown error = %v, want ErrMountRefused", err)
	}
	return handover, reclaim
}

func workRunnerFunc() func(context.Context, oci.ProcessRequest) (oci.RawProcessOutput, error) {
	return func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		switch req.Args[0] {
		case "info":
			return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		case "unshare":
			if len(req.Args) > 3 && req.Args[3] == "-xdev" {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: "end\x00"}, nil
			}
			return oci.RawProcessOutput{ExitCode: 0}, nil
		case "rm":
			return oci.RawProcessOutput{ExitCode: 0}, nil
		case "inspect":
			return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
		default:
			return oci.RawProcessOutput{ExitCode: 1}, nil
		}
	}
}

func assertWorkAdapterCalls(ctx context.Context, adapter *oci.Adapter, work string) error {
	if err := adapter.HandOverWork(ctx, work); err != nil {
		return err
	}
	// The worker can open its mount to every user.
	if err := os.Chmod(work, 0o777); err != nil {
		return err
	}
	report, err := adapter.InspectWorkOwnership(ctx, work)
	if err != nil || report.DaemonOwned {
		return errors.New("inspect work ownership failed")
	}
	if reclaimErr := adapter.ReclaimWork(ctx, work); reclaimErr != nil {
		return reclaimErr
	}
	info, err := os.Lstat(work)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != 0o700 {
		return fmt.Errorf("reclaimed work mode = %v, want 0700", info.Mode())
	}
	return adapter.ReclaimAttempt(ctx, testAttemptID)
}

func assertWorkUnshareCalls(t *testing.T, runner *fakeRunner, wantCalls [][]string) {
	t.Helper()
	var unshareCalls [][]string
	var reclaimAttemptCall []string
	for _, call := range runner.calls {
		if len(call.Args) > 0 && call.Args[0] == "unshare" {
			unshareCalls = append(unshareCalls, call.Args)
		}
		if len(call.Args) > 1 && call.Args[0] == "rm" && call.Args[1] == "--force" {
			reclaimAttemptCall = call.Args
		}
	}
	if len(unshareCalls) != len(wantCalls) {
		t.Fatalf("unshare calls = %q, want %q", unshareCalls, wantCalls)
	}
	for index := range wantCalls {
		if !slices.Equal(unshareCalls[index], wantCalls[index]) {
			t.Fatalf("unshare call %d = %q, want %q", index, unshareCalls[index], wantCalls[index])
		}
	}
	wantReclaimAttempt := []string{"rm", "--force", "--ignore", "exaix-attempt-" + testAttemptID}
	if !slices.Equal(reclaimAttemptCall, wantReclaimAttempt) {
		t.Fatalf("ReclaimAttempt argv = %q, want %q", reclaimAttemptCall, wantReclaimAttempt)
	}
}

func TestBuildHostCLIEnvAndWritableBinaryRejection(t *testing.T) {
	t.Run("BuildHostCLIEnv accepts valid unix socket and rejects tcp", assertBuildHostCLIEnvCases)
	t.Run("ResolveTrustedBinary rejects group/world writable binary", assertWritableBinaryRejected)
	t.Run("VerifyRemoved fails closed on non-not-found inspect stderr", assertVerifyRemovedFailsOnNonNotFound)
}

//nolint:gocognit,gocyclo // The test checks rm, verify and refusal paths.
func TestReclaimAttemptRemovesAndVerifies(t *testing.T) {
	t.Run("removes and verifies missing container", func(t *testing.T) {
		runner := &fakeRunner{}
		runner.runFn = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			default:
				return oci.RawProcessOutput{ExitCode: 1}, nil
			}
		}
		adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = adapter.Attest(t.Context(), attempt.BackendPodman); err != nil {
			t.Fatal(err)
		}
		if err = adapter.ReclaimAttempt(t.Context(), testAttemptID); err != nil {
			t.Fatalf("ReclaimAttempt: %v", err)
		}
		var rmArgs, inspectArgs []string
		rmSeen := false
		for _, call := range runner.calls {
			switch call.Args[0] {
			case "rm":
				rmArgs = call.Args
				rmSeen = true
			case "inspect":
				if rmSeen {
					inspectArgs = call.Args
				}
			}
		}
		wantRM := []string{"rm", "--force", "--ignore", "exaix-attempt-" + testAttemptID}
		wantInspect := []string{"inspect", "exaix-attempt-" + testAttemptID}
		if !slices.Equal(rmArgs, wantRM) || !slices.Equal(inspectArgs, wantInspect) {
			t.Fatalf("rm=%q inspect=%q, want %q %q", rmArgs, inspectArgs, wantRM, wantInspect)
		}
	})
	t.Run("refuses failed rm and unremoved container", func(t *testing.T) {
		for name, verifyExit := range map[string]int{"rm failed": 0, "container remains": 0} {
			t.Run(name, func(t *testing.T) {
				runner := &fakeRunner{}
				runner.runFn = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
					switch req.Args[0] {
					case "info":
						return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
					case "rm":
						if name == "rm failed" {
							return oci.RawProcessOutput{ExitCode: 1}, nil
						}
						return oci.RawProcessOutput{ExitCode: 0}, nil
					case "inspect":
						_ = verifyExit
						return oci.RawProcessOutput{ExitCode: 0}, nil
					default:
						return oci.RawProcessOutput{ExitCode: 1}, nil
					}
				}
				adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
				if err != nil {
					t.Fatal(err)
				}
				if _, err = adapter.Attest(t.Context(), attempt.BackendPodman); err != nil {
					t.Fatal(err)
				}
				if err = adapter.ReclaimAttempt(t.Context(), testAttemptID); err == nil {
					t.Fatalf("%s succeeded", name)
				}
			})
		}
	})
	t.Run("refuses invalid attempt id before backend calls", func(t *testing.T) {
		runner := &fakeRunner{}
		adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
		if err != nil {
			t.Fatal(err)
		}
		if err = adapter.ReclaimAttempt(t.Context(), "not-a-uuid"); err == nil {
			t.Fatal("invalid attempt ID accepted")
		}
		if len(runner.calls) != 0 {
			t.Fatalf("backend calls = %v", runner.calls)
		}
	})
}
