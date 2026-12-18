package daemon

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

type checkpointTestSigner struct {
	private ed25519.PrivateKey
	public  ed25519.PublicKey
	fail    error
}

func newCheckpointTestSigner(seed byte) *checkpointTestSigner {
	raw := bytes.Repeat([]byte{seed}, ed25519.SeedSize)
	private := ed25519.NewKeyFromSeed(raw)
	public, ok := private.Public().(ed25519.PublicKey)
	if !ok {
		panic("ed25519 private key returned another public type")
	}
	return &checkpointTestSigner{private: private, public: public}
}

func (s *checkpointTestSigner) KeyID() string { return l0.CheckpointKeyID(s.public) }

func (s *checkpointTestSigner) PublicKey() []byte { return append([]byte(nil), s.public...) }

func (s *checkpointTestSigner) Sign(message []byte) ([]byte, error) {
	if s.fail != nil {
		return nil, s.fail
	}
	return ed25519.Sign(s.private, message), nil
}

type checkpointTestAppender struct {
	mu    sync.Mutex
	rows  []l1.JournalInput
	seq   int64
	fail  error
	onRow func(l1.JournalInput)
}

func (a *checkpointTestAppender) AppendInputs(_ context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.fail != nil {
		return l1.JournalAck{}, a.fail
	}
	a.rows = append(a.rows, inputs...)
	a.seq++
	last := inputs[len(inputs)-1]
	ack := l1.JournalAck{
		Rows: len(inputs), FirstSequence: a.seq, LastSequence: a.seq,
		LastRowID: last.ID, HeadHash: strings.Repeat("d", 64),
	}
	if a.onRow != nil {
		a.onRow(last)
	}
	return ack, nil
}

func (a *checkpointTestAppender) snapshot() []l1.JournalInput {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]l1.JournalInput(nil), a.rows...)
}

func checkpointDigest(index int) string {
	return strings.Repeat("a", 63) + string("0123456789abcdef"[index%16])
}

