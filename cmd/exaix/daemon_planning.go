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
	close        func()
}

// planningConfig builds the config-derived planning continuation fields.
func planningConfig(
	startup l1.StartupConfig, selection l0.ProviderSelection, configSource daemon.PlanningConfigSource,
) daemon.PlanContinuationConfig {
	budgetPolicy, promptTokenizer := planningPromptSettings(startup.Config)
	return daemon.PlanContinuationConfig{
		Image:         startup.Config.Planning.Image,
		Model:         startup.Config.Agents.DefaultModel,
		ContextWindow: daemon.DefaultPlanningContextWindowTokens,
		BudgetPolicy:  budgetPolicy, Tokenizer: promptTokenizer,
		ConfigSource: configSource,
		BlueprintGrant: l1.BlueprintAccessGrant{
			Tenant: attemptSourceTenant, Read: true, Tools: planningToolCatalogNames(),
		},
		RouteReplay:            l0.RouteReplay(selection),
		RequestAnalysisEnabled: startup.Config.RequestAnalysis.Enabled,
		PolicyRevision:         startup.Generation,
		Clock:                  time.Now, NewID: newUUIDv4,
	}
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

// openDaemonPlanning wires the admission controller and the planning continuation.
// It returns no controller when the planning image is absent or no trusted worker backend exists.
//
//nolint:revive // The explicit dependencies keep the daemon wiring readable.
func openDaemonPlanning(
	root string, startup l1.StartupConfig, selection l0.ProviderSelection,
	configSource daemon.PlanningConfigSource, store *journalstore.Store, provider daemon.ProviderBroker,
	portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	e := daemonPlanning{close: func() {}}
	requests, err := openPlanningFiles(root, startup)
	if err != nil {
		return daemonPlanning{close: func() {}}, err
	}
	e.requests = requests
	submitter := newDaemonRequestSubmitter(requests.requestsRoot, portal, store, ownerUID, logger)
	e.submitter = submitter
	attempts := openDaemonAttempts(root, startup, logger)
	e.attempts = attempts
	image := startup.Config.Planning.Image
	if image == "" || attempts == nil {
		return e, nil
	}
	_, promptTokenizer := planningPromptSettings(startup.Config)
	coordinator, err := daemon.NewAttemptCoordinator(daemon.Startup{
		Journal: store, Provider: provider, PortalTools: daemonPortalTools{broker: portal.broker, uid: ownerUID},
		PlanningConfig: configSource, Tokenizer: promptTokenizer, BindingChecker: submitter,
		Clock: time.Now, NewID: newUUIDv4, Attempts: attempts, Logger: logger,
	})
	if err != nil {
		return daemonPlanning{close: func() {}}, err
	}
	e.coordinator = coordinator
	runRoot, cleanup, err := openPlanningRunRoot(root, startup)
	if err != nil {
		return daemonPlanning{close: func() {}}, err
	}
	agents, err := platform.OpenAgentsSource(
		filepath.Join(workspacePath(root, startup.Config.Paths.Blueprints), attemptAgentsDir),
		attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	skills, err := platform.OpenSkillSource(
		filepath.Join(workspacePath(root, startup.Config.Paths.Blueprints), attemptSkillsDir),
		attemptSourceTenant, attemptSourceGeneration,
	)
	if err != nil {
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	planAttempts := daemonPlanAttempts{coordinator: coordinator}
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	continuationCfg := planningConfig(startup, selection, configSource)
	continuationCfg.Journal = store
	continuationCfg.Runs = runs
	continuationCfg.Blueprints = agents
	continuationCfg.Skills = daemonPlanSkills{source: skills}
	continuationCfg.Attempts = planAttempts
	continuationCfg.Tokens = store
	continuationCfg.Views = requests
	continuationCfg.Bindings = store
	continuationCfg.BindingChecker = submitter
	continuationCfg.PortalContext = daemonPortalContext{broker: portal.broker, uid: ownerUID}
	continuationCfg.Logger = logger
	continuation, err := daemon.NewPlanContinuation(continuationCfg)
	if err != nil {
		_ = requests.plansRoot.Close()
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requests, Journal: store, Runs: runs, Continue: continuation,
		Gate:     daemon.NewIntakeGate(startup.Config.QualityGate, provider),
		Replacer: requests, OwnerUID: ownerUID,
		TenantID: attemptSourceTenant, PrincipalID: leaf.SubjectID(planningPrincipalID),
		AdapterID: "workspace-request-watcher", Model: startup.Config.Agents.DefaultModel,
		Blueprint: leaf.DefaultAgentRole, WorkflowVer: requestWorkflowVersion,
		NewID: newUUIDv4, Clock: time.Now, Logger: logger,
	})
	if err != nil {
		_ = requests.plansRoot.Close()
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	e.controller = controller
	e.clarifier = controller
	e.planAttempts = planAttempts
	e.close = func() {
		_ = requests.requestsRoot.Close()
		_ = requests.plansRoot.Close()
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
	}
	return e, nil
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

// LoadSkills returns the requested and default skills in order.
func (r daemonPlanSkills) LoadSkills(
	ctx context.Context, requested, defaults []string,
) (*l0.SkillsContext, error) {
	// Request pins come first, then Blueprint defaults. Phase 261 matches no skill by trigger (D-261-14).
	selected := l0.MergePlanningSkills(requested, nil, defaults, nil)
	if len(selected) == 0 {
		//nolint:nilnil // no selected skills is a valid empty result.
		return nil, nil
	}
	matched := &l0.SkillsContext{Matched: make([]l0.SkillMatch, 0, len(selected))}
	for _, name := range selected {
		raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillFileName)
		if err != nil {
			return nil, err
		}
		frontmatter, err := l1.DecodeSkillFile(raw)
		if err != nil {
			return nil, err
		}
		critical, err := r.skillCritical(ctx, name)
		if err != nil {
			return nil, err
		}
		matched.Matched = append(matched.Matched, l0.SkillMatch{
			Name: name, Description: frontmatter.Description, Content: string(raw), Critical: critical,
			SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
		})
	}
	matched.TotalAvailable = int64(len(matched.Matched))
	return matched, nil
}

// skillCritical reads the optional exaix.yaml sidecar of one skill. A missing sidecar means not critical, and a
// sidecar that does not decode refuses the load like an invalid SKILL.md.
func (r daemonPlanSkills) skillCritical(ctx context.Context, name string) (bool, error) {
	raw, err := r.source.ReadSkillFile(ctx, name, platform.SkillSidecarFileName)
	readErr, isRead := errors.AsType[*platform.FileReadError](err)
	if isRead && readErr.Kind == platform.FileReadMissing {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	sidecar, err := l1.DecodeSkillSidecar(raw)
	if err != nil {
		return false, err
	}
	return sidecar.Critical.IsSet() && sidecar.Critical.Value, nil
}

// planningPromptSettings resolves the prompt-budget policy of the startup config and the planning tokenizer.
// A config without [budget_enforcement] keeps the kept defaults: enforcement on for cloud and local models.
// The persisted override store is not wired in this phase, so the override reader is nil.
func planningPromptSettings(cfg schemas.Config) (l0.PromptBudgetPolicy, l0.Tokenizer) {
	effective := l1.ResolveEffectiveBudgetPolicy(cfg, nil)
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

// daemonRequestFiles reads watched requests and writes plan views below two scoped roots.
type daemonRequestFiles struct {
	requestsRoot *os.Root
	plansRoot    *os.Root
}

func openPlanningFiles(root string, startup l1.StartupConfig) (daemonRequestFiles, error) {
	requests, _, err := platform.OpenLocalDir(root, startup.Config.Paths.Workspace, startup.Config.Paths.Requests)
	if err != nil {
		return daemonRequestFiles{}, err
	}
	plans, _, err := platform.OpenLocalDir(root, startup.Config.Paths.Workspace, startup.Config.Paths.Plans)
	if err != nil {
		_ = requests.Close()
		return daemonRequestFiles{}, err
	}
	return daemonRequestFiles{requestsRoot: requests, plansRoot: plans}, nil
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
	root := f.plansRoot
	temp, err := planningTempName()
	if err != nil {
		return err
	}
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, planningViewMode)
	if err != nil {
		return err
	}
	writeErr := planningWriteAndSync(file, data)
	closeErr := file.Close()
	if writeErr != nil || closeErr != nil {
		_ = root.Remove(temp)
		return errors.New("plan view write failed")
	}
	if err = root.Rename(temp, filename); err != nil {
		_ = root.Remove(temp)
		return err
	}
	return nil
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
