//go:build linux

package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const offlineRequest = "---\ntrace_id: run-1\nagent_role: coder\n---\n\nDo it.\n"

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

type blockingContinuation struct {
	entered chan struct{}
	release chan struct{}
	mu      sync.Mutex
	calls   int
}

func (b *blockingContinuation) ContinueAdmitted(ctx context.Context, _ daemon.AdmittedIngress) error {
	b.mu.Lock()
	b.calls++
	b.mu.Unlock()
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (b *blockingContinuation) count() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.calls
}

type offlineFiles struct{}

func (offlineFiles) ReadRequestFile(context.Context, string) ([]byte, error) {
	return []byte(offlineRequest), nil
}

func (offlineFiles) ListRequestFiles(context.Context) ([]string, error) { return nil, nil }

func TestOfflineRequestAdmittedOnceAlongsideExistingRun(t *testing.T) {
	journal := newOfflineJournal()
	journal.admitted["existing-ingress"] = true
	journal.events = []l1.FactoryJournalEntry{{
		Event: schemas.FactoryEvent{
			Type: schemas.FactoryEventRunStateChanged, RecordID: "existing-run",
			RunState: schemas.Set(leaf.RunStatePlanning),
		},
	}}
	store := &offlineRunStore{files: map[string][]byte{}}
	continuation := &blockingContinuation{entered: make(chan struct{}, 1), release: make(chan struct{})}
	nextID := 0
	newID := func() (string, error) { nextID++; return "row-" + string(rune('0'+nextID)), nil }
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: offlineFiles{}, Journal: journal, Continue: continuation,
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
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	controller.Start(ctx)
	if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-continuation.entered:
	case <-ctx.Done():
		t.Fatal("the first admission did not reach the held slot")
	}
	// The overlapping watcher notification waits behind the held slot.
	if err := controller.HandleDetected(ctx, "request-12345678.md"); err != nil {
		t.Fatal(err)
	}
	close(continuation.release)
	select {
	case <-journal.skipped:
	case <-ctx.Done():
		t.Fatal("the overlapping notification was not skipped")
	}
	if continuation.count() != 1 {
		t.Fatalf("continuations = %d, want 1", continuation.count())
	}
}
