package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
)

func defaultTestExcludes() []string {
	return []string{".git", "node_modules", "dist", "coverage"}
}

func searchLimits() ToolLimits {
	return ToolLimits{
		MaxResultBytes: 1 << 20, GrepMaxResults: 50,
		GrepExcludeDirs: defaultTestExcludes(), CallDeadline: 5 * time.Second,
	}
}

func decodeSearchFiles(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var data struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(raw, &data); err != nil {
		t.Fatalf("decode files data %s: %v", raw, err)
	}
	return data.Files
}

//nolint:gocyclo,gocognit // The fixture replay covers each search outcome in one test.
func TestSearchToolsMatchReference(t *testing.T) {
	fixture := loadReadToolsFixture(t)
	fsys := treeFS{source: portalTree(), root: portalTreeRoot}
	limits := searchLimits()
	matched := 0
	for _, tc := range fixture.ToolCalls {
		switch tc.ID {
		case "search_files_ts":
			matched++
			got := executeFixtureCase(t, fsys, tc, limits)
			if !got.Success || got.Error != nil {
				t.Fatalf("search_files_ts failed: %+v", got)
			}
			var want struct {
				Files []string `json:"files"`
			}
			if err := json.Unmarshal(tc.Result.Data, &want); err != nil {
				t.Fatal(err)
			}
			for index := range want.Files {
				want.Files[index] = strings.TrimPrefix(want.Files[index], "<fixture_root>/")
			}
			if gotFiles := decodeSearchFiles(t, got.Data); !slices.Equal(gotFiles, want.Files) {
				t.Fatalf("search_files_ts files = %v, want %v", gotFiles, want.Files)
			}
		case "grep_literal_alpha":
			matched++
			got := executeFixtureCase(t, fsys, tc, limits)
			assertToolResultMatches(t, tc.ID, got, tc.Result)
		case "grep_bre_group":
			matched++
			got := executeFixtureCase(t, fsys, tc, limits)
			if !got.Success || string(got.Data) != "[]" {
				t.Fatalf("grep_bre_group = %+v, want the RE2 divergence empty array", got)
			}
		case "grep_invalid_pattern":
			matched++
			got := executeFixtureCase(t, fsys, tc, limits)
			if got.Success || got.Error == nil || *got.Error != "invalid search pattern" {
				t.Fatalf("grep_invalid_pattern = %+v, want invalid search pattern", got)
			}
		}
	}
	if matched != 4 {
		t.Fatalf("matched %d search fixture cases, want 4", matched)
	}
}

//nolint:gocyclo,gocognit // The round-trip test checks every searched path.
func TestSearchResultsArePortalRelative(t *testing.T) {
	fixture := loadReadToolsFixture(t)
	fsys := treeFS{source: portalTree(), root: portalTreeRoot}
	limits := searchLimits()
	var paths []string
	for _, tc := range fixture.ToolCalls {
		if (tc.Tool != "search_files" && tc.Tool != "search_text") || !tc.Result.Success {
			continue
		}
		got := executeFixtureCase(t, fsys, tc, limits)
		if !got.Success || got.Error != nil {
			t.Fatalf("%s failed: %+v", tc.ID, got)
		}
		switch tc.Tool {
		case "search_files":
			paths = append(paths, decodeSearchFiles(t, got.Data)...)
		case "search_text":
			var matches []searchTextMatch
			if err := json.Unmarshal(got.Data, &matches); err != nil {
				t.Fatalf("%s data: %v", tc.ID, err)
			}
			for _, match := range matches {
				paths = append(paths, match.File)
			}
		}
	}
	if len(paths) == 0 {
		t.Fatal("search returned no paths")
	}
	for _, name := range slices.Compact(slices.Sorted(slices.Values(paths))) {
		if strings.HasPrefix(name, "/") || strings.Contains(name, "<fixture_root>") || strings.HasPrefix(name, "../") {
			t.Fatalf("path %q is not portal-relative", name)
		}
		call := l0.ProviderToolCall{
			ID: "read", Name: "read_file",
			Input: l0.ToolParams{{Key: "path", Value: json.RawMessage(mustJSONString(name))}},
		}
		result := ExecuteTool(t.Context(), fsys, call, limits)
		if !result.Success || result.Error != nil {
			t.Fatalf("read_file(%q) after search = %+v", name, result)
		}
	}
}

