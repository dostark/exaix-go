package daemon_test

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

//go:embed testdata/request_analysis.json
var requestAnalysisFixtureJSON []byte

type fixtureAnalysisContext struct {
	AgentRole string `json:"agent_role"`
	Priority  string `json:"priority"`
}

type fixtureAnalysisReply struct {
	Kind    string `json:"kind"`
	Content string `json:"content"`
	Message string `json:"message"`
}

type fixtureAnalysisCallOptions struct {
	Temperature *float64 `json:"temperature"`
	MaxTokens   *int64   `json:"max_tokens"`
}

type fixtureAnalysisCall struct {
	Prompt  string                     `json:"prompt"`
	Options fixtureAnalysisCallOptions `json:"options"`
}

type fixtureAnalysisMode struct {
	ID                     string                 `json:"id"`
	Mode                   string                 `json:"mode"`
	ActionabilityThreshold int                    `json:"actionability_threshold"`
	Text                   string                 `json:"text"`
	TextRepeat             *fixtureAnalysisRepeat `json:"text_repeat"`
	Context                fixtureAnalysisContext `json:"context"`
	Responses              []fixtureAnalysisReply `json:"responses"`
	ExpectedJSON           string                 `json:"expected_json"`
	Calls                  []fixtureAnalysisCall  `json:"calls"`
	Divergence             string                 `json:"divergence"`
}

type fixtureAnalysisRepeat struct {
	Char   string `json:"char"`
	Count  int    `json:"count"`
	Suffix string `json:"suffix"`
}

type requestAnalysisFixture struct {
	FixedNow string                `json:"fixed_now"`
	Modes    []fixtureAnalysisMode `json:"modes"`
}

func loadRequestAnalysisFixture(t *testing.T) requestAnalysisFixture {
	t.Helper()
	var fixture requestAnalysisFixture
	if err := json.Unmarshal(requestAnalysisFixtureJSON, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.FixedNow == "" || len(fixture.Modes) == 0 {
		t.Fatal("incomplete request analysis fixture")
	}
	return fixture
}

func fixtureAnalysisNow(t *testing.T, fixture requestAnalysisFixture) time.Time {
	t.Helper()
	now, err := time.Parse(time.RFC3339Nano, fixture.FixedNow)
	if err != nil {
		t.Fatal(err)
	}
	return now
}

type scriptedAnalysisBroker struct {
	mu      sync.Mutex
	replies []fixtureAnalysisReply
	calls   []daemon.AdmittedCompletion
}

func (b *scriptedAnalysisBroker) Complete(
	_ context.Context, call daemon.AdmittedCompletion,
) (attempt.ProviderCompletion, error) {
	b.mu.Lock()
	b.calls = append(b.calls, call)
	index := len(b.calls) - 1
	b.mu.Unlock()
	if index >= len(b.replies) {
		return attempt.ProviderCompletion{}, errors.New("no scripted analysis reply")
	}
	reply := b.replies[index]
	if reply.Kind == "error" {
		return attempt.ProviderCompletion{}, errors.New(reply.Message)
	}
	return attempt.ProviderCompletion{
		Model: "scripted-analysis", Content: reply.Content, FinishReason: leaf.ProviderFinishStop,
	}, nil
}

func (b *scriptedAnalysisBroker) CompleteRound(
	context.Context, daemon.AdmittedRound,
) (l0.ProviderRoundResponse, error) {
	return l0.ProviderRoundResponse{}, errors.New("scripted analysis broker has no rounds")
}

func (b *scriptedAnalysisBroker) recordedCalls() []daemon.AdmittedCompletion {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]daemon.AdmittedCompletion(nil), b.calls...)
}

func modeFixtureText(t *testing.T, mode fixtureAnalysisMode) string {
	t.Helper()
	if mode.TextRepeat != nil {
		return strings.Repeat(mode.TextRepeat.Char, mode.TextRepeat.Count) + mode.TextRepeat.Suffix
	}
	if mode.Text == "" && mode.TextRepeat == nil {
		t.Fatal("fixture mode has neither text nor text_repeat")
	}
	return mode.Text
}

