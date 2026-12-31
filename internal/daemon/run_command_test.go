package daemon_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	rcRunCommandImage = "docker.io/library/golang@sha256:" +
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	rcRunCommandToken = "c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3c3"
	rcRunCommandID    = "44444444-5555-4666-8777-888888888888"
	rcBluePrint       = "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\npermitted_tools: [read_file, write_file, run_command]\n" +
		"---\n\nYou are careful.\n"
)

// ensureSchema lets the planning fixture stand in for the attempt coordinator journal.
func (j *planJournal) EnsureSchema(context.Context) error { return nil }

func rcRunCommandConfig() schemas.RunCommandConfig {
	return schemas.RunCommandConfig{
		Enabled:        true,
		Image:          rcRunCommandImage,
		TimeoutMS:      120000,
		StallTimeoutMS: 30000,
		MaxOutputBytes: 1 << 20,
		MemoryLimit:    "2g",
		CPULimit:       "2.0",
		PIDsLimit:      64,
		TmpfsLimit:     "256m",
		WorkDiskLimit:  "1g",
	}
}

type rcCommandRunner struct {
	mu      sync.Mutex
	calls   []daemon.CommandRunSpec
	results []daemon.CommandRunResult
	runErr  error
}

func (r *rcCommandRunner) RunCommand(
	_ context.Context, spec daemon.CommandRunSpec,
) (daemon.CommandRunResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, spec)
	if r.runErr != nil {
		return daemon.CommandRunResult{}, r.runErr
	}
	if len(r.results) == 0 {
		return daemon.CommandRunResult{}, nil
	}
	index := min(len(r.calls)-1, len(r.results)-1)
	return r.results[index], nil
}

func (r *rcCommandRunner) snapshot() []daemon.CommandRunSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]daemon.CommandRunSpec(nil), r.calls...)
}

type rcPrefetcher struct {
	mu    sync.Mutex
	calls []daemon.DependencyPrefetchRequest
	err   error
}

func (p *rcPrefetcher) Prefetch(
	_ context.Context, req daemon.DependencyPrefetchRequest,
) (daemon.DependencyPrefetchResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls = append(p.calls, req)
	if p.err != nil {
		return daemon.DependencyPrefetchResult{}, p.err
	}
	return daemon.DependencyPrefetchResult{Toolchain: req.Toolchain}, nil
}

func (p *rcPrefetcher) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *rcPrefetcher) last() daemon.DependencyPrefetchRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[len(p.calls)-1]
}

type rcManifestReader struct {
	manifests []daemon.DependencyManifest
	err       error
}

func (r rcManifestReader) ReadDependencyManifests(
	context.Context, string,
) ([]daemon.DependencyManifest, error) {
	return r.manifests, r.err
}

type rcNotifyHandler struct {
	inner  slog.Handler
	target string
	signal chan struct{}
}

func (h *rcNotifyHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *rcNotifyHandler) Handle(ctx context.Context, record slog.Record) error {
	if record.Message == h.target {
		select {
		case h.signal <- struct{}{}:
		default:
		}
	}
	return h.inner.Handle(ctx, record)
}

func (h *rcNotifyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &rcNotifyHandler{inner: h.inner.WithAttrs(attrs), target: h.target, signal: h.signal}
}

func (h *rcNotifyHandler) WithGroup(name string) slog.Handler {
	return &rcNotifyHandler{inner: h.inner.WithGroup(name), target: h.target, signal: h.signal}
}

func rcCompatibleConfig() schemas.Config {
	return schemas.Config{
		System: schemas.SystemConfig{
			AllowNet: []string{"127.0.0.1:43210"}, HasAllowNet: true,
		},
		Tools: schemas.ToolsConfig{RunCommand: rcRunCommandConfig()},
		Security: schemas.SecurityConfig{
			Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID: "local-fixture", Origin: "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			},
		},
		AI: &schemas.AiConfig{
			Provider: string(leaf.ProviderOpenAIChat), Model: schemas.Set("compat-fixture-v1"),
			Compatible: &schemas.CompatibleChatOverride{
				Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
				Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
				AllowInsecureLoopback: schemas.Set(true),
			},
		},
	}
}

// rcAddRegistry registers the pinned Go module proxy destination.
func rcAddRegistry(c *schemas.Config) {
	c.Security.Egress.Destinations = append(c.Security.Egress.Destinations, schemas.EgressDestination{
		ID: "registry-go", Origin: l0.RegistryOriginGo,
		Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
		MaxClassification: leaf.DataClassificationInternal,
	})
	if !c.System.HasAllowNet {
		c.System.HasAllowNet = true
		c.System.AllowNet = nil
	}
	c.System.AllowNet = append(c.System.AllowNet, "proxy.golang.org")
}

func rcExecutionTask() attempt.ExecutionTask {
	return attempt.ExecutionTask{
		SchemaVersion: 1, RunID: planRunIDValue, RequestID: planRequestID, Step: 1, Title: "step",
		Prompt:  attempt.ExecutionPrompt{Capabilities: []string{}},
		Actions: []attempt.ExecutionAction{},
		AllowedTools: l0.CoreExecutionToolNames(
			l0.CoreExecutionOptions{RunCommandEnabled: true},
		),
		MaxIterations: 5, MaxToolCalls: attempt.DefaultExecutionMaxToolCalls,
		MaxFileBytes: attempt.DefaultExecutionMaxFileBytes, GrepMaxResults: 50,
		GrepExcludeDirs: []string{}, ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature: leaf.ReactDefaultTemperature, MaxTokens: leaf.ReactDefaultMaxTokens,
	}
}

