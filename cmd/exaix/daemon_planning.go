package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/egress"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planningRunsResource  = "runs"
	planningViewMode      = 0o600
	planningViewTemp      = ".plan-"
	planningRequestLimit  = 4 << 20
	requestMarkdownSuffix = ".md"
	evalSuppressSkillsEnv = "EXA_EVAL_SUPPRESS_SKILLS"
)

// daemonPlanning is the assembled admission and planning wiring.
type daemonPlanning struct {
	controller        *daemon.RunController
	clarifier         func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	coordinator       *daemon.AttemptCoordinator
	attempts          *daemon.AttemptSeams
	submitter         *daemonRequestSubmitter
	parks             *daemon.ParkWriter
	requests          daemonRequestFiles
	runs              daemon.RunDirectoryFactory
	planControl       *daemon.PlanController
	dependencyControl func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	reverifyControl   func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	execution         daemonExecution
	lease             l1.EffectLease
	close             func()
}

// planningResources releases the opened planning resources once, in the reverse order of opening.
type planningResources struct{ releases []func() }

func (r *planningResources) add(release func()) { r.releases = append(r.releases, release) }

func (r *planningResources) close() {
	for _, release := range slices.Backward(r.releases) {
		release()
	}
	r.releases = nil
}

// planningAttemptsOpener opens the attempt seams of this host. A nil result disables planning.
type planningAttemptsOpener func(string, l1.StartupConfig, *slog.Logger) *daemon.AttemptSeams

