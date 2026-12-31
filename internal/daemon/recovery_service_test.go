package daemon_test

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

type blockingRecovery struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
	done    atomic.Bool
	calls   atomic.Int32
}

func newBlockingRecovery() *blockingRecovery {
	return &blockingRecovery{entered: make(chan struct{}), release: make(chan struct{})}
}

func (b *blockingRecovery) RecoverPlanning(ctx context.Context, _ leaf.RunID) error {
	b.calls.Add(1)
	b.once.Do(func() { close(b.entered) })
	select {
	case <-b.release:
		b.done.Store(true)
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *blockingRecovery) RenderPlanView(context.Context, leaf.RunID) error { return nil }

type serviceTestJournal struct {
	*planJournal
	ready     chan struct{}
	readyOnce sync.Once
}

func newServiceTestJournal() *serviceTestJournal {
	return &serviceTestJournal{planJournal: &planJournal{}, ready: make(chan struct{})}
}

func (*serviceTestJournal) EnsureSchema(context.Context) error { return nil }

func (j *serviceTestJournal) AppendInputs(
	ctx context.Context, inputs []l1.JournalInput,
) (l1.JournalAck, error) {
	ack, err := j.planJournal.AppendInputs(ctx, inputs)
	if err == nil {
		for _, input := range inputs {
			if input.ActionType == daemon.EventDaemonReady {
				j.readyOnce.Do(func() { close(j.ready) })
			}
		}
	}
	return ack, err
}

type captureControl struct {
	handlerCh chan daemon.Handler
}

func (c *captureControl) Serve(ctx context.Context, handler daemon.Handler) error {
	select {
	case c.handlerCh <- handler:
	default:
	}
	<-ctx.Done()
	return nil
}

func (*captureControl) Close() error { return nil }

type observingWatcher struct {
	started chan struct{}
	once    sync.Once
}

func (w *observingWatcher) Baseline(context.Context) error {
	w.once.Do(func() { close(w.started) })
	return nil
}

func (w *observingWatcher) Run(ctx context.Context, _ func(daemon.WatchChange) error) error {
	<-ctx.Done()
	return nil
}

type quietWatcher struct{}

func (quietWatcher) Baseline(context.Context) error { return nil }

func (quietWatcher) Run(ctx context.Context, _ func(daemon.WatchChange) error) error {
	<-ctx.Done()
	return nil
}

type signalingRequestFiles struct {
	raw    string
	listed atomic.Bool
	read   atomic.Bool
}

func (f *signalingRequestFiles) ReadRequestFile(context.Context, string) ([]byte, error) {
	f.read.Store(true)
	return []byte(f.raw), nil
}

func (f *signalingRequestFiles) ListRequestFiles(context.Context) ([]string, error) {
	f.listed.Store(true)
	return []string{"request-22222222.md"}, nil
}

type gateListFiles struct {
	listed chan struct{}
	once   sync.Once
}

func (f *gateListFiles) ReadRequestFile(context.Context, string) ([]byte, error) {
	return nil, nil
}

func (f *gateListFiles) ListRequestFiles(context.Context) ([]string, error) {
	f.once.Do(func() { close(f.listed) })
	return nil, nil
}

func newServiceRecoveryScheduler(
	t *testing.T, f *planFixture, recovery *blockingRecovery,
) *daemon.StepScheduler {
	t.Helper()
	logger := slog.New(slog.NewJSONHandler(f.logs, nil))
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f, logger),
		Parks:            newTestParkWriter(t, f),
		State:            &recoveryScanner{f: f, runs: []leaf.RunID{f.run.RunID}},
		Progress:         &schedulerProgress{progress: map[leaf.RunID]l1.StepProgress{}},
		Revisions:        f.journal,
		Handoff:          newTestHandoff(t, f, &handoffScanner{}, logger),
		Executor:         &schedulerExecutor{},
		Runtime:          newFakeRuntime(),
		Portals:          newExecutorPortals(),
		ActivePortals:    newExecutorPortals(),
		Git:              &executorGitResolver{},
		Recovery:         recovery,
	})
	if err != nil {
		t.Fatalf("NewStepScheduler: %v", err)
	}
	return scheduler
}

func serviceTestNewID() func() (string, error) {
	var next atomic.Int64
	return func() (string, error) {
		return fmt.Sprintf("%08d-0000-4000-8000-%012d", next.Add(1), next.Load()), nil
	}
}

func serviceTestClock() time.Time {
	return time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
}

type serviceOutcome struct {
	reason daemon.StopReason
	err    error
}

