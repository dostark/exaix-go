package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// Run command journal actions, log records and exact offer refusal reasons.
const (
	// EventRunCommandDepUnavailable records one command result that needs a host dependency fetch.
	EventRunCommandDepUnavailable = "run_command.dependency_unavailable"
	// EventNeedsDependencyParked records one run parked for a dependency approval.
	EventNeedsDependencyParked = "run_command.needs_dependency_parked"
	// EventDependencyApproved records one committed dependency approval grant.
	EventDependencyApproved = "run_command.dependency_approved"
	// RecordRunCommandOfferWithheld names the log record of an omitted run_command offer.
	RecordRunCommandOfferWithheld = "run_command.offer_withheld"

	// RunCommandOfferDisabled reports the run_command config toggle is off.
	RunCommandOfferDisabled = "disabled"
	// RunCommandOfferNotPermitted reports the Blueprint does not permit run_command.
	RunCommandOfferNotPermitted = "not_permitted"
	// RunCommandOfferToolchainUnconfigured reports the command image is absent or invalid.
	RunCommandOfferToolchainUnconfigured = "toolchain_unconfigured"
	// RunCommandOfferRuntimeUnavailable reports the daemon has no command runner.
	RunCommandOfferRuntimeUnavailable = "runtime_unavailable"

	// DependencyReasonNotPending reports a run that is not parked for a dependency approval.
	DependencyReasonNotPending = "needs_dependency_not_pending"
	// DependencyReasonLocalOnly reports a local_only tainted dependency request.
	DependencyReasonLocalOnly = "dependency_local_only_refused"
	// DependencyReasonEgressDenied reports a refused dependency fetch egress policy.
	DependencyReasonEgressDenied = "dependency_egress_denied"
	// DependencyReasonManifestRefused reports a missing, oversized or escaping dependency manifest.
	DependencyReasonManifestRefused = "dependency_manifest_refused"
	// DependencyReasonAlreadyApproved reports a consumed dependency approval grant.
	DependencyReasonAlreadyApproved = "dependency_already_approved"
	// DependencyReasonPrefetchFailed reports a refused or failed host dependency prefetch.
	DependencyReasonPrefetchFailed = "dependency_prefetch_failed"

	// MaxDependencyManifestBytes bounds each dependency manifest read before manifest checks.
	MaxDependencyManifestBytes = 1 << 20
	// DependencyTaintLocalOnly marks a run whose data must stay on the host.
	DependencyTaintLocalOnly DependencyTaint = "local_only"

	parkReasonNeedsDependency = "needs_dependency"
	dependencyGrantPrefix     = "dep-"
	fieldToolchain            = "toolchain"
	fieldExitCode             = "exit_code"
	fieldTruncated            = "truncated"
)

// DependencyTaint marks the data sensitivity of a dependency fetch request.
type DependencyTaint string