func analysisRequestRaw(text string, requestContext fixtureAnalysisContext) string {
	var raw strings.Builder
	raw.WriteString("---\ntrace_id: " + planningTraceID + "\n")
	if requestContext.AgentRole != "" {
		raw.WriteString("agent_role: " + requestContext.AgentRole + "\n")
	}
	if requestContext.Priority != "" {
		raw.WriteString("priority: " + requestContext.Priority + "\n")
	}
	raw.WriteString("---\n\n")
	raw.WriteString(text)
	return raw.String()
}

func analysisConfigSource(cfg schemas.RequestAnalysisConfig) daemon.PlanningConfigSource {
	return daemon.NewStaticPlanningConfig(l1.StartupConfig{
		Config: schemas.Config{
			RequestAnalysis: cfg,
			Skills: schemas.SkillsConfig{
				MaxPerRequest: 5, MatchThreshold: 0.3, KeywordMatchSaturation: 2,
				ContextBudgetChars: 32000, FallbackMinWordChars: 4, FallbackMaxKeywords: 32,
			},
		},
		Generation: "gen-1",
	})
}

func analysisRows(t *testing.T, journal *admissionJournal) []l1.JournalInput {
	t.Helper()
	journal.mu.Lock()
	defer journal.mu.Unlock()
	out := []l1.JournalInput{}
	for _, input := range journal.inputs {
		if input.ActionType == daemon.EventRequestAnalyzed {
			out = append(out, input)
		}
	}
	return out
}

