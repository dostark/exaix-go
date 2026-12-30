//go:build linux

package oci_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	commandTestID        = "22222222-3333-4444-8555-666666666666"
	commandTestMemory    = "2g"
	commandTestCPUs      = "2.0"
	commandTestTmpfs     = "256m"
	commandTestWorkLimit = "1m"
	commandTestMaxOutput = 1 << 20
	commandExcerptBytes  = 48 << 10
)

func commandRunConfig() schemas.RunCommandConfig {
	return schemas.RunCommandConfig{
		Enabled:        true,
		Image:          testImage,
		TimeoutMS:      120000,
		StallTimeoutMS: 30000,
		MaxOutputBytes: commandTestMaxOutput,
		MemoryLimit:    commandTestMemory,
		CPULimit:       commandTestCPUs,
		PIDsLimit:      64,
		TmpfsLimit:     commandTestTmpfs,
		WorkDiskLimit:  commandTestWorkLimit,
	}
}

func newCommandSpec(t *testing.T) oci.CommandRunSpec {
	t.Helper()
	work := resolvedTempDir(t)
	deps := resolvedTempDir(t)
	return oci.CommandRunSpec{
		CommandID: commandTestID,
		Command:   []string{"go", "test", "./..."},
		WorkRoot:  work,
		WorkDir:   work,
		DepsRoot:  deps,
		DepsDir:   deps,
		Config:    commandRunConfig(),
	}
}

func newCommandRunner(
	t *testing.T, onRun func(req oci.ProcessRequest),
) (*fakeRunner, *oci.Adapter) {
	t.Helper()
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if len(req.Args) == 0 {
				return oci.RawProcessOutput{}, nil
			}
			switch req.Args[0] {
			case "info":
				return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
			case "run":
				if onRun != nil {
					onRun(req)
				}
				return oci.RawProcessOutput{ExitCode: 0, Stdout: "ok"}, nil
			case "rm":
				return oci.RawProcessOutput{ExitCode: 0}, nil
			case "inspect":
				return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
			default:
				return oci.RawProcessOutput{}, errors.New("unexpected podman subcommand")
			}
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	return runner, adapter
}

func runCall(t *testing.T, runner *fakeRunner) oci.ProcessRequest {
	t.Helper()
	for _, call := range runner.calls {
		if len(call.Args) > 0 && call.Args[0] == "run" {
			return call
		}
	}
	t.Fatal("no podman run call recorded")
	return oci.ProcessRequest{}
}

func flagArgValues(args []string, flag string) []string {
	var values []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			values = append(values, args[i+1])
		}
	}
	return values
}

func TestRunCommandArgsIsolateWorkerSecretsAndSetOfflineEnv(t *testing.T) {
	spec := newCommandSpec(t)
	runner, adapter := newCommandRunner(t, nil)
	var logs bytes.Buffer
	adapter.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))

	result, err := adapter.RunCommand(t.Context(), spec)
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if result.ExitCode != 0 || result.Stdout != "ok" {
		t.Fatalf("result = %+v, want exit 0 stdout ok", result)
	}
	call := runCall(t, runner)
	assertCommandProcessLimits(t, call)
	assertCommandIsolationArgs(t, spec, call.Args)
	assertCommandLogs(t, logs.String(), spec)
}

func assertCommandProcessLimits(t *testing.T, call oci.ProcessRequest) {
	t.Helper()
	if call.Timeout != 120*time.Second || call.StallTimeout != 30*time.Second ||
		call.MaxOutputBytes != commandTestMaxOutput || call.ExcerptBytes != commandExcerptBytes {
		t.Fatalf("process request limits = timeout %v stall %v output %d excerpt %d",
			call.Timeout, call.StallTimeout, call.MaxOutputBytes, call.ExcerptBytes)
	}
}

func assertCommandIsolationArgs(t *testing.T, spec oci.CommandRunSpec, args []string) {
	t.Helper()
	assertCommandRequiredFlags(t, args)
	assertCommandExpectedValues(t, spec, args)
	assertCommandForbiddenValues(t, args)
	if tail := args[len(args)-4:]; !slices.Equal(tail, append([]string{testImage}, spec.Command...)) {
		t.Errorf("argv tail = %q, want image and explicit command", tail)
	}
}

