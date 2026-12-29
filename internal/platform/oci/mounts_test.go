//go:build linux

package oci_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

const (
	workerToken    = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	tokenEnvName   = "token.env"
	ownerFileMode  = 0o600
	ownerDirMode   = 0o700
	execFileMode   = 0o755
	tmpfsScratch   = "/tmp:rw,noexec,nosuid,nodev,size=64m"
	mountFlag      = "--mount"
	envFileFlag    = "--env-file"
	unixSocketType = "unix"
)

type workerFixture struct {
	root           string
	executable     string
	envFile        string
	seccompProfile string
	mounts         []attempt.MountSpec
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func mkdirOwner(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, ownerDirMode); err != nil {
		t.Fatal(err)
	}
	return path
}

func listenSocket(t *testing.T, path string) string {
	t.Helper()
	var lc net.ListenConfig
	listener, err := lc.Listen(t.Context(), unixSocketType, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	return path
}

func writeFile(t *testing.T, path, content string, mode os.FileMode) string {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func newWorkerFixture(t *testing.T, executable string) workerFixture {
	t.Helper()
	root := resolvedTempDir(t)
	if executable == "" {
		executable = writeFile(t, filepath.Join(resolvedTempDir(t), "exaix"), "#!/bin/sh\n", execFileMode)
	}
	assets := mkdirOwner(t, filepath.Join(root, "assets"))
	staging := mkdirOwner(t, filepath.Join(root, "staging"))
	sock := listenSocket(t, filepath.Join(mkdirOwner(t, filepath.Join(root, "ipc")), "worker.sock"))
	envLine := attempt.EnvAttemptToken + "=" + workerToken + "\n"
	envFile := writeFile(t, filepath.Join(root, tokenEnvName), envLine, ownerFileMode)
	rootFS, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = platform.WriteSeccompProfile(rootFS); err != nil {
		_ = rootFS.Close()
		t.Fatal(err)
	}
	if err = rootFS.Close(); err != nil {
		t.Fatal(err)
	}
	return workerFixture{
		root:           root,
		executable:     executable,
		envFile:        envFile,
		seccompProfile: filepath.Join(root, platform.SeccompProfileName),
		mounts: []attempt.MountSpec{
			{Source: assets, Target: attempt.ContainerAssetsDir, ReadOnly: true},
			{Source: staging, Target: attempt.ContainerStagingDir},
			{Source: sock, Target: attempt.ContainerWorkerSocket},
			{Source: executable, Target: attempt.ContainerExecutable, ReadOnly: true},
		},
	}
}

func (f workerFixture) spec(mounts []attempt.MountSpec) attempt.WorkerRunSpec {
	base := validSpec()
	base.Command = []string{attempt.ContainerExecutable, "agent", "probe"}
	return attempt.WorkerRunSpec{
		AttemptSpec: base, Mode: attempt.WorkerModeSandboxed, Mounts: mounts, EnvFile: f.envFile,
		SeccompProfile: f.seccompProfile,
	}
}

func replaceMount(mounts []attempt.MountSpec, target string, m attempt.MountSpec) []attempt.MountSpec {
	out := slices.Clone(mounts)
	for i := range out {
		if out[i].Target == target {
			out[i] = m
		}
	}
	return out
}

func bindMount(source, target string, readOnly bool) string {
	flag := "type=bind,source=" + source + ",target=" + target
	if readOnly {
		flag += ",readonly"
	}
	return flag
}

func flagValues(args []string, flag string) []string {
	var values []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			values = append(values, args[i+1])
		}
	}
	return values
}

func wantMountRefused(t *testing.T, err error) {
	t.Helper()
	if !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("error = %v, want ErrMountRefused", err)
	}
}

