package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	executorImage    = "registry.example/worker@sha256:2222222222222222222222222222222222222222222222222222222222222222"
	executorBaseSHA1 = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	executorBase256  = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	executorBaseTree = "cccccccccccccccccccccccccccccccccccccccc"
)

type executorPortalGit struct {
	format     l0.GitObjectFormat
	resolved   l0.GitOID
	resolveErr error
	refs       []broker.PortalRef
	baseRefs   []string
}

func (g *executorPortalGit) ObjectFormat(context.Context, broker.PortalRef) (l0.GitObjectFormat, error) {
	return g.format, nil
}
func (g *executorPortalGit) CheckConfig(context.Context, broker.PortalRef) error { return nil }
func (g *executorPortalGit) ResolveBase(
	_ context.Context, ref broker.PortalRef, baseRef string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	g.refs = append(g.refs, ref)
	g.baseRefs = append(g.baseRefs, baseRef)
	if g.resolveErr != nil {
		return "", "", g.resolveErr
	}
	return g.format, g.resolved, nil
}

func (g *executorPortalGit) ListTree(context.Context, broker.PortalRef, l0.GitOID) ([]l0.GitTreeEntry, error) {
	return nil, nil
}

func (g *executorPortalGit) ReadBlob(
	context.Context, broker.PortalRef, l0.GitOID, int64, func([]byte) error,
) error {
	return nil
}

func (g *executorPortalGit) ReadRef(context.Context, broker.PortalRef, string) (l0.GitOID, bool, error) {
	return "", false, nil
}

func (g *executorPortalGit) TreeOIDOfCommit(context.Context, broker.PortalRef, l0.GitOID) (l0.GitOID, error) {
	return "", nil
}

type executorGitResolver struct {
	git  broker.PortalGit
	err  error
	refs []broker.PortalRef
}

func (r *executorGitResolver) Git(ref broker.PortalRef) (broker.PortalGit, error) {
	r.refs = append(r.refs, ref)
	if r.err != nil {
		return nil, r.err
	}
	return r.git, nil
}

type executorBroker struct {
	exportFn func(context.Context, broker.PortalRef, l0.GitOID, broker.BaseTreeSink) (l0.BaseExport, error)
	refs     []broker.PortalRef
	bases    []l0.GitOID
}

func (b *executorBroker) ExportBase(
	ctx context.Context, ref broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
) (l0.BaseExport, error) {
	b.refs = append(b.refs, ref)
	b.bases = append(b.bases, base)
	if b.exportFn != nil {
		return b.exportFn(ctx, ref, base, sink)
	}
	return l0.BaseExport{Commit: base, TreeOID: executorBaseTree, ObjectFormat: l0.GitObjectFormatSHA1}, nil
}

type executorProgress struct {
	progress l1.StepProgress
	err      error
}

func (p *executorProgress) RunStepProgress(context.Context, leaf.RunID) (l1.StepProgress, error) {
	return p.progress, p.err
}

type executorBlueprints struct {
	role string
	raw  []byte
	err  error
}

func (b *executorBlueprints) ScopeKey() string { return "executor" }
func (b *executorBlueprints) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	if b.err != nil {
		return nil, b.err
	}
	if role != b.role {
		return nil, io.EOF
	}
	return append([]byte(nil), b.raw...), nil
}

func (b *executorBlueprints) ListBlueprints(context.Context) ([]string, error) {
	return []string{b.role}, nil
}

type executorOptions struct {
	objective     string
	plan          schemas.Plan
	maxIterations float64
	timeoutSec    float64
	blueprint     string
	format        l0.GitObjectFormat
	resolved      l0.GitOID
	image         string
	provider      leaf.ProviderType
	progress      l1.StepProgress
	step          int
}

func executorPlan() schemas.Plan {
	return schemas.Plan{
		Title: schemas.Set("Core plan"), Description: "Change one file.",
		Steps: schemas.Set([]schemas.PlanStep{{
			Step: 1, Title: "Edit file", Description: "Write src/a.txt",
			Actions: schemas.Set([]schemas.PlanAction{{
				Tool: "write_file",
				Params: map[string]schemas.Value{
					"path":    {Kind: schemas.KindString, Text: "src/a.txt"},
					"content": {Kind: schemas.KindString, Text: "hello"},
				},
			}}),
		}}),
	}
}

