package daemon

import (
	"context"
	"errors"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const planRevisionRunID leaf.RunID = "11111111-2222-4333-8444-555555555555"

type planRevisionMapStore struct {
	files map[string][]byte
}

func (s *planRevisionMapStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	data, ok := s.files[name]
	if !ok {
		return nil, planMissingReadError{}
	}
	return append([]byte(nil), data...), nil
}

func (s *planRevisionMapStore) ListRunFiles(_ context.Context, _ string) ([]string, error) {
	return nil, planMissingReadError{}
}

func (s *planRevisionMapStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.files[name] = append([]byte(nil), data...)
	return nil
}

func (s *planRevisionMapStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *planRevisionMapStore) RemoveRunFile(context.Context, string) error { return nil }

type planMissingReadError struct{}

func (planMissingReadError) Error() string    { return "missing" }
func (planMissingReadError) ReadKind() string { return "missing" }

type planRevisionFixedReader struct {
	states []l1.PlanRevisionState
	err    error
}

func (r planRevisionFixedReader) PlanRevisions(
	context.Context, leaf.RunID,
) ([]l1.PlanRevisionState, error) {
	return r.states, r.err
}

func planRevisionDirectory(
	t *testing.T, slots map[int][]byte,
) (directory *l1.RunDirectory, digests map[int]leaf.Digest) {
	t.Helper()
	store := &planRevisionMapStore{files: map[string][]byte{}}
	directory, err := l1.NewRunDirectory(string(planRevisionRunID), store)
	if err != nil {
		t.Fatal(err)
	}
	digests = map[int]leaf.Digest{}
	for revision, raw := range slots {
		item, itemErr := l1.PlanSlotItemForRevision(revision)
		if itemErr != nil {
			t.Fatal(itemErr)
		}
		slot, slotErr := l1.NewRunSlot(l1.RunSlotPlan, item)
		if slotErr != nil {
			t.Fatal(slotErr)
		}
		if _, pubErr := directory.PublishRunContent(t.Context(), slot, raw); pubErr != nil {
			t.Fatal(pubErr)
		}
		digests[revision] = PlanReplyDigest(raw)
	}
	return directory, digests
}

func TestRunContentRefusalMapsMissingAndCorrupt(t *testing.T) {
	for _, category := range []string{l1.RunErrorMissing, l1.RunErrorCorrupt} {
		reason, ok := runContentRefusal(&l1.RunDirectoryError{Category: category})
		if !ok || reason != PlanReasonRunContentUnrecoverable {
			t.Errorf("runContentRefusal(%q) = %q, %t; want %q", category, reason, ok,
				PlanReasonRunContentUnrecoverable)
		}
	}
	for _, err := range []error{
		errors.New("other"), &l1.RunDirectoryError{Category: l1.RunErrorStore},
	} {
		if reason, ok := runContentRefusal(err); ok || reason != "" {
			t.Errorf("runContentRefusal(%v) = %q, %t; want false", err, reason, ok)
		}
	}
}

func TestResolveActivePlanChoosesHighestRevision(t *testing.T) {
	planOne := []byte(`{"description":"one","steps":[{"step":1,"title":"One","description":"First."}]}`)
	planTwo := []byte(`{"description":"two","steps":[{"step":1,"title":"One","description":"First."}]}`)
	directory, digests := planRevisionDirectory(t, map[int][]byte{1: planOne, 2: planTwo})
	reader := planRevisionFixedReader{states: []l1.PlanRevisionState{
		{RunID: planRevisionRunID, PlanDigest: digests[1], PlanRevision: 1},
		{RunID: planRevisionRunID, PlanDigest: digests[2], PlanRevision: 2},
	}}
	got, err := resolveActivePlan(t.Context(), reader, directory, planRevisionRunID)
	if err != nil || got.revision != 2 || got.digest != digests[2] || string(got.raw) != string(planTwo) {
		t.Fatalf("resolved = %+v, %v; want revision 2", got, err)
	}
}

func TestResolveActivePlanRefusesMissingCorruptAndConflictingRows(t *testing.T) {
	planOne := []byte(`{"description":"one","steps":[{"step":1,"title":"One","description":"First."}]}`)
	directory, digests := planRevisionDirectory(t, map[int][]byte{1: planOne})
	cases := map[string]struct {
		reader planRevisionFixedReader
		slots  map[int][]byte
		want   error
	}{
		"missing rows": {
			reader: planRevisionFixedReader{},
			want:   errPlanRevisionMissing,
		},
		"missing slot": {
			reader: planRevisionFixedReader{states: []l1.PlanRevisionState{
				{RunID: planRevisionRunID, PlanDigest: digests[1], PlanRevision: 1},
				{RunID: planRevisionRunID, PlanDigest: digests[1], PlanRevision: 2},
			}},
		},
		"conflicting digests": {
			reader: planRevisionFixedReader{states: []l1.PlanRevisionState{
				{RunID: planRevisionRunID, PlanDigest: digests[1], PlanRevision: 1},
				{RunID: planRevisionRunID, PlanDigest: leaf.Digest(strings64("b")), PlanRevision: 1},
			}},
			want: errPlanRevisionCorrupt,
		},
		"slot bytes differ from row": {
			reader: planRevisionFixedReader{states: []l1.PlanRevisionState{
				{RunID: planRevisionRunID, PlanDigest: leaf.Digest(strings64("c")), PlanRevision: 1},
			}},
			want: errPlanRevisionCorrupt,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := resolveActivePlan(t.Context(), tc.reader, directory, planRevisionRunID)
			if err == nil {
				t.Fatal("resolve succeeded")
			}
			if tc.want != nil && !errors.Is(err, tc.want) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && !planSlotError(err, l1.RunErrorMissing) {
				t.Fatalf("error = %v, want a missing slot", err)
			}
		})
	}
}

