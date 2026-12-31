package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const portalInstanceThird = "cccccccc-0000-4000-8000-0000000000c3"

type portalActivationKey struct {
	instance, alias string
	generation      uint64
}

// portalWorld models the portal state of successive daemon processes and the repository behind it. Each
// process counts its generations from its own start value, as the broker does.
type portalWorld struct {
	t       *testing.T
	journal *planJournal

	mu       sync.Mutex
	instance string
	next     map[string]uint64
	active   map[string]uint64
	retired  map[portalActivationKey]bool
	bindings map[leaf.RunID]l1.RunPortalBinding
	bindErr  error
	target   leaf.Digest
	policy   leaf.Digest
	commits  map[string]bool
	heads    map[string]l0.GitOID
	readErr  error
	baseErr  error // fails only the read of the commit
	// onState runs around each state read with its number and whether the read is done.
	onState    func(read int, done bool)
	stateReads int
	onUse      func()   // runs before each Git call of the executor or the broker
	checks     []string // the Git calls of the binding check
	uses       []broker.PortalRef
}

func newPortalWorld(t *testing.T, journal *planJournal) *portalWorld {
	t.Helper()
	digest := leaf.Digest(strings.Repeat("a", leaf.DigestHexLength))
	w := &portalWorld{
		t: t, journal: journal, instance: portalInstanceNow,
		next: map[string]uint64{}, active: map[string]uint64{}, retired: map[portalActivationKey]bool{},
		bindings: map[leaf.RunID]l1.RunPortalBinding{}, target: digest, policy: digest,
		commits: map[string]bool{}, heads: map[string]l0.GitOID{},
	}
	w.bind(planRunIDValue, planAlias)
	return w
}

// bind gives the run the activation of the stopped daemon process.
func (w *portalWorld) bind(runID leaf.RunID, alias string) {
	w.bindings[runID] = l1.RunPortalBinding{
		Alias: alias, RepositoryID: leaf.ResourceID("portal/" + alias), Generation: planGeneration,
		InstanceID: portalInstanceOld, TargetDigest: w.target, PolicyRevision: w.policy,
	}
}

func (w *portalWorld) edit(edit func(*portalWorld)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	edit(w)
}

func (w *portalWorld) retireActive(alias string) {
	if generation, ok := w.active[alias]; ok {
		w.retired[portalActivationKey{w.instance, alias, generation}] = true
		delete(w.active, alias)
	}
}

func (w *portalWorld) activate(alias string) {
	w.edit(func(w *portalWorld) {
		w.retireActive(alias)
		w.next[alias]++
		w.active[alias] = w.next[alias]
	})
}

func (w *portalWorld) deactivate(alias string) {
	w.edit(func(w *portalWorld) { w.retireActive(alias) })
}

// reboot starts another daemon process. No activation survives, and nothing else is retired.
func (w *portalWorld) reboot(instance string) {
	w.edit(func(w *portalWorld) {
		w.instance = instance
		clear(w.active)
		clear(w.next)
	})
}

func (w *portalWorld) rebounds() []daemon.PortalReboundState {
	w.t.Helper()
	states := []daemon.PortalReboundState{}
	for _, row := range w.journal.rowsOf(daemon.EventExecutionPortalRebound) {
		state, err := daemon.DecodePortalReboundState(row.Payload, schemas.DefaultLimits())
		if err != nil {
			w.t.Errorf("rebound row: %v", err)
			continue
		}
		states = append(states, state)
	}
	return states
}

func (w *portalWorld) RunPortalBinding(
	_ context.Context, runID leaf.RunID,
) (l1.RunPortalBinding, bool, error) {
	rebounds := w.rebounds()
	w.mu.Lock()
	defer w.mu.Unlock()
	binding, found := w.bindings[runID]
	if !found || w.bindErr != nil {
		return l1.RunPortalBinding{}, false, w.bindErr
	}
	for _, state := range rebounds {
		if state.RunID == runID {
			binding.Generation, binding.InstanceID = state.PortalGeneration, state.InstanceID
			binding.TargetDigest, binding.PolicyRevision = state.TargetDigest, state.PolicyRevision
		}
	}
	key := portalActivationKey{binding.InstanceID, binding.Alias, binding.Generation}
	binding.Retired = binding.Retired || w.retired[key]
	return binding, true, nil
}

func (w *portalWorld) EffectPortalGeneration(
	context.Context, leaf.RunID, leaf.EffectID,
) (inForce uint64, found bool, err error) {
	return planGeneration, true, nil // every seeded intent is from the first process
}

