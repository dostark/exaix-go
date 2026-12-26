package broker

import (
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
