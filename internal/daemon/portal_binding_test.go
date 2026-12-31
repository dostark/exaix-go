package daemon_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/dostark/exaix-go/internal/broker"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	portalInstanceOld = "aaaaaaaa-0000-4000-8000-0000000000a1"
	portalInstanceNow = "bbbbbbbb-0000-4000-8000-0000000000b2"
)

// executorPortals holds the binding of the run. The journal store test proves how rows produce it.
type executorPortals struct {
	mu       sync.Mutex
	binding  l1.RunPortalBinding
	missing  bool
	err      error
	intended map[leaf.EffectID]uint64
}

// ActivePortal reports the instance of the binding, so the scheduler sees a run of this daemon process.
func (*executorPortals) ActivePortal(string) (broker.PortalActivation, bool) {
	return broker.PortalActivation{InstanceID: portalInstanceNow}, true
}

func newExecutorPortals() *executorPortals {
	return &executorPortals{
		binding: l1.RunPortalBinding{
			Alias: planAlias, RepositoryID: "portal/" + planAlias, Generation: planGeneration,
			InstanceID: portalInstanceNow,
		},
		intended: map[leaf.EffectID]uint64{},
	}
}

func (p *executorPortals) RunPortalBinding(
	context.Context, leaf.RunID,
) (l1.RunPortalBinding, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.binding, !p.missing && p.err == nil, p.err
}

func (p *executorPortals) EffectPortalGeneration(
	_ context.Context, _ leaf.RunID, effectID leaf.EffectID,
) (inForce uint64, found bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if generation, ok := p.intended[effectID]; ok {
		if generation == 0 {
			return planGeneration, false, nil // the flag alone must refuse
		}
		return generation, true, nil
	}
	return p.binding.Generation, true, nil
}

func reboundRef(generation uint64) broker.PortalRef {
	return broker.PortalRef{Alias: planAlias, Generation: generation, RepositoryID: "portal/" + planAlias}
}

func TestDecodePortalReboundState(t *testing.T) {
	const previous, current = "aaaaaaaa-0000-4000-8000-000000000001", "bbbbbbbb-0000-4000-8000-000000000002"
	digest := strings.Repeat("a", leaf.DigestHexLength)
	encode := func(edits map[string]any) []byte {
		payload := map[string]any{
			"run_id": planRunIDValue, "portal": planAlias, "repository_id": "portal/" + planAlias,
			"previous_generation": 7, "previous_instance_id": previous,
			"portal_generation": 1, "instance_id": current, "target_digest": digest, "policy_revision": digest,
		}
		maps.Copy(payload, edits)
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	got, err := daemon.DecodePortalReboundState(encode(nil), schemas.DefaultLimits())
	want := daemon.PortalReboundState{
		RunID: planRunIDValue, Portal: planAlias, RepositoryID: "portal/" + planAlias,
		PreviousGeneration: 7, PreviousInstanceID: previous, PortalGeneration: 1, InstanceID: current,
		TargetDigest: leaf.Digest(digest), PolicyRevision: leaf.Digest(digest),
	}
	if err != nil || got != want {
		t.Fatalf("state = %+v, %v, want %+v", got, err, want)
	}
	for name, edits := range map[string]map[string]any{
		"unknown field": {"extra": 1}, "run": {"run_id": ""}, "portal": {"portal": "other"},
		"repository": {"repository_id": planAlias}, "previous generation": {"previous_generation": 0},
		"generation": {"portal_generation": 0}, "previous instance": {"previous_instance_id": "one"},
		"instance": {"instance_id": ""}, "same instance": {"instance_id": previous},
		"target": {"target_digest": "x"}, "policy": {"policy_revision": ""},
	} {
		if state, decodeErr := daemon.DecodePortalReboundState(
			encode(edits), schemas.DefaultLimits()); decodeErr == nil {
			t.Errorf("%s: state = %+v, want a refusal", name, state)
		}
	}
}

//nolint:gocognit // The test checks each Git use of one run together.
func TestStepExecutorUsesBindingGeneration(t *testing.T) {
	for name, generation := range map[string]uint64{"approval": planGeneration, "rebound": 3} {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t)
			f.portals.binding.Generation = generation
			candidate := candidateForAction(t, f.opts.format, "hello")
			configureScopeAttempt(t, f, emptyBase(f.opts.format), candidate, []string{"src/a.txt"}, nil)
			f.broker.commitFn = completedCommitBroker(
				t, testHexOID(f.opts.format, 'd'), mustTreeOID(t, candidate))
			before := maps.Clone(f.f.store.files)
			rows := len(f.f.journal.rowsOf(daemon.EventPlanApproved))

			outcome, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
			if err != nil {
				t.Fatalf("ExecuteStep: %v", err)
			}
			committed, err := f.exec.CommitAcceptedStep(t.Context(), planRunIDValue, 1, f.grant, outcome)
			if err != nil || committed.Parked || len(f.broker.commitReqs) != 1 {
				t.Fatalf("commit = %+v, %v, requests %d", committed, err, len(f.broker.commitReqs))
			}
			want := reboundRef(generation)
			got := map[string]broker.PortalRef{"commit request": f.broker.commitReqs[0].Portal}
			for source, refs := range map[string][]broker.PortalRef{
				"git port": f.res.refs, "base ref": f.git.refs, "export": f.broker.refs,
			} {
				if len(refs) != 1 {
					t.Fatalf("%s refs = %+v, want one", source, refs)
				}
				got[source] = refs[0]
			}
			for source, ref := range got {
				if ref != want {
					t.Errorf("%s ref = %+v, want %+v", source, ref, want)
				}
			}
			intent := f.broker.commitReqs[0].Intent
			if value := preconditionMapOf(t, intent)["portal_generation"]; value != strconv.FormatUint(generation, 10) {
				t.Errorf("intent generation = %s, want %d", value, generation)
			}
			for path, content := range before {
				if !reflect.DeepEqual(f.f.store.files[path], content) {
					t.Errorf("stored record %s changed", path)
				}
			}
			if len(f.f.journal.rowsOf(daemon.EventPlanApproved)) != rows {
				t.Error("the run wrote another approval row")
			}
		})
	}
}

