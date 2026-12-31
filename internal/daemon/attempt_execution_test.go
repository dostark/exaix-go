package daemon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

type executionTestJournal struct {
	mu     sync.Mutex
	rows   []l1.JournalInput
	failOn string
}

func (j *executionTestJournal) EnsureSchema(context.Context) error { return nil }

func (j *executionTestJournal) AppendInputs(
	_ context.Context, inputs []l1.JournalInput,
) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, input := range inputs {
		if input.ActionType == j.failOn {
			return l1.JournalAck{}, errors.New("journal down")
		}
	}
	j.rows = append(j.rows, inputs...)
	return l1.JournalAck{Rows: len(inputs), LastRowID: inputs[len(inputs)-1].ID}, nil
}

func (j *executionTestJournal) actions() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.rows))
	for _, row := range j.rows {
		out = append(out, row.ActionType)
	}
	return out
}

func (j *executionTestJournal) rowsFor(action string) []l1.JournalInput {
	j.mu.Lock()
	defer j.mu.Unlock()
	var out []l1.JournalInput
	for _, row := range j.rows {
		if row.ActionType == action {
			out = append(out, row)
		}
	}
	return out
}

func (j *executionTestJournal) payload(t *testing.T, action string) map[string]any {
	t.Helper()
	rows := j.rowsFor(action)
	if len(rows) == 0 {
		t.Fatalf("no %s row in %v", action, j.actions())
	}
	var body map[string]any
	if err := json.Unmarshal(rows[0].Payload, &body); err != nil {
		t.Fatal(err)
	}
	return body
}

type executionTestProvider struct {
	mu      sync.Mutex
	calls   []AdmittedRound
	onRound func(ctx context.Context, call AdmittedRound) (l0.ProviderRoundResponse, error)
}

func (p *executionTestProvider) Complete(
	context.Context, AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	return attempt.ProviderCompletion{}, errors.New("unexpected completion")
}

