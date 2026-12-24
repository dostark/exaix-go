package oci_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/hostexec"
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

type runReadyFunc func(context.Context, l1.ProcessRequest, string, func()) (l1.RawProcessOutput, error)

type fakeRunner struct {
	runFn      func(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error)
	runReadyFn runReadyFunc
	calls      []l1.ProcessRequest
}

func (f *fakeRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	f.calls = append(f.calls, req)
	if f.runFn != nil {
		return f.runFn(ctx, req)
	}
	return l1.RawProcessOutput{}, nil
}

func (f *fakeRunner) RunUntilReady(
	ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
) (l1.RawProcessOutput, error) {
	f.calls = append(f.calls, req)
	if f.runReadyFn != nil {
		return f.runReadyFn(ctx, req, readyLine, onReady)
	}
	if f.runFn != nil {
		return f.runFn(ctx, req)
	}
	return l1.RawProcessOutput{}, nil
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
	t *testing.T, runFn func(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error),
) attempt.ProfileAttestation {
	t.Helper()
	adapter, err := oci.NewAdapter(&fakeRunner{runFn: runFn}, attempt.BackendAuto)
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
		prof := attestWithRunner(t, func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			if req.Executable == "podman" {
				return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			}
			return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
		})
		if !prof.Qualified || prof.Backend != attempt.BackendPodman ||
			prof.ProfileClass != attempt.ProfileClassLinuxRootless {
			t.Fatalf("got profile %+v, want qualified podman rootless", prof)
		}
	})

	t.Run("auto falls back to docker when podman absent", func(t *testing.T) {
		t.Parallel()
		prof := attestWithRunner(t, func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			if req.Executable == "podman" {
				return l1.RawProcessOutput{}, l1.ErrUnknownExecutable
			}
			return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
		})
		if !prof.Qualified || prof.Backend != attempt.BackendDocker ||
			prof.ProfileClass != attempt.ProfileClassLinuxRootful || !prof.SwapLimit || !prof.CgroupsV2 {
			t.Fatalf("got profile %+v, want qualified docker rootful with SwapLimit/CgroupsV2", prof)
		}
	})

	t.Run("fails closed when neither backend responds", func(t *testing.T) {
		t.Parallel()
		prof := attestWithRunner(t, func(_ context.Context, _ l1.ProcessRequest) (l1.RawProcessOutput, error) {
			return l1.RawProcessOutput{}, errors.New("unreachable")
		})
		if prof.Qualified || !slices.Contains(prof.Reasons, attempt.ReasonUnqualifiedBackend) {
			t.Fatalf("got profile %+v, want unqualified_backend", prof)
		}
	})
}

func TestBuildRunArgsEnforcesSEC04Flags(t *testing.T) {
	t.Parallel()
	args, err := oci.BuildRunArgs(validSpec(), attempt.BackendPodman, true)
	if err != nil {
		t.Fatalf("BuildRunArgs: %v", err)
	}
	required := []string{
		"run", "--pull=never", "--rm=false", "--init", "--ipc=none",
		"--read-only", podmanNoReadOnlyTmpfs, "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
		"--network=none", "--user", attempt.AttemptContainerUser,
		"--pids-limit=64", "--memory=256m", "--memory-swap=256m", "--cpus=1.0",
		"--ulimit", "nofile=256:256",
		"--tmpfs", "/tmp:rw,noexec,nosuid,nodev,size=64m",
		"--workdir", "/tmp",
		"--env", "PATH=/usr/bin:/bin", "--env", "HOME=/tmp",
		testImage,
	}
	for _, flag := range required {
		if !slices.Contains(args, flag) {
			t.Errorf("missing required flag %q in %v", flag, args)
		}
	}
	for _, arg := range args {
		if arg == "-v" || strings.HasPrefix(arg, "--volume") || strings.HasPrefix(arg, "--mount") || arg == "-e" {
			t.Errorf("forbidden mount or passthrough env flag %q in %v", arg, args)
		}
	}
}