type rcFixture struct {
	f           *planFixture
	gate        *daemon.DependencyGate
	parks       *daemon.ParkWriter
	runner      *rcCommandRunner
	prefetcher  *rcPrefetcher
	manifests   *rcManifestReader
	logs        *bytes.Buffer
	logger      *slog.Logger
	harness     *harness
	parkSignal  chan struct{}
	scriptDone  chan struct{}
	scriptRes   daemon.RunCommandResult
	scriptErr   error
	scriptMu    sync.Mutex
	scriptCalls int
	coordConfig daemon.AttemptCoordinatorConfig
}

func newRCFixture(t *testing.T, editConfig func(*schemas.Config)) *rcFixture {
	t.Helper()
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{
			leaf.RunStatePlanning, leaf.RunStateAwaitingPlanApproval, leaf.RunStateExecuting,
		}
		s.plan = planWithTools("read_file")
	})
	cfg := editConfig
	if cfg == nil {
		cfg = func(*schemas.Config) {}
	}
	f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
		snap.Generation = "gen-1"
		snap.Config = rcCompatibleConfig()
		cfg(&snap.Config)
	})
	logs := &bytes.Buffer{}
	parkSignal := make(chan struct{}, 8)
	handler := &rcNotifyHandler{
		inner:  slog.NewJSONHandler(logs, nil),
		target: daemon.EventNeedsDependencyParked,
		signal: parkSignal,
	}
	logger := slog.New(handler)
	rt := testExecutionRuntime(f, logger)
	parks, err := daemon.NewParkWriter(daemon.ParkWriterConfig{
		ExecutionRuntime: rt, Config: f.config.Current,
	})
	if err != nil {
		t.Fatalf("NewParkWriter: %v", err)
	}
	prefetcher := &rcPrefetcher{}
	manifests := &rcManifestReader{manifests: []daemon.DependencyManifest{{
		Name: "go.mod", Content: []byte("module fixture\n\ngo 1.24\n"),
	}}}
	gate, err := daemon.NewDependencyGate(daemon.DependencyGateConfig{
		ExecutionRuntime: rt,
		Parks:            parks,
		Events:           f.journal,
		Config:           f.config.Current,
		OwnerUID:         planOwnerUID,
		Prefetcher:       prefetcher,
		Manifests:        manifests,
	})
	if err != nil {
		t.Fatalf("NewDependencyGate: %v", err)
	}
	runner := &rcCommandRunner{results: []daemon.CommandRunResult{
		{ExitCode: 1, Stdout: "go: no required module provides package example.com/x"},
		{ExitCode: 0, Stdout: "ok"},
	}}
	h := newHarness(t)
	h.runtime.run = nil
	h.channels.script = nil
	scriptDone := make(chan struct{})
	fixture := &rcFixture{
		f: f, gate: gate, parks: parks, runner: runner, prefetcher: prefetcher,
		manifests: manifests, logs: logs, logger: logger, harness: h,
		parkSignal: parkSignal, scriptDone: scriptDone, scriptCalls: 1,
	}
	h.channels.script = func(ctx context.Context, wh daemon.WorkerHandler) {
		defer close(scriptDone)
		handler, ok := wh.(interface {
			RunCommand(context.Context, daemon.RunCommandRequest) (daemon.RunCommandResult, error)
		})
		if !ok {
			fixture.setScript(daemon.RunCommandResult{}, errors.New("handler lacks RunCommand"))
			return
		}
		var (
			res    daemon.RunCommandResult
			runErr error
		)
		for range fixture.callCount() {
			res, runErr = handler.RunCommand(ctx, daemon.RunCommandRequest{
				Command: "go", Args: []string{"test", "./..."},
			})
			if runErr != nil {
				break
			}
		}
		fixture.setScript(res, runErr)
	}
	h.runtime.run = func(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		<-scriptDone
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	var idMu sync.Mutex
	nextID := 0
	newID := func() (string, error) {
		idMu.Lock()
		defer idMu.Unlock()
		nextID++
		return rcUUID(nextID), nil
	}
	coord, err := daemon.NewAttemptCoordinator(daemon.AttemptCoordinatorConfig{
		Journal: f.journal, PlanningConfig: f.config.Current,
		CommandRunner: runner, Dependencies: gate,
		Clock: func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) },
		NewID: newID, Logger: logger,
		Attempts: &daemon.AttemptSeams{
			Runtime: h.runtime, Assets: fakeAssets{}, Workspaces: h.workspaces,
			Channels: h.channels, NewToken: func() (string, error) { return rcRunCommandToken, nil },
		},
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	h.coord = coord
	fixture.coordConfig = daemon.AttemptCoordinatorConfig{}
	return fixture
}

func rcUUID(n int) string {
	digits := "0123456789abcdef"
	out := []byte("00000000-0000-4000-8000-000000000000")
	hex := make([]byte, 12)
	for index := range hex {
		hex[11-index] = digits[(n>>(index*4))&0xf]
	}
	copy(out[len(out)-12:], hex)
	return string(out)
}

func (f *rcFixture) setScript(res daemon.RunCommandResult, err error) {
	f.scriptMu.Lock()
	f.scriptRes, f.scriptErr = res, err
	f.scriptMu.Unlock()
}

