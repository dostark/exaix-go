package main

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

const (
	documentedGet          = "exactl config get guardrail.screen_timeout_ms --config ./exa.config.toml -o json"
	documentedHistory      = "exactl config history guardrail.screen_timeout_ms --limit 2"
	documentedHistoryTable = "ID  Value               Source  Created\n" +
		"4   first second third  cli     2026-01-01 00:00:04\n" +
		"3   -                   cli     2026-01-01 00:00:03\n"
)

//nolint:tparallel // The top-level test is the parallel unit; its subtests run in order.
func TestConfigQueryDocumentedCommands(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := configWorkspace(t)
	verifyConfigExamplesInDocs(t)
	path := filepath.Join(root, inputName)
	writeConfigText(t, path, "[system]\nroot = \".\"\n[paths]\nruntime = \"alternate-runtime\"\n")
	copyPinnedConfig(t, root, "set-second.db")
	get := runConfigAt(t, binary, root, "missing.toml", strings.Fields(documentedGet)[2:]...)
	const getJSON = "{\n  \"path\": \"guardrail.screen_timeout_ms\",\n" +
		"  \"value\": 2500,\n  \"profile\": null\n}\n"
	expectConfigResult(t, get, result{stdout: getJSON})
	t.Run("decimal representation", func(t *testing.T) {
		probeRoot := configWorkspace(t)
		path := copyPinnedConfig(t, probeRoot, "no-row.db")
		appendHistoryRow(t, path, "100.00000000000000001")
		got := runConfigAt(t, binary, probeRoot, "", "get", queryTestKey)
		expectConfigResult(t, got, result{stdout: "100\n"})
	})
	t.Run("history table", func(t *testing.T) {
		root := configWorkspace(t)
		copyPinnedConfig(t, root, "history-cells.db")
		history := runConfigAt(t, binary, root, "", strings.Fields(documentedHistory)[2:]...)
		expectConfigResult(t, history, result{stdout: documentedHistoryTable})
	})
	t.Run("refusals", func(t *testing.T) {
		root := configWorkspace(t)
		copyPinnedConfig(t, root, "encoding-utf16be.db")
		for _, verb := range []string{"get", "history"} {
			expectConfigStoreRefusal(t, binary, root, verb, "schema_refused")
		}
		assertStartupConfigContext(t, context.Canceled)
		assertStartupConfigContext(t, context.DeadlineExceeded)
		checkHistoryContext(t)
	})
}

func verifyConfigExamplesInDocs(t *testing.T) {
	t.Helper()
	doc := readConfigFile(t, filepath.Join("..", "..", "docs", "tooling.md"))
	for _, example := range []string{
		documentedGet, documentedHistory, documentedHistoryTable, "config store error: schema_refused",
		"config error: root_not_found", "config error: canceled", "config error: deadline_exceeded",
		"config store error: deadline_exceeded",
	} {
		if !strings.Contains(doc, example) {
			t.Errorf("configuration tooling docs omit %q", example)
		}
	}
}
