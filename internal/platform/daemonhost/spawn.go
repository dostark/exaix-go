package daemonhost

import (
	"errors"
	"os"
)

// DaemonLogFileName is the file in the runtime directory that receives a detached daemon's stdout and stderr.
const DaemonLogFileName = "daemon.log"

// ErrSpawnFailed reports a detached daemon that could not be started.
var ErrSpawnFailed = errors.New("spawn_failed")

// SpawnOptions describes one detached `exaix daemon --config <ConfigPath>` launch.
type SpawnOptions struct {
	// Executable is the absolute path of the exaix program.
	Executable string
	// ConfigPath is the absolute configuration path that the child receives.
	ConfigPath string
	// Root is the workspace root and the child's working directory.
	Root string
	// RuntimeDir is the runtime directory relative to Root. It holds the log.
	RuntimeDir string
	// Env is the child's complete environment.
	Env []string
}

// SpawnedDaemon is one detached daemon child.
type SpawnedDaemon struct {
	// PID is the child's process ID. The child is the daemon process itself.
	PID int
	// LogPath is the host path of the child's log.
	LogPath string
	// Exited closes when the child exits.
	Exited <-chan struct{}

	process *os.Process
	exitErr error
}

// exitError returns the child's wait result. It is valid once Exited is closed.
func (s *SpawnedDaemon) exitError() error { return s.exitErr }
