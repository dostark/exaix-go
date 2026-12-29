//go:build linux

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/prefetch"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
	"github.com/dostark/exaix-go/internal/schemas"
)

//nolint:gocognit // The test checks each manifest refusal kind.
func TestDaemonDependencyManifestReaderBounds(t *testing.T) {
	reader := daemonDependencyManifestReader{}
	t.Run("reads known regular manifests", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		manifests, err := reader.ReadDependencyManifests(t.Context(), dir)
		if err != nil || len(manifests) != 1 || manifests[0].Name != "go.mod" ||
			string(manifests[0].Content) != "module fixture\n" {
			t.Fatalf("manifests = %+v, %v", manifests, err)
		}
	})
	t.Run("cancelled context refused", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := reader.ReadDependencyManifests(ctx, t.TempDir()); !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled", err)
		}
	})
	t.Run("relative path refused", func(t *testing.T) {
		_, err := reader.ReadDependencyManifests(t.Context(), "relative")
		if !errors.Is(err, errDependencyManifestRead) {
			t.Fatalf("error = %v, want errDependencyManifestRead", err)
		}
	})
	t.Run("oversize refused", func(t *testing.T) {
		dir := t.TempDir()
		raw := []byte(strings.Repeat("a", daemon.MaxDependencyManifestBytes+1))
		if err := os.WriteFile(filepath.Join(dir, "go.mod"), raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.ReadDependencyManifests(t.Context(), dir); !errors.Is(err, errDependencyManifestRead) {
			t.Fatalf("error = %v, want errDependencyManifestRead", err)
		}
	})
	t.Run("symlink refused", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(dir, "real.mod")
		if err := os.WriteFile(target, []byte("module fixture\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(target, filepath.Join(dir, "go.mod")); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.ReadDependencyManifests(t.Context(), dir); !errors.Is(err, errDependencyManifestRead) {
			t.Fatalf("error = %v, want errDependencyManifestRead", err)
		}
	})
	t.Run("non-regular refused", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, "go.mod"), 0o700); err != nil {
			t.Fatal(err)
		}
		if _, err := reader.ReadDependencyManifests(t.Context(), dir); !errors.Is(err, errDependencyManifestRead) {
			t.Fatalf("error = %v, want errDependencyManifestRead", err)
		}
	})
}

type rcPersistentProcessRunner struct {
	mu    sync.Mutex
	calls []oci.ProcessRequest
	fn    func(oci.ProcessRequest) (oci.RawProcessOutput, error)
}

func (r *rcPersistentProcessRunner) run(
	_ context.Context, req oci.ProcessRequest,
) (oci.RawProcessOutput, error) {
	r.mu.Lock()
	r.calls = append(r.calls, req)
	fn := r.fn
	r.mu.Unlock()
	return fn(req)
}

func (r *rcPersistentProcessRunner) lastRunArgs() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var args []string
	for _, call := range r.calls {
		if len(call.Args) > 0 && call.Args[0] == "run" {
			args = append([]string(nil), call.Args...)
		}
	}
	return args
}

const rcPodmanInfoFixture = `{"version":{"Version":"4.9.0"},"host":{"os":"linux","arch":"amd64",` +
	`"kernel":"6.8.0","cgroupVersion":"2","security":{"rootless":true,"seccompEnabled":true,` +
	`"apparmorEnabled":false,"selinuxEnabled":false}}}`

