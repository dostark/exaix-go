package l0

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	confinementDeniedText = "Access denied: path is outside the request portal"
	confinementTestAlias  = "docs"
	confinementRepeats    = 3
)

func testRawToolParam(key, raw string) ToolParam {
	return ToolParam{Key: key, Value: json.RawMessage(raw)}
}

func testStringToolParam(t *testing.T, key, value string) ToolParam {
	t.Helper()
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal %s param %q: %v", key, value, err)
	}
	return ToolParam{Key: key, Value: raw}
}

func equalConfinementParams(left, right ToolParams) bool {
	if len(left) != len(right) {
		return false
	}
	for index := range left {
		if left[index].Key != right[index].Key ||
			!bytes.Equal(left[index].Value, right[index].Value) {
			return false
		}
	}
	return true
}

func requireConfinementParams(t *testing.T, got, want ToolParams) {
	t.Helper()
	if got == nil {
		t.Fatalf("relative = nil, want non-nil %#v", want)
	}
	if !equalConfinementParams(got, want) {
		t.Fatalf("relative = %#v, want %#v", got, want)
	}
}

func requireConfinementSuccess(
	t *testing.T, tool string, params, want ToolParams,
) {
	t.Helper()
	got, denied := CheckToolConfinement(tool, params, confinementTestAlias)
	if denied != "" {
		t.Fatalf("CheckToolConfinement(%q, %q) denied = %q, want empty",
			tool, confinementTestAlias, denied)
	}
	requireConfinementParams(t, got, want)
}

func requireConfinementDenialResult(t *testing.T, got ToolParams, denied string) {
	t.Helper()
	if got != nil {
		t.Fatalf("relative = %#v, want nil on denial", got)
	}
	if confinementDeniedMessage != confinementDeniedText {
		t.Fatalf("confinementDeniedMessage = %q, want %q",
			confinementDeniedMessage, confinementDeniedText)
	}
	if denied != confinementDeniedText {
		t.Fatalf("denied = %q, want %q", denied, confinementDeniedText)
	}
}

func requireConfinementDenied(t *testing.T, tool string, params ToolParams, alias string) {
	t.Helper()
	got, denied := CheckToolConfinement(tool, params, alias)
	requireConfinementDenialResult(t, got, denied)
}

type confinementAdapterCase struct {
	name       string
	params     ToolParams
	want       ToolParams
	wantDenied bool
}

func runConfinementAdapterCases(t *testing.T, cases []confinementAdapterCase) {
	t.Helper()
	tool := string(leaf.ToolReadFile)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantDenied {
				requireConfinementDenied(t, tool, tc.params, confinementTestAlias)
				return
			}
			requireConfinementSuccess(t, tool, tc.params, tc.want)
		})
	}
}

func TestConfinementRefusesInvalidUTF8(t *testing.T) {
	t.Run("raw confined bytes denied before JSON decoding",
		testConfinementRawInvalidUTF8Denied)
	t.Run("invalid portal alias denied for invalid UTF-8",
		testConfinementPortalAliasInvalidUTF8)
	t.Run("non-confined invalid UTF-8 preserved",
		testConfinementNonConfinedInvalidUTF8Preserved)
	t.Run("malformed and empty valid UTF-8 preserved",
		testConfinementMalformedAndEmptyPreserved)
}

func testConfinementRawInvalidUTF8Denied(t *testing.T) {
	t.Helper()
	cases := []struct {
		name string
		raw  json.RawMessage
	}{
		{"path value", json.RawMessage("\"src/\xff/file.go\"")},
		{"alias text", json.RawMessage("\"@docs/\xff\"")},
		{"name segment", json.RawMessage("\"@docs/src/\xff.go\"")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := ToolParams{
				testRawToolParam("path", `"src/ok.go"`),
				{Key: "file_path", Value: tc.raw},
			}
			requireConfinementDenied(t, string(leaf.ToolReadFile), params, "docs")
		})
	}
}