func assertCommandRequiredFlags(t *testing.T, args []string) {
	t.Helper()
	for _, want := range []string{
		"--network=none", "--read-only", podmanNoReadOnlyTmpfsFlag,
		"--cap-drop=ALL", "--security-opt=no-new-privileges:true", "--pull=never", "--ipc=none",
		"--user", attempt.AttemptContainerUser, "--workdir", "/work",
	} {
		if !slices.Contains(args, want) {
			t.Errorf("missing flag %q in %q", want, args)
		}
	}
}

func assertCommandExpectedValues(t *testing.T, spec oci.CommandRunSpec, args []string) {
	t.Helper()
	if got := flagArgValues(args, "--name"); !slices.Equal(got, []string{"exaix-command-" + commandTestID}) {
		t.Fatalf("container name flags = %q, want exaix-command-<id>", got)
	}
	if got := flagArgValues(args, "--tmpfs"); !slices.Equal(got, []string{"/tmp:rw,exec,nosuid,nodev,size=256m"}) {
		t.Fatalf("tmpfs flags = %q, want exec-capable bounded tmpfs", got)
	}
	wantEnv := []string{
		"HOME=/tmp", "TMPDIR=/tmp", "GOPROXY=off", "GOSUMDB=off",
		"GOPATH=/deps/go", "GOMODCACHE=/deps/go/modcache", "GOCACHE=/tmp/go-build-cache",
		"GOTMPDIR=/tmp", "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off",
		"GOFLAGS=-mod=readonly", "GOVCS=*:off",
		"npm_config_offline=true", "npm_config_ignore_scripts=true", "PIP_NO_INDEX=1",
	}
	if got := flagArgValues(args, "--env"); !slices.Equal(got, wantEnv) {
		t.Fatalf("env flags = %q, want exact allowlist %q", got, wantEnv)
	}
	wantMounts := []string{
		bindMount(spec.WorkDir, attempt.ContainerWorkDir, false),
		bindMount(spec.DepsDir, attempt.ContainerDepsDir, true),
	}
	if got := flagArgValues(args, "--mount"); !slices.Equal(got, wantMounts) {
		t.Fatalf("mount flags = %q, want %q", got, wantMounts)
	}
}

func assertCommandForbiddenValues(t *testing.T, args []string) {
	t.Helper()
	forbidden := []string{
		attempt.EnvAttemptToken, "/staging", "worker.sock", "seccomp=", "seccomp_worker",
		"--env-file", "--userns", "daemon.sock",
	}
	for _, arg := range args {
		for _, word := range forbidden {
			if strings.Contains(arg, word) {
				t.Errorf("argv carries forbidden %q in %q", word, arg)
			}
		}
	}
	for _, value := range flagArgValues(args, "--env") {
		if strings.HasPrefix(value, "PATH=") {
			t.Errorf("argv carries forbidden host PATH env %q", value)
		}
	}
}

func assertCommandLogs(t *testing.T, logged string, spec oci.CommandRunSpec) {
	t.Helper()
	for _, event := range []string{oci.EventRunCommandStarted, oci.EventRunCommandFinished} {
		if !strings.Contains(logged, event) {
			t.Errorf("logs = %q, want event %q", logged, event)
		}
	}
	if strings.Contains(logged, spec.WorkDir) || strings.Contains(logged, spec.DepsDir) {
		t.Errorf("logs = %q, must not include host paths", logged)
	}
}

const podmanNoReadOnlyTmpfsFlag = "--read-only-tmpfs=false"

func TestRunCommandReadOnlyWorkAndCwd(t *testing.T) {
	spec := newCommandSpec(t)
	spec.WorkReadOnly = true
	spec.Cwd = "pkg/sub"
	runner, adapter := newCommandRunner(t, nil)
	if _, err := adapter.RunCommand(t.Context(), spec); err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	args := runCall(t, runner).Args
	wantMount := bindMount(spec.WorkDir, attempt.ContainerWorkDir, true)
	if got := flagArgValues(args, "--mount"); !slices.Contains(got, wantMount) {
		t.Fatalf("mount flags = %q, want read-only work %q", got, wantMount)
	}
	if got := flagArgValues(args, "--workdir"); !slices.Equal(got, []string{"/work/pkg/sub"}) {
		t.Fatalf("workdir flags = %q, want /work/pkg/sub", got)
	}

	hostile := spec
	hostile.Cwd = "../escape"
	before := len(runner.calls)
	if _, err := adapter.RunCommand(t.Context(), hostile); !errors.Is(err, oci.ErrCommandRefused) {
		t.Fatalf("hostile cwd error = %v, want ErrCommandRefused", err)
	}
	if len(runner.calls) != before {
		t.Fatalf("hostile cwd reached the runner: %+v", runner.calls[before:])
	}
}