func (p *executionTestProvider) CompleteRound(
	ctx context.Context, call AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	p.mu.Lock()
	p.calls = append(p.calls, call)
	onRound := p.onRound
	p.mu.Unlock()
	if onRound != nil {
		return onRound(ctx, call)
	}
	return l0.ProviderRoundResponse{
		Model: "fixture", Content: "done", FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (p *executionTestProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.calls)
}

func (p *executionTestProvider) lastCall() AdmittedRound {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls[len(p.calls)-1]
}

func executionTestTask(maxIterations int) attempt.ExecutionTask {
	return attempt.ExecutionTask{
		SchemaVersion: 1,
		RunID:         "run-1",
		RequestID:     "request-1",
		Step:          1,
		Title:         "step",
		Prompt: attempt.ExecutionPrompt{
			Capabilities: []string{},
		},
		Actions:                   []attempt.ExecutionAction{},
		AllowedTools:              l0.CoreExecutionToolNames(),
		MaxIterations:             maxIterations,
		MaxToolCalls:              attempt.DefaultExecutionMaxToolCalls,
		MaxFileBytes:              attempt.DefaultExecutionMaxFileBytes,
		GrepMaxResults:            50,
		GrepExcludeDirs:           []string{".git", "node_modules"},
		ToolResultHistoryMaxChars: leaf.ReactToolResultHistoryMax,
		Temperature:               leaf.ReactDefaultTemperature,
		MaxTokens:                 leaf.ReactDefaultMaxTokens,
	}
}

func executionTestRoundCall() l0.ProviderRoundRequest {
	task := executionTestTask(10)
	maxTokens := int64(task.MaxTokens)
	temperature := task.Temperature
	return l0.ProviderRoundRequest{
		Prompt: "execution prompt", CallIndex: 1, MaxTokens: &maxTokens, Temperature: &temperature,
	}
}

func newExecutionTestHandler(
	t *testing.T, journal *executionTestJournal, provider ProviderBroker, maxIterations int,
) *attemptHandler {
	t.Helper()
	nextID := 0
	startup := AttemptCoordinatorConfig{
		Journal:  journal,
		Provider: provider,
		Clock:    func() time.Time { return time.Unix(1, 0).UTC() },
		NewID: func() (string, error) {
			nextID++
			return "row-" + string(rune('0'+nextID)), nil
		},
		Logger: slog.New(slog.DiscardHandler),
	}
	coordinator := &AttemptCoordinator{cfg: startup, logger: slog.New(slog.DiscardHandler)}
	spec := &ExecuteStepSpec{
		RunID: "run-1", Step: 1, Prompt: "execution prompt", Task: executionTestTask(maxIterations),
	}
	run := &attemptRun{
		req: AttemptRunRequest{
			Task: AttemptTaskExecuteStep, RunID: "run-1", Step: 1, ExecuteStep: spec,
		},
		attemptID: "attempt-1",
		traceID:   "trace-1",
	}
	return &attemptHandler{coordinator: coordinator, run: run}
}

func assertExecutionProviderReason(t *testing.T, err error, want leaf.ProviderReason) {
	t.Helper()
	refusal, ok := errors.AsType[*attempt.ProviderError](err)
	if !ok || refusal.Reason() != want {
		t.Fatalf("error = %v, want provider reason %s", err, want)
	}
}

//nolint:gocyclo,gocognit // The rejection table checks every refusal before journaling or provider dispatch.
func TestExecutionTurnRejectsBadIndexAndUnauthenticatedWorker(t *testing.T) {
	call := executionTestRoundCall()
	t.Run("wrong task", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		handler := newExecutionTestHandler(t, journal, provider, 10)
		handler.run.req.Task = AttemptTaskComplete
		_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if provider.count() != 0 || len(journal.rows) != 0 {
			t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
		}
	})
	t.Run("missing execute step", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		handler := newExecutionTestHandler(t, journal, provider, 10)
		handler.run.req.ExecuteStep = nil
		_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if provider.count() != 0 || len(journal.rows) != 0 {
			t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
		}
	})
	t.Run("missing provider", func(t *testing.T) {
		journal := &executionTestJournal{}
		handler := newExecutionTestHandler(t, journal, nil, 10)
		_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if len(journal.rows) != 0 {
			t.Fatalf("journal rows = %d, want 0", len(journal.rows))
		}
	})
	t.Run("canceled context", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		handler := newExecutionTestHandler(t, journal, provider, 10)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		_, err := handler.ExecutionTurn(ctx, call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderCancelled)
		if provider.count() != 0 || len(journal.rows) != 0 {
			t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
		}
	})
	for name, index := range map[string]int{"zero": 0, "negative": -1, "above max": 3} {
		t.Run("call index "+name, func(t *testing.T) {
			journal := &executionTestJournal{}
			provider := &executionTestProvider{}
			handler := newExecutionTestHandler(t, journal, provider, 2)
			bad := call
			bad.CallIndex = index
			_, err := handler.ExecutionTurn(t.Context(), bad, nil, nil)
			assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
			if provider.count() != 0 || len(journal.rows) != 0 {
				t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
			}
		})
	}
	t.Run("duplicate call index", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		handler := newExecutionTestHandler(t, journal, provider, 10)
		if _, err := handler.ExecutionTurn(t.Context(), call, nil, nil); err != nil {
			t.Fatal(err)
		}
		_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if provider.count() != 1 {
			t.Fatalf("provider calls = %d, want 1", provider.count())
		}
	})
	t.Run("reset call index", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		handler := newExecutionTestHandler(t, journal, provider, 10)
		second := call
		second.CallIndex = 2
		if _, err := handler.ExecutionTurn(t.Context(), call, nil, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := handler.ExecutionTurn(t.Context(), second, nil, nil); err != nil {
			t.Fatal(err)
		}
		_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
		assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
		if provider.count() != 2 {
			t.Fatalf("provider calls = %d, want 2", provider.count())
		}
	})
	t.Run("mismatched provider options", func(t *testing.T) {
		task := executionTestTask(10)
		matchingTokens := int64(task.MaxTokens)
		matchingTemperature := task.Temperature
		largeTokens := int64(maxExecutionMaxTokens)
		lowTokens := int64(minExecutionMaxTokens)
		highTemperature := maxExecutionTemperature
		lowTemperature := 0.0
		cases := map[string]l0.ProviderRoundRequest{
			"max tokens above task": {
				Prompt: call.Prompt, CallIndex: 1,
				MaxTokens: &largeTokens, Temperature: &matchingTemperature,
			},
			"max tokens below task": {
				Prompt: call.Prompt, CallIndex: 1,
				MaxTokens: &lowTokens, Temperature: &matchingTemperature,
			},
			"temperature above task": {
				Prompt: call.Prompt, CallIndex: 1,
				MaxTokens: &matchingTokens, Temperature: &highTemperature,
			},
			"temperature below task": {
				Prompt: call.Prompt, CallIndex: 1,
				MaxTokens: &matchingTokens, Temperature: &lowTemperature,
			},
			"missing max tokens": {
				Prompt: call.Prompt, CallIndex: 1, Temperature: &matchingTemperature,
			},
			"missing temperature": {
				Prompt: call.Prompt, CallIndex: 1, MaxTokens: &matchingTokens,
			},
			"missing both options": {Prompt: call.Prompt, CallIndex: 1},
		}
		for name, bad := range cases {
			t.Run(name, func(t *testing.T) {
				journal := &executionTestJournal{}
				provider := &executionTestProvider{}
				handler := newExecutionTestHandler(t, journal, provider, 10)
				parseErrors := []attempt.ParseErrorEntry{
					{Iteration: 1, Error: "invalid TOML action block"},
				}
				_, err := handler.ExecutionTurn(t.Context(), bad, parseErrors, nil)
				assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
				if provider.count() != 0 || len(journal.rows) != 0 {
					t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
				}
			})
		}
	})
	t.Run("malformed parse errors", func(t *testing.T) {
		many := make([]attempt.ParseErrorEntry, attempt.MaxReportedParseErrors+1)
		for index := range many {
			many[index] = attempt.ParseErrorEntry{Iteration: 1, Error: "parse error"}
		}
		cases := map[string][]attempt.ParseErrorEntry{
			"count":        many,
			"iteration0":   {{Iteration: 0, Error: "parse error"}},
			"iteration3":   {{Iteration: 3, Error: "parse error"}},
			"empty":        {{Iteration: 1, Error: ""}},
			"too long":     {{Iteration: 1, Error: strings.Repeat("x", attempt.MaxParseErrorBytes+1)}},
			"control":      {{Iteration: 1, Error: "bad\nline"}},
			"invalid utf8": {{Iteration: 1, Error: "bad\xff"}},
			"duplicate":    {{Iteration: 1, Error: "same"}, {Iteration: 1, Error: "same"}},
		}
		for name, parseErrors := range cases {
			t.Run(name, func(t *testing.T) {
				journal := &executionTestJournal{}
				provider := &executionTestProvider{}
				handler := newExecutionTestHandler(t, journal, provider, 2)
				_, err := handler.ExecutionTurn(t.Context(), call, parseErrors, nil)
				assertExecutionProviderReason(t, err, leaf.ProviderScopeDenied)
				if provider.count() != 0 || len(journal.rows) != 0 {
					t.Fatalf("provider calls = %d, journal rows = %d", provider.count(), len(journal.rows))
				}
			})
		}
	})
}