// suppressedSkillsFromEnvironment parses the comma-separated suppressed skill ids through lookup.
func suppressedSkillsFromEnvironment(lookup func(string) (string, bool)) []string {
	raw, found := lookup(evalSuppressSkillsEnv)
	if !found {
		return []string{}
	}
	ids := make([]string, 0)
	for part := range strings.SplitSeq(raw, ",") {
		if id := strings.TrimSpace(part); id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

// planningConfig builds the config-derived planning continuation fields.
func planningConfig(
	startup l1.StartupConfig, selection l0.ProviderSelection, routePlan l0.ProviderRoutePlan,
	configSource func() daemon.PlanningConfigSnapshot, lookupEnv func(string) (string, bool),
) daemon.PlanContinuationConfig {
	budgetPolicy, promptTokenizer := planningPromptSettings(startup.Config)
	return daemon.PlanContinuationConfig{
		Image:            startup.Config.Planning.Image,
		Model:            startup.Config.Agents.DefaultModel,
		ContextWindow:    daemon.DefaultPlanningContextWindowTokens,
		BudgetPolicy:     budgetPolicy,
		Tokenizer:        promptTokenizer,
		SuppressedSkills: suppressedSkillsFromEnvironment(lookupEnv),
		ConfigSource:     configSource,
		BlueprintGrant: l1.BlueprintAccessGrant{
			Tenant: attemptSourceTenant, Read: true, Tools: planningToolCatalogNames(),
		},
		RoutePlan:         routePlan,
		ProviderSelection: selection,
		RemoteCeiling: func(route l0.CompatibleRoute) (leaf.DataClassification, bool) {
			return planningDestinationCeiling(startup.Config, route)
		},
		PolicyRevision: startup.Generation,
		Clock:          time.Now, NewID: newUUIDv4,
	}
}

func planningDestinationCeiling(
	cfg schemas.Config, route l0.CompatibleRoute,
) (leaf.DataClassification, bool) {
	var allowNet []string
	if cfg.System.HasAllowNet {
		allowNet = cfg.System.AllowNet
	}
	return broker.DestinationCeiling(cfg.Security.Egress, allowNet, route)
}

func planningToolCatalogNames() []string {
	catalog := l0.PlanningToolCatalog()
	names := make([]string, 0, len(catalog))
	for _, tool := range catalog {
		names = append(names, tool.Name)
	}
	return names
}

func daemonPortalToolsFunc(
	b *broker.Broker, uid uint32,
) func(context.Context, daemon.PortalToolRequest) ([]l0.ToolCallResult, error) {
	return func(ctx context.Context, req daemon.PortalToolRequest) ([]l0.ToolCallResult, error) {
		return b.ExecuteReadTools(ctx, uid, broker.ReadToolsRequest{
			TraceID: req.TraceID, Alias: req.Alias, GrantID: req.GrantID, Generation: req.Generation,
			Limits: broker.ToolLimits{
				MaxResultBytes: req.Limits.MaxResultBytes, GrepMaxResults: req.Limits.GrepMaxResults,
				GrepExcludeDirs: req.Limits.GrepExcludeDirs,
			},
			Calls: req.Calls,
		})
	}
}

func daemonBindingChecker(
	b *broker.Broker, uid uint32,
) func(context.Context, daemon.PortalBinding) string {
	return func(_ context.Context, binding daemon.PortalBinding) string {
		return string(b.BindingRefusal(uid, binding.GrantID, binding.Alias, binding.Generation))
	}
}

// openDaemonPlanning wires the admission controller and the planning continuation.
// It returns no controller when the planning image is absent or no trusted worker backend exists.
// The caller calls close on the result in both cases.
//
//nolint:revive // The explicit dependencies keep the daemon wiring readable.
func openDaemonPlanning(
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	routePlan l0.ProviderRoutePlan,
	configSource func() daemon.PlanningConfigSnapshot, journal *checkpointedJournal, provider daemon.ProviderBroker,
	sender *egress.Sender, portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	return openDaemonPlanningWith(openDaemonAttempts,
		root, startup, selection, routePlan, configSource, journal, provider, sender, portal, ownerUID, logger)
}

//nolint:revive,funlen,gocognit,gocyclo // Composition root wiring keeps dependencies explicit.
func openDaemonPlanningWith(
	openAttempts planningAttemptsOpener,
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	routePlan l0.ProviderRoutePlan,
	configSource func() daemon.PlanningConfigSnapshot, journal *checkpointedJournal, provider daemon.ProviderBroker,
	sender *egress.Sender, portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	if configSource == nil {
		configSource = daemon.StaticPlanningConfig(startup)
	}
	resources := &planningResources{}
	failed := func(err error) (daemonPlanning, error) {
		resources.close()
		return daemonPlanning{close: func() {}}, err
	}
	e, err := openPlanningStores(root, startup, journal, resources)
	if err != nil {
		return failed(err)
	}
	requests, runs := e.requests, e.runs
	submitter := newDaemonRequestSubmitter(requests.requestsRoot, portal.broker, portal, journal, ownerUID, logger)
	e.submitter = submitter
	attempts := openAttempts(root, startup, logger)
	e.attempts = attempts
	image := startup.Config.Planning.Image
	if image == "" || attempts == nil {
		planControl, controllerErr := newDaemonPlanController(
			journal, runs, requests, configSource, ownerUID, logger, planControllerOptions{},
		)
		if controllerErr != nil {
			return failed(controllerErr)
		}
		e.planControl = planControl
		resources.add(planControl.Close)
		return e, nil
	}
	memoryCtx, cancelMemory := context.WithTimeout(context.Background(), configCheckTimeout)
	memoryStore, err := openMemoryStore(memoryCtx, startup, root)
	cancelMemory()
	if err != nil {
		return failed(err)
	}
	resources.add(func() { _ = memoryStore.Close() })
	_, promptTokenizer := planningPromptSettings(startup.Config)
	bindingChecker := daemonBindingChecker(portal.broker, ownerUID)
	executionRuntime := daemon.ExecutionRuntime{
		Journal: journal, Runs: runs, Clock: time.Now, NewID: newUUIDv4, Logger: logger,
	}
	parks, err := daemon.NewParkWriter(daemon.ParkWriterConfig{
		ExecutionRuntime: executionRuntime, Config: configSource,
	})
	if err != nil {
		return failed(err)
	}
	e.parks = parks
	commandRuntime, commandReady := openDaemonCommandRuntime(logger)
	var dependencyGate *daemon.DependencyGate
	if commandReady && commandRuntime.runner != nil && commandRuntime.prefetcher != nil &&
		commandRuntime.manifests != nil {
		dependencyGate, err = daemon.NewDependencyGate(daemon.DependencyGateConfig{
			ExecutionRuntime: executionRuntime, Parks: parks, Events: journal,
			Config: configSource, OwnerUID: ownerUID,
			Prefetcher: commandRuntime.prefetcher, Manifests: commandRuntime.manifests,
		})
		if err != nil {
			return failed(err)
		}
		e.dependencyControl = dependencyGate.Handle
	}
	coordinator, err := daemon.NewAttemptCoordinator(daemon.AttemptCoordinatorConfig{
		Journal: journal, Provider: provider, PortalTools: daemonPortalToolsFunc(portal.broker, ownerUID),
		MemorySearch:   memoryStore.SearchMemory,
		PlanningConfig: configSource, CommandRunner: commandRuntime.runner, Dependencies: dependencyGate,
		Tokenizer: promptTokenizer, BindingChecker: bindingChecker,
		ProviderSelection: selection, RoutePlan: routePlan,
		Clock: time.Now, NewID: newUUIDv4, Attempts: attempts, Logger: logger,
	})
	if err != nil {
		return failed(err)
	}
	e.coordinator = coordinator
	agents, err := platform.OpenAgentsSource(
		filepath.Join(workspacePath(root, startup.Config.Paths.Blueprints), attemptAgentsDir),
		attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		return failed(err)
	}
	resources.add(func() { _ = agents.Close() })
	skills, err := platform.OpenSkillSource(
		filepath.Join(workspacePath(root, startup.Config.Paths.Blueprints), attemptSkillsDir),
		attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		return failed(err)
	}
	resources.add(func() { _ = skills.Close() })
	ignoreCheck, err := portal.ignoreCheck()
	if err != nil {
		return failed(err)
	}
	runDepsRoot, depsErr := ensureRunDepsRoot(root, startup.Config.Paths)
	if depsErr != nil {
		return failed(depsErr)
	}
	reclaimer, _ := attempts.Runtime.(daemon.AttemptReclaimer)
	treeRuntime, _ := attempts.Runtime.(daemon.ValidationTreeRuntime)
	continuationCfg := planningConfig(startup, selection, routePlan, configSource, os.LookupEnv)
	continuationCfg.Skills = daemonPlanSkills{source: skills}
	continuationCfg.Journal, continuationCfg.Provider = journal, provider
	continuationCfg.Runs = runs
	continuationCfg.Blueprints = agents
	continuationCfg.Attempts = coordinator.RunPlanAttempt
	continuationCfg.Tokens = journal.RunTokenSummary
	continuationCfg.Views = requests.WritePlanView
	continuationCfg.Bindings = journal.PortalBinding
	continuationCfg.BindingChecker = bindingChecker
	continuationCfg.PortalContext = daemonPortalListingFunc(portal.broker, ownerUID)
	continuationCfg.Logger = logger
	continuationCfg.Revisions = journal
	continuationCfg.Recovery = journal
	continuationCfg.Git = portal
	continuation, err := daemon.NewPlanContinuation(continuationCfg)
	if err != nil {
		return failed(err)
	}
	execution, err := openExecution(executionResources{
		Journal: journal, Runs: runs, Blueprints: agents, Config: configSource,
		Git: portal, Broker: portal.broker, ActivePortals: portal.broker, IgnoreCheck: ignoreCheck, Lease: e.lease,
		Attempts: coordinator, Runtime: reclaimer, TreeRuntime: treeRuntime, RunDepsRoot: runDepsRoot,
		Parks: parks, CommandRunner: commandRuntime.runner, Sender: sender,
		ProviderSelection: selection, Image: image, Clock: time.Now, NewID: newUUIDv4, Logger: logger,
		ContextWindow: continuationCfg.ContextWindow, BudgetPolicy: continuationCfg.BudgetPolicy,
		Skills: continuationCfg.Skills, Recovery: continuation, Dependencies: dependencyGate,
	})
	if err != nil {
		return failed(err)
	}
	e.execution = execution
	if execution.scheduler != nil {
		reverify, reverifyErr := daemon.NewRunReverifyHandler(daemon.RunReverifyConfig{
			Journal: journal, Runs: runs, Portals: journal, Progress: journal, Git: portal,
			Notify: execution.scheduler.NotifyVerifying, OwnerUID: ownerUID,
			Clock: time.Now, NewID: newUUIDv4, Logger: logger,
		})
		if reverifyErr != nil {
			return failed(reverifyErr)
		}
		e.reverifyControl = reverify.Handle
	}
	planControl, err := newDaemonPlanController(
		journal, runs, requests, configSource, ownerUID, logger,
		planControllerOptions{execution: execution, onRevised: continuation.ContinueRevision},
	)
	if err != nil {
		return failed(err)
	}
	e.planControl = planControl
	resources.add(planControl.Close)
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requests, Journal: journal, Runs: runs, Submissions: journal,
		Continue: continuation.ContinueAdmitted,
		Gate:     daemon.NewIntakeGate(startup.Config.QualityGate, provider),
		Replacer: requests.ReplaceRequestFile, OwnerUID: ownerUID,
		TenantID: attemptSourceTenant, PrincipalID: leaf.SubjectID(planningPrincipalID),
		AdapterID: "workspace-request-watcher", Model: startup.Config.Agents.DefaultModel,
		Blueprint: leaf.DefaultAgentRole, WorkflowVer: requestWorkflowVersion,
		NewID: newUUIDv4, Clock: time.Now, Logger: logger,
	})
	if err != nil {
		return failed(err)
	}
	e.controller = controller
	e.clarifier = controller.Clarify
	return e, nil
}

