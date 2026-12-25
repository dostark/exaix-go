package broker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

	defaultGrepResults     = 50
	patternParamKey        = "pattern"
	caseSensitiveParamKey  = "case_sensitive"
	patternRequiredMessage = "pattern is required"
	invalidPatternMessage  = "invalid search pattern"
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
	globRe      *regexp.Regexp
	excludeDirs []string
	maxResults  int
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
	globRe, err := compileGlob(rawPattern)
	if err != nil {
		return toolFailure(call.ID, err.Error())
	}
	walker := searchWalker{ctx: ctx, fsys: fsys, root: root, globRe: globRe}
	if err := walker.walkFiles(root, "", 0); err != nil {
		return searchWalkFailure(call.ID, rawPath, err)
	}
	slices.Sort(walker.files)
	return encodeSearchFiles(call.ID, walker.files, limits.MaxResultBytes)
}

func (w *searchWalker) walkFiles(dir, relative string, depth int) error {
	entries, err := w.list(dir, depth)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if w.limit {
			return nil
		}
		if !w.beginEntry() {
			return nil
		}
		if err := w.visitFileEntry(dir, relative, depth, entry); err != nil {
			return err
		}
	}
	return nil
}

func (w *searchWalker) visitFileEntry(dir, relative string, depth int, entry PortalEntry) error {
	if !validEntryName(entry.Name) {
		return nil
	}
	childRelative := joinSearchPath(relative, entry.Name)
	if entry.IsDir {
		if depth < MaxWalkDepth && !excludedDir(entry.Name, w.excludeDirs) {
			return w.walkFiles(joinSearchPath(dir, entry.Name), childRelative, depth+1)
		}
		return nil
	}
	if w.globRe.MatchString(childRelative) {
		w.files = append(w.files, joinResultPath(w.root, childRelative))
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

func encodeSearchFiles(id string, files []string, maxBytes int) l0.ToolCallResult {
	if files == nil {
		files = []string{}
	}
	encoded, err := marshalData(searchFilesData{Files: files})
	if err != nil {
		return toolFailure(id, err.Error())
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		files = truncateSearchFiles(files, maxBytes)
		encoded, err = marshalData(searchFilesData{Files: files})
		if err != nil {
			return toolFailure(id, err.Error())
		}
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		return toolFailure(id, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: id, Success: true, Data: encoded}
}

func truncateSearchFiles(files []string, maxBytes int) []string {
	if len(files) == 0 || maxBytes <= 0 {
		return files
	}
	best := longestPrefix(len(files), func(middle int) bool {
		encoded, err := marshalData(searchFilesData{Files: files[:middle]})
		return err == nil && len(encoded) <= maxBytes
	})
	return files[:best]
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
		maxResults = defaultGrepResults
	}
	walker := searchWalker{
		ctx: ctx, fsys: fsys, root: root, excludeDirs: limits.GrepExcludeDirs,
		maxResults: maxResults, matches: []searchTextMatch{},
	}
	if err := walker.walkText(root, "", 0, re); err != nil {
		return searchWalkFailure(call.ID, rawPath, err)
	}
	slices.SortFunc(walker.matches, compareSearchMatch)
	return encodeSearchMatches(call.ID, walker.matches, limits.MaxResultBytes)
}

func (w *searchWalker) walkText(dir, relative string, depth int, re *regexp.Regexp) error {
	entries, err := w.list(dir, depth)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if w.limit || len(w.matches) >= w.maxResults {
			w.limit = true
			return nil
		}
		if !w.beginEntry() {
			return nil
		}
		if err := w.visitTextEntry(dir, relative, depth, re, entry); err != nil {
			return err
		}
	}
	return nil
}

func (w *searchWalker) visitTextEntry(
	dir, relative string, depth int, re *regexp.Regexp, entry PortalEntry,
) error {
	if !validEntryName(entry.Name) {
		return nil
	}
	childRelative := joinSearchPath(relative, entry.Name)
	if entry.IsDir {
		if depth < MaxWalkDepth && !excludedDir(entry.Name, w.excludeDirs) {
			return w.walkText(joinSearchPath(dir, entry.Name), childRelative, depth+1, re)
		}
		return nil
	}
	return w.scanFile(joinResultPath(w.root, childRelative), re)
}

func (w *searchWalker) scanFile(name string, re *regexp.Regexp) error {
	if err := w.ctx.Err(); err != nil {
		return err
	}
	data, err := w.fsys.Read(w.ctx, name, MaxSearchFileBytes)
	if err != nil {
		if ctxErr := searchContextError(w.ctx, err); ctxErr != nil {
			return ctxErr
		}
		return nil
	}
	if len(data) > MaxSearchFileBytes {
		data = data[:MaxSearchFileBytes]
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	text := replaceInvalidUTF8(data)
	lines := strings.Split(text, "\n")
	for index, line := range lines {
		if index == len(lines)-1 && line == "" && strings.HasSuffix(text, "\n") {
			break
		}
		if !re.MatchString(line) {
			continue
		}
		w.matches = append(w.matches, searchTextMatch{
			File: name, Line: index + 1, Content: strings.TrimSpace(line),
		})
		if len(w.matches) >= w.maxResults {
			w.limit = true
			return nil
		}
	}
	return nil
}

func compareSearchMatch(left, right searchTextMatch) int {
	if order := strings.Compare(left.File, right.File); order != 0 {
		return order
	}
	return left.Line - right.Line
}

func encodeSearchMatches(id string, matches []searchTextMatch, maxBytes int) l0.ToolCallResult {
	if matches == nil {
		matches = []searchTextMatch{}
	}
	encoded, err := marshalData(matches)
	if err != nil {
		return toolFailure(id, err.Error())
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		matches = truncateSearchMatches(matches, maxBytes)
		encoded, err = marshalData(matches)
		if err != nil {
			return toolFailure(id, err.Error())
		}
	}
	if maxBytes > 0 && len(encoded) > maxBytes {
		return toolFailure(id, resultTooLargeMessage)
	}
	return l0.ToolCallResult{ID: id, Success: true, Data: encoded}
}

func truncateSearchMatches(matches []searchTextMatch, maxBytes int) []searchTextMatch {
	if len(matches) == 0 || maxBytes <= 0 {
		return matches
	}
	best := longestPrefix(len(matches), func(middle int) bool {
		encoded, err := marshalData(matches[:middle])
		return err == nil && len(encoded) <= maxBytes
	})
	return matches[:best]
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
	if err.Error() == unsupportedGlobSyntax {
		return toolFailure(id, err.Error())
	}
	return toolFailure(id, toolErrorText("Directory: "+rawPath, err))
}
