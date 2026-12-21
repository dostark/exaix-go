package daemonhost

import (
	"errors"
	"path/filepath"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	runtimeDirMode        = 0o700
	lockFileMode          = 0o600
	socketFileMode        = 0o600
	groupOtherMask        = 0o077
	lockFileName          = "daemon.lock"
	unixNetwork           = "unix"
	maxSocketPathBytes    = 107
	maxControlConns       = 8
	maxControlLineBytes   = 1024
	maxPortalRequestBytes = 8192
	// The request-submit frame holds one base64 document plus 4 KiB of framing.
	requestSubmitFrameBytes = 4 << 10
	base64BlockBytes        = 3
	base64BlockPadding      = 2
	base64BlockEncoded      = 4
	maxRequestSubmitBytes   = requestSubmitFrameBytes +
		base64BlockEncoded*((schemas.MaxDocumentBytes+base64BlockPadding)/base64BlockBytes)
	maxControlRespBytes    = 4096
	controlMessageDeadline = 5
	busyWriteDeadlineMs    = 100
	foreignDrainMs         = 250
)

const (
	// SocketFileName is the daemon control socket in the runtime directory.
	SocketFileName = "daemon.sock"
	// JournalFileName is the activity journal database in the runtime directory.
	JournalFileName = "journal.db"
)

// controlOpContext names the operation of one exchange. It selects the response size limit.
type controlOpContext struct {
	Op         string
	Completion bool
}

var (
	// ErrUnsupportedProfile reports a host platform that does not support the solo daemon profile.
	ErrUnsupportedProfile = errors.New("unsupported_profile")
	// ErrRuntimeDirUnsafe reports a runtime directory that fails path, ownership, mode, or symlink checks.
	ErrRuntimeDirUnsafe = errors.New("runtime_dir_unsafe")
	// ErrAlreadyRunning reports a workspace lock already held by another daemon process.
	ErrAlreadyRunning = errors.New("already_running")
	// ErrNotRunning reports an absent runtime directory or daemon endpoint.
	ErrNotRunning = errors.New("not_running")
	// ErrEndpointUnsafe reports a daemon.sock path that is not a socket owned by the effective user.
	ErrEndpointUnsafe = errors.New("endpoint_unsafe")
	// ErrEndpointPathTooLong reports a Unix socket path exceeding the Linux 107-byte limit.
	ErrEndpointPathTooLong = errors.New("endpoint_path_too_long")
	// ErrControlUnavailable reports a control endpoint that accepted a connection but failed to answer.
	ErrControlUnavailable = errors.New("unavailable")
	// ErrStopTimeout reports that an accepted stop request did not finish within the stop deadline.
	ErrStopTimeout = errors.New("stop_timeout")
)

// validateRuntimeRelPath checks that an authored runtime path is local, non-empty, and not ".".
func validateRuntimeRelPath(runtimeDir string) ([]string, error) {
	if runtimeDir == "" || runtimeDir == "." || !filepath.IsLocal(runtimeDir) {
		return nil, ErrRuntimeDirUnsafe
	}
	cleaned := filepath.ToSlash(filepath.Clean(runtimeDir))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "/") || strings.HasPrefix(cleaned, "../") {
		return nil, ErrRuntimeDirUnsafe
	}
	parts := strings.Split(cleaned, "/")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." {
			return nil, ErrRuntimeDirUnsafe
		}
	}
	return parts, nil
}