// openPlanningStores opens the view roots and the run root and returns the borrowed directory seams.
// Each opened root joins resources, so the caller releases them on every path.
func openPlanningStores(
	root string, startup l1.StartupConfig, journal *checkpointedJournal, resources *planningResources,
) (daemonPlanning, error) {
	requests, err := openPlanningFiles(root, startup)
	if err != nil {
		return daemonPlanning{}, err
	}
	resources.add(requests.Close)
	runRoot, cleanup, err := openPlanningRunRoot(root, startup)
	if err != nil {
		return daemonPlanning{}, err
	}
	resources.add(cleanup)
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	if journal != nil {
		journal.SetRunSlotReader(daemon.NewEffectSlotReader(runs))
	}
	return daemonPlanning{
		requests: requests, runs: runs, lease: runEffectLease{root: runRoot},
		close: resources.close,
	}, nil
}

type planControllerOptions struct {
	execution daemonExecution
	onRevised func(context.Context, leaf.RunID, int, string) error
}

func newDaemonPlanController(
	journal *checkpointedJournal, runs daemon.RunDirectoryFactory, requests daemonRequestFiles,
	configSource func() daemon.PlanningConfigSnapshot, ownerUID uint32, logger *slog.Logger,
	options planControllerOptions,
) (*daemon.PlanController, error) {
	return daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: journal, Store: journal, Runs: runs, PublishApproved: requests.PublishApproved,
		Config: configSource, OwnerUID: ownerUID, Clock: time.Now, NewID: newUUIDv4,
		Logger: logger, OnApproved: approvalHook(options.execution.handoff), OnRevised: options.onRevised,
		IsBusy: func(err error) bool { return journalstore.KindOf(err) == journalstore.StoreBusy },
	})
}

