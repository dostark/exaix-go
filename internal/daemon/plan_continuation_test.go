package daemon_test

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

type fakeBlueprintSource struct {
	role    string
	content string
}

func (s fakeBlueprintSource) ScopeKey() string { return "fake" }

func (s fakeBlueprintSource) ReadBlueprint(_ context.Context, role string) ([]byte, error) {
	if role != s.role {
		return nil, context.Canceled
	}
	return []byte(s.content), nil
}

func (s fakeBlueprintSource) ListBlueprints(context.Context) ([]string, error) {
	return []string{s.role}, nil
}

type fakeSkills struct {
	mu      sync.Mutex
	request []string
	initial []string
}

func (s *fakeSkills) LoadSkills(_ context.Context, requested, defaults []string) (*l0.SkillsContext, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.request = append([]string(nil), requested...)
	s.initial = append([]string(nil), defaults...)
	//nolint:nilnil // no selected skills is a valid empty result.
	return nil, nil
}

type fakePlanAttempts struct {
	spec  daemon.PlanAttemptSpec
	reply []byte
}

func (f *fakePlanAttempts) RunPlanAttempt(
	_ context.Context, spec daemon.PlanAttemptSpec,
) (daemon.PlanAttemptResult, error) {
	f.spec = spec
	return daemon.PlanAttemptResult{
		Reply: f.reply, ReplySHA: daemon.PlanReplyDigest(f.reply),
		Category: daemon.AttemptCategoryCompleted,
	}, nil
}

type fakeTokens struct{}

func (fakeTokens) RunTokenSummary(context.Context, string) (*l0.PlanTokenSummary, error) {
	//nolint:nilnil // no usage rows is a valid empty result.
	return nil, nil
}

type viewSpy struct {
	mu       sync.Mutex
	filename string
	data     []byte
	seen     chan struct{}
	journal  *admissionJournal
	before   bool
}

func (v *viewSpy) WritePlanView(_ context.Context, filename string, data []byte) error {
	v.mu.Lock()
	v.filename, v.data = filename, append([]byte(nil), data...)
	v.before = v.journal.hasFactoryEvent()
	v.mu.Unlock()
	select {
	case <-v.seen:
	default:
		close(v.seen)
	}
	return nil
}

func (j *admissionJournal) hasFactoryEvent() bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	return len(j.events) > 0
}

func (j *admissionJournal) actions() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	out := make([]string, 0, len(j.inputs))
	for _, input := range j.inputs {
		out = append(out, input.ActionType)
	}
	return out
}