func TestMountAssemblyEnforcesSandboxedBoundary(t *testing.T) {
	fx := newWorkerFixture(t, "")
	if err := oci.ValidateMounts(fx.root, fx.mounts, fx.executable, fx.seccompProfile, "", ""); err != nil {
		t.Fatalf("ValidateMounts: %v", err)
	}
	args, err := oci.BuildWorkerRunArgs(fx.spec(fx.mounts), true)
	if err != nil {
		t.Fatalf("BuildWorkerRunArgs: %v", err)
	}
	want := []string{
		bindMount(fx.mounts[0].Source, attempt.ContainerAssetsDir, true),
		bindMount(fx.mounts[1].Source, attempt.ContainerStagingDir, false),
		bindMount(fx.mounts[2].Source, attempt.ContainerWorkerSocket, false),
		bindMount(fx.executable, attempt.ContainerExecutable, true),
	}
	if got := flagValues(args, mountFlag); !slices.Equal(got, want) {
		t.Fatalf("mount flags = %q, want %q", got, want)
	}
	if got := flagValues(args, "--tmpfs"); !slices.Equal(got, []string{tmpfsScratch}) {
		t.Fatalf("tmpfs flags = %q, want %q", got, tmpfsScratch)
	}
	if args[len(args)-4] != testImage || args[len(args)-3] != attempt.ContainerExecutable {
		t.Fatalf("argv tail = %q, want the image then the worker command", args[len(args)-4:])
	}

	portal := attempt.MountSpec{Source: filepath.Join(fx.root, "assets"), Target: "/portal", ReadOnly: true}
	refused := map[string][]attempt.MountSpec{
		"portal target":    append(slices.Clone(fx.mounts), portal),
		"duplicate target": replaceMount(fx.mounts, attempt.ContainerStagingDir, fx.mounts[0]),
		"unknown target": replaceMount(fx.mounts, attempt.ContainerStagingDir,
			attempt.MountSpec{Source: fx.mounts[1].Source, Target: "/data"}),
		"scratch target": replaceMount(fx.mounts, attempt.ContainerStagingDir,
			attempt.MountSpec{Source: fx.mounts[1].Source, Target: attempt.ContainerScratchDir}),
		"writable assets": replaceMount(fx.mounts, attempt.ContainerAssetsDir,
			attempt.MountSpec{Source: fx.mounts[0].Source, Target: attempt.ContainerAssetsDir}),
		"read-only staging": replaceMount(fx.mounts, attempt.ContainerStagingDir,
			attempt.MountSpec{Source: fx.mounts[1].Source, Target: attempt.ContainerStagingDir, ReadOnly: true}),
		"missing target": fx.mounts[:3],
	}
	for name, mounts := range refused {
		t.Run(name, func(t *testing.T) {
			wantMountRefused(t, oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, "", ""))
			_, err := oci.BuildWorkerRunArgs(fx.spec(mounts), true)
			wantMountRefused(t, err)
		})
	}

	hybrid := fx.spec(fx.mounts)
	hybrid.Mode = "hybrid"
	if _, err := oci.BuildWorkerRunArgs(hybrid, true); !errors.Is(err, attempt.ErrUnsupportedWorkerMode) {
		t.Fatalf("hybrid mode error = %v, want ErrUnsupportedWorkerMode", err)
	}
}

func TestMountSourceRefusesLinkAncestorExaAndDaemonSock(t *testing.T) {
	fx := newWorkerFixture(t, "")
	realDir := mkdirOwner(t, filepath.Join(fx.root, "real", "assets"))
	if err := os.Symlink(filepath.Join(fx.root, "real"), filepath.Join(fx.root, "alias")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(fx.root, "assets-link")); err != nil {
		t.Fatal(err)
	}
	outside := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "assets"))
	exaDir := mkdirOwner(t, filepath.Join(fx.root, ".exa", "assets"))
	daemonSock := listenSocket(t, filepath.Join(fx.root, "ipc", "daemon.sock"))
	comma := mkdirOwner(t, filepath.Join(fx.root, "a,b"))
	otherExe := writeFile(t, filepath.Join(resolvedTempDir(t), "exaix"), "#!/bin/sh\n", execFileMode)

	assets := func(source string) []attempt.MountSpec {
		return replaceMount(fx.mounts, attempt.ContainerAssetsDir,
			attempt.MountSpec{Source: source, Target: attempt.ContainerAssetsDir, ReadOnly: true})
	}
	refused := map[string][]attempt.MountSpec{
		"link ancestor":       assets(filepath.Join(fx.root, "alias", "assets")),
		"link source":         assets(filepath.Join(fx.root, "assets-link")),
		"outside attempt":     assets(outside),
		"inside .exa":         assets(exaDir),
		"comma in source":     assets(comma),
		"relative source":     assets("assets"),
		"unclean source":      assets(fx.root + "/staging/../assets"),
		"socket as directory": assets(fx.mounts[2].Source),
		"daemon.sock": replaceMount(fx.mounts, attempt.ContainerWorkerSocket,
			attempt.MountSpec{Source: daemonSock, Target: attempt.ContainerWorkerSocket}),
		"other executable": replaceMount(fx.mounts, attempt.ContainerExecutable,
			attempt.MountSpec{Source: otherExe, Target: attempt.ContainerExecutable, ReadOnly: true}),
	}
	for name, mounts := range refused {
		t.Run(name, func(t *testing.T) {
			wantMountRefused(t, oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, "", ""))
		})
	}

	linkedRoot := filepath.Join(resolvedTempDir(t), "root-link")
	if err := os.Symlink(fx.root, linkedRoot); err != nil {
		t.Fatal(err)
	}
	wantMountRefused(t, oci.ValidateMounts(linkedRoot, fx.mounts, fx.executable, fx.seccompProfile, "", ""))
	wantMountRefused(t, oci.ValidateMounts(fx.root, fx.mounts, filepath.Dir(fx.executable), fx.seccompProfile, "", ""))
}