// CommandRunSpec defines one isolated daemon-launched command container run.
type CommandRunSpec struct {
	CommandID    string
	Command      []string
	WorkRoot     string
	WorkDir      string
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

// CommandRunner runs one command in an isolated command container.
type CommandRunner interface {
	RunCommand(ctx context.Context, spec CommandRunSpec) (CommandRunResult, error)
}

// DependencyPrefetchRequest describes one approved host dependency prefetch.
type DependencyPrefetchRequest struct {
	Toolchain l0.Toolchain
	WorkDir   string
	DepsDir   string
	Timeout   time.Duration
	Registry  broker.EgressDestinationBinding
}

// DependencyPrefetchResult is the bounded outcome of one host dependency prefetch.
type DependencyPrefetchResult struct {
	Toolchain l0.Toolchain
	ExitCode  int
	Output    string
}

// DependencyPrefetcher runs one host dependency prefetch into a rooted cache.
type DependencyPrefetcher interface {
	Prefetch(ctx context.Context, req DependencyPrefetchRequest) (DependencyPrefetchResult, error)
}

// DependencyManifest is one bounded manifest read from a work directory.
type DependencyManifest struct {
	Name    string
	Content []byte
}

// DependencyManifestReader reads the dependency manifests of one work directory.
type DependencyManifestReader interface {
	ReadDependencyManifests(ctx context.Context, workDir string) ([]DependencyManifest, error)
}

// RunCommandRequest is one authenticated worker run_command request.
type RunCommandRequest struct {
	Command string
	Args    []string
	Cwd     string
}

// RunCommandResult is one bounded command result returned to the worker.
type RunCommandResult struct {
	ExitCode  int
	Stdout    string
	Stderr    string
	Truncated bool
}

// RunCommandHandler handles authenticated worker run_command requests.
type RunCommandHandler interface {
	RunCommand(ctx context.Context, request RunCommandRequest) (RunCommandResult, error)
}

// DependencyRequest describes one parked needs_dependency request.
type DependencyRequest struct {
	RunID          leaf.RunID
	TraceID        string
	Step           int
	Toolchain      l0.Toolchain
	WorkDir        string
	DepsDir        string
	Classification leaf.DataClassification
	Taint          DependencyTaint
}

type runCommandDepUnavailablePayload struct {
	RunID     leaf.RunID `json:"run_id"`
	TraceID   string     `json:"trace_id"`
	Reason    string     `json:"reason"`
	Toolchain string     `json:"toolchain,omitempty"`
}

type needsDependencyParkedPayload struct {
	RunID     leaf.RunID `json:"run_id"`
	TraceID   string     `json:"trace_id"`
	Reason    string     `json:"reason"`
	Toolchain string     `json:"toolchain,omitempty"`
}

type dependencyApprovedPayload struct {
	RunID      leaf.RunID `json:"run_id"`
	TraceID    string     `json:"trace_id"`
	GrantID    string     `json:"grant_id"`
	Toolchain  string     `json:"toolchain"`
	ApprovedBy string     `json:"approved_by"`
	Outcome    string     `json:"outcome"`
}

var (
	errDependencyNotPending     = errors.New(DependencyReasonNotPending)
	errDependencyLocalOnly      = errors.New(DependencyReasonLocalOnly)
	errDependencyEgressDenied   = errors.New(DependencyReasonEgressDenied)
	errDependencyManifestRefuse = errors.New(DependencyReasonManifestRefused)
	errDependencyAlreadyGranted = errors.New(DependencyReasonAlreadyApproved)
	errDependencyPrefetchFailed = errors.New(DependencyReasonPrefetchFailed)
	errRunCommandDenied         = errors.New("run_command_denied")
)

func runCommandOfferReason(
	snapshot PlanningConfigSnapshot, blueprint l1.LoadedBlueprint, runner CommandRunner,
) string {
	cfg := snapshot.Config.Tools.RunCommand
	if !cfg.Enabled {
		return RunCommandOfferDisabled
	}
	if !blueprintPermitsRunCommand(blueprint) {
		return RunCommandOfferNotPermitted
	}
	if !runCommandToolchainConfigured(cfg) {
		return RunCommandOfferToolchainUnconfigured
	}
	if runner == nil {
		return RunCommandOfferRuntimeUnavailable
	}
	return ""
}

func blueprintPermitsRunCommand(blueprint l1.LoadedBlueprint) bool {
	declared := blueprint.Frontmatter.PermittedTools
	if !declared.IsSet() {
		return false
	}
	for _, tool := range declared.Value {
		if l0.CanonicalizeToolName(tool) == string(leaf.ToolRunCommand) {
			return true
		}
	}
	return false
}

func runCommandToolchainConfigured(cfg schemas.RunCommandConfig) bool {
	return attempt.ValidateImageDigest(cfg.Image) == nil
}

func runCommandTaskEnabled(task attempt.ExecutionTask) bool {
	return slices.Contains(task.AllowedTools, string(leaf.ToolRunCommand))
}

func validDependencyRequest(req DependencyRequest) bool {
	if _, err := leaf.ParseRunID(string(req.RunID)); err != nil {
		return false
	}
	if req.TraceID == "" || req.Step < 1 || req.Toolchain == "" || req.WorkDir == "" || req.DepsDir == "" {
		return false
	}
	if req.Classification != leaf.DataClassificationInternal &&
		req.Classification != leaf.DataClassificationRestricted {
		return false
	}
	if req.Taint != "" && req.Taint != DependencyTaintLocalOnly {
		return false
	}
	return filepath.IsAbs(req.WorkDir) && filepath.Clean(req.WorkDir) == req.WorkDir &&
		filepath.IsAbs(req.DepsDir) && filepath.Clean(req.DepsDir) == req.DepsDir &&
		req.WorkDir != req.DepsDir
}

// dependencyTrust derives the trusted classification and dependency taint from the run portal config.
// A missing, duplicate or invalid portal entry fails closed with local_only taint.
func dependencyTrust(
	portals []schemas.PortalPermissions, alias string,
) (leaf.DataClassification, DependencyTaint) {
	if alias == "" {
		return leaf.DataClassificationRestricted, DependencyTaintLocalOnly
	}
	matched := 0
	var portal schemas.PortalPermissions
	for _, entry := range portals {
		if entry.Alias != alias {
			continue
		}
		matched++
		portal = entry
	}
	if matched != 1 {
		return leaf.DataClassificationRestricted, DependencyTaintLocalOnly
	}
	mode := leaf.SecurityModeSandboxed
	if portal.Security.IsSet() {
		mode = portal.Security.Value.Mode
	}
	classification, ok := leaf.ClassificationForSecurityMode(mode)
	if !ok {
		return leaf.DataClassificationRestricted, DependencyTaintLocalOnly
	}
	if classification.Exceeds(leaf.DataClassificationInternal) {
		return classification, DependencyTaintLocalOnly
	}
	return classification, ""
}

func parseDependencyToolchain(raw string) (l0.Toolchain, bool) {
	switch l0.Toolchain(raw) {
	case l0.ToolchainGo, l0.ToolchainNode, l0.ToolchainPython:
		return l0.Toolchain(raw), true
	default:
		return "", false
	}
}

func dependencyGrantID(
	runID leaf.RunID, step int, toolchain l0.Toolchain, occurrence int,
) string {
	identity := string(runID) + "\x00" + strconv.Itoa(step) + "\x00" + string(toolchain) +
		"\x00" + strconv.Itoa(occurrence)
	sum := sha256.Sum256([]byte(identity))
	return dependencyGrantPrefix + hex.EncodeToString(sum[:])[:32]
}

func dependencyParkOccurrence(events []schemas.FactoryEvent, runID leaf.RunID) int {
	escalation := deterministicEscalationID(runID, parkReasonNeedsDependency)
	occurrence := 0
	for _, event := range events {
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == string(runID) &&
			event.RunState.IsSet() && event.RunState.Value == leaf.RunStateParked &&
			event.EscalationID.IsSet() && string(event.EscalationID.Value) == escalation {
			occurrence++
		}
	}
	return occurrence
}

func appendRunCommandRow(
	ctx context.Context, runtime ExecutionRuntime, traceID, action string, payload any,
) error {
	id, err := runtime.NewID()
	if err != nil {
		return err
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = runtime.Journal.AppendInputs(ctx, []l1.JournalInput{{
		ID: id, TraceID: traceID, Actor: daemonActor, ActionType: action,
		Payload: raw, Timestamp: runtime.Clock(),
	}})
	return err
}

func dependencyGrantRecorded(events []schemas.FactoryEvent, grantID string) bool {
	for _, event := range events {
		if event.Type == schemas.FactoryEventGrantStateChanged && event.RecordID == grantID {
			return true
		}
	}
	return false
}

func latestParkEscalationID(events []schemas.FactoryEvent, runID leaf.RunID) string {
	for index := range events {
		event := events[len(events)-1-index]
		if event.Type == schemas.FactoryEventRunStateChanged && event.RecordID == string(runID) &&
			event.RunState.IsSet() {
			if event.RunState.Value == leaf.RunStateParked && event.EscalationID.IsSet() {
				return string(event.EscalationID.Value)
			}
			return ""
		}
	}
	return ""
}

func dependencyReason(err error) string {
	switch {
	case errors.Is(err, errDependencyNotPending):
		return DependencyReasonNotPending
	case errors.Is(err, errDependencyLocalOnly):
		return DependencyReasonLocalOnly
	case errors.Is(err, errDependencyEgressDenied):
		return DependencyReasonEgressDenied
	case errors.Is(err, errDependencyManifestRefuse):
		return DependencyReasonManifestRefused
	case errors.Is(err, errDependencyAlreadyGranted):
		return DependencyReasonAlreadyApproved
	case errors.Is(err, errDependencyPrefetchFailed):
		return DependencyReasonPrefetchFailed
	default:
		refusal, ok := errors.AsType[*l0.RunCommandError](err)
		if ok && strings.TrimSpace(refusal.Reason) != "" {
			return refusal.Reason
		}
		return DependencyReasonPrefetchFailed
	}
}