//nolint:gocyclo,gocognit // The test checks parse-error rows, envelopes and the admitted round in one flow.
func TestExecutionTurnJournalsParseErrors(t *testing.T) {
	journal := &executionTestJournal{}
	provider := &executionTestProvider{}
	handler := newExecutionTestHandler(t, journal, provider, 10)
	parseErrors := []attempt.ParseErrorEntry{
		{Iteration: 1, Error: "invalid TOML action block"},
		{Iteration: 2, Error: "ReAct action is not an object"},
	}
	provider.onRound = func(_ context.Context, _ AdmittedRound) (l0.ProviderRoundResponse, error) {
		actions := journal.actions()
		if len(actions) != len(parseErrors) {
			t.Fatalf("journal actions at provider dispatch = %v, want %d parse rows", actions, len(parseErrors))
		}
		for _, action := range actions {
			if action != leaf.ReactEventActionParseFailed {
				t.Fatalf("journal action at provider dispatch = %q", action)
			}
		}
		return l0.ProviderRoundResponse{
			Model: "fixture", Content: "done", FinishReason: leaf.ProviderFinishStop,
		}, nil
	}
	call := executionTestRoundCall()
	response, err := handler.ExecutionTurn(t.Context(), call, parseErrors, nil)
	if err != nil || response.Content != "done" {
		t.Fatalf("ExecutionTurn = %+v, %v", response, err)
	}
	rows := journal.rowsFor(leaf.ReactEventActionParseFailed)
	if len(rows) != len(parseErrors) {
		t.Fatalf("parse rows = %d, want %d", len(rows), len(parseErrors))
	}
	for index, row := range rows {
		var payload map[string]any
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		if payload["attempt_id"] != "attempt-1" || payload["iteration"] != float64(parseErrors[index].Iteration) ||
			payload["error"] != parseErrors[index].Error {
			t.Fatalf("parse row %d payload = %v", index, payload)
		}
		if row.TraceID != "trace-1" || row.Target == nil || *row.Target != "attempt-1" {
			t.Fatalf("parse row %d envelope = trace %q target %v", index, row.TraceID, row.Target)
		}
	}
	admitted := provider.lastCall()
	if admitted.AttemptID != "attempt-1" || admitted.TraceID != "trace-1" ||
		admitted.Mode != attempt.WorkerModeSandboxed || admitted.Task != AttemptTaskExecuteStep ||
		admitted.Classification != leaf.DataClassificationInternal || admitted.Request.Prompt != call.Prompt ||
		admitted.Restriction != leaf.RouteRestrictionPortalContent ||
		admitted.Request.CallIndex != call.CallIndex ||
		admitted.Request.MaxTokens == nil || *admitted.Request.MaxTokens != leaf.ReactDefaultMaxTokens ||
		admitted.Request.Temperature == nil ||
		*admitted.Request.Temperature != leaf.ReactDefaultTemperature {
		t.Fatalf("admitted round = %+v", admitted)
	}
}

type executionTestRuntime struct{}

func (executionTestRuntime) Attest(context.Context) (attempt.ProfileAttestation, error) {
	return attempt.ProfileAttestation{}, nil
}

func (executionTestRuntime) Qualify(context.Context, string) (attempt.QualificationReport, error) {
	return attempt.QualificationReport{}, nil
}

func (executionTestRuntime) RunWorker(context.Context, attempt.WorkerRunSpec) (attempt.AttemptOutcome, error) {
	return attempt.AttemptOutcome{}, nil
}

func (executionTestRuntime) VerifyRemoved(context.Context, string) (bool, error) { return true, nil }

func (executionTestRuntime) HandOverStaging(context.Context, string) error { return nil }

func (executionTestRuntime) InspectStagingOwnership(
	context.Context, string,
) (attempt.StagingOwnershipReport, error) {
	return attempt.StagingOwnershipReport{}, nil
}

func (executionTestRuntime) ReclaimStaging(context.Context, string) error { return nil }

func (executionTestRuntime) HandOverWork(context.Context, string) error { return nil }

func (executionTestRuntime) InspectWorkOwnership(
	context.Context, string,
) (attempt.StagingOwnershipReport, error) {
	return attempt.StagingOwnershipReport{}, nil
}

func (executionTestRuntime) ReclaimWork(context.Context, string) error { return nil }

func (executionTestRuntime) ReclaimAttempt(context.Context, string) error { return nil }

type executionTestWorkspace struct {
	report   attempt.StagingReport
	released []bool
}

func (w *executionTestWorkspace) Mounts() []attempt.MountSpec { return nil }
func (w *executionTestWorkspace) EnvFile() string             { return "/attempt/token.env" }
func (w *executionTestWorkspace) IPCDir() string              { return "/attempt/ipc" }
func (w *executionTestWorkspace) StagingDir() string          { return "/attempt/staging" }
func (w *executionTestWorkspace) WorkDir() string             { return "/attempt/work" }
func (w *executionTestWorkspace) DepsDir() string             { return "/attempt/deps" }
func (w *executionTestWorkspace) SeccompProfile() string      { return "/attempt/seccomp.json" }
func (w *executionTestWorkspace) AgentSHA256() leaf.Digest    { return "" }
func (w *executionTestWorkspace) RemoveToken() error          { return nil }
func (w *executionTestWorkspace) BaseTreeSink() broker.BaseTreeSink {
	return executionTestSink{}
}

func (w *executionTestWorkspace) WalkWorkTree(
	context.Context, l0.GitObjectFormat,
) (l0.TreeManifest, error) {
	return l0.TreeManifest{}, nil
}

func (w *executionTestWorkspace) OpenTreeFile(
	context.Context, attempt.RemovalProof, l0.TreeEntry,
) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}