func testConfinementPortalAliasInvalidUTF8(t *testing.T) {
	t.Helper()
	cases := []struct {
		name  string
		value string
	}{
		{"relative path", "src/ok.go"},
		{"alias path", "@docs/src/ok.go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			params := ToolParams{testStringToolParam(t, "path", tc.value)}
			requireConfinementDenied(
				t, string(leaf.ToolReadFile), params, invalidUTF8Text(),
			)
		})
	}
}

func testConfinementNonConfinedInvalidUTF8Preserved(t *testing.T) {
	t.Helper()
	rawInvalid := json.RawMessage("\"\xff\xfe\"")
	params := ToolParams{
		{Key: "content", Value: rawInvalid},
		testStringToolParam(t, "path", "@docs/./src//a.go"),
	}
	want := ToolParams{
		{Key: "content", Value: rawInvalid},
		testRawToolParam("path", `"src/a.go"`),
	}
	requireConfinementSuccess(t, string(leaf.ToolReadFile), params, want)
}

func testConfinementMalformedAndEmptyPreserved(t *testing.T) {
	t.Helper()
	params := ToolParams{
		testRawToolParam("path", "{not json"),
		testRawToolParam("file_path", `""`),
		testStringToolParam(t, "directory", "@docs/./src/"),
	}
	want := ToolParams{
		testRawToolParam("path", "{not json"),
		testRawToolParam("file_path", `""`),
		testRawToolParam("directory", `"src/"`),
	}
	requireConfinementSuccess(t, string(leaf.ToolReadFile), params, want)
}

func TestConfinementRefusesTraversalAbsoluteAndForeignAlias(t *testing.T) {
	cases := []struct {
		name   string
		tool   string
		params ToolParams
	}{
		{
			name:   "absolute path",
			params: ToolParams{testStringToolParam(t, "path", "/etc/passwd")},
		},
		{
			name:   "backslash absolute path",
			params: ToolParams{testStringToolParam(t, "path", `\etc\passwd`)},
		},
		{
			name:   "drive-like traversal",
			params: ToolParams{testStringToolParam(t, "path", `C:\..\secret`)},
		},
		{
			name:   "backslash traversal",
			params: ToolParams{testStringToolParam(t, "path", `src\..\escape`)},
		},
		{
			name:   "foreign portal alias",
			params: ToolParams{testStringToolParam(t, "path", "@other/src/alpha.ts")},
		},
		{
			name:   "parent traversal",
			params: ToolParams{testStringToolParam(t, "path", "../escape")},
		},
		{
			name:   "nested parent traversal",
			params: ToolParams{testStringToolParam(t, "path", "src/../escape")},
		},
		{
			name:   "dotdot substring in name",
			params: ToolParams{testStringToolParam(t, "path", "a..b")},
		},
		{
			name:   "triple dot name",
			params: ToolParams{testStringToolParam(t, "path", "...")},
		},
		{
			name:   "leading empty after alias cut",
			params: ToolParams{testStringToolParam(t, "path", "@docs//a")},
		},
		{
			name:   "leading empty after NUL removal",
			params: ToolParams{testStringToolParam(t, "path", "\x00/a")},
		},
		{
			name:   "NUL before absolute path",
			params: ToolParams{testStringToolParam(t, "path", "\x00/etc/passwd")},
		},
		{
			name:   "search_files absolute pattern",
			tool:   string(leaf.ToolSearchFiles),
			params: ToolParams{testStringToolParam(t, "pattern", "/etc/passwd")},
		},
		{
			name:   "search_files traversal pattern",
			tool:   string(leaf.ToolSearchFiles),
			params: ToolParams{testStringToolParam(t, "pattern", "../escape.ts")},
		},
		{
			name:   "search_files nested traversal pattern",
			tool:   string(leaf.ToolSearchFiles),
			params: ToolParams{testStringToolParam(t, "pattern", "src/../escape.ts")},
		},
		{
			name:   "search_files backslash absolute pattern",
			tool:   string(leaf.ToolSearchFiles),
			params: ToolParams{testStringToolParam(t, "pattern", `\src\*.ts`)},
		},
		{
			name:   "search_files drive-like pattern",
			tool:   string(leaf.ToolSearchFiles),
			params: ToolParams{testStringToolParam(t, "pattern", `C:\src\*.ts`)},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tool := tc.tool
			if tool == "" {
				tool = string(leaf.ToolReadFile)
			}
			requireConfinementDenied(t, tool, tc.params, confinementTestAlias)
		})
	}
}