func TestRunCommandRefusesDepsMountEscape(t *testing.T) {
	spec := newCommandSpec(t)
	runner, adapter := newCommandRunner(t, nil)
	linked := filepath.Join(resolvedTempDir(t), "deps-link")
	if err := os.Symlink(spec.DepsDir, linked); err != nil {
		t.Fatal(err)
	}
	exaDepsRoot := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(exaDepsRoot, ".exa"))
	fileDeps := writeFile(t, filepath.Join(spec.DepsDir, "deps-file"), "x", 0o644)
	insideDeps := mkdirOwner(t, filepath.Join(spec.DepsDir, "nested"))
	insideWork := mkdirOwner(t, filepath.Join(spec.WorkDir, "nested-deps"))
	linkedWork := filepath.Join(resolvedTempDir(t), "work-link")
	if err := os.Symlink(spec.WorkDir, linkedWork); err != nil {
		t.Fatal(err)
	}
	exaAncestor := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(exaAncestor, ".exa"))
	deepExaAncestor := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(deepExaAncestor, "outer", "workspace", ".exa"))
	deepSockAncestor := resolvedTempDir(t)
	deepSockDir := mkdirOwner(t, filepath.Join(deepSockAncestor, "outer", "work", "ipc"))
	listenSocket(t, filepath.Join(deepSockDir, "daemon.sock"))
	deepWorkDir := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(deepWorkDir, "sub", "deep", ".exa"))
	otherWork := resolvedTempDir(t)
	otherDeps := resolvedTempDir(t)
	cases := map[string]func(*oci.CommandRunSpec){
		"relative deps": func(s *oci.CommandRunSpec) { s.DepsDir = "deps" },
		"unclean deps":  func(s *oci.CommandRunSpec) { s.DepsDir += "/nested/.." },
		"symlink deps":  func(s *oci.CommandRunSpec) { s.DepsDir = linked; s.DepsRoot = linked },
		"exa deps": func(s *oci.CommandRunSpec) {
			s.DepsDir = exaDepsRoot
			s.DepsRoot = exaDepsRoot
		},
		"file deps":   func(s *oci.CommandRunSpec) { s.DepsDir = fileDeps },
		"same work":   func(s *oci.CommandRunSpec) { s.DepsDir = s.WorkDir; s.DepsRoot = s.WorkDir },
		"nested deps": func(s *oci.CommandRunSpec) { s.DepsDir = insideWork; s.DepsRoot = insideWork },
		"nested work": func(s *oci.CommandRunSpec) {
			s.WorkDir = insideDeps
			s.WorkRoot = insideDeps
			s.DepsDir = spec.DepsDir
		},
		"symlink work": func(s *oci.CommandRunSpec) { s.WorkDir = linkedWork; s.WorkRoot = linkedWork },
		"root work":    func(s *oci.CommandRunSpec) { s.WorkDir = "/"; s.WorkRoot = "/" },
		"exa ancestor work": func(s *oci.CommandRunSpec) {
			s.WorkDir = exaAncestor
			s.WorkRoot = exaAncestor
		},
		"deep exa ancestor work root": func(s *oci.CommandRunSpec) {
			s.WorkDir = deepExaAncestor
			s.WorkRoot = deepExaAncestor
		},
		"deep daemon sock work root": func(s *oci.CommandRunSpec) {
			s.WorkDir = deepSockAncestor
			s.WorkRoot = deepSockAncestor
		},
		"deep exa ancestor work dir": func(s *oci.CommandRunSpec) {
			s.WorkDir = filepath.Join(deepWorkDir, "sub")
			s.WorkRoot = deepWorkDir
		},
		"root deps": func(s *oci.CommandRunSpec) { s.DepsDir = "/"; s.DepsRoot = "/" },
		"exa ancestor deps": func(s *oci.CommandRunSpec) {
			s.DepsDir = exaAncestor
			s.DepsRoot = exaAncestor
		},
		"deep exa ancestor deps": func(s *oci.CommandRunSpec) {
			s.DepsDir = deepExaAncestor
			s.DepsRoot = deepExaAncestor
		},
		"deep daemon sock deps": func(s *oci.CommandRunSpec) {
			s.DepsDir = deepSockAncestor
			s.DepsRoot = deepSockAncestor
		},
		"work outside root":      func(s *oci.CommandRunSpec) { s.WorkDir = otherWork },
		"deps outside deps root": func(s *oci.CommandRunSpec) { s.DepsDir = otherDeps },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			bad := spec
			mutate(&bad)
			before := len(runner.calls)
			_, err := adapter.RunCommand(t.Context(), bad)
			if !errors.Is(err, oci.ErrMountRefused) && !errors.Is(err, oci.ErrCommandRefused) {
				t.Fatalf("RunCommand error = %v, want mount or command refusal", err)
			}
			if len(runner.calls) != before {
				t.Fatalf("unsafe mount reached runner: %+v", runner.calls[before:])
			}
		})
	}
}

