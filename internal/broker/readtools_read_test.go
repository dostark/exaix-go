package broker

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
)

//go:embed testdata/read_tools.json
var readToolsFixtureJSON []byte

const (
	portalTreeRoot = "portal"
	readFileTool   = "read_file"
	listDirTool    = "list_directory"
	searchTextTool = "search_text"
)

// portalTree builds the recorded portal fixtures in memory so the Go repository stays free of
// TypeScript source files and dependency-tree directories.
func portalTree() fs.FS {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	return fstest.MapFS{
		"portal/docs/readme.md":              file("# Fixture Docs\nalpha beta\n"),
		"portal/node_modules/pkg/ignored.ts": file("export const alpha = 999;\n"),
		"portal/src/alpha.ts":                file("export const alpha = 1;\nexport const beta = 2;\n"),
		"portal/src/bad_utf8.txt":            file("hi\xff\xfe\n"),
		"portal/src/beta.js":                 file("export const beta = 'hello';\n"),
		"portal/src/nested/gamma.ts":         file("export const gamma = alpha + beta;\n"),
	}
}

type fixtureToolResult struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data,omitzero"`
	Error   *string         `json:"error,omitzero"`
}

type readToolsFixtureCase struct {
	ID     string            `json:"id"`
	Tool   string            `json:"tool"`
	Params json.RawMessage   `json:"params"`
	Result fixtureToolResult `json:"result"`
}

type readToolsFixture struct {
	ToolCalls []readToolsFixtureCase `json:"tool_calls"`
}

func loadReadToolsFixture(t *testing.T) readToolsFixture {
	t.Helper()
	var fixture readToolsFixture
	if err := json.Unmarshal(readToolsFixtureJSON, &fixture); err != nil {
		t.Fatalf("decode read_tools.json: %v", err)
	}
	if len(fixture.ToolCalls) == 0 {
		t.Fatal("read_tools fixture has no tool calls")
	}
	return fixture
}

type treeFS struct {
	source fs.FS
	root   string
}

func (f treeFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(f.source, f.root+"/"+name)
	if err != nil {
		return nil, err
	}
	if limit > 0 && len(data) > limit {
		data = data[:limit]
	}
	return data, nil
}

func (f treeFS) List(ctx context.Context, dir string) ([]PortalEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	path := f.root
	if dir != "." && dir != "" {
		path += "/" + dir
	}
	items, err := fs.ReadDir(f.source, path)
	if err != nil {
		return nil, err
	}
	entries := make([]PortalEntry, 0, len(items))
	for _, item := range items {
		entries = append(entries, PortalEntry{Name: item.Name(), IsDir: item.IsDir()})
	}
	return entries, nil
}

type overrideFS struct {
	base  PortalFS
	name  string
	bytes []byte
}

func (f overrideFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	if name == f.name {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return append([]byte(nil), f.bytes...), nil
	}
	return f.base.Read(ctx, name, limit)
}

func (f overrideFS) List(ctx context.Context, dir string) ([]PortalEntry, error) {
	return f.base.List(ctx, dir)
}

func executeFixtureCase(
	t *testing.T, fsys PortalFS, tc readToolsFixtureCase, limits ToolLimits,
) l0.ToolCallResult {
	t.Helper()
	var params l0.ToolParams
	if err := json.Unmarshal(tc.Params, &params); err != nil {
		t.Fatalf("decode %s params: %v", tc.ID, err)
	}
	call := l0.ProviderToolCall{ID: tc.ID, Name: tc.Tool, Input: params}
	return ExecuteTool(t.Context(), fsys, call, limits)
}

func assertToolResultMatches(t *testing.T, id string, got l0.ToolCallResult, want fixtureToolResult) {
	t.Helper()
	if got.ID != id || got.Success != want.Success {
		t.Fatalf("%s: result id=%q success=%t, want id=%q success=%t",
			id, got.ID, got.Success, id, want.Success)
	}
	if (got.Error == nil) != (want.Error == nil) ||
		(got.Error != nil && *got.Error != *want.Error) {
		t.Fatalf("%s: error = %v, want %v", id, got.Error, want.Error)
	}
	var gotData, wantData any
	if err := json.Unmarshal(got.Data, &gotData); err != nil {
		t.Fatalf("%s: decode got data %s: %v", id, got.Data, err)
	}
	if err := json.Unmarshal(want.Data, &wantData); err != nil {
		t.Fatalf("%s: decode want data %s: %v", id, want.Data, err)
	}
	if !reflect.DeepEqual(gotData, wantData) {
		t.Fatalf("%s: data = %s, want %s", id, got.Data, want.Data)
	}
}

