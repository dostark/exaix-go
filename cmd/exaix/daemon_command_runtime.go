package main

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/platform/oci"
	"github.com/dostark/exaix-go/internal/platform/prefetch"
)

var errDependencyManifestRead = errors.New("dependency_manifest_read_refused")

type daemonCommandRuntime struct {
	runner     daemon.CommandRunner
	prefetcher daemon.DependencyPrefetcher
	manifests  daemon.DependencyManifestReader
}

// openDaemonCommandRuntime builds the command container runner, host prefetcher and manifest reader.
func openDaemonCommandRuntime(logger *slog.Logger) (daemonCommandRuntime, bool) {
	adapter, err := newDaemonOCIAdapter(logger)
	if err != nil {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, err.Error())
		return daemonCommandRuntime{}, false
	}
	hostEnv, err := oci.BuildHostCLIEnv(ociBootEnvironment())
	if err != nil {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, attemptReasonHostEnv)
		return daemonCommandRuntime{}, false
	}
	prefetchAdapter, err := prefetch.NewAdapter(attemptTrustedDirs(), hostEnv)
	if err != nil {
		logger.Warn(recordAttemptsUnavailable, daemonFieldReason, err.Error())
		return daemonCommandRuntime{}, false
	}
	return daemonCommandRuntime{
		runner:     daemonCommandRunner{adapter: adapter},
		prefetcher: daemonDependencyPrefetcher{adapter: prefetchAdapter},
		manifests:  daemonDependencyManifestReader{},
	}, true
}

type daemonCommandRunner struct {
	adapter *oci.Adapter
}

func (r daemonCommandRunner) RunCommand(
	ctx context.Context, spec daemon.CommandRunSpec,
) (daemon.CommandRunResult, error) {
	result, err := r.adapter.RunCommand(ctx, oci.CommandRunSpec{
		CommandID: spec.CommandID, Command: spec.Command,
		WorkRoot: spec.WorkRoot, WorkDir: spec.WorkDir,
		DepsRoot: spec.DepsRoot, DepsDir: spec.DepsDir,
		Cwd: spec.Cwd, WorkReadOnly: spec.WorkReadOnly, Config: spec.Config,
	})
	return daemon.CommandRunResult{
		ExitCode: result.ExitCode, Stdout: result.Stdout,
		Stderr: result.Stderr, Truncated: result.Truncated,
	}, err
}

type daemonDependencyPrefetcher struct {
	adapter *prefetch.Adapter
}

func (p daemonDependencyPrefetcher) Prefetch(
	ctx context.Context, req daemon.DependencyPrefetchRequest,
) (daemon.DependencyPrefetchResult, error) {
	result, err := p.adapter.Prefetch(ctx, prefetch.Request{
		Toolchain: req.Toolchain, WorkDir: req.WorkDir, DepsDir: req.DepsDir, Timeout: req.Timeout,
		Registry: req.Registry,
	})
	return daemon.DependencyPrefetchResult{
		Toolchain: result.Toolchain, ExitCode: result.ExitCode, Output: result.Output,
	}, err
}

type daemonDependencyManifestReader struct{}

func (daemonDependencyManifestReader) ReadDependencyManifests(
	ctx context.Context, workDir string,
) ([]daemon.DependencyManifest, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(workDir) || filepath.Clean(workDir) != workDir {
		return nil, errDependencyManifestRead
	}
	root, err := os.OpenRoot(workDir)
	if err != nil {
		return nil, errDependencyManifestRead
	}
	defer func() { _ = root.Close() }()
	names := []string{
		"go.mod", "go.work", ".npmrc", "pyproject.toml",
		"package.json", "package-lock.json", "requirements.txt",
	}
	manifests := make([]daemon.DependencyManifest, 0, len(names))
	for _, name := range names {
		info, statErr := root.Lstat(name)
		if errors.Is(statErr, fs.ErrNotExist) {
			continue
		}
		if statErr != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() ||
			info.Size() > daemon.MaxDependencyManifestBytes {
			return nil, errDependencyManifestRead
		}
		file, openErr := root.Open(name)
		if openErr != nil {
			return nil, errDependencyManifestRead
		}
		raw, readErr := io.ReadAll(io.LimitReader(file, daemon.MaxDependencyManifestBytes+1))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil || len(raw) > daemon.MaxDependencyManifestBytes {
			return nil, errDependencyManifestRead
		}
		manifests = append(manifests, daemon.DependencyManifest{Name: name, Content: raw})
	}
	return manifests, nil
}