func (w *executionTestWorkspace) OpenStepResult(
	context.Context, attempt.RemovalProof, string,
) (attempt.StepResult, error) {
	return attempt.StepResult{}, nil
}

type executionTestSink struct{}

func (executionTestSink) WriteEntry(
	context.Context, l0.TreeEntry, func(func([]byte) error) error,
) error {
	return nil
}

func (w *executionTestWorkspace) Inspect(
	_ context.Context, proof attempt.RemovalProof, _ attempt.StagingPolicy,
) (attempt.StagingReport, error) {
	if !proof.Valid() {
		return attempt.StagingReport{}, attempt.ErrRemovalUnverified
	}
	return w.report, nil
}

func (w *executionTestWorkspace) Release(keep bool) (string, error) {
	w.released = append(w.released, keep)
	if keep {
		return "/kept/attempt", nil
	}
	return "", nil
}

func executionDigest(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func newExecutionJudgeCoordinator(journal *executionTestJournal) *AttemptCoordinator {
	nextID := 0
	return &AttemptCoordinator{
		cfg: AttemptCoordinatorConfig{
			Journal: journal,
			Clock:   func() time.Time { return time.Unix(1, 0).UTC() },
			NewID: func() (string, error) {
				nextID++
				return "row-" + string(rune('0'+nextID)), nil
			},
			Logger: slog.New(slog.DiscardHandler),
		},
		seams:  AttemptSeams{Runtime: executionTestRuntime{}},
		logger: slog.New(slog.DiscardHandler),
	}
}

func executionJudgeRun() *attemptRun {
	taskBytes := []byte(`{"task":true}`)
	promptBytes := []byte("execution prompt")
	return &attemptRun{
		req: AttemptRunRequest{
			Task: AttemptTaskExecuteStep, RunID: "run-1", Step: 1,
			ExecuteStep: &ExecuteStepSpec{
				RunID: "run-1", Step: 1, Prompt: string(promptBytes), Task: executionTestTask(10),
			},
		},
		attemptID: "attempt-1",
		traceID:   "trace-1",
		assets: AttemptAssets{Files: map[string][]byte{
			attempt.ExecutionTaskPath: taskBytes, attempt.ExecutionPromptPath: promptBytes,
		}},
	}
}

func executionJudgeReport(t *testing.T, run *attemptRun, resultDigest string) attempt.WorkerReport {
	t.Helper()
	assets := make([]attempt.AssetDigest, 0, len(run.assets.Files))
	for path, data := range run.assets.Files {
		assets = append(assets, attempt.AssetDigest{Path: path, SHA256: executionDigest(data)})
	}
	return attempt.WorkerReport{
		Assets: assets, AssetsReadOnly: true, StepResultSHA256: leaf.Digest(resultDigest),
		ParseErrors: []attempt.ParseErrorEntry{{Iteration: 1, Error: "invalid TOML action block"}},
	}
}

func TestJudgeExecuteStepReturnsUnresolvedRequestedDependencies(t *testing.T) {
	journal := &executionTestJournal{}
	coordinator := newExecutionJudgeCoordinator(journal)
	run := executionJudgeRun()
	resultDigest := executionDigest([]byte("result"))
	report := executionJudgeReport(t, run, resultDigest)
	workspace := &executionTestWorkspace{report: attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 6, Links: 1, SHA256: resultDigest,
		}},
	}}
	outcome := attempt.AttemptOutcome{Category: attempt.OutcomeFailed, ExitCode: 1, CleanedUp: true}
	response := coordinator.judge(t.Context(), run, workspace, outcome, nil, workerResult{
		report: &report, requestedDependencies: []string{"go"},
	})
	if response.Category != AttemptCategoryFailed ||
		response.Reason != l0.RunCommandReasonDependencyUnavailable ||
		!slices.Equal(response.RequestedDependencies, []string{"go"}) {
		t.Fatalf("dependency response = %+v, want failed dependency_unavailable with requested go",
			response)
	}
}