func TestReadToolsMatchReference(t *testing.T) {
	fixture := loadReadToolsFixture(t)
	fsys := treeFS{source: portalTree(), root: portalTreeRoot}
	limits := ToolLimits{MaxResultBytes: 1 << 20, CallDeadline: 5 * time.Second}
	matched := 0
	for _, tc := range fixture.ToolCalls {
		if tc.Tool != readFileTool && tc.Tool != listDirTool {
			continue
		}
		matched++
		t.Run(tc.ID, func(t *testing.T) {
			got := executeFixtureCase(t, fsys, tc, limits)
			assertToolResultMatches(t, tc.ID, got, tc.Result)
		})
	}
	if matched < 4 {
		t.Fatalf("matched %d read_file/list_directory cases, want at least 4", matched)
	}
}

func TestReadToolsReplaceInvalidUTF8(t *testing.T) {
	fixture := loadReadToolsFixture(t)
	var invalid readToolsFixtureCase
	for _, tc := range fixture.ToolCalls {
		if tc.ID == "read_invalid_utf8" {
			invalid = tc
		}
	}
	if invalid.ID == "" {
		t.Fatal("fixture lacks the read_invalid_utf8 case")
	}
	fsys := treeFS{source: portalTree(), root: portalTreeRoot}
	got := executeFixtureCase(t, fsys, invalid, ToolLimits{MaxResultBytes: 1 << 20})
	assertToolResultMatches(t, invalid.ID, got, invalid.Result)
	var decoded struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(got.Data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Content != "hi\ufffd\ufffd\n" {
		t.Fatalf("invalid UTF-8 content = %q, want two replacements", decoded.Content)
	}

	t.Run("oversized content is truncated to the result limit", func(t *testing.T) {
		checkOversizedTruncation(t, fsys)
	})
}

func checkOversizedTruncation(t *testing.T, base PortalFS) {
	t.Helper()
	big := strings.Repeat("a", 500)
	fsys := overrideFS{base: base, name: "big.txt", bytes: []byte(big)}
	var params l0.ToolParams
	if err := json.Unmarshal([]byte(`{"path":"big.txt"}`), &params); err != nil {
		t.Fatal(err)
	}
	call := l0.ProviderToolCall{ID: "big", Name: readFileTool, Input: params}
	result := ExecuteTool(t.Context(), fsys, call, ToolLimits{MaxResultBytes: 64})
	if !result.Success || result.Error != nil {
		t.Fatalf("oversized read failed: %+v", result)
	}
	if len(result.Data) > 64 {
		t.Fatalf("result bytes = %d, want at most 64", len(result.Data))
	}
	var decoded struct {
		Content string `json:"content"`
	}
	if err := json.Unmarshal(result.Data, &decoded); err != nil {
		t.Fatalf("oversized result is not valid JSON: %v (%s)", err, result.Data)
	}
	if decoded.Content == "" || len(decoded.Content) >= len(big) || !strings.HasPrefix(big, decoded.Content) {
		t.Fatalf("content was not truncated to a prefix: %q", decoded.Content)
	}
}

// boundedFS serves one file and refuses it over the read limit, as a leased file system does.
type boundedFS struct {
	name  string
	bytes []byte
}

func (f boundedFS) Read(_ context.Context, name string, limit int) ([]byte, error) {
	switch {
	case name != f.name:
		return nil, &ReadError{Reason: ReasonFileMissing}
	case len(f.bytes) > limit:
		return nil, &ReadError{Reason: ReasonFileTooLarge}
	default:
		return f.bytes, nil
	}
}

func (f boundedFS) List(context.Context, string) ([]PortalEntry, error) {
	return []PortalEntry{{Name: f.name}}, nil
}

func boundedCall(t *testing.T, tool, params string) l0.ProviderToolCall {
	t.Helper()
	call := l0.ProviderToolCall{ID: "bounded", Name: tool}
	if err := json.Unmarshal([]byte(params), &call.Input); err != nil {
		t.Fatal(err)
	}
	return call
}

func TestReadFileRefusesOverConfiguredCap(t *testing.T) {
	const mib = 1 << 20
	fsys := boundedFS{name: "big.txt", bytes: bytes.Repeat([]byte("é"), 5*mib)}
	call := boundedCall(t, readFileTool, `{"path":"big.txt"}`)
	read := func(limits ToolLimits) l0.ToolCallResult { return ExecuteTool(t.Context(), fsys, call, limits) }

	for name, limits := range map[string]ToolLimits{"4 MiB": {MaxFileBytes: 4 * mib}, "zero": {}} {
		result := read(limits)
		if result.Success || result.Error == nil || *result.Error != "File: big.txt too large" {
			t.Errorf("%s result success = %v, error = %v", name, result.Success, result.Error)
		}
	}
	for name, tt := range map[string]struct{ limit, want int }{
		"whole file":     {limit: 0, want: 10 * mib},
		"rune boundary":  {limit: mib + 1, want: mib},
		"exact boundary": {limit: mib, want: mib},
	} {
		result := read(ToolLimits{MaxFileBytes: 16 * mib, MaxContentBytes: tt.limit})
		var data readFileData
		if err := json.Unmarshal(result.Data, &data); err != nil {
			t.Fatalf("%s: %v (error %v)", name, err, result.Error)
		}
		if len(data.Content) != tt.want || strings.ContainsRune(data.Content, '\ufffd') {
			t.Errorf("%s content = %d bytes, want %d whole runes", name, len(data.Content), tt.want)
		}
	}
	invalid := boundedFS{name: "big.txt", bytes: bytes.Repeat([]byte{0xff}, 2*mib)}
	result := ExecuteTool(t.Context(), invalid, call, ToolLimits{MaxFileBytes: 4 * mib, MaxContentBytes: mib})
	var data readFileData
	if err := json.Unmarshal(result.Data, &data); err != nil || len(data.Content) > mib {
		t.Errorf("invalid UTF-8 content = %d bytes, %v; want at most %d", len(data.Content), err, mib)
	}
}

// noPortalFS fails the test on each portal access.
type noPortalFS struct{ t *testing.T }

func (f noPortalFS) Read(_ context.Context, name string, _ int) ([]byte, error) {
	f.t.Errorf("read of %q reached the portal", name)
	return nil, &ReadError{Reason: ReasonFileMissing}
}

func (f noPortalFS) List(_ context.Context, dir string) ([]PortalEntry, error) {
	f.t.Errorf("list of %q reached the portal", dir)
	return nil, &ReadError{Reason: ReasonFileMissing}
}

func readToolNames() []string {
	return []string{readFileTool, listDirTool, "search_files", searchTextTool}
}

func pathCall(t *testing.T, tool, path string) l0.ProviderToolCall {
	t.Helper()
	return boundedCall(t, tool, `{"pattern":"secret","path":`+string(mustJSONString(path))+`}`)
}

func TestPlanningToolsRefuseGitDirectory(t *testing.T) {
	for _, path := range []string{
		".git", ".git/config", "sub/.git/HEAD", "sub/.git", "./.git/config", "sub//.git/", ".GIT/config",
		"git~1/config", "GIT~1", ".git./config", ".git /config",
	} {
		for _, tool := range readToolNames() {
			got := ExecuteTool(t.Context(), noPortalFS{t: t}, pathCall(t, tool, path), searchLimits())
			if got.Success || got.Error == nil || *got.Error != PathDeniedMessage {
				t.Errorf("%s of %q = %+v, want path denial", tool, path, got)
			}
		}
	}
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	fsys := treeFS{root: portalTreeRoot, source: fstest.MapFS{
		"portal/.gitignore": file("secret\n"), "portal/.github/x": file("secret\n"), "portal/a.git/x": file("secret\n"),
	}}
	for _, tt := range []struct{ tool, path string }{
		{readFileTool, ".gitignore"},
		{readFileTool, ".github/x"},
		{readFileTool, "a.git/x"},
		{listDirTool, ".github"},
		{"search_files", ".github"},
		{searchTextTool, "a.git"},
	} {
		if got := ExecuteTool(t.Context(), fsys, pathCall(t, tt.tool, tt.path), searchLimits()); !got.Success {
			t.Errorf("%s of %q = %+v, want success", tt.tool, tt.path, got)
		}
	}
}

func TestPlanningListAndSearchSkipGit(t *testing.T) {
	file := func(data string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(data)} }
	fsys := treeFS{root: portalTreeRoot, source: fstest.MapFS{
		"portal/.git/config":    file("secret token\n"),
		"portal/.GIT/config":    file("secret token\n"),
		"portal/.gitignore":     file("secret rule\n"),
		"portal/sub/.git":       file("gitdir: secret token\n"),
		"portal/sub/readme.txt": file("secret readme\n"),
		"portal/sub/git~1/HEAD": file("secret token\n"),
	}}
	for name, excludes := range map[string][]string{"default list": defaultTestExcludes(), "empty list": {}} {
		limits := searchLimits()
		limits.GrepExcludeDirs = excludes
		for _, tt := range []struct{ tool, params, want string }{
			{
				listDirTool, `{}`,
				`{"entries":[{"name":".gitignore","isDirectory":false},{"name":"sub","isDirectory":true}]}`,
			},
			{listDirTool, `{"path":"sub"}`, `{"entries":[{"name":"readme.txt","isDirectory":false}]}`},
			{"search_files", `{"pattern":"**"}`, `{"files":[".gitignore","sub/readme.txt"]}`},
			{"search_files", `{"pattern":".git/*"}`, `{"files":[]}`},
			{
				searchTextTool, `{"pattern":"secret"}`, `[{"file":".gitignore","line":1,"content":"secret rule"},` +
					`{"file":"sub/readme.txt","line":1,"content":"secret readme"}]`,
			},
		} {
			got := ExecuteTool(t.Context(), fsys, boundedCall(t, tt.tool, tt.params), limits)
			if !got.Success || string(got.Data) != tt.want {
				t.Errorf("%s: %s %s = %s (error %v), want %s", name, tt.tool, tt.params, got.Data, got.Error, tt.want)
			}
		}
	}
}