const executorBlueprintRaw = "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
	"capabilities: [read_file, write_file]\n---\n\nYou are careful.\n"

type executorFixture struct {
	f       *planFixture
	h       *harness
	git     *executorPortalGit
	res     *executorGitResolver
	broker  *executorBroker
	prog    *executorProgress
	blue    *executorBlueprints
	parks   *daemon.ParkWriter
	grant   schemas.ApprovalGrant
	opts    executorOptions
	cfg     daemon.StepExecutorConfig
	exec    daemon.StepExecutor
	timeout time.Duration
}

func newExecutorFixture(t *testing.T, edits ...func(*executorOptions)) *executorFixture {
	t.Helper()
	opts := executorOptions{
		objective: "do the objective", plan: executorPlan(),
		maxIterations: 7, timeoutSec: 23.4, blueprint: executorBlueprintRaw,
		format: l0.GitObjectFormatSHA1, resolved: executorBaseSHA1,
		image: executorImage, provider: leaf.ProviderMock,
		progress: l1.StepProgress{PendingStep: 1, PendingRound: 1}, step: 1,
	}
	for _, edit := range edits {
		edit(&opts)
	}
	f := newPlanFixture(t, func(s *planFixtureSpec) { s.plan = opts.plan })
	f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
		snap.Generation = "gen-1"
		snap.Config.Agents = schemas.AgentsConfig{
			DefaultModel: "mock", MaxIterations: opts.maxIterations, TimeoutSec: opts.timeoutSec,
		}
	})
	factoryRequest := schemas.FactoryRequest{
		RequestID: planRequestID, Deliverable: leaf.DeliverablePlan, Objective: opts.objective,
		Scope: schemas.RequestScope{},
		Ingress: schemas.IngressProvenance{
			Source: leaf.IngressLocal, SourceRef: "request.md", ExternalEventID: "request.md",
			SenderClaim: "local-operator",
		},
		Requester: schemas.RunRequesterClaim{Subject: "local-operator", Tenant: schemas.Set(leaf.TenantID("local"))},
	}
	requestBytes, err := schemas.EncodeFactoryRequest(factoryRequest)
	if err != nil {
		t.Fatal(err)
	}
	f.publish(l1.RunSlotRequest, "ingress", requestBytes)
	f.approved()
	f.journal.events = append(f.journal.events, f.stateEvent(leaf.RunStateExecuting, f.planDigest))
	grant := f.grant(f.grantSlots()[0])

	h := newHarness(t)
	h.channels.script = nil
	git := &executorPortalGit{format: opts.format, resolved: opts.resolved}
	resolver := &executorGitResolver{git: git}
	exportBroker := &executorBroker{}
	progress := &executorProgress{progress: opts.progress}
	blue := &executorBlueprints{role: "coder", raw: []byte(opts.blueprint)}
	parks := newTestParkWriter(t, f)
	cfg := daemon.StepExecutorConfig{
		ExecutionRuntime: testExecutionRuntime(f, nil),
		Parks:            parks, Progress: progress, Approvals: f.journal,
		Git: resolver, Broker: exportBroker, Attempts: h.coord, Blueprints: blue,
		Config:            f.config,
		ProviderSelection: l0.ProviderSelection{Provider: opts.provider, Model: "mock", ID: "mock"},
		Image:             opts.image,
	}
	exec, err := daemon.NewStepExecutor(cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	return &executorFixture{
		f: f, h: h, git: git, res: resolver, broker: exportBroker, prog: progress,
		blue: blue, parks: parks, grant: grant, opts: opts,
		cfg: cfg, exec: exec, timeout: time.Duration(opts.timeoutSec * float64(time.Second)),
	}
}