func decodeTestCheckpoint(t *testing.T, input l1.JournalInput) l0.Checkpoint {
	t.Helper()
	var checkpoint l0.Checkpoint
	if err := json.Unmarshal(input.Payload, &checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := l0.VerifyCheckpoint(checkpoint); err != nil {
		t.Fatalf("checkpoint did not verify: %v", err)
	}
	return checkpoint
}

func TestCheckpointerUsesInjectedClockAndID(t *testing.T) {
	appender := &checkpointTestAppender{}
	clockNow := time.Date(2026, 12, 16, 12, 34, 56, 0, time.UTC)
	ids := []string{"checkpoint-row-id", "checkpoint-trace-id"}
	calls := 0
	checkpointer, err := NewCheckpointer(
		newCheckpointTestSigner(1), 1, appender, func() time.Time { return clockNow },
		func() (string, error) {
			if calls >= len(ids) {
				return "", errors.New("too many ID calls")
			}
			id := ids[calls]
			calls++
			return id, nil
		},
		slog.New(slog.DiscardHandler),
	)
	if err != nil {
		t.Fatal(err)
	}
	ack := l1.JournalAck{
		Rows: 1, FirstSequence: 4, LastSequence: 9, LastRowID: "covered-row-uuid",
		HeadHash: checkpointDigest(1),
	}
	if err = checkpointer.Observe(t.Context(), ack); err != nil {
		t.Fatal(err)
	}
	rows := appender.snapshot()
	if len(rows) != 1 || calls != 2 {
		t.Fatalf("rows=%d id_calls=%d, want 1 and 2", len(rows), calls)
	}
	row := rows[0]
	if row.ID != ids[0] || row.TraceID != ids[1] || !row.Timestamp.Equal(clockNow) ||
		row.ActionType != EventJournalCheckpoint {
		t.Fatalf("checkpoint row = %+v", row)
	}
	if row.Target == nil || *row.Target != daemonTarget {
		t.Fatalf("checkpoint target = %v, want %q", row.Target, daemonTarget)
	}
	checkpoint := decodeTestCheckpoint(t, row)
	if checkpoint.Seq != 9 || checkpoint.CoveredRowID != "covered-row-uuid" ||
		checkpoint.CoveredHead != leaf.Digest(checkpointDigest(1)) {
		t.Fatalf("checkpoint payload = %+v", checkpoint)
	}
}

func TestCheckpointerSignsEveryIntervalAndAtClose(t *testing.T) {
	t.Run("interval and final drain", testCheckpointerIntervalAndFinalDrain)
	t.Run("close without pending rows writes nothing", testCheckpointerCloseWithoutPending)
	t.Run("close respects an ended context", testCheckpointerCloseEndedContext)
}

func testCheckpointerIntervalAndFinalDrain(t *testing.T) {
	t.Helper()
	appender := &checkpointTestAppender{}
	idCounter := 0
	newID := func() (string, error) {
		idCounter++
		return fmt.Sprintf("id-%d", idCounter), nil
	}
	checkpointer, err := NewCheckpointer(
		newCheckpointTestSigner(2), CheckpointInterval, appender,
		func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		newID, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	observeCheckpointRows(t, checkpointer, 1, CheckpointInterval)
	rows := appender.snapshot()
	if len(rows) != 1 {
		t.Fatalf("checkpoint count after interval = %d, want 1", len(rows))
	}
	first := decodeTestCheckpoint(t, rows[0])
	if first.Seq != CheckpointInterval || first.CoveredRowID != "row-256" {
		t.Fatalf("interval checkpoint = %+v", first)
	}
	observeCheckpointRows(t, checkpointer, CheckpointInterval+1, CheckpointInterval+1)
	if len(appender.snapshot()) != 1 {
		t.Fatal("a checkpoint was written before the next interval")
	}
	if err = checkpointer.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err = checkpointer.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows = appender.snapshot()
	if len(rows) != 2 {
		t.Fatalf("checkpoint count after close = %d, want 2", len(rows))
	}
	final := decodeTestCheckpoint(t, rows[1])
	if final.CoveredRowID != "row-257" || final.Seq != CheckpointInterval+1 {
		t.Fatalf("final checkpoint = %+v", final)
	}
}

func observeCheckpointRows(t *testing.T, checkpointer *Checkpointer, first, last int) {
	t.Helper()
	for index := first; index <= last; index++ {
		if err := checkpointer.Observe(t.Context(), l1.JournalAck{
			Rows: 1, LastSequence: int64(index), LastRowID: fmt.Sprintf("row-%d", index),
			HeadHash: checkpointDigest(index),
		}); err != nil {
			t.Fatal(err)
		}
	}
}

func testCheckpointerCloseWithoutPending(t *testing.T) {
	t.Helper()
	appender := &checkpointTestAppender{}
	checkpointer, err := NewCheckpointer(
		newCheckpointTestSigner(3), CheckpointInterval, appender,
		func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		func() (string, error) { return "id", nil }, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = checkpointer.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(appender.snapshot()) != 0 {
		t.Fatalf("close with no rows wrote %d checkpoints", len(appender.snapshot()))
	}
}

func testCheckpointerCloseEndedContext(t *testing.T) {
	t.Helper()
	var logs bytes.Buffer
	appender := &checkpointTestAppender{}
	checkpointer, err := NewCheckpointer(
		newCheckpointTestSigner(4), CheckpointInterval, appender,
		func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		func() (string, error) { return "id", nil },
		slog.New(slog.NewJSONHandler(&logs, nil)),
	)
	if err != nil {
		t.Fatal(err)
	}
	if err = checkpointer.Observe(t.Context(), l1.JournalAck{
		Rows: 1, LastSequence: 1, LastRowID: "row-1", HeadHash: checkpointDigest(1),
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err = checkpointer.Close(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Close(canceled) = %v, want context.Canceled", err)
	}
	if len(appender.snapshot()) != 0 {
		t.Fatal("close with an ended context wrote a checkpoint")
	}
	if !strings.Contains(logs.String(), RecordCheckpointFailed) {
		t.Fatalf("logs = %q, want %q", logs.String(), RecordCheckpointFailed)
	}
}

type observedCheckpointJournal struct {
	appender     *checkpointTestAppender
	checkpointer *Checkpointer
}

func (j *observedCheckpointJournal) AppendInputs(ctx context.Context, inputs []l1.JournalInput) (l1.JournalAck, error) {
	ack, err := j.appender.AppendInputs(ctx, inputs)
	if err == nil {
		_ = j.checkpointer.Observe(ctx, ack)
	}
	return ack, err
}

func TestCheckpointFailureDoesNotFailAppend(t *testing.T) {
	var logs bytes.Buffer
	appender := &checkpointTestAppender{}
	signer := newCheckpointTestSigner(5)
	signer.fail = errors.New("signing refused")
	checkpointer, err := NewCheckpointer(
		signer, 1, appender,
		func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		func() (string, error) { return "id", nil },
		slog.New(slog.NewJSONHandler(&logs, nil)),
	)
	if err != nil {
		t.Fatal(err)
	}
	observed := &observedCheckpointJournal{appender: appender, checkpointer: checkpointer}
	ack, err := observed.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "user-row", TraceID: "trace", Actor: "system", ActionType: "test.action",
		Payload: []byte("{}"), Timestamp: time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC),
	}})
	if err != nil || ack.Rows != 1 || ack.LastRowID != "user-row" {
		t.Fatalf("original append = %+v, %v; want success", ack, err)
	}
	rows := appender.snapshot()
	if len(rows) != 1 || rows[0].ActionType != "test.action" {
		t.Fatalf("rows after failed checkpoint = %+v", rows)
	}
	if !strings.Contains(logs.String(), RecordCheckpointFailed) {
		t.Fatalf("logs = %q, want %q", logs.String(), RecordCheckpointFailed)
	}

	signer.fail = nil
	if _, err = observed.AppendInputs(t.Context(), []l1.JournalInput{{
		ID: "user-row-2", TraceID: "trace", Actor: "system", ActionType: "test.action",
		Payload: []byte("{}"), Timestamp: time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC),
	}}); err != nil {
		t.Fatalf("second append = %v", err)
	}
	rows = appender.snapshot()
	checkpoints := 0
	for _, row := range rows {
		if row.ActionType != EventJournalCheckpoint {
			continue
		}
		checkpoints++
		checkpoint := decodeTestCheckpoint(t, row)
		if checkpoint.CoveredRowID != "user-row-2" {
			t.Fatalf("retry checkpoint = %+v, want retry covering pending rows with user-row-2", checkpoint)
		}
	}
	if checkpoints != 1 {
		t.Fatalf("checkpoints after retry = %d, want 1", checkpoints)
	}
}

