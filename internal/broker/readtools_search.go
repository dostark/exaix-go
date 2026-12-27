package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
)

const (
	// MaxWalkEntries bounds the entries one search tool visits.
	MaxWalkEntries = 20000
	// MaxWalkDepth bounds the directory depth one search tool descends.
	MaxWalkDepth = 32
	// MaxSearchFileBytes bounds the bytes one search tool scans per file.
	MaxSearchFileBytes = 8 << 20
	// MaxSearchPatternBytes bounds the pattern of a file or text search. A short pattern can compile to a
	// large program.
	MaxSearchPatternBytes = 512

	patternParamKey        = "pattern"
	caseSensitiveParamKey  = "case_sensitive"
	patternRequiredMessage = "pattern is required"
	invalidPatternMessage  = "invalid search pattern"
	maxBoundedLineRunes    = 4096

	// The most costly pattern of MaxSearchPatternBytes needs about 2 ms for each character. These two values
	// bound the text that a match reads after the end of the call.
	maxPlainLineBytes  = 256
	deadlineCheckRunes = 64
)

type searchFilesData struct {
	Files []string `json:"files"`
}

type searchTextMatch struct {
	File    string `json:"file"`
	Line    int    `json:"line"`
	Content string `json:"content"`
}

type searchWalker struct {
	ctx         context.Context
	fsys        PortalFS
	root        string
	excludeDirs []string
	maxResults  int
	maxFile     int
	maxContent  int
	content     int
	entries     int
	limit       bool
	files       []string
	matches     []searchTextMatch
}