//nolint:gocyclo,gocognit // The test checks terminal rows, worker death and invalid report refusal in one place.
func TestTerminalMalformedTurnJournalsParseErrorBeforeAttemptFinished(t *testing.T) {
	t.Run("terminal parse errors precede attempt.finished", func(t *testing.T) {
		journal := &executionTestJournal{}
		coordinator := newExecutionJudgeCoordinator(journal)
		run := executionJudgeRun()
		resultDigest := executionDigest([]byte("result"))
		report := executionJudgeReport(t, run, resultDigest)
		workspace := &executionTestWorkspace{report: attempt.StagingReport{
			OK: true,
			Entries: []attempt.StagingEntry{{
				RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
				Size: 6, Links: 1, SHA256: resultDigest,
			}},
		}}
		outcome := attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}
		response := coordinator.judge(t.Context(), run, workspace, outcome, nil,
			workerResult{report: &report})
		if response.Category != AttemptCategoryCompleted {
			t.Fatalf("response = %+v, want completed", response)
		}
		actions := journal.actions()
		parseIndex := -1
		finishedIndex := -1
		for index, action := range actions {
			switch action {
			case leaf.ReactEventActionParseFailed:
				parseIndex = index
			case EventAttemptFinished:
				finishedIndex = index
			}
		}
		if parseIndex < 0 || finishedIndex < 0 || parseIndex > finishedIndex {
			t.Fatalf("actions = %v, want parse row before attempt.finished", actions)
		}
		payload := journal.payload(t, leaf.ReactEventActionParseFailed)
		if payload["attempt_id"] != "attempt-1" || payload["iteration"] != float64(1) ||
			payload["error"] != "invalid TOML action block" {
			t.Fatalf("parse payload = %v", payload)
		}
	})

	t.Run("worker death without report writes no parse row", func(t *testing.T) {
		journal := &executionTestJournal{}
		coordinator := newExecutionJudgeCoordinator(journal)
		run := executionJudgeRun()
		workspace := &executionTestWorkspace{report: attempt.StagingReport{OK: true}}
		outcome := attempt.AttemptOutcome{Category: attempt.OutcomeFailed, ExitCode: 1, CleanedUp: true}
		response := coordinator.judge(t.Context(), run, workspace, outcome, nil, workerResult{})
		if response.Category != AttemptCategoryFailed || response.Reason != AttemptReasonAttemptFailed {
			t.Fatalf("response = %+v, want failed attempt_failed", response)
		}
		for _, action := range journal.actions() {
			if action == leaf.ReactEventActionParseFailed {
				t.Fatalf("worker death fabricated a parse row: %v", journal.actions())
			}
		}
	})

	t.Run("invalid report refuses without rows", func(t *testing.T) {
		journal := &executionTestJournal{}
		provider := &executionTestProvider{}
		badCases := []attempt.WorkerReport{
			{RefusedCalls: []attempt.RefusedCall{{Tool: "write_file", Path: "../escape"}}},
			{ParseErrors: []attempt.ParseErrorEntry{{Iteration: 1, Error: "bad\nline"}}},
		}
		for _, bad := range badCases {
			handler := newExecutionTestHandler(t, journal, provider, 10)
			if err := handler.ReportResult(t.Context(), bad); !errors.Is(err, attempt.ErrInvalidWorkerReport) {
				t.Fatalf("ReportResult error = %v, want ErrInvalidWorkerReport", err)
			}
		}
		coordinator := newExecutionJudgeCoordinator(journal)
		run := executionJudgeRun()
		workspace := &executionTestWorkspace{report: attempt.StagingReport{OK: true}}
		outcome := attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}
		response := coordinator.judge(t.Context(), run, workspace, outcome, nil, workerResult{})
		if response.Category != AttemptCategoryFailed || response.Reason != AttemptReasonAttemptFailed {
			t.Fatalf("response = %+v, want failed attempt_failed", response)
		}
		for _, action := range journal.actions() {
			if action == leaf.ReactEventActionParseFailed {
				t.Fatalf("invalid report wrote a parse row: %v", journal.actions())
			}
		}
	})
}

type executionTestSender struct{}

func (executionTestSender) CredentialAvailable(context.Context, string) bool { return true }

func (executionTestSender) Send(
	context.Context, broker.EgressPermit, time.Duration,
) (ProviderHTTPResult, error) {
	return ProviderHTTPResult{}, errors.New("unexpected send")
}

func (executionTestSender) SendRound(context.Context, broker.EgressPermit) (ProviderRoundHTTPResult, error) {
	return ProviderRoundHTTPResult{}, errors.New("unexpected round send")
}

func authorizeTestRound(b *providerBroker, call AdmittedRound) (ordinalOnePlan, bool) {
	return b.authorizeRoundOrdinal(call, initialPermitOrdinal)
}

func executionTestProviderConfig(journal Journal, sender ProviderSender) ProviderConfig {
	nextID := 0
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	cfg := schemas.Config{
		System: schemas.SystemConfig{AllowNet: []string{"127.0.0.1:43210"}, HasAllowNet: true},
		AI: &schemas.AiConfig{
			Provider: string(leaf.ProviderOpenAIChat),
			Compatible: &schemas.CompatibleChatOverride{
				Profile:               schemas.Set(schemas.CompatibleProfileLocalTest),
				Endpoint:              schemas.Set("http://127.0.0.1:43210/v1/chat/completions"),
				AllowInsecureLoopback: schemas.Set(true),
			},
		},
		RateLimiting: schemas.RateLimitingConfig{
			MaxCallsPerMinute: 60, MaxTokensPerHour: 100000, MaxCostPerDay: 10, CostPer1kTokens: 0.002,
		},
		Security: schemas.SecurityConfig{
			Egress: schemas.SecurityEgressConfig{
				MaxPayloadBytes: schemas.DefaultEgressMaxPayloadBytes,
				Destinations: []schemas.EgressDestination{{
					ID:                "local-fixture",
					Origin:            "http://127.0.0.1:43210",
					Purposes:          []leaf.EgressPurpose{leaf.EgressPurposeGeneration},
					MaxClassification: leaf.DataClassificationInternal,
				}},
			},
		},
	}
	return ProviderConfig{
		Config:           cfg,
		ConfigGeneration: "cfg-gen-1",
		Sender:           sender,
		Journal:          journal,
		Clock: func() time.Time {
			now = now.Add(25 * time.Millisecond)
			return now
		},
		NewID: func() (string, error) {
			nextID++
			return "row-" + string(rune('0'+nextID)), nil
		},
		Logger: slog.New(slog.DiscardHandler),
	}
}