// podmanNoReadOnlyTmpfs stops Podman from mounting writable tmpfs on /run, /var/tmp and /dev/shm under --read-only.
const podmanNoReadOnlyTmpfs = "--read-only-tmpfs=false"

func TestBuildRunArgsDisablesPodmanReadOnlyTmpfs(t *testing.T) {
	t.Parallel()
	podman, err := oci.BuildRunArgs(validSpec(), attempt.BackendPodman, true)
	if err != nil || !slices.Contains(podman, podmanNoReadOnlyTmpfs) {
		t.Fatalf("podman argv = %v, %v, want %s", podman, err, podmanNoReadOnlyTmpfs)
	}
	docker, err := oci.BuildRunArgs(validSpec(), attempt.BackendDocker, true)
	hasTmpfsFlag := func(arg string) bool { return strings.HasPrefix(arg, "--read-only-tmpfs") }
	if err != nil || slices.ContainsFunc(docker, hasTmpfsFlag) {
		t.Fatalf("docker argv = %v, %v, want no --read-only-tmpfs flag", docker, err)
	}
}

func TestBuildRunArgsStaysMountFreeForQualify(t *testing.T) {
	t.Parallel()
	args, err := oci.BuildRunArgs(validSpec(), attempt.BackendPodman, true)
	if err != nil {
		t.Fatalf("BuildRunArgs: %v", err)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--mount") || strings.HasPrefix(arg, "--env-file") ||
			strings.HasPrefix(arg, "--userns") || strings.HasPrefix(arg, "EXA_") {
			t.Fatalf("qualification argv carries worker flag %q in %v", arg, args)
		}
	}
}

