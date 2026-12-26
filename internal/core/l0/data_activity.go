package l0

// JournalIntegrityResult reports the outcome of a journal hash-chain check.
type JournalIntegrityResult struct {
	OK             bool    `json:"ok"`
	RowsChecked    int64   `json:"rows_checked"`
	UnhashedPrefix int64   `json:"unhashed_prefix"`
	FirstBrokenID  *string `json:"first_broken_id"`
	ExpectedHash   *string `json:"expected_hash"`
	ActualHash     *string `json:"actual_hash"`
}