func executeSearchFiles(
	ctx context.Context,
	fsys PortalFS,
	call l0.ProviderToolCall,
	limits ToolLimits,
) l0.ToolCallResult {
	rawPattern, ok := callStringParam(call, patternParamKey)
	if !ok || rawPattern == "" {
		return toolFailure(call.ID, patternRequiredMessage)
	}
	rawPath, ok := callPath(call, ".")
	if !ok {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	root, valid := validToolPath(rawPath)
	if !valid {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	if patternEscapes(rawPattern) {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	if len(rawPattern) > MaxSearchPatternBytes {
		return toolFailure(call.ID, invalidPatternMessage)
	}
	globRe, err := compileGlob(rawPattern)
	if err != nil {
		return toolFailure(call.ID, err.Error())
	}
	walker := searchWalker{ctx: ctx, fsys: fsys, root: root, maxContent: limits.MaxContentBytes}
	err = walker.walk(root, "", 0, func(childRelative string) error {
		if globRe.MatchString(childRelative) {
			walker.keepFile(joinResultPath(walker.root, childRelative))
		}
		return nil
	})
	if err != nil {
		return searchWalkFailure(call.ID, rawPath, err)
	}
	slices.Sort(walker.files)
	return encodeTruncatedSlice(call.ID, walker.files, limits.MaxResultBytes, func(items []string) any {
		return searchFilesData{Files: items}
	})
}

func (w *searchWalker) walk(dir, relative string, depth int, visit func(relative string) error) error {
	entries, err := w.list(dir, depth)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if ctxErr := w.ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if w.stopWalking() || !w.beginEntry() {
			return nil
		}
		if err := w.visitEntry(dir, relative, depth, entry, visit); err != nil {
			return err
		}
	}
	return nil
}

func (w *searchWalker) stopWalking() bool {
	if w.limit || (w.maxResults > 0 && len(w.matches) >= w.maxResults) {
		w.limit = true
		return true
	}
	return false
}

func (w *searchWalker) visitEntry(
	dir, relative string, depth int, entry PortalEntry, visit func(relative string) error,
) error {
	if !validEntryName(entry.Name) || l0.IsGitComponent(entry.Name) {
		return nil
	}
	childRelative := joinSearchPath(relative, entry.Name)
	if !entry.IsDir {
		return visit(childRelative)
	}
	if depth < MaxWalkDepth && !excludedDir(entry.Name, w.excludeDirs) {
		return w.walk(joinSearchPath(dir, entry.Name), childRelative, depth+1, visit)
	}
	return nil
}

func (w *searchWalker) list(dir string, depth int) ([]PortalEntry, error) {
	if err := w.ctx.Err(); err != nil {
		return nil, err
	}
	entries, err := w.fsys.List(w.ctx, dir)
	if err != nil {
		if ctxErr := searchContextError(w.ctx, err); ctxErr != nil {
			return nil, ctxErr
		}
		if depth == 0 {
			return nil, err
		}
		return nil, nil
	}
	slices.SortFunc(entries, func(left, right PortalEntry) int {
		return strings.Compare(left.Name, right.Name)
	})
	return entries, nil
}

func (w *searchWalker) beginEntry() bool {
	if w.entries >= MaxWalkEntries {
		w.limit = true
		return false
	}
	w.entries++
	return true
}

func validEntryName(name string) bool {
	return name != "" && !strings.ContainsAny(name, "/\\\x00") && name != "." && name != ".."
}

func joinSearchPath(base, name string) string {
	if base == "" || base == "." {
		return name
	}
	return base + "/" + name
}

func joinResultPath(root, relative string) string {
	if root == "" || root == "." {
		return relative
	}
	return path.Join(root, relative)
}

func excludedDir(name string, patterns []string) bool {
	for _, pattern := range patterns {
		if pattern == name {
			return true
		}
		if matched, err := path.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

func patternEscapes(pattern string) bool {
	if strings.ContainsRune(pattern, 0) || strings.HasPrefix(pattern, "/") ||
		strings.HasPrefix(pattern, "\\") {
		return true
	}
	if len(pattern) >= 2 && pattern[1] == ':' &&
		((pattern[0] >= 'A' && pattern[0] <= 'Z') || (pattern[0] >= 'a' && pattern[0] <= 'z')) {
		return true
	}
	segments := strings.FieldsFunc(pattern, func(r rune) bool { return r == '/' || r == '\\' })
	return slices.Contains(segments, "..")
}

func encodeTruncatedSlice[T any](id string, items []T, maxBytes int, wrap func([]T) any) l0.ToolCallResult {
	if items == nil {
		items = []T{}
	}
	encoded, err := marshalData(wrap(items))
	if err != nil {
		return toolFailure(id, err.Error())
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		best := longestPrefix(len(items), func(middle int) bool {
			candidate, marshalErr := marshalData(wrap(items[:middle]))
			return marshalErr == nil && len(candidate) <= maxBytes
		})
		encoded, err = marshalData(wrap(items[:best]))
		if err != nil {
			return toolFailure(id, err.Error())
		}
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		return toolFailure(id, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: id, Success: true, Data: encoded}
}

func executeSearchText(
	ctx context.Context,
	fsys PortalFS,
	call l0.ProviderToolCall,
	limits ToolLimits,
) l0.ToolCallResult {
	rawPattern, ok := callStringParam(call, patternParamKey)
	if !ok || rawPattern == "" {
		return toolFailure(call.ID, patternRequiredMessage)
	}
	rawPath, ok := callPath(call, ".")
	if !ok {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	root, valid := validToolPath(rawPath)
	if !valid {
		return toolFailure(call.ID, PathDeniedMessage)
	}
	if len(rawPattern) > MaxSearchPatternBytes {
		return toolFailure(call.ID, invalidPatternMessage)
	}
	pattern := rawPattern
	if !callBoolParam(call, caseSensitiveParamKey, true) {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return toolFailure(call.ID, invalidPatternMessage)
	}
	maxResults := limits.GrepMaxResults
	if maxResults <= 0 {
		maxResults = defaultToolGrepResults
	}
	walker := searchWalker{
		ctx: ctx, fsys: fsys, root: root, excludeDirs: limits.GrepExcludeDirs,
		maxResults: maxResults, matches: []searchTextMatch{},
		maxFile: min(limits.readBytes(), MaxSearchFileBytes), maxContent: limits.MaxContentBytes,
	}
	err = walker.walk(root, "", 0, func(childRelative string) error {
		return walker.scanFile(joinResultPath(walker.root, childRelative), re)
	})
	if err != nil {
		return searchWalkFailure(call.ID, rawPath, err)
	}
	slices.SortFunc(walker.matches, compareSearchMatch)
	return encodeTruncatedSlice(call.ID, walker.matches, limits.MaxResultBytes, func(items []searchTextMatch) any {
		return items
	})
}

func (w *searchWalker) scanFile(name string, re *regexp.Regexp) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	data, err := w.fsys.Read(w.ctx, name, w.maxFile)
	if err != nil {
		if ctxErr := searchContextError(w.ctx, err); ctxErr != nil {
			return ctxErr
		}
		return nil
	}
	if len(data) > w.maxFile {
		data = data[:w.maxFile]
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	number := 0
	for line := range strings.SplitSeq(strings.TrimSuffix(replaceInvalidUTF8(data), "\n"), "\n") {
		number++
		matched, matchErr := w.matchLine(re, line)
		if matchErr != nil {
			return matchErr
		}
		if matched && !w.keep(name, number, strings.TrimSpace(line)) {
			w.limit = true
			return nil
		}
	}
	return nil
}

// matchLine reports whether re matches line. It returns the context error when the call ended, because a match that
// stopped is not a result.
func (w *searchWalker) matchLine(re *regexp.Regexp, line string) (bool, error) {
	matched := false
	if len(line) <= maxPlainLineBytes {
		matched = re.MatchString(line)
	} else if prefix, _ := re.LiteralPrefix(); strings.Contains(line, prefix) {
		// The prefix search is fast, and MatchReader does not have it.
		matched = re.MatchReader(&deadlineReader{ctx: w.ctx, text: strings.NewReader(line)})
	}
	if err := w.ctx.Err(); err != nil {
		return false, err
	}
	return matched, nil
}

// deadlineReader reads text and ends early when its context ends.
type deadlineReader struct {
	ctx  context.Context
	text *strings.Reader
	read int
}

// ReadRune returns io.EOF at the end of the text or of the context.
func (r *deadlineReader) ReadRune() (char rune, size int, err error) {
	if r.read%deadlineCheckRunes == 0 && r.ctx.Err() != nil {
		return 0, 0, io.EOF
	}
	r.read++
	return r.text.ReadRune()
}

// keepFile records one path. It stops the walk when the kept paths exceed the content limit.
func (w *searchWalker) keepFile(name string) {
	if w.content += len(name); w.maxContent > 0 && w.content > w.maxContent {
		w.limit = true
		return
	}
	w.files = append(w.files, name)
}

// keep records one match and reports whether the walker has room for more. It copies the line, so that a
// match does not hold the text of its whole file.
func (w *searchWalker) keep(name string, number int, line string) bool {
	if w.maxContent > 0 {
		line = firstRunes(line, maxBoundedLineRunes)
		if w.content += len(line); w.content > w.maxContent {
			return false
		}
	}
	w.matches = append(w.matches, searchTextMatch{File: name, Line: number, Content: strings.Clone(line)})
	return len(w.matches) < w.maxResults
}

func firstRunes(text string, limit int) string {
	count := 0
	for offset := range text {
		if count == limit {
			return text[:offset]
		}
		count++
	}
	return text
}

func compareSearchMatch(left, right searchTextMatch) int {
	if order := strings.Compare(left.File, right.File); order != 0 {
		return order
	}
	return left.Line - right.Line
}

func callStringParam(call l0.ProviderToolCall, key string) (string, bool) {
	for _, param := range call.Input {
		if param.Key != key {
			continue
		}
		var value string
		if err := json.Unmarshal(param.Value, &value); err != nil {
			return "", false
		}
		return value, true
	}
	return "", false
}

func callBoolParam(call l0.ProviderToolCall, key string, fallback bool) bool {
	for _, param := range call.Input {
		if param.Key != key {
			continue
		}
		var value bool
		if err := json.Unmarshal(param.Value, &value); err != nil {
			return fallback
		}
		return value
	}
	return fallback
}

func searchContextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func searchWalkFailure(id, rawPath string, err error) l0.ToolCallResult {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return toolFailure(id, contextErrorText(err))
	}
	return toolFailure(id, toolErrorText("Directory: "+rawPath, err))
}