func TestBuildRunArgsRejectsHostileSpec(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		mutate func(*attempt.AttemptSpec)
	}{
		{name: "non-UUIDv4 attempt id", mutate: func(s *attempt.AttemptSpec) { s.AttemptID = "--privileged" }},
		{name: "tmpfs option injection", mutate: func(s *attempt.AttemptSpec) { s.ScratchLimit = "64m,exec,suid" }},
		{name: "zero pids limit", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = 0 }},
		{name: "excessive pids limit", mutate: func(s *attempt.AttemptSpec) { s.PIDsLimit = 99999 }},
		{name: "invalid memory limit", mutate: func(s *attempt.AttemptSpec) { s.MemoryLimit = "256m --privileged" }},
		{name: "invalid cpus limit", mutate: func(s *attempt.AttemptSpec) { s.CPUsLimit = "0" }},
		{name: "invalid nofile limit", mutate: func(s *attempt.AttemptSpec) { s.NofileLimit = "512:256" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			spec := validSpec()
			tc.mutate(&spec)
			if _, err := oci.BuildRunArgs(spec, attempt.BackendPodman, true); err == nil {
				t.Fatalf("BuildRunArgs accepted hostile spec (%s)", tc.name)
			}
		})
	}
}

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
	runner.runFn = func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
		if len(req.Args) > 0 && req.Args[0] == "info" {
			return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		}
		if len(req.Args) > 3 && req.Args[0] == "unshare" && req.Args[3] == "-xdev" {
			return l1.RawProcessOutput{ExitCode: 0, Stdout: "0\x00f\x00daemon-owned\x00"}, nil
		}
		return l1.RawProcessOutput{ExitCode: 0}, nil
	}
	adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
	wantInspect := []string{"unshare", findPath, staging, "-xdev", "-mindepth", "1", "-printf", "%U\\0%y\\0%P\\0"}
	if !slices.Equal(inspect, wantInspect) {
		t.Fatalf("inspection argv = %q, want %q", inspect, wantInspect)
	}
	return handover, reclaim, inspect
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
	report, reportErr := oci.ParseStagingOwnershipOutput(
		[]byte("0\x00f\x00daemon-owned\x0065532\x00f\x00worker-file\x00"), 1000,
	)
	if reportErr != nil || report.HostUID != 1000 || report.Entries != 2 || report.DaemonOwned != 1 {
		t.Fatalf("parsed ownership report = %+v, %v", report, reportErr)
	}
	for name, output := range map[string][]byte{
		"truncated":          []byte("0\x00f"),
		"invalid uid":        []byte("not-a-uid\x00f\x00path\x00"),
		"missing terminator": []byte("0\x00f\x00path"),
	} {
		_, parseErr := oci.ParseStagingOwnershipOutput(output, 1000)
		if !errors.Is(parseErr, oci.ErrStagingInspection) {
			t.Fatalf("%s parse error = %v, want ErrStagingInspection", name, parseErr)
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
		{"reclaim", func() error { return adapter.ReclaimStaging(t.Context(), staging) }},
	} {
		if err := check.run(); err != nil {
			t.Fatalf("%s: %v", check.name, err)
		}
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
	inner       oci.ReadyProcessRunner
	mu          sync.Mutex
	calls       []l1.ProcessRequest
	failUnshare bool
}

func (r *recordingRunner) Run(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	fail := r.failUnshare && len(req.Args) > 0 && req.Args[0] == "unshare"
	r.mu.Unlock()
	if fail {
		return l1.RawProcessOutput{}, errors.New("unshare failed")
	}
	return r.inner.Run(ctx, req)
}

func (r *recordingRunner) RunUntilReady(
	ctx context.Context, req l1.ProcessRequest, readyLine string, onReady func(),
) (l1.RawProcessOutput, error) {
	return r.inner.RunUntilReady(ctx, req, readyLine, onReady)
}

func (r *recordingRunner) snapshot() []l1.ProcessRequest {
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
	inner     oci.ReadyProcessRunner
	env       []l1.ProcessEnvironment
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
	inner, err := hostexec.NewRunner(
		l1.ProcessPolicy{Approved: []string{string(attempt.BackendPodman)}},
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
	recording := &recordingRunner{inner: inner}
	adapter, err := oci.NewAdapter(recording, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	adapter.SetHostEnv(env)
	profile, attestErr := adapter.Attest(t.Context(), attempt.BackendPodman)
	if attestErr != nil || !profile.Qualified || profile.ProfileClass != attempt.ProfileClassLinuxRootless {
		t.Skipf("rootless podman unavailable: profile=%+v err=%v", profile, attestErr)
	}
	if !podmanUnshareAvailable(t, inner, env) {
		t.Skip("rootless podman unshare unavailable")
	}
	return &livePodmanHarness{
		adapter: adapter, runner: recording, inner: inner, env: env,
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
	if report.Entries != 3 || report.DaemonOwned != 1 {
		t.Fatalf("report = %+v, want 3 entries with 1 daemon-owned", report)
	}
}

func podmanUnshareAvailable(t *testing.T, runner oci.ReadyProcessRunner, env []l1.ProcessEnvironment) bool {
	t.Helper()
	out, err := runner.Run(t.Context(), l1.ProcessRequest{
		Executable: string(attempt.BackendPodman), Args: []string{"unshare", "true"},
		Environment: env, MaxOutputBytes: l1.MaxProcessOutputBytes, Timeout: attempt.DefaultCleanupTimeout,
	})
	return err == nil && out.ExitCode == 0
}

func runPodmanChown(
	t *testing.T, runner oci.ReadyProcessRunner, env []l1.ProcessEnvironment,
	chownPath, target string, args ...string,
) {
	t.Helper()
	argv := append([]string{"unshare", chownPath}, args...)
	argv = append(argv, target)
	out, err := runner.Run(t.Context(), l1.ProcessRequest{
		Executable: string(attempt.BackendPodman), Args: argv,
		Environment: env, MaxOutputBytes: l1.MaxProcessOutputBytes, Timeout: attempt.DefaultCleanupTimeout,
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
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			if len(req.Args) == 0 {
				return l1.RawProcessOutput{}, nil
			}
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				return l1.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			default:
				return l1.RawProcessOutput{ExitCode: 1, Stdout: "hello", Stderr: "denied"}, nil
			}
		},
	}
}

func TestAdapterRunAttemptMapsExitAndOutput(t *testing.T) {
	t.Parallel()
	runner := podmanCleanupRunner()
	adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	outcome, err := adapter.RunAttempt(context.Background(), validSpec())
	if err != nil {
		t.Fatalf("RunAttempt: %v", err)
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

func TestRunCancelProbeWaitsForReadyLineAndCleansUp(t *testing.T) {
	t.Parallel()
	var sawRM, sawInspect, rmCtxActive bool
	runner := &fakeRunner{
		runFn: func(ctx context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				sawRM = true
				rmCtxActive = ctx.Err() == nil
				return l1.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				sawInspect = true
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such container"}, nil
			default:
				return l1.RawProcessOutput{}, nil
			}
		},
		runReadyFn: func(
			ctx context.Context, _ l1.ProcessRequest, readyLine string, onReady func(),
		) (l1.RawProcessOutput, error) {
			if readyLine != attempt.CancelProbeReadyLine {
				t.Errorf("readyLine = %q, want %q", readyLine, attempt.CancelProbeReadyLine)
			}
			onReady()
			if ctx.Err() == nil {
				t.Error("expected probe context to be canceled by onReady")
			}
			return l1.RawProcessOutput{ExitCode: -1, Stdout: readyLine + "\n"}, context.Canceled
		},
	}
	adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	outcome, err := adapter.RunCancelProbe(context.Background(), validSpec(), attempt.CancelProbeReadyLine)
	if err != nil {
		t.Fatalf("RunCancelProbe unexpected err: %v", err)
	}
	if outcome.Category != attempt.OutcomeCanceled || !outcome.CleanedUp || outcome.Quarantined {
		t.Fatalf("got outcome %+v, want canceled+cleaned", outcome)
	}
	if !sawRM || !rmCtxActive || !sawInspect {
		t.Fatalf("sawRM=%v rmCtxActive=%v sawInspect=%v, want all true", sawRM, rmCtxActive, sawInspect)
	}
}

func TestRunAttemptQuarantinesWhenRemovalUnverified(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
			case "rm":
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "device busy"}, nil
			case "inspect":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: `[{"Id":"still-there"}]`}, nil
			default:
				return l1.RawProcessOutput{ExitCode: 0, Stdout: "ok"}, nil
			}
		},
	}
	adapter, err := oci.NewAdapter(runner, attempt.BackendDocker)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendDocker); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	outcome, err := adapter.RunAttempt(context.Background(), validSpec())
	if err != nil {
		t.Fatalf("RunAttempt unexpected err: %v", err)
	}
	if !outcome.Quarantined || outcome.CleanedUp || outcome.Category != attempt.OutcomeQuarantined {
		t.Fatalf("got outcome %+v, want quarantined and CleanedUp=false", outcome)
	}
}

