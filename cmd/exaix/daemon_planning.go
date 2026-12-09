package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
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
	coordinator  *daemon.AttemptCoordinator
	attempts     *daemon.AttemptSeams
	planAttempts daemon.PlanAttemptRunner
	submitter    *daemonRequestSubmitter
	close        func()
}

// openDaemonPlanning wires the admission controller and the planning continuation.
// It returns no controller when the planning image is absent or no trusted worker backend exists.
func openDaemonPlanning(
	root string, startup l1.StartupConfig, store *journalstore.Store, provider daemon.ProviderBroker,
	portal *daemonPortalAdapter, ownerUID uint32, logger *slog.Logger,
) (daemonPlanning, error) {
	e := daemonPlanning{close: func() {}}
	submitter, err := openDaemonRequestSubmitter(root, startup, portal, store, ownerUID, logger)
	if err != nil {
		return daemonPlanning{close: func() {}}, err
	}
	e.submitter = submitter
	attempts := openDaemonAttempts(root, startup, logger)
	e.attempts = attempts
	image := startup.Config.Planning.Image
	if image == "" || attempts == nil {
		return e, nil
	}
	coordinator, err := daemon.NewAttemptCoordinator(daemon.Startup{
		Journal: store, Provider: provider, Clock: time.Now, NewID: newUUIDv4,
		Attempts: attempts, Logger: logger,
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
	requests, err := openPlanningFiles(root, startup)
	if err != nil {
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	planAttempts := daemonPlanAttempts{coordinator: coordinator}
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), runRoot)
	}
	continuation, err := daemon.NewPlanContinuation(daemon.PlanContinuationConfig{
		Journal: store, Runs: runs, Files: requests, Blueprints: agents,
		Skills: daemonPlanSkills{source: skills}, Attempts: planAttempts, Tokens: store, Views: requests,
		Bindings: store, BindingChecker: submitter,
		PortalContext: daemonPortalContext{broker: portal.broker, uid: ownerUID},
		Image:         image, Model: startup.Config.Agents.DefaultModel,
		ContextWindow:          daemon.DefaultPlanningContextWindowTokens,
		RequestAnalysisEnabled: startup.Config.RequestAnalysis.Enabled,
		QualityGateEnabled:     startup.Config.QualityGate.Enabled,
		PlanningToolsEnabled:   startup.Config.Planning.ToolsEnabled,
		PolicyRevision:         startup.Generation,
		Clock:                  time.Now, NewID: newUUIDv4, Logger: logger,
	})
	if err != nil {
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requests, Journal: store, Runs: runs, Continue: continuation,
		TenantID: attemptSourceTenant, PrincipalID: leaf.SubjectID(planningPrincipalID),
		AdapterID: "workspace-request-watcher", Model: startup.Config.Agents.DefaultModel,
		Blueprint: leaf.DefaultAgentRole, WorkflowVer: requestWorkflowVersion,
		NewID: newUUIDv4, Clock: time.Now, Logger: logger,
	})
	if err != nil {
		_ = skills.Close()
		_ = agents.Close()
		cleanup()
		return daemonPlanning{close: func() {}}, err
	}
	e.controller = controller
	e.planAttempts = planAttempts
	e.close = func() {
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
	prompt := spec.Prompt
	for {
		response := r.coordinator.Run(ctx, daemon.AttemptRunRequest{
			Image: spec.Image, Task: daemon.AttemptTaskPlan, Role: spec.Role,
			Lang: attempt.AttemptLanguage(spec.Lang), Prompt: &prompt,
			Classification: spec.Classification, TraceID: spec.TraceID,
		})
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
		return nil, errors.New(string(reply.Reason))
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
	selected := l0.MergePlanningSkills(nil, requested, defaults, nil)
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
		matched.Matched = append(matched.Matched, l0.SkillMatch{
			Name: name, Description: frontmatter.Description, Content: string(raw),
			SourcePath: path.Join(attemptSkillsAsset, name, platform.SkillFileName),
		})
	}
	matched.TotalAvailable = int64(len(matched.Matched))
	return matched, nil
}

// daemonRequestFiles reads watched requests and writes plan views below two scoped roots.
type daemonRequestFiles struct {
	requestsRoot string
	plansRoot    string
}

func openPlanningFiles(root string, startup l1.StartupConfig) (daemonRequestFiles, error) {
	requestsDir, _, err := platform.EnsureLocalDir(
		root, startup.Config.Paths.Workspace, startup.Config.Paths.Requests,
	)
	if err != nil {
		return daemonRequestFiles{}, err
	}
	plansDir, _, err := platform.EnsureLocalDir(root, startup.Config.Paths.Workspace, startup.Config.Paths.Plans)
	if err != nil {
		return daemonRequestFiles{}, err
	}
	return daemonRequestFiles{requestsRoot: requestsDir, plansRoot: plansDir}, nil
}

// ReadRequestFile reads one watched request file below the request root.
func (f daemonRequestFiles) ReadRequestFile(_ context.Context, name string) ([]byte, error) {
	root, err := os.OpenRoot(f.requestsRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	info, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return nil, daemon.ErrRequestSymlink
	}
	file, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, planningRequestLimit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > planningRequestLimit {
		return nil, errors.New("request file too large")
	}
	return data, nil
}

// ListRequestFiles returns the regular Markdown files below the request root.
func (f daemonRequestFiles) ListRequestFiles(_ context.Context) ([]string, error) {
	root, err := os.OpenRoot(f.requestsRoot)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	dir, err := root.Open(".")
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
	info, err := os.Lstat(f.plansRoot)
	if err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return errors.New("plan_view_unsafe")
	}
	root, err := os.OpenRoot(f.plansRoot)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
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
