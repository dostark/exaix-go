//go:build linux

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const offlineRequest = "---\ntrace_id: 11111111-1111-4111-8111-111111111111\nagent_role: coder\n---\n\nDo it.\n"

type offlineJournal struct {
	mu       sync.Mutex
	inputs   []l1.JournalInput
	events   []l1.FactoryJournalEntry
	admitted map[string]bool
	skipped  chan struct{}
}

func newOfflineJournal() *offlineJournal {
	return &offlineJournal{admitted: map[string]bool{}, skipped: make(chan struct{}, 1)}
}

func (j *offlineJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.inputs = append(j.inputs, inputs...)
	for _, input := range inputs {
		if input.ActionType == daemon.EventRequestSkipped {
			select {
			case j.skipped <- struct{}{}:
			default:
			}
		}
	}
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *offlineJournal) IngressAdmissionByRun(
	_ context.Context, runID leaf.RunID,
) (l1.IngressAdmissionState, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, row := range slices.Backward(j.inputs) {
		if row.ActionType != daemon.EventFactoryIngressAdmitted || row.TraceID != string(runID) {
			continue
		}
		state, err := l1.DecodeIngressAdmissionState(row.Payload, schemas.DefaultLimits())
		if err != nil || state.RunID != runID {
			if err == nil {
				err = l1.ErrJournalRowMismatch
			}
			return l1.IngressAdmissionState{}, false, err
		}
		if row.Target != nil {
			state.RequestFile = *row.Target
		}
		return state, true, nil
	}
	return l1.IngressAdmissionState{}, false, nil
}

