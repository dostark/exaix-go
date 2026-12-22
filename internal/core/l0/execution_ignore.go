package l0

import (
	"errors"
	"fmt"
	pathpkg "path"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

const (
	gitIgnoreFileName    = ".gitignore"
	gitIgnoreDoubleStar  = "**"
	gitIgnoreSegmentGlob = "[^/]*"
	gitIgnoreCharGlob    = "[^/]"
)

// GitIgnoreMatcher matches paths against the tracked base .gitignore files.
type GitIgnoreMatcher struct {
	patterns []gitIgnorePattern
}

type gitIgnorePattern struct {
	baseDir        string
	negated        bool
	dirOnly        bool
	anchored       bool
	pathMatcher    *regexp.Regexp
	segmentMatcher *regexp.Regexp
}

type ignoreFile struct {
	baseDir string
	content []byte
	depth   int
}

// NewGitIgnoreMatcher compiles the patterns of the tracked base .gitignore files.
func NewGitIgnoreMatcher(base TreeManifest) (*GitIgnoreMatcher, error) {
	if err := validateTreeManifest(base); err != nil {
		return nil, err
	}
	files, err := collectIgnoreFiles(base)
	if err != nil {
		return nil, err
	}
	patterns := make([]gitIgnorePattern, 0)
	for _, file := range files {
		parsed, err := parseIgnoreFile(file)
		if err != nil {
			return nil, err
		}
		if len(patterns)+len(parsed) > GitIgnorePatternCap {
			return nil, fmt.Errorf("gitignore patterns exceed %d", GitIgnorePatternCap)
		}
		patterns = append(patterns, parsed...)
	}
	return &GitIgnoreMatcher{patterns: patterns}, nil
}

func collectIgnoreFiles(base TreeManifest) ([]ignoreFile, error) {
	files := make([]ignoreFile, 0)
	for _, entry := range base.Entries {
		if entry.Kind != TreeEntryKindFile || pathpkg.Base(entry.Path) != gitIgnoreFileName {
			continue
		}
		if !utf8.Valid(entry.Content) {
			return nil, errors.New("gitignore content is not valid UTF-8")
		}
		dir := pathpkg.Dir(entry.Path)
		if dir == "." {
			dir = ""
		}
		depth := 0
		if dir != "" {
			depth = strings.Count(dir, "/") + 1
		}
		files = append(files, ignoreFile{baseDir: dir, content: entry.Content, depth: depth})
	}
	slices.SortFunc(files, compareIgnoreFiles)
	return files, nil
}

func compareIgnoreFiles(left, right ignoreFile) int {
	if left.depth != right.depth {
		return left.depth - right.depth
	}
	return strings.Compare(left.baseDir, right.baseDir)
}

func parseIgnoreFile(file ignoreFile) ([]gitIgnorePattern, error) {
	text := string(file.content)
	lineCount := strings.Count(text, "\n")
	if text != "" && text[len(text)-1] != '\n' {
		lineCount++
	}
	if lineCount > GitIgnoreFileLineCap {
		return nil, fmt.Errorf("gitignore %q has %d lines, over %d",
			file.baseDir, lineCount, GitIgnoreFileLineCap)
	}
	patterns := make([]gitIgnorePattern, 0)
	for line := range strings.SplitSeq(text, "\n") {
		pattern, ok, err := parseGitIgnoreLine(file.baseDir, line)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		if len(patterns) >= GitIgnoreFilePatternCap {
			return nil, fmt.Errorf("gitignore %q patterns exceed %d",
				file.baseDir, GitIgnoreFilePatternCap)
		}
		patterns = append(patterns, pattern)
	}
	return patterns, nil
}

func parseGitIgnoreLine(baseDir, raw string) (gitIgnorePattern, bool, error) {
	line := trimUnescapedTrailingSpaces(strings.TrimSuffix(raw, "\r"))
	if line == "" || strings.HasPrefix(line, "#") {
		return gitIgnorePattern{}, false, nil
	}
	var negated bool
	line, negated = stripIgnorePrefix(line)
	if line == "" {
		return gitIgnorePattern{}, false, nil
	}
	dirOnly := false
	if strings.HasSuffix(line, "/") {
		dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if line == "" {
		return gitIgnorePattern{}, false, nil
	}
	anchored := false
	if strings.HasPrefix(line, "/") {
		anchored = true
		line = line[1:]
	}
	if line == "" {
		return gitIgnorePattern{}, false, nil
	}
	if strings.Contains(line, "/") {
		anchored = true
	}
	return compileIgnorePattern(baseDir, line, negated, dirOnly, anchored)
}

func stripIgnorePrefix(line string) (string, bool) {
	switch {
	case strings.HasPrefix(line, "!"):
		return line[1:], true
	case strings.HasPrefix(line, `\#`), strings.HasPrefix(line, `\!`):
		return line[1:], false
	default:
		return line, false
	}
}

func compileIgnorePattern(
	baseDir, line string, negated, dirOnly, anchored bool,
) (gitIgnorePattern, bool, error) {
	expression := "^" + compileGitIgnoreGlob(line) + "$"
	compiled, err := regexp.Compile(expression)
	if err != nil {
		return gitIgnorePattern{}, false, err
	}
	pattern := gitIgnorePattern{baseDir: baseDir, negated: negated, dirOnly: dirOnly, anchored: anchored}
	if anchored {
		pattern.pathMatcher = compiled
	} else {
		pattern.segmentMatcher = compiled
	}
	return pattern, true, nil
}

func trimUnescapedTrailingSpaces(line string) string {
	end := len(line)
	for end > 0 && line[end-1] == ' ' {
		if trailingBackslashCount(line[:end-1])%2 == 1 {
			break
		}
		end--
	}
	return line[:end]
}

func trailingBackslashCount(text string) int {
	count := 0
	for i := len(text) - 1; i >= 0 && text[i] == '\\'; i-- {
		count++
	}
	return count
}

func compileGitIgnoreGlob(pattern string) string {
	var out strings.Builder
	for index := 0; index < len(pattern); {
		index = writeGitIgnoreToken(&out, pattern, index)
	}
	return out.String()
}

func writeGitIgnoreToken(out *strings.Builder, pattern string, index int) int {
	switch pattern[index] {
	case '\\':
		return writeGitIgnoreEscape(out, pattern, index)
	case '*':
		return writeGitIgnoreStar(out, pattern, index)
	case '?':
		out.WriteString(gitIgnoreCharGlob)
		return index + 1
	case '[':
		return writeGitIgnoreClass(out, pattern, index)
	default:
		r, size := utf8.DecodeRuneInString(pattern[index:])
		out.WriteString(regexp.QuoteMeta(string(r)))
		return index + size
	}
}

func writeGitIgnoreEscape(out *strings.Builder, pattern string, index int) int {
	if index+1 >= len(pattern) {
		out.WriteString(`\\`)
		return index + 1
	}
	r, size := utf8.DecodeRuneInString(pattern[index+1:])
	out.WriteString(regexp.QuoteMeta(string(r)))
	return index + 1 + size
}

func writeGitIgnoreStar(out *strings.Builder, pattern string, index int) int {
	if index+1 < len(pattern) && pattern[index+1] == '*' {
		if handled, next := writeGitIgnoreDoubleStar(out, pattern, index); handled {
			return next
		}
	}
	out.WriteString(gitIgnoreSegmentGlob)
	return index + 1
}

func writeGitIgnoreDoubleStar(
	out *strings.Builder, pattern string, index int,
) (handled bool, next int) {
	atBoundaryStart := index == 0 || pattern[index-1] == '/'
	after := index + len(gitIgnoreDoubleStar)
	atBoundaryEnd := after == len(pattern) || pattern[after] == '/'
	if !atBoundaryStart || !atBoundaryEnd {
		return false, index
	}
	if after == len(pattern) {
		out.WriteString(".*")
		return true, after
	}
	out.WriteString("(?:.*/)?")
	return true, after + 1
}

func writeGitIgnoreClass(out *strings.Builder, pattern string, index int) int {
	class, next, ok := parseGitIgnoreClass(pattern, index)
	if !ok {
		out.WriteString(`\[`)
		return index + 1
	}
	out.WriteString(class)
	return next
}

func parseGitIgnoreClass(pattern string, start int) (class string, next int, ok bool) {
	index := start + 1
	if index >= len(pattern) {
		return "", 0, false
	}
	negated := false
	if pattern[index] == '!' || pattern[index] == '^' {
		negated = true
		index++
	}
	content, closing, found := scanGitIgnoreClass(pattern, index)
	if !found || content.Len() == 0 {
		return "", 0, false
	}
	if negated {
		return "[^" + content.String() + "/]", closing + 1, true
	}
	return "[" + content.String() + "]", closing + 1, true
}

func scanGitIgnoreClass(pattern string, start int) (strings.Builder, int, bool) {
	var content strings.Builder
	for index := start; index < len(pattern); index++ {
		c := pattern[index]
		if c == '\\' {
			if index+1 >= len(pattern) {
				return content, 0, false
			}
			index++
			writeClassLiteral(&content, pattern[index])
			continue
		}
		if c == ']' {
			if index == start {
				content.WriteString(`\]`)
				continue
			}
			return content, index, true
		}
		if c == '[' {
			content.WriteByte('\\')
		}
		content.WriteByte(c)
	}
	return content, 0, false
}

func writeClassLiteral(content *strings.Builder, c byte) {
	switch c {
	case '\\', ']', '-', '^', '[':
		content.WriteByte('\\')
		content.WriteByte(c)
	default:
		content.WriteByte(c)
	}
}

// Match reports whether a repository-relative path is ignored.
func (m *GitIgnoreMatcher) Match(path string, isDir bool) bool {
	if m == nil || path == "" || !utf8.ValidString(path) {
		return false
	}
	segments := strings.Split(path, "/")
	for i := 1; i < len(segments); i++ {
		prefix := strings.Join(segments[:i], "/")
		if m.matchOne(prefix, true) {
			return true
		}
	}
	return m.matchOne(path, isDir)
}

func (m *GitIgnoreMatcher) matchOne(path string, isDir bool) bool {
	ignored := false
	for i := range m.patterns {
		if m.patterns[i].matches(path, isDir) {
			ignored = !m.patterns[i].negated
		}
	}
	return ignored
}

func (p *gitIgnorePattern) matches(path string, isDir bool) bool {
	relative := path
	if p.baseDir != "" {
		if !strings.HasPrefix(path, p.baseDir+"/") {
			return false
		}
		relative = path[len(p.baseDir)+1:]
	}
	if relative == "" {
		return false
	}
	if p.anchored {
		return matchAnchoredPath(p.pathMatcher, relative, p.dirOnly, isDir)
	}
	return matchSegment(p.segmentMatcher, relative, p.dirOnly, isDir)
}

func matchAnchoredPath(matcher *regexp.Regexp, relative string, dirOnly, isDir bool) bool {
	if dirOnly && !isDir {
		return false
	}
	return matcher.MatchString(relative)
}

func matchSegment(matcher *regexp.Regexp, relative string, dirOnly, isDir bool) bool {
	if dirOnly && !isDir {
		return false
	}
	base := relative
	if _, after, found := strings.CutLast(relative, "/"); found {
		base = after
	}
	if base == "" {
		return false
	}
	return matcher.MatchString(base)
}

// FilterIgnoredNew removes new paths ignored by the tracked base .gitignore files.
// It fails closed on malformed manifests or tracked .gitignore content.
func FilterIgnoredNew(
	base, after TreeManifest, changes []TreeChange,
) (kept []TreeChange, dropped []string, err error) {
	matcher, err := NewGitIgnoreMatcher(base)
	if err != nil {
		return nil, nil, fmt.Errorf("base ignore rules: %w", err)
	}
	if err := validateTreeManifest(after); err != nil {
		return nil, nil, fmt.Errorf("after tree: %w", err)
	}
	basePaths := make(map[string]struct{}, len(base.Entries))
	for _, entry := range base.Entries {
		basePaths[entry.Path] = struct{}{}
	}
	afterEntries := make(map[string]TreeEntry, len(after.Entries))
	for _, entry := range after.Entries {
		afterEntries[entry.Path] = entry
	}
	kept = make([]TreeChange, 0, len(changes))
	for _, change := range changes {
		if change.Op != TreeChangeCreate {
			kept = append(kept, change)
			continue
		}
		if _, tracked := basePaths[change.Path]; tracked {
			kept = append(kept, change)
			continue
		}
		isDir := false
		if entry, ok := afterEntries[change.Path]; ok {
			isDir = entry.Kind == TreeEntryKindDir
		}
		if matcher.Match(change.Path, isDir) {
			dropped = append(dropped, change.Path)
			continue
		}
		kept = append(kept, change)
	}
	slices.Sort(dropped)
	return kept, dropped, nil
}
