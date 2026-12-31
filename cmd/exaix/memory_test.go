package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/dostark/exaix-go/internal/core/l1"
)

func copyMemoryTree(t *testing.T, source, target string) {
	t.Helper()
	err := filepath.WalkDir(source, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, relErr := filepath.Rel(source, path)
		if relErr != nil {
			return relErr
		}
		dest := filepath.Join(target, rel)
		if entry.IsDir() {
			return os.MkdirAll(dest, 0o750)
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(dest, data, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func runMemoryAt(t *testing.T, binary, dir, explicit string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := exec.CommandContext(t.Context(), controllerBinary(binary), args...)
	command.Dir = dir
	command.Env = append(os.Environ(), "EXA_CONFIG_PATH="+explicit)
	command.Stdout = &stdout
	command.Stderr = &stderr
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

func runMemoryJSON(t *testing.T, binary, root, explicit string, args ...string) any {
	t.Helper()
	got := runMemoryAt(t, binary, root, explicit, args...)
	if got.code != wantOK {
		t.Fatalf("memory %v = %+v", args, got)
	}
	var value any
	if err := json.Unmarshal([]byte(got.stdout), &value); err != nil {
		t.Fatalf("memory %v JSON = %q: %v", args, got.stdout, err)
	}
	return value
}

func assertTableHeader(t *testing.T, got result, header string) {
	t.Helper()
	if got.code != wantOK {
		t.Fatalf("table = %+v", got)
	}
	line, _, _ := strings.Cut(got.stdout, "\n")
	if fields := strings.Join(strings.Fields(line), " "); fields != header {
		t.Fatalf("table header = %q, want %q", fields, header)
	}
}

func memoryObject(t *testing.T, value any) map[string]any {
	t.Helper()
	object, ok := value.(map[string]any)
	if !ok {
		t.Fatalf("value = %#v, want object", value)
	}
	return object
}

func memoryList(t *testing.T, value any) []any {
	t.Helper()
	list, ok := value.([]any)
	if !ok {
		t.Fatalf("value = %#v, want array", value)
	}
	return list
}

func assertMapValue(t *testing.T, object map[string]any, key string, want any) {
	t.Helper()
	if got := object[key]; got != want {
		t.Fatalf("%s = %#v, want %#v", key, got, want)
	}
}

func assertMemoryRebuild(t *testing.T, binary, root, explicit string) {
	t.Helper()
	value := memoryObject(t, runMemoryJSON(t, binary, root, explicit, "memory", "rebuild-index", "-o", "json"))
	assertMapValue(t, value, "id", "memory-index")
	assertMapValue(t, value, "action", "rebuild")
	assertMapValue(t, value, "status", "rebuilt")
	if embeddings, present := value["embeddings"]; !present || embeddings != nil {
		t.Fatalf("embeddings = %#v, want null", embeddings)
	}
}

func assertMemoryProjectList(t *testing.T, binary, root, explicit string) {
	t.Helper()
	rows := memoryList(t, runMemoryJSON(t, binary, root, explicit, "memory", "project", "list", "-o", "json"))
	if len(rows) != 1 {
		t.Fatalf("project list = %+v", rows)
	}
	row := memoryObject(t, rows[0])
	assertMapValue(t, row, "name", "demo")
	assertMapValue(t, row, "patterns", float64(1))
	assertMapValue(t, row, "decisions", float64(1))
	assertTableHeader(t, runMemoryAt(t, binary, root, explicit, "memory", "project", "list"),
		"Name Patterns Decisions")
}

func assertMemoryProjectShow(t *testing.T, binary, root, explicit string) {
	t.Helper()
	view := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "project", "show", "demo", "-o", "json"))
	assertMapValue(t, view, "portal", "demo")
	assertMapValue(t, view, "overview", "Demo portal overview.")
	patterns := memoryList(t, view["patterns"])
	if len(patterns) != 1 {
		t.Fatalf("patterns = %+v", patterns)
	}
	pattern := memoryObject(t, patterns[0])
	assertMapValue(t, pattern, "name", "Config shape")
	assertMapValue(t, pattern, "description", "Settings live in config.db.")
	decisions := memoryList(t, view["decisions"])
	if len(decisions) != 1 {
		t.Fatalf("decisions = %+v", decisions)
	}
	decision := memoryObject(t, decisions[0])
	assertMapValue(t, decision, "date", "2026-01-02")
	assertMapValue(t, decision, "decision", "Keep Memory files canonical.")
	references := memoryList(t, view["references"])
	if len(references) != 1 {
		t.Fatalf("references = %+v", references)
	}
	reference := memoryObject(t, references[0])
	assertMapValue(t, reference, "path", "https://example.test/docs")
}

func assertMemoryExecutionViews(t *testing.T, binary, root, explicit string) {
	t.Helper()
	rows := memoryList(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "execution", "list", "-o", "json"))
	if len(rows) != 1 {
		t.Fatalf("execution list = %+v", rows)
	}
	row := memoryObject(t, rows[0])
	assertMapValue(t, row, "trace_id", "00000000-0000-4000-8000-000000000001")
	assertMapValue(t, row, "status", "completed")
	assertMapValue(t, row, "portal", "demo")
	assertMapValue(t, row, "agent_role", "senior-coder")
	assertMapValue(t, row, "started_at", "2030-01-01T00:00:00.000Z")
	assertTableHeader(t, runMemoryAt(t, binary, root, explicit, "memory", "execution", "list"),
		"Trace Status Portal Agent Started")
	view := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "execution", "show", "00000000-0000-4000-8000-000000000001", "-o", "json"))
	assertMapValue(t, view, "request_id", "req-1")
	assertMapValue(t, view, "summary", "Updated the config writer.")
	assertMapValue(t, view, "completed_at", "2030-01-01T00:01:00.000Z")
	changes := memoryObject(t, view["changes"])
	modified := memoryList(t, changes["files_modified"])
	if len(modified) != 1 || modified[0] != "config.go" {
		t.Fatalf("changes = %+v", changes)
	}
}

