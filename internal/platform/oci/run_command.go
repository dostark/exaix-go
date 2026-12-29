package oci

import (
	"errors"

	"github.com/dostark/exaix-go/internal/schemas"
)

// Run command structured log record names and output bounds.
const (
	// EventRunCommandStarted names the log record of one launched command container.
	EventRunCommandStarted = "oci.run_command.started"
	// EventRunCommandFinished names the log record of one finished command container.
	EventRunCommandFinished = "oci.run_command.finished"
	// CommandOutputExcerptBytes is the total head-and-tail output excerpt kept for one command stream.
	CommandOutputExcerptBytes = 48 << 10
)

// Run command refusal errors.
var (
	// ErrCommandRefused reports a command run spec outside the accepted limits or paths.
	ErrCommandRefused = errors.New("command_refused")
	// ErrCommandCleanup reports a command container that could not be removed and verified.
	ErrCommandCleanup = errors.New("command_cleanup_failed")
	// ErrWorkDiskLimit reports a work tree over the configured WorkDiskLimit byte cap.
	ErrWorkDiskLimit = errors.New("work_disk_limit_exceeded")
)

// CommandRunSpec defines one dedicated rootless Podman command container run.
type CommandRunSpec struct {
	CommandID string
	Command   []string
	// WorkRoot is the caller-supplied trusted workspace root that must contain WorkDir.
	WorkRoot string
	WorkDir  string
	// DepsRoot is the caller-supplied allowed prefetch root that must contain DepsDir.
	DepsRoot     string
	DepsDir      string
	Cwd          string
	WorkReadOnly bool
	Config       schemas.RunCommandConfig
}

// CommandRunResult is the bounded outcome of one command container run.
type CommandRunResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
}