//nolint:gocognit // The test checks each fault against each caller.
func TestStepExecutorRefusesInvalidPortalBinding(t *testing.T) {
	readErr := errors.New("journal down")
	faults := map[string]func(*executorPortals){
		"missing":          func(p *executorPortals) { p.missing = true },
		"other alias":      func(p *executorPortals) { p.binding.Alias = "other" },
		"other repository": func(p *executorPortals) { p.binding.RepositoryID = "portal/other" },
		"no generation":    func(p *executorPortals) { p.binding.Generation = 0 },
		"read failure":     func(p *executorPortals) { p.err = readErr },
	}
	calls := map[string]func(*testing.T, *executorFixture) error{
		"execute": func(t *testing.T, f *executorFixture) error {
			t.Helper()
			_, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant)
			return err
		},
		"intent": func(t *testing.T, f *executorFixture) error {
			t.Helper()
			outcome := outcomeForEffectTest(t, f, emptyBase(f.opts.format),
				candidateForAction(t, f.opts.format, "hello"), nil, 1, f.opts.resolved)
			_, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
			return err
		},
		"reconcile": func(t *testing.T, f *executorFixture) error {
			t.Helper()
			_, err := f.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
			return err
		},
	}
	for fault, edit := range faults {
		for call, run := range calls {
			t.Run(fault+" "+call, func(t *testing.T) {
				f := newExecutorFixture(t)
				if call == "reconcile" {
					f = newReconcileTestState(t, leaf.EffectStatusIntended, 1).fixture
				}
				edit(f.portals)
				err := run(t, f)
				parked := lastParkRunState(f.f) == leaf.RunStateParked
				if fault == "read failure" {
					if !errors.Is(err, readErr) || parked {
						t.Fatalf("error = %v, parked %t, want the read error and no park", err, parked)
					}
				} else if err != nil || !parked {
					t.Fatalf("error = %v, parked %t, want a park", err, parked)
				}
				if len(f.res.refs) != 0 || len(f.broker.refs) != 0 || len(f.broker.commitReqs) != 0 {
					t.Fatal("an invalid binding reached Git")
				}
			})
		}
	}
}