//nolint:gocyclo,gocognit // The test checks override, nil-override and planning request behavior in one flow.
func TestProviderRoundCarriesCoreOptions(t *testing.T) {
	journal := &executionTestJournal{}
	provider, err := NewProviderBroker(executionTestProviderConfig(journal, executionTestSender{}))
	if err != nil {
		t.Fatal(err)
	}
	brokerImpl, ok := provider.(*providerBroker)
	if !ok {
		t.Fatalf("provider type = %T", provider)
	}
	maxTokens := int64(leaf.ReactDefaultMaxTokens)
	temperature := leaf.ReactDefaultTemperature
	call := AdmittedRound{
		AttemptID: "attempt-1", TraceID: "trace-1", Mode: attempt.WorkerModeSandboxed,
		Task: AttemptTaskExecuteStep, Classification: leaf.DataClassificationInternal,
		Request: l0.ProviderRoundRequest{
			Prompt: "execution prompt", CallIndex: 1, MaxTokens: &maxTokens, Temperature: &temperature,
		},
	}
	plan, allowed := authorizeTestRound(brokerImpl, call)
	if !allowed {
		t.Fatalf("execute-step round refused: %+v", plan.denied)
	}
	var body map[string]json.RawMessage
	if unmarshalErr := json.Unmarshal(plan.permit.Body(), &body); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	if string(body["max_completion_tokens"]) != "8192" || string(body["temperature"]) != "0.1" {
		t.Fatalf("provider body options = max %s temperature %s", body["max_completion_tokens"], body["temperature"])
	}

	nilCall := call
	nilCall.Request.MaxTokens = nil
	nilCall.Request.Temperature = nil
	plan, allowed = authorizeTestRound(brokerImpl, nilCall)
	if !allowed {
		t.Fatalf("nil override round refused: %+v", plan.denied)
	}
	body = nil
	if unmarshalErr := json.Unmarshal(plan.permit.Body(), &body); unmarshalErr != nil {
		t.Fatal(unmarshalErr)
	}
	if _, present := body["max_completion_tokens"]; present {
		t.Fatal("nil override added max_completion_tokens")
	}
	if _, present := body["temperature"]; present {
		t.Fatal("nil override added temperature")
	}
	if !validAdmittedPrompt(AttemptTaskExecuteStep, "execution prompt") {
		t.Fatal("execute-step prompt was refused")
	}
	if validAdmittedPrompt(AttemptTaskExecuteStep, "") {
		t.Fatal("empty execute-step prompt was accepted")
	}
	built, err := buildAdmittedRequest(AttemptTaskExecuteStep, plan.route, "execution prompt")
	if err != nil {
		t.Fatal(err)
	}
	want, err := l0.BuildCompatiblePlanningRequest(plan.route, "execution prompt")
	if err != nil {
		t.Fatal(err)
	}
	if string(built.Body) != string(want.Body) || built.SHA256 != want.SHA256 {
		t.Fatalf("buildAdmittedRequest body = %s, want %s", built.Body, want.Body)
	}

	t.Run("override above route max tokens refuses", func(t *testing.T) {
		const routeMaxTokens = 4096
		routeJournal := &executionTestJournal{}
		cfg := executionTestProviderConfig(routeJournal, executionTestSender{})
		cfg.Config.AI.MaxTokens = schemas.Set(float64(routeMaxTokens))
		routeProvider, brokerErr := NewProviderBroker(cfg)
		if brokerErr != nil {
			t.Fatal(brokerErr)
		}
		impl, ok := routeProvider.(*providerBroker)
		if !ok {
			t.Fatalf("provider type = %T", routeProvider)
		}
		above := call
		aboveTokens := int64(routeMaxTokens + 1)
		above.Request.MaxTokens = &aboveTokens
		plan, allowed := authorizeTestRound(impl, above)
		if allowed || plan.reason != leaf.ProviderScopeDenied {
			t.Fatalf("override above route max allowed: %+v", plan)
		}
		atLimit := call
		limitTokens := int64(routeMaxTokens)
		atLimit.Request.MaxTokens = &limitTokens
		if _, allowed := authorizeTestRound(impl, atLimit); !allowed {
			t.Fatal("override equal to route max was refused")
		}
	})

	t.Run("override above route temperature refuses", func(t *testing.T) {
		routeJournal := &executionTestJournal{}
		cfg := executionTestProviderConfig(routeJournal, executionTestSender{})
		cfg.Config.AI.Temperature = schemas.Set(0.05)
		routeProvider, brokerErr := NewProviderBroker(cfg)
		if brokerErr != nil {
			t.Fatal(brokerErr)
		}
		impl, ok := routeProvider.(*providerBroker)
		if !ok {
			t.Fatalf("provider type = %T", routeProvider)
		}
		plan, allowed := authorizeTestRound(impl, call)
		if allowed || plan.reason != leaf.ProviderScopeDenied {
			t.Fatalf("override above route temperature allowed: %+v", plan)
		}
	})

	t.Run("invalid overrides refuse", func(t *testing.T) {
		nan := math.NaN()
		positiveInf := math.Inf(1)
		negativeInf := math.Inf(-1)
		negativeTemp := -0.1
		highTemp := maxExecutionTemperature + 0.1
		zeroTokens := int64(0)
		lowTokens := int64(minExecutionMaxTokens - 1)
		highTokens := int64(maxExecutionMaxTokens + 1)
		cases := map[string]l0.ProviderRoundRequest{
			"temperature nan": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: call.Request.MaxTokens, Temperature: &nan,
			},
			"temperature positive infinity": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: call.Request.MaxTokens, Temperature: &positiveInf,
			},
			"temperature negative infinity": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: call.Request.MaxTokens, Temperature: &negativeInf,
			},
			"temperature negative": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: call.Request.MaxTokens, Temperature: &negativeTemp,
			},
			"temperature above max": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: call.Request.MaxTokens, Temperature: &highTemp,
			},
			"max tokens zero": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: &zeroTokens, Temperature: call.Request.Temperature,
			},
			"max tokens below min": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: &lowTokens, Temperature: call.Request.Temperature,
			},
			"max tokens above max": {
				Prompt: call.Request.Prompt, CallIndex: 1,
				MaxTokens: &highTokens, Temperature: call.Request.Temperature,
			},
		}
		for name, request := range cases {
			t.Run(name, func(t *testing.T) {
				bad := call
				bad.Request = request
				plan, allowed := authorizeTestRound(brokerImpl, bad)
				if allowed || plan.reason != leaf.ProviderScopeDenied {
					t.Fatalf("invalid override allowed: %+v", plan)
				}
			})
		}
	})
}

