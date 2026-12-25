//go:build linux

package main

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/platform"
)

func toolWorkRoot(t *testing.T) (root *os.Root, dir string) {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root, err = os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root, dir
}

func toolCallObject(t *testing.T, name string, params map[string]any) l0.ProviderToolCall {
	t.Helper()
	raw, err := json.Marshal(params)
	if err != nil {
		t.Fatal(err)
	}
	var parsed l0.ToolParams
	if err = json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	return l0.ProviderToolCall{ID: "call-1", Name: name, Input: parsed}
}

func toolCallJSON(t *testing.T, name, params string) l0.ProviderToolCall {
	t.Helper()
	var parsed l0.ToolParams
	if err := json.Unmarshal([]byte(params), &parsed); err != nil {
		t.Fatal(err)
	}
	return l0.ProviderToolCall{ID: "call-1", Name: name, Input: parsed}
}

func runTool(t *testing.T, root *os.Root, call l0.ProviderToolCall) l0.ToolResult {
	t.Helper()
	executor := newCoreToolExecutor(root)
	return executeCoreTool(t.Context(), executor, call)
}

func toolFailureText(t *testing.T, result l0.ToolResult) string {
	t.Helper()
	if result.Success || result.Error == nil {
		t.Fatalf("result = %+v, want failure", result)
	}
	return *result.Error
}

func requireToolSuccess(t *testing.T, result l0.ToolResult) {
	t.Helper()
	if !result.Success || result.Error != nil {
		t.Fatalf("tool result = %+v, want success", result)
	}
}

func requireToolData(t *testing.T, result l0.ToolResult, want string) {
	t.Helper()
	requireToolSuccess(t, result)
	if string(result.Data) != want {
		t.Fatalf("data = %s, want %s", result.Data, want)
	}
}

func TestCoreToolsMatchRecordedResults(t *testing.T) {
	root, dir := toolWorkRoot(t)
	assertCoreReadWriteResults(t, root, dir)
	assertCoreListAndDeleteResults(t, root, dir)
}

func assertCoreReadWriteResults(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	write := runTool(t, root, toolCallObject(t, "write_file", map[string]any{
		"path": "src/a.txt", "content": "hello\n",
	}))
	requireToolData(t, write, `{"path":"src/a.txt"}`)
	if content, err := os.ReadFile(filepath.Join(dir, "src", "a.txt")); err != nil || string(content) != "hello\n" {
		t.Fatalf("written file = %q, %v", content, err)
	}
	read := runTool(t, root, toolCallJSON(t, "read_file", `{"path":"src/a.txt"}`))
	requireToolData(t, read, `{"content":"hello\n"}`)
	create := runTool(t, root, toolCallJSON(t, "create_directory", `{"path":"docs/sub"}`))
	requireToolData(t, create, `{"path":"docs/sub"}`)
	if info, err := os.Stat(filepath.Join(dir, "docs", "sub")); err != nil || !info.IsDir() {
		t.Fatalf("created directory = %v, %v", info, err)
	}
}

func assertCoreListAndDeleteResults(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	rootList := runTool(t, root, toolCallJSON(t, "list_directory", `{}`))
	requireToolData(t, rootList,
		`{"entries":[{"name":"docs","isDirectory":true},{"name":"src","isDirectory":true}]}`)
	subList := runTool(t, root, toolCallJSON(t, "list_directory", `{"path":"src"}`))
	requireToolData(t, subList, `{"entries":[{"name":"a.txt","isDirectory":false}]}`)
	remove := runTool(t, root, toolCallJSON(t, "delete_file", `{"path":"src/a.txt"}`))
	requireToolData(t, remove, `{"path":"src/a.txt"}`)
	if _, err := os.Lstat(filepath.Join(dir, "src", "a.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("deleted file still exists: %v", err)
	}
	encoded, err := json.Marshal(remove)
	if err != nil || !strings.Contains(string(encoded), `"success":true`) ||
		strings.Contains(string(encoded), `"error"`) {
		t.Fatalf("result envelope = %s, %v", encoded, err)
	}
}

func requireNoError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestCoreWriteToolsStayInsideWork(t *testing.T) {
	root, dir := toolWorkRoot(t)
	outsideFile := setupCoreWriteTargets(t, dir)
	assertCoreTraversalRefusals(t, root)
	assertCoreSymlinkRefusals(t, root)
	assertCoreFilesUnchanged(t, dir, outsideFile)
	assertNoCoreTempFiles(t, dir)
}

func setupCoreWriteTargets(t *testing.T, dir string) string {
	t.Helper()
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	requireNoError(t, err)
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	requireNoError(t, os.WriteFile(outsideFile, []byte("secret"), 0o600))
	requireNoError(t, os.WriteFile(filepath.Join(dir, "real.txt"), []byte("real"), 0o600))
	requireNoError(t, os.Symlink(outsideFile, filepath.Join(dir, "link-out")))
	requireNoError(t, os.Symlink("real.txt", filepath.Join(dir, "link-in")))
	requireNoError(t, syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600))
	return outsideFile
}