func TestBuildWorkerRunArgsKeepsTokenOutOfArgv(t *testing.T) {
	fx := newWorkerFixture(t, "")
	args, err := oci.BuildWorkerRunArgs(fx.spec(fx.mounts), false)
	if err != nil {
		t.Fatalf("BuildWorkerRunArgs: %v", err)
	}
	if got := flagValues(args, envFileFlag); !slices.Equal(got, []string{fx.envFile}) {
		t.Fatalf("env-file flags = %q, want %q", got, fx.envFile)
	}
	for _, arg := range args {
		if strings.Contains(arg, workerToken) || strings.Contains(arg, attempt.EnvAttemptToken) {
			t.Fatalf("argv carries token material: %q", arg)
		}
	}
	for _, env := range []string{"", "token.env", fx.root + "/../token.env"} {
		spec := fx.spec(fx.mounts)
		spec.EnvFile = env
		if _, err := oci.BuildWorkerRunArgs(spec, false); !errors.Is(err, oci.ErrMountRefused) {
			t.Fatalf("env file %q error = %v, want ErrMountRefused", env, err)
		}
	}
}

func TestWorkerRunArgsOmitKeepID(t *testing.T) {
	fx := newWorkerFixture(t, "")
	args, err := oci.BuildWorkerRunArgs(fx.spec(fx.mounts), true)
	if err != nil {
		t.Fatalf("BuildWorkerRunArgs: %v", err)
	}
	if got := flagValues(args, "--user"); !slices.Equal(got, []string{attempt.AttemptContainerUser}) {
		t.Fatalf("user flags = %q, want %q", got, attempt.AttemptContainerUser)
	}
	for _, flag := range []string{
		"--read-only", podmanNoReadOnlyTmpfs, "--cap-drop=ALL", "--security-opt=no-new-privileges:true",
		"--network=none", "--pull=never", "--ipc=none", "--memory-swap=256m",
	} {
		if !slices.Contains(args, flag) {
			t.Fatalf("missing %q in %q", flag, args)
		}
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "--userns") || strings.Contains(arg, "keep-id") {
			t.Fatalf("worker argv carries user namespace mapping %q in %q", arg, args)
		}
	}
}