func expectedExecutorTask(
	t *testing.T, opts executorOptions, runID leaf.RunID, requestID leaf.RequestID,
) attempt.ExecutionTask {
	t.Helper()
	role := "coder"
	caps := []string{"read_file", "write_file"}
	promptInput := l0.PromptInput{
		SystemPrompt: "You are careful.", Role: role, Capabilities: strings.Join(caps, ", "),
		Request: opts.objective,
		Plan:    leaf.PromptPlanStepTaskPrefix + "Edit file" + leaf.PromptPlanStepReasoningPrefix + "Write src/a.txt",
		Portal:  planAlias, TraceID: string(runID),
		VisibleTools: l0.CoreExecutionToolNames(),
	}
	if _, err := l0.BuildExecutionPrompt(promptInput); err != nil {
		t.Fatal(err)
	}
	return attempt.ExecutionTask{
		SchemaVersion: 1, RunID: runID, RequestID: requestID, Step: opts.step, Title: "Edit file",
		Prompt: attempt.ExecutionPrompt{
			SystemPrompt: "You are careful.", Role: role, Capabilities: caps,
			Request: opts.objective, Plan: promptInput.Plan, Portal: planAlias, TraceID: string(runID),
		},
		Actions: []attempt.ExecutionAction{{
			Tool:   "write_file",
			Params: json.RawMessage(`{"content":"hello","path":"src/a.txt"}`),
		}},
		AllowedTools: l0.CoreExecutionToolNames(), MaxIterations: int(opts.maxIterations),
		MaxToolCalls: attempt.DefaultExecutionMaxToolCalls, MaxFileBytes: attempt.DefaultExecutionMaxFileBytes,
		ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature:               leaf.ReactDefaultTemperature, MaxTokens: leaf.ReactDefaultMaxTokens,
	}
}

func TestStepExecutorBuildsCoreExecutionTaskFromRunAndConfig(t *testing.T) {
	f := newExecutorFixture(t)
	if _, execErr := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); execErr != nil {
		t.Fatalf("ExecuteStep: %v", execErr)
	}
	assets := f.h.workspaces.lastAssets(t)
	if len(assets.Files) != 2 {
		t.Fatalf("asset files = %v", assets.Files)
	}
	rawTask := assets.Files[attempt.ExecutionTaskPath]
	task, err := attempt.DecodeExecutionTask(rawTask)
	if err != nil {
		t.Fatalf("DecodeExecutionTask: %v", err)
	}
	want := expectedExecutorTask(t, f.opts, planRunIDValue, planRequestID)
	var gotParams, wantParams map[string]any
	if err := json.Unmarshal(task.Actions[0].Params, &gotParams); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(want.Actions[0].Params, &wantParams); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotParams, wantParams) {
		t.Fatalf("action params = %v, want %v", gotParams, wantParams)
	}
	task.Actions[0].Params = want.Actions[0].Params
	if !reflect.DeepEqual(task, want) {
		t.Fatalf("task = %+v, want %+v", task, want)
	}
	ws := f.h.workspaces.last(t)
	if ws.identity.CompletionTimeout != f.timeout {
		t.Fatalf("completion timeout = %v, want %v", ws.identity.CompletionTimeout, f.timeout)
	}
	if len(ws.Mounts()) != 5 {
		t.Fatalf("execute-step mounts = %d, want 5", len(ws.Mounts()))
	}

	fractional := newExecutorFixture(t, func(o *executorOptions) { o.maxIterations = 7.5 })
	if _, err := fractional.exec.ExecuteStep(t.Context(), planRunIDValue, 1, fractional.grant); err == nil {
		t.Fatal("fractional max_iterations succeeded")
	}
	if len(fractional.h.workspaces.prepared) != 0 {
		t.Fatal("fractional max_iterations started an attempt")
	}
}