func (f *rcFixture) setCallCount(count int) {
	f.scriptMu.Lock()
	f.scriptCalls = count
	f.scriptMu.Unlock()
}

func (f *rcFixture) callCount() int {
	f.scriptMu.Lock()
	defer f.scriptMu.Unlock()
	return f.scriptCalls
}

func (f *rcFixture) scriptResult() (daemon.RunCommandResult, error) {
	f.scriptMu.Lock()
	defer f.scriptMu.Unlock()
	return f.scriptRes, f.scriptErr
}

func (f *rcFixture) startAttempt(
	t *testing.T,
) (cancel context.CancelFunc, done <-chan daemon.AttemptRunResponse) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	results := make(chan daemon.AttemptRunResponse, 1)
	go func() {
		results <- f.harness.coord.Run(ctx, daemon.AttemptRunRequest{
			Image: attemptImage, Task: daemon.AttemptTaskExecuteStep,
			RunID: planRunIDValue, Step: 1, TraceID: planRunIDValue,
			Classification: leaf.DataClassificationInternal,
			ExecuteStep: &daemon.ExecuteStepSpec{
				RunID: planRunIDValue, Step: 1, Prompt: "execution prompt", Task: rcExecutionTask(),
			},
		})
	}()
	return cancel, results
}

func (f *rcFixture) approvalRequest(t *testing.T) daemon.ControlRequest {
	t.Helper()
	raw := []byte(`{"v":1,"op":"dependency.approve","run_id":"` + planRunIDValue + `","toolchain":"go"}`)
	req, ok := daemon.DecodeControlRequest(raw)
	if !ok {
		t.Fatal("DecodeControlRequest refused the dependency approval frame")
	}
	req.Peer = daemon.PeerIdentity{UID: planOwnerUID}
	return req
}

func (f *rcFixture) assertLogRunID(t *testing.T, message, field string) {
	t.Helper()
	for line := range bytes.SplitSeq(bytes.TrimSpace(f.logs.Bytes()), []byte("\n")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if record["msg"] == message && record[field] == planRunIDValue {
			return
		}
	}
	t.Fatalf("no log record %q with %s=%q in %s", message, field, planRunIDValue, f.logs.String())
}

//nolint:gocognit // The table checks all offer refusal outcomes and the enabled offer.
func TestRunCommandOfferGate(t *testing.T) {
	permitted := "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\npermitted_tools: [read_file, write_file, run_command]\n" +
		"---\n\nYou are careful.\n"
	unpermitted := "---\nagent_role: \"coder\"\nname: \"Coder\"\n" +
		"capabilities: [read_file, write_file]\npermitted_tools: [read_file, write_file]\n" +
		"---\n\nYou are careful.\n"
	cases := map[string]struct {
		config     func(*schemas.Config)
		blue       string
		runner     daemon.CommandRunner
		wantOn     bool
		wantReason string
	}{
		"disabled": {
			config: func(c *schemas.Config) { c.Tools.RunCommand.Enabled = false },
			blue:   permitted, runner: &rcCommandRunner{}, wantOn: false,
			wantReason: daemon.RunCommandOfferDisabled,
		},
		"not permitted": {
			config: func(c *schemas.Config) { c.Tools.RunCommand = rcRunCommandConfig() },
			blue:   unpermitted, runner: &rcCommandRunner{}, wantOn: false,
			wantReason: daemon.RunCommandOfferNotPermitted,
		},
		"toolchain unconfigured": {
			config: func(c *schemas.Config) {
				c.Tools.RunCommand = rcRunCommandConfig()
				c.Tools.RunCommand.Image = ""
			},
			blue: permitted, runner: &rcCommandRunner{}, wantOn: false,
			wantReason: daemon.RunCommandOfferToolchainUnconfigured,
		},
		"runtime unavailable": {
			config: func(c *schemas.Config) { c.Tools.RunCommand = rcRunCommandConfig() },
			blue:   permitted, runner: nil, wantOn: false,
			wantReason: daemon.RunCommandOfferRuntimeUnavailable,
		},
		"enabled": {
			config: func(c *schemas.Config) { c.Tools.RunCommand = rcRunCommandConfig() },
			blue:   permitted, runner: &rcCommandRunner{}, wantOn: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t, func(o *executorOptions) {
				o.blueprint = tc.blue
				o.commandRunner = tc.runner
				o.approved = nil
				o.config = tc.config
			})
			if tc.config == nil {
				f.opts.config = nil
			}
			task, _ := f.executedTask(t)
			names := task.AllowedTools
			got := false
			for _, tool := range names {
				if tool == string(leaf.ToolRunCommand) {
					got = true
				}
			}
			if got != tc.wantOn {
				t.Fatalf("AllowedTools = %v, run_command present = %v, want %v", names, got, tc.wantOn)
			}
			records := f.f.records(daemon.RecordRunCommandOfferWithheld)
			if tc.wantOn {
				if len(records) != 0 {
					t.Fatalf("offer withheld records = %+v, want none", records)
				}
			} else {
				if len(records) != 1 || records[0]["run_id"] != planRunIDValue ||
					records[0]["trace_id"] != planRunIDValue || records[0]["reason"] != tc.wantReason ||
					records[0]["step"] != float64(1) {
					t.Fatalf("offer withheld records = %+v, want reason %q", records, tc.wantReason)
				}
			}
			if tc.wantOn && !strings.Contains(task.Prompt.SystemPrompt, "You are careful") {
				t.Fatalf("prompt = %q", task.Prompt.SystemPrompt)
			}
		})
	}
}

