package daemon

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l1"
)

// Both channels are ready here, so repeated runs take each branch of the select.
func TestWaitLifecycleIgnoresTheCancellationOfASignal(t *testing.T) {
	const runs = 200
	for range runs {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		watchErr := make(chan error, 1)
		watchErr <- &detectionAppendError{cause: context.Canceled}
		reason, err := waitLifecycle(ctx, nil, nil, watchErr)
		if reason != StopReasonSignal || err != nil {
			t.Fatalf("reason=%q err=%v, want signal", reason, err)
		}
	}
}

func TestWaitLifecycleKeepsAFailureThatNoSignalCaused(t *testing.T) {
	watchErr := make(chan error, 1)
	watchErr <- &detectionAppendError{cause: errors.New("write refused")}
	reason, err := waitLifecycle(t.Context(), nil, nil, watchErr)
	if reason != StopReasonJournalFailed || err == nil {
		t.Fatalf("reason=%q err=%v, want journal_failed", reason, err)
	}
}

type stubJournal struct {
	failReady bool
}

func (s *stubJournal) EnsureSchema(context.Context) error { return nil }

func (s *stubJournal) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	if s.failReady && len(inputs) > 0 && inputs[0].ActionType == EventDaemonReady {
		return l1.JournalAck{}, errors.New("ready append failed")
	}
	return l1.JournalAck{Rows: len(inputs)}, nil
}

type hungWatcher struct {
	release chan struct{}
}

func (w *hungWatcher) Baseline(context.Context) error { return nil }

func (w *hungWatcher) Run(_ context.Context, _ func(WatchChange) error) error {
	<-w.release
	return nil
}

func TestRunRejectsIncompleteStartup(t *testing.T) {
	if _, err := Run(t.Context(), Startup{}); !errors.Is(err, ErrInvalidStartup) {
		t.Fatalf("zero Startup: err=%v, want ErrInvalidStartup", err)
	}
	withJournalNoID := Startup{
		Journal: &stubJournal{},
		Clock:   func() time.Time { return time.Unix(0, 0).UTC() },
	}
	if _, err := Run(t.Context(), withJournalNoID); !errors.Is(err, ErrInvalidStartup) {
		t.Fatalf("nil NewID with Journal: err=%v, want ErrInvalidStartup", err)
	}
}

func TestAbortStartEnforcesDrainLimit(t *testing.T) {
	watcher := &hungWatcher{release: make(chan struct{})}
	t.Cleanup(func() { close(watcher.release) })

	done := make(chan error, 1)
	go func() {
		_, err := Run(t.Context(), Startup{
			InstanceID: "inst-1",
			Journal:    &stubJournal{failReady: true},
			Watcher:    watcher,
			Clock:      func() time.Time { return time.Unix(0, 0).UTC() },
			NewID:      func() (string, error) { return "row-1", nil },
			DrainLimit: 50 * time.Millisecond,
		})
		done <- err
	}()

	timeoutCtx, cancelTimeout := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancelTimeout()

	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected start failure error, got nil")
		}
	case <-timeoutCtx.Done():
		t.Fatal("abortStart hung past DrainLimit")
	}
}

func TestStopDrainCoversAttemptCleanup(t *testing.T) {
	const limit = 50 * time.Millisecond
	coordinator := &AttemptCoordinator{slots: make(chan struct{}, MaxConcurrentAttempts)}
	svc := &service{startup: Startup{DrainLimit: limit}, attempts: coordinator}
	if got := svc.drainLimit(); got != limit {
		t.Fatalf("idle drain = %v, want %v", got, limit)
	}
	coordinator.slots <- struct{}{}
	if got := svc.drainLimit(); got != limit+attempt.DefaultCleanupTimeout {
		t.Fatalf("drain with an attempt in flight = %v, want %v", got, limit+attempt.DefaultCleanupTimeout)
	}
	<-coordinator.slots
	if got := svc.drainLimit(); got != limit {
		t.Fatalf("drain after the attempt = %v, want %v", got, limit)
	}
}