// approvalHook returns the handoff error. The plan controller logs it once and keeps the approval.
func approvalHook(handoff *daemon.ExecutionHandoff) func(context.Context, leaf.RunID) error {
	if handoff == nil {
		return nil
	}
	return handoff.StartApprovedRun
}

const (
	planningPrincipalID    = "local-operator"
	requestWorkflowVersion = "1.0.0"
)

func openPlanningRunRoot(
	root string, startup l1.StartupConfig,
) (*platform.RunRoot, func(), error) {
	runsDir, _, err := platform.EnsureLocalDir(root, startup.Config.Paths.Runtime, planningRunsResource)
	if err != nil {
		return nil, func() {}, err
	}
	runRoot, err := platform.OpenRunRoot(runsDir, l1.MapRunStoreName)
	if err != nil {
		return nil, func() {}, err
	}
	return runRoot, func() { _ = runRoot.Close() }, nil
}

func daemonPortalListingFunc(
	b *broker.Broker, uid uint32,
) func(context.Context, daemon.PortalBinding) ([]string, error) {
	return func(ctx context.Context, binding daemon.PortalBinding) ([]string, error) {
		reply := b.List(ctx, uid, broker.ListRequest{
			Alias: binding.Alias, GrantID: binding.GrantID,
		})
		if reply.Reason != "" {
			return nil, &daemon.PortalListingError{Reason: string(reply.Reason)}
		}
		return reply.Names, nil
	}
}