func assertCoreTraversalRefusals(t *testing.T, root *os.Root) {
	t.Helper()
	hostilePaths := []string{
		"..", "../outside.txt", "a/../b", "/etc/passwd", `a\b`, "a\x00b", ".git/config",
		".GIT/config", "git~1/config", "a/./b", "",
	}
	for _, path := range hostilePaths {
		for _, tool := range []string{"write_file", "create_directory", "delete_file"} {
			params := map[string]any{"path": path}
			if tool == "write_file" {
				params["content"] = "x"
			}
			result := runTool(t, root, toolCallObject(t, tool, params))
			if got := toolFailureText(t, result); got != l0.ExecutionPathTraversalMessage {
				t.Fatalf("%s(%q) error = %q, want %q", tool, path, got, l0.ExecutionPathTraversalMessage)
			}
		}
	}
}

func assertCoreSymlinkRefusals(t *testing.T, root *os.Root) {
	t.Helper()
	symlinkCalls := []struct {
		name   string
		params map[string]any
	}{
		{"write_file", map[string]any{"path": "link-out/x", "content": "x"}},
		{"write_file", map[string]any{"path": "link-in", "content": "x"}},
		{"create_directory", map[string]any{"path": "link-out"}},
		{"delete_file", map[string]any{"path": "link-out"}},
		{"delete_file", map[string]any{"path": "link-in"}},
		{"read_file", map[string]any{"path": "link-out"}},
		{"read_file", map[string]any{"path": "link-in"}},
		{"write_file", map[string]any{"path": "pipe", "content": "x"}},
		{"delete_file", map[string]any{"path": "pipe"}},
		{"read_file", map[string]any{"path": "pipe"}},
	}
	for _, call := range symlinkCalls {
		result := runTool(t, root, toolCallObject(t, call.name, call.params))
		if got := toolFailureText(t, result); got != l0.ExecutionPathAccessDeniedMessage {
			t.Fatalf("%s(%v) error = %q, want %q", call.name, call.params, got, l0.ExecutionPathAccessDeniedMessage)
		}
	}
}

func assertCoreFilesUnchanged(t *testing.T, dir, outsideFile string) {
	t.Helper()
	outside, readErr := os.ReadFile(outsideFile)
	if readErr != nil || string(outside) != "secret" {
		t.Fatalf("outside file changed to %q, %v", outside, readErr)
	}
	inside, readErr := os.ReadFile(filepath.Join(dir, "real.txt"))
	if readErr != nil || string(inside) != "real" {
		t.Fatalf("inside file changed to %q, %v", inside, readErr)
	}
}

func assertNoCoreTempFiles(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	if slices.ContainsFunc(names, func(name string) bool { return strings.HasPrefix(name, ".exaix-") }) {
		t.Fatalf("temporary write files remain: %q", names)
	}
}

func TestCoreToolsEnforceFileCap(t *testing.T) {
	root, dir := toolWorkRoot(t)
	atCap := strings.Repeat("a", int(attempt.DefaultExecutionMaxFileBytes))
	assertCoreCapPasses(t, root, dir, atCap)
	assertCoreCapRefusals(t, root, dir, atCap)
	assertNoCoreTempFiles(t, dir)
}