func readAnalysisSlot(t *testing.T, store *memoryRunStore) ([]byte, error) {
	t.Helper()
	run, err := l1.NewRunDirectory(planningTraceID, store)
	if err != nil {
		t.Fatal(err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotRequest, "analysis")
	if err != nil {
		t.Fatal(err)
	}
	return run.ReadRunContent(t.Context(), slot)
}

func decodeAnalysisFixtureJSON(t *testing.T, raw string) schemas.RequestAnalysis {
	t.Helper()
	decoder, ok := schemas.Decoders()["request_analysis.RequestAnalysisSchema"]
	if !ok {
		t.Fatal("request analysis schema decoder is not registered")
	}
	value, err := decoder([]byte(raw), schemas.DefaultLimits())
	if err != nil {
		t.Fatalf("decode expected analysis: %v", err)
	}
	analysis, ok := value.(schemas.RequestAnalysis)
	if !ok {
		t.Fatalf("expected analysis decoder returned %T", value)
	}
	return analysis
}

//nolint:gocyclo // The call assertion checks each recorded scope and option field.
func assertAnalysisCall(
	t *testing.T, got daemon.AdmittedCompletion, want fixtureAnalysisCall, index int,
	admitted daemon.AdmittedIngress,
) {
	t.Helper()
	if got.Prompt != want.Prompt {
		at := 0
		for at < len(got.Prompt) && at < len(want.Prompt) && got.Prompt[at] == want.Prompt[at] {
			at++
		}
		t.Fatalf("call %d prompt mismatch at byte %d (got %d, want %d):\ngot ...%q\nwant...%q",
			index, at, len(got.Prompt), len(want.Prompt),
			got.Prompt[max(0, at-80):min(len(got.Prompt), at+160)],
			want.Prompt[max(0, at-80):min(len(want.Prompt), at+160)])
	}
	if got.MaxTokens == nil || want.Options.MaxTokens == nil || *got.MaxTokens != *want.Options.MaxTokens {
		t.Fatalf("call %d max tokens = %v, want %v", index, got.MaxTokens, want.Options.MaxTokens)
	}
	if got.Temperature == nil || want.Options.Temperature == nil || *got.Temperature != *want.Options.Temperature {
		t.Fatalf("call %d temperature = %v, want %v", index, got.Temperature, want.Options.Temperature)
	}
	if got.AttemptID != "analysis-"+string(admitted.RequestID) {
		t.Fatalf("call %d attempt id = %q", index, got.AttemptID)
	}
	if got.Task != daemon.AttemptTaskRequestAnalysis || got.Mode != attempt.WorkerModeSandboxed ||
		got.Classification != leaf.DataClassificationInternal {
		t.Fatalf("call %d scope = %+v", index, got)
	}
	if got.CallSite == nil || got.CallSite.StepID != "request_analysis" ||
		got.CallSite.ScenarioID != string(admitted.RequestID) {
		t.Fatalf("call %d call site = %+v", index, got.CallSite)
	}
	var wantIndex int64
	if index == 1 {
		wantIndex = 1
	}
	if got.CallSite.CallIndex != wantIndex {
		t.Fatalf("call %d call index = %d, want %d", index, got.CallSite.CallIndex, wantIndex)
	}
}

//nolint:gocyclo,gocognit // The recorded mode test asserts result, calls and journal row for every case.
func TestAnalyzerModesMatchReference(t *testing.T) {
	fixture := loadRequestAnalysisFixture(t)
	now := fixtureAnalysisNow(t, fixture)
	for _, mode := range fixture.Modes {
		t.Run(mode.ID, func(t *testing.T) {
			text := modeFixtureText(t, mode)
			provider := &scriptedAnalysisBroker{replies: append([]fixtureAnalysisReply(nil), mode.Responses...)}
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				cfg.Provider = provider
				cfg.ConfigSource = analysisConfigSource(schemas.RequestAnalysisConfig{
					Enabled: true, Mode: leaf.AnalysisMode(mode.Mode),
					ActionabilityThreshold: mode.ActionabilityThreshold, PersistAnalysis: true,
				})
				cfg.Clock = func() time.Time { return now }
			}, completedReply(validPlanReply))
			admitted := retryAdmittedFrom(t, analysisRequestRaw(text, mode.Context))
			if err := h.cont.ContinueAdmitted(t.Context(), admitted); err != nil {
				t.Fatal(err)
			}
			raw, err := readAnalysisSlot(t, h.store)
			if err != nil {
				t.Fatal(err)
			}
			if string(raw) != mode.ExpectedJSON {
				t.Fatalf("analysis slot = %s, want %s", raw, mode.ExpectedJSON)
			}
			calls := provider.recordedCalls()
			if len(calls) != len(mode.Calls) {
				t.Fatalf("provider calls = %d, want %d", len(calls), len(mode.Calls))
			}
			for index, want := range mode.Calls {
				assertAnalysisCall(t, calls[index], want, index, admitted)
			}
			rows := analysisRows(t, h.journal)
			if len(rows) != 1 {
				t.Fatalf("request.analyzed rows = %d, want 1", len(rows))
			}
			for _, action := range h.journal.actions() {
				if action == "request.analysis.skipped" {
					t.Fatalf("journal still emits request.analysis.skipped: %v", h.journal.actions())
				}
			}
			expected := decodeAnalysisFixtureJSON(t, mode.ExpectedJSON)
			var payload struct {
				Mode               string  `json:"mode"`
				Complexity         string  `json:"complexity"`
				TaskType           string  `json:"taskType"`
				ActionabilityScore int     `json:"actionabilityScore"`
				DurationMs         float64 `json:"durationMs"`
				RequestLength      int     `json:"requestLength"`
			}
			if err := json.Unmarshal(rows[0].Payload, &payload); err != nil {
				t.Fatal(err)
			}
			if payload.Mode != string(expected.Metadata.Mode) ||
				payload.Complexity != string(expected.Complexity) ||
				payload.TaskType != string(expected.TaskType) ||
				payload.ActionabilityScore != expected.ActionabilityScore ||
				payload.DurationMs != expected.Metadata.DurationMs ||
				payload.RequestLength != len(utf16.Encode([]rune(text))) {
				t.Fatalf("request.analyzed payload = %+v, want mode=%s complexity=%s taskType=%s "+
					"score=%d duration=%v length=%d",
					payload, expected.Metadata.Mode, expected.Complexity, expected.TaskType,
					expected.ActionabilityScore, expected.Metadata.DurationMs, len(utf16.Encode([]rune(text))))
			}
		})
	}
}

