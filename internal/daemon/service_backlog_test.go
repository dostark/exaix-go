package daemon_test

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/daemon"
	"github.com/dostark/exaix-go/internal/leaf"
)

// backlogFiles serves request files whose trace IDs follow their names.
type backlogFiles struct{ names []string }

func (f backlogFiles) ReadRequestFile(_ context.Context, name string) ([]byte, error) {
	return []byte(backlogRequest(name)), nil
}

func (f backlogFiles) ListRequestFiles(context.Context) ([]string, error) { return f.names, nil }

func backlogNames(count int) []string {
	names := make([]string, 0, count)
	for i := range count {
		names = append(names, fmt.Sprintf("request-%08d.md", i+1))
	}
	return names
}

func backlogRequest(name string) string {
	index := strings.TrimSuffix(strings.TrimPrefix(name, "request-"), ".md")
	return "---\ntrace_id: 00000000-0000-4000-8000-0000" + index + "\nagent_role: coder\n---\n\nDo it.\n"
}

// heldContinuation records each admitted run and blocks until release is closed or the context ends.
type heldContinuation struct {
	release  chan struct{}
	admitted chan leaf.RunID
}

func (c *heldContinuation) ContinueAdmitted(ctx context.Context, admitted daemon.AdmittedIngress) error {
	c.admitted <- admitted.RunID
	select {
	case <-c.release:
	case <-ctx.Done():
	}
	return nil
}

// lifecycleJournal records daemon rows and closes ready when daemon.ready is acknowledged.
type lifecycleJournal struct {
	mu       sync.Mutex
	actions  []string
	ready    chan struct{}
	stopping chan struct{}
	once     sync.Once
	stopOnce sync.Once
}

func newLifecycleJournal() *lifecycleJournal {
	return &lifecycleJournal{ready: make(chan struct{}), stopping: make(chan struct{})}
}

func (j *lifecycleJournal) EnsureSchema(context.Context) error { return nil }

func (j *lifecycleJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, input := range inputs {
		j.actions = append(j.actions, input.ActionType)
		switch input.ActionType {
		case daemon.EventDaemonReady:
			j.once.Do(func() { close(j.ready) })
		case daemon.EventDaemonStopping:
			j.stopOnce.Do(func() { close(j.stopping) })
		}
	}
	return l1.JournalAck{Rows: len(inputs)}, nil
}

func (j *lifecycleJournal) snapshot() []string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]string(nil), j.actions...)
}

// blockingWatcher reports no change and returns when its context ends.
type blockingWatcher struct{}

func (blockingWatcher) Baseline(context.Context) error { return nil }

func (blockingWatcher) Run(ctx context.Context, _ func(daemon.WatchChange) error) error {
	<-ctx.Done()
	return nil
}

func newBacklogController(
	t *testing.T, files daemon.RequestFileStore,
	next func(context.Context, daemon.AdmittedIngress) error,
) *daemon.RunController {
	t.Helper()
	store := &memoryRunStore{files: map[string][]byte{}}
	var mu sync.Mutex
	nextID := 0
	controller, err := daemon.NewRunController(daemon.RunControllerConfig{
		Files: files, Journal: newRecordingJournal(),
		Runs: func(runID leaf.RunID) (*l1.RunDirectory, error) {
			return l1.NewRunDirectory(string(runID), store)
		},
		Continue: next, TenantID: "solo-local", PrincipalID: "user-1",
		AdapterID: "workspace-request-watcher", Model: "mock/model", Blueprint: "coder",
		WorkflowVer: "1.0.0", QueueSize: 1,
		NewID: func() (string, error) {
			mu.Lock()
			defer mu.Unlock()
			nextID++
			return fmt.Sprintf("row-%d", nextID), nil
		},
		Clock:  func() time.Time { return time.Date(2026, 12, 10, 10, 0, 0, 0, time.UTC) },
		Logger: slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return controller
}

type runResult struct {
	reason daemon.StopReason
	err    error
}

func runDaemon(ctx context.Context, startup daemon.Startup) <-chan runResult {
	done := make(chan runResult, 1)
	go func() {
		reason, err := daemon.Run(ctx, startup)
		done <- runResult{reason: reason, err: err}
	}()
	return done
}

func serviceIDs() func() (string, error) {
	var mu sync.Mutex
	next := 0
	return func() (string, error) {
		mu.Lock()
		defer mu.Unlock()
		next++
		return fmt.Sprintf("00000000-0000-4000-9000-%012d", next), nil
	}
}

// TestServiceReadyWithRequestBacklog starts with more request files than the queue holds.
// The daemon reaches ready while the first run is held, and every file is admitted once.
func TestServiceReadyWithRequestBacklog(t *testing.T) {
	const queueSize = 1
	names := backlogNames(queueSize + 2)
	next := &heldContinuation{release: make(chan struct{}), admitted: make(chan leaf.RunID, len(names)+1)}
	controller := newBacklogController(t, backlogFiles{names: names}, next.ContinueAdmitted)
	journal := newLifecycleJournal()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := runDaemon(ctx, daemon.Startup{
		InstanceID: "inst-1", Journal: journal, Watcher: blockingWatcher{}, RequestController: controller,
		Clock: func() time.Time { return time.Unix(0, 0).UTC() }, NewID: serviceIDs(),
	})
	select {
	case <-journal.ready:
	case result := <-done:
		t.Fatalf("daemon stopped before ready: reason=%q err=%v", result.reason, result.err)
	}
	close(next.release)
	seen := map[leaf.RunID]int{}
	for range names {
		seen[<-next.admitted]++
	}
	cancel()
	if result := <-done; result.err != nil {
		t.Fatalf("daemon stop: reason=%q err=%v", result.reason, result.err)
	}
	if len(seen) != len(names) {
		t.Fatalf("admitted runs = %v, want %d distinct", seen, len(names))
	}
	select {
	case extra := <-next.admitted:
		t.Fatalf("run %s was admitted twice", extra)
	default:
	}
}
