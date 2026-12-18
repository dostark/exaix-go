package l1

import "github.com/dostark/exaix-go/internal/core/l0"

// JournalChainGenesis is the link of the first hashed row.
// The empty string is distinct from a SQL NULL hash.
const JournalChainGenesis = ""

// JournalChainRow is one stored activity row projected for chain verification, in rowid order.
type JournalChainRow struct {
	Sequence   int64   `json:"-"`
	ID         string  `json:"id"`
	TraceID    string  `json:"trace_id"`
	Actor      string  `json:"actor"`
	ActionType string  `json:"action_type"`
	Timestamp  string  `json:"timestamp"`
	Payload    string  `json:"payload"`
	PrevHash   *string `json:"prev_hash"`
	RowHash    *string `json:"row_hash"`
	// IDMissing marks a stored NULL id. ID is then empty, which is how the pinned hash joins it.
	IDMissing bool `json:"-"`
}

// VerifyJournalChain recomputes the hash chain over rows in rowid order and reports the first broken link.
// A leading run of rows with a NULL row hash is an unverifiable prefix, as the pinned verifier counts it.
func VerifyJournalChain(rows []JournalChainRow) l0.JournalIntegrityResult {
	unhashedPrefix := int64(0)
	start := 0
	for start < len(rows) && rows[start].RowHash == nil {
		unhashedPrefix++
		start++
	}
	expectedPrev := JournalChainGenesis
	rowsChecked := int64(0)
	for index := start; index < len(rows); index++ {
		row := rows[index]
		if row.RowHash == nil {
			return brokenJournalChain(rowsChecked, unhashedPrefix, row, new(expectedPrev), nil)
		}
		if row.PrevHash == nil || *row.PrevHash != expectedPrev {
			return brokenJournalChain(rowsChecked, unhashedPrefix, row, new(expectedPrev), row.PrevHash)
		}
		recomputed := HashJournalRecord(*row.PrevHash, JournalActivity{
			ID: row.ID, TraceID: row.TraceID, Actor: row.Actor,
			ActionType: row.ActionType, Timestamp: row.Timestamp, Payload: row.Payload,
		})
		if recomputed != *row.RowHash {
			return brokenJournalChain(rowsChecked, unhashedPrefix, row, new(recomputed), row.RowHash)
		}
		expectedPrev = *row.RowHash
		rowsChecked++
	}
	return l0.JournalIntegrityResult{
		OK:             true,
		RowsChecked:    rowsChecked,
		UnhashedPrefix: unhashedPrefix,
	}
}

func brokenJournalChain(
	rowsChecked, unhashedPrefix int64, row JournalChainRow, expected, actual *string,
) l0.JournalIntegrityResult {
	var firstBrokenID *string
	if !row.IDMissing {
		firstBrokenID = new(row.ID)
	}
	return l0.JournalIntegrityResult{
		OK:             false,
		RowsChecked:    rowsChecked,
		UnhashedPrefix: unhashedPrefix,
		FirstBrokenID:  firstBrokenID,
		ExpectedHash:   expected,
		ActualHash:     actual,
	}
}