//nolint:gocognit,gocyclo // The test checks constructor, attempt and timeout sources.
func TestStepExecutorSourcesImageTimeoutAndProvider(t *testing.T) {
	f := newExecutorFixture(t)
	refuse := func(name string, edit func(*daemon.StepExecutorConfig)) {
		t.Helper()
		cfg := f.cfg
		edit(&cfg)
		if _, err := daemon.NewStepExecutor(cfg); !errors.Is(err, daemon.ErrInvalidStartup) {
			t.Errorf("%s constructor error = %v, want ErrInvalidStartup", name, err)
		}
	}
	refuse("empty image", func(c *daemon.StepExecutorConfig) { c.Image = "" })
	refuse("unpinned image", func(c *daemon.StepExecutorConfig) { c.Image = "worker:test" })
	refuse("unsupported provider", func(c *daemon.StepExecutorConfig) {
		c.ProviderSelection = l0.ProviderSelection{Provider: leaf.ProviderAnthropic}
	})
	refuse("nil parks", func(c *daemon.StepExecutorConfig) { c.Parks = nil })

	for _, provider := range []leaf.ProviderType{leaf.ProviderMock, leaf.ProviderOpenAIChat} {
		cfg := f.cfg
		cfg.ProviderSelection = l0.ProviderSelection{Provider: provider, Model: "mock", ID: "mock"}
		if _, err := daemon.NewStepExecutor(cfg); err != nil {
			t.Errorf("provider %q refused: %v", provider, err)
		}
	}

	custom := newExecutorFixture(t, func(o *executorOptions) { o.image = executorImage })
	var runSpec attempt.WorkerRunSpec
	custom.h.runtime.run = func(_ context.Context, spec attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		runSpec = spec
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	if _, err := custom.exec.ExecuteStep(t.Context(), planRunIDValue, 1, custom.grant); err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if runSpec.ImageDigest != executorImage {
		t.Fatalf("attempt image = %q, want %q", runSpec.ImageDigest, executorImage)
	}

	short := newExecutorFixture(t, func(o *executorOptions) { o.timeoutSec = 4.4 })
	if _, err := short.exec.ExecuteStep(t.Context(), planRunIDValue, 1, short.grant); err != nil {
		t.Fatalf("short timeout ExecuteStep: %v", err)
	}
	if len(short.h.workspaces.prepared) != 0 {
		t.Fatal("short timeout launched an attempt")
	}
	if len(short.h.journal.actions()) != 0 {
		t.Fatalf("attempt rows = %v, want none", short.h.journal.actions())
	}
	rows := short.f.journal.rowsOf(daemon.EventExecutionStepFailed)
	if len(rows) != 1 {
		t.Fatalf("step failed rows = %d, want 1", len(rows))
	}
	var payload map[string]any
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["run_id"] != planRunIDValue || payload["step"] != float64(1) ||
		payload["round"] != float64(1) || payload["reason"] != daemon.AttemptReasonAttemptTimeout {
		t.Fatalf("step failed payload = %v", payload)
	}
	if state := lastParkRunState(short.f); state != leaf.RunStateParked {
		t.Fatalf("run state = %q, want parked", state)
	}
	if len(short.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)) != 0 {
		t.Fatal("attempt_timeout park wrote a security row")
	}
}

func lastParkRunState(f *planFixture) leaf.RunState {
	events := f.journal.eventsOf(schemas.FactoryEventRunStateChanged)
	if len(events) == 0 {
		return ""
	}
	return events[len(events)-1].RunState.Value
}