func mustJSONString(value string) []byte {
	raw, _ := json.Marshal(value)
	return raw
}

type symlinkDirFS struct {
	base PortalFS
}

func (f symlinkDirFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	return f.base.Read(ctx, name, limit)
}

func (f symlinkDirFS) List(ctx context.Context, dir string) ([]PortalEntry, error) {
	if dir == "link" {
		return nil, errors.New("invalid_name: symlink refused")
	}
	entries, err := f.base.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	if dir == "." {
		entries = append(entries, PortalEntry{Name: "link", IsDir: true})
	}
	return entries, nil
}

type virtualFileFS struct {
	base  PortalFS
	files map[string][]byte
}

func (f virtualFileFS) Read(ctx context.Context, name string, limit int) ([]byte, error) {
	if data, ok := f.files[name]; ok {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return append([]byte(nil), data...), nil
	}
	return f.base.Read(ctx, name, limit)
}

func (f virtualFileFS) List(ctx context.Context, dir string) ([]PortalEntry, error) {
	entries, err := f.base.List(ctx, dir)
	if err != nil {
		return nil, err
	}
	if dir != "." {
		return entries, nil
	}
	for name := range f.files {
		if !strings.Contains(name, "/") {
			entries = append(entries, PortalEntry{Name: name})
		}
	}
	return entries, nil
}

func searchCall(t *testing.T, id, tool, rawParams string) l0.ProviderToolCall {
	t.Helper()
	var params l0.ToolParams
	if err := json.Unmarshal([]byte(rawParams), &params); err != nil {
		t.Fatal(err)
	}
	return l0.ProviderToolCall{ID: id, Name: tool, Input: params}
}

