package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// CheckpointInterval is the number of acknowledged non-checkpoint rows between checkpoints.
	CheckpointInterval = 256
	// EventJournalCheckpoint is the signed checkpoint action type.
	EventJournalCheckpoint = "journal.checkpoint"
	// RecordCheckpointUnavailable reports a daemon without a journal signing key.
	RecordCheckpointUnavailable = "daemon.checkpoint.unavailable"
	// RecordCheckpointFailed reports a failed checkpoint sign or append.
	RecordCheckpointFailed = "daemon.checkpoint.failed"
)

// ErrInvalidCheckpointer reports a checkpointer with a missing dependency or invalid interval.
var ErrInvalidCheckpointer = errors.New("invalid_checkpointer")

// Checkpointer writes signed journal.checkpoint rows for observed committed appends.
type Checkpointer struct {
	signer   l1.CheckpointSigner
	interval int
	appender l1.JournalAppender
	clock    func() time.Time
	newID    func() (string, error)
	logger   *slog.Logger

	mu           sync.Mutex
	pending      int
	lastSequence int64
	lastRowID    string
	lastHead     string
	closed       bool
}

// NewCheckpointer builds a serialized checkpointer with injected clock, ID and append sources.
func NewCheckpointer(
	signer l1.CheckpointSigner,
	interval int,
	appender l1.JournalAppender,
	clock func() time.Time,
	newID func() (string, error),
	logger *slog.Logger,
) (*Checkpointer, error) {
	if signer == nil || interval < 1 || appender == nil || clock == nil || newID == nil {
		return nil, ErrInvalidCheckpointer
	}
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	return &Checkpointer{
		signer: signer, interval: interval, appender: appender,
		clock: clock, newID: newID, logger: logger,
	}, nil
}

// Observe records one acknowledged append and writes a checkpoint when the interval is reached.
// A checkpoint failure is logged and returned; the decorator ignores it so the observed append
// still succeeds. Checkpoint rows are appended through the raw appender and never re-enter Observe.
func (c *Checkpointer) Observe(ctx context.Context, ack l1.JournalAck) error {
	if ack.Rows <= 0 {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.pending += ack.Rows
	c.lastSequence = ack.LastSequence
	c.lastRowID = ack.LastRowID
	c.lastHead = ack.HeadHash
	if c.pending < c.interval {
		return nil
	}
	return c.writeCheckpointLocked(ctx)
}

// Close writes at most one final checkpoint when rows follow the last checkpoint.
func (c *Checkpointer) Close(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.pending == 0 {
		return nil
	}
	return c.writeCheckpointLocked(ctx)
}

func (c *Checkpointer) writeCheckpointLocked(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		c.fail(err)
		return err
	}
	if c.lastRowID == "" || c.lastHead == "" {
		err := errors.New("checkpoint_invalid_ack")
		c.fail(err)
		return err
	}
	if _, err := leaf.ParseDigest(c.lastHead); err != nil {
		c.fail(err)
		return err
	}
	checkpoint := l0.Checkpoint{
		Seq: c.lastSequence, CoveredRowID: c.lastRowID,
		CoveredHead: leaf.Digest(c.lastHead), KeyID: c.signer.KeyID(),
		PublicKey: c.signer.PublicKey(),
	}
	signature, err := c.signer.Sign(l0.CheckpointMessage(checkpoint.CoveredRowID, checkpoint.CoveredHead))
	if err != nil {
		c.fail(err)
		return err
	}
	checkpoint.Signature = signature
	if err = l0.VerifyCheckpoint(checkpoint); err != nil {
		c.fail(err)
		return err
	}
	payload, err := l1.MarshalJournalPayload(checkpoint)
	if err != nil {
		c.fail(err)
		return err
	}
	rowID, err := c.newID()
	if err != nil {
		c.fail(err)
		return err
	}
	traceID, err := c.newID()
	if err != nil {
		c.fail(err)
		return err
	}
	target := daemonTarget
	ack, err := c.appender.AppendInputs(ctx, []l1.JournalInput{{
		ID: rowID, TraceID: traceID, Actor: daemonActor,
		ActionType: EventJournalCheckpoint, Target: &target, Payload: payload,
		Timestamp: c.clock().UTC(),
	}})
	if err != nil {
		c.fail(err)
		return err
	}
	if ack.Rows != 1 {
		err = errors.New("checkpoint_append_unacknowledged")
		c.fail(err)
		return err
	}
	c.pending = 0
	return nil
}

func (c *Checkpointer) fail(err error) {
	c.logger.Error(RecordCheckpointFailed, fieldReason, err.Error())
}
