package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform/configstore"
)

const (
	adminConformanceSuiteDir = "../../testdata/conformance/admin"
	adminConformanceCaseDir  = "../../testdata/conformance/admin/generations"
)

var adminTableGap = regexp.MustCompile(`\s{2,}`)

type adminConformanceCase struct {
	ID       string
	Envelope adminConformanceEnvelope
}

type adminConformanceEnvelope struct {
	Class   string          `json:"class"`
	Kind    string          `json:"kind"`
	Command string          `json:"command"`
	Args    []string        `json:"args"`
	Output  json.RawMessage `json:"output"`
}

type adminConformanceWorkspace struct {
	root     string
	explicit string
}

type adminSQLSeed struct {
	query string
	args  []any
}

func TestAdminCommandsMatchRecordedCases(t *testing.T) {
	binary := buildBinary(t)
	cases := loadAdminConformanceCases(t)
	if len(cases) == 0 {
		t.Fatal("admin suite has no command cases")
	}
	for _, item := range cases {
		t.Run(item.ID, func(t *testing.T) {
			runAdminConformanceCase(t, binary, item)
		})
	}
}

func loadAdminConformanceCases(t *testing.T) []adminConformanceCase {
	t.Helper()
	selection := readAdminConformanceJSON(t, filepath.Join(adminConformanceSuiteDir, "suite.json"))
	var selected struct {
		Generation string `json:"generation"`
	}
	if err := json.Unmarshal(selection, &selected); err != nil {
		t.Fatal(err)
	}
	generationDir := filepath.Join(adminConformanceCaseDir, selected.Generation)
	manifest := readAdminConformanceJSON(t, filepath.Join(generationDir, "manifest.json"))
	var entries struct {
		Cases []struct {
			ID   string `json:"id"`
			File string `json:"file"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(manifest, &entries); err != nil {
		t.Fatal(err)
	}
	cases := make([]adminConformanceCase, 0, len(entries.Cases))
	for _, entry := range entries.Cases {
		document := readAdminConformanceJSON(t, filepath.Join(generationDir, filepath.FromSlash(entry.File)))
		var record struct {
			ID    string `json:"id"`
			Input struct {
				Kind    string `json:"kind"`
				Content string `json:"content"`
			} `json:"input"`
		}
		if err := json.Unmarshal(document, &record); err != nil {
			t.Fatal(err)
		}
		var envelope adminConformanceEnvelope
		if err := json.Unmarshal([]byte(record.Input.Content), &envelope); err != nil {
			t.Fatalf("case %s envelope: %v", entry.ID, err)
		}
		if envelope.Kind != "command" || envelope.Class != "kept" {
			continue
		}
		cases = append(cases, adminConformanceCase{ID: entry.ID, Envelope: envelope})
	}
	return cases
}

func readAdminConformanceJSON(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func runAdminConformanceCase(t *testing.T, binary string, item adminConformanceCase) {
	t.Helper()
	workspace := newAdminConformanceWorkspace(t)
	seedAdminConformanceWorkspace(t, binary, workspace, item.Envelope)
	actual := deriveAdminConformanceResult(t, binary, workspace, item.Envelope)
	want := expectedAdminConformanceResult(t, item.Envelope)
	assertAdminConformanceEqual(t, item.ID, actual, want)
}

func newAdminConformanceWorkspace(t *testing.T) adminConformanceWorkspace {
	t.Helper()
	root := t.TempDir()
	explicit := filepath.Join(root, "exa.toml")
	writeStartup(t, explicit, ".")
	return adminConformanceWorkspace{root: root, explicit: explicit}
}

func seedAdminConformanceWorkspace(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) {
	t.Helper()
	switch envelope.Command {
	case "config history":
		seedAdminConfigSeeds(t, workspace.root,
			adminOverrideSeed(1, "10000", "restart", "2026-01-01 00:00:00"),
			adminOverrideSeed(2, nil, "hot", "2026-01-02 00:00:00"),
		)
	case "config rollback":
		seedAdminConfigSeeds(t, workspace.root,
			adminOverrideSeed(1, "10000", "restart", "2026-01-01 00:00:00"),
		)
	case "config compact":
		seedAdminConfigSeeds(t, workspace.root,
			adminOverrideSeed(1, "10000", "restart", "2026-01-01 00:00:00"),
			adminOverrideSeed(2, "2500", "hot", "2026-01-02 00:00:00"),
			adminOverrideSeed(3, "3000", "hot", "2026-01-03 00:00:00"),
		)
	case "config lock list", "config lock remove":
		seedAdminConfigSeeds(t, workspace.root, adminLockSeed())
	case "config block list", "config block remove":
		seedAdminConfigSeeds(t, workspace.root, adminBlockSeed())
	case "memory search":
		seedAdminProjectFiles(t, workspace.root)
		rebuild := runAdminConformanceCommand(t, binary, workspace, "memory", "rebuild-index",
			"--config", workspace.explicit)
		if rebuild.code != wantOK {
			t.Fatalf("memory rebuild-index setup = %+v", rebuild)
		}
	case "memory project list", "memory project show":
		seedAdminProjectFiles(t, workspace.root)
	case "memory execution list", "memory execution show":
		seedAdminExecutionFile(t, workspace.root)
	case "memory global show", "memory global learnings", "memory global stats":
		writeAdminMemoryFile(t, workspace.root, "Global/learnings.json", adminEmptyGlobalJSON)
	case "memory delete":
		writeAdminMemoryFile(t, workspace.root, "Global/learnings.json", adminLearningGlobalJSON)
	case "memory rebuild-index":
		if err := os.MkdirAll(filepath.Join(workspace.root, "Memory"), 0o700); err != nil {
			t.Fatal(err)
		}
	case "cost report":
		seedAdminCostJournal(t, workspace.root)
	}
}

func adminOverrideSeed(id int64, value any, swap, created string) adminSQLSeed {
	return adminSQLSeed{
		query: "INSERT INTO config_overrides (id, key, value, source, swap_class, created_at) " +
			"VALUES (?, ?, ?, ?, ?, ?)",
		args: []any{id, queryTestKey, value, "cli", swap, created},
	}
}

func adminLockSeed() adminSQLSeed {
	return adminSQLSeed{
		query: "INSERT INTO config_locked_keys (key, locked_at, locked_by, reason) VALUES (?, ?, ?, ?)",
		args:  []any{"ai.provider", "2026-01-01 00:00:00", "cli", "managed"},
	}
}

func adminBlockSeed() adminSQLSeed {
	return adminSQLSeed{
		query: "INSERT INTO config_mcp_blocklist (agent_role, key_pattern, created_at, reason) " +
			"VALUES (NULL, ?, ?, ?)",
		args: []any{"ai.*", "2026-01-01 00:00:00", "fixed"},
	}
}

func seedAdminConfigSeeds(t *testing.T, root string, seeds ...adminSQLSeed) {
	t.Helper()
	writer, err := configstore.OpenWrite(t.Context(), root)
	if err != nil {
		t.Fatal(err)
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, ".exa", "config.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	for _, seed := range seeds {
		if _, err = db.ExecContext(t.Context(), seed.query, seed.args...); err != nil {
			t.Fatalf("seed %q: %v", seed.query, err)
		}
	}
}

const (
	adminProjectOverview  = "Demo portal overview.\n"
	adminProjectPatterns  = "## Config shape\n\nSettings live in config.db.\n"
	adminProjectDecisions = "## 2026-01-02: Keep Memory files canonical.\n"
	adminExecutionContext = `{
  "trace_id": "00000000-0000-4000-8000-000000000001",
  "request_id": "req-1",
  "started_at": "2026-01-01T00:00:00.000Z",
  "completed_at": "2026-01-01T00:01:00.000Z",
  "status": "completed",
  "portal": "demo",
  "agent_role": "senior-coder",
  "summary": "Updated the config writer.",
  "context_files": ["README.md"],
  "context_portals": ["demo"],
  "changes": {"files_created": [], "files_modified": ["config.go"], "files_deleted": []}
}
`
	adminEmptyGlobalJSON = `{
  "version": "1.0.0",
  "updated_at": "2026-01-01T00:00:00.000Z",
  "learnings": [],
  "patterns": [],
  "anti_patterns": [],
  "statistics": {
    "total_learnings": 0,
    "by_category": {},
    "by_project": {},
    "last_activity": "2026-01-01T00:00:00.000Z"
  }
}
`
	adminLearningGlobalJSON = `{
  "version": "1.0.0",
  "updated_at": "2026-01-01T00:00:00.000Z",
  "learnings": [{
    "id": "00000000-0000-4000-8000-000000000002",
    "created_at": "2026-01-01T00:00:00.000Z",
    "source": "user",
    "scope": "global",
    "title": "Config shape",
    "description": "Settings live in config.db.",
    "category": "pattern",
    "tags": ["config", "storage"],
    "confidence": "high",
    "status": "approved"
  }],
  "patterns": [],
  "anti_patterns": [],
  "statistics": {
    "total_learnings": 1,
    "by_category": {"pattern": 1},
    "by_project": {},
    "last_activity": "2026-01-01T00:00:00.000Z"
  }
}
`
)

func seedAdminProjectFiles(t *testing.T, root string) {
	t.Helper()
	writeAdminMemoryFile(t, root, "Projects/demo/overview.md", adminProjectOverview)
	writeAdminMemoryFile(t, root, "Projects/demo/patterns.md", adminProjectPatterns)
	writeAdminMemoryFile(t, root, "Projects/demo/decisions.md", adminProjectDecisions)
	writeAdminMemoryFile(t, root, "Projects/demo/references.md", "")
}

func seedAdminExecutionFile(t *testing.T, root string) {
	t.Helper()
	writeAdminMemoryFile(t, root, "Execution/00000000-0000-4000-8000-000000000001/context.json",
		adminExecutionContext)
}

func writeAdminMemoryFile(t *testing.T, root, relative, content string) {
	t.Helper()
	path := filepath.Join(root, "Memory", filepath.FromSlash(relative))
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func seedAdminCostJournal(t *testing.T, root string) {
	t.Helper()
	cost := 0.012
	writeCostJournal(t, root, []costTestEntry{
		costPortalEntry("trace-1", "demo", 0),
		costUsageEntry("trace-1", "mock", "mock-1", [3]int64{1000, 500, 1500}, &cost, 0),
		costSettledEntry("trace-1", "mock", l0.SettlementCharged, 0),
	})
}

func runAdminConformanceCommand(
	t *testing.T, binary string, workspace adminConformanceWorkspace, args ...string,
) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(t.Context(), controllerBinary(binary), args...)
	command.Dir = workspace.root
	command.Env = append(os.Environ(), "EXA_CONFIG_PATH="+workspace.explicit)
	command.Stdout, command.Stderr = &stdout, &stderr
	code := wantOK
	if err := command.Run(); err != nil {
		exit, ok := errors.AsType[*exec.ExitError](err)
		if !ok {
			t.Fatal(err)
		}
		code = exit.ExitCode()
	}
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func deriveAdminConformanceResult(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) any {
	t.Helper()
	switch envelope.Command {
	case "config history", "config lock list", "config block list",
		"memory project list", "memory execution list":
		return deriveAdminListResult(t, binary, workspace, envelope)
	case "memory search":
		return deriveAdminMemorySearchResult(t, binary, workspace, envelope)
	case "cost report":
		return deriveAdminCostReportResult(t, binary, workspace, envelope)
	default:
		return deriveAdminJSONResult(t, binary, workspace, envelope)
	}
}

func adminCommandArgs(envelope adminConformanceEnvelope) []string {
	args := strings.Fields(envelope.Command)
	return append(args, envelope.Args...)
}

func deriveAdminJSONResult(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) any {
	t.Helper()
	args := append(adminCommandArgs(envelope), "--config", workspace.explicit, "-o", "json")
	got := runAdminConformanceCommand(t, binary, workspace, args...)
	if got.code != wantOK {
		t.Fatalf("%s = %+v", envelope.Command, got)
	}
	return decodeAdminConformanceJSON(t, []byte(got.stdout))
}

func deriveAdminListResult(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) any {
	t.Helper()
	base := adminCommandArgs(envelope)
	tableArgs := append(slices.Clone(base), "--config", workspace.explicit)
	table := runAdminConformanceCommand(t, binary, workspace, tableArgs...)
	if table.code != wantOK {
		t.Fatalf("%s table = %+v", envelope.Command, table)
	}
	columns := adminTableColumns(t, table.stdout)
	jsonArgs := append(slices.Clone(base), "--config", workspace.explicit, "-o", "json")
	got := runAdminConformanceCommand(t, binary, workspace, jsonArgs...)
	if got.code != wantOK {
		t.Fatalf("%s JSON = %+v", envelope.Command, got)
	}
	rows := decodeAdminConformanceJSON(t, []byte(got.stdout))
	if envelope.Command == "memory execution list" {
		rows = projectAdminExecutionRows(t, rows)
	}
	return map[string]any{"columns": columns, "rows": rows}
}

func adminTableColumns(t *testing.T, output string) []string {
	t.Helper()
	header, _, _ := strings.Cut(strings.TrimSuffix(output, "\n"), "\n")
	columns := adminTableGap.Split(strings.TrimSpace(header), -1)
	if len(columns) == 0 || columns[0] == "" {
		t.Fatalf("table header %q has no columns", header)
	}
	return columns
}

func projectAdminExecutionRows(t *testing.T, value any) []any {
	t.Helper()
	rows, ok := value.([]any)
	if !ok {
		t.Fatalf("execution rows = %T, want array", value)
	}
	projected := make([]any, 0, len(rows))
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("execution row = %T, want object", raw)
		}
		projected = append(projected, map[string]any{
			"trace_id": row["trace_id"], "status": row["status"], "portal": row["portal"],
			"agent_role": row["agent_role"], "started_at": row["started_at"],
		})
	}
	return projected
}

func deriveAdminMemorySearchResult(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) any {
	t.Helper()
	base := adminCommandArgs(envelope)
	table := runAdminConformanceCommand(t, binary, workspace,
		append(slices.Clone(base), "--config", workspace.explicit)...)
	if table.code != wantOK {
		t.Fatalf("memory search table = %+v", table)
	}
	columns := adminTableColumns(t, table.stdout)
	got := runAdminConformanceCommand(t, binary, workspace,
		append(slices.Clone(base), "--config", workspace.explicit, "-o", "json")...)
	if got.code != wantOK {
		t.Fatalf("memory search JSON = %+v", got)
	}
	hits, ok := decodeAdminConformanceJSON(t, []byte(got.stdout)).([]any)
	if !ok {
		t.Fatalf("memory search JSON is not an array: %s", got.stdout)
	}
	rows := make([]any, 0, len(hits))
	for _, raw := range hits {
		hit, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("memory hit = %T, want object", raw)
		}
		if !adminPositiveNumber(hit["score"]) {
			t.Fatalf("memory hit score = %v, want a positive number", hit["score"])
		}
		rows = append(rows, map[string]any{
			"type": hit["kind"], "portal": hit["portal"], "title": hit["title"],
		})
	}
	return map[string]any{"columns": columns, "rows": rows}
}

func adminPositiveNumber(value any) bool {
	number, ok := value.(json.Number)
	if !ok {
		return false
	}
	parsed, err := number.Float64()
	return err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) && parsed > 0
}

func deriveAdminCostReportResult(
	t *testing.T, binary string, workspace adminConformanceWorkspace, envelope adminConformanceEnvelope,
) any {
	t.Helper()
	args := append(adminCommandArgs(envelope), "--config", workspace.explicit)
	got := runAdminConformanceCommand(t, binary, workspace, args...)
	if got.code != wantOK {
		t.Fatalf("cost report = %+v", got)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) == 0 {
		t.Fatal("cost report has no header")
	}
	columns := adminTableGap.Split(strings.TrimSpace(lines[0]), -1)
	rows := make([]any, 0)
	totals := make([]string, 0)
	precision := 0
	for _, line := range lines[1:] {
		if strings.HasPrefix(line, "Total ") {
			totals = append(totals, line)
			continue
		}
		row, rowPrecision := parseAdminCostRow(t, columns, line)
		if precision == 0 {
			precision = rowPrecision
		}
		rows = append(rows, row)
	}
	if precision == 0 {
		precision = costPrecision
	}
	return map[string]any{
		"columns": columns, "cost_precision": precision, "rows": rows,
		"totals": totals, "unknown_cost_label": costUnknown,
	}
}

func parseAdminCostRow(t *testing.T, columns []string, line string) (row map[string]any, precision int) {
	t.Helper()
	cells := adminTableGap.Split(strings.TrimSpace(line), -1)
	if len(cells) != len(columns) {
		t.Fatalf("cost row %q has %d cells, want %d", line, len(cells), len(columns))
	}
	provider, model, found := strings.Cut(cells[3], "/")
	if !found {
		t.Fatalf("cost provider/model %q has no separator", cells[3])
	}
	prompt, completion, tokens := parseAdminCostTokens(t, cells[5])
	cacheRead, cacheCreate := parseAdminCostCache(t, cells[6])
	cost, precision := parseAdminCostCell(t, cells[7])
	return map[string]any{
		"timestamp": cells[0], "trace_id": cells[1], "portal": cells[2],
		"provider": provider, "model": model, "service": cells[4],
		"prompt_tokens": prompt, "completion_tokens": completion, "tokens": tokens,
		"cache_read_tokens": cacheRead, "cache_creation_tokens": cacheCreate,
		"estimated_cost_usd": cost, "cost_source": cells[8],
	}, precision
}

func parseAdminCostTokens(t *testing.T, cell string) (prompt, completion, total int64) {
	t.Helper()
	parts := strings.Split(cell, "/")
	if len(parts) != 3 {
		t.Fatalf("cost tokens %q has no three counts", cell)
	}
	prompt, errPrompt := strconv.ParseInt(parts[0], 10, 64)
	completion, errCompletion := strconv.ParseInt(parts[1], 10, 64)
	total, errTotal := strconv.ParseInt(parts[2], 10, 64)
	if errPrompt != nil || errCompletion != nil || errTotal != nil {
		t.Fatalf("cost tokens %q is invalid", cell)
	}
	return prompt, completion, total
}

func parseAdminCostCache(t *testing.T, cell string) (read, create any) {
	t.Helper()
	readText, createText, found := strings.Cut(cell, "/")
	if !found {
		t.Fatalf("cost cache %q has no separator", cell)
	}
	return parseAdminNullableInt(t, readText), parseAdminNullableInt(t, createText)
}

func parseAdminNullableInt(t *testing.T, text string) any {
	t.Helper()
	if text == "-" {
		return nil
	}
	value, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		t.Fatalf("cost cache count %q is invalid", text)
	}
	return value
}

func parseAdminCostCell(t *testing.T, cell string) (value any, precision int) {
	t.Helper()
	if cell == costUnknown {
		return nil, 0
	}
	text, found := strings.CutPrefix(cell, "$")
	if !found {
		t.Fatalf("cost cell %q has no currency prefix", cell)
	}
	value, err := strconv.ParseFloat(text, 64)
	if err != nil {
		t.Fatalf("cost cell %q is invalid: %v", cell, err)
	}
	_, fraction, hasFraction := strings.Cut(text, ".")
	precision = 0
	if hasFraction {
		precision = len(fraction)
	}
	return value, precision
}

func expectedAdminConformanceResult(t *testing.T, envelope adminConformanceEnvelope) any {
	t.Helper()
	output := decodeAdminConformanceJSON(t, envelope.Output)
	if object, ok := output.(map[string]any); ok {
		if mutation, found := object["mutation"]; found {
			return mutation
		}
	}
	if envelope.Command == "memory search" {
		return stripAdminSearchScores(t, output)
	}
	return output
}

func stripAdminSearchScores(t *testing.T, output any) any {
	t.Helper()
	object, ok := output.(map[string]any)
	if !ok {
		t.Fatalf("memory search output = %T, want object", output)
	}
	rows, ok := object["rows"].([]any)
	if !ok {
		t.Fatalf("memory search rows = %T, want array", object["rows"])
	}
	stripped := make([]any, 0, len(rows))
	for _, raw := range rows {
		row, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("memory search row = %T, want object", raw)
		}
		if !adminPositiveNumber(row["relevance_score"]) {
			t.Fatalf("memory search relevance_score = %v, want a positive number", row["relevance_score"])
		}
		delete(row, "relevance_score")
		stripped = append(stripped, row)
	}
	object["rows"] = stripped
	return object
}

func decodeAdminConformanceJSON(t *testing.T, data []byte) any {
	t.Helper()
	var value any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		t.Fatalf("decode JSON %q: %v", data, err)
	}
	return value
}

func assertAdminConformanceEqual(t *testing.T, id string, actual, want any) {
	t.Helper()
	actualCanonical := canonicalAdminConformanceJSON(t, actual)
	wantCanonical := canonicalAdminConformanceJSON(t, want)
	if actualCanonical != wantCanonical {
		t.Fatalf("case %s differs:\n got: %s\nwant: %s", id, actualCanonical, wantCanonical)
	}
}

func canonicalAdminConformanceJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	normalized := decodeAdminConformanceJSON(t, encoded)
	canonical, err := json.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	return string(canonical)
}