// ackTestJournal gives the complete acknowledgment that the provider broker checks.
type ackTestJournal struct {
	*executionTestJournal
}

func (j ackTestJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	ack, err := j.executionTestJournal.AppendInputs(ctx, inputs)
	ack.LastSequence = int64(len(j.actions()))
	ack.FirstSequence = ack.LastSequence - int64(len(inputs)) + 1
	ack.HeadHash = strings.Repeat("a", 64)
	return ack, err
}

// countingRoundSender counts the rounds that pass admission and fails each of them.
type countingRoundSender struct {
	executionTestSender
	rounds *int
}

func (s countingRoundSender) SendRound(
	ctx context.Context, permit broker.EgressPermit,
) (ProviderRoundHTTPResult, error) {
	*s.rounds++
	return s.executionTestSender.SendRound(ctx, permit)
}

// newOneRoundHandler returns a handler over a real provider broker that admits one round in a minute.
func newOneRoundHandler(
	t *testing.T, journal *executionTestJournal, rounds *int, maxTokens, temperature float64,
) *attemptHandler {
	t.Helper()
	cfg := executionTestProviderConfig(ackTestJournal{journal}, countingRoundSender{rounds: rounds})
	cfg.Config.AI.MaxTokens, cfg.Config.AI.Temperature = schemas.Set(maxTokens), schemas.Set(temperature)
	cfg.Config.RateLimiting.Enabled, cfg.Config.RateLimiting.MaxCallsPerMinute = true, 1
	provider, err := NewProviderBroker(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return newExecutionTestHandler(t, journal, provider, 10)
}

// sendTaskTurn sends one turn with the options of the task, as the worker does.
func sendTaskTurn(t *testing.T, handler *attemptHandler, index int) error {
	t.Helper()
	task, call := handler.run.req.ExecuteStep.Task, executionTestRoundCall()
	maxTokens := int64(task.MaxTokens)
	call.CallIndex, call.MaxTokens, call.Temperature = index, &maxTokens, &task.Temperature
	_, err := handler.ExecutionTurn(t.Context(), call, nil, nil)
	return err
}

// TestProviderRoundRefusesOverRouteOptions sends each turn two times with a value over the route limit. Then a
// value at the limit must still use the only call that the rate limit permits.
func TestProviderRoundRefusesOverRouteOptions(t *testing.T) {
	const routeMaxTokens, routeTemperature = 4096, 0.5
	for name, over := range map[string]func(*attempt.ExecutionTask){
		"max tokens":  func(task *attempt.ExecutionTask) { task.MaxTokens = routeMaxTokens + 1 },
		"temperature": func(task *attempt.ExecutionTask) { task.Temperature = routeTemperature + 0.01 },
	} {
		t.Run(name, func(t *testing.T) {
			journal, rounds := &executionTestJournal{}, 0
			handler := newOneRoundHandler(t, journal, &rounds, routeMaxTokens, routeTemperature)
			task := &handler.run.req.ExecuteStep.Task
			task.MaxTokens, task.Temperature = routeMaxTokens, routeTemperature
			over(task)
			for _, want := range [][]string{{EventEgressDenied}, {EventEgressDenied, EventEgressDenied}} {
				assertExecutionProviderReason(t, sendTaskTurn(t, handler, len(want)), leaf.ProviderScopeDenied)
				if got := journal.actions(); rounds != 0 || !slices.Equal(got, want) {
					t.Fatalf("the refusal sent %d rounds and wrote %v, want %v", rounds, got, want)
				}
			}
			task.MaxTokens, task.Temperature = routeMaxTokens, routeTemperature
			if err := sendTaskTurn(t, handler, 3); err == nil || rounds != 1 {
				t.Fatalf("turn at the route limit = %v after %d rounds, want one round", err, rounds)
			}
		})
	}
}

type blockingExecutionRuntime struct {
	executionTestRuntime
	started chan struct{}
	release chan struct{}
}

func (r *blockingExecutionRuntime) Attest(context.Context) (attempt.ProfileAttestation, error) {
	return attempt.ProfileAttestation{
		Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
	}, nil
}

func (r *blockingExecutionRuntime) Qualify(_ context.Context, image string) (attempt.QualificationReport, error) {
	return attempt.QualificationReport{
		QualifyID: "q-exec", Qualified: true, ImageDigest: image,
		Profile: attempt.ProfileAttestation{
			Backend: attempt.BackendPodman, ProfileClass: attempt.ProfileClassLinuxRootless, Rootless: true,
		},
	}, nil
}

func (r *blockingExecutionRuntime) RunWorker(
	context.Context, attempt.WorkerRunSpec,
) (attempt.AttemptOutcome, error) {
	close(r.started)
	<-r.release
	return attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}, nil
}

type executionTestWorkspaces struct {
	last *executionTestWorkspace
}

func (w *executionTestWorkspaces) Prepare(
	context.Context, AttemptIdentity, AttemptAssets,
) (AttemptWorkspace, error) {
	ws := &executionTestWorkspace{report: attempt.StagingReport{OK: true}}
	w.last = ws
	return ws, nil
}

type executionTestChannels struct{}

func (executionTestChannels) Open(context.Context, AttemptWorkspace, AttemptIdentity) (AttemptChannel, error) {
	return executionTestChannel{}, nil
}

type executionTestChannel struct{}

func (executionTestChannel) Serve(ctx context.Context, _ WorkerHandler) error {
	<-ctx.Done()
	return nil
}

func (executionTestChannel) Close() error { return nil }

type executionTestAssets struct{}

func (executionTestAssets) Resolve(context.Context, string, attempt.AttemptLanguage) (AttemptAssets, error) {
	return AttemptAssets{}, nil
}