func newPlanningController(
	t *testing.T, journal *admissionJournal, views daemon.PlanViewWriter, attempts *fakePlanAttempts,
) *daemon.RunController {
	t.Helper()
	store := &memoryRunStore{files: map[string][]byte{}}
	nextID := 0
	newID := func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil }
	runs := func(runID leaf.RunID) (*l1.RunDirectory, error) {
		return l1.NewRunDirectory(string(runID), store)
	}
	continuation, err := daemon.NewPlanContinuation(daemon.PlanContinuationConfig{
		Journal: journal, Runs: runs,
		Blueprints: fakeBlueprintSource{role: "coder", content: "You are a planner."},
		Skills:     &fakeSkills{}, Attempts: attempts, Tokens: fakeTokens{}, Views: views,
		Image: "registry.example/planner@sha256:" +
			"1111111111111111111111111111111111111111111111111111111111111111",
		Model: "mock/model", RequestAnalysisEnabled: true, QualityGateEnabled: true,
		PlanningToolsEnabled: true, Clock: func() time.Time {
			return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		},
		NewID: newID, Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: requestFiles{raw: controllerRequest}, Journal: journal, Runs: runs, Continue: continuation,
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Model: "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
		NewID: newID, Clock: func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

func TestRunControllerHappyPathJournalsTransitionsBeforeView(t *testing.T) {
	journal := newRecordingAdmissionJournal()
	views := &viewSpy{seen: make(chan struct{}), journal: journal}
	attempts := &fakePlanAttempts{reply: []byte(
		`{"description":"Do it.","steps":[{"step":1,"title":"One","description":"First."}]}`,
	)}
	controller := newPlanningController(t, journal, views, attempts)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-views.seen:
	case <-ctx.Done():
		t.Fatal("the plan view was not written")
	}
	if !views.before {
		t.Fatal("the plan view was written before the state transition committed")
	}
	if views.filename != "request-12345678_plan.md" {
		t.Fatalf("view filename = %q", views.filename)
	}
	if string(views.data) == "" {
		t.Fatal("the plan view is empty")
	}
	if attempts.spec.Image != journalPlanImage {
		t.Fatalf("plan image = %q", attempts.spec.Image)
	}
	if attempts.spec.TraceID != planningTraceID || attempts.spec.Classification != leaf.DataClassificationInternal {
		t.Fatalf("plan spec = %+v", attempts.spec)
	}
	select {
	case <-journal.planned:
	case <-ctx.Done():
		t.Fatal("the continuation never recorded request.planned")
	}
	actions := journal.actions()
	for _, want := range []string{
		daemon.EventRequestAnalysisSkipped, daemon.EventRequestQualityGateSkipped,
		daemon.EventPlanningToolsSkipped, daemon.EventPlanValidationSuccess,
		daemon.EventPlanParsed, daemon.EventPlanCreated, daemon.EventRequestPlanned,
	} {
		if !containsAction(actions, want) {
			t.Fatalf("missing %s in %v", want, actions)
		}
	}
}

func TestPlanContinuationUsesAdmittedSnapshot(t *testing.T) {
	const skill = "admitted-docs"
	raw := "---\ntrace_id: " + planningTraceID + "\nagent_role: coder\nskills: [" + skill +
		"]\n---\n\nReview the docs.\n"
	skills := &fakeSkills{}
	h := newRetryHarnessWith(t, func(cfg *daemon.PlanContinuationConfig) {
		cfg.Skills = skills
	}, completedReply(validPlanReply))
	if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, raw)); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(skills.request, []string{skill}) {
		t.Fatalf("planning skills = %v, want [%s]", skills.request, skill)
	}
}

const journalPlanImage = "registry.example/planner@sha256:" +
	"1111111111111111111111111111111111111111111111111111111111111111"

func containsAction(actions []string, want string) bool {
	return slices.Contains(actions, want)
}

// newRecordingAdmissionJournal keeps the same fake transaction behavior as the controller tests.
func newRecordingAdmissionJournal() *admissionJournal {
	return &admissionJournal{
		admitted: map[string]bool{}, skipped: make(chan struct{}, 1),
		planned: make(chan struct{}, 1), failed: make(chan struct{}, 1),
	}
}

// TestPlanViewKeepsRequestSubject writes the request subject into the view frontmatter and ignores the subject
// the model wrote. A request without a subject gives frontmatter without one. The body heading keeps the plan's
// own name, as the frozen PlanWriter does.
func TestPlanViewKeepsRequestSubject(t *testing.T) {
	reply := `{"subject":"Model subject","description":"Do it.",` +
		`"steps":[{"step":1,"title":"One","description":"First."}]}`
	for name, test := range map[string]struct{ request, want string }{
		"request subject": {
			request: "---\ntrace_id: " + planningTraceID +
				"\nagent_role: coder\nsubject: Request subject\n---\n\nDo it.\n",
			want: "subject: Request subject\n",
		},
		"no request subject": {request: retryRequest},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRetryHarness(t, completedReply(reply))
			if err := h.cont.ContinueAdmitted(t.Context(), retryAdmittedFrom(t, test.request)); err != nil {
				t.Fatal(err)
			}
			<-h.views.seen
			h.views.mu.Lock()
			view := string(h.views.data)
			h.views.mu.Unlock()
			frontmatter, _, _ := strings.Cut(strings.TrimPrefix(view, "---\n"), "\n---\n")
			frontmatter += "\n"
			if strings.Contains(frontmatter, "Model subject") {
				t.Fatalf("the frontmatter took the model subject:\n%s", frontmatter)
			}
			if test.want != "" && !strings.Contains(frontmatter, test.want) {
				t.Fatalf("the frontmatter lacks %q:\n%s", test.want, frontmatter)
			}
			if test.want == "" && strings.Contains(frontmatter, "\nsubject:") {
				t.Fatalf("the frontmatter has a subject without a request subject:\n%s", frontmatter)
			}
		})
	}
}