//nolint:gocognit,gocyclo // The test checks both formats and every binding refusal.
func TestStepExecutorResolvesBaseRevision(t *testing.T) {
	for _, tc := range []struct {
		name     string
		format   l0.GitObjectFormat
		resolved l0.GitOID
		revision string
	}{
		{"sha1 placeholder", l0.GitObjectFormatSHA1, executorBaseSHA1, strings.Repeat("0", 40)},
		{"sha256 placeholder", l0.GitObjectFormatSHA256, executorBase256, strings.Repeat("0", 40)},
		{"sha256 zero oid", l0.GitObjectFormatSHA256, executorBase256, strings.Repeat("0", 64)},
		{"sha1 bound nonzero", l0.GitObjectFormatSHA1, executorBaseSHA1, executorBaseSHA1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newExecutorFixture(t, func(o *executorOptions) {
				o.format, o.resolved = tc.format, tc.resolved
			})
			if tc.revision != f.grant.BaseRevision {
				replaceGrant(t, f, func(g *schemas.ApprovalGrant) { g.BaseRevision = tc.revision })
			}
			if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
				t.Fatalf("ExecuteStep: %v", err)
			}
			if len(f.broker.bases) != 1 || f.broker.bases[0] != tc.resolved {
				t.Fatalf("export bases = %v, want [%s]", f.broker.bases, tc.resolved)
			}
			if len(f.git.baseRefs) != 1 || f.git.baseRefs[0] != "main" {
				t.Fatalf("resolve base refs = %v, want [main]", f.git.baseRefs)
			}
			wantRef := broker.PortalRef{
				Alias: planAlias, Generation: planGeneration, RepositoryID: "portal/" + planAlias,
			}
			if len(f.broker.refs) != 1 || f.broker.refs[0] != wantRef {
				t.Fatalf("export ref = %+v, want %+v", f.broker.refs, wantRef)
			}
			if len(f.f.journal.rowsOf(daemon.EventExecutionBaseExported)) != 1 {
				t.Fatal("missing execution.base.exported row")
			}
		})
	}

	failures := map[string]func(*executorFixture){
		"mismatch": func(f *executorFixture) {
			replaceGrant(t, f, func(g *schemas.ApprovalGrant) { g.BaseRevision = strings.Repeat("d", 40) })
		},
		"malformed": func(f *executorFixture) {
			replaceGrant(t, f, func(g *schemas.ApprovalGrant) { g.BaseRevision = "not-a-commit" })
		},
		"resolve failure": func(f *executorFixture) {
			f.git.resolveErr = errors.New("resolve failed")
		},
	}
	for name, fault := range failures {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t)
			fault(f)
			if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
				t.Fatalf("ExecuteStep: %v", err)
			}
			if len(f.broker.refs) != 0 || len(f.h.workspaces.prepared) != 0 {
				t.Fatal("binding failure prepared or exported")
			}
			if got := lastParkRunState(f.f); got != leaf.RunStateParked {
				t.Fatalf("run state = %q, want parked", got)
			}
			escSlot, err := l1.NewRunSlot(l1.RunSlotEscalation,
				escalationSlotID(daemon.PlanReasonApprovalBindingMissing))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := f.f.directory().ReadRunContent(t.Context(), escSlot)
			if err != nil {
				t.Fatalf("escalation slot: %v", err)
			}
			esc, err := schemas.DecodeEscalation(raw, schemas.DefaultLimits())
			if err != nil || esc.Kind != leaf.EscalationKindApprovalRequired {
				t.Fatalf("escalation = %+v, %v", esc, err)
			}
			securityRows := f.f.journal.rowsOf(l1.JournalActionSecurityEvaluated)
			if len(securityRows) != 1 {
				t.Fatalf("security rows = %d, want 1", len(securityRows))
			}
			event, err := schemas.DecodeSecurityEvent(securityRows[0].Payload, schemas.DefaultLimits())
			if err != nil || event.Outcome != schemas.SecurityOutcomeApprovalRequired ||
				event.Cause != "run parked for an approval" || event.EffectRef.IsSet() {
				t.Fatalf("security event = %+v, %v", event, err)
			}
			if len(f.f.journal.rowsOf("git.commit.created")) != 0 ||
				len(f.f.journal.rowsOf("factory.effect.intended")) != 0 {
				t.Fatal("binding failure wrote effect or commit rows")
			}
		})
	}
}

func replaceGrant(t *testing.T, f *executorFixture, edit func(*schemas.ApprovalGrant)) {
	t.Helper()
	item := f.f.grantSlots()[0]
	grant := f.grant
	edit(&grant)
	raw, err := schemas.EncodeApprovalGrant(grant)
	if err != nil {
		t.Fatal(err)
	}
	f.f.replaceSlot(l1.RunSlotGrant, item, raw)
	f.grant = grant
}