//nolint:gocognit // The persistence test covers both persist settings in one flow.
func TestAnalysisPersistsToRunSlot(t *testing.T) {
	fixture := loadRequestAnalysisFixture(t)
	now := fixtureAnalysisNow(t, fixture)
	for _, persist := range []bool{true, false} {
		t.Run(map[bool]string{true: "persist true", false: "persist false"}[persist], func(t *testing.T) {
			h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
				cfg.ConfigSource = analysisConfigSource(schemas.RequestAnalysisConfig{
					Enabled: true, Mode: leaf.AnalysisModeHeuristic,
					ActionabilityThreshold: leaf.DefaultActionabilityThreshold, PersistAnalysis: persist,
				})
				cfg.Clock = func() time.Time { return now }
			}, completedReply(validPlanReply))
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t,
				analysisRequestRaw("Implement caching in src/cache.ts.", fixtureAnalysisContext{}))); err != nil {
				t.Fatal(err)
			}
			if len(analysisRows(t, h.journal)) != 1 {
				t.Fatalf("request.analyzed rows = %d, want 1", len(analysisRows(t, h.journal)))
			}
			raw, err := readAnalysisSlot(t, h.store)
			if !persist {
				if err == nil {
					t.Fatalf("persist false wrote analysis slot: %s", raw)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			analysis := decodeAnalysisFixtureJSON(t, string(raw))
			want := l0.AnalysisLLMFallback("Implement caching in src/cache.ts.", now)
			if analysis.Metadata.AnalyzedAt != fixture.FixedNow ||
				analysis.Metadata.Mode != leaf.AnalysisModeHeuristic ||
				analysis.Metadata.AnalyzerVersion != want.Metadata.AnalyzerVersion {
				t.Fatalf("stored analysis metadata = %+v", analysis.Metadata)
			}
		})
	}
}

type failingAnalysisStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

func (s *failingAnalysisStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[name]
	if !ok {
		return nil, missingRunFileError{}
	}
	return append([]byte(nil), data...), nil
}

func (s *failingAnalysisStore) ListRunFiles(_ context.Context, dir string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := []string{}
	for name := range s.files {
		if strings.HasPrefix(name, dir) {
			names = append(names, name)
		}
	}
	return names, nil
}

func (s *failingAnalysisStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	if strings.HasSuffix(name, "/slots/request/analysis") {
		return errors.New("analysis store unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = append([]byte(nil), data...)
	return nil
}

func (s *failingAnalysisStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *failingAnalysisStore) RemoveRunFile(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[name]; !ok {
		return missingRunFileError{}
	}
	delete(s.files, name)
	return nil
}

func TestAnalysisPersistFailureDoesNotStopPlanning(t *testing.T) {
	fixture := loadRequestAnalysisFixture(t)
	now := fixtureAnalysisNow(t, fixture)
	var logs bytes.Buffer
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		store := &failingAnalysisStore{files: map[string][]byte{}}
		cfg.Runs = func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		}
		cfg.ConfigSource = analysisConfigSource(schemas.RequestAnalysisConfig{
			Enabled: true, Mode: leaf.AnalysisModeHeuristic,
			ActionabilityThreshold: leaf.DefaultActionabilityThreshold, PersistAnalysis: true,
		})
		cfg.Clock = func() time.Time { return now }
		cfg.Logger = slog.New(slog.NewTextHandler(&logs, nil))
	}, completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 1 {
		t.Fatalf("planning did not continue: attempts = %d", h.attempts.count())
	}
	select {
	case <-h.views.seen:
	default:
		t.Fatal("plan view was not written after the analysis persist failure")
	}
	if !strings.Contains(logs.String(), daemon.RecordRequestAnalysisPersistFailed) ||
		!strings.Contains(logs.String(), string(planningTraceID)) {
		t.Fatalf("persist failure logs = %s", logs.String())
	}
}

