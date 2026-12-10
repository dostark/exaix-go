//go:build linux

package daemonhost

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const daemonLogMode = 0o600

// SpawnDetached starts `exaix daemon --config <path>` in a new session with its output in daemon.log.
// It returns once the child has started. The child keeps running after the caller exits.
func SpawnDetached(ctx context.Context, opts SpawnOptions) (*SpawnedDaemon, error) {
	if !filepath.IsAbs(opts.Executable) || !filepath.IsAbs(opts.ConfigPath) {
		return nil, ErrSpawnFailed
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	rtDir, err := OpenRuntimeDir(opts.Root, opts.RuntimeDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rtDir.Close() }()
	logFile, err := rtDir.openDaemonLog()
	if err != nil {
		return nil, err
	}
	defer func() { _ = logFile.Close() }()

	// The detached child outlives ctx, so ctx never cancels it.
	// #nosec G204 -- The argv is explicit and no shell parses it; the caller resolves the executable.
	cmd := exec.CommandContext(context.WithoutCancel(ctx), opts.Executable, "daemon", "--config", opts.ConfigPath)
	cmd.Dir = opts.Root
	cmd.Env = opts.Env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, errors.Join(ErrSpawnFailed, err)
	}
	exited := make(chan struct{})
	spawned := &SpawnedDaemon{
		PID:     cmd.Process.Pid,
		LogPath: filepath.Join(rtDir.path, DaemonLogFileName),
		Exited:  exited,
		process: cmd.Process,
	}
	go func() {
		spawned.exitErr = cmd.Wait()
		close(exited)
	}()
	return spawned, nil
}

// openDaemonLog truncates daemon.log, or creates it, as a regular 0600 file inside the runtime directory.
func (d *RuntimeDir) openDaemonLog() (*os.File, error) {
	info, err := d.root.Lstat(DaemonLogFileName)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil, info.Mode()&fs.ModeSymlink != 0, !info.Mode().IsRegular():
		return nil, ErrRuntimeDirUnsafe
	}
	file, err := d.root.OpenFile(DaemonLogFileName, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, daemonLogMode)
	if err != nil {
		return nil, ErrRuntimeDirUnsafe
	}
	if err := file.Chmod(daemonLogMode); err != nil {
		_ = file.Close()
		return nil, ErrRuntimeDirUnsafe
	}
	return file, nil
}

// Stop ends the child: SIGTERM asks for an ordered stop, and SIGKILL follows when ctx ends first.
// It returns once the child has exited and been reaped. Stopping an exited child does nothing.
func (s *SpawnedDaemon) Stop(ctx context.Context) error {
	select {
	case <-s.Exited:
		return nil
	default:
	}
	if err := s.process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	select {
	case <-s.Exited:
		return nil
	case <-ctx.Done():
	}
	if err := s.process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	<-s.Exited
	return nil
}