func TestCheckpointerDrainsOnceAtStop(t *testing.T) {
	calls := 0
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	reason, err := Run(ctx, Startup{
		Clock:          func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		NewID:          func() (string, error) { return "id", nil },
		JournalSigning: ControlEnabled,
		StopDrain: func(drainCtx context.Context) error {
			calls++
			if _, hasDeadline := drainCtx.Deadline(); !hasDeadline {
				t.Error("StopDrain context has no deadline")
			}
			return errors.New("drain refused")
		},
		DrainLimit: time.Second,
	})
	if err != nil || reason != StopReasonSignal {
		t.Fatalf("Run = %q, %v; want signal nil", reason, err)
	}
	if calls != 1 {
		t.Fatalf("StopDrain calls = %d, want 1", calls)
	}
}

func TestCheckpointerAppendDoesNotReenterObserver(t *testing.T) {
	appender := &checkpointTestAppender{}
	var idMu sync.Mutex
	nextID := 0
	newID := func() (string, error) {
		idMu.Lock()
		defer idMu.Unlock()
		nextID++
		return fmt.Sprintf("generated-%d", nextID), nil
	}
	checkpointer, err := NewCheckpointer(
		newCheckpointTestSigner(6), 2, appender,
		func() time.Time { return time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC) },
		newID, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	observed := &observedCheckpointJournal{appender: appender, checkpointer: checkpointer}
	var group sync.WaitGroup
	for index := range 20 {
		group.Add(1)
		go func(index int) {
			defer group.Done()
			if _, appendErr := observed.AppendInputs(t.Context(), []l1.JournalInput{{
				ID: fmt.Sprintf("user-%d", index), TraceID: "trace", Actor: "system",
				ActionType: "test.action", Payload: []byte("{}"),
				Timestamp: time.Date(2026, 12, 16, 1, 2, 3, 0, time.UTC),
			}}); appendErr != nil {
				t.Errorf("append %d: %v", index, appendErr)
			}
		}(index)
	}
	group.Wait()
	if err = checkpointer.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	rows := appender.snapshot()
	checkpoints := 0
	for _, row := range rows {
		if row.ActionType != EventJournalCheckpoint {
			continue
		}
		checkpoints++
		checkpoint := decodeTestCheckpoint(t, row)
		if !strings.HasPrefix(checkpoint.CoveredRowID, "user-") {
			t.Fatalf("checkpoint covered a non-user row: %+v", checkpoint)
		}
	}
	if checkpoints == 0 || checkpoints > 20 {
		t.Fatalf("checkpoint count = %d, want bounded 1..20", checkpoints)
	}
}