func assertCoreCapPasses(t *testing.T, root *os.Root, dir, atCap string) {
	t.Helper()
	result := runTool(t, root, toolCallObject(t, "write_file", map[string]any{
		"path": "at-cap.txt", "content": atCap,
	}))
	requireToolSuccess(t, result)
	info, err := os.Stat(filepath.Join(dir, "at-cap.txt"))
	if err != nil || info.Size() != int64(len(atCap)) {
		t.Fatalf("at-cap file size = %v, %v", info, err)
	}
	read := runTool(t, root, toolCallJSON(t, "read_file", `{"path":"at-cap.txt"}`))
	requireToolSuccess(t, read)
	var readData struct {
		Content string `json:"content"`
	}
	if unmarshalErr := json.Unmarshal(read.Data, &readData); unmarshalErr != nil ||
		len(readData.Content) != len(atCap) {
		t.Fatalf("read at cap content = %d bytes, %v", len(readData.Content), unmarshalErr)
	}
}

func assertCoreCapRefusals(t *testing.T, root *os.Root, dir, atCap string) {
	t.Helper()
	over := runTool(t, root, toolCallObject(t, "write_file", map[string]any{
		"path": "over.txt", "content": atCap + "b",
	}))
	if got := toolFailureText(t, over); got != "File: over.txt too large" {
		t.Fatalf("write over cap error = %q", got)
	}
	if _, err := os.Lstat(filepath.Join(dir, "over.txt")); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("over-cap write left a file: %v", err)
	}
	requireNoError(t, os.WriteFile(filepath.Join(dir, "existing.txt"), []byte("old"), 0o600))
	overExisting := runTool(t, root, toolCallObject(t, "write_file", map[string]any{
		"path": "existing.txt", "content": atCap + "b",
	}))
	if got := toolFailureText(t, overExisting); got != "File: existing.txt too large" {
		t.Fatalf("write existing over cap error = %q", got)
	}
	existing, err := os.ReadFile(filepath.Join(dir, "existing.txt"))
	if err != nil || string(existing) != "old" {
		t.Fatalf("existing file after refused write = %q, %v", existing, err)
	}
	requireNoError(t, os.WriteFile(filepath.Join(dir, "over-read.txt"), []byte(atCap+"b"), 0o600))
	overRead := runTool(t, root, toolCallJSON(t, "read_file", `{"path":"over-read.txt"}`))
	if got := toolFailureText(t, overRead); got != "File: over-read.txt too large" {
		t.Fatalf("read over cap error = %q", got)
	}
}

func TestCoreToolPathDenialsMatchPinnedRegistry(t *testing.T) {
	if l0.PathAccessDeniedMessage != "Access denied: path is outside allowed roots" {
		t.Fatalf("planning PathAccessDeniedMessage = %q", l0.PathAccessDeniedMessage)
	}
	if l0.ExecutionPathAccessDeniedMessage != "Access denied: path is outside the allowed directories" {
		t.Fatalf("core access denied message = %q", l0.ExecutionPathAccessDeniedMessage)
	}
	if l0.ExecutionPathTraversalMessage != "Access denied: Path traversal detected" {
		t.Fatalf("core traversal message = %q", l0.ExecutionPathTraversalMessage)
	}
	root, dir := toolWorkRoot(t)
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(outsideDir, "outside.txt")
	if err = os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outside, filepath.Join(dir, "escape")); err != nil {
		t.Fatal(err)
	}
	outsideResult := runTool(t, root, toolCallJSON(t, "read_file", `{"path":"escape"}`))
	if got := toolFailureText(t, outsideResult); got != l0.ExecutionPathAccessDeniedMessage {
		t.Fatalf("outside-root error = %q", got)
	}
	traversalResult := runTool(t, root, toolCallJSON(t, "read_file", `{"path":"../escape"}`))
	if got := toolFailureText(t, traversalResult); got != l0.ExecutionPathTraversalMessage {
		t.Fatalf("traversal error = %q", got)
	}
	for _, tool := range []string{
		"search_files", "search_text", "move_file", "copy_file", "patch_file", "run_command",
	} {
		result := runTool(t, root, toolCallJSON(t, tool, `{"path":"a.txt"}`))
		want := "Tool '" + tool + "' is not offered in execute-step"
		if got := toolFailureText(t, result); got != want {
			t.Fatalf("%s error = %q, want %q", tool, got, want)
		}
	}
	missing := runTool(t, root, toolCallJSON(t, "read_file", `{}`))
	if got := toolFailureText(t, missing); got != "read_file requires 'path' string param" {
		t.Fatalf("missing param error = %q", got)
	}
	assertCoreListDirectoryRefusals(t, root, dir)
}