func resolvedTestExecutable(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := filepath.EvalSymlinks(exe)
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

func assertRunWorkerRefusesUnadmitted(t *testing.T, fx workerFixture) {
	t.Helper()
	docker := attestedDockerAdapter(t, podmanCleanupRunner())
	if _, err := docker.RunWorker(t.Context(), fx.spec(fx.mounts)); !errors.Is(err, attempt.ErrUnsupportedProfile) {
		t.Fatalf("docker RunWorker error = %v, want ErrUnsupportedProfile", err)
	}
	unattested, err := oci.NewAdapter(podmanCleanupRunner().Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	_, err = unattested.RunWorker(t.Context(), fx.spec(fx.mounts))
	if !errors.Is(err, attempt.ErrUnsupportedProfile) {
		t.Fatalf("unattested RunWorker error = %v, want ErrUnsupportedProfile", err)
	}
}

func TestRunWorkerAdmitsRootlessPodmanAndValidatedMounts(t *testing.T) {
	fx := newWorkerFixture(t, resolvedTestExecutable(t))
	assertRunWorkerRefusesUnadmitted(t, fx)

	runner := podmanCleanupRunner()
	adapter, err := oci.NewAdapter(runner.Run, attempt.BackendPodman)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = adapter.Attest(context.Background(), attempt.BackendPodman); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	adapter.SetLogger(slog.New(slog.NewJSONHandler(&logs, nil)))

	bad := replaceMount(fx.mounts, attempt.ContainerAssetsDir,
		attempt.MountSpec{Source: resolvedTempDir(t), Target: attempt.ContainerAssetsDir, ReadOnly: true})
	calls := len(runner.calls)
	if _, err = adapter.RunWorker(t.Context(), fx.spec(bad)); !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("unsafe mount error = %v, want ErrMountRefused", err)
	}
	if len(runner.calls) != calls {
		t.Fatalf("an unsafe mount reached the runner: %+v", runner.calls[calls:])
	}
	logged := logs.String()
	if !strings.Contains(logged, oci.RecordMountRefused) || !strings.Contains(logged, testAttemptID) ||
		strings.Contains(logged, fx.root) {
		t.Fatalf("logs = %q, want %s with the attempt ID and no host path", logged, oci.RecordMountRefused)
	}

	outcome, err := adapter.RunWorker(t.Context(), fx.spec(fx.mounts))
	if err != nil || !outcome.CleanedUp || outcome.Quarantined {
		t.Fatalf("RunWorker = %+v, %v, want a cleaned-up outcome", outcome, err)
	}
	run := runner.calls[calls]
	if run.Args[0] != "run" || len(flagValues(run.Args, mountFlag)) != 4 {
		t.Fatalf("worker run argv = %q", run.Args)
	}
	assertNoUserNamespaceFlags(t, run.Args)
	if last := runner.calls[len(runner.calls)-1]; last.Args[0] != "inspect" {
		t.Fatalf("last call = %q, want the removal check", last.Args)
	}
}

func assertNoUserNamespaceFlags(t *testing.T, args []string) {
	t.Helper()
	for _, arg := range args {
		if strings.HasPrefix(arg, "--userns") || strings.Contains(arg, "keep-id") {
			t.Fatalf("worker argv carries user namespace mapping %q in %q", arg, args)
		}
	}
}

func TestWorkerRunArgsLoadSeccompProfile(t *testing.T) {
	fx := newWorkerFixture(t, "")
	spec := fx.spec(fx.mounts)
	args, err := oci.BuildWorkerRunArgs(spec, true)
	if err != nil {
		t.Fatalf("BuildWorkerRunArgs: %v", err)
	}
	assertWorkerSeccompProfile(t, fx, spec, args)
	assertSeccompProfileRefusals(t, fx)
}

func assertWorkerSeccompProfile(t *testing.T, fx workerFixture, spec attempt.WorkerRunSpec, args []string) {
	t.Helper()
	wantFlag := "--security-opt=seccomp=" + fx.seccompProfile
	if slices.Index(args, wantFlag) < 0 {
		t.Fatalf("worker argv = %q, want %q", args, wantFlag)
	}
	if flag, flagErr := oci.WorkerSeccompFlag(spec); flagErr != nil || flag != wantFlag {
		t.Fatalf("WorkerSeccompFlag = %q, %v, want %q", flag, flagErr, wantFlag)
	}
	if validateErr := oci.ValidateMounts(
		fx.root, fx.mounts, fx.executable, fx.seccompProfile, "", "",
	); validateErr != nil {
		t.Fatalf("ValidateMounts: %v", validateErr)
	}
	written, readErr := os.ReadFile(fx.seccompProfile)
	if readErr != nil || !bytes.Equal(written, writtenSeccompProfile(t)) {
		t.Fatalf("written profile differs from written embedded bytes: %v", readErr)
	}
	sum := sha256.Sum256(written)
	if got := string(platform.SeccompProfileSHA256()); got != hex.EncodeToString(sum[:]) {
		t.Fatalf("SeccompProfileSHA256 = %q, want retained hex digest", got)
	}
}

func assertSeccompProfileRefusals(t *testing.T, fx workerFixture) {
	t.Helper()
	outside := writeFile(t, filepath.Join(resolvedTempDir(t), platform.SeccompProfileName), "{}", 0o444)
	missing := filepath.Join(fx.root, "missing-seccomp.json")
	otherName := writeFile(t, filepath.Join(fx.root, "other.json"), "{}", 0o444)
	link := filepath.Join(fx.root, "link-seccomp.json")
	if err := os.Symlink(fx.seccompProfile, link); err != nil {
		t.Fatal(err)
	}
	for name, profile := range map[string]string{
		"outside": outside, "missing": missing, "wrong name": otherName, "link": link,
	} {
		t.Run(name, func(t *testing.T) {
			if err := oci.ValidateSeccompProfile(fx.root, profile); !errors.Is(err, oci.ErrMountRefused) {
				t.Fatalf("ValidateSeccompProfile = %v, want ErrMountRefused", err)
			}
			err := oci.ValidateMounts(fx.root, fx.mounts, fx.executable, profile, "", "")
			if !errors.Is(err, oci.ErrMountRefused) {
				t.Fatalf("ValidateMounts = %v, want ErrMountRefused", err)
			}
		})
	}
}

func TestValidateMountsAllowsWorkOnlyForExecuteStep(t *testing.T) {
	fx := newWorkerFixture(t, "")
	workRoot := mkdirOwner(t, filepath.Join(fx.root, "work"))
	mounts := append(slices.Clone(fx.mounts), attempt.MountSpec{
		Source: workRoot, Target: attempt.ContainerWorkDir,
	})
	spec := fx.spec(mounts)
	spec.Task = attempt.AttemptTaskExecuteStep
	assertExecuteMountsAccepted(t, fx, spec, mounts, workRoot)
	for _, task := range []string{"", "probe", "complete", "plan"} {
		assertNonExecuteRefusesWork(t, fx, mounts, task)
	}
	assertExecuteTaskNeedsFiveMounts(t, fx, spec.Task)
	assertHostileWorkMountsRefused(t, fx, mounts, spec.Task, workRoot)
}

func assertExecuteMountsAccepted(
	t *testing.T, fx workerFixture, spec attempt.WorkerRunSpec, mounts []attempt.MountSpec, workRoot string,
) {
	t.Helper()
	if err := oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, spec.Task, ""); err != nil {
		t.Fatalf("ValidateMounts execute-step: %v", err)
	}
	if _, err := oci.BuildWorkerRunArgs(spec, true); err != nil {
		t.Fatalf("BuildWorkerRunArgs execute-step: %v", err)
	}
	args, err := oci.BuildWorkerRunArgs(spec, false)
	if err != nil {
		t.Fatal(err)
	}
	want := bindMount(workRoot, attempt.ContainerWorkDir, false)
	if got := flagValues(args, mountFlag); !slices.Contains(got, want) || len(got) != 5 {
		t.Fatalf("mount flags = %q, want five with %q", got, want)
	}
}

