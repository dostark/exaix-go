package main

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planningRunsResource  = "runs"
	planningViewMode      = 0o600
	planningViewTemp      = ".plan-"
	planningViewTempByte  = 8
	planningRequestLimit  = 4 << 20
	requestMarkdownSuffix = ".md"
	evalSuppressSkillsEnv = "EXA_EVAL_SUPPRESS_SKILLS"
)

// daemonPlanning is the assembled admission and planning wiring.
type daemonPlanning struct {
	controller  daemon.RequestController
	clarifier   func(context.Context, daemon.ControlRequest) daemon.ControlResponse
	coordinator *daemon.AttemptCoordinator
	attempts    *daemon.AttemptSeams
	submitter   *daemonRequestSubmitter
	requests    daemonRequestFiles
	runs        daemon.RunDirectoryFactory
	planControl *daemon.PlanController
	close       func()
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
	startup l1.StartupConfig, selection l0.ProviderSelection, configSource daemon.PlanningConfigSource,
	lookupEnv func(string) (string, bool),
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
		RouteReplay:       l0.RouteReplay(selection),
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

// daemonPlanningJournal is the journal contract consumed by the admission controller and continuation.
type daemonPlanningJournal interface {
	daemon.Journal
	daemon.RunJournal
	daemon.TokenSummaryReader
	l1.PlanApprovalReader
	PortalBinding(ctx context.Context, digest leaf.Digest, alias string) (daemon.PortalBinding, bool, error)
	PortalSubmission(ctx context.Context, trace string) (journalstore.PortalSubmission, bool, error)
}

// openDaemonPlanning wires the admission controller and the planning continuation.
// It returns no controller when the planning image is absent or no trusted worker backend exists.
// The caller calls close on the result in both cases.
//
//nolint:revive // The explicit dependencies keep the daemon wiring readable.
func openDaemonPlanning(
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	configSource daemon.PlanningConfigSource, journal daemonPlanningJournal, provider daemon.ProviderBroker,
	portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	return openDaemonPlanningWith(openDaemonAttempts,
		root, startup, selection, configSource, journal, provider, portal, ownerUID, logger)
}

//nolint:revive // The explicit dependencies keep the daemon wiring readable.
func openDaemonPlanningWith(
	openAttempts planningAttemptsOpener,
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	configSource daemon.PlanningConfigSource, journal daemonPlanningJournal, provider daemon.ProviderBroker,
	portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	resources := &planningResources{}
	failed := func(err error) (daemonPlanning, error) {
		resources.close()
		return daemonPlanning{close: func() {}}, err
	}
	e, err := openPlanningStores(root, startup, configSource, journal, ownerUID, logger, resources)
	if err != nil {
		return failed(err)
	}
	requests, runs := e.requests, e.runs
	submitter := newDaemonRequestSubmitter(requests.requestsRoot, portal, journal, ownerUID, logger)
	e.submitter = submitter
	attempts := openAttempts(root, startup, logger)
	e.attempts = attempts
	image := startup.Config.Planning.Image
	if image == "" || attempts == nil {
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
	coordinator, err := daemon.NewAttemptCoordinator(daemon.Startup{
		Journal: journal, Provider: provider, PortalTools: daemonPortalToolsFunc(portal.broker, ownerUID),
		MemorySearch:   memoryStore.SearchMemory,
		PlanningConfig: configSource, Tokenizer: promptTokenizer, BindingChecker: submitter,
		ProviderSelection: selection, Clock: time.Now, NewID: newUUIDv4, Attempts: attempts, Logger: logger,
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
	planAttempts := daemonPlanAttempts{coordinator: coordinator}
	continuationCfg := planningConfig(startup, selection, configSource, os.LookupEnv)
	continuationCfg.Journal, continuationCfg.Provider = journal, provider
	continuationCfg.Runs = runs
	continuationCfg.Blueprints = agents
	continuationCfg.Skills = daemonPlanSkills{source: skills}
	continuationCfg.Attempts = planAttempts
	continuationCfg.Tokens = journal
	continuationCfg.Views = requests.WritePlanView
	continuationCfg.Bindings = journal.PortalBinding
	continuationCfg.BindingChecker = submitter
	continuationCfg.PortalContext = daemonPortalListingFunc(portal.broker, ownerUID)
	continuationCfg.Logger = logger
	continuation, err := daemon.NewPlanContinuation(continuationCfg)
	if err != nil {
		return failed(err)
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requests, Journal: journal, Runs: runs, Continue: continuation.ContinueAdmitted,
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

// openPlanningStores opens the view roots and the run root, then builds the plan controller over them.
// Each opened root joins resources, so the caller releases them on every path.
func openPlanningStores(
	root string, startup l1.StartupConfig, configSource daemon.PlanningConfigSource, journal daemonPlanningJournal,
	ownerUID uint32, logger *slog.Logger, resources *planningResources,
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
	if configSource == nil {
		configSource = daemon.NewStaticPlanningConfig(startup)
	}
	planControl, err := daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: journal, Store: journal, Runs: runs,
		Views: requests, Config: configSource, OwnerUID: ownerUID, Clock: time.Now, NewID: newUUIDv4,
		Logger: logger,
	})
	if err != nil {
		return daemonPlanning{}, err
	}
	return daemonPlanning{requests: requests, runs: runs, planControl: planControl, close: resources.close}, nil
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

// daemonPlanAttempts adapts the attempt coordinator to the planning runner.
type daemonPlanAttempts struct {
	coordinator *daemon.AttemptCoordinator
}

// RunPlanAttempt runs one plan task under the configured image.
// It waits for the coordinator slot so a busy dispatch never consumes a validation retry.
func (r daemonPlanAttempts) RunPlanAttempt(
	ctx context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	for {
		response := r.coordinator.Run(ctx, planAttemptRequest(spec))
		if response.Category != daemon.AttemptCategoryRefused || response.Reason != daemon.AttemptReasonBusy {
			return planAttemptResult(response), nil
		}
		if !r.coordinator.WaitForSlot(ctx) {
			return daemon.PlanAttemptResult{
				Category: daemon.AttemptCategoryCancelled, Reason: string(leaf.ProviderCancelled),
			}, ctx.Err()
		}
	}
}

func planAttemptRequest(spec daemon.PlanAttemptSpec) daemon.AttemptRunRequest {
	prompt := spec.Prompt
	req := daemon.AttemptRunRequest{
		Image: spec.Image, Task: daemon.AttemptTaskPlan, Role: spec.Role,
		Lang: attempt.AttemptLanguage(spec.Lang), Prompt: &prompt,
		Classification: spec.Classification, TraceID: spec.TraceID,
		PlanningTools: spec.PlanningTools,
	}
	if spec.PlanningTools != nil {
		req.TimeoutMS = attempt.MaxAttemptTimeout.Milliseconds()
	}
	return req
}

func planAttemptResult(response daemon.AttemptRunResponse) daemon.PlanAttemptResult {
	result := daemon.PlanAttemptResult{
		AttemptID: response.AttemptID, Category: response.Category, Reason: response.Reason,
	}
	if response.Completion == nil {
		return result
	}
	result.Reply = []byte(response.Completion.Content)
	result.ReplySHA = daemon.PlanReplyDigest(result.Reply)
	return result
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