func TestDaemonCommandRunnerMapsSpecAndResult(t *testing.T) {
	work := resolvedTempDir(t)
	deps := resolvedTempDir(t)
	driver := &rcPersistentProcessRunner{fn: func(req oci.ProcessRequest) (oci.RawProcessOutput, error) {
		if len(req.Args) == 0 {
			return oci.RawProcessOutput{}, nil
		}
		switch req.Args[0] {
		case "info":
			return oci.RawProcessOutput{ExitCode: 0, Stdout: rcPodmanInfoFixture}, nil
		case "run":
			if !strings.Contains(strings.Join(req.Args, " "), "echo hello") {
				return oci.RawProcessOutput{}, errors.New("command missing from podman args")
			}
			return oci.RawProcessOutput{
				ExitCode: 7, Stdout: "out", Stderr: "err", StdoutCut: true, StderrCut: false,
			}, nil
		case "rm":
			return oci.RawProcessOutput{ExitCode: 0}, nil
		case "inspect":
			return oci.RawProcessOutput{ExitCode: 1, Stderr: "Error: no such object"}, nil
		default:
			return oci.RawProcessOutput{}, errors.New("unexpected podman subcommand")
		}
	}}
	adapter, err := oci.NewAdapter(driver.run, attempt.BackendPodman)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	runner := daemonCommandRunner{adapter: adapter}
	result, err := runner.RunCommand(t.Context(), daemon.CommandRunSpec{
		CommandID: "22222222-3333-4444-8555-666666666666",
		Command:   []string{"echo", "hello"},
		WorkRoot:  work, WorkDir: work, DepsRoot: deps, DepsDir: deps,
		Config: daemonRunCommandConfig(),
	})
	if err != nil {
		t.Fatalf("RunCommand: %v", err)
	}
	if result.ExitCode != 7 || result.Stdout != "out" || result.Stderr != "err" || !result.Truncated {
		t.Fatalf("result = %+v", result)
	}
	args := driver.lastRunArgs()
	if len(args) == 0 || !strings.Contains(strings.Join(args, " "), "echo hello") {
		t.Fatalf("podman run args = %v", args)
	}
}

