package harness

import (
	"errors"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrDelegatesDisabled reports an attempt to run opt-in Mode B host delegation while [delegates] enabled=false.
var ErrDelegatesDisabled = errors.New("delegates_disabled")

// ExecuteRequest carries all inputs needed to execute one isolated external harness attempt.
type ExecuteRequest struct {
	AttemptID         string
	Manifest          schemas.HarnessManifest
	ManifestYAML      []byte
	WorkDir           string
	IPCDir            string
	Prompt            string
	Timeout           time.Duration
	Delegates         schemas.DelegatesConfig
	ObjectFormat      l0.GitObjectFormat
	BaseManifest      l0.TreeManifest
	HasBaseManifest   bool
	StepPlan          schemas.PlanStep
	IgnoreCheck       l0.IgnoreCheck
	UpstreamOrigin    string
	AllowLoopbackTest bool
	CredentialRef     string
	CredentialHeader  string
	CredentialPrefix  string
	AttemptToken      string
	AllowedPeerUIDs   []uint32
	SensitivityTaint  schemas.HandoverTaint
	AuthEnv           map[string]string
}

// ExecuteResult captures the process, security, and tree-scope outcome of a harness attempt.
type ExecuteResult struct {
	AttemptID       string
	HarnessID       string
	Transport       schemas.HarnessTransport
	IsolationMode   schemas.HarnessIsolationMode
	ExitCode        int
	Stdout          string
	Stderr          string
	ACPErrorCode    int
	ACPErrorMessage string
	LeakAborted     bool
	LeakReason      string
	StrippedPaths   []string
	Candidate       l0.TreeManifest
	Changes         []l0.TreeChange
	ScopeDecision   l0.ScopeDecision
	Quarantined     bool
	RefusalReason   string
	Source          string
}