//nolint:gocyclo,gocognit // The hostile search test keeps its submission matrix together.
func TestSearchToolsRefuseEscapesAndBound(t *testing.T) {
	fsys := treeFS{source: portalTree(), root: portalTreeRoot}
	limits := searchLimits()
	t.Run("patterns and paths stay inside the root", func(t *testing.T) {
		for _, pattern := range []string{"../*.ts", "/etc/*.ts", "src/../../*", "C:/x/*.ts"} {
			call := searchCall(t, "s", "search_files", `{"pattern":`+string(mustJSONString(pattern))+`,"path":"."}`)
			got := ExecuteTool(t.Context(), fsys, call, limits)
			if got.Success || got.Error == nil || *got.Error != PathDeniedMessage {
				t.Fatalf("pattern %q result = %+v, want path denial", pattern, got)
			}
		}
		call := searchCall(t, "s", "search_text", `{"pattern":"alpha","path":"../secret"}`)
		got := ExecuteTool(t.Context(), fsys, call, limits)
		if got.Success || got.Error == nil || *got.Error != PathDeniedMessage {
			t.Fatalf("search_text escape = %+v, want path denial", got)
		}
		call = searchCall(t, "s", "search_files", `{"pattern":"src/@(alpha|beta).ts","path":"."}`)
		got = ExecuteTool(t.Context(), fsys, call, limits)
		if got.Success || got.Error == nil || *got.Error != "unsupported glob syntax" {
			t.Fatalf("extended glob = %+v, want unsupported glob syntax", got)
		}
	})
	t.Run("symlinked directories are not descended", func(t *testing.T) {
		call := searchCall(t, "s", "search_files", `{"pattern":"**/*.ts","path":"."}`)
		got := ExecuteTool(t.Context(), symlinkDirFS{base: fsys}, call, limits)
		if !got.Success {
			t.Fatalf("symlink search failed: %+v", got)
		}
		for _, name := range decodeSearchFiles(t, got.Data) {
			if strings.HasPrefix(name, "link/") {
				t.Fatalf("search descended into symlinked dir: %v", decodeSearchFiles(t, got.Data))
			}
		}
	})
	t.Run("max_results bounds search_text", func(t *testing.T) {
		limited := limits
		limited.GrepMaxResults = 2
		call := searchCall(t, "g", "search_text", `{"pattern":"alpha","path":"."}`)
		got := ExecuteTool(t.Context(), fsys, call, limited)
		if !got.Success || got.Error != nil {
			t.Fatalf("bounded search_text failed: %+v", got)
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		if len(matches) != 2 {
			t.Fatalf("matches = %d, want 2", len(matches))
		}
	})
	t.Run("byte limits truncate results", func(t *testing.T) {
		limited := limits
		limited.MaxResultBytes = 60
		filesCall := searchCall(t, "s", "search_files", `{"pattern":"**/*.ts","path":"."}`)
		got := ExecuteTool(t.Context(), fsys, filesCall, limited)
		if !got.Success || len(got.Data) > limited.MaxResultBytes {
			t.Fatalf("bounded search_files = %+v (%d bytes)", got, len(got.Data))
		}
		if len(decodeSearchFiles(t, got.Data)) == 0 {
			t.Fatal("byte bound kept no search_files result")
		}
		limited.MaxResultBytes = 80
		textCall := searchCall(t, "g", "search_text", `{"pattern":"alpha","path":"."}`)
		got = ExecuteTool(t.Context(), fsys, textCall, limited)
		if !got.Success || len(got.Data) > limited.MaxResultBytes {
			t.Fatalf("bounded search_text = %+v (%d bytes)", got, len(got.Data))
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		if len(matches) == 0 {
			t.Fatal("byte bound kept no search_text result")
		}
	})
	t.Run("pattern length", func(t *testing.T) {
		worker := limits
		worker.MaxContentBytes = 1 << 20
		for name, callerLimits := range map[string]ToolLimits{"planning": limits, "worker": worker} {
			for length, refused := range map[int]bool{512: false, 513: true} {
				input := `{"pattern":"` + strings.Repeat("a", length) + `","path":".","case_sensitive":false}`
				for _, tool := range []string{"search_text", "search_files"} {
					got := ExecuteTool(t.Context(), fsys, searchCall(t, "g", tool, input), callerLimits)
					if got.Success == refused ||
						(refused && (got.Error == nil || *got.Error != "invalid search pattern")) {
						t.Errorf("%s: %s pattern of %d bytes = %+v, want refusal %t", name, tool, length, got, refused)
					}
				}
			}
		}
	})
	t.Run("invalid pattern and NUL byte skip", func(t *testing.T) {
		call := searchCall(t, "g", "search_text", `{"pattern":"[unclosed","path":"."}`)
		got := ExecuteTool(t.Context(), fsys, call, limits)
		if got.Success || got.Error == nil || *got.Error != "invalid search pattern" {
			t.Fatalf("invalid pattern = %+v, want invalid search pattern", got)
		}
		virtual := virtualFileFS{base: fsys, files: map[string][]byte{
			"binary.txt": []byte("alpha\x00alpha\n"),
		}}
		call = searchCall(t, "g", "search_text", `{"pattern":"alpha","path":"."}`)
		got = ExecuteTool(t.Context(), virtual, call, limits)
		if !got.Success {
			t.Fatalf("NUL search failed: %+v", got)
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		for _, match := range matches {
			if match.File == "binary.txt" {
				t.Fatal("search_text did not skip the NUL byte file")
			}
		}
	})
	t.Run("case insensitive flag", func(t *testing.T) {
		call := searchCall(t, "g", "search_text", `{"pattern":"ALPHA","path":"src","case_sensitive":false}`)
		got := ExecuteTool(t.Context(), fsys, call, limits)
		if !got.Success {
			t.Fatalf("case insensitive search failed: %+v", got)
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		if len(matches) < 2 {
			t.Fatalf("case insensitive matches = %d, want matches", len(matches))
		}
	})
}

type manyFilesFS struct {
	count  int
	suffix string
}

func (f manyFilesFS) Read(context.Context, string, int) ([]byte, error) {
	return []byte("alpha\n"), nil
}

func (f manyFilesFS) List(_ context.Context, dir string) ([]PortalEntry, error) {
	if dir != "." {
		return nil, nil
	}
	entries := make([]PortalEntry, 0, f.count)
	for index := range f.count {
		entries = append(entries, PortalEntry{Name: f.suffix + string(rune('A'+index%26)) + "-" + itoa(index) + ".txt"})
	}
	return entries, nil
}

func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

type slowSearchFS struct{}

func (slowSearchFS) Read(ctx context.Context, _ string, _ int) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (slowSearchFS) List(ctx context.Context, _ string) ([]PortalEntry, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

//nolint:gocyclo,gocognit // The bounds test shares one fixture across limits.
func TestSearchToolsStopAtDeadlineAndBudget(t *testing.T) {
	limits := searchLimits()
	t.Run("entry limit", func(t *testing.T) {
		fsys := manyFilesFS{count: MaxWalkEntries + 5, suffix: "f"}
		call := searchCall(t, "s", "search_files", `{"pattern":"*.txt","path":"."}`)
		got := ExecuteTool(t.Context(), fsys, call, limits)
		if !got.Success || got.Error != nil {
			t.Fatalf("entry bounded search_files = %+v", got)
		}
		files := decodeSearchFiles(t, got.Data)
		if len(files) == 0 || len(files) > MaxWalkEntries {
			t.Fatalf("entry bounded files = %d, want 1..%d", len(files), MaxWalkEntries)
		}
		high := limits
		high.GrepMaxResults = MaxWalkEntries + 10
		textCall := searchCall(t, "g", "search_text", `{"pattern":"alpha","path":"."}`)
		got = ExecuteTool(t.Context(), fsys, textCall, high)
		if !got.Success {
			t.Fatalf("entry bounded search_text = %+v", got)
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		if len(matches) == 0 || len(matches) > MaxWalkEntries {
			t.Fatalf("entry bounded matches = %d, want 1..%d", len(matches), MaxWalkEntries)
		}
	})
	t.Run("file scan limit", func(t *testing.T) {
		big := append(bytes.Repeat([]byte("b"), MaxSearchFileBytes), []byte("alpha\n")...)
		fsys := virtualFileFS{
			base:  treeFS{source: portalTree(), root: portalTreeRoot},
			files: map[string][]byte{"big.txt": big},
		}
		call := searchCall(t, "g", "search_text", `{"pattern":"alpha","path":"."}`)
		got := ExecuteTool(t.Context(), fsys, call, limits)
		if !got.Success {
			t.Fatalf("file scan bounded search = %+v", got)
		}
		var matches []searchTextMatch
		if err := json.Unmarshal(got.Data, &matches); err != nil {
			t.Fatal(err)
		}
		for _, match := range matches {
			if match.File == "big.txt" {
				t.Fatal("search_text scanned bytes past MaxSearchFileBytes")
			}
		}
	})
	t.Run("deadline", func(t *testing.T) {
		short := limits
		short.CallDeadline = 10 * time.Millisecond
		for tool, params := range map[string]string{
			"search_files": `{"pattern":"*","path":"."}`,
			"search_text":  `{"pattern":"alpha","path":"."}`,
		} {
			call := searchCall(t, "s", tool, params)
			got := ExecuteTool(t.Context(), slowSearchFS{}, call, short)
			if got.Success || got.Error == nil || *got.Error != DeadlineExceededMessage {
				t.Fatalf("%s deadline = %+v, want deadline_exceeded", tool, got)
			}
		}
	})
}

func searchMatches(t *testing.T, fsys PortalFS, limits ToolLimits) []searchTextMatch {
	t.Helper()
	call := boundedCall(t, searchTextTool, `{"pattern":"needle"}`)
	result := ExecuteTool(t.Context(), fsys, call, limits)
	var matches []searchTextMatch
	if err := json.Unmarshal(result.Data, &matches); err != nil {
		t.Fatalf("matches: %v (error %v)", err, result.Error)
	}
	return matches
}

func TestSearchTextSkipsOverConfiguredCap(t *testing.T) {
	const mib = 1 << 20
	large := boundedFS{name: "large.txt", bytes: append([]byte("needle\n"), bytes.Repeat([]byte("a"), 2*mib)...)}
	if got := searchMatches(t, large, ToolLimits{MaxFileBytes: mib}); len(got) != 0 {
		t.Errorf("a file over the bound matched: %d", len(got))
	}
	if got := searchMatches(t, large, ToolLimits{MaxFileBytes: 4 * mib}); len(got) != 1 || got[0].Content != "needle" {
		t.Errorf("a file under the bound = %+v", got)
	}
	over := boundedFS{name: "over.txt", bytes: bytes.Repeat([]byte("needle\n"), 2*mib)}
	if got := searchMatches(t, over, ToolLimits{MaxFileBytes: 32 * mib}); len(got) != 0 {
		t.Errorf("a file over the search bound matched: %d", len(got))
	}

	line := boundedFS{name: "line.txt", bytes: []byte("needle" + strings.Repeat("é", 4*mib-3))}
	bounded := searchMatches(t, line, ToolLimits{MaxContentBytes: mib})
	if len(bounded) != 1 || utf8.RuneCountInString(bounded[0].Content) != 4096 {
		t.Errorf("a bounded line = %d matches", len(bounded))
	}
	if whole := searchMatches(t, line, ToolLimits{}); len(whole) != 1 || len(whole[0].Content) != len(line.bytes) {
		t.Errorf("an unbounded line = %d matches", len(whole))
	}

	row := "needle" + strings.Repeat("x", 4090) + "\n"
	rows := boundedFS{name: "rows.txt", bytes: []byte(strings.Repeat(row, 400))}
	limits := ToolLimits{MaxContentBytes: mib, GrepMaxResults: 400}
	if got := searchMatches(t, rows, limits); len(got) != mib/4096 {
		t.Errorf("bounded rows = %d, want %d", len(got), mib/4096)
	}
	limits.MaxContentBytes = 0
	if got := searchMatches(t, rows, limits); len(got) != 400 || got[399].Line != 400 {
		t.Errorf("unbounded rows = %d, want 400", len(got))
	}
}

func TestSearchTextKeepsLineNumbers(t *testing.T) {
	for content, want := range map[string][]int{
		"": {1}, "\n": {1}, "a": {1}, "a\n": {1}, "a\n\n": {1, 2}, "a\nb\n": {1, 2}, "\n\nb": {1, 2, 3},
	} {
		fsys := boundedFS{name: "a.txt", bytes: []byte(content)}
		result := ExecuteTool(t.Context(), fsys, boundedCall(t, searchTextTool, `{"pattern":".*"}`), ToolLimits{})
		var matches []searchTextMatch
		if err := json.Unmarshal(result.Data, &matches); err != nil {
			t.Fatal(err)
		}
		lines := make([]int, len(matches))
		for index, match := range matches {
			lines[index] = match.Line
		}
		if !slices.Equal(lines, want) {
			t.Errorf("lines of %q = %v, want %v", content, lines, want)
		}
	}
}

func TestFixSearchFilesBoundsKeptPaths(t *testing.T) {
	const files = 40
	entries := make(map[string][]byte, files)
	for index := range files {
		entries["f"+itoa(10+index)+strings.Repeat("n", 97)] = []byte("x")
	}
	fsys := virtualFileFS{base: treeFS{source: portalTree(), root: portalTreeRoot}, files: entries}
	for name, tt := range map[string]struct{ limit, want int }{
		"ten paths fit": {limit: 1000, want: 10}, "one byte less": {limit: 999, want: 9},
		"zero is no bound": {want: files},
	} {
		t.Run(name, func(t *testing.T) {
			limits := ToolLimits{MaxContentBytes: tt.limit}
			got := ExecuteTool(t.Context(), fsys, searchCall(t, "s", "search_files", `{"pattern":"f*n"}`), limits)
			if !got.Success {
				t.Fatalf("search_files = %+v", got)
			}
			if paths := decodeSearchFiles(t, got.Data); len(paths) != tt.want {
				t.Fatalf("kept %d paths, want %d", len(paths), tt.want)
			}
		})
	}
}

// countedContext ends with a passed deadline at its check number checks, so that a test needs no clock.
type countedContext struct {
	context.Context
	checks int
}

func (c *countedContext) Err() error {
	c.checks--
	if c.checks < 0 {
		return context.DeadlineExceeded
	}
	return nil
}

func assertDeadlineExceeded(t *testing.T, name string, got l0.ToolCallResult) {
	t.Helper()
	if got.Success || got.Error == nil || *got.Error != DeadlineExceededMessage || len(got.Data) != 0 {
		t.Errorf("%s = success %t, data %.80s, error %v; want %s",
			name, got.Success, got.Data, got.Error, DeadlineExceededMessage)
	}
}

func TestSearchTextStopsInsideOneLine(t *testing.T) {
	const checks = 100 // More checks than files and lines, so that only a check inside the line can end the call.
	line := bytes.Repeat([]byte("a"), 4<<20)
	fsys := boundedFS{name: "long.txt", bytes: line}
	costly := boundedCall(t, searchTextTool, `{"pattern":"(a?){200}b"}`)
	for name, params := range map[string]string{
		"no match":            `{"pattern":"(a?){200}b"}`,
		"false match at end":  `{"pattern":"a$"}`,
		"false match of line": `{"pattern":"^a+$","case_sensitive":false}`,
	} {
		ctx := &countedContext{Context: t.Context(), checks: checks}
		got := ExecuteTool(ctx, fsys, boundedCall(t, searchTextTool, params), ToolLimits{GrepMaxResults: 1})
		assertDeadlineExceeded(t, name, got)
	}

	// One of three calls must end in time, because another process can hold the host.
	for range 3 {
		limit, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		got := ExecuteTool(t.Context(), fsys, costly, ToolLimits{CallDeadline: 200 * time.Millisecond})
		late := limit.Err()
		cancel()
		assertDeadlineExceeded(t, "deadline of 200 ms", got)
		if late == nil {
			return
		}
	}
	t.Error("a call with a deadline of 200 ms took more than 2 s")
}

// TestSearchTextChecksDeadlineOften bounds the characters that a match reads after the end of the call. The most
// costly pattern that the limit permits needs more than one millisecond for each character.
func TestSearchTextChecksDeadlineOften(t *testing.T) {
	const checks, maxRunes = 4, 1024
	text := strings.Repeat("a", 4096)
	reader := &deadlineReader{
		ctx: &countedContext{Context: t.Context(), checks: checks}, text: strings.NewReader(text),
	}
	if regexp.MustCompile("a+b").MatchReader(reader) {
		t.Error("the pattern matched")
	}
	if read := len(text) - reader.text.Len(); read > maxRunes {
		t.Errorf("the match read %d characters in %d checks, want at most %d", read, checks, maxRunes)
	}
	if maxPlainLineBytes > maxRunes {
		t.Errorf("a line of %d bytes has no check, want at most %d", maxPlainLineBytes, maxRunes)
	}
}

func TestSearchFilesStopsInsideOneDirectory(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	call := boundedCall(t, "search_files", `{"pattern":"**"}`)
	got := ExecuteTool(ctx, cancelAfterListFS{cancel: cancel}, call, ToolLimits{})
	if got.Success || got.Error == nil || *got.Error != canceledMessage {
		t.Errorf("search_files after the end of the call = %+v, want %s", got, canceledMessage)
	}
}

// cancelAfterListFS ends the call when it returns the entries of its only directory.
type cancelAfterListFS struct{ cancel context.CancelFunc }

func (cancelAfterListFS) Read(context.Context, string, int) ([]byte, error) { return nil, nil }

func (f cancelAfterListFS) List(context.Context, string) ([]PortalEntry, error) {
	f.cancel()
	return []PortalEntry{{Name: "a.txt"}, {Name: "b.txt"}}, nil
}

func TestSearchTextLongLineMatchesSame(t *testing.T) {
	patterns := []string{
		"^start", "^middle", "end$", "^end$", `\bmiddle\b`, `\biddle`, `\Bend\b`, "MIDDLE", "(?i)MIDDLE", "(?i)ſtart",
		"^$", "", "x{3}end$", "absent", "start$",
		"a|end$", `漢`, `\x{FFFD}`, `^start.*end$`, `^start\s.*middle`, `[^x]end`,
	}
	for _, length := range []int{
		maxPlainLineBytes - 1, maxPlainLineBytes, maxPlainLineBytes + 1, 4096, 4097,
	} {
		const head, tail = "start 漢 ", " middle \ufffd end"
		line := head + strings.Repeat("x", length-len(head)-len(tail)) + tail
		walker := searchWalker{ctx: t.Context()}
		for _, pattern := range patterns {
			re := regexp.MustCompile(pattern)
			got, err := walker.matchLine(re, line)
			if want := re.MatchString(line); err != nil || got != want {
				t.Errorf("%q on %d bytes = %t, %v; want %t", pattern, length, got, err, want)
			}
		}
	}
}

func TestSearchFilesFindsEachName(t *testing.T) {
	file := &fstest.MapFile{Data: []byte("needle\n")}
	fsys := treeFS{root: portalTreeRoot, source: fstest.MapFS{
		"portal/März.txt": file, "portal/漢.txt": file, "portal/ünter/漢.txt": file, "portal/😀.txt": file,
		"portal/a.txt": file, "portal/dir/c.txt": file, "portal/x\ny/c.txt": file, "portal/app/[id].txt": file,
		"portal/.git/config": file,
	}}
	all := []string{
		"März.txt", "a.txt", "app/[id].txt", "dir/c.txt", "x\ny/c.txt", "ünter/漢.txt", "漢.txt", "😀.txt",
	}
	search := func(pattern, path string) l0.ToolCallResult {
		params := `{"pattern":` + string(mustJSONString(pattern)) + `,"path":` + string(mustJSONString(path)) + `}`
		return ExecuteTool(t.Context(), fsys, searchCall(t, "s", "search_files", params), searchLimits())
	}
	for _, tt := range []struct {
		pattern, path string
		want          []string
	}{
		{"März.txt", ".", []string{"März.txt"}},
		{"漢*", ".", []string{"漢.txt"}},
		{"**/漢.txt", ".", []string{"ünter/漢.txt", "漢.txt"}},
		{"*", "ünter", []string{"ünter/漢.txt"}},
		{"😀.txt", ".", []string{"😀.txt"}},
		{"{漢,a}.txt", ".", []string{"a.txt", "漢.txt"}},
		{"**", ".", all},
		{"**/c.txt", ".", []string{"dir/c.txt", "x\ny/c.txt"}},
		{"./a.txt", ".", []string{"a.txt"}},
		{"dir//c.txt", ".", []string{"dir/c.txt"}},
		{"app/[[]id].txt", ".", []string{"app/[id].txt"}},
		{"dir[!a]c.txt", ".", nil},
		{"a.txt/", ".", nil},
		{"./.git/config", ".", nil},
		{".//.git//*", ".", nil},
	} {
		got := search(tt.pattern, tt.path)
		if files := decodeSearchFiles(t, got.Data); !got.Success || !slices.Equal(files, tt.want) {
			t.Errorf("%q in %q = %q (error %v), want %q", tt.pattern, tt.path, files, got.Error, tt.want)
		}
	}
	for pattern, want := range map[string]string{
		"./../a.txt": PathDeniedMessage, ".//../a.txt": PathDeniedMessage, "dir/../a.txt": PathDeniedMessage,
		"//a.txt": PathDeniedMessage, `\[id\].txt`: PathDeniedMessage, `app/\[id\].txt`: unsupportedGlobSyntax,
		"[[:alpha:]].txt": unsupportedGlobSyntax,
		// The bound counts the pattern as it was sent.
		strings.Repeat("./", MaxSearchPatternBytes/2) + "a": invalidPatternMessage,
	} {
		if got := search(pattern, "."); got.Success || got.Error == nil || *got.Error != want {
			t.Errorf("%.40q = %+v, want %s", pattern, got, want)
		}
	}

	limits := searchLimits()
	limits.GrepExcludeDirs = []string{"ünter*"}
	matches := searchMatches(t, fsys, limits)
	if len(matches) != len(all)-1 || slices.ContainsFunc(matches, func(match searchTextMatch) bool {
		return strings.HasPrefix(match.File, "ünter/")
	}) {
		t.Errorf("search_text with an excluded directory = %+v", matches)
	}
}