//nolint:gocyclo // The test drives ordered startup recovery and control phases.
func TestFixStartupRecoveryBlocksPlanReviseUntilReady(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	recovery := newBlockingRecovery()
	scheduler := newServiceRecoveryScheduler(t, f, recovery)
	journal := newServiceTestJournal()
	control := &captureControl{handlerCh: make(chan daemon.Handler, 1)}
	watcher := &observingWatcher{started: make(chan struct{})}
	gateFiles := &gateListFiles{listed: make(chan struct{})}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: gateFiles, Journal: journal, Runs: fixtureRunDirectory(f),
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Model: "mock", Blueprint: "coder", WorkflowVer: "1.0.0",
		NewID: serviceTestNewID(), Clock: serviceTestClock,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewRunController: %v", err)
	}
	var planCalls atomic.Int32
	startup := daemon.Startup{
		InstanceID:         "instance-recovery-plan",
		Journal:            journal,
		Control:            control,
		Watcher:            watcher,
		RequestController:  controller,
		ExecutionScheduler: scheduler,
		PlanControl: func(_ context.Context, _ daemon.ControlRequest) daemon.ControlResponse {
			planCalls.Add(1)
			return daemon.ControlResponse{Version: daemon.ControlProtocolVersion, OK: true}
		},
		Clock:  serviceTestClock,
		NewID:  serviceTestNewID(),
		Logger: slog.New(slog.DiscardHandler),
		PID:    1,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan serviceOutcome, 1)
	go func() {
		reason, err := daemon.Run(ctx, startup)
		done <- serviceOutcome{reason: reason, err: err}
	}()
	select {
	case <-recovery.entered:
	case <-t.Context().Done():
		t.Fatal("startup recovery did not start")
	}
	var handler daemon.Handler
	select {
	case handler = <-control.handlerCh:
	case <-t.Context().Done():
		t.Fatal("control did not start")
	}
	request := daemon.ControlRequest{
		Version: daemon.ControlProtocolVersion, Op: daemon.ControlOpPlanRevise,
		RunID: f.run.RunID, PlanDigest: f.planDigest, RequestID: "revise-1",
		Feedback: "split step two", Peer: daemon.PeerIdentity{UID: planOwnerUID},
	}
	response := handler.HandleControl(t.Context(), request)
	if response.OK || response.Reason != daemon.ControlReasonNotReady {
		t.Fatalf("plan revise during recovery = %+v, want not_ready", response)
	}
	if planCalls.Load() != 0 {
		t.Fatalf("plan revision dispatched during recovery: calls=%d", planCalls.Load())
	}
	close(recovery.release)
	select {
	case <-gateFiles.listed:
	case <-t.Context().Done():
		t.Fatal("request controller did not start after recovery")
	}
	select {
	case <-journal.ready:
	default:
		t.Fatal("daemon did not become ready")
	}
	response = handler.HandleControl(t.Context(), request)
	if !response.OK || planCalls.Load() != 1 {
		t.Fatalf("plan revise after ready = %+v, calls=%d; want ok and one dispatch",
			response, planCalls.Load())
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome.err != nil || outcome.reason != daemon.StopReasonSignal {
			t.Fatalf("daemon.Run = reason=%q err=%v, want signal", outcome.reason, outcome.err)
		}
	case <-t.Context().Done():
		t.Fatal("daemon did not stop after cancel")
	}
}

func TestFixStartupRecoveryBlocksRequestAdmissionUntilComplete(t *testing.T) {
	f := newPlanFixture(t, func(s *planFixtureSpec) {
		s.states = []leaf.RunState{leaf.RunStatePlanning}
	})
	publishRecoveryAdmission(t, f, recoveryRequestSource(f.run.RunID))
	recovery := newBlockingRecovery()
	scheduler := newServiceRecoveryScheduler(t, f, recovery)
	journal := newServiceTestJournal()
	files := &signalingRequestFiles{raw: "---\ntrace_id: 22222222-2222-4222-8222-222222222222\n" +
		"agent_role: coder\n---\n\nDo it.\n"}
	continued := make(chan bool, 1)
	requestJournal := &planJournal{}
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: files, Journal: requestJournal, Runs: fixtureRunDirectory(f),
		Continue: func(context.Context, daemon.AdmittedIngress) error {
			continued <- recovery.done.Load()
			return nil
		},
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Model: "mock", Blueprint: "coder", WorkflowVer: "1.0.0",
		NewID: serviceTestNewID(), Clock: serviceTestClock,
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatalf("NewRunController: %v", err)
	}
	startup := daemon.Startup{
		InstanceID:         "instance-recovery-admission",
		Journal:            journal,
		Watcher:            quietWatcher{},
		RequestController:  controller,
		ExecutionScheduler: scheduler,
		Clock:              serviceTestClock,
		NewID:              serviceTestNewID(),
		Logger:             slog.New(slog.DiscardHandler),
		PID:                1,
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan serviceOutcome, 1)
	go func() {
		reason, err := daemon.Run(ctx, startup)
		done <- serviceOutcome{reason: reason, err: err}
	}()
	select {
	case <-recovery.entered:
	case <-t.Context().Done():
		t.Fatal("startup recovery did not start")
	}
	if files.listed.Load() || files.read.Load() {
		t.Fatal("request admission started before startup recovery completed")
	}
	if rows := requestJournal.rowsOf(daemon.EventFactoryIngressAdmitted); len(rows) != 0 {
		t.Fatalf("ingress rows during recovery = %d, want none", len(rows))
	}
	close(recovery.release)
	var recoveryDone bool
	select {
	case recoveryDone = <-continued:
	case <-t.Context().Done():
		t.Fatal("request admission did not continue after recovery")
	}
	if !recoveryDone {
		t.Fatal("request admission overlapped startup recovery")
	}
	if rows := requestJournal.rowsOf(daemon.EventFactoryIngressAdmitted); len(rows) != 1 {
		t.Fatalf("ingress rows after recovery = %d, want 1", len(rows))
	}
	cancel()
	select {
	case outcome := <-done:
		if outcome.err != nil || outcome.reason != daemon.StopReasonSignal {
			t.Fatalf("daemon.Run = reason=%q err=%v, want signal", outcome.reason, outcome.err)
		}
	case <-t.Context().Done():
		t.Fatal("daemon did not stop after cancel")
	}
}
