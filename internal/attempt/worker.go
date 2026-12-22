package attempt

import (
	"errors"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/leaf"
)

// ErrUnsupportedWorkerMode reports a worker mode outside the accepted set.
var ErrUnsupportedWorkerMode = errors.New("unsupported_worker_mode")

// ErrUnsupportedProfile reports a host profile that cannot run worker attempts.
var ErrUnsupportedProfile = errors.New(ReasonUnsupportedProfile)

// ErrRemovalUnverified reports a worker container whose removal was not verified.
var ErrRemovalUnverified = errors.New("removal_unverified")

// WorkerMode selects the filesystem boundary of one worker attempt.
type WorkerMode string

// WorkerModeSandboxed mounts no portal content. It is the only accepted mode.
const WorkerModeSandboxed WorkerMode = "sandboxed"

// EntryKind classifies one staging tree entry by its Lstat type.
type EntryKind string

// AttemptLanguage selects language-matched skills for an attempt.
type AttemptLanguage string

const (
	// EntryKindRegular marks a regular file.
	EntryKindRegular EntryKind = "regular"
	// EntryKindDir marks a directory.
	EntryKindDir EntryKind = "dir"
	// EntryKindSymlink marks a symbolic link.
	EntryKindSymlink EntryKind = "symlink"
	// EntryKindSpecial marks a FIFO, socket or device.
	EntryKindSpecial EntryKind = "special"

	// AttemptLanguageGo selects skills for Go source files.
	AttemptLanguageGo AttemptLanguage = "go"
	// AttemptLanguageTS selects skills for TypeScript source files.
	AttemptLanguageTS AttemptLanguage = "ts"
)

const (
	// ContainerAssetsDir is the read-only asset mount inside the worker container.
	ContainerAssetsDir = "/assets"
	// ContainerStagingDir is the writable staging mount inside the worker container.
	ContainerStagingDir = "/staging"
	// ContainerWorkerSocket is the per-attempt IPC socket inside the worker container.
	ContainerWorkerSocket = "/run/exaix/worker.sock"
	// ContainerExecutable is the read-only daemon executable inside the worker container.
	ContainerExecutable = "/opt/exaix/bin/exaix"
	// ContainerScratchDir is the bounded tmpfs scratch directory inside the worker container.
	ContainerScratchDir = "/tmp"
	// EnvAttemptToken names the variable that carries the attempt token in the env file.
	EnvAttemptToken = "EXA_ATTEMPT_TOKEN" //nolint:gosec // Environment variable name, not a credential.
	// EnvCompletionTimeoutMS carries the completion attempt budget in milliseconds.
	EnvCompletionTimeoutMS = "EXA_ATTEMPT_COMPLETE_TIMEOUT_MS"

	// IPCOpPing names the worker liveness operation.
	IPCOpPing = "ping"
	// IPCOpReportResult names the worker result report operation.
	IPCOpReportResult = "report_result"
	// IPCOpProviderComplete names the authenticated single completion operation.
	IPCOpProviderComplete = "provider_complete"
	// IPCOpPlanComplete names the authenticated single planning operation.
	IPCOpPlanComplete = "plan_complete"
	// IPCOpUnknown names any operation outside the accepted set.
	IPCOpUnknown = "unknown"
	// IPCReasonUnauthorized reports a missing, wrong or cross-attempt token.
	IPCReasonUnauthorized = "unauthorized"
	// IPCReasonBadRequest reports a malformed, oversized or unknown request.
	IPCReasonBadRequest = "bad_request"
	// IPCReasonScopeDenied reports a request outside the attempt scope.
	IPCReasonScopeDenied = "scope_denied"

	// StagingViolationSymlink reports a symbolic link in the staging tree.
	StagingViolationSymlink = "symlink_found"
	// StagingViolationSpecialFile reports a FIFO, socket or device in the staging tree.
	StagingViolationSpecialFile = "special_file"
	// StagingViolationHardLink reports a regular file with more than one link.
	StagingViolationHardLink = "hard_link"
	// StagingViolationPathEscape reports an empty, absolute or non-canonical relative path.
	StagingViolationPathEscape = "path_escape"
	// StagingViolationTooDeep reports a path deeper than the policy allows.
	StagingViolationTooDeep = "too_deep"
	// StagingViolationFileTooLarge reports a regular file over the per-file limit.
	StagingViolationFileTooLarge = "file_too_large"
	// StagingViolationTooManyFiles reports more regular files than the policy allows.
	StagingViolationTooManyFiles = "too_many_files"
	// StagingViolationBudgetExceeded reports regular files over the total byte budget.
	StagingViolationBudgetExceeded = "budget_exceeded"
	// StagingViolationExtension reports a file extension outside the allowed list.
	StagingViolationExtension = "extension_not_allowed"

	// DefaultStagingMaxFiles is the default regular-file limit of a staging tree.
	DefaultStagingMaxFiles = 256
	// DefaultStagingMaxBytes is the default total byte budget of a staging tree.
	DefaultStagingMaxBytes int64 = 16 << 20
	// DefaultStagingMaxFileBytes is the default size limit of one staged file.
	DefaultStagingMaxFileBytes int64 = 4 << 20
	// DefaultStagingMaxDepth is the default path segment limit in a staging tree.
	DefaultStagingMaxDepth = 8
	// MaxAssetFiles is the file limit of the read-only asset tree.
	MaxAssetFiles = 64
	// MaxAssetBytes is the total byte limit of the read-only asset tree.
	MaxAssetBytes int64 = 4 << 20
	// MaxAttemptSkills is the skill limit of one attempt.
	MaxAttemptSkills = 16
	// DefaultAttemptTimeout is the default worker attempt timeout.
	DefaultAttemptTimeout = 60 * time.Second
	// MinAttemptTimeout is the shortest accepted worker attempt timeout.
	MinAttemptTimeout = 5 * time.Second
	// MaxAttemptTimeout is the longest accepted worker attempt timeout.
	MaxAttemptTimeout = 600 * time.Second
)