func TestValidateMountsAdmitsDepsReadOnlyOutsideAttemptRoot(t *testing.T) {
	fx := newWorkerFixture(t, "")
	deps := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "deps"))
	mounts := append(slices.Clone(fx.mounts), attempt.MountSpec{
		Source: deps, Target: attempt.ContainerDepsDir, ReadOnly: true,
	})
	if err := oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, "", deps); err != nil {
		t.Fatalf("ValidateMounts with /deps:ro = %v, want nil", err)
	}

	linked := filepath.Join(resolvedTempDir(t), "deps-link")
	if err := os.Symlink(deps, linked); err != nil {
		t.Fatal(err)
	}
	exaDeps := mkdirOwner(t, filepath.Join(deps, ".exa"))
	fileDeps := writeFile(t, filepath.Join(deps, "file"), "x", 0o644)
	daemonSock := listenSocket(t, filepath.Join(deps, "daemon.sock"))
	depsMount := func(source string, readOnly bool) attempt.MountSpec {
		return attempt.MountSpec{Source: source, Target: attempt.ContainerDepsDir, ReadOnly: readOnly}
	}
	refused := map[string][]attempt.MountSpec{
		"writable deps":  append(slices.Clone(fx.mounts), depsMount(deps, false)),
		"unclean deps":   append(slices.Clone(fx.mounts), depsMount(deps+"/../deps", true)),
		"relative deps":  append(slices.Clone(fx.mounts), depsMount("deps", true)),
		"symlink deps":   append(slices.Clone(fx.mounts), depsMount(linked, true)),
		"exa deps":       append(slices.Clone(fx.mounts), depsMount(exaDeps, true)),
		"file deps":      append(slices.Clone(fx.mounts), depsMount(fileDeps, true)),
		"daemon sock":    append(slices.Clone(fx.mounts), depsMount(daemonSock, true)),
		"duplicate deps": append(slices.Clone(fx.mounts), depsMount(deps, true), depsMount(deps, true)),
	}
	for name, hostile := range refused {
		t.Run(name, func(t *testing.T) {
			err := oci.ValidateMounts(fx.root, hostile, fx.executable, fx.seccompProfile, "", deps)
			if !errors.Is(err, oci.ErrMountRefused) {
				t.Fatalf("ValidateMounts = %v, want ErrMountRefused", err)
			}
		})
	}
}

