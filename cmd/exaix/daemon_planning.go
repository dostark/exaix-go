package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/broker/readtools"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/journalstore"
	"github.com/dostark/exaix-go/internal/platform/tokenizer"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	planningRunsResource   = "runs"
	planningRunsRootID     = "runs"
	planningRunsProfile    = "planning-runs"
	planningViewMode       = 0o600
	planningViewTemp       = ".plan-"
	planningViewTempByte   = 8
	planningRequestLimit   = 4 << 20
	planningRunsGeneration = 1
	requestMarkdownSuffix  = ".md"
	evalSuppressSkillsEnv  = "EXA_EVAL_SUPPRESS_SKILLS"
)

// daemonPlanning is the assembled admission and planning wiring.
type daemonPlanning struct {
	controller   daemon.RequestController
	clarifier    daemon.RequestClarifier
	coordinator  *daemon.AttemptCoordinator
	attempts     *daemon.AttemptSeams
	planAttempts daemon.PlanAttemptRunner
	submitter    *daemonRequestSubmitter
	requests     daemonRequestFiles
	runs         daemon.RunDirectoryFactory
	planControl  daemon.PlanController
	execution    daemonExecution
	lease        l1.EffectLease
	close        func()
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

// daemonPortalTools adapts the portal broker to the daemon planning tool reader.
type daemonPortalTools struct {
	broker *broker.Broker
	uid    uint32
}

// ExecuteReadTools runs one planning read-tool round under the daemon's own uid.
func (p daemonPortalTools) ExecuteReadTools(
	ctx context.Context, req daemon.PortalToolRequest,
) ([]l0.ToolCallResult, error) {
	return p.broker.ExecuteReadTools(ctx, p.uid, broker.ReadToolsRequest{
		TraceID: req.TraceID, Alias: req.Alias, GrantID: req.GrantID, Generation: req.Generation,
		Limits: readtools.Limits{
			MaxResultBytes: req.Limits.MaxResultBytes, GrepMaxResults: req.Limits.GrepMaxResults,
			GrepExcludeDirs: req.Limits.GrepExcludeDirs,
		},
		Calls: req.Calls,
	})
}

// daemonPlanningJournal is the journal contract consumed by the admission controller and continuation.
type daemonPlanningJournal interface {
	daemon.Journal
	daemon.RunJournal
	daemon.TokenSummaryReader
	daemon.PortalBindingReader
	l1.RunStateReader
	l1.ApprovalReader
	l1.PortalSubmissionReader
	SetRunSlotReader(journalstore.RunSlotReader)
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

//nolint:revive,funlen // The explicit dependencies and composition root keep the daemon wiring readable.
func openDaemonPlanningWith(
	openAttempts planningAttemptsOpener,
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	configSource daemon.PlanningConfigSource, journal daemonPlanningJournal, provider daemon.ProviderBroker,
	portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	if configSource == nil {
		configSource = daemon.NewStaticPlanningConfig(startup)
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
	submitter := newDaemonRequestSubmitter(requests.requestsRoot, portal, journal, ownerUID, logger)
	e.submitter = submitter
	attempts := openAttempts(root, startup, logger)
	e.attempts = attempts
	image := startup.Config.Planning.Image
	if image == "" || attempts == nil {
		planControl, controllerErr := newDaemonPlanController(
			journal, runs, requests, configSource, ownerUID, logger, daemonExecution{},
		)
		if controllerErr != nil {
			return failed(controllerErr)
		}
		e.planControl = planControl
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
		Journal: journal, Provider: provider, PortalTools: daemonPortalTools{broker: portal.broker, uid: ownerUID},
		MemorySearch:   memoryStore,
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
	ignoreCheck, err := portal.ignoreCheck()
	if err != nil {
		return failed(err)
	}
	execJournal, _ := journal.(daemonExecutionJournal)
	reclaimer, _ := attempts.Runtime.(daemon.AttemptReclaimer)
	execution, err := openExecution(executionResources{
		Journal: execJournal, Runs: runs, Blueprints: agents, Config: configSource,
		Git: portal, Broker: portal.broker, IgnoreCheck: ignoreCheck, Lease: e.lease,
		Attempts: coordinator, Runtime: reclaimer,
		ProviderSelection: selection, Image: image, Clock: time.Now, NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		return failed(err)
	}
	e.execution = execution
	planControl, err := newDaemonPlanController(
		journal, runs, requests, configSource, ownerUID, logger, execution,
	)
	if err != nil {
		return failed(err)
	}
	e.planControl = planControl
	planAttempts := daemonPlanAttempts{coordinator: coordinator}
	continuationCfg := planningConfig(startup, selection, configSource, os.LookupEnv)
	continuationCfg.Journal, continuationCfg.Provider = journal, provider
	continuationCfg.Runs = runs
	continuationCfg.Blueprints = agents
	continuationCfg.Skills = daemonPlanSkills{source: skills}
	continuationCfg.Attempts = planAttempts
	continuationCfg.Tokens = journal
	continuationCfg.Views = requests
	continuationCfg.Bindings = journal
	continuationCfg.BindingChecker = submitter
	continuationCfg.PortalContext = daemonPortalContext{broker: portal.broker, uid: ownerUID}
	continuationCfg.Logger = logger
	continuation, err := daemon.NewPlanContinuation(continuationCfg)
	if err != nil {
		return failed(err)
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requests, Journal: journal, Runs: runs, Continue: continuation,
		Gate:     daemon.NewIntakeGate(startup.Config.QualityGate, provider),
		Replacer: requests, OwnerUID: ownerUID,
		TenantID: attemptSourceTenant, PrincipalID: leaf.SubjectID(planningPrincipalID),
		AdapterID: "workspace-request-watcher", Model: startup.Config.Agents.DefaultModel,
		Blueprint: leaf.DefaultAgentRole, WorkflowVer: requestWorkflowVersion,
		NewID: newUUIDv4, Clock: time.Now, Logger: logger,
	})
	if err != nil {
		return failed(err)
	}
	e.controller = controller
	e.clarifier = controller
	e.planAttempts = planAttempts
	return e, nil
}

// openPlanningStores opens the view roots and the run root and returns the borrowed directory seams.
// Each opened root joins resources, so the caller releases them on every path.
func openPlanningStores(
	root string, startup l1.StartupConfig, journal daemonPlanningJournal, resources *planningResources,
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

func newDaemonPlanController(
	journal daemonPlanningJournal, runs daemon.RunDirectoryFactory, requests daemonRequestFiles,
	configSource daemon.PlanningConfigSource, ownerUID uint32, logger *slog.Logger,
	execution daemonExecution,
) (daemon.PlanController, error) {
	return daemon.NewPlanController(daemon.PlanControllerConfig{
		Journal: journal, State: journal, Runs: runs, Approvals: journal, Submissions: journal,
		Views: requests, Config: configSource, OwnerUID: ownerUID, Clock: time.Now, NewID: newUUIDv4,
		Logger: logger, OnApproved: approvalHook(execution.handoff, logger),
	})
}

func approvalHook(
	handoff *daemon.ExecutionHandoff, logger *slog.Logger,
) func(context.Context, leaf.RunID) error {
	if handoff == nil {
		return nil
	}
	return func(ctx context.Context, runID leaf.RunID) error {
		if err := handoff.StartApprovedRun(ctx, runID); err != nil {
			logHandoffFailure(logger, runID, err)
		}
		return nil
	}
}

func logHandoffFailure(logger *slog.Logger, runID leaf.RunID, err error) {
	if logger == nil {
		return
	}
	logger.Warn("execution.handoff.failed",
		"run_id", string(runID), "reason", executionHandoffFailureReason(err))
}

func executionHandoffFailureReason(err error) string {
	if refusal, ok := errors.AsType[*daemon.HandoffRefusal](err); ok && refusal.Reason != "" {
		return refusal.Reason
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		return "deadline_exceeded"
	default:
		return "handoff_failed"
	}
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
	roots := platform.NewScopedRoots()
	grant := platform.RootGrant{
		Tenant: attemptSourceTenant, Resource: planningRunsResource, RootID: planningRunsRootID,
		Operations: []platform.Operation{
			platform.OperationRead, platform.OperationList, platform.OperationPublish,
		},
		Generation: planningRunsGeneration, Profile: platform.QualifiedProfile(planningRunsProfile),
	}
	if activateErr := roots.Activate(grant, runsDir); activateErr != nil {
		return nil, func() {}, activateErr
	}
	request := platform.AccessRequest{
		Tenant: attemptSourceTenant, Resource: planningRunsResource, Generation: planningRunsGeneration,
	}
	reader, err := roots.Reader(request)
	if err != nil {
		return nil, func() {}, err
	}
	lister, err := roots.Lister(request)
	if err != nil {
		return nil, func() {}, err
	}
	publisher, err := roots.Publisher(request)
	if err != nil {
		return nil, func() {}, err
	}
	runRoot, err := platform.NewRunRoot(reader, lister, publisher, l1.MapRunStoreName)
	if err != nil {
		return nil, func() {}, err
	}
	return runRoot, func() { _ = roots.Close() }, nil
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

// daemonPortalContext lists one bound portal through the broker.
type daemonPortalContext struct {
	broker *broker.Broker
	uid    uint32
}

// BuildListing returns the relative names below the bound portal root.
func (c daemonPortalContext) BuildListing(ctx context.Context, binding daemon.PortalBinding) ([]string, error) {
	reply := c.broker.List(ctx, c.uid, broker.ListRequest{
		Alias: binding.Alias, GrantID: binding.GrantID,
	})
	if reply.Reason != "" {
		return nil, &daemon.PortalListingError{Reason: string(reply.Reason)}
	}
	return reply.Names, nil
}

// daemonPlanSkills loads the selected skill files into a planning context.
type daemonPlanSkills struct {
	source *platform.SkillSource
}

// LoadSkills returns the pinned or trigger-matched skills and their sidecar tools.
func (r daemonPlanSkills) LoadSkills(
	ctx context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	if len(req.Requested) > 0 {
		selected := l0.MergePlanningSkills(req.Requested, nil, req.Defaults, nil)
		if len(selected) == 0 {
			return daemon.SkillLoadResult{}, nil
		}
		matched := &l0.SkillsContext{Matched: make([]l0.SkillMatch, 0, len(selected))}
		for _, name := range selected {
			entry, found, err := r.loadPinnedSkill(ctx, name)
			if err != nil {
				return daemon.SkillLoadResult{}, err
			}
			if found {
				matched.Matched = append(matched.Matched, entry)
			}
		}
		matched.TotalAvailable = int64(len(matched.Matched))
		return daemon.SkillLoadResult{Skills: matched}, nil
	}
	return r.loadMatchedSkills(ctx, req)
}

func (r daemonPlanSkills) loadPinnedSkill(
	ctx context.Context, name string,
) (l0.SkillMatch, bool, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillFileName)
	if readErr, ok := errors.AsType[*platform.FileReadError](err); ok && readErr.Kind == platform.FileReadMissing {
		return l0.SkillMatch{}, false, nil
	}
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	sidecar, hasSidecar, err := r.skillSidecar(ctx, name)
	if err != nil {
		return l0.SkillMatch{}, false, err
	}
	critical := hasSidecar && sidecar.Critical.IsSet() && sidecar.Critical.Value
	return l0.SkillMatch{
		SkillID: name, Name: name, Description: frontmatter.Description, Content: string(raw), Critical: critical,
		SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
	}, true, nil
}

func (r daemonPlanSkills) loadMatchedSkills(
	ctx context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	names, err := r.source.ListSkills(ctx)
	if err != nil {
		return daemon.SkillLoadResult{}, err
	}
	slices.Sort(names)
	catalog := make([]l0.SkillTriggerEntry, 0, len(names))
	byName := make(map[string]l0.SkillMatch, len(names))
	sidecarTools := make(map[string][]string, len(names))
	for _, name := range names {
		entry, tools, loadErr := r.catalogEntry(ctx, name, req.Settings)
		if loadErr != nil {
			return daemon.SkillLoadResult{}, loadErr
		}
		catalog = append(catalog, entry)
		byName[name] = entry.Skill
		sidecarTools[name] = tools
	}
	result := l0.MatchSkills(catalog, req.Match, req.Settings)
	matchedByName := make(map[string]l0.SkillMatch, len(result.Matched))
	matchedIDs := make([]string, 0, len(result.Matched))
	for _, match := range result.Matched {
		matchedByName[match.SkillID] = match
		matchedIDs = append(matchedIDs, match.SkillID)
	}
	skills, err := r.selectMatchedSkills(ctx, req, matchedIDs, matchedByName, byName)
	if err != nil {
		return daemon.SkillLoadResult{}, err
	}
	matchedTools := matchedSkillTools(result.Matched, sidecarTools)
	return daemon.SkillLoadResult{Skills: skills, Match: &result, MatchedTools: matchedTools}, nil
}

func (r daemonPlanSkills) selectMatchedSkills(
	ctx context.Context,
	req daemon.SkillLoadRequest,
	matchedIDs []string,
	matchedByName map[string]l0.SkillMatch,
	byName map[string]l0.SkillMatch,
) (*l0.SkillsContext, error) {
	selected := l0.MergePlanningSkills(req.Requested, matchedIDs, req.Defaults, nil)
	if len(selected) == 0 {
		//nolint:nilnil // no selected skills is a valid empty result.
		return nil, nil
	}
	skillsContext := &l0.SkillsContext{Matched: make([]l0.SkillMatch, 0, len(selected))}
	for _, name := range selected {
		if matched, ok := matchedByName[name]; ok {
			skillsContext.Matched = append(skillsContext.Matched, matched)
			continue
		}
		if loaded, ok := byName[name]; ok {
			skillsContext.Matched = append(skillsContext.Matched, loaded)
			continue
		}
		pinned, found, loadErr := r.loadPinnedSkill(ctx, name)
		if loadErr != nil {
			return nil, loadErr
		}
		if found {
			skillsContext.Matched = append(skillsContext.Matched, pinned)
		}
	}
	skillsContext.TotalAvailable = int64(len(skillsContext.Matched))
	return skillsContext, nil
}

func matchedSkillTools(
	matched []l0.SkillMatch, sidecarTools map[string][]string,
) [][]string {
	matchedTools := make([][]string, 0, len(matched))
	for _, match := range matched {
		tools := slices.Clone(sidecarTools[match.SkillID])
		if tools == nil {
			tools = []string{}
		}
		matchedTools = append(matchedTools, tools)
	}
	return matchedTools
}

func (r daemonPlanSkills) catalogEntry(
	ctx context.Context, name string, settings schemas.SkillsConfig,
) (l0.SkillTriggerEntry, []string, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillFileName)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	frontmatter, err := l1.DecodeSkillFile(raw)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	sidecar, hasSidecar, err := r.skillSidecar(ctx, name)
	if err != nil {
		return l0.SkillTriggerEntry{}, nil, err
	}
	var triggers schemas.SkillTriggers
	source := schemas.SkillTriggersSourceDescription
	if hasSidecar && sidecar.Triggers.IsSet() {
		triggers = sidecar.Triggers.Value
		source = schemas.SkillTriggersSourceAuthored
	} else {
		triggers.Keywords = schemas.Set(l0.FallbackSkillKeywords(name, frontmatter.Description, settings))
	}
	tools := sidecarSkillTools(sidecar, hasSidecar)
	title := name
	if hasSidecar && sidecar.Title.IsSet() {
		title = sidecar.Title.Value
	}
	critical := hasSidecar && sidecar.Critical.IsSet() && sidecar.Critical.Value
	var tags []string
	if triggers.Tags.IsSet() {
		tags = slices.Clone(triggers.Tags.Value)
	}
	skill := l0.SkillMatch{
		SkillID: name, Name: title, Description: frontmatter.Description,
		Content: skillBody(raw), Critical: critical, Tags: tags,
		SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
	}
	return l0.SkillTriggerEntry{
		Name: name, Triggers: triggers, Tools: tools, Source: source, Skill: skill,
	}, tools, nil
}

func sidecarSkillTools(sidecar schemas.SkillSidecar, hasSidecar bool) []string {
	if !hasSidecar || !sidecar.Tools.IsSet() || len(sidecar.Tools.Value) == 0 {
		return nil
	}
	out := make([]string, 0, len(sidecar.Tools.Value))
	for _, name := range sidecar.Tools.Value {
		out = append(out, string(name))
	}
	return out
}

// skillSidecar reads the optional exaix.yaml sidecar. A missing sidecar is absent; an invalid sidecar is an error.
func (r daemonPlanSkills) skillSidecar(
	ctx context.Context, name string,
) (schemas.SkillSidecar, bool, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillSidecarFileName)
	readErr, isRead := errors.AsType[*platform.FileReadError](err)
	if isRead && readErr.Kind == platform.FileReadMissing {
		return schemas.SkillSidecar{}, false, nil
	}
	if err != nil {
		return schemas.SkillSidecar{}, false, err
	}
	sidecar, err := l1.DecodeSkillSidecar(raw)
	if err != nil {
		return schemas.SkillSidecar{}, false, err
	}
	return sidecar, true, nil
}

func skillBody(raw []byte) string {
	text := string(raw)
	if !strings.HasPrefix(text, "---\n") {
		return text
	}
	_, body, found := strings.Cut(text[len("---\n"):], "\n---\n")
	if !found {
		return text
	}
	return strings.TrimSpace(body)
}

// planningPromptSettings resolves the prompt-budget policy of the startup config and the planning tokenizer.
// A config without [budget_enforcement] keeps the kept defaults: enforcement on for cloud and local models.
func planningPromptSettings(cfg schemas.Config) (l0.PromptBudgetPolicy, l0.Tokenizer) {
	effective := l1.ResolveEffectiveBudgetPolicy(cfg)
	policy := l0.PromptBudgetPolicy{Cloud: effective.Cloud, Local: effective.Local}
	if effective.Enabled.IsSet() {
		enabled := effective.Enabled.Value
		policy.Enabled = &enabled
	}
	if effective.CostTargetTokens.IsSet() {
		target := int64(effective.CostTargetTokens.Value)
		policy.CostTargetTokens = &target
	}
	return policy, tokenizer.NewO200k()
}

// daemonRequestFiles reads watched requests and publishes plan views below four scoped roots.
type daemonRequestFiles struct {
	requestsRoot *os.Root
	plansRoot    *os.Root
	activeRoot   *os.Root
	archiveRoot  *os.Root
}

// planningOpenedRoot is one opened view root with its cleaned configured path key and directory identity.
type planningOpenedRoot struct {
	root *os.Root
	key  string
	info os.FileInfo
}

// openPlanningRoot opens one view directory below the workspace and records its cleaned key and identity.
func openPlanningRoot(root, workspace, dir string) (planningOpenedRoot, error) {
	opened, key, err := platform.OpenLocalDir(root, workspace, dir)
	if err != nil {
		return planningOpenedRoot{}, err
	}
	info, err := opened.Stat(".")
	if err != nil {
		_ = opened.Close()
		return planningOpenedRoot{}, platform.ErrWatchPathUnsafe
	}
	return planningOpenedRoot{root: opened, key: key, info: info}, nil
}

func openPlanningFiles(root string, startup l1.StartupConfig) (daemonRequestFiles, error) {
	var files daemonRequestFiles
	paths := startup.Config.Paths
	requests, err := openPlanningRoot(root, paths.Workspace, paths.Requests)
	if err != nil {
		return daemonRequestFiles{}, err
	}
	files.requestsRoot = requests.root
	plans, err := openPlanningRoot(root, paths.Workspace, paths.Plans)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.plansRoot = plans.root
	active, err := openPlanningRoot(root, paths.Workspace, paths.Active)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.activeRoot = active.root
	archive, err := openPlanningRoot(root, paths.Workspace, paths.Archive)
	if err != nil {
		files.Close()
		return daemonRequestFiles{}, err
	}
	files.archiveRoot = archive.root
	if !planningRootsAllowed(requests, plans, active, archive) {
		files.Close()
		return daemonRequestFiles{}, platform.ErrWatchPathUnsafe
	}
	return files, nil
}

// planningRootsAllowed accepts only the supported Plans/Active shared directory overlap.
func planningRootsAllowed(requests, plans, active, archive planningOpenedRoot) bool {
	return !planningRootsOverlap(requests, plans) &&
		!planningRootsOverlap(requests, active) &&
		!planningRootsOverlap(requests, archive) &&
		!planningRootsOverlap(archive, plans) &&
		!planningRootsOverlap(archive, active) &&
		(!planningRootsOverlap(plans, active) || planningRootsSame(plans, active))
}

// planningRootsOverlap reports whether two roots share or nest under one path or name one directory.
func planningRootsOverlap(first, second planningOpenedRoot) bool {
	if planningRootsSame(first, second) {
		return true
	}
	return planningPathContains(first.key, second.key) || planningPathContains(second.key, first.key)
}

// planningRootsSame reports whether two roots name one directory by key or device and inode.
func planningRootsSame(first, second planningOpenedRoot) bool {
	return first.key == second.key || os.SameFile(first.info, second.info)
}

// planningPathContains reports whether parent equals child or one of child's path ancestors.
func planningPathContains(parent, child string) bool {
	return parent == child || strings.HasPrefix(child, parent+"/")
}

// Close releases every opened root. It is safe on a zero value and on a repeated call.
func (f daemonRequestFiles) Close() {
	for _, root := range []*os.Root{f.requestsRoot, f.plansRoot, f.activeRoot, f.archiveRoot} {
		if root != nil {
			_ = root.Close()
		}
	}
}

// ReadRequestFile reads one watched request file below the request root.
func (f daemonRequestFiles) ReadRequestFile(ctx context.Context, name string) ([]byte, error) {
	data, err := platform.ReadBoundedRequestFile(ctx, f.requestsRoot, name, planningRequestLimit)
	var readErr *platform.FileReadError
	if errors.As(err, &readErr) &&
		(readErr.Kind == platform.FileReadSymlink || readErr.Kind == platform.FileReadNotRegular) {
		return nil, daemon.ErrRequestSymlink
	}
	return data, err
}

// ReplaceRequestFile replaces one held request file when its digest still equals expected.
func (f daemonRequestFiles) ReplaceRequestFile(
	ctx context.Context, name string, data []byte, expected leaf.Digest,
) error {
	err := platform.ReplaceRequestFile(ctx, f.requestsRoot, name, data, expected)
	switch {
	case errors.Is(err, platform.ErrRequestChanged):
		return daemon.ErrRequestFileChanged
	case errors.Is(err, platform.ErrRequestWriteFailed):
		return daemon.ErrRequestWriteFailed
	default:
		return err
	}
}

// ListRequestFiles returns the regular Markdown files below the request root.
func (f daemonRequestFiles) ListRequestFiles(_ context.Context) ([]string, error) {
	dir, err := f.requestsRoot.Open(".")
	if err != nil {
		return nil, err
	}
	defer func() { _ = dir.Close() }()
	entries, err := dir.ReadDir(-1)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() && strings.HasSuffix(entry.Name(), requestMarkdownSuffix) {
			names = append(names, entry.Name())
		}
	}
	slices.Sort(names)
	return names, nil
}

// WritePlanView writes the rendered view atomically below the plans root.
func (f daemonRequestFiles) WritePlanView(_ context.Context, filename string, data []byte) error {
	temp, err := writePlanViewTemp(f.plansRoot, data)
	if err != nil {
		return err
	}
	if err = f.plansRoot.Rename(temp, filename); err != nil {
		_ = f.plansRoot.Remove(temp)
		return err
	}
	return nil
}

// writePlanViewTemp writes data to a new synced temporary file in root and returns its name.
func writePlanViewTemp(root *os.Root, data []byte) (string, error) {
	temp, err := planningTempName()
	if err != nil {
		return "", err
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, planningViewMode)
	if err != nil {
		return "", err
	}
	writeErr := planningWriteAndSync(file, data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(temp)
		return "", errors.New("plan view write failed")
	}
	return temp, nil
}

func planningTempName() (string, error) {
	raw := make([]byte, planningViewTempByte)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return planningViewTemp + hex.EncodeToString(raw), nil
}

func planningWriteAndSync(file *os.File, data []byte) error {
	if _, err := file.Write(data); err != nil {
		return err
	}
	return file.Sync()
}