func TestDaemonDependencyPrefetcherMapsBindingAndResult(t *testing.T) {
	trusted := resolvedTempDir(t)
	writeScript := func(dir, name, body string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeScript(trusted, "go", "#!/bin/sh\nprintf 'prefetched\\n'\n")
	work := resolvedTempDir(t)
	if err := os.WriteFile(filepath.Join(work, "go.mod"), []byte("module fixture\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	deps := resolvedTempDir(t)
	adapter, err := prefetch.NewAdapter(
		[]string{trusted}, []oci.ProcessEnvironment{{Key: "PATH", Value: "/usr/bin:/bin"}},
	)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	binding := cmdRegistryBinding(t, l0.ToolchainGo)
	fetcher := daemonDependencyPrefetcher{adapter: adapter}
	result, err := fetcher.Prefetch(t.Context(), daemon.DependencyPrefetchRequest{
		Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: deps,
		Timeout: 10 * time.Second, Registry: binding,
	})
	if err != nil {
		t.Fatalf("Prefetch: %v", err)
	}
	if result.Toolchain != l0.ToolchainGo || result.ExitCode != 0 ||
		!strings.Contains(result.Output, "prefetched") {
		t.Fatalf("result = %+v", result)
	}
	missingTrusted := resolvedTempDir(t)
	missingAdapter, err := prefetch.NewAdapter(
		[]string{missingTrusted}, []oci.ProcessEnvironment{{Key: "PATH", Value: "/usr/bin:/bin"}},
	)
	if err != nil {
		t.Fatalf("NewAdapter: %v", err)
	}
	if _, err = (daemonDependencyPrefetcher{adapter: missingAdapter}).Prefetch(
		t.Context(), daemon.DependencyPrefetchRequest{
			Toolchain: l0.ToolchainGo, WorkDir: work, DepsDir: resolvedTempDir(t),
			Timeout: 10 * time.Second, Registry: binding,
		},
	); !errors.Is(err, prefetch.ErrBinaryUnavailable) {
		t.Fatalf("missing binary error = %v, want ErrBinaryUnavailable", err)
	}
}

func cmdRegistryBinding(t *testing.T, toolchain l0.Toolchain) broker.EgressDestinationBinding {
	t.Helper()
	origin, ok := l0.DependencyRegistryOrigin(toolchain)
	if !ok {
		t.Fatalf("no registry origin for %q", toolchain)
	}
	cfg := schemas.SecurityEgressConfig{
		MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
		Destinations: []schemas.EgressDestination{{
			ID: "registry", Origin: origin,
			Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
			MaxClassification: leaf.DataClassificationInternal,
		}},
	}
	binding, decision := broker.AuthorizeDestinationEgress(cfg, []string{strings.TrimPrefix(origin, "https://")},
		broker.EgressDestinationRequest{
			AttemptID: "dependency-test", TraceID: "trace-test", ConfigGeneration: "gen-1",
			Origin: origin, Purpose: leaf.EgressPurposeGeneration,
			Classification: leaf.DataClassificationInternal, Ordinal: 1,
			Body: []byte("dependency-prefetch:" + string(toolchain)),
		})
	if !decision.Allowed || !binding.Valid() {
		t.Fatalf("registry binding = %+v, %+v", binding, decision)
	}
	return binding
}

func daemonRunCommandConfig() schemas.RunCommandConfig {
	return schemas.RunCommandConfig{
		Enabled: true, Image: "docker.io/library/golang@sha256:" +
			"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		TimeoutMS: 120000, StallTimeoutMS: 30000, MaxOutputBytes: 1 << 20,
		MemoryLimit: "2g", CPULimit: "2.0", PIDsLimit: 64,
		TmpfsLimit: "256m", WorkDiskLimit: "1g",
	}
}

func resolvedTempDir(t *testing.T) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return resolved
}

type rcWorkerWithoutRunCommand struct{}

func (rcWorkerWithoutRunCommand) Ping(context.Context) error { return nil }
func (rcWorkerWithoutRunCommand) ReportResult(context.Context, attempt.WorkerReport) error {
	return nil
}

func (rcWorkerWithoutRunCommand) ExecutionTurn(
	context.Context, l0.ProviderRoundRequest, []attempt.ParseErrorEntry, []attempt.ToolResultEntry,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, nil
}
func (rcWorkerWithoutRunCommand) Refused(context.Context, attempt.IPCRefusal) {}

type rcWorkerWithRunCommand struct {
	rcWorkerWithoutRunCommand
	result workeripc.RunCommandResult
	err    error
	calls  []daemon.RunCommandRequest
}

func (w *rcWorkerWithRunCommand) RunCommand(
	_ context.Context, request daemon.RunCommandRequest,
) (daemon.RunCommandResult, error) {
	w.calls = append(w.calls, request)
	if w.err != nil {
		return daemon.RunCommandResult{}, w.err
	}
	return daemon.RunCommandResult{
		ExitCode: w.result.ExitCode, Stdout: w.result.Stdout,
		Stderr: w.result.Stderr, Truncated: w.result.Truncated,
	}, nil
}

func TestDaemonWorkerHandlerRunCommandMapsAndRefusesMissingInner(t *testing.T) {
	handler := daemonWorkerHandler{inner: rcWorkerWithoutRunCommand{}}
	if _, err := handler.RunCommand(t.Context(), workeripc.RunCommandRequest{
		Command: "go", Args: []string{"test"},
	}); err == nil || err.Error() != "run_command_unavailable" {
		t.Fatalf("missing inner RunCommand error = %v, want run_command_unavailable", err)
	}
	inner := &rcWorkerWithRunCommand{result: workeripc.RunCommandResult{
		ExitCode: 2, Stdout: "out", Stderr: "err", Truncated: true,
	}}
	res, err := daemonWorkerHandler{inner: inner}.RunCommand(t.Context(), workeripc.RunCommandRequest{
		Command: "go", Args: []string{"test", "./..."}, Cwd: "pkg",
	})
	if err != nil || res.ExitCode != 2 || res.Stdout != "out" || res.Stderr != "err" || !res.Truncated {
		t.Fatalf("result = %+v, %v", res, err)
	}
	if len(inner.calls) != 1 || inner.calls[0].Command != "go" ||
		strings.Join(inner.calls[0].Args, " ") != "test ./..." || inner.calls[0].Cwd != "pkg" {
		t.Fatalf("inner calls = %+v", inner.calls)
	}
}