func TestAnalysisRunsOncePerRun(t *testing.T) {
	fixture := loadRequestAnalysisFixture(t)
	now := fixtureAnalysisNow(t, fixture)
	validReply := `{"goals":[{"description":"Implement caching","explicit":true,"priority":1}],` +
		`"requirements":[],"constraints":[],"acceptanceCriteria":[],"ambiguities":[],` +
		`"actionabilityScore":80,"complexity":"medium","taskType":"feature","tags":["cache"],"referencedFiles":[]}`
	provider := &scriptedAnalysisBroker{replies: []fixtureAnalysisReply{
		{Kind: "content", Content: validReply},
		{Kind: "error", Message: "reviewer failed"},
	}}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Provider = provider
		cfg.ConfigSource = analysisConfigSource(schemas.RequestAnalysisConfig{
			Enabled: true, Mode: leaf.AnalysisModeLLM,
			ActionabilityThreshold: leaf.DefaultActionabilityThreshold, PersistAnalysis: true,
		})
		cfg.Clock = func() time.Time { return now }
	}, completedReply("not a plan"), completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmitted(t)); err != nil {
		t.Fatal(err)
	}
	if h.attempts.count() != 2 {
		t.Fatalf("plan attempts = %d, want 2", h.attempts.count())
	}
	if len(analysisRows(t, h.journal)) != 1 {
		t.Fatalf("request.analyzed rows = %d, want 1", len(analysisRows(t, h.journal)))
	}
	if len(provider.recordedCalls()) != 2 {
		t.Fatalf("analysis provider calls = %d, want the analysis and reviewer calls only",
			len(provider.recordedCalls()))
	}
}

type analysisTagSkillLoader struct {
	mu      sync.Mutex
	match   l0.SkillMatchRequest
	matched []string
}

func (l *analysisTagSkillLoader) LoadSkills(
	_ context.Context, req daemon.SkillLoadRequest,
) (daemon.SkillLoadResult, error) {
	l.mu.Lock()
	l.match = req.Match
	l.mu.Unlock()
	catalog := []l0.SkillTriggerEntry{{
		Name: "implement-skill",
		Triggers: schemas.SkillTriggers{
			Tags: schemas.Set([]string{"implement"}), Keywords: schemas.Absent[[]string](),
		},
		Source: schemas.SkillTriggersSourceAuthored,
		Skill:  l0.SkillMatch{SkillID: "implement-skill", Name: "implement-skill", Content: "Implement it."},
	}}
	result := l0.MatchSkills(catalog, req.Match, req.Settings)
	var skills *l0.SkillsContext
	if len(result.Matched) > 0 {
		skills = &l0.SkillsContext{Matched: result.Matched, TotalAvailable: int64(len(result.Matched))}
		l.mu.Lock()
		l.matched = []string{result.Matched[0].SkillID}
		l.mu.Unlock()
	}
	return daemon.SkillLoadResult{Skills: skills, Match: &result}, nil
}

func TestAnalysisTagsReachSkillMatcher(t *testing.T) {
	fixture := loadRequestAnalysisFixture(t)
	now := fixtureAnalysisNow(t, fixture)
	loader := &analysisTagSkillLoader{}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Skills = loader
		cfg.ConfigSource = analysisConfigSource(schemas.RequestAnalysisConfig{
			Enabled: true, Mode: leaf.AnalysisModeHeuristic,
			ActionabilityThreshold: leaf.DefaultActionabilityThreshold, PersistAnalysis: true,
		})
		cfg.Clock = func() time.Time { return now }
	}, completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t,
		analysisRequestRaw("Implement the login feature.", fixtureAnalysisContext{}))); err != nil {
		t.Fatal(err)
	}
	loader.mu.Lock()
	match := loader.match
	matched := append([]string(nil), loader.matched...)
	loader.mu.Unlock()
	if match.TaskType != "feature" || !slices.Contains(match.Tags, "implement") {
		t.Fatalf("skill match input = %+v, want the analysis task type and tag", match)
	}
	if len(matched) != 1 || matched[0] != "implement-skill" {
		t.Fatalf("matched skills = %v, want implement-skill through the production matcher", matched)
	}
	rows := skillMatchRows(t, h.journal)
	if len(rows) != 1 || !strings.Contains(string(rows[0].Payload), `"implement-skill"`) {
		t.Fatalf("skills.match_completed rows = %d", len(rows))
	}
}