func assertMemoryGlobalViews(t *testing.T, binary, root, explicit string) {
	t.Helper()
	view := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "global", "show", "-o", "json"))
	assertMapValue(t, view, "version", "1.0.0")
	assertMapValue(t, view, "updated_at", "2030-01-01T00:00:00.000Z")
	learnings := memoryList(t, view["learnings"])
	if len(learnings) != 1 {
		t.Fatalf("learnings = %+v", learnings)
	}
	learning := memoryObject(t, learnings[0])
	assertMapValue(t, learning, "id", "00000000-0000-4000-8000-000000000002")
	assertMapValue(t, learning, "status", "approved")
	listing := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "global", "learnings", "-o", "json"))
	if len(memoryList(t, listing["learnings"])) != 1 {
		t.Fatalf("learnings listing = %+v", listing)
	}
	stats := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "global", "stats", "-o", "json"))
	statistics := memoryObject(t, stats["statistics"])
	assertMapValue(t, statistics, "total_learnings", float64(1))
	assertMapValue(t, statistics, "last_activity", "2030-01-01T00:00:00.000Z")
}

func assertMemorySearchAndDelete(t *testing.T, binary, root, explicit string) {
	t.Helper()
	assertTableHeader(t, runMemoryAt(t, binary, root, explicit, "memory", "search", "config"),
		"Type Portal Title Score")
	const learningID = "00000000-0000-4000-8000-000000000002"
	search := memoryList(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "search", "config", "-o", "json"))
	foundLearning := false
	for _, item := range search {
		if memoryObject(t, item)["id"] == learningID {
			foundLearning = true
		}
	}
	if !foundLearning {
		t.Fatalf("search before delete = %+v", search)
	}
	deleted := memoryObject(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "delete", learningID, "--reason", "operator_requested", "-o", "json"))
	assertMapValue(t, deleted, "id", learningID)
	assertMapValue(t, deleted, "action", "remove")
	assertMapValue(t, deleted, "status", "deleted")
	rows := configJournalRows(t, root, "memory.learning.deleted")
	if len(rows) != 1 || rows[0].Target != learningID ||
		!strings.Contains(rows[0].Payload, `"reason":"operator_requested"`) ||
		strings.Contains(rows[0].Payload, "Settings live") {
		t.Fatalf("memory.learning.deleted rows = %+v", rows)
	}
	after := memoryList(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "search", "config", "-o", "json"))
	for _, item := range after {
		if memoryObject(t, item)["id"] == learningID {
			t.Fatalf("deleted learning returned: %+v", item)
		}
	}
	assertMemoryRebuild(t, binary, root, explicit)
	rebuilt := memoryList(t, runMemoryJSON(t, binary, root, explicit,
		"memory", "search", "config", "-o", "json"))
	for _, item := range rebuilt {
		if memoryObject(t, item)["id"] == learningID {
			t.Fatalf("deleted learning returned after rebuild: %+v", item)
		}
	}
}

//nolint:tparallel // The subtests share one disposable workspace and run in order.
func TestBuiltBinaryMemoryViewsMatchKept(t *testing.T) {
	t.Parallel()
	binary := buildBinary(t)
	root := t.TempDir()
	explicit := filepath.Join(root, "exa.toml")
	writeStartup(t, explicit, ".")
	copyMemoryTree(t, filepath.Join("..", "..", "internal", "platform", "memorystore", "testdata", "memory"),
		filepath.Join(root, "Memory"))
	t.Run("rebuild", func(t *testing.T) { assertMemoryRebuild(t, binary, root, explicit) })
	t.Run("project list", func(t *testing.T) { assertMemoryProjectList(t, binary, root, explicit) })
	t.Run("project show", func(t *testing.T) { assertMemoryProjectShow(t, binary, root, explicit) })
	t.Run("execution views", func(t *testing.T) { assertMemoryExecutionViews(t, binary, root, explicit) })
	t.Run("global views", func(t *testing.T) { assertMemoryGlobalViews(t, binary, root, explicit) })
	t.Run("search and delete", func(t *testing.T) { assertMemorySearchAndDelete(t, binary, root, explicit) })
}

func TestFixMemoryFailureCategoryMapsOKFInvalid(t *testing.T) {
	t.Parallel()
	got := memoryFailureCategory(t.Context(), fmt.Errorf("okf parse: %w", l1.ErrOKFInvalid))
	if got != memoryCategoryEntry {
		t.Fatalf("memoryFailureCategory(ErrOKFInvalid) = %q, want %q", got, memoryCategoryEntry)
	}
}