// MountSpec binds one validated host path into the worker container.
type MountSpec struct {
	Source   string
	Target   string
	ReadOnly bool
}

// WorkerRunSpec defines one worker container run with its mounts and env file.
type WorkerRunSpec struct {
	AttemptSpec

	Mode           WorkerMode
	Mounts         []MountSpec
	EnvFile        string
	SeccompProfile string
	// Task is the worker task name. Only AttemptTaskExecuteStep accepts the /work mount.
	Task string
}

// StagingOwnershipReport is host-identity evidence from trusted podman unshare inspection.
type StagingOwnershipReport struct {
	HostUID     uint32
	Entries     int
	DaemonOwned int
}

// StagingPolicy bounds the staging tree that a worker leaves behind.
// Nil or empty AllowedExts permits every extension. Zero limits permit nothing.
type StagingPolicy struct {
	MaxFiles      int
	MaxTotalBytes int64
	MaxFileBytes  int64
	MaxDepth      int
	AllowedExts   []string
}

// StagingEntry describes one Lstat entry of a staging tree, relative to its root.
type StagingEntry struct {
	RelPath string
	Kind    EntryKind
	Size    int64
	Links   uint64
	SHA256  string
}

// StagingReport records the accepted regular files and every policy violation.
type StagingReport struct {
	OK          bool
	Entries     []StagingEntry
	Violations  []string
	Quarantined bool
}

// AssetDigest names one asset file relative to the asset root and its SHA-256 digest.
type AssetDigest struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// WorkerReport is the untrusted result a worker reports over its IPC channel.
type WorkerReport struct {
	Assets               []AssetDigest     `json:"assets"`
	AssetsReadOnly       bool              `json:"assets_read_only"`
	SeccompProfileSHA256 string            `json:"seccomp_profile_sha256,omitempty"`
	StepResultSHA256     leaf.Digest       `json:"step_result_sha256,omitempty"`
	RefusedCalls         []RefusedCall     `json:"refused_calls,omitempty"`
	ParseErrors          []ParseErrorEntry `json:"parse_errors,omitempty"`
}

// IPCRefusal records one refused worker IPC request.
type IPCRefusal struct {
	Op     string
	Reason string
}

// RemovalProof shows that a worker container was removed cleanly.
// Only NewRemovalProof builds a valid proof.
type RemovalProof struct {
	attemptID string
}