func TestRunAttemptFailsClosedOnBackendLoss(t *testing.T) {
	t.Parallel()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
			case "run":
				return l1.RawProcessOutput{
					ExitCode: 125,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			case "rm":
				return l1.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			default:
				return l1.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "Cannot connect to the Docker daemon at unix:///var/run/docker.sock.",
				}, nil
			}
		},
	}
	adapter, err := oci.NewAdapter(runner, attempt.BackendDocker)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendDocker); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	_, err = adapter.RunAttempt(context.Background(), validSpec())
	if !errors.Is(err, attempt.ErrBackendUnqualified) {
		t.Fatalf("RunAttempt err = %v, want %v", err, attempt.ErrBackendUnqualified)
	}
}

func assertUnqualifiedProfile(t *testing.T, name string, backend attempt.BackendKind, stdout string) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, _ l1.ProcessRequest) (l1.RawProcessOutput, error) {
			return l1.RawProcessOutput{ExitCode: 0, Stdout: stdout}, nil
		},
	}
	adapter, err := oci.NewAdapter(runner, backend)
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
	adapter, err := oci.NewAdapter(runner, attempt.BackendDocker)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendDocker); err != nil {
		t.Fatalf("Attest: %v", err)
	}
	return adapter
}

func assertMissingImageRun(t *testing.T) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
			case "run":
				return l1.RawProcessOutput{
					ExitCode: 125,
					Stderr:   "Unable to find image 'alpine@sha256:0123...' locally",
				}, nil
			case "rm":
				return l1.RawProcessOutput{ExitCode: 0}, nil
			default:
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			}
		},
	}
	adapter := attestedDockerAdapter(t, runner)
	if _, err := adapter.RunAttempt(context.Background(), validSpec()); !errors.Is(err, attempt.ErrImageNotPresent) {
		t.Fatalf("RunAttempt err = %v, want %v", err, attempt.ErrImageNotPresent)
	}
}