//nolint:gocognit,gocyclo // The integration test checks dispatch, prefetch, grant and journal rows together.
func TestRunCommandWorkerDispatch(t *testing.T) {
	f := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan daemon.AttemptRunResponse, 1)
	go func() {
		done <- f.harness.coord.Run(ctx, daemon.AttemptRunRequest{
			Image: attemptImage, Task: daemon.AttemptTaskExecuteStep,
			RunID: planRunIDValue, Step: 1, TraceID: planRunIDValue,
			Classification: leaf.DataClassificationInternal,
			ExecuteStep: &daemon.ExecuteStepSpec{
				RunID: planRunIDValue, Step: 1, Prompt: "execution prompt", Task: rcExecutionTask(),
			},
		})
	}()
	// The first command returns dependency_unavailable; approve it so the retry succeeds.
	select {
	case <-f.parkSignal:
	case <-t.Context().Done():
		t.Fatal("run_command did not park on needs_dependency")
	}
	if resp := f.gate.Handle(t.Context(), f.approvalRequest(t)); !resp.OK {
		t.Fatalf("dependency approval = %+v, want OK", resp)
	}
	<-f.scriptDone
	<-done
	res, runErr := f.scriptResult()
	if runErr != nil || res.ExitCode != 0 || res.Stdout != "ok" {
		t.Fatalf("run_command result = %+v, %v", res, runErr)
	}
	calls := f.runner.snapshot()
	if len(calls) != 2 {
		t.Fatalf("command runner calls = %d, want 2", len(calls))
	}
	first := calls[0]
	if strings.Join(first.Command, " ") != "go test ./..." || first.WorkDir != "/attempt/work" ||
		first.DepsDir != "/attempt/deps" || first.WorkRoot != "/attempt/work" ||
		first.DepsRoot != "/attempt/deps" || first.CommandID == "" {
		t.Fatalf("command spec = %+v", first)
	}
	assertCommandDepsHandovers(t, f.harness.runtime)
	if first.Config.Image != rcRunCommandImage || !first.Config.Enabled {
		t.Fatalf("command config = %+v", first.Config)
	}
	if got := f.prefetcher.count(); got != 1 {
		t.Fatalf("prefetch calls = %d, want 1", got)
	}
	prefetch := f.prefetcher.last()
	if prefetch.Toolchain != l0.ToolchainGo || prefetch.WorkDir != "/attempt/work" ||
		prefetch.DepsDir != "/attempt/deps" || !prefetch.Registry.Valid() ||
		prefetch.Registry.Origin() != l0.RegistryOriginGo ||
		prefetch.Registry.DestinationID() != "registry-go" {
		t.Fatalf("prefetch request = %+v", prefetch)
	}
	rows := f.f.journal.rowsOf(daemon.EventRunCommandDepUnavailable)
	if len(rows) != 1 {
		t.Fatalf("dependency_unavailable rows = %d, want 1", len(rows))
	}
	if !strings.Contains(string(rows[0].Payload), `"run_id":"`+planRunIDValue+`"`) {
		t.Fatal("dependency_unavailable journal row has no run_id")
	}
	var payload map[string]any
	if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload["run_id"] != planRunIDValue || payload["trace_id"] != planRunIDValue ||
		payload["reason"] != l0.RunCommandReasonDependencyUnavailable {
		t.Fatalf("dependency_unavailable payload = %v", payload)
	}
	if len(f.f.journal.rowsOf(daemon.EventNeedsDependencyParked)) != 1 {
		t.Fatalf("needs_dependency park rows = %d, want 1",
			len(f.f.journal.rowsOf(daemon.EventNeedsDependencyParked)))
	}
	f.assertLogRunID(t, daemon.EventRunCommandDepUnavailable, "run_id")
	f.assertLogRunID(t, daemon.EventRunCommandDepUnavailable, "trace_id")
	f.assertLogRunID(t, daemon.EventNeedsDependencyParked, "run_id")
	f.assertLogRunID(t, daemon.EventNeedsDependencyParked, "trace_id")
	if got := lastParkRunState(f.f); got != leaf.RunStateExecuting {
		t.Fatalf("run state = %q, want executing after approval", got)
	}
	grants := f.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)
	if len(grants) != 2 || grants[0].GrantState.Value != leaf.ApprovalGrantApproved ||
		grants[1].GrantState.Value != leaf.ApprovalGrantConsumed {
		t.Fatalf("grant events = %+v, want approved then consumed", grants)
	}
	// A second approval is refused and does not fetch again.
	second := f.gate.Handle(t.Context(), f.approvalRequest(t))
	if second.OK || second.Reason != daemon.DependencyReasonNotPending {
		t.Fatalf("second approval = %+v, want not pending", second)
	}
	if f.prefetcher.count() != 1 {
		t.Fatalf("prefetch calls after second approval = %d, want 1", f.prefetcher.count())
	}
}