// ParseWorkerMode accepts the sandboxed mode and refuses every other value.
func ParseWorkerMode(raw string) (WorkerMode, error) {
	if WorkerMode(raw) == WorkerModeSandboxed {
		return WorkerModeSandboxed, nil
	}
	return "", ErrUnsupportedWorkerMode
}

// AttemptLanguagePatterns returns the skill file patterns of a language.
func AttemptLanguagePatterns(lang AttemptLanguage) ([]string, bool) {
	switch lang {
	case AttemptLanguageGo:
		return []string{"*.go"}, true
	case AttemptLanguageTS:
		return []string{"*.ts", "*.tsx"}, true
	default:
		return nil, false
	}
}

// DefaultStagingPolicy returns the default staging limits with every extension permitted.
func DefaultStagingPolicy() StagingPolicy {
	return StagingPolicy{
		MaxFiles:      DefaultStagingMaxFiles,
		MaxTotalBytes: DefaultStagingMaxBytes,
		MaxFileBytes:  DefaultStagingMaxFileBytes,
		MaxDepth:      DefaultStagingMaxDepth,
	}
}

// EvaluateStaging checks staging entries against the policy.
// It accepts regular files and directories and quarantines every other finding.
func EvaluateStaging(entries []StagingEntry, policy StagingPolicy) StagingReport {
	var (
		accepted   []StagingEntry
		violations []string
		files      int
		total      int64
	)
	add := func(v string) {
		if !slices.Contains(violations, v) {
			violations = append(violations, v)
		}
	}
	for _, entry := range entries {
		segments, ok := stagingSegments(entry.RelPath)
		if !ok {
			add(StagingViolationPathEscape)
			continue
		}
		if len(segments) > policy.MaxDepth {
			add(StagingViolationTooDeep)
		}
		switch entry.Kind {
		case EntryKindDir:
			continue
		case EntryKindSymlink:
			add(StagingViolationSymlink)
			continue
		case EntryKindRegular:
		default:
			add(StagingViolationSpecialFile)
			continue
		}
		files++
		total += entry.Size
		if v := regularFileViolation(entry, policy); v != "" {
			add(v)
			continue
		}
		accepted = append(accepted, entry)
	}
	if files > policy.MaxFiles {
		add(StagingViolationTooManyFiles)
	}
	if total > policy.MaxTotalBytes {
		add(StagingViolationBudgetExceeded)
	}
	ok := len(violations) == 0
	return StagingReport{OK: ok, Entries: accepted, Violations: violations, Quarantined: !ok}
}

func regularFileViolation(entry StagingEntry, policy StagingPolicy) string {
	switch {
	case entry.Links != 1:
		return StagingViolationHardLink
	case entry.Size < 0 || entry.Size > policy.MaxFileBytes:
		return StagingViolationFileTooLarge
	case len(policy.AllowedExts) > 0 && !slices.Contains(policy.AllowedExts, path.Ext(entry.RelPath)):
		return StagingViolationExtension
	default:
		return ""
	}
}

func stagingSegments(rel string) ([]string, bool) {
	if rel == "" || strings.HasPrefix(rel, "/") || strings.Contains(rel, `\`) {
		return nil, false
	}
	segments := strings.Split(rel, "/")
	for _, segment := range segments {
		if segment == "" || segment == "." || segment == ".." {
			return nil, false
		}
	}
	return segments, true
}

// NewRemovalProof builds a proof only for a cleaned-up, unquarantined attempt with an ID.
func NewRemovalProof(outcome AttemptOutcome, attemptID string) (RemovalProof, error) {
	if !outcome.CleanedUp || outcome.Quarantined || attemptID == "" {
		return RemovalProof{}, ErrRemovalUnverified
	}
	return RemovalProof{attemptID: attemptID}, nil
}

// Valid reports whether the proof came from NewRemovalProof.
func (p RemovalProof) Valid() bool {
	return p.attemptID != ""
}

// AttemptID returns the attempt that the proof covers.
func (p RemovalProof) AttemptID() string {
	return p.attemptID
}

// AdmitWorker accepts only a rootless Podman profile, which supports the keep-id user namespace.
func AdmitWorker(profile ProfileAttestation) error {
	if profile.Backend != BackendPodman || profile.ProfileClass != ProfileClassLinuxRootless || !profile.Rootless {
		return ErrUnsupportedProfile
	}
	return nil
}