func assertNonExecuteRefusesWork(t *testing.T, fx workerFixture, mounts []attempt.MountSpec, task string) {
	t.Helper()
	err := oci.ValidateMounts(fx.root, mounts, fx.executable, fx.seccompProfile, task, "")
	if !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("ValidateMounts(task %q) = %v, want ErrMountRefused", task, err)
	}
	other := fx.spec(mounts)
	other.Task = task
	if _, err := oci.BuildWorkerRunArgs(other, true); !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("BuildWorkerRunArgs(task %q) = %v, want ErrMountRefused", task, err)
	}
}

func assertExecuteTaskNeedsFiveMounts(t *testing.T, fx workerFixture, task string) {
	t.Helper()
	err := oci.ValidateMounts(fx.root, fx.mounts, fx.executable, fx.seccompProfile, task, "")
	if !errors.Is(err, oci.ErrMountRefused) {
		t.Fatalf("four mounts execute-step = %v, want ErrMountRefused", err)
	}
}

func assertHostileWorkMountsRefused(
	t *testing.T, fx workerFixture, mounts []attempt.MountSpec, task, workRoot string,
) {
	t.Helper()
	outside := mkdirOwner(t, filepath.Join(resolvedTempDir(t), "outside-work"))
	linkedWork := filepath.Join(fx.root, "work-link")
	if err := os.Symlink(workRoot, linkedWork); err != nil {
		t.Fatal(err)
	}
	cases := map[string][]attempt.MountSpec{
		"readonly work": replaceMount(mounts, attempt.ContainerWorkDir, attempt.MountSpec{
			Source: workRoot, Target: attempt.ContainerWorkDir, ReadOnly: true,
		}),
		"outside work": replaceMount(mounts, attempt.ContainerWorkDir, attempt.MountSpec{
			Source: outside, Target: attempt.ContainerWorkDir,
		}),
		"linked work": replaceMount(mounts, attempt.ContainerWorkDir, attempt.MountSpec{
			Source: linkedWork, Target: attempt.ContainerWorkDir,
		}),
		"sixth mount": append(slices.Clone(mounts), attempt.MountSpec{
			Source: filepath.Join(fx.root, "work"), Target: "/extra",
		}),
	}
	for name, hostile := range cases {
		err := oci.ValidateMounts(fx.root, hostile, fx.executable, fx.seccompProfile, task, "")
		if !errors.Is(err, oci.ErrMountRefused) {
			t.Fatalf("%s = %v, want ErrMountRefused", name, err)
		}
	}
}