func TestFixRunCommandDepsHandOverFailureReclaims(t *testing.T) {
	f := newRCFixture(t, nil)
	f.harness.runtime.handOverWorkErr = errors.New("deps chown failed")
	cancel, done := f.startAttempt(t)
	select {
	case <-f.scriptDone:
	case <-t.Context().Done():
		t.Fatal("run_command handover failure did not finish")
	}
	_, scriptErr := f.scriptResult()
	if scriptErr == nil || !strings.Contains(scriptErr.Error(), "deps handover") {
		t.Fatalf("RunCommand error = %v, want deps handover failure", scriptErr)
	}
	cancel()
	<-done
	rt := f.harness.runtime
	rt.mu.Lock()
	reclaims := slices.Clone(rt.workReclaimDirs)
	rt.mu.Unlock()
	if got := countDir(reclaims, "/attempt/deps"); got != 1 {
		t.Fatalf("deps reclaims = %d (%v), want 1 after handover failure", got, reclaims)
	}
}

func assertCommandDepsHandovers(t *testing.T, rt *fakeRuntime) {
	t.Helper()
	rt.mu.Lock()
	handOvers := slices.Clone(rt.workHandOverDirs)
	reclaims := slices.Clone(rt.workReclaimDirs)
	rt.mu.Unlock()
	if got := countDir(handOvers, "/attempt/deps"); got != 2 {
		t.Fatalf("deps handovers = %d (%v), want one per command", got, handOvers)
	}
	if got := countDir(reclaims, "/attempt/deps"); got != 2 {
		t.Fatalf("deps reclaims = %d (%v), want one per command", got, reclaims)
	}
}

func countDir(paths []string, want string) int {
	count := 0
	for _, path := range paths {
		if path == want {
			count++
		}
	}
	return count
}

//nolint:gocognit // The table checks each dependency approval refusal with its journal effect.
func TestRunCommandNeedsDependencyRefusals(t *testing.T) {
	cases := map[string]struct {
		edit   func(*schemas.Config)
		mani   *rcManifestReader
		reason string
	}{
		"only provider loopback route allowed": {
			reason: daemon.DependencyReasonEgressDenied,
		},
		"egress denied": {
			edit: func(c *schemas.Config) {
				c.Security.Egress.Destinations = nil
			},
			reason: daemon.DependencyReasonEgressDenied,
		},
		"manifest escape": {
			edit: func(c *schemas.Config) { rcAddRegistry(c) },
			mani: &rcManifestReader{manifests: []daemon.DependencyManifest{{
				Name: "go.mod", Content: []byte("module fixture\nreplace example.com/x => ../local\n"),
			}}},
			reason: l0.RunCommandReasonManifestEscapeRefused,
		},
		"oversized manifest": {
			edit: func(c *schemas.Config) { rcAddRegistry(c) },
			mani: &rcManifestReader{manifests: []daemon.DependencyManifest{{
				Name: "go.mod", Content: bytes.Repeat([]byte("a"), daemon.MaxDependencyManifestBytes+1),
			}}},
			reason: daemon.DependencyReasonManifestRefused,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRCFixture(t, tc.edit)
			if tc.mani != nil {
				f.manifests.manifests = tc.mani.manifests
			}
			cancel, done := f.startAttempt(t)
			select {
			case <-f.parkSignal:
			case <-t.Context().Done():
				t.Fatal("run_command did not park on needs_dependency")
			}
			resp := f.gate.Handle(t.Context(), f.approvalRequest(t))
			if resp.OK || resp.Reason != tc.reason {
				t.Fatalf("approval = %+v, want reason %q", resp, tc.reason)
			}
			if f.prefetcher.count() != 0 {
				t.Fatalf("prefetch calls = %d, want 0 after refusal", f.prefetcher.count())
			}
			if got := lastParkRunState(f.f); got != leaf.RunStateParked {
				t.Fatalf("run state = %q, want parked", got)
			}
			cancel()
			<-f.scriptDone
			<-done
			if len(f.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)) != 0 {
				t.Fatal("refused approval recorded a grant event")
			}
		})
	}
}

func (f *rcFixture) waitPark(t *testing.T) {
	t.Helper()
	select {
	case <-f.parkSignal:
	case <-t.Context().Done():
		t.Fatal("run_command did not park on needs_dependency")
	}
}

func rcDependencyApprovalRequest(t *testing.T) daemon.ControlRequest {
	t.Helper()
	raw := []byte(`{"v":1,"op":"dependency.approve","run_id":"` + planRunIDValue + `","toolchain":"go"}`)
	req, ok := daemon.DecodeControlRequest(raw)
	if !ok {
		t.Fatal("DecodeControlRequest refused the dependency approval frame")
	}
	req.Peer = daemon.PeerIdentity{UID: planOwnerUID}
	return req
}

func TestDependencyGateHandleRefusesForeignPeer(t *testing.T) {
	f := newRCFixture(t, nil)
	req := f.approvalRequest(t)
	req.Peer = daemon.PeerIdentity{UID: planOwnerUID + 1}
	resp := f.gate.Handle(t.Context(), req)
	if resp.OK || resp.Reason != daemon.ControlReasonUnauthorized {
		t.Fatalf("foreign peer approval = %+v, want unauthorized", resp)
	}
}

func TestDependencyApprovalCancellationPropagatesContextError(t *testing.T) {
	f := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	cancel, done := f.startAttempt(t)
	f.waitPark(t)
	cancel()
	<-f.scriptDone
	<-done
	if _, err := f.scriptResult(); !errors.Is(err, context.Canceled) {
		t.Fatalf("RunCommand error = %v, want context.Canceled", err)
	}
}

