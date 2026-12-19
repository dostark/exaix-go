package l0

// MemoryQuery selects memory entries for ranked search. Limit 0 uses the default search limit.
type MemoryQuery struct {
	Text   string   `json:"text"`
	Tags   []string `json:"tags,omitempty"`
	Portal string   `json:"portal,omitempty"`
	Limit  int      `json:"limit,omitempty"`
}
