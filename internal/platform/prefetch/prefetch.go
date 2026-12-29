package prefetch

import (
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/oci"
)

// DefaultTimeout is the bounded lifetime of one host prefetch when the request omits a timeout.
const DefaultTimeout = 5 * time.Minute

const (
	envPathKey      = "PATH"
	defaultHostPATH = "/usr/bin:/bin"
)

// Host prefetch refusal errors.
var (
	// ErrBinaryUnavailable reports a toolchain binary outside the trusted directories.
	ErrBinaryUnavailable = errors.New("toolchain_binary_unavailable")
	// ErrManifestEscape reports a work manifest or config that points outside the dependency cache.
	ErrManifestEscape = errors.New("manifest_escape_refused")
	// ErrManifestMissing reports a required toolchain manifest missing from the work tree.
	ErrManifestMissing = errors.New("manifest_missing")
	// ErrRootInvalid reports an unsafe or overlapping work or deps root.
	ErrRootInvalid = errors.New("prefetch_root_invalid")
	// ErrFetchFailed reports a refused or failed host toolchain fetch.
	ErrFetchFailed = errors.New("prefetch_failed")
	// ErrRegistryBinding reports a missing, mismatched or unapproved registry egress binding.
	ErrRegistryBinding = errors.New("prefetch_registry_binding_invalid")
)

// Request describes one approved host dependency prefetch into a rooted cache.
type Request struct {
	Toolchain l0.Toolchain
	WorkDir   string
	DepsDir   string
	Timeout   time.Duration
	// Registry is the approved broker egress binding that pins the package registry origin.
	Registry broker.EgressDestinationBinding
}

// Result is the bounded outcome of one host prefetch.
type Result struct {
	Toolchain l0.Toolchain
	ExitCode  int
	Output    string
}

// Adapter runs host toolchain prefetches with trusted binaries and a rooted /deps cache.
type Adapter struct {
	trustedDirs []string
	hostEnv     []oci.ProcessEnvironment
}

// NewAdapter constructs a host prefetch adapter with fixed trusted dirs and an explicit host environment.
func NewAdapter(trustedDirs []string, hostEnv []oci.ProcessEnvironment) (*Adapter, error) {
	if len(trustedDirs) == 0 {
		trustedDirs = oci.DefaultTrustedDirs()
	}
	if len(hostEnv) == 0 {
		hostEnv = []oci.ProcessEnvironment{{Key: envPathKey, Value: defaultHostPATH}}
	}
	return &Adapter{
		trustedDirs: append([]string(nil), trustedDirs...),
		hostEnv:     append([]oci.ProcessEnvironment(nil), hostEnv...),
	}, nil
}
