package journalstore

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// twoHandles opens two handles on one journal, the second with a short busy timeout.
func twoHandles(t *testing.T, logger *slog.Logger) (first, second *Store) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "journal.db")
	opts := Options{
		JournalMode: leaf.SqliteJournalWAL, ForeignKeys: true, Create: true, BusyTimeoutMs: lockWaitMs, Logger: logger,
	}
	var err error
	if first, err = Open(path, opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = first.Close() })
	if err = first.EnsureSchema(t.Context()); err != nil {
		t.Fatal(err)
	}
	if second, err = Open(path, opts); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = second.Close() })
	return first, second
}

func writeOne(t *testing.T, tx l1.JournalTx) {
	t.Helper()
	if err := tx.AppendInputs([]l1.JournalInput{appendInput("row-1", "trace-1")}); err != nil {
		t.Error(err)
	}
}

func assertLockReleased(t *testing.T, second *Store) {
	t.Helper()
	if _, err := second.AppendInputs(t.Context(), []l1.JournalInput{appendInput("row-2", "trace-2")}); err != nil {
		t.Fatalf("the second handle could not append: %v", err)
	}
	if count := activityCount(t, second); count != 1 {
		t.Fatalf("%d rows, want only the second handle row", count)
	}
}

func TestWithWriteTxReleasesLockOnPanic(t *testing.T) {
	t.Run("panic", func(t *testing.T) {
		buffer := &bytes.Buffer{}
		first, second := twoHandles(t, slog.New(slog.NewJSONHandler(buffer, nil)))
		recovered := func() (value any) {
			defer func() { value = recover() }()
			_, _ = first.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
				writeOne(t, tx)
				panic("boom")
			})
			return nil
		}()
		if recovered != "boom" {
			t.Fatalf("recovered %v, want the callback panic", recovered)
		}
		if !strings.Contains(buffer.String(), `"msg":"journal.tx.rolled_back"`) {
			t.Fatalf("logs %s", buffer.String())
		}
		assertLockReleased(t, second)
	})
	t.Run("goexit", func(t *testing.T) {
		first, second := twoHandles(t, nil)
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = first.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
				writeOne(t, tx)
				runtime.Goexit()
				return nil
			})
		}()
		<-done
		assertLockReleased(t, second)
	})
}

func TestWithWriteTxRefusesCanceledContext(t *testing.T) {
	store := createdJournal(t)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	called := false
	_, err := store.WithWriteTx(ctx, func(l1.JournalTx) error {
		called = true
		return nil
	})
	if !errors.Is(err, context.Canceled) || called {
		t.Fatalf("returned %v, called %t", err, called)
	}
}

func TestWithWriteTxRefusesSwallowedError(t *testing.T) {
	t.Run("partial batch", func(t *testing.T) {
		store := createdJournal(t)
		bad := decisionEntry("row-2", "dec-2")
		bad.Envelope.TraceID = "foreign"
		ack, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
			_ = tx.AppendFactoryEvents("run-1", []l1.FactoryJournalEntry{decisionEntry("row-1", "dec-1"), bad})
			return nil
		})
		if !errors.Is(err, l1.ErrRunTraceMismatch) || ack.Rows != 0 || activityCount(t, store) != 0 {
			t.Fatalf("ack %+v, err %v, count %d", ack, err, activityCount(t, store))
		}
	})
	t.Run("unreadable run", func(t *testing.T) {
		store := createdJournal(t)
		if _, err := store.db.ExecContext(t.Context(),
			"INSERT INTO activity (id, trace_id, actor, action_type, payload) VALUES ('x', 'run-1', 'a', ?, '{}')",
			string(schemas.FactoryEventRunStateChanged),
		); err != nil {
			t.Fatal(err)
		}
		_, err := store.WithWriteTx(t.Context(), func(tx l1.JournalTx) error {
			_, _ = tx.RunEvents("run-1")
			return tx.AppendInputs([]l1.JournalInput{appendInput("row-1", "trace-1")})
		})
		if err == nil || activityCount(t, store) != 1 {
			t.Fatalf("err %v, count %d", err, activityCount(t, store))
		}
	})
}

func TestRetainedTxWritesNothing(t *testing.T) {
	store := createdJournal(t)
	var kept l1.JournalTx
	if err := inTx(t, store, func(tx l1.JournalTx) error {
		kept = tx
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := kept.AppendInputs([]l1.JournalInput{appendInput("row-1", "trace-1")}); err == nil {
		t.Fatal("a retained transaction appended an input")
	}
	if err := kept.AppendFactoryEvents("run-1", []l1.FactoryJournalEntry{decisionEntry("row-2", "dec-1")}); err == nil {
		t.Fatal("a retained transaction appended an event")
	}
	if _, err := kept.RunEvents("run-1"); err == nil {
		t.Fatal("a retained transaction read events")
	}
	if count := activityCount(t, store); count != 0 {
		t.Fatalf("%d rows were written", count)
	}
}