//nolint:gocognit,gocyclo // The integration test checks export, manifest, retention and rows.
func TestStepExecutorBaseExportAndManifest(t *testing.T) {
	f := newExecutorFixture(t)
	expectedTask := expectedExecutorTask(t, f.opts, planRunIDValue, planRequestID)
	promptInput := l0.PromptInput{
		SystemPrompt: "You are careful.", Role: "coder", Capabilities: "read_file, write_file",
		Request: f.opts.objective, Plan: expectedTask.Prompt.Plan, Portal: planAlias,
		TraceID: planRunIDValue, VisibleTools: l0.CoreExecutionToolNames(),
	}
	prompt, err := l0.BuildExecutionPrompt(promptInput)
	if err != nil {
		t.Fatal(err)
	}
	req := daemon.AttemptRunRequest{
		RunID: planRunIDValue, Step: 1,
		ExecuteStep: &daemon.ExecuteStepSpec{
			RunID: planRunIDValue, Step: 1, Prompt: prompt, Task: expectedTask,
		},
	}
	report := executeStepReportFor(t, req)
	report.RefusedCalls = []attempt.RefusedCall{{Tool: "write_file", Path: "x.txt"}}
	f.h.channels.script = reportScript(&report)
	f.h.workspaces.report = attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 4, Links: 1, SHA256: execResultHex,
		}},
	}
	baseEntry := l0.TreeEntry{
		Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: 0,
		GitOID: l0.GitOID(strings.Repeat("a", 40)),
		SHA256: "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855",
	}
	candidateEntry := l0.TreeEntry{
		Path: "src/a.txt", Kind: l0.TreeEntryKindFile, Mode: 0o100644, Size: 5,
		GitOID: l0.GitOID(strings.Repeat("b", 40)),
		SHA256: "2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824",
	}
	sink := &fakeBaseTreeSink{}
	f.h.workspaces.setup = func(ws *fakeWorkspace) {
		ws.sink = sink
		ws.resultDigest = execResultHex
		ws.stepResult = attempt.StepResult{
			SchemaVersion: 1, Answer: "done", Iterations: 2, ToolCalls: 3,
			Files: []string{"src/a.txt"}, Outcome: "completed",
		}
		ws.walkManifest = l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: []l0.TreeEntry{candidateEntry}}
	}
	f.broker.exportFn = func(
		ctx context.Context, _ broker.PortalRef, base l0.GitOID, s broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		if writeErr := s.WriteEntry(ctx, baseEntry, nil); writeErr != nil {
			return l0.BaseExport{}, writeErr
		}
		return l0.BaseExport{
			Commit: base, TreeOID: executorBaseTree, ObjectFormat: l0.GitObjectFormatSHA1,
			Manifest: l0.TreeManifest{ObjectFormat: l0.GitObjectFormatSHA1, Entries: []l0.TreeEntry{baseEntry}},
			Bytes:    0, Entries: 1,
		}, nil
	}
	outcome, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
	if err != nil {
		t.Fatalf("ExecuteStep: %v", err)
	}
	if outcome.Base.Commit != executorBaseSHA1 || outcome.Base.Entries != 1 ||
		outcome.Candidate.ObjectFormat != l0.GitObjectFormatSHA1 ||
		len(outcome.Candidate.Entries) != 1 || len(outcome.Changes) != 1 ||
		outcome.Changes[0].Path != "src/a.txt" || outcome.Changes[0].Op != l0.TreeChangeModify {
		t.Fatalf("outcome = %+v", outcome)
	}
	if outcome.AttemptID == "" || outcome.Round != 1 || outcome.Workspace == nil || !outcome.Proof.Valid() {
		t.Fatalf("outcome identity = %+v", outcome)
	}
	if outcome.Result.Outcome != "completed" || outcome.Iterations != 2 || outcome.ToolCalls != 3 ||
		!reflect.DeepEqual(outcome.RefusedCalls, report.RefusedCalls) {
		t.Fatalf("outcome result = %+v", outcome)
	}
	if len(sink.entries) != 1 || sink.entries[0] != "src/a.txt" {
		t.Fatalf("sink entries = %v", sink.entries)
	}
	ws := f.h.workspaces.last(t)
	if len(ws.released) != 0 || ws.tokenRemoved != 1 {
		t.Fatalf("retained workspace released=%v tokenRemoved=%d", ws.released, ws.tokenRemoved)
	}
	baseRows := f.f.journal.rowsOf(daemon.EventExecutionBaseExported)
	startedRows := f.f.journal.rowsOf(daemon.EventExecutionStepStarted)
	if len(baseRows) != 1 || len(startedRows) != 1 {
		t.Fatalf("base=%d started=%d rows", len(baseRows), len(startedRows))
	}
	var basePayload map[string]any
	if err = json.Unmarshal(baseRows[0].Payload, &basePayload); err != nil {
		t.Fatal(err)
	}
	wantBase := map[string]any{
		"run_id": planRunIDValue, "step": float64(1), "round": float64(1),
		"commit": executorBaseSHA1, "object_format": "sha1", "entries": float64(1), "bytes": float64(0),
	}
	if !reflect.DeepEqual(basePayload, wantBase) {
		t.Fatalf("base exported payload = %v, want %v", basePayload, wantBase)
	}
	var startedPayload map[string]any
	if err = json.Unmarshal(startedRows[0].Payload, &startedPayload); err != nil {
		t.Fatal(err)
	}
	wantStarted := map[string]any{
		"run_id": planRunIDValue, "step": float64(1), "round": float64(1),
		"attempt_id": outcome.AttemptID, "base_commit": executorBaseSHA1,
	}
	if !reflect.DeepEqual(startedPayload, wantStarted) {
		t.Fatalf("step started payload = %v, want %v", startedPayload, wantStarted)
	}
	if len(f.f.journal.rowsOf("execution.step.finished")) != 0 ||
		len(f.f.journal.rowsOf("git.commit.created")) != 0 ||
		len(f.f.journal.rowsOf("factory.effect.intended")) != 0 {
		t.Fatal("Step 6 wrote finish, commit or effect rows")
	}
}