func assertCoreListDirectoryRefusals(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	setupCoreListDirectoryFixture(t, dir)
	refusals := []struct {
		name   string
		params string
		want   string
	}{
		{"number path", `{"path":123}`, l0.ExecutionPathAccessDeniedMessage},
		{"array path", `{"path":[]}`, l0.ExecutionPathAccessDeniedMessage},
		{"object path", `{"path":{}}`, l0.ExecutionPathAccessDeniedMessage},
		{"boolean path", `{"path":true}`, l0.ExecutionPathAccessDeniedMessage},
		{"null path", `{"path":null}`, l0.ExecutionPathAccessDeniedMessage},
		{"duplicate path valid then null", `{"path":"sub","path":null}`, l0.ExecutionPathAccessDeniedMessage},
		{"duplicate path null then valid", `{"path":null,"path":"sub"}`, l0.ExecutionPathAccessDeniedMessage},
		{"duplicate path valid then valid", `{"path":"sub","path":"sub"}`, l0.ExecutionPathAccessDeniedMessage},
		{"traversal path", `{"path":"../escape"}`, l0.ExecutionPathTraversalMessage},
		{"absolute path", `{"path":"/etc"}`, l0.ExecutionPathTraversalMessage},
		{"symlink path", `{"path":"escape-dir"}`, l0.ExecutionPathAccessDeniedMessage},
		{"non-directory target", `{"path":"plain.txt"}`, l0.ExecutionPathAccessDeniedMessage},
	}
	for _, tc := range refusals {
		t.Run("list_directory "+tc.name, func(t *testing.T) {
			result := runTool(t, root, toolCallJSON(t, "list_directory", tc.params))
			if got := toolFailureText(t, result); got != tc.want {
				t.Fatalf("list_directory %s error = %q, want %q", tc.params, got, tc.want)
			}
			if len(result.Data) != 0 {
				t.Fatalf("list_directory %s returned data %q", tc.params, result.Data)
			}
		})
	}
	assertCoreListDirectoryDefaults(t, root)
}