func strings64(fill string) string {
	out := make([]byte, 64)
	for index := range out {
		out[index] = fill[0]
	}
	return string(out)
}

func TestPlanCompleteResolvesActiveRevisionWithoutInitialSlot(t *testing.T) {
	plan := []byte(`{"description":"two","steps":[{"step":1,"title":"One","description":"First."},` +
		`{"step":2,"title":"Two","description":"Second."}]}`)
	directory, digests := planRevisionDirectory(t, map[int][]byte{2: plan})
	reader := planRevisionFixedReader{states: []l1.PlanRevisionState{
		{RunID: planRevisionRunID, PlanDigest: digests[2], PlanRevision: 2},
	}}
	scheduler := &StepScheduler{cfg: StepSchedulerConfig{
		ExecutionRuntime: ExecutionRuntime{
			Runs: func(leaf.RunID) (*l1.RunDirectory, error) { return directory, nil },
		},
		Revisions: reader,
	}}
	done, err := scheduler.planComplete(
		t.Context(), planRevisionRunID, digests[2], l1.StepProgress{Committed: 2},
	)
	if err != nil || !done {
		t.Fatalf("planComplete(2) = %t, %v; want true", done, err)
	}
	done, err = scheduler.planComplete(
		t.Context(), planRevisionRunID, digests[2], l1.StepProgress{Committed: 1},
	)
	if err != nil || done {
		t.Fatalf("planComplete(1) = %t, %v; want false", done, err)
	}
}

// TestFixPlanCompleteRefusesPlanOutsideApprovedGrantDigest verifies finalization follows the grant digest.
func TestFixPlanCompleteRefusesPlanOutsideApprovedGrantDigest(t *testing.T) {
	planOne := []byte(`{"description":"one","steps":[{"step":1,"title":"One","description":"First."}]}`)
	planTwo := []byte(`{"description":"two","steps":[{"step":1,"title":"One","description":"First."},` +
		`{"step":2,"title":"Two","description":"Second."}]}`)
	directory, digests := planRevisionDirectory(t, map[int][]byte{1: planOne, 2: planTwo})
	reader := planRevisionFixedReader{states: []l1.PlanRevisionState{
		{RunID: planRevisionRunID, PlanDigest: digests[1], PlanRevision: 1},
		{RunID: planRevisionRunID, PlanDigest: digests[2], PlanRevision: 2},
	}}
	scheduler := &StepScheduler{cfg: StepSchedulerConfig{
		ExecutionRuntime: ExecutionRuntime{
			Runs: func(leaf.RunID) (*l1.RunDirectory, error) { return directory, nil },
		},
		Revisions: reader,
	}}
	done, err := scheduler.planComplete(
		t.Context(), planRevisionRunID, digests[1], l1.StepProgress{Committed: 2},
	)
	if err == nil || done {
		t.Fatalf("planComplete with stale grant digest = %t, %v; want a refusal", done, err)
	}
	refusal, ok := errors.AsType[*executionBindingError](err)
	if !ok || refusal.reason != PlanReasonStaleDigest {
		t.Fatalf("planComplete error = %v, want a stale plan digest refusal", err)
	}
	done, err = scheduler.planComplete(
		t.Context(), planRevisionRunID, digests[2], l1.StepProgress{Committed: 2},
	)
	if err != nil || !done {
		t.Fatalf("planComplete with matching grant digest = %t, %v; want true", done, err)
	}
}

func TestReadPlanForFinalizationResolvesActiveRevision(t *testing.T) {
	plan := []byte(`{"description":"two","steps":[{"step":1,"title":"One","description":"First."}]}`)
	directory, digests := planRevisionDirectory(t, map[int][]byte{2: plan})
	reader := planRevisionFixedReader{states: []l1.PlanRevisionState{
		{RunID: planRevisionRunID, PlanDigest: digests[2], PlanRevision: 2},
	}}
	got, err := readPlanForFinalization(
		t.Context(), reader, directory, planRevisionRunID, digests[2],
	)
	if err != nil || got.Description != "two" {
		t.Fatalf("readPlanForFinalization = %+v, %v", got, err)
	}
	if _, err = readPlanForFinalization(
		t.Context(), reader, directory, planRevisionRunID, leaf.Digest(strings64("d")),
	); err == nil {
		t.Fatal("mismatched digest accepted")
	}
}
