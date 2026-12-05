package oci_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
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

func TestBuildHostCLIEnvAndWritableBinaryRejection(t *testing.T) {
	t.Run("BuildHostCLIEnv accepts valid unix socket and rejects tcp", assertBuildHostCLIEnvCases)
	t.Run("ResolveTrustedBinary rejects group/world writable binary", assertWritableBinaryRejected)
	t.Run("VerifyRemoved fails closed on non-not-found inspect stderr", assertVerifyRemovedFailsOnNonNotFound)
}
