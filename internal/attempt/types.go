package attempt

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

// ErrBackendUnqualified reports that the OCI runtime backend is missing, unreachable, or lost mid-run.
var ErrBackendUnqualified = errors.New(ReasonUnqualifiedBackend)

// ErrImageNotPresent reports that the digest-pinned image is absent from the local OCI store under --pull=never.
var ErrImageNotPresent = errors.New(ReasonImageNotPresent)

// BackendKind selects which OCI runtime backend to qualify.
type BackendKind string

const (
	// BackendAuto selects podman when available and falls back to docker.
	BackendAuto BackendKind = "auto"
	// BackendPodman selects the Podman OCI CLI backend.
	BackendPodman BackendKind = "podman"
	// BackendDocker selects the Docker OCI CLI backend.
	BackendDocker BackendKind = "docker"

	// ProfileClassLinuxRootless classifies rootless Linux Podman or Docker.
	ProfileClassLinuxRootless = "linux_rootless_oci"
	// ProfileClassLinuxRootful classifies rootful Linux Docker.
	ProfileClassLinuxRootful = "linux_rootful_oci"
	// ProfileClassUnsupported classifies non-Linux or unqualified host profiles.
	ProfileClassUnsupported = "unsupported_profile"

	// OutcomeOK reports a zero exit code.
	OutcomeOK = "ok"
	// OutcomeFailed reports a non-zero exit code.
	OutcomeFailed = "failed"
	// OutcomeCanceled reports a canceled attempt context.
	OutcomeCanceled = "canceled"
	// OutcomeTimedOut reports an expired attempt deadline.
	OutcomeTimedOut = "timed_out"
	// OutcomeQuarantined reports failed or unverified container cleanup.
	OutcomeQuarantined = "quarantined"

	// CheckStatusPass marks a passed qualification check.
	CheckStatusPass = "PASS"
	// CheckStatusFail marks a failed qualification check.
	CheckStatusFail = "FAIL"

	// ReasonOK reports a passed check with no issue.
	ReasonOK = "ok"
	// ReasonUnqualifiedBackend reports an absent, unreachable, or unqualified OCI backend.
	ReasonUnqualifiedBackend = "unqualified_backend"
	// ReasonUnsupportedProfile reports a non-Linux or unsupported host profile.
	ReasonUnsupportedProfile = "unsupported_profile"
	// ReasonImageNotPresent reports a missing local digest-pinned image under --pull=never.
	ReasonImageNotPresent = "image_not_present"
	// ReasonQuarantined reports that container removal could not be verified.
	ReasonQuarantined = "quarantined"
	// ReasonRuntimeError reports an unexpected runtime execution error.
	ReasonRuntimeError = "runtime_error"

	// CheckBackendAttestation names check 1 (OCI runtime profile attestation).
	CheckBackendAttestation = "backend_attestation"

	// LogQualifyStarted is the slog record emitted when qualification starts.
	LogQualifyStarted = "attempt.qualify.started"
	// LogBackendAttested is the slog record emitted after runtime attestation.
	LogBackendAttested = "attempt.backend.attested"
	// LogCheckFinished is the slog record emitted after each qualification check.
	LogCheckFinished = "attempt.check.finished"
	// LogCleanupQuarantined is the slog record emitted when container removal cannot be verified.
	LogCleanupQuarantined = "attempt.cleanup.quarantined"
	// LogQualifyFinished is the slog record emitted when qualification completes.
	LogQualifyFinished = "attempt.qualify.finished"

	// DefaultQualifyTimeout is the default per-probe timeout.
	DefaultQualifyTimeout = 30 * time.Second
	// MinQualifyTimeout is the shortest accepted per-probe timeout.
	MinQualifyTimeout = 5 * time.Second
	// MaxQualifyTimeout is the longest accepted per-probe timeout.
	MaxQualifyTimeout = 300 * time.Second
	// DefaultCleanupTimeout is the bounded deadline for post-cancel container removal.
	DefaultCleanupTimeout = 10 * time.Second
	// DefaultPIDsLimit is the default maximum process count inside an attempt container.
	DefaultPIDsLimit = 64
	// MaxPIDsLimit is the upper bound for an attempt container PID limit.
	MaxPIDsLimit = 1024
	// DefaultMemoryLimit is the default memory cap for an attempt container.
	DefaultMemoryLimit = "256m"
	// DefaultCPUsLimit is the default CPU quota for an attempt container.
	DefaultCPUsLimit = "1.0"
	// DefaultScratchLimit is the default tmpfs size cap for /tmp.
	DefaultScratchLimit = "64m"
	// DefaultNofileLimit is the default open-file descriptor ulimit.
	DefaultNofileLimit = "256:256"
	// AttemptContainerUser is the unprivileged UID:GID used inside attempt containers.
	AttemptContainerUser = "65532:65532"
)

// ProfileAttestation records the attested OCI runtime security profile.
type ProfileAttestation struct {
	Backend       BackendKind `json:"backend"`
	ProfileClass  string      `json:"profile_class"`
	Version       string      `json:"version"`
	KernelVersion string      `json:"kernel_version"`
	OSArch        string      `json:"os_arch"`
	Rootless      bool        `json:"rootless"`
	CgroupsV2     bool        `json:"cgroups_v2"`
	SwapLimit     bool        `json:"swap_limit"`
	Seccomp       string      `json:"seccomp"`
	LSM           string      `json:"lsm"`
	NetworkNone   bool        `json:"network_none"`
	Qualified     bool        `json:"qualified"`
	Reasons       []string    `json:"reasons,omitempty"`
}

// AttemptSpec defines one isolated container invocation.
type AttemptSpec struct {
	AttemptID    string
	ImageDigest  string
	Command      []string
	ScratchLimit string
	PIDsLimit    int
	MemoryLimit  string
	CPUsLimit    string
	NofileLimit  string
	Timeout      time.Duration
}

// AttemptOutcome records the observed result and cleanup status of one container attempt.
type AttemptOutcome struct {
	ExitCode    int
	Stdout      string
	Stderr      string
	Category    string
	CleanedUp   bool
	Quarantined bool
}

// CheckResult records the outcome of one qualification check.
type CheckResult struct {
	Name      string `json:"name"`
	Passed    bool   `json:"passed"`
	Status    string `json:"status"`
	Reason    string `json:"reason"`
	AttemptID string `json:"attempt_id,omitempty"`
}

// QualificationReport is the complete JSON and text report emitted by Qualify.
type QualificationReport struct {
	Timestamp   string             `json:"timestamp"`
	QualifyID   string             `json:"qualify_id"`
	Qualified   bool               `json:"qualified"`
	ImageDigest string             `json:"image_digest"`
	Profile     ProfileAttestation `json:"profile"`
	Checks      []CheckResult      `json:"checks"`
}

// QualifyConfig configures one pure qualification run with injected host dependencies.
type QualifyConfig struct {
	Backend     BackendKind
	ImageDigest string
	Timeout     time.Duration
	Now         func() time.Time
	NewID       func() (string, error)
	Logger      *slog.Logger
}

// Runtime is the platform seam used by Qualify to attest the OCI runtime.
type Runtime interface {
	Attest(ctx context.Context, preferred BackendKind) (ProfileAttestation, error)
}