func (j *offlineJournal) WithWriteTx(
	_ context.Context, fn func(l1.JournalTx) error,
) (l1.JournalAck, error) {
	tx := &offlineTx{journal: j, admitted: map[string]bool{}}
	if err := fn(tx); err != nil {
		return l1.JournalAck{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.inputs = append(j.inputs, tx.inputs...)
	j.events = append(j.events, tx.entries...)
	for key := range tx.admitted {
		j.admitted[key] = true
	}
	return l1.JournalAck{Rows: len(tx.inputs)}, nil
}

type offlineTx struct {
	journal  *offlineJournal
	inputs   []l1.JournalInput
	entries  []l1.FactoryJournalEntry
	admitted map[string]bool
}

func (tx *offlineTx) RunEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	events := []schemas.FactoryEvent{}
	for _, entry := range tx.journal.events {
		if entry.Event.RecordID == string(runID) {
			events = append(events, entry.Event)
		}
	}
	return events, nil
}

func (tx *offlineTx) IngressAdmitted(ingressKey string) (bool, error) {
	tx.journal.mu.Lock()
	defer tx.journal.mu.Unlock()
	return tx.journal.admitted[ingressKey], nil
}

// RequestClarification reports no clarification state: these tests run without the quality gate.
func (*offlineTx) RequestClarification(leaf.RequestID, leaf.RunID) (l1.RequestClarificationState, error) {
	return l1.RequestClarificationState{}, nil
}

func (*offlineTx) PlanApprovalByRequestID(string) (l1.PlanApprovalState, bool, error) {
	return l1.PlanApprovalState{}, false, nil
}

func (*offlineTx) PlanApprovalByRun(leaf.RunID) (l1.PlanApprovalState, bool, error) {
	return l1.PlanApprovalState{}, false, nil
}

func (*offlineTx) PortalSubmissionByTrace(string) (l1.PortalSubmissionState, bool, error) {
	return l1.PortalSubmissionState{}, false, nil
}

func (*offlineTx) RunTreeReverifiedByRequestID(string) (l1.RunTreeReverifiedState, bool, error) {
	return l1.RunTreeReverifiedState{}, false, nil
}

func (*offlineTx) PlanDecisionByRequestID(string) (l1.PlanDecision, bool, error) {
	return l1.PlanDecision{}, false, nil
}

func (*offlineTx) PlanRevisions(leaf.RunID) ([]l1.PlanRevisionState, error) {
	return nil, nil
}

func (tx *offlineTx) AppendInputs(inputs []l1.JournalInput) error {
	tx.inputs = append(tx.inputs, inputs...)
	for _, input := range inputs {
		if input.ActionType != daemon.EventFactoryIngressAdmitted {
			continue
		}
		var payload struct {
			IngressKey string `json:"ingress_key"`
		}
		if json.Unmarshal(input.Payload, &payload) == nil {
			tx.admitted[payload.IngressKey] = true
		}
	}
	return nil
}

func (tx *offlineTx) AppendFactoryEvents(_ leaf.RunID, entries []l1.FactoryJournalEntry) error {
	tx.entries = append(tx.entries, entries...)
	return nil
}

type offlineRunStore struct {
	mu    sync.Mutex
	files map[string][]byte
}

type offlineMissingError struct{}

func (offlineMissingError) Error() string    { return "missing" }
func (offlineMissingError) ReadKind() string { return "missing" }

func (s *offlineRunStore) ReadRunFile(_ context.Context, name string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, ok := s.files[name]
	if !ok {
		return nil, offlineMissingError{}
	}
	return data, nil
}

func (s *offlineRunStore) ListRunFiles(_ context.Context, _ string) ([]string, error) {
	return nil, nil
}

func (s *offlineRunStore) WriteRunFile(_ context.Context, name string, data []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.files[name] = append([]byte(nil), data...)
	return nil
}

func (s *offlineRunStore) EnsureRunDir(context.Context, string) error { return nil }

func (s *offlineRunStore) RemoveRunFile(_ context.Context, name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.files[name]; !ok {
		return offlineMissingError{}
	}
	delete(s.files, name)
	return nil
}

type blockingContinuation struct {
	entered  chan struct{}
	release  chan struct{}
	finished chan leaf.RunID
	mu       sync.Mutex
	calls    int
}

func (b *blockingContinuation) ContinueAdmitted(ctx context.Context, admitted daemon.AdmittedIngress) error {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	if b.finished != nil {
		b.finished <- admitted.RunID
	}
	return nil
}

func (b *blockingContinuation) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

// offlineFiles lists names at startup. The first name holds offlineRequest, and name i has a UUID trace ending in i+1.
type offlineFiles struct{ names []string }

func (f offlineFiles) ReadRequestFile(_ context.Context, name string) ([]byte, error) {
	index := slices.Index(f.names, name)
	if index <= 0 {
		return []byte(offlineRequest), nil
	}
	trace := fmt.Sprintf("00000000-0000-4000-8000-%012d", index+1)
	return []byte("---\ntrace_id: " + trace + "\nagent_role: coder\n---\n\nDo it.\n"), nil
}

func (f offlineFiles) ListRequestFiles(context.Context) ([]string, error) { return f.names, nil }

// TestOfflineRequestAdmittedOnceAlongsideExistingRun starts with more request files than the queue holds.
// Reconcile does not report a full queue, each file is admitted once, and an overlapping live
// notification of an admitted file is skipped.
func TestOfflineRequestAdmittedOnceAlongsideExistingRun(t *testing.T) {
	t.Parallel()
	const queueSize = 1
	journal := newOfflineJournal()
	journal.admitted["existing-ingress"] = true
	journal.events = []l1.FactoryJournalEntry{{
		Event: schemas.FactoryEvent{
			Type: schemas.FactoryEventRunStateChanged, RecordID: "existing-run",
			RunState: schemas.Set(leaf.RunStatePlanning),
		},
	}}
	files := offlineFiles{names: []string{"request-12345678.md", "request-2.md", "request-3.md"}}
	store := &offlineRunStore{files: map[string][]byte{}}
	continuation := &blockingContinuation{
		entered: make(chan struct{}, 1), release: make(chan struct{}),
		finished: make(chan leaf.RunID, len(files.names)),
	}
	nextID := 0
	newID := func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil }
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: files, Journal: journal, Continue: continuation.ContinueAdmitted, QueueSize: queueSize,
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		TenantID: "solo-local", PrincipalID: "user-1", AdapterID: "workspace-request-watcher",
		Model: "mock/model", Blueprint: "coder", WorkflowVer: "1.0.0",
		NewID: newID, Clock: func() time.Time { return time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	controller.Start(ctx)
	if err := controller.Reconcile(ctx); err != nil {
		t.Fatalf("Reconcile with a backlog above the queue = %v", err)
	}
	<-continuation.entered
	close(continuation.release)
	seen := map[leaf.RunID]bool{}
	for range files.names {
		seen[<-continuation.finished] = true
	}
	if len(seen) != len(files.names) {
		t.Fatalf("admitted runs = %v, want %d distinct", seen, len(files.names))
	}
	if err := controller.HandleDetected(ctx, files.names[0]); err != nil {
		t.Fatal(err)
	}
	<-journal.skipped
	if continuation.count() != len(files.names) {
		t.Fatalf("continuations = %d, want %d", continuation.count(), len(files.names))
	}
	cancel()
	if err := controller.Wait(t.Context()); err != nil {
		t.Fatalf("Wait after cancel = %v", err)
	}
}