func newPreparedInternalCoordinator(
	t *testing.T, rt WorkerRuntime,
) (*AttemptCoordinator, *executionTestWorkspaces) {
	t.Helper()
	ws := &executionTestWorkspaces{}
	nextID := 0
	coord, err := NewAttemptCoordinator(AttemptCoordinatorConfig{
		Journal: &executionTestJournal{},
		Clock:   func() time.Time { return time.Unix(1, 0).UTC() },
		NewID: func() (string, error) {
			nextID++
			return "id-" + string(rune('a'+nextID)), nil
		},
		Logger: slog.New(slog.DiscardHandler),
		Attempts: &AttemptSeams{
			Runtime: rt, Assets: executionTestAssets{}, Workspaces: ws,
			Channels: executionTestChannels{},
			NewToken: func() (string, error) { return strings.Repeat("a", 64), nil },
		},
	})
	if err != nil {
		t.Fatalf("NewAttemptCoordinator: %v", err)
	}
	return coord, ws
}

func preparedInternalRequest() AttemptRunRequest {
	runID := leaf.RunID("11111111-2222-4333-8444-555555555555")
	task := executionTestTask(10)
	task.RunID = runID
	return AttemptRunRequest{
		Image: "registry.example/worker@sha256:" + strings.Repeat("3", 64),
		Task:  AttemptTaskExecuteStep, RunID: runID, Step: 1,
		ExecuteStep: &ExecuteStepSpec{RunID: runID, Step: 1, Prompt: "execute step", Task: task},
	}
}

func TestFixPreparedAttemptReleaseZeroesToken(t *testing.T) {
	rt := &blockingExecutionRuntime{started: make(chan struct{}), release: make(chan struct{})}
	coord, ws := newPreparedInternalCoordinator(t, rt)
	prepared, err := coord.PrepareExecution(t.Context(), preparedInternalRequest())
	if err != nil {
		t.Fatalf("PrepareExecution: %v", err)
	}
	if prepared.token == "" {
		t.Fatal("prepared token empty before Release")
	}
	if err := prepared.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	if prepared.token != "" {
		t.Fatalf("prepared token not zeroed after Release: %q", prepared.token)
	}
	if len(ws.last.released) != 1 || ws.last.released[0] {
		t.Fatalf("workspace releases = %v, want [false]", ws.last.released)
	}
}

func TestFixRunPreparedSetsCompletionActiveForDrainLimit(t *testing.T) {
	rt := &blockingExecutionRuntime{started: make(chan struct{}), release: make(chan struct{})}
	coord, _ := newPreparedInternalCoordinator(t, rt)
	const baseLimit = 3 * time.Second
	svc := &service{startup: Startup{DrainLimit: baseLimit}, attempts: coord}
	prepared, err := coord.PrepareExecution(t.Context(), preparedInternalRequest())
	if err != nil {
		t.Fatalf("PrepareExecution: %v", err)
	}
	done := make(chan AttemptRunResponse, 1)
	go func() { done <- coord.RunPrepared(t.Context(), prepared) }()
	<-rt.started
	wantActive := baseLimit + attempt.DefaultCleanupTimeout + ProviderTerminalAuditBudget
	if got := svc.drainLimit(); got != wantActive {
		close(rt.release)
		<-done
		t.Fatalf("drainLimit during RunPrepared = %v, want %v", got, wantActive)
	}
	close(rt.release)
	<-done
	if got := svc.drainLimit(); got != baseLimit {
		t.Fatalf("drainLimit after RunPrepared = %v, want %v", got, baseLimit)
	}
}

func TestRefusedPatchKeepsReportValid(t *testing.T) {
	refused := []attempt.RefusedCall{
		{Tool: "patch_file", Path: "src/a.txt"},
		{Tool: "move_file", Path: "src/b.txt"},
		{Tool: "copy_file", Path: "src/c.txt"},
	}
	journal := &executionTestJournal{}
	coordinator := newExecutionJudgeCoordinator(journal)
	run := executionJudgeRun()
	resultDigest := executionDigest([]byte("result"))
	report := executionJudgeReport(t, run, resultDigest)
	report.RefusedCalls = refused
	workspace := &executionTestWorkspace{report: attempt.StagingReport{
		OK: true,
		Entries: []attempt.StagingEntry{{
			RelPath: attempt.StepResultFilename, Kind: attempt.EntryKindRegular,
			Size: 6, Links: 1, SHA256: resultDigest,
		}},
	}}
	outcome := attempt.AttemptOutcome{Category: attempt.OutcomeOK, CleanedUp: true}
	response := coordinator.judge(t.Context(), run, workspace, outcome, nil, workerResult{report: &report})
	if response.Category != AttemptCategoryCompleted {
		t.Fatalf("response = %+v, want completed", response)
	}
	rows := 0
	for _, action := range journal.actions() {
		if action == EventHitlWriteRefused {
			rows++
		}
	}
	if rows != len(refused) {
		t.Fatalf("refused write rows = %d, want %d", rows, len(refused))
	}
	first := journal.payload(t, EventHitlWriteRefused)
	if first["tool"] != "patch_file" || first["path"] != "src/a.txt" {
		t.Fatalf("first refused row = %v", first)
	}
	for _, tool := range []string{"read_file", "search_text", "run_command"} {
		handler := newExecutionTestHandler(t, &executionTestJournal{}, &executionTestProvider{}, 10)
		err := handler.ReportResult(t.Context(), attempt.WorkerReport{
			RefusedCalls: []attempt.RefusedCall{{Tool: tool, Path: "src/a.txt"}},
		})
		if !errors.Is(err, attempt.ErrInvalidWorkerReport) {
			t.Errorf("refused %s error = %v, want ErrInvalidWorkerReport", tool, err)
		}
	}
}