func TestDependencyApprovalJournalFailureDoesNotPrefetch(t *testing.T) {
	f := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	cancel, done := f.startAttempt(t)
	f.waitPark(t)
	f.f.journal.mu.Lock()
	f.f.journal.failCommit = errors.New("journal commit failed")
	f.f.journal.mu.Unlock()
	resp := f.gate.Handle(t.Context(), f.approvalRequest(t))
	if resp.OK || resp.Reason == "" {
		t.Fatalf("approval with journal failure = %+v, want refusal", resp)
	}
	if f.prefetcher.count() != 0 {
		t.Fatalf("prefetch calls = %d, want 0 after journal failure", f.prefetcher.count())
	}
	if len(f.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)) != 0 {
		t.Fatal("journal failure recorded a grant event")
	}
	cancel()
	<-f.scriptDone
	<-done
}

func TestDependencyApprovalDuplicateGrantDoesNotPrefetch(t *testing.T) {
	seed := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	cancelSeed, doneSeed := seed.startAttempt(t)
	seed.waitPark(t)
	if resp := seed.gate.Handle(t.Context(), seed.approvalRequest(t)); !resp.OK {
		t.Fatalf("seed approval = %+v, want OK", resp)
	}
	grants := seed.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)
	if len(grants) != 2 {
		t.Fatalf("seed grant events = %d, want 2", len(grants))
	}
	seedGrant := grants[0]
	cancelSeed()
	<-seed.scriptDone
	<-doneSeed

	dup := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	cancelDup, doneDup := dup.startAttempt(t)
	dup.waitPark(t)
	dup.f.journal.mu.Lock()
	dup.f.journal.events = append(dup.f.journal.events, seedGrant)
	dup.f.journal.mu.Unlock()
	resp := dup.gate.Handle(t.Context(), dup.approvalRequest(t))
	if resp.OK || resp.Reason != daemon.DependencyReasonAlreadyApproved {
		t.Fatalf("duplicate grant approval = %+v, want %s",
			resp, daemon.DependencyReasonAlreadyApproved)
	}
	if dup.prefetcher.count() != 0 {
		t.Fatalf("prefetch calls = %d, want 0 after duplicate grant", dup.prefetcher.count())
	}
	cancelDup()
	<-dup.scriptDone
	<-doneDup
}

func TestRunCommandTwoParksGetDistinctGrants(t *testing.T) {
	f := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	f.runner.results = []daemon.CommandRunResult{
		{ExitCode: 1, Stdout: "go: no required module provides package example.com/a"},
		{ExitCode: 0, Stdout: "first-ok"},
		{ExitCode: 1, Stdout: "go: no required module provides package example.com/b"},
		{ExitCode: 0, Stdout: "second-ok"},
	}
	f.setCallCount(2)
	cancel, done := f.startAttempt(t)
	f.waitPark(t)
	if resp := f.gate.Handle(t.Context(), f.approvalRequest(t)); !resp.OK {
		t.Fatalf("first approval = %+v, want OK", resp)
	}
	f.waitPark(t)
	if resp := f.gate.Handle(t.Context(), f.approvalRequest(t)); !resp.OK {
		t.Fatalf("second approval = %+v, want OK", resp)
	}
	<-f.scriptDone
	<-done
	res, runErr := f.scriptResult()
	if runErr != nil || res.Stdout != "second-ok" {
		t.Fatalf("run_command result = %+v, %v", res, runErr)
	}
	if f.prefetcher.count() != 2 {
		t.Fatalf("prefetch calls = %d, want 2", f.prefetcher.count())
	}
	grants := f.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged)
	if len(grants) != 4 || grants[0].RecordID == grants[2].RecordID ||
		grants[0].GrantState.Value != leaf.ApprovalGrantApproved ||
		grants[1].GrantState.Value != leaf.ApprovalGrantConsumed ||
		grants[2].GrantState.Value != leaf.ApprovalGrantApproved ||
		grants[3].GrantState.Value != leaf.ApprovalGrantConsumed {
		t.Fatalf("grant events = %+v, want two distinct approved/consumed grants", grants)
	}
	if rows := f.f.journal.rowsOf(daemon.EventDependencyApproved); len(rows) != 2 {
		t.Fatalf("dependency approval rows = %d, want 2", len(rows))
	}
	cancel()
}

func TestDependencyApprovalPrefetchFailureKeepsSingleGrant(t *testing.T) {
	f := newRCFixture(t, func(c *schemas.Config) { rcAddRegistry(c) })
	f.prefetcher.err = errors.New("prefetch failed")
	cancel, done := f.startAttempt(t)
	f.waitPark(t)
	resp := f.gate.Handle(t.Context(), f.approvalRequest(t))
	if resp.OK || resp.Reason != daemon.DependencyReasonPrefetchFailed {
		t.Fatalf("prefetch failure approval = %+v, want %s",
			resp, daemon.DependencyReasonPrefetchFailed)
	}
	if f.prefetcher.count() != 1 {
		t.Fatalf("prefetch calls = %d, want 1", f.prefetcher.count())
	}
	if grants := f.f.journal.eventsOf(schemas.FactoryEventGrantStateChanged); len(grants) != 2 {
		t.Fatalf("grant events after prefetch failure = %d, want 2", len(grants))
	}
	if got := lastParkRunState(f.f); got != leaf.RunStateExecuting {
		t.Fatalf("run state after prefetch failure = %q, want executing", got)
	}
	cancel()
	<-f.scriptDone
	<-done
}