func setupCoreListDirectoryFixture(t *testing.T, dir string) {
	t.Helper()
	outsideDir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(outsideDir, "secret"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.Symlink(outsideDir, filepath.Join(dir, "escape-dir")); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(dir, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "sub", "item.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, "plain.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertCoreListDirectoryDefaults(t *testing.T, root *os.Root) {
	t.Helper()
	for _, params := range []string{`{}`, `{"path":""}`, `{"path":"."}`} {
		t.Run("list_directory defaults for "+params, func(t *testing.T) {
			result := runTool(t, root, toolCallJSON(t, "list_directory", params))
			requireToolSuccess(t, result)
			if !strings.Contains(string(result.Data), `"entries":[`) {
				t.Fatalf("list_directory %s data = %q, want entries", params, result.Data)
			}
		})
	}
}

func TestCoreWriteToolsRefuseWrongKindTargets(t *testing.T) {
	root, dir := toolWorkRoot(t)
	requireNoError(t, os.WriteFile(filepath.Join(dir, "file.txt"), []byte("kept"), 0o600))
	requireNoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	calls := []struct {
		tool   string
		params map[string]any
	}{
		{"create_directory", map[string]any{"path": "file.txt"}},
		{"write_file", map[string]any{"path": "sub", "content": "x"}},
		{"delete_file", map[string]any{"path": "sub"}},
	}
	for _, call := range calls {
		result := runTool(t, root, toolCallObject(t, call.tool, call.params))
		if got := toolFailureText(t, result); got != l0.ExecutionPathAccessDeniedMessage {
			t.Errorf("%s(%v) error = %q, want %q", call.tool, call.params, got, l0.ExecutionPathAccessDeniedMessage)
		}
	}
	kept, err := os.ReadFile(filepath.Join(dir, "file.txt"))
	if err != nil || string(kept) != "kept" {
		t.Fatalf("file.txt = %q, %v, want kept", kept, err)
	}
}

func TestCoreWriteFileKeepsExecutableBit(t *testing.T) {
	// A strict umask proves that write_file sets each mode explicitly.
	previous := syscall.Umask(0o077)
	defer syscall.Umask(previous)

	t.Run("candidate tree", assertCoreWriteKeepsTreeModes)

	const special = os.ModeSetuid | os.ModeSetgid | os.ModeSticky
	cases := []struct {
		name string
		old  os.FileMode
		want os.FileMode
	}{
		{"owner bit only", 0o700, 0o755},
		{"group bit only", 0o654, 0o755},
		{"other bit only", 0o645, 0o755},
		{"no bit and private", 0o600, 0o644},
		{"group and other write", 0o666, 0o644},
		{"setuid executable", os.ModeSetuid | 0o755, 0o755},
		{"setgid executable", os.ModeSetgid | 0o755, 0o755},
		{"sticky executable", os.ModeSticky | 0o755, 0o755},
		{"special bits without an executable bit", special | 0o644, 0o644},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root, dir := toolWorkRoot(t)
			writeCoreModeFile(t, dir, "file.sh", tc.old)
			requireToolSuccess(t, runTool(t, root, toolCallObject(t, "write_file", map[string]any{
				"path": "file.sh", "content": "new",
			})))
			info, err := os.Lstat(filepath.Join(dir, "file.sh"))
			requireNoError(t, err)
			if info.Mode() != tc.want {
				t.Fatalf("mode after rewrite = %v, want %v", info.Mode(), tc.want)
			}
		})
	}
}

// assertCoreWriteKeepsTreeModes compares the trees that the daemon walks before and after the writes.
func assertCoreWriteKeepsTreeModes(t *testing.T) {
	root, dir := toolWorkRoot(t)
	writeCoreModeFile(t, dir, "run.sh", 0o755)
	writeCoreModeFile(t, dir, "plain.txt", 0o644)
	base, err := platform.WalkWorkTree(t.Context(), root, l0.GitObjectFormatSHA1)
	requireNoError(t, err)

	paths := []string{"bin/new.sh", "plain.txt", "run.sh"}
	for _, path := range paths {
		requireToolSuccess(t, runTool(t, root, toolCallObject(t, "write_file", map[string]any{
			"path": path, "content": "#!/bin/sh\nexit 1\n",
		})))
	}

	after, err := platform.WalkWorkTree(t.Context(), root, l0.GitObjectFormatSHA1)
	requireNoError(t, err)
	changes, err := l0.DiffTrees(base, after)
	requireNoError(t, err)
	want := []l0.TreeChange{
		{Path: "bin/new.sh", Op: l0.TreeChangeCreate, Mode: 0o100644},
		{Path: "plain.txt", Op: l0.TreeChangeModify, Mode: 0o100644, OldMode: 0o100644},
		{Path: "run.sh", Op: l0.TreeChangeModify, Mode: 0o100755, OldMode: 0o100755},
	}
	if !slices.Equal(changes, want) {
		t.Errorf("tree changes = %+v, want %+v", changes, want)
	}
	decision := l0.CheckStepScope(l0.StepScope{Paths: paths}, changes)
	if len(decision.ExecutableChanges) != 0 || len(decision.Outside) != 0 {
		t.Errorf("scope decision = %+v, want no executable or outside change", decision)
	}
}

func writeCoreModeFile(t *testing.T, dir, name string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, name)
	requireNoError(t, os.WriteFile(path, []byte("#!/bin/sh\n"), 0o600))
	requireNoError(t, os.Chmod(path, mode))
	info, err := os.Lstat(path)
	requireNoError(t, err)
	if info.Mode() != mode {
		t.Fatalf("fixture mode = %v, want %v", info.Mode(), mode)
	}
}

// TestCoreWriteFileRefusesTargetSwap covers a target that changes after the first check of the path.
func TestCoreWriteFileRefusesTargetSwap(t *testing.T) {
	root, dir := toolWorkRoot(t)
	outsideFile := setupCoreWriteTargets(t, dir)
	requireNoError(t, os.Chmod(outsideFile, 0o700))
	requireNoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	executor := newCoreToolExecutor(root)
	for _, name := range []string{"link-out", "link-in", "pipe", "sub"} {
		before, err := root.Lstat(name)
		requireNoError(t, err)
		if err = executor.writeFileAtomic(t.Context(), name, []byte("x")); err == nil {
			t.Errorf("writeFileAtomic(%q) succeeded, want refusal", name)
		}
		after, err := root.Lstat(name)
		requireNoError(t, err)
		if !os.SameFile(before, after) {
			t.Errorf("%s was replaced", name)
		}
	}
	assertCoreFilesUnchanged(t, dir, outsideFile)
	assertNoCoreTempFiles(t, dir)
}