func TestFixValidateMountsRefusesDepsEscapeAndAlias(t *testing.T) {
	fx := newWorkerFixture(t, "")
	depsMount := func(source string) []attempt.MountSpec {
		return append(slices.Clone(fx.mounts), attempt.MountSpec{
			Source: source, Target: attempt.ContainerDepsDir, ReadOnly: true,
		})
	}
	child := mkdirOwner(t, filepath.Join(fx.root, "nested-deps"))
	exaAncestor := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(exaAncestor, ".exa"))
	deepExaAncestor := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(deepExaAncestor, "outer", "workspace", ".exa"))
	sockAncestor := resolvedTempDir(t)
	listenSocket(t, filepath.Join(sockAncestor, "daemon.sock"))
	deepSockAncestor := resolvedTempDir(t)
	deepSockDir := mkdirOwner(t, filepath.Join(deepSockAncestor, "outer", "work", "ipc"))
	listenSocket(t, filepath.Join(deepSockDir, "daemon.sock"))
	linkedAncestor := resolvedTempDir(t)
	linkedTarget := resolvedTempDir(t)
	mkdirOwner(t, filepath.Join(linkedTarget, "workspace", ".exa"))
	if err := os.Symlink(linkedTarget, filepath.Join(linkedAncestor, "link")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"equal attempt root":        fx.root,
		"child of attempt root":     child,
		"parent of attempt root":    filepath.Dir(fx.root),
		"root source":               "/",
		".exa ancestor":             exaAncestor,
		"deep .exa ancestor":        deepExaAncestor,
		"daemon.sock ancestor":      sockAncestor,
		"deep daemon.sock ancestor": deepSockAncestor,
		"symlinked denied ancestor": linkedAncestor,
		"alias executable source":   filepath.Dir(fx.executable),
	}
	for name, source := range cases {
		t.Run(name, func(t *testing.T) {
			err := oci.ValidateMounts(fx.root, depsMount(source), fx.executable, fx.seccompProfile, "", source)
			if !errors.Is(err, oci.ErrMountRefused) {
				t.Fatalf("ValidateMounts(%q) = %v, want ErrMountRefused", name, err)
			}
		})
	}
}

func TestFixValidateMountsRequiresAllowedDepsRoot(t *testing.T) {
	fx := newWorkerFixture(t, "")
	allowed := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "cache"))
	arbitrary := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "arbitrary"))
	child := mkdirOwner(t, filepath.Join(allowed, "deps"))
	exaAllowed := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "cache-exa"))
	exaChild := mkdirOwner(t, filepath.Join(exaAllowed, "deps"))
	mkdirOwner(t, filepath.Join(exaAllowed, "outer", "workspace", ".exa"))
	sockAllowed := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "cache-sock"))
	sockChild := mkdirOwner(t, filepath.Join(sockAllowed, "deps"))
	sockDir := mkdirOwner(t, filepath.Join(sockAllowed, "outer", "work", "ipc"))
	listenSocket(t, filepath.Join(sockDir, "daemon.sock"))
	mounts := func(source string) []attempt.MountSpec {
		return append(slices.Clone(fx.mounts), attempt.MountSpec{
			Source: source, Target: attempt.ContainerDepsDir, ReadOnly: true,
		})
	}
	for name, tc := range map[string]struct {
		source    string
		depsRoot  string
		wantError bool
	}{
		"arbitrary outside allowed root":            {source: arbitrary, depsRoot: allowed, wantError: true},
		"empty allowed root":                        {source: child, depsRoot: "", wantError: true},
		"source inside allowed root":                {source: child, depsRoot: allowed, wantError: false},
		"allowed root ancestor of deep .exa":        {source: exaChild, depsRoot: exaAllowed, wantError: true},
		"allowed root ancestor of deep daemon.sock": {source: sockChild, depsRoot: sockAllowed, wantError: true},
	} {
		t.Run(name, func(t *testing.T) {
			err := oci.ValidateMounts(fx.root, mounts(tc.source), fx.executable, fx.seccompProfile, "", tc.depsRoot)
			if tc.wantError && !errors.Is(err, oci.ErrMountRefused) {
				t.Fatalf("ValidateMounts = %v, want ErrMountRefused", err)
			}
			if !tc.wantError && err != nil {
				t.Fatalf("ValidateMounts = %v, want nil", err)
			}
		})
	}
}