func TestConfinementNormalizesDotsNulAndBackslash(t *testing.T) {
	cases := []confinementAdapterCase{
		{
			name:   "dot segments removed",
			params: ToolParams{testStringToolParam(t, "path", "src/./main.go")},
			want:   ToolParams{testRawToolParam("path", `"src/main.go"`)},
		},
		{
			name:   "leading and nested dots removed",
			params: ToolParams{testStringToolParam(t, "path", "./src/./sub/./a.go")},
			want:   ToolParams{testRawToolParam("path", `"src/sub/a.go"`)},
		},
		{
			name:   "NUL removed before split",
			params: ToolParams{testStringToolParam(t, "path", "src\x00/main.go")},
			want:   ToolParams{testRawToolParam("path", `"src/main.go"`)},
		},
		{
			name:   "NUL inside name removed",
			params: ToolParams{testStringToolParam(t, "path", "src/a\x00b.go")},
			want:   ToolParams{testRawToolParam("path", `"src/ab.go"`)},
		},
		{
			name:   "repeated separators collapse",
			params: ToolParams{testStringToolParam(t, "path", "src//main///file.go")},
			want:   ToolParams{testRawToolParam("path", `"src/main/file.go"`)},
		},
		{
			name:   "backslashes become separators",
			params: ToolParams{testStringToolParam(t, "path", `src\main\file.go`)},
			want:   ToolParams{testRawToolParam("path", `"src/main/file.go"`)},
		},
		{
			name:   "mixed backslash and repeated separators",
			params: ToolParams{testStringToolParam(t, "path", `src\sub//file.go`)},
			want:   ToolParams{testRawToolParam("path", `"src/sub/file.go"`)},
		},
		{
			name:       "alias backslash boundary denies",
			params:     ToolParams{testStringToolParam(t, "path", `@docs\`)},
			wantDenied: true,
		},
		{
			name:       "alias backslash before slash denies",
			params:     ToolParams{testStringToolParam(t, "path", `@docs\src/file.go`)},
			wantDenied: true,
		},
		{
			name:   "bare alias becomes empty",
			params: ToolParams{testStringToolParam(t, "path", "@docs")},
			want:   ToolParams{testRawToolParam("path", `""`)},
		},
		{
			name:   "alias slash becomes empty",
			params: ToolParams{testStringToolParam(t, "path", "@docs/")},
			want:   ToolParams{testRawToolParam("path", `""`)},
		},
		{
			name:   "alias normalized path",
			params: ToolParams{testStringToolParam(t, "path", "@docs/./src//a.go")},
			want:   ToolParams{testRawToolParam("path", `"src/a.go"`)},
		},
		{
			name: "ordered params on success",
			params: ToolParams{
				testStringToolParam(t, "path", "@docs/./src//a.go"),
				testRawToolParam("content", `"keep"`),
				testStringToolParam(t, "file_path", `src\nested\file.go`),
			},
			want: ToolParams{
				testRawToolParam("path", `"src/a.go"`),
				testRawToolParam("content", `"keep"`),
				testRawToolParam("file_path", `"src/nested/file.go"`),
			},
		},
	}
	runConfinementAdapterCases(t, cases)
}

func TestConfinementPreservesTrailingSlashAndRefusesLeadingEmpty(t *testing.T) {
	cases := []confinementAdapterCase{
		{
			name:   "single trailing slash preserved",
			params: ToolParams{testStringToolParam(t, "path", "a/")},
			want:   ToolParams{testRawToolParam("path", `"a/"`)},
		},
		{
			name:   "repeated trailing slashes collapse to one",
			params: ToolParams{testStringToolParam(t, "path", "a//")},
			want:   ToolParams{testRawToolParam("path", `"a/"`)},
		},
		{
			name:   "three trailing slashes collapse to one",
			params: ToolParams{testStringToolParam(t, "path", "a///")},
			want:   ToolParams{testRawToolParam("path", `"a/"`)},
		},
		{
			name:       "leading empty after alias cut denied",
			params:     ToolParams{testStringToolParam(t, "path", "@docs//a")},
			wantDenied: true,
		},
		{
			name:       "leading empty after NUL removal denied",
			params:     ToolParams{testStringToolParam(t, "path", "\x00/a")},
			wantDenied: true,
		},
		{
			name:       "leading empty after backslash replacement denied",
			params:     ToolParams{testStringToolParam(t, "path", `\a`)},
			wantDenied: true,
		},
		{
			name:   "alias trailing slash succeeds",
			params: ToolParams{testStringToolParam(t, "path", "@docs/a/")},
			want:   ToolParams{testRawToolParam("path", `"a/"`)},
		},
		{
			name:   "alias repeated trailing slash collapses",
			params: ToolParams{testStringToolParam(t, "path", "@docs/a//")},
			want:   ToolParams{testRawToolParam("path", `"a/"`)},
		},
		{
			name: "ordered params preserve trailing slash",
			params: ToolParams{
				testRawToolParam("content", `"head"`),
				testStringToolParam(t, "path", "a//"),
				testRawToolParam("extra", `"tail"`),
			},
			want: ToolParams{
				testRawToolParam("content", `"head"`),
				testRawToolParam("path", `"a/"`),
				testRawToolParam("extra", `"tail"`),
			},
		},
	}
	runConfinementAdapterCases(t, cases)
}

func TestConfinementKeepsMalformedAndEmptyParams(t *testing.T) {
	t.Run("preserves malformed non-string empty and non-confined params",
		testConfinementPreservesMalformedAndEmpty)
	t.Run("denial returns nil after preserved params", testConfinementDenialDiscardsParams)
	t.Run("empty parameter list returns non-nil empty slice", testConfinementEmptyParamsSuccess)
}

func testConfinementPreservesMalformedAndEmpty(t *testing.T) {
	t.Helper()
	nonConfinedInvalid := json.RawMessage("\"\xff\xfe\"")
	params := ToolParams{
		testRawToolParam("path", "{not json"),
		testRawToolParam("file_path", "123"),
		testRawToolParam("filePath", `{"nested":true}`),
		testRawToolParam("filepath", "true"),
		testRawToolParam("directory", "null"),
		testRawToolParam("folder", `""`),
		testStringToolParam(t, "dir_path", "@docs/./src//a.ts"),
		testRawToolParam("content", `"keep"`),
		{Key: "extra", Value: nonConfinedInvalid},
	}
	want := ToolParams{
		testRawToolParam("path", "{not json"),
		testRawToolParam("file_path", "123"),
		testRawToolParam("filePath", `{"nested":true}`),
		testRawToolParam("filepath", "true"),
		testRawToolParam("directory", "null"),
		testRawToolParam("folder", `""`),
		testRawToolParam("dir_path", `"src/a.ts"`),
		testRawToolParam("content", `"keep"`),
		{Key: "extra", Value: nonConfinedInvalid},
	}
	requireConfinementSuccess(t, string(leaf.ToolReadFile), params, want)
}

func testConfinementDenialDiscardsParams(t *testing.T) {
	t.Helper()
	params := ToolParams{
		testRawToolParam("path", "{not json"),
		testRawToolParam("file_path", `""`),
		testStringToolParam(t, "filePath", "src/ok.go"),
		testStringToolParam(t, "directory", "src/../escape"),
	}
	requireConfinementDenied(t, string(leaf.ToolReadFile), params, "docs")
}

func testConfinementEmptyParamsSuccess(t *testing.T) {
	t.Helper()
	got, denied := CheckToolConfinement(string(leaf.ToolReadFile), nil, "docs")
	if denied != "" {
		t.Fatalf("denied = %q, want empty", denied)
	}
	requireConfinementParams(t, got, ToolParams{})
}

func TestConfinementReturnsExactToolParamsOrder(t *testing.T) {
	invalidNonConfined := json.RawMessage("\"\xff\"")
	params := ToolParams{
		testRawToolParam("content", ` "keep me" `),
		testRawToolParam("path", `  "@docs/./src//main/"  `),
		testRawToolParam("directory", " {bad "),
		testRawToolParam("file_path", ` "" `),
		testRawToolParam("filePath", ` 123 `),
		testRawToolParam("note", `"<&>"`),
		testStringToolParam(t, "filepath", "a//"),
		testStringToolParam(t, "folder", "@docs/./logs/"),
		{Key: "extra", Value: invalidNonConfined},
	}
	want := ToolParams{
		testRawToolParam("content", ` "keep me" `),
		testRawToolParam("path", `"src/main/"`),
		testRawToolParam("directory", " {bad "),
		testRawToolParam("file_path", ` "" `),
		testRawToolParam("filePath", ` 123 `),
		testRawToolParam("note", `"<&>"`),
		testRawToolParam("filepath", `"a/"`),
		testRawToolParam("folder", `"logs/"`),
		{Key: "extra", Value: invalidNonConfined},
	}
	requireConfinementSuccess(t, string(leaf.ToolReadFile), params, want)
}

func TestConfinementRepeatedCallsAreDeterministic(t *testing.T) {
	t.Run("normalized success repeats equal relative params",
		testConfinementRepeatsSuccess)
	t.Run("denials repeat equal messages and nil slice",
		testConfinementRepeatsDenials)
}

func testConfinementRepeatsSuccess(t *testing.T) {
	t.Helper()
	params := ToolParams{
		testRawToolParam("content", `"keep"`),
		testStringToolParam(t, "path", "@docs/./src//alpha/"),
		testRawToolParam("directory", "{bad"),
	}
	want := ToolParams{
		testRawToolParam("content", `"keep"`),
		testRawToolParam("path", `"src/alpha/"`),
		testRawToolParam("directory", "{bad"),
	}
	tool := string(leaf.ToolReadFile)
	first, denied := CheckToolConfinement(tool, params, "docs")
	if denied != "" {
		t.Fatalf("first denied = %q, want empty", denied)
	}
	requireConfinementParams(t, first, want)
	for index := range confinementRepeats {
		got, gotDenied := CheckToolConfinement(tool, params, "docs")
		if gotDenied != denied || got == nil || !equalConfinementParams(got, first) {
			t.Fatalf("repeat %d: relative = %#v denied = %q, want %#v and %q",
				index, got, gotDenied, first, denied)
		}
	}
}

func testConfinementRepeatsDenials(t *testing.T) {
	t.Helper()
	cases := []struct {
		name   string
		params ToolParams
		alias  string
	}{
		{
			name:   "traversal",
			params: ToolParams{testStringToolParam(t, "path", "../escape")},
			alias:  "docs",
		},
		{
			name:   "foreign alias",
			params: ToolParams{testStringToolParam(t, "path", "@other/src")},
			alias:  "docs",
		},
		{
			name:   "leading empty",
			params: ToolParams{testStringToolParam(t, "path", "@docs//a")},
			alias:  "docs",
		},
		{
			name:   "invalid portal alias",
			params: ToolParams{testStringToolParam(t, "path", "src/ok.go")},
			alias:  invalidUTF8Text(),
		},
	}
	tool := string(leaf.ToolReadFile)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			first, denied := CheckToolConfinement(tool, tc.params, tc.alias)
			requireConfinementDenialResult(t, first, denied)
			for index := range confinementRepeats {
				got, gotDenied := CheckToolConfinement(tool, tc.params, tc.alias)
				if got != nil || gotDenied != denied {
					t.Fatalf("repeat %d: relative = %#v denied = %q, want nil and %q",
						index, got, gotDenied, denied)
				}
			}
		})
	}
}