func (w *portalWorld) ActivePortal(alias string) (broker.PortalActivation, bool) {
	w.mu.Lock()
	w.stateReads++
	read, hook := w.stateReads, w.onState
	w.mu.Unlock()
	if hook != nil {
		hook(read, false)
		defer hook(read, true)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	activation := broker.PortalActivation{InstanceID: w.instance, PolicyRevision: w.policy}
	generation, ok := w.active[alias]
	if !ok {
		return activation, false
	}
	activation.Alias, activation.Generation = alias, generation
	activation.RepositoryID, activation.TargetDigest = leaf.ResourceID("portal/"+alias), w.target
	return activation, true
}

// use refuses a generation that is not active and fails the test when the run has no committed right to it.
func (w *portalWorld) use(ref broker.PortalRef) error {
	if w.onUse != nil {
		w.onUse()
	}
	entitled := false
	for _, state := range w.rebounds() {
		w.mu.Lock()
		entitled = entitled || state.InstanceID == w.instance && state.PortalGeneration == ref.Generation
		w.mu.Unlock()
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, binding := range w.bindings {
		entitled = entitled || binding.InstanceID == w.instance && binding.Generation == ref.Generation
	}
	if !entitled {
		w.t.Errorf("Git used %+v without a rebound row", ref)
	}
	w.uses = append(w.uses, ref)
	if w.active[ref.Alias] != ref.Generation {
		return broker.ErrPortalGitNotActive
	}
	return nil
}

func (w *portalWorld) checkGit() daemon.PortalGitResolver { return &worldGit{world: w, check: true} }
func (w *portalWorld) workGit() daemon.PortalGitResolver  { return &worldGit{world: w} }

// worldGit is the Git port of the binding check, which may only read, or of the executor.
type worldGit struct {
	executorPortalGit

	world *portalWorld
	check bool
}

func (g *worldGit) Git(broker.PortalRef) (broker.PortalGit, error) { return g, nil }

func (g *worldGit) call(name string, ref broker.PortalRef) error {
	if !g.check {
		return g.world.use(ref)
	}
	g.world.mu.Lock()
	defer g.world.mu.Unlock()
	g.world.checks = append(g.world.checks, name)
	if g.world.active[ref.Alias] != ref.Generation {
		return broker.ErrPortalGitNotActive
	}
	return g.world.readErr
}

func (g *worldGit) ObjectFormat(_ context.Context, ref broker.PortalRef) (l0.GitObjectFormat, error) {
	return l0.GitObjectFormatSHA1, g.call("ObjectFormat", ref)
}

func (g *worldGit) ResolveBase(
	_ context.Context, ref broker.PortalRef, name string,
) (l0.GitObjectFormat, l0.GitOID, error) {
	if err := g.call("ResolveBase", ref); err != nil {
		return "", "", err
	}
	if name == "main" {
		return l0.GitObjectFormatSHA1, executorBaseSHA1, nil
	}
	g.world.mu.Lock()
	defer g.world.mu.Unlock()
	if g.world.baseErr != nil {
		return "", "", g.world.baseErr
	}
	if !g.world.commits[name] {
		return "", "", errors.New("git_operation_failed")
	}
	return l0.GitObjectFormatSHA1, l0.GitOID(name), nil
}

func (g *worldGit) ReadRef(
	_ context.Context, ref broker.PortalRef, name string,
) (l0.GitOID, bool, error) {
	if err := g.call("ReadRef", ref); err != nil {
		return "", false, err
	}
	g.world.mu.Lock()
	defer g.world.mu.Unlock()
	head, ok := g.world.heads[name]
	return head, ok, nil
}

// newRestartedFixture returns a run that a stopped daemon process left executing. The new process holds no
// activation. The broker and Git fakes refuse an inactive generation.
func newRestartedFixture(t *testing.T, edits ...func(*executorOptions)) *failureFixture {
	t.Helper()
	f := newFailureFixture(t, edits...)
	w := newPortalWorld(t, f.f.journal)
	f.world = w
	export, commit := f.broker.exportFn, f.broker.commitFn
	readRef, treeOID := f.broker.readRefFn, f.broker.treeOIDFn
	f.broker.exportFn = func(
		ctx context.Context, ref broker.PortalRef, base l0.GitOID, sink broker.BaseTreeSink,
	) (l0.BaseExport, error) {
		if err := w.use(ref); err != nil {
			return l0.BaseExport{}, err
		}
		return export(ctx, ref, base, sink)
	}
	f.broker.commitFn = func(ctx context.Context, req broker.CommitRequest) (broker.CommitResult, error) {
		if err := w.use(req.Portal); err != nil {
			return broker.CommitResult{}, err
		}
		return commit(ctx, req)
	}
	f.broker.readRefFn = func(
		ctx context.Context, ref broker.PortalRef, name string,
	) (l0.GitOID, bool, error) {
		if err := w.use(ref); err != nil {
			return "", false, err
		}
		return readRef(ctx, ref, name)
	}
	f.broker.treeOIDFn = func(
		ctx context.Context, ref broker.PortalRef, oid l0.GitOID,
	) (l0.GitOID, error) {
		if err := w.use(ref); err != nil {
			return "", err
		}
		return treeOID(ctx, ref, oid)
	}
	f.restart(t)
	return f
}

// activate activates the portal and tells the scheduler, as the control endpoint does.
func (f *failureFixture) activate() {
	f.world.activate(planAlias)
	f.scheduler.PortalActivated(planAlias)
}

func (f *failureFixture) activateAndSettle() {
	f.activate()
	synctest.Wait()
}

func (f *failureFixture) waitReasons(t *testing.T) []string {
	t.Helper()
	return waitReasonsOf(t, f.f, planRunIDValue)
}

func waitReasonsOf(t *testing.T, f *planFixture, runID leaf.RunID) []string {
	t.Helper()
	reasons := []string{}
	for _, row := range f.journal.rowsOf(daemon.EventExecutionPortalWaiting) {
		payload := decodeRowPayload(t, row)
		if payload["run_id"] == string(runID) {
			reason, _ := payload["reason"].(string)
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

// assertWaits requires one waiting row for each reason, no park and no work of the run.
func (f *failureFixture) assertWaits(t *testing.T, reasons ...string) {
	t.Helper()
	f.assertExecuting(t)
	if got := f.waitReasons(t); strings.Join(got, ",") != strings.Join(reasons, ",") {
		t.Fatalf("waiting reasons = %v, want %v", got, reasons)
	}
	if records := f.f.records(daemon.RecordExecutionPortalWaiting); len(records) != len(reasons) {
		t.Fatalf("waiting records = %v, want %d", records, len(reasons))
	}
	f.assertNoWork(t)
}

func (f *failureFixture) assertNoWork(t *testing.T) {
	t.Helper()
	runs, _ := f.h.runtime.counts()
	if runs != 0 || len(f.world.uses) != 0 || len(f.broker.refs) != 0 || len(f.broker.commitReqs) != 0 ||
		len(f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)) != 0 ||
		len(f.f.journal.rowsOf(daemon.EventExecutionStepStarted)) != 0 {
		t.Fatalf("the run worked without its portal: attempts %d, Git uses %+v", runs, f.world.uses)
	}
}

func (f *failureFixture) assertResumedOnce(t *testing.T, generation uint64) {
	t.Helper()
	want := daemon.PortalReboundState{
		RunID: planRunIDValue, Portal: planAlias, RepositoryID: "portal/" + planAlias,
		PreviousGeneration: planGeneration, PreviousInstanceID: portalInstanceOld,
		PortalGeneration: generation, InstanceID: f.world.instance,
		TargetDigest: f.world.target, PolicyRevision: f.world.policy,
	}
	if got := f.world.rebounds(); len(got) != 1 || got[0] != want {
		t.Fatalf("rebound rows = %+v, want one %+v", got, want)
	}
	rows := f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)
	if len(rows) != 1 || decodeRowPayload(t, rows[0])["reason"] != "executing_run" {
		t.Fatalf("resume rows = %+v, want one", rows)
	}
}

// setProgress changes the progress of one run in a scheduler fixture.
func (f *schedulerFixture) setProgress(runID leaf.RunID, progress l1.StepProgress) {
	f.progress.mu.Lock()
	defer f.progress.mu.Unlock()
	f.progress.progress[runID] = progress
}

// newWaitingSchedulerFixture replaces the scheduler of the fixture by one of a restarted daemon.
func newWaitingSchedulerFixture(t *testing.T) (*schedulerFixture, *portalWorld) {
	t.Helper()
	f := newSchedulerFixture(t, nil)
	w := newPortalWorld(t, f.f.journal)
	f.useWorld(t, w)
	return f, w
}

func (f *schedulerFixture) useWorld(t *testing.T, w *portalWorld) {
	t.Helper()
	scheduler, err := daemon.NewStepScheduler(daemon.StepSchedulerConfig{
		ExecutionRuntime: testExecutionRuntime(f.f, nil),
		Parks:            f.parks, State: f.state, Progress: f.progress,
		Revisions: f.f.journal,
		Handoff:   f.handoff, Executor: f.executor, Runtime: f.runtime,
		Portals: w, ActivePortals: w, Git: w.checkGit(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.scheduler = scheduler
}

func (f *schedulerFixture) start(t *testing.T) {
	t.Helper()
	f.scheduler.Start(t.Context())
	if err := f.scheduler.Reconcile(t.Context()); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	synctest.Wait()
}

func (f *schedulerFixture) stop(t *testing.T) {
	t.Helper()
	if err := f.scheduler.Wait(t.Context()); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

func (f *schedulerFixture) executedRuns() []leaf.RunID {
	calls, _ := f.executor.snapshot()
	runs := make([]leaf.RunID, 0, len(calls))
	for _, call := range calls {
		runs = append(runs, call.runID)
	}
	return runs
}

func (f *schedulerFixture) resumeReasons(t *testing.T) []string {
	t.Helper()
	rows := f.f.journal.rowsOf(daemon.EventExecutionSchedulerResume)
	reasons := make([]string, 0, len(rows))
	for _, row := range rows {
		var payload struct {
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(row.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		reasons = append(reasons, payload.Reason)
	}
	return reasons
}