//nolint:gocognit // The test checks the accepted layout, command run and both refused paths together.
func TestFixDefaultDepsConfigLayoutPassesMountValidation(t *testing.T) {
	cfg, err := schemas.DecodeConfig([]byte("[system]\nroot = \".\"\n"), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("DecodeConfig: %v", err)
	}
	if cfg.Paths.Runtime != ".exa" || cfg.Paths.Deps != ".exa-deps" {
		t.Fatalf("default paths runtime=%q deps=%q, want .exa/.exa-deps",
			cfg.Paths.Runtime, cfg.Paths.Deps)
	}
	root := resolvedTempDir(t)
	depsRoot, _, err := platform.EnsureLocalDir(root, cfg.Paths.Deps)
	if err != nil {
		t.Fatalf("EnsureLocalDir: %v", err)
	}
	cacheDir := mkdirOwner(t, filepath.Join(depsRoot, "run-default-deps"))
	fx := newWorkerFixture(t, "")
	mounts := append(slices.Clone(fx.mounts), attempt.MountSpec{
		Source: cacheDir, Target: attempt.ContainerDepsDir, ReadOnly: true,
	})
	if err := oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, "", depsRoot); err != nil {
		t.Fatalf("ValidateMounts(default deps layout) = %v, want nil", err)
	}
	workRoot := resolvedTempDir(t)
	spec := oci.CommandRunSpec{
		CommandID: commandTestID, Command: []string{"go", "test", "./..."},
		WorkRoot: workRoot, WorkDir: workRoot, DepsRoot: depsRoot, DepsDir: cacheDir,
		Config: commandRunConfig(),
	}
	runner, adapter := newCommandRunner(t, nil)
	if _, err := adapter.RunCommand(t.Context(), spec); err != nil {
		t.Fatalf("RunCommand(default deps layout) = %v, want nil", err)
	}
	if len(runner.calls) == 0 {
		t.Fatal("accepted command did not reach the runner")
	}

	runtimeDeps := filepath.Join(root, cfg.Paths.Runtime, "deps")
	if err := os.MkdirAll(runtimeDeps, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeCache := mkdirOwner(t, filepath.Join(runtimeDeps, "run-default-deps"))
	sockRoot := resolvedTempDir(t)
	sockCache := mkdirOwner(t, filepath.Join(sockRoot, "cache"))
	listenSocket(t, filepath.Join(sockRoot, "daemon.sock"))
	for name, refused := range map[string]struct {
		source, allowed string
	}{
		"runtime .exa deps":    {source: runtimeCache, allowed: runtimeDeps},
		"daemon.sock ancestor": {source: sockCache, allowed: sockRoot},
	} {
		t.Run(name, func(t *testing.T) {
			refusedMounts := append(slices.Clone(fx.mounts), attempt.MountSpec{
				Source: refused.source, Target: attempt.ContainerDepsDir, ReadOnly: true,
			})
			if mountErr := oci.ValidateMounts(
				fx.root, refusedMounts, fx.executable, fx.seccompProfile, "", refused.allowed,
			); !errors.Is(mountErr, oci.ErrMountRefused) {
				t.Fatalf("ValidateMounts(%s) = %v, want ErrMountRefused", name, mountErr)
			}
			badRunner, badAdapter := newCommandRunner(t, nil)
			badSpec := spec
			badSpec.DepsRoot, badSpec.DepsDir = refused.allowed, refused.source
			if _, runErr := badAdapter.RunCommand(t.Context(), badSpec); !errors.Is(runErr, oci.ErrMountRefused) {
				t.Fatalf("RunCommand(%s) = %v, want ErrMountRefused", name, runErr)
			}
			if len(badRunner.calls) != 0 {
				t.Fatalf("refused command reached runner: %+v", badRunner.calls)
			}
		})
	}
}

func TestRunCommandAcceptsMaximumTimeout(t *testing.T) {
	spec := newCommandSpec(t)
	spec.Config.TimeoutMS = 1800000
	var captured oci.ProcessRequest
	_, adapter := newCommandRunner(t, func(req oci.ProcessRequest) {
		captured = req
	})
	if _, err := adapter.RunCommand(t.Context(), spec); err != nil {
		t.Fatalf("RunCommand maximum timeout: %v", err)
	}
	if captured.Timeout != 30*time.Minute {
		t.Fatalf("ProcessRequest.Timeout = %v, want %v", captured.Timeout, 30*time.Minute)
	}
}

func TestProcessRunnerTimeoutAndStallKillProcessGroup(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)
	cases := []struct {
		name         string
		timeout      time.Duration
		stallTimeout time.Duration
		wantErr      error
	}{
		{name: "timeout", timeout: 200 * time.Millisecond, wantErr: context.DeadlineExceeded},
		{name: "stall", timeout: 5 * time.Second, stallTimeout: 150 * time.Millisecond, wantErr: oci.ErrProcessStalled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
			out, err := runner.Run(context.Background(), oci.ProcessRequest{
				Executable:   "sh",
				Args:         []string{"-c", `sleep 60 & echo $! > "$1"; wait`, "sh", pidFile},
				Timeout:      tc.timeout,
				StallTimeout: tc.stallTimeout,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
			if out.ExitCode != -1 {
				t.Fatalf("ExitCode = %d, want -1", out.ExitCode)
			}
			raw, readErr := os.ReadFile(pidFile)
			if readErr != nil {
				t.Fatalf("read grandchild pid: %v", readErr)
			}
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(raw)))
			if parseErr != nil || pid <= 0 {
				t.Fatalf("could not parse pid %q: %v", raw, parseErr)
			}
			waitForProcessTermination(t, pid)
		})
	}
}