func TestStepExecutorPromptEqualsBuildExecutionPrompt(t *testing.T) {
	f := newExecutorFixture(t)
	expectedTask := expectedExecutorTask(t, f.opts, planRunIDValue, planRequestID)
	promptInput := l0.PromptInput{
		SystemPrompt: "You are careful.", Role: "coder", Capabilities: "read_file, write_file",
		Request: f.opts.objective, Plan: expectedTask.Prompt.Plan, Portal: planAlias,
		TraceID: planRunIDValue, VisibleTools: l0.CoreExecutionToolNames(),
	}
	prompt, err := l0.BuildExecutionPrompt(promptInput)
	if err != nil {
		t.Fatal(err)
	}
	req := daemon.AttemptRunRequest{
		RunID: planRunIDValue, Step: 1,
		ExecuteStep: &daemon.ExecuteStepSpec{
			RunID: planRunIDValue, Step: 1, Prompt: prompt, Task: expectedTask,
		},
	}
	report := executeStepReportFor(t, req)
	f.h.channels.script = reportScript(&report)
	f.h.workspaces.report = attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 4, Links: 1, SHA256: execResultHex,
		}},
	}
	f.h.workspaces.setup = func(ws *fakeWorkspace) {
		ws.resultDigest = execResultHex
		ws.stepResult = attempt.StepResult{
			SchemaVersion: 1, Answer: "done", Iterations: 1, ToolCalls: 0,
			Files: []string{}, Outcome: "completed",
		}
	}
	if _, execErr := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); execErr != nil {
		t.Fatalf("ExecuteStep: %v", execErr)
	}
	assets := f.h.workspaces.lastAssets(t)
	taskBytes := assets.Files[attempt.ExecutionTaskPath]
	task, err := attempt.DecodeExecutionTask(taskBytes)
	if err != nil {
		t.Fatal(err)
	}
	gotPrompt := string(assets.Files[attempt.ExecutionPromptPath])
	if gotPrompt != prompt {
		t.Fatalf("prompt asset = %q, want %q", gotPrompt, prompt)
	}
	rebuilt, err := l0.BuildExecutionPrompt(l0.PromptInput{
		SystemPrompt: task.Prompt.SystemPrompt, Role: task.Prompt.Role,
		Capabilities: strings.Join(task.Prompt.Capabilities, ", "), Request: task.Prompt.Request,
		Plan: task.Prompt.Plan, Portal: task.Prompt.Portal, TraceID: task.Prompt.TraceID,
		VisibleTools: task.AllowedTools,
	})
	if err != nil || rebuilt != gotPrompt {
		t.Fatalf("rebuilt prompt = %q, %v; want %q", rebuilt, err, gotPrompt)
	}

	oversized := newExecutorFixture(t, func(o *executorOptions) {
		o.blueprint = strings.Repeat("x", leaf.MaxPlanningPromptBytes+1)
	})
	if _, err := oversized.exec.ExecuteStep(t.Context(), planRunIDValue, 1, oversized.grant); err == nil {
		t.Fatal("oversized prompt was accepted")
	}
	if len(oversized.h.workspaces.prepared) != 0 {
		t.Fatal("oversized prompt started an attempt")
	}
}
