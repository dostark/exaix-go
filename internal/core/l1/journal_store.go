package l1

import "context"

// JournalAck acknowledges committed and synced rows.
// Sequences are SQLite rowids. Rows is zero when nothing was appended.
type JournalAck struct {
	Rows          int
	FirstSequence int64
	LastSequence  int64
	HeadHash      string
}

// JournalAppender encodes and appends inside one write transaction, linked to the head read in it.
type JournalAppender interface {
	AppendInputs(ctx context.Context, inputs []JournalInput) (JournalAck, error)
}