func assertStderrDoesNotSpoofBackendLoss(t *testing.T) {
	t.Helper()
	var sawInspect bool
	runner := &fakeRunner{
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
			case "run":
				return l1.RawProcessOutput{
					ExitCode: 1,
					Stderr:   "wget: can't connect to remote host: connection refused",
				}, nil
			case "rm":
				return l1.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				sawInspect = true
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such container"}, nil
			default:
				return l1.RawProcessOutput{}, nil
			}
		},
	}
	adapter := attestedDockerAdapter(t, runner)
	outcome, err := adapter.RunAttempt(context.Background(), validSpec())
	if err != nil {
		t.Fatalf("RunAttempt unexpected err: %v", err)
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
		runFn: func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			if req.Args[0] == "info" {
				return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			}
			return l1.RawProcessOutput{ExitCode: 1, Stderr: "permission denied"}, nil
		},
	}
	adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
	expectedInspect := []string{
		"unshare", findPath, work, "-xdev", "-mindepth", "1", "-printf", "%U\\0%y\\0%P\\0",
	}
	runner := &fakeRunner{}
	runner.runFn = workRunnerFunc()
	adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
	runner.runFn = func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
		if req.Args[0] == "info" {
			return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		}
		return l1.RawProcessOutput{ExitCode: 1}, nil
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

func workRunnerFunc() func(context.Context, l1.ProcessRequest) (l1.RawProcessOutput, error) {
	return func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
		switch req.Args[0] {
		case "info":
			return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		case "unshare":
			if len(req.Args) > 3 && req.Args[3] == "-xdev" {
				return l1.RawProcessOutput{ExitCode: 0, Stdout: "65532\x00f\x00worker.txt\x00"}, nil
			}
			return l1.RawProcessOutput{ExitCode: 0}, nil
		case "rm":
			return l1.RawProcessOutput{ExitCode: 0}, nil
		case "inspect":
			return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
		default:
			return l1.RawProcessOutput{ExitCode: 1}, nil
		}
	}
}

func assertWorkAdapterCalls(ctx context.Context, adapter *oci.Adapter, work string) error {
	if err := adapter.HandOverWork(ctx, work); err != nil {
		return err
	}
	report, err := adapter.InspectWorkOwnership(ctx, work)
	if err != nil || report.DaemonOwned != 0 || report.Entries != 1 {
		return errors.New("inspect work ownership failed")
	}
	if err := adapter.ReclaimWork(ctx, work); err != nil {
		return err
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
		runner.runFn = func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
			switch req.Args[0] {
			case "info":
				return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "rm":
				return l1.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				return l1.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			default:
				return l1.RawProcessOutput{ExitCode: 1}, nil
			}
		}
		adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
				runner.runFn = func(_ context.Context, req l1.ProcessRequest) (l1.RawProcessOutput, error) {
					switch req.Args[0] {
					case "info":
						return l1.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
					case "rm":
						if name == "rm failed" {
							return l1.RawProcessOutput{ExitCode: 1}, nil
						}
						return l1.RawProcessOutput{ExitCode: 0}, nil
					case "inspect":
						_ = verifyExit
						return l1.RawProcessOutput{ExitCode: 0}, nil
					default:
						return l1.RawProcessOutput{ExitCode: 1}, nil
					}
				}
				adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
		adapter, err := oci.NewAdapter(runner, attempt.BackendPodman)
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
