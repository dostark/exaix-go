//go:build linux

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/attempt"
	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/platform"
	"github.com/dostark/exaix-go/internal/platform/workeripc"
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

func TestExecutionToolsMatchRecordedResults(t *testing.T) {
	root, dir := toolWorkRoot(t)
	assertCoreReadWriteResults(t, root, dir)
	assertRemainingToolResults(t, root, dir)
	assertCoreListAndDeleteResults(t, root, dir)
}

func assertRemainingToolResults(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	steps := []struct{ tool, params, want string }{
		{"search_text", `{"pattern":"ell"}`, `[{"file":"src/a.txt","line":1,"content":"hello"}]`},
		{
			"search_text", `{"pattern":"HELLO","path":"src","case_sensitive":false}`,
			`[{"file":"src/a.txt","line":1,"content":"hello"}]`,
		},
		{"grep", `{"query":"absent","path":"."}`, `[]`},
		{"search_files", `{"pattern":"**/*.txt"}`, `{"files":["src/a.txt"]}`},
		{"glob", `{"pattern":"*.txt","path":"src"}`, `{"files":["src/a.txt"]}`},
		{
			"copy_file", `{"source":"src/a.txt","destination":"docs/sub/b.txt"}`,
			`{"source":"src/a.txt","destination":"docs/sub/b.txt"}`,
		},
		{"patch_file", `{"path":"docs/sub/b.txt","search":"hello","replace":"bye"}`, `{"path":"docs/sub/b.txt"}`},
		{"read_file", `{"path":"docs/sub/b.txt"}`, `{"content":"bye\n"}`},
		{
			"move_file", `{"from":"docs/sub/b.txt","to":"new/dir/c.txt"}`,
			`{"from":"docs/sub/b.txt","to":"new/dir/c.txt"}`,
		},
		{"read_file", `{"path":"new/dir/c.txt"}`, `{"content":"bye\n"}`},
	}
	for _, step := range steps {
		requireToolData(t, runTool(t, root, toolCallJSON(t, step.tool, step.params)), step.want)
	}
	requireNoError(t, os.MkdirAll(filepath.Join(dir, "node_modules", "pkg"), 0o700))
	requireNoError(t, os.WriteFile(filepath.Join(dir, "node_modules", "pkg", "x.txt"), []byte("hello"), 0o600))
	requireToolData(t, runTool(t, root, toolCallJSON(t, "search_text", `{"pattern":"hello"}`)),
		`[{"file":"src/a.txt","line":1,"content":"hello"}]`)
	requireNoError(t, os.RemoveAll(filepath.Join(dir, "node_modules")))
	requireNoError(t, os.RemoveAll(filepath.Join(dir, "new")))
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
		assertTwoPathTraversalRefusals(t, root, path)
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

func assertTwoPathTraversalRefusals(t *testing.T, root *os.Root, path string) {
	t.Helper()
	calls := []l0.ProviderToolCall{
		toolCallObject(t, "move_file", map[string]any{"from": path, "to": "moved.txt"}),
		toolCallObject(t, "move_file", map[string]any{"from": "real.txt", "to": path, "overwrite": true}),
		toolCallObject(t, "copy_file", map[string]any{"source": path, "destination": "copied.txt"}),
		toolCallObject(t, "copy_file", map[string]any{"source": "real.txt", "destination": path, "overwrite": true}),
		toolCallObject(t, "patch_file", map[string]any{"path": path, "search": "a", "replace": "b"}),
	}
	if path != "" {
		calls = append(
			calls,
			toolCallObject(t, "search_text", map[string]any{"pattern": "secret", "path": path}),
			toolCallObject(t, "search_files", map[string]any{"pattern": "*", "path": path}),
		)
	}
	for _, call := range calls {
		if got := toolFailureText(t, runTool(t, root, call)); got != l0.ExecutionPathTraversalMessage {
			t.Fatalf("%s with %q error = %q, want %q", call.Name, path, got, l0.ExecutionPathTraversalMessage)
		}
	}
}

func assertCoreSymlinkRefusals(t *testing.T, root *os.Root) {
	t.Helper()
	type toolCase struct {
		name   string
		params map[string]any
	}
	symlinkCalls := append(make([]toolCase, 0, 32), []toolCase{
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
		{"search_text", map[string]any{"pattern": "secret", "path": "link-out"}},
		{"search_files", map[string]any{"pattern": "../*"}},
	}...)

	for _, name := range []string{"link-out", "link-in", "pipe", "link-out/x"} {
		for _, two := range []struct{ tool, source, target string }{
			{"move_file", "from", "to"}, {"copy_file", "source", "destination"},
		} {
			symlinkCalls = append(
				symlinkCalls,
				toolCase{two.tool, map[string]any{two.source: name, two.target: "taken.txt"}},
				toolCase{two.tool, map[string]any{two.source: "real.txt", two.target: name, "overwrite": true}},
			)
		}
		symlinkCalls = append(
			symlinkCalls, toolCase{"patch_file", map[string]any{"path": name, "search": "real", "replace": "x"}},
		)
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
	for _, name := range []string{"taken.txt", "moved.txt", "copied.txt"} {
		if _, err := os.Lstat(filepath.Join(dir, name)); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("a refused call made %s: %v", name, err)
		}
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

func TestWriteToolsEnforceMaxFileBytes(t *testing.T) {
	root, dir := toolWorkRoot(t)
	atCap := strings.Repeat("a", int(attempt.DefaultExecutionMaxFileBytes))
	assertCoreCapPasses(t, root, dir, atCap)
	assertCoreCapRefusals(t, root, dir, atCap)
	assertPatchAndCopyCaps(t, root, dir)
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
		len(readData.Content) != coreToolMaxContentBytes {
		t.Fatalf("read at cap content = %d bytes, %v; want %d", len(readData.Content), unmarshalErr,
			coreToolMaxContentBytes)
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
	for _, tool := range []string{"run_command", "fetch_url", "git_info", "unknown_tool"} {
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
	t.Run("new nested directories", assertNewDirectoryModes)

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

func assertNewDirectoryModes(t *testing.T) {
	root, dir := toolWorkRoot(t)
	requireToolSuccess(t, runTool(t, root, toolCallObject(t, "write_file", map[string]any{
		"path": "outer/inner/file.txt", "content": "new",
	})))
	for _, name := range []string{"outer", "outer/inner"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		requireNoError(t, err)
		if info.Mode() != os.ModeDir|0o755 {
			t.Errorf("mode of %s = %v, want %v", name, info.Mode(), os.ModeDir|0o755)
		}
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

// assertPatchAndCopyCaps uses a small configured bound for the patch source, patch result and copy source.
func assertPatchAndCopyCaps(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	executor := newCoreToolExecutor(root)
	executor.maxFileBytes = 1024
	small, large := strings.Repeat("a", 1023)+"b", strings.Repeat("a", 1024)+"b"
	for name, content := range map[string]string{"small.txt": small, "large.txt": large, "target.txt": "old"} {
		requireNoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
	}
	run := func(tool string, params map[string]any) l0.ToolResult {
		return executeCoreTool(t.Context(), executor, toolCallObject(t, tool, params))
	}
	refusals := []struct {
		tool   string
		params map[string]any
		path   string
	}{
		{"write_file", map[string]any{"path": "target.txt", "content": large}, "target.txt"},
		{"patch_file", map[string]any{"path": "large.txt", "search": "b", "replace": ""}, "large.txt"},
		{"patch_file", map[string]any{"path": "small.txt", "search": "b", "replace": "bb"}, "small.txt"},
		{
			"copy_file",
			map[string]any{"source": "large.txt", "destination": "target.txt", "overwrite": true},
			"large.txt",
		},
		{"read_file", map[string]any{"path": "large.txt"}, "large.txt"},
	}
	for _, tc := range refusals {
		if got, want := toolFailureText(t, run(tc.tool, tc.params)), "File: "+tc.path+" too large"; got != want {
			t.Errorf("%s error = %q, want %q", tc.tool, got, want)
		}
	}
	requireFileContent(t, dir, "small.txt", small)
	requireFileContent(t, dir, "large.txt", large)
	requireFileContent(t, dir, "target.txt", "old")
	requireToolSuccess(t, run("patch_file", map[string]any{"path": "small.txt", "search": "b", "replace": "c"}))
	requireToolSuccess(t, run("copy_file", map[string]any{
		"source": "small.txt", "destination": "target.txt", "overwrite": true,
	}))
	requireFileContent(t, dir, "target.txt", strings.Repeat("a", 1023)+"c")
}

func requireFileContent(t *testing.T, dir, name, want string) {
	t.Helper()
	got, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil || string(got) != want {
		t.Fatalf("%s = %d bytes %.80q, %v; want %d bytes %.80q", name, len(got), got, err, len(want), want)
	}
}

func TestMoveCopyPatchBehaviorAndErrors(t *testing.T) {
	root, dir := toolWorkRoot(t)
	reset := func() {
		t.Helper()
		for name, content := range map[string]string{"a.txt": "one two, two", "b.txt": "other"} {
			requireNoError(t, os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600))
		}
	}
	reset()
	requireNoError(t, os.Mkdir(filepath.Join(dir, "sub"), 0o700))
	long := strings.Repeat("é", 60)
	refusals := []struct{ tool, params, want string }{
		{"move_file", `{"from":"a.txt","to":"b.txt"}`, "Destination file 'b.txt' already exists (overwrite=false)"},
		{
			"copy_file", `{"source":"a.txt","destination":"b.txt","overwrite":false}`,
			"Destination file 'b.txt' already exists (overwrite=false)",
		},
		{"move_file", `{"from":"sub","to":"moved"}`, "Failed to move file: directory"},
		{"copy_file", `{"source":"sub","destination":"copied"}`, l0.ExecutionPathAccessDeniedMessage},
		{"copy_file", `{"source":"none.txt","destination":"c.txt"}`, "File: none.txt not found"},
		{"move_file", `{"from":"a.txt","to":"sub","overwrite":true}`, l0.ExecutionPathAccessDeniedMessage},
		{"move_file", `{"from":"a.txt","to":"c.txt","overwrite":"yes"}`, "overwrite must be a boolean"},
		{
			"write_file", `{"file_path":"a.txt","filepath":"b.txt","content":"x"}`,
			"ambiguous parameter aliases in one call",
		},
		{"patch_file", `{"path":"none.txt","search":"a","replace":"b"}`, "File: none.txt not found"},
		{
			"patch_file", `{"path":"a.txt","search":"three","replace":"b"}`,
			"Search string not found in file: three...",
		},
		{"patch_file", `{"path":"a.txt","search":"","replace":"b"}`, "Search string not found in file: ..."},
		{
			"patch_file", `{"path":"a.txt","search":"two","replace":"b"}`,
			"Search string matches 2 times in file (ambiguous — must match exactly once): two...",
		},
		{
			"patch_file", `{"path":"a.txt","search":"` + long + `","replace":""}`,
			"Search string not found in file: " + strings.Repeat("é", 50) + "...",
		},
	}
	for _, tc := range refusals {
		if got := toolFailureText(t, runTool(t, root, toolCallJSON(t, tc.tool, tc.params))); got != tc.want {
			t.Errorf("%s(%s) error = %q, want %q", tc.tool, tc.params, got, tc.want)
		}
	}
	requireFileContent(t, dir, "a.txt", "one two, two")
	requireFileContent(t, dir, "b.txt", "other")
	assertDirectoryEntries(t, dir, "a.txt", "b.txt", "sub")

	requireToolSuccess(t, runTool(t, root, toolCallJSON(t, "patch_file",
		`{"path":"a.txt","search":"one","replace":"$1 \\1 $&"}`)))
	requireFileContent(t, dir, "a.txt", `$1 \1 $& two, two`)
	requireToolSuccess(t, runTool(t, root, toolCallJSON(t, "copy_file",
		`{"source":"a.txt","destination":"b.txt","overwrite":true}`)))
	requireFileContent(t, dir, "b.txt", `$1 \1 $& two, two`)
	reset()
	requireToolSuccess(t, runTool(t, root, toolCallJSON(t, "move_file",
		`{"from":"a.txt","to":"b.txt","overwrite":true}`)))
	requireFileContent(t, dir, "b.txt", "one two, two")
	repeated := runTool(t, root, toolCallJSON(t, "move_file", `{"from":"a.txt","to":"b.txt","overwrite":true}`))
	if got := toolFailureText(t, repeated); got != "File: a.txt not found" {
		t.Errorf("second move error = %q", got)
	}
	requireFileContent(t, dir, "b.txt", "one two, two")
	assertDirectoryEntries(t, dir, "b.txt", "sub")
	assertMoveCopyModes(t, root, dir)
	assertFailedCopyLeavesNothing(t, root, dir)
}

func assertDirectoryEntries(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	requireNoError(t, err)
	names := make([]string, len(entries))
	for index, entry := range entries {
		names[index] = entry.Name()
	}
	if !slices.Equal(names, want) {
		t.Fatalf("directory entries = %q, want %q", names, want)
	}
}

func assertMoveCopyModes(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	writeCoreModeFile(t, dir, "run.sh", 0o755)
	writeCoreModeFile(t, dir, "plain.sh", 0o644)
	calls := []struct{ tool, params string }{
		{"copy_file", `{"source":"run.sh","destination":"plain.sh","overwrite":true}`},
		{"patch_file", `{"path":"plain.sh","search":"/bin/sh","replace":"/bin/bash"}`},
		{"move_file", `{"from":"run.sh","to":"bin/run.sh"}`},
	}
	for _, call := range calls {
		requireToolSuccess(t, runTool(t, root, toolCallJSON(t, call.tool, call.params)))
	}
	for _, name := range []string{"plain.sh", "bin/run.sh"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		requireNoError(t, err)
		if info.Mode() != 0o755 {
			t.Errorf("%s mode = %v, want 0755", name, info.Mode())
		}
	}
	requireNoError(t, os.RemoveAll(filepath.Join(dir, "bin")))
	requireNoError(t, os.Remove(filepath.Join(dir, "plain.sh")))
}

func assertFailedCopyLeavesNothing(t *testing.T, root *os.Root, dir string) {
	t.Helper()
	executor := newCoreToolExecutor(root)
	broken := errors.New("broken source")
	err := executor.replaceFile(t.Context(), "b.txt", coreToolFileMode, func(file io.Writer) error {
		_, writeErr := file.Write([]byte("partial"))
		requireNoError(t, writeErr)
		return broken
	})
	if !errors.Is(err, broken) {
		t.Fatalf("replaceFile error = %v, want the fill error", err)
	}
	requireFileContent(t, dir, "b.txt", "one two, two")
	assertDirectoryEntries(t, dir, "b.txt", "sub")
}

func TestTwoPathConfirmation(t *testing.T) {
	root, dir := toolWorkRoot(t)
	for _, name := range []string{"a.txt", "b.txt", "c.txt"} {
		requireNoError(t, os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600))
	}
	executor := newCoreToolExecutorWithActions(root, []attempt.ExecutionAction{
		{Tool: "mv", Params: json.RawMessage(`{"source":"a.txt","destination":"moved.txt"}`)},
		{Tool: "copy_file", Params: json.RawMessage(`{"source":"b.txt","destination":"c.txt"}`)},
		{Tool: "patch_file", Params: json.RawMessage(`{"path":"b.txt","search":"b","replace":"x"}`)},
		{Tool: "write_file", Params: json.RawMessage(`{"file_path":"b.txt","filepath":"c.txt","content":"x"}`)},
	})
	run := func(tool, params string) l0.ToolResult {
		return executeCoreTool(t.Context(), executor, toolCallJSON(t, tool, params))
	}
	refused := []struct{ tool, params string }{
		{"move_file", `{"from":"moved.txt","to":"a.txt"}`},
		{"move_file", `{"from":"a.txt","to":"other.txt"}`},
		{"move_file", `{"from":"b.txt","to":"moved.txt"}`},
		{"copy_file", `{"source":"b.txt","destination":"c.txt","overwrite":true}`},
		{"copy_file", `{"source":"a.txt","destination":"moved.txt"}`},
		{"write_file", `{"path":"b.txt","content":"x"}`},
	}
	for _, tc := range refused {
		want := "Tool '" + tc.tool + "' call denied: confirmation_required"
		if got := toolFailureText(t, run(tc.tool, tc.params)); got != want {
			t.Errorf("%s(%s) error = %q, want %q", tc.tool, tc.params, got, want)
		}
	}
	want := []attempt.RefusedCall{
		{Tool: "move_file", Path: "a.txt"},
		{Tool: "move_file", Path: "other.txt"},
		{Tool: "move_file", Path: "moved.txt"},
		{Tool: "copy_file", Path: "c.txt"},
		{Tool: "copy_file", Path: "moved.txt"},
		{Tool: "write_file", Path: "b.txt"},
	}
	if got := executor.RefusedCalls(); !slices.Equal(got, want) {
		t.Errorf("refused calls = %+v, want %+v", got, want)
	}
	assertDirectoryEntries(t, dir, "a.txt", "b.txt", "c.txt")
	requireToolSuccess(t, run("move_file", `{"from":"a.txt","to":"moved.txt","overwrite":false}`))
	requireToolSuccess(t, run("edit", `{"path":"b.txt","old_string":"b.txt","new_string":"patched"}`))
	requireFileContent(t, dir, "moved.txt", "a.txt")
	requireFileContent(t, dir, "b.txt", "patched")
}

const (
	workerMemoryChildEnv = "EXAIX_TEST_WORKER_MEMORY_DIR"
	workerMemoryMaxFile  = 32 << 20
	workerMemoryLimitKiB = 256 << 10
)

// TestExecutionToolsStayInsideWorkerMemory runs the largest permitted calls in a child process and reads the
// peak resident memory that the child reports. The container limit of a worker is 256 MiB.
func TestExecutionToolsStayInsideWorkerMemory(t *testing.T) {
	if dir := os.Getenv(workerMemoryChildEnv); dir != "" {
		runWorkerMemoryChild(t, dir)
		return
	}
	if raceBuild {
		t.Skip("the race detector multiplies the memory of the process")
	}
	dir := t.TempDir()
	control := bytes.Repeat([]byte{1}, workerMemoryMaxFile-1)
	requireNoError(t, os.WriteFile(filepath.Join(dir, "control.bin"), append(control, 'x'), 0o600))
	requireNoError(t, os.WriteFile(filepath.Join(dir, "lines.txt"), bytes.Repeat([]byte("\n"), 8<<20), 0o600))
	writeLongPathTree(t, filepath.Join(dir, "long"))
	requireNoError(t, os.WriteFile(filepath.Join(dir, "wide.txt"), bytes.Repeat([]byte("😀"), 8<<20), 0o600))
	child := exec.CommandContext(
		t.Context(), os.Args[0], "-test.run=^TestExecutionToolsStayInsideWorkerMemory$", "-test.v",
	)
	child.Env = append(os.Environ(), workerMemoryChildEnv+"="+dir)
	output, err := child.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, output)
	}
	_, text, found := strings.Cut(string(output), "VmHWM:")
	if !found {
		t.Fatalf("child printed no peak memory:\n%s", output)
	}
	peak, err := strconv.Atoi(strings.Fields(text)[0])
	requireNoError(t, err)
	t.Logf("peak resident memory: %d KiB", peak)
	if peak >= workerMemoryLimitKiB {
		t.Fatalf("peak resident memory = %d KiB, want below %d", peak, workerMemoryLimitKiB)
	}
}

// TestFixReactLoopHistoryStaysBounded gives the loop 100 replies of 1 MB. The first kind has a long thought. The
// second kind has a short thought, which must not keep the text of its reply. The live heap must stay small.
func TestFixReactLoopHistoryStaysBounded(t *testing.T) {
	const turns, replyBytes, limit = 100, 1_000_000, 8 << 20
	const action = "\n```toml\n[[actions]]\ntool = \"list_directory\"\n[actions.params]\npath = \".\"\n```\n"
	for name, reply := range map[string]func(padding string) string{
		"long thought": func(padding string) string { return "THOUGHT: " + padding + action },
		"long reply":   func(padding string) string { return "THOUGHT: short" + action + padding },
	} {
		t.Run(name, func(t *testing.T) {
			root, err := os.OpenRoot(t.TempDir())
			requireNoError(t, err)
			defer func() { _ = root.Close() }()
			task := execTestTask()
			task.HistoryMaxRunes = 23040
			loop := &reactLoop{
				ctx: t.Context(), task: task, executor: newCoreToolExecutor(root), written: map[string]struct{}{},
			}
			heap := func() uint64 {
				runtime.GC()
				var stats runtime.MemStats
				runtime.ReadMemStats(&stats)
				return stats.HeapAlloc
			}
			before := heap()
			for turn := range turns {
				content := reply(strings.Repeat("a", replyBytes))
				if result, done := loop.handleResponse(turn+1, l0.ProviderRoundResponse{Content: content}); done {
					t.Fatalf("turn %d ended the loop: %+v", turn+1, result)
				}
			}
			if after := heap(); after > before+limit {
				t.Fatalf("live heap grew by %d bytes, want at most %d", after-before, limit)
			}
			if _, err = l0.BuildExecutionPrompt(executionPromptInput(task, loop.history)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// writeLongPathTree makes almost as many files as one search visits. Each path has about 1.2 KB, and JSON
// doubles each quotation mark of a name.
func writeLongPathTree(t *testing.T, dir string) {
	t.Helper()
	const directories, files, nameBytes = 19, 1000, 240
	for range 3 {
		dir = filepath.Join(dir, strings.Repeat(`"`, nameBytes))
	}
	for index := range directories {
		leafDir := filepath.Join(dir, fmt.Sprintf("%02d", index)+strings.Repeat(`"`, nameBytes))
		requireNoError(t, os.MkdirAll(leafDir, 0o700))
		for file := range files {
			name := fmt.Sprintf("%04d", file) + strings.Repeat(`"`, nameBytes)
			requireNoError(t, os.WriteFile(filepath.Join(leafDir, name), nil, 0o600))
		}
	}
}

func runWorkerMemoryChild(t *testing.T, dir string) {
	t.Helper()
	limitWorkerMemory()
	root, err := os.OpenRoot(dir)
	requireNoError(t, err)
	defer func() { _ = root.Close() }()
	// The worker holds the task for the whole attempt, so the largest task is live during the calls.
	task := execTestTask()
	params, err := json.Marshal(map[string]string{
		"path": "a.txt", "content": strings.Repeat("a", int(attempt.MaxStepTaskBytes)-(8<<10)),
	})
	requireNoError(t, err)
	task.Actions = []attempt.ExecutionAction{{Tool: "write_file", Params: params}}
	task.ToolResultHistoryMaxChars, task.MaxTokens, task.HistoryMaxRunes = 100000, 100000, 0
	raw, err := attempt.EncodeExecutionTask(task)
	requireNoError(t, err)
	task, err = attempt.DecodeExecutionTask(raw)
	requireNoError(t, err)
	executor := newCoreToolExecutorWithActions(root, task.Actions)
	executor.enforceHITL = false
	executor.maxFileBytes = workerMemoryMaxFile
	for _, call := range []l0.ProviderToolCall{
		toolCallJSON(t, "read_file", `{"path":"control.bin"}`),
		toolCallJSON(t, "patch_file", `{"path":"control.bin","search":"x","replace":"y"}`),
		toolCallJSON(t, "copy_file", `{"source":"control.bin","destination":"copy.bin"}`),
		toolCallJSON(t, "search_text", `{"pattern":"^$","path":"."}`),
		// This is the pattern of at most 512 bytes that uses the most memory of those measured.
		toolCallJSON(t, "search_text", `{"pattern":"(`+strings.Repeat("()?", 168)+`){1000}","path":"."}`),
	} {
		requireToolSuccess(t, executeCoreTool(t.Context(), executor, call))
	}
	search := toolCallJSON(t, "search_files", `{"pattern":"**","path":"long"}`)
	loop := &reactLoop{ctx: t.Context(), executor: executor, task: task}
	if ok, failure := loop.executeActions([]l0.ReactAction{{Tool: search.Name, Params: search.Input}}); !ok {
		t.Fatalf("search_files failed: %+v", failure)
	}
	runLargestTurns(t, loop)
	runHostileActionBlocks(t, loop)
	runLargestNativeTurns(t, loop)
	status, err := os.ReadFile("/proc/self/status")
	requireNoError(t, err)
	_, peak, _ := strings.Cut(string(status), "VmHWM:")
	line, _, _ := strings.Cut(peak, "\n")
	fmt.Println("VmHWM:" + line)
	runtime.KeepAlive(task)
}

// runLargestTurns gives the loop the largest replies that the channel permits. Each reply reads a file of
// four-byte runes, and the next prompt shows one result line of the largest size.
func runLargestTurns(t *testing.T, loop *reactLoop) {
	t.Helper()
	const action = "\n```toml\n[[actions]]\ntool = \"read_file\"\n[actions.params]\npath = \"wide.txt\"\n```\n"
	loop.written = map[string]struct{}{}
	for turn := 1; turn <= 5; turn++ {
		reply := "THOUGHT: " + strings.Repeat("a", workeripc.MaxExecutionResponseBytes-(4<<10)) + action
		raw, err := workeripc.EncodeExecutionResponse(l0.ProviderRoundResponse{Model: "m", Content: reply})
		requireNoError(t, err)
		round, err := workeripc.DecodeExecutionResponse(raw)
		requireNoError(t, err)
		if result, done := loop.handleResponse(turn, round); done {
			t.Fatalf("turn %d ended the loop: %+v", turn, result)
		}
		prompt, err := l0.BuildExecutionPrompt(executionPromptInput(loop.task, loop.history))
		requireNoError(t, err)
		if len(prompt) < leaf.MaxPlanningPromptBytes-utf8.UTFMax || !strings.Contains(prompt, "HISTORY:\n😀") {
			t.Fatalf("prompt %d has %d bytes and no end of the result line", turn, len(prompt))
		}
		_, err = workeripc.EncodeExecutionRequest(l0.ProviderRoundRequest{Prompt: prompt, CallIndex: turn})
		requireNoError(t, err)
	}
}

// runHostileActionBlocks gives the loop replies of almost 1 MiB. One block has very many keys or values, and
// the next block reads and patches the largest file.
func runHostileActionBlocks(t *testing.T, loop *reactLoop) {
	t.Helper()
	const size = workeripc.MaxExecutionResponseBytes - (4 << 10)
	fill := func(unit string) string { return strings.Repeat(unit, size/len(unit)) }
	tables := "[" + strings.Repeat("{a=1},", 9000) + "],"
	marks := []string{"x", "y"}
	for turn, hostile := range []string{
		fill("a.") + "a=1", "[" + fill("a.") + "a]", "x=[" + fill(tables) + "]",
	} {
		reply := "```toml\n" + hostile + "\n```\n```toml\n" +
			"[[actions]]\ntool = \"read_file\"\n[actions.params]\npath = \"control.bin\"\n" +
			"[[actions]]\ntool = \"patch_file\"\n[actions.params]\npath = \"control.bin\"\n" +
			fmt.Sprintf("search = %q\nreplace = %q\n```\n", marks[(turn+1)%2], marks[turn%2])
		raw, err := workeripc.EncodeExecutionResponse(l0.ProviderRoundResponse{Model: "m", Content: reply})
		requireNoError(t, err)
		round, err := workeripc.DecodeExecutionResponse(raw)
		requireNoError(t, err)
		calls := loop.toolCalls
		if result, done := loop.handleResponse(turn+1, round); done || loop.toolCalls != calls+2 {
			t.Fatalf("hostile reply %d: calls %d, done %t, result %+v", turn, loop.toolCalls-calls, done, result)
		}
	}
}

const (
	largestNativeCalls     = 64
	largestNativePermitted = 20
)

// largestNativeReply has 64 calls with the longest IDs and almost 1 MiB. The first 20 calls read and patch the
// largest file.
func largestNativeReply(t *testing.T) []byte {
	t.Helper()
	fill := strings.Repeat("a",
		(workeripc.MaxExecutionResponseBytes-(64<<10))/(largestNativeCalls-largestNativePermitted))
	round := l0.ProviderRoundResponse{Model: "m"}
	for index := range largestNativeCalls {
		name, params := "read_file", `{"path":"control.bin"}`
		switch {
		case index >= largestNativePermitted:
			name, params = "write_file", `{"path":"a.txt","content":"`+fill+`"}`
		case index%4 == 1:
			name, params = "patch_file", `{"path":"control.bin","search":"x","replace":"y"}`
		case index%4 == 3:
			name, params = "patch_file", `{"path":"control.bin","search":"y","replace":"x"}`
		}
		call := toolCallJSON(t, name, params)
		call.ID = fmt.Sprintf("%0*d", leaf.MaxToolCallIDBytes, index)
		round.ToolCalls = append(round.ToolCalls, call)
	}
	raw, err := workeripc.EncodeExecutionResponse(round)
	requireNoError(t, err)
	if len(raw) < workeripc.MaxExecutionResponseBytes-(64<<10) {
		t.Fatalf("native reply has %d bytes only", len(raw))
	}
	return raw
}

// runLargestNativeTurns gives the loop the largest native replies. After each one the loop makes the next request
// line with the largest prompt and one result for each call.
func runLargestNativeTurns(t *testing.T, loop *reactLoop) {
	t.Helper()
	loop.task.NativeReplay = attempt.NativeReplayGroupedRound
	loop.task.MaxCallsPerTurn, loop.socket = largestNativePermitted, "/nonexistent/worker.sock"
	raw := largestNativeReply(t)
	for turn := 1; turn <= 2; turn++ {
		round, err := workeripc.DecodeExecutionResponse(raw)
		requireNoError(t, err)
		if result, done := loop.handleResponse(turn, round); done {
			t.Fatalf("native turn %d ended the loop: %+v", turn, result)
		}
		size := 0
		for index, result := range loop.results {
			size += len(result.Content)
			if result.IsError != (index >= largestNativePermitted) {
				t.Fatalf("native result %d = %.200s, error %t", index, result.Content, result.IsError)
			}
		}
		if len(loop.results) != largestNativeCalls || size < largestNativePermitted/2*attempt.MaxToolResultBytes {
			t.Fatalf("native turn %d has %d results of %d bytes", turn, len(loop.results), size)
		}
		// The line is complete before the worker connects, so the missing socket is the first failure.
		_, failure := loop.requestTurn(turn + 1)
		if failure == nil || failure.Answer != agentExecuteExchangeFailed {
			t.Fatalf("native request %d = %+v, want a full line that has no channel", turn, failure)
		}
	}
}