//nolint:gocognit // The test checks accepted and refused generations together.
func TestReconcileAcceptsGenerationOfIntent(t *testing.T) {
	// The binding is under 1 now. The intent was written under the approval generation.
	for _, status := range []leaf.EffectStatus{
		leaf.EffectStatusIntended, leaf.EffectStatusOutcomeUnknown, leaf.EffectStatusSucceeded,
	} {
		t.Run(string(status), func(t *testing.T) {
			state := newReconcileTestState(t, status, 1)
			f := state.fixture
			f.portals.intended[state.intent.effectID] = planGeneration
			f.portals.binding.Generation = 1
			var refs []broker.PortalRef
			f.broker.readRefFn = func(
				_ context.Context, ref broker.PortalRef, _ string,
			) (l0.GitOID, bool, error) {
				refs = append(refs, ref)
				return testHexOID(f.opts.format, '4'), true, nil
			}
			f.broker.treeOIDFn = func(
				_ context.Context, ref broker.PortalRef, _ l0.GitOID,
			) (l0.GitOID, error) {
				refs = append(refs, ref)
				return state.candidateTree, nil
			}
			outcome, err := f.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
			if err != nil || outcome.Parked || outcome.Status != leaf.EffectStatusSucceeded {
				t.Fatalf("outcome = %+v, %v, want success", outcome, err)
			}
			if len(f.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 1 {
				t.Fatal("the commit row is missing")
			}
			for _, ref := range append(refs, f.res.refs...) {
				if ref != reboundRef(1) {
					t.Errorf("read ref = %+v, want the current binding", ref)
				}
			}
			if len(refs) == 0 {
				t.Fatal("the reconciliation read no ref")
			}
		})
	}
	for name, inForce := range map[string]uint64{
		"the approval generation in an intent after a rebind": 1, "a generation that was never in force": 9,
		"no single intended row": 0,
	} {
		t.Run(name, func(t *testing.T) {
			state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
			state.fixture.portals.intended[state.intent.effectID] = inForce
			setReconcileRef(state.fixture, testHexOID(l0.GitObjectFormatSHA1, '4'), true,
				state.candidateTree, nil)
			outcome, err := state.fixture.exec.ReconcilePendingEffect(t.Context(), planRunIDValue)
			if err != nil || !outcome.Parked || outcome.Reason != "effect_reconciliation_required" {
				t.Fatalf("outcome = %+v, %v, want an effect reconciliation park", outcome, err)
			}
			if len(state.fixture.f.journal.rowsOf(daemon.EventGitCommitCreated)) != 0 {
				t.Fatal("a refused intent appended a commit row")
			}
		})
	}
}

func TestOrphanEffectSlotOfOldGenerationIsRemoved(t *testing.T) {
	state := newReconcileTestState(t, leaf.EffectStatusIntended, 1)
	f := state.fixture
	popLastFactoryEvent(t, f.f)
	f.prog.progress.EffectStatus = "" // the store reads the slot and finds no effect row
	f.portals.binding.Generation = 1
	if _, err := f.exec.ReconcilePendingEffect(t.Context(), planRunIDValue); err != nil {
		t.Fatalf("ReconcilePendingEffect: %v", err)
	}
	slot, err := l1.NewRunSlot(l1.RunSlotEffect, string(state.intent.effectID))
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.f.directory().ReadRunContent(t.Context(), slot); err == nil {
		t.Fatal("the slot of the old generation remains")
	}
	f.prog.progress = l1.StepProgress{PendingStep: 1, PendingRound: 1}
	outcome := outcomeForEffectTest(
		t, f, emptyBase(f.opts.format), state.candidate, nil, 1, f.opts.resolved)
	issued, err := f.exec.IssueEffectIntent(t.Context(), planRunIDValue, 1, f.grant, outcome)
	if err != nil || issued.Parked {
		t.Fatalf("intent = %+v, %v", issued, err)
	}
	intent := readEffectIntentSlot(t, f.f, string(state.intent.effectID))
	if value := preconditionMapOf(t, intent)["portal_generation"]; value != "1" {
		t.Fatalf("new intent generation = %s, want 1", value)
	}
}

//nolint:gocognit // The test checks each source of the base commit together.
func TestFirstRoundReusesRecordedBase(t *testing.T) {
	recorded := testHexOID(l0.GitObjectFormatSHA1, 'e')
	for name, tc := range map[string]struct {
		exported, revision string
		wantRef            string
		wantBase           l0.GitOID
	}{
		"no export":              {"", "", "main", executorBaseSHA1},
		"export before a move":   {string(recorded), string(recorded), string(recorded), recorded},
		"export of bound commit": {string(recorded), string(recorded), string(recorded), recorded},
		"other bound revision":   {string(recorded), executorBaseSHA1, string(recorded), ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newExecutorFixture(t, func(o *executorOptions) {
				o.progress.ExportedBase = tc.exported
				o.baseSHA = tc.revision
			})
			f.git.commits = map[string]l0.GitOID{string(recorded): recorded}
			if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
				t.Fatalf("ExecuteStep: %v", err)
			}
			if len(f.git.baseRefs) != 1 || f.git.baseRefs[0] != tc.wantRef {
				t.Errorf("resolved refs = %v, want %s", f.git.baseRefs, tc.wantRef)
			}
			var want []l0.GitOID
			if tc.wantBase != "" {
				want = []l0.GitOID{tc.wantBase}
			}
			if !reflect.DeepEqual(f.broker.bases, want) {
				t.Errorf("exported bases = %v, want %v", f.broker.bases, want)
			}
			if tc.wantBase == "" && lastParkRunState(f.f) != leaf.RunStateParked {
				t.Error("a differing bound revision did not park the run")
			}
		})
	}
	t.Run("recorded commit resolves to another commit", func(t *testing.T) {
		f := newExecutorFixture(t, func(o *executorOptions) { o.progress.ExportedBase = string(recorded) })
		if _, err := f.exec.ExecuteStep(t.Context(), planRunIDValue, 1, f.grant); err != nil {
			t.Fatalf("ExecuteStep: %v", err)
		}
		if len(f.broker.bases) != 0 || lastParkRunState(f.f) != leaf.RunStateParked {
			t.Fatalf("exported bases = %v, want a park", f.broker.bases)
		}
	})
}