func TestProcessRunnerHeadTailExcerpt(t *testing.T) {
	t.Parallel()
	runner := newShRunner(t)
	script := `printf 'H'; head -c 200000 /dev/zero | tr '\0' 'a'; printf 'T'`
	out, err := runner.Run(t.Context(), oci.ProcessRequest{
		Executable:     "sh",
		Args:           []string{"-c", script},
		MaxOutputBytes: commandTestMaxOutput,
		ExcerptBytes:   commandExcerptBytes,
		Timeout:        5 * time.Second,
		StallTimeout:   5 * time.Second,
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(out.Stdout) != commandExcerptBytes || !out.StdoutCut {
		t.Fatalf("len(Stdout) = %d cut=%v, want %d cut=true", len(out.Stdout), out.StdoutCut, commandExcerptBytes)
	}
	if !strings.HasPrefix(out.Stdout, "H"+strings.Repeat("a", 16)) ||
		!strings.HasSuffix(out.Stdout, strings.Repeat("a", 16)+"T") {
		t.Fatalf("excerpt keeps neither head nor tail: first=%q last=%q",
			out.Stdout[:20], out.Stdout[len(out.Stdout)-20:])
	}
}

func TestRunCommandEnforcesWorkDiskLimit(t *testing.T) {
	spec := newCommandSpec(t)
	_, adapter := newCommandRunner(t, func(_ oci.ProcessRequest) {
		bloat := bytes.Repeat([]byte("x"), 2<<20)
		if err := os.WriteFile(filepath.Join(spec.WorkDir, "bloat.bin"), bloat, 0o644); err != nil {
			t.Errorf("write bloat: %v", err)
		}
	})
	_, err := adapter.RunCommand(t.Context(), spec)
	if !errors.Is(err, oci.ErrWorkDiskLimit) {
		t.Fatalf("RunCommand error = %v, want ErrWorkDiskLimit", err)
	}

	small := newCommandSpec(t)
	_, smallAdapter := newCommandRunner(t, func(_ oci.ProcessRequest) {
		if err := os.WriteFile(filepath.Join(small.WorkDir, "small.txt"), []byte("ok"), 0o644); err != nil {
			t.Errorf("write small file: %v", err)
		}
	})
	if _, err := smallAdapter.RunCommand(t.Context(), small); err != nil {
		t.Fatalf("RunCommand within WorkDiskLimit: %v", err)
	}
}

func newHandoverTestRunner(
	t *testing.T, listing, denied string,
) (*fakeRunner, *oci.Adapter) {
	t.Helper()
	runner := &fakeRunner{}
	runner.runFn = func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		if len(req.Args) == 0 {
			return oci.RawProcessOutput{}, nil
		}
		switch req.Args[0] {
		case "info":
			return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
		case "run":
			return oci.RawProcessOutput{ExitCode: 0, Stdout: "ok"}, nil
		case "rm":
			return oci.RawProcessOutput{ExitCode: 0}, nil
		case "inspect":
			return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
		case "unshare":
			if slices.Contains(req.Args, "-printf") {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: listing}, nil
			}
			return oci.RawProcessOutput{ExitCode: 0, Stdout: denied}, nil
		default:
			return oci.RawProcessOutput{}, errors.New("unexpected podman subcommand")
		}
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	return runner, adapter
}

func newLockedCommandSpec(t *testing.T) oci.CommandRunSpec {
	t.Helper()
	spec := newCommandSpec(t)
	if err := os.Chmod(spec.WorkDir, 0o111); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(spec.WorkDir, 0o700) })
	return spec
}

