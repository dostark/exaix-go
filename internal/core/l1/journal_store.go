package l1

import (
	"context"
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// JournalAck acknowledges committed and synced rows.
// Sequences are SQLite rowids. Rows is zero when nothing was appended.
type JournalAck struct {
	Rows          int
	FirstSequence int64
	LastSequence  int64
	// LastRowID is the UUID of the last committed row. It is empty when Rows is zero and is
	// distinct from the SQLite sequence numbers in FirstSequence and LastSequence.
	LastRowID string
	HeadHash  string
}

// CheckpointSigner signs canonical journal checkpoint messages with one Ed25519 key.
type CheckpointSigner interface {
	KeyID() string
	PublicKey() []byte
	Sign(message []byte) ([]byte, error)
}

// JournalReader returns stored rows in rowid order.
type JournalReader interface {
	ChainRows(ctx context.Context) ([]JournalChainRow, error)
}

// JournalAppender encodes and appends inside one write transaction, linked to the head read in it.
type JournalAppender interface {
	AppendInputs(ctx context.Context, inputs []JournalInput) (JournalAck, error)
}

// FactoryJournalEntry is one Factory event with its envelope. The store sets the envelope trace to the run.
type FactoryJournalEntry struct {
	Envelope JournalEnvelope
	Event    schemas.FactoryEvent
}

// JournalTx is the view of one write transaction. The callback must not retain it.
// Appends return no ack: WithWriteTx returns the ack after COMMIT.
type JournalTx interface {
	RunEvents(runID leaf.RunID) ([]schemas.FactoryEvent, error)
	IngressAdmitted(ingressKey string) (bool, error)
	RequestClarification(requestID leaf.RequestID, traceID leaf.RunID) (RequestClarificationState, error)
	PlanApprovalByRequestID(requestID string) (PlanApprovalState, bool, error)
	PlanApprovalByRun(runID leaf.RunID) (PlanApprovalState, bool, error)
	PlanDecisionByRequestID(requestID string) (PlanDecision, bool, error)
	PlanRevisions(runID leaf.RunID) ([]PlanRevisionState, error)
	PortalSubmissionByTrace(trace string) (PortalSubmissionState, bool, error)
	AppendInputs(inputs []JournalInput) error
	AppendFactoryEvents(runID leaf.RunID, entries []FactoryJournalEntry) error
}

// JournalWriter runs fn inside BEGIN IMMEDIATE.
// An error from fn, or a failed COMMIT, rolls back and returns no ack.
type JournalWriter interface {
	WithWriteTx(ctx context.Context, fn func(JournalTx) error) (JournalAck, error)
}

var (
	// ErrRunTraceMismatch refuses a Factory entry whose envelope trace is set and differs from its run.
	ErrRunTraceMismatch = errors.New("factory event trace differs from its run")
	// ErrJournalRowMismatch refuses a stored Factory row whose action differs from its decoded event type.
	ErrJournalRowMismatch = errors.New("journal row action differs from its decoded event")
)