type rcExecutorFixture struct {
	*executorFixture
	gate       *daemon.DependencyGate
	runner     *rcCommandRunner
	prefetcher *rcPrefetcher
	manifests  *rcManifestReader
	parkSignal chan struct{}
	scriptDone chan struct{}
	scriptRes  daemon.RunCommandResult
	scriptErr  error
	scriptMu   sync.Mutex
}

func newRCExecutorFixture(
	t *testing.T, edit func(*schemas.Config),
) *rcExecutorFixture {
	t.Helper()
	runner := &rcCommandRunner{results: []daemon.CommandRunResult{
		{ExitCode: 1, Stdout: "go: no required module provides package example.com/x"},
		{ExitCode: 0, Stdout: "ok"},
	}}
	executor := newExecutorFixture(t, func(o *executorOptions) {
		o.blueprint = rcBluePrint
		o.commandRunner = runner
		o.config = func(c *schemas.Config) {
			c.Tools.RunCommand = rcRunCommandConfig()
			if edit != nil {
				edit(c)
			}
		}
	})
	logs := &bytes.Buffer{}
	parkSignal := make(chan struct{}, 8)
	logger := slog.New(&rcNotifyHandler{
		inner: slog.NewJSONHandler(logs, nil), target: daemon.EventNeedsDependencyParked,
		signal: parkSignal,
	})
	rt := testExecutionRuntime(executor.f, logger)
	prefetcher := &rcPrefetcher{}
	manifests := &rcManifestReader{manifests: []daemon.DependencyManifest{{
		Name: "go.mod", Content: []byte("module fixture\n\ngo 1.24\n"),
	}}}
	gate, err := daemon.NewDependencyGate(daemon.DependencyGateConfig{
		ExecutionRuntime: rt, Parks: executor.parks, Events: executor.f.journal,
		Config: executor.f.config.Current, OwnerUID: planOwnerUID,
		Prefetcher: prefetcher, Manifests: manifests,
	})
	if err != nil {
		t.Fatalf("NewDependencyGate: %v", err)
	}
	var idMu sync.Mutex
	nextID := 0
	newID := func() (string, error) {
		idMu.Lock()
		defer idMu.Unlock()
		nextID++
		return rcUUID(nextID), nil
	}
	coord, err := daemon.NewAttemptCoordinator(daemon.AttemptCoordinatorConfig{
		Journal: executor.f.journal, PlanningConfig: executor.f.config.Current,
		CommandRunner: runner, Dependencies: gate,
		Clock: func() time.Time { return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC) },
		NewID: newID, Logger: logger,
		Attempts: &daemon.AttemptSeams{
			Runtime: executor.h.runtime, Assets: fakeAssets{},
			Workspaces: executor.h.workspaces, Channels: executor.h.channels,
			NewToken: func() (string, error) { return rcRunCommandToken, nil },
		},
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	executor.cfg.Attempts = coord
	executor.cfg.CommandRunner = runner
	exec, err := daemon.NewStepExecutor(executor.cfg)
	if err != nil {
		t.Fatalf("NewStepExecutor: %v", err)
	}
	executor.exec = exec
	fixture := &rcExecutorFixture{
		executorFixture: executor, gate: gate, runner: runner,
		prefetcher: prefetcher, manifests: manifests, parkSignal: parkSignal,
		scriptDone: make(chan struct{}),
	}
	executor.h.channels.script = func(ctx context.Context, wh daemon.WorkerHandler) {
		defer close(fixture.scriptDone)
		handler, ok := wh.(interface {
			RunCommand(context.Context, daemon.RunCommandRequest) (daemon.RunCommandResult, error)
		})
		if !ok {
			fixture.setScript(daemon.RunCommandResult{}, errors.New("handler lacks RunCommand"))
			return
		}
		res, runErr := handler.RunCommand(ctx, daemon.RunCommandRequest{
			Command: "go", Args: []string{"test", "./..."},
		})
		fixture.setScript(res, runErr)
	}
	executor.h.runtime.run = func(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
		<-fixture.scriptDone
		return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
	}
	return fixture
}

func (f *rcExecutorFixture) setScript(res daemon.RunCommandResult, err error) {
	f.scriptMu.Lock()
	f.scriptRes, f.scriptErr = res, err
	f.scriptMu.Unlock()
}

func (f *rcExecutorFixture) scriptResult() (daemon.RunCommandResult, error) {
	f.scriptMu.Lock()
	defer f.scriptMu.Unlock()
	return f.scriptRes, f.scriptErr
}

func (f *rcExecutorFixture) assertDependencyApproved(t *testing.T) {
	t.Helper()
	resp := f.gate.Handle(t.Context(), rcDependencyApprovalRequest(t))
	if !resp.OK {
		t.Fatalf("approval = %+v, want OK", resp)
	}
	if f.prefetcher.count() != 1 {
		t.Fatalf("prefetch calls = %d, want 1", f.prefetcher.count())
	}
	prefetch := f.prefetcher.last()
	if !prefetch.Registry.Valid() || prefetch.Registry.Origin() != l0.RegistryOriginGo ||
		prefetch.Registry.DestinationID() != "registry-go" {
		t.Fatalf("prefetch registry = %+v", prefetch.Registry)
	}
	if got := prefetch.Registry.Classification(); got != leaf.DataClassificationInternal {
		t.Fatalf("prefetch classification = %q, want %q", got, leaf.DataClassificationInternal)
	}
	<-f.scriptDone
	res, scriptErr := f.scriptResult()
	if scriptErr != nil || res.ExitCode != 0 || res.Stdout != "ok" {
		t.Fatalf("run_command result = %+v, %v", res, scriptErr)
	}
}

func (f *rcExecutorFixture) assertDependencyRefused(t *testing.T, reason string) {
	t.Helper()
	resp := f.gate.Handle(t.Context(), rcDependencyApprovalRequest(t))
	if resp.OK || resp.Reason != reason {
		t.Fatalf("approval = %+v, want reason %q", resp, reason)
	}
	if f.prefetcher.count() != 0 {
		t.Fatalf("prefetch calls = %d, want 0", f.prefetcher.count())
	}
}

//nolint:gocognit // The table checks trusted classification derivation for each portal outcome.
func TestFixExecuteStepDependencyTaintComesFromTrustedPortal(t *testing.T) {
	sandboxedPortal := func(c *schemas.Config) {
		c.Portals = []schemas.PortalPermissions{{
			Alias: planAlias, TargetPath: executorHostPath,
			Security: schemas.Set(schemas.PortalSecurityConfig{Mode: leaf.SecurityModeSandboxed}),
		}}
		rcAddRegistry(c)
	}
	hybridPortal := func(c *schemas.Config) {
		c.Portals = []schemas.PortalPermissions{{
			Alias: planAlias, TargetPath: executorHostPath,
			Security: schemas.Set(schemas.PortalSecurityConfig{Mode: leaf.SecurityModeHybrid}),
		}}
		rcAddRegistry(c)
	}
	invalidPortal := func(c *schemas.Config) {
		c.Portals = []schemas.PortalPermissions{{
			Alias: planAlias, TargetPath: executorHostPath,
			Security: schemas.Set(schemas.PortalSecurityConfig{Mode: leaf.SecurityMode("unknown")}),
		}}
		rcAddRegistry(c)
	}
	cases := map[string]struct {
		edit       func(*schemas.Config)
		after      func(*planFixture)
		wantOK     bool
		wantReason string
	}{
		"hybrid portal is local_only": {
			edit: hybridPortal, wantOK: false, wantReason: daemon.DependencyReasonLocalOnly,
		},
		"missing portal config fails closed": {
			edit: sandboxedPortal,
			after: func(f *planFixture) {
				f.config.set(func(snap *daemon.PlanningConfigSnapshot) { snap.Config.Portals = nil })
			},
			wantOK: false, wantReason: daemon.DependencyReasonLocalOnly,
		},
		"invalid portal mode fails closed": {
			edit: invalidPortal, wantOK: false, wantReason: daemon.DependencyReasonLocalOnly,
		},
		"duplicate portal alias fails closed": {
			edit: sandboxedPortal,
			after: func(f *planFixture) {
				f.config.set(func(snap *daemon.PlanningConfigSnapshot) {
					duplicate := snap.Config.Portals[0]
					snap.Config.Portals = []schemas.PortalPermissions{duplicate, duplicate}
				})
			},
			wantOK: false, wantReason: daemon.DependencyReasonLocalOnly,
		},
		"sandboxed portal allows prefetch": {edit: sandboxedPortal, wantOK: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newRCExecutorFixture(t, tc.edit)
			if tc.after != nil {
				tc.after(f.f)
			}
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan error, 1)
			go func() {
				_, runErr := f.exec.ExecuteStep(ctx, planRunIDValue, 1, f.grant)
				done <- runErr
			}()
			select {
			case <-f.parkSignal:
			case <-t.Context().Done():
				t.Fatal("execute-step did not park on needs_dependency")
			}
			if len(f.h.workspaces.prepared) != 1 {
				t.Fatalf("prepared attempts = %d, want 1 through PrepareExecution",
					len(f.h.workspaces.prepared))
			}
			if tc.wantOK {
				f.assertDependencyApproved(t)
			} else {
				f.assertDependencyRefused(t, tc.wantReason)
			}
			cancel()
			select {
			case <-f.scriptDone:
			case <-t.Context().Done():
				t.Fatal("worker script did not finish")
			}
			if err := <-done; err != nil {
				t.Logf("ExecuteStep returned %v after the dependency check", err)
			}
		})
	}
}

func TestDependencyApprovalControlFrame(t *testing.T) {
	raw := []byte(`{"v":1,"op":"dependency.approve","run_id":"` + planRunIDValue + `","toolchain":"go"}`)
	req, ok := daemon.DecodeControlRequest(raw)
	if !ok || req.Op != daemon.ControlOpDependencyApprove || req.RunID != leaf.RunID(planRunIDValue) ||
		req.Toolchain != string(l0.ToolchainGo) {
		t.Fatalf("decode dependency frame = %+v, %v", req, ok)
	}
	for _, bad := range []string{
		`{"v":1,"op":"dependency.approve","run_id":"` + planRunIDValue + `","toolchain":"rust"}`,
		`{"v":1,"op":"dependency.approve","run_id":"","toolchain":"go"}`,
		`{"v":1,"op":"dependency.approve","run_id":"` + planRunIDValue + `"}`,
	} {
		if _, ok := daemon.DecodeControlRequest([]byte(bad)); ok {
			t.Fatalf("decoded invalid dependency frame %s", bad)
		}
	}
}