func TestRunCommandUsesNamespaceCheckForHandedOverTrees(t *testing.T) {
	t.Run("clean tree within limit", func(t *testing.T) {
		spec := newLockedCommandSpec(t)
		runner, adapter := newHandoverTestRunner(t, "f|1|10\n", "")
		result, err := adapter.RunCommand(t.Context(), spec)
		if err != nil || result.Stdout != "ok" {
			t.Fatalf("RunCommand = %+v, %v", result, err)
		}
		unshare := 0
		for _, call := range runner.calls {
			if len(call.Args) > 1 && call.Args[0] == "unshare" &&
				slices.Contains(call.Args, "-printf") {
				unshare++
			}
		}
		if unshare == 0 {
			t.Fatal("handed-over tree did not reach the namespace disk check")
		}
	})
	t.Run("denied name refuses mount", func(t *testing.T) {
		spec := newLockedCommandSpec(t)
		_, adapter := newHandoverTestRunner(t, "f|1|10\n", "/work/.exa\n")
		if _, err := adapter.RunCommand(t.Context(), spec); !errors.Is(err, oci.ErrMountRefused) {
			t.Fatalf("RunCommand error = %v, want ErrMountRefused", err)
		}
	})
	t.Run("oversized tree refuses", func(t *testing.T) {
		spec := newLockedCommandSpec(t)
		_, adapter := newHandoverTestRunner(t, "f|1|99999999\n", "")
		if _, err := adapter.RunCommand(t.Context(), spec); !errors.Is(err, oci.ErrWorkDiskLimit) {
			t.Fatalf("RunCommand error = %v, want ErrWorkDiskLimit", err)
		}
	})
}

func TestRunCommandCleansUpOnTimeoutAndStall(t *testing.T) {
	cases := []struct {
		name    string
		runErr  error
		wantErr error
	}{
		{name: "timeout", runErr: context.DeadlineExceeded, wantErr: context.DeadlineExceeded},
		{name: "stall", runErr: oci.ErrProcessStalled, wantErr: oci.ErrProcessStalled},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			spec := newCommandSpec(t)
			var calls []oci.ProcessRequest
			runner := &fakeRunner{
				runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
					calls = append(calls, req)
					switch req.Args[0] {
					case "info":
						return oci.RawProcessOutput{ExitCode: 0, Stdout: podmanInfoJSON}, nil
					case "run":
						return oci.RawProcessOutput{ExitCode: -1}, tc.runErr
					case "rm":
						return oci.RawProcessOutput{ExitCode: 0}, nil
					case "inspect":
						return oci.RawProcessOutput{ExitCode: 1, Stderr: "no such object"}, nil
					default:
						return oci.RawProcessOutput{}, errors.New("unexpected")
					}
				},
			}
			adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
			if err != nil {
				t.Fatal(err)
			}
			_, err = adapter.RunCommand(t.Context(), spec)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("RunCommand error = %v, want %v", err, tc.wantErr)
			}
			if len(calls) != 4 || calls[2].Args[0] != "rm" || calls[3].Args[0] != "inspect" {
				t.Fatalf("podman call sequence = %+v, want info, run, rm, inspect", calls)
			}
		})
	}
}

func TestRunCommandRefusesUntrustedProfileAndInvalidSpec(t *testing.T) {
	runner := &fakeRunner{
		runFn: func(_ context.Context, req oci.ProcessRequest) (oci.RawProcessOutput, error) {
			if req.Args[0] == "info" {
				return oci.RawProcessOutput{ExitCode: 0, Stdout: dockerInfoJSON}, nil
			}
			return oci.RawProcessOutput{}, errors.New("unexpected")
		},
	}
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.RunCommand(t.Context(), newCommandSpec(t)); !errors.Is(err, attempt.ErrUnsupportedProfile) {
		t.Fatalf("RunCommand on non-rootless-podman = %v, want ErrUnsupportedProfile", err)
	}

	_, adapter2 := newCommandRunner(t, nil)
	spec := newCommandSpec(t)
	spec.CommandID = "--privileged"
	if _, err = adapter2.RunCommand(t.Context(), spec); !errors.Is(err, oci.ErrCommandRefused) {
		t.Fatalf("hostile command id error = %v, want ErrCommandRefused", err)
	}
	spec = newCommandSpec(t)
	spec.Command = nil
	if _, err = adapter2.RunCommand(t.Context(), spec); !errors.Is(err, oci.ErrCommandRefused) {
		t.Fatalf("empty command error = %v, want ErrCommandRefused", err)
	}
	spec = newCommandSpec(t)
	spec.Config.Image = "alpine:3.21"
	if _, err = adapter2.RunCommand(t.Context(), spec); !errors.Is(err, oci.ErrCommandRefused) {
		t.Fatalf("tag image error = %v, want ErrCommandRefused", err)
	}
}
