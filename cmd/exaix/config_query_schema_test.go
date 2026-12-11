package main

import "testing"

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigQueriesIgnoreUnrelatedTables(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := configWorkspace(t)
	path := copyPinnedConfig(t, root, "set-second.db")
	configSQL(t, path, "CREATE TABLE pragma_index_list (id INTEGER)")
	t.Run("get", func(t *testing.T) {
		expectConfigResult(t, runConfigAt(t, binary, root, "", "get", queryTestKey), result{stdout: "2500\n"})
	})
	t.Run("history", func(t *testing.T) {
		fixture := namedConfigCase(t, "set-second")
		history := runConfigAt(t, binary, root, "", "history", queryTestKey, "--output=json")
		expectConfigResult(t, history, result{stdout: pinnedHistoryJSON(t, fixture)})
	})
}
