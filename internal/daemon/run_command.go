package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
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
	RunID     leaf.RunID
	TraceID   string
	Step      int
	Toolchain l0.Toolchain
	WorkDir   string
	DepsDir   string
	Taint     DependencyTaint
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
	step schemas.PlanStep,
) string {
	cfg := snapshot.Config.Tools.RunCommand
	if !cfg.Enabled {
		return RunCommandOfferDisabled
	}
	if !blueprintPermitsRunCommand(blueprint) {
		return RunCommandOfferNotPermitted
	}
	toolchains := stepRunCommandToolchains(step)
	if !runCommandToolchainConfigured(cfg, toolchains) {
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

func stepRunCommandToolchains(step schemas.PlanStep) []l0.Toolchain {
	toolchains := []l0.Toolchain{}
	if !step.Actions.IsSet() {
		return toolchains
	}
	for _, action := range step.Actions.Value {
		if l0.CanonicalizeToolName(action.Tool) != string(leaf.ToolRunCommand) {
			continue
		}
		program := runCommandActionProgram(action)
		if program == "" {
			continue
		}
		if toolchain, ok := l0.DetectToolchain(program); ok && !slices.Contains(toolchains, toolchain) {
			toolchains = append(toolchains, toolchain)
		}
	}
	return toolchains
}

func runCommandActionProgram(action schemas.PlanAction) string {
	raw, ok := action.Params["command"]
	if !ok || raw.Kind != schemas.KindString {
		return ""
	}
	return raw.Text
}

func runCommandToolchainConfigured(cfg schemas.RunCommandConfig, toolchains []l0.Toolchain) bool {
	if attempt.ValidateImageDigest(cfg.Image) != nil {
		return false
	}
	return !slices.Contains(toolchains, l0.Toolchain(""))
}

func validateRunCommandAction(action schemas.PlanAction) error {
	raw, err := l0.PlanParamsJSON(action.Params)
	if err != nil {
		return err
	}
	var params struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
		Cwd     string   `json:"cwd"`
	}
	if err := json.Unmarshal(raw, &params); err != nil {
		return err
	}
	if err := (l0.CommandPolicy{}).Validate(params.Command, params.Args); err != nil {
		return err
	}
	if params.Cwd != "" {
		if _, ok := l0.CanonicalWorkPath(params.Cwd); !ok {
			return errRunCommandDenied
		}
	}
	return nil
}

func runCommandTaskEnabled(task attempt.ExecutionTask) bool {
	return slices.Contains(task.AllowedTools, string(leaf.ToolRunCommand))
}

func validDependencyRequest(req DependencyRequest) bool {
	if _, err := leaf.ParseRunID(string(req.RunID)); err != nil {
		return false
	}
	if req.TraceID == "" || req.Toolchain == "" || req.WorkDir == "" || req.DepsDir == "" {
		return false
	}
	return filepath.IsAbs(req.WorkDir) && filepath.Clean(req.WorkDir) == req.WorkDir &&
		filepath.IsAbs(req.DepsDir) && filepath.Clean(req.DepsDir) == req.DepsDir &&
		req.WorkDir != req.DepsDir
}

func parseDependencyToolchain(raw string) (l0.Toolchain, bool) {
	switch l0.Toolchain(raw) {
	case l0.ToolchainGo, l0.ToolchainNode, l0.ToolchainPython:
		return l0.Toolchain(raw), true
	default:
		return "", false
	}
}

func dependencyGrantID(runID leaf.RunID) string {
	sum := sha256.Sum256([]byte(string(runID)))
	return dependencyGrantPrefix + hex.EncodeToString(sum[:])[:32]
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
