package l0

import (
	"cmp"
	"errors"
	"fmt"
	pathpkg "path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const (
	gitIgnoreFileName    = ".gitignore"
	gitIgnoreDoubleStar  = "**"
	gitIgnoreSegmentGlob = "[^/]*"
	gitIgnoreCharGlob    = "[^/]"

	gitIgnoreClassNeverMatch = `[^\x{0}-\x{10FFFF}]`
	gitIgnoreRuneNUL         = 0x00
	gitIgnoreRuneTab         = 0x09
	gitIgnoreRuneCarriage    = 0x0d
	gitIgnoreRuneUnitSep     = 0x1f
	gitIgnoreRuneSpace       = 0x20
	gitIgnoreRuneTilde       = 0x7e
	gitIgnoreRuneDelete      = 0x7f
)

// GitIgnoreMatcher matches paths against the tracked base .gitignore files.
type GitIgnoreMatcher struct {
	index         map[gitIgnoreIndexKey][]gitIgnoreIndexedPattern
	ancestorCache sync.Map
}

type gitIgnoreIndexKey struct {
	baseDir  string
	anchored bool
	dirOnly  bool
}

type gitIgnoreIndexedPattern struct {
	order   int
	pattern gitIgnorePattern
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
	index := make(map[gitIgnoreIndexKey][]gitIgnoreIndexedPattern)
	order := 0
	for _, file := range files {
		parsed, parseErr := parseIgnoreFile(file)
		if parseErr != nil {
			return nil, parseErr
		}
		if order+len(parsed) > GitIgnorePatternCap {
			return nil, fmt.Errorf("gitignore patterns exceed %d", GitIgnorePatternCap)
		}
		for i := range parsed {
			pattern := parsed[i]
			key := gitIgnoreIndexKey{
				baseDir: pattern.baseDir, anchored: pattern.anchored, dirOnly: pattern.dirOnly,
			}
			index[key] = append(index[key], gitIgnoreIndexedPattern{order: order, pattern: pattern})
			order++
		}
	}
	return &GitIgnoreMatcher{index: index}, nil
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

type gitIgnoreClassRange struct {
	low  rune
	high rune
}

type gitIgnoreClassParser struct {
	pattern  string
	index    int
	ranges   []gitIgnoreClassRange
	previous rune
	hasPrev  bool
	first    bool
	never    bool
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
	if index >= len(pattern) {
		return "", 0, false
	}
	parser := gitIgnoreClassParser{pattern: pattern, index: index, first: true}
	end, valid := parser.parse()
	if !valid {
		return "", 0, false
	}
	if parser.never {
		return gitIgnoreClassNeverMatch, end + 1, true
	}
	return renderGitIgnoreClass(parser.ranges, negated), end + 1, true
}

func (p *gitIgnoreClassParser) parse() (int, bool) {
	for p.index < len(p.pattern) {
		if p.pattern[p.index] == ']' && !p.first {
			return p.index, true
		}
		if !p.parseElement() {
			return 0, false
		}
		p.first = false
	}
	return 0, false
}

func (p *gitIgnoreClassParser) parseElement() bool {
	c := p.pattern[p.index]
	if c == '\\' {
		return p.parseEscapedLiteral()
	}
	if c == '-' && p.hasPrev && p.index+1 < len(p.pattern) && p.pattern[p.index+1] != ']' {
		return p.parseRange()
	}
	if c == '[' && p.index+1 < len(p.pattern) && p.pattern[p.index+1] == ':' {
		return p.parsePosixClass()
	}
	r, size := utf8.DecodeRuneInString(p.pattern[p.index:])
	p.addLiteral(r)
	p.index += size
	return true
}

func (p *gitIgnoreClassParser) parseEscapedLiteral() bool {
	if p.index+1 >= len(p.pattern) {
		return false
	}
	r, size := utf8.DecodeRuneInString(p.pattern[p.index+1:])
	p.addLiteral(r)
	p.index += 1 + size
	return true
}

func (p *gitIgnoreClassParser) addLiteral(r rune) {
	p.ranges = append(p.ranges, gitIgnoreClassRange{low: r, high: r})
	p.previous = r
	p.hasPrev = true
}

func (p *gitIgnoreClassParser) parseRange() bool {
	start := p.previous
	p.index++
	end, next, ok := decodeGitIgnoreClassChar(p.pattern, p.index)
	if !ok {
		return false
	}
	p.index = next
	if end >= start {
		p.ranges = append(p.ranges, gitIgnoreClassRange{low: start, high: end})
	}
	p.hasPrev = false
	p.previous = 0
	return true
}

func decodeGitIgnoreClassChar(pattern string, index int) (value rune, next int, ok bool) {
	if pattern[index] == '\\' {
		index++
		if index >= len(pattern) {
			return 0, 0, false
		}
	}
	value, size := utf8.DecodeRuneInString(pattern[index:])
	return value, index + size, true
}

func (p *gitIgnoreClassParser) parsePosixClass() bool {
	start := p.index
	rest := p.pattern[start+2:]
	closeOffset := strings.IndexByte(rest, ']')
	if closeOffset < 0 {
		return false
	}
	inner := rest[:closeOffset]
	if !strings.HasSuffix(inner, ":") {
		p.index = start + 1
		p.addLiteral('[')
		return true
	}
	p.index = start + 2 + closeOffset + 1
	p.hasPrev = false
	p.previous = 0
	name := strings.TrimSuffix(inner, ":")
	ranges, ok := gitIgnorePosixClassRanges(name)
	if !ok {
		p.never = true
		return true
	}
	p.ranges = append(p.ranges, ranges...)
	return true
}

func gitIgnorePosixClassRanges(name string) ([]gitIgnoreClassRange, bool) {
	switch name {
	case "alnum":
		return []gitIgnoreClassRange{{'0', '9'}, {'A', 'Z'}, {'a', 'z'}}, true
	case "alpha":
		return []gitIgnoreClassRange{{'A', 'Z'}, {'a', 'z'}}, true
	case "blank":
		return []gitIgnoreClassRange{{gitIgnoreRuneTab, gitIgnoreRuneTab}, {' ', ' '}}, true
	case "cntrl":
		return []gitIgnoreClassRange{
			{gitIgnoreRuneNUL, gitIgnoreRuneUnitSep}, {gitIgnoreRuneDelete, gitIgnoreRuneDelete},
		}, true
	case "digit":
		return []gitIgnoreClassRange{{'0', '9'}}, true
	case "graph":
		return []gitIgnoreClassRange{{'!', gitIgnoreRuneTilde}}, true
	case "lower":
		return []gitIgnoreClassRange{{'a', 'z'}}, true
	case "print":
		return []gitIgnoreClassRange{{gitIgnoreRuneSpace, gitIgnoreRuneTilde}}, true
	case "punct":
		return []gitIgnoreClassRange{{'!', '/'}, {':', '@'}, {'[', '`'}, {'{', gitIgnoreRuneTilde}}, true
	case "space":
		return []gitIgnoreClassRange{
			{gitIgnoreRuneTab, gitIgnoreRuneCarriage}, {gitIgnoreRuneSpace, gitIgnoreRuneSpace},
		}, true
	case "upper":
		return []gitIgnoreClassRange{{'A', 'Z'}}, true
	case "xdigit":
		return []gitIgnoreClassRange{{'0', '9'}, {'A', 'F'}, {'a', 'f'}}, true
	default:
		return nil, false
	}
}

func renderGitIgnoreClass(ranges []gitIgnoreClassRange, negated bool) string {
	normalized := normalizeGitIgnoreClassRanges(ranges, negated)
	if !negated && len(normalized) == 0 {
		return gitIgnoreClassNeverMatch
	}
	var out strings.Builder
	if negated {
		out.WriteString("[^")
	} else {
		out.WriteByte('[')
	}
	for _, span := range normalized {
		writeGitIgnoreRange(&out, span)
	}
	out.WriteByte(']')
	return out.String()
}

func normalizeGitIgnoreClassRanges(ranges []gitIgnoreClassRange, negated bool) []gitIgnoreClassRange {
	normalized := make([]gitIgnoreClassRange, 0, len(ranges)+1)
	for _, span := range ranges {
		normalized = appendNormalizedRange(normalized, span, negated)
	}
	if negated {
		normalized = append(normalized, gitIgnoreClassRange{low: '/', high: '/'})
	}
	slices.SortFunc(normalized, func(left, right gitIgnoreClassRange) int {
		if order := cmp.Compare(left.low, right.low); order != 0 {
			return order
		}
		return cmp.Compare(left.high, right.high)
	})
	return mergeGitIgnoreRanges(normalized)
}

func appendNormalizedRange(
	out []gitIgnoreClassRange, span gitIgnoreClassRange, includeSlash bool,
) []gitIgnoreClassRange {
	if span.high < span.low {
		return out
	}
	if includeSlash || span.high < '/' || span.low > '/' {
		return append(out, span)
	}
	if span.low < '/' {
		out = append(out, gitIgnoreClassRange{low: span.low, high: '/' - 1})
	}
	if span.high > '/' {
		out = append(out, gitIgnoreClassRange{low: '/' + 1, high: span.high})
	}
	return out
}

func mergeGitIgnoreRanges(ranges []gitIgnoreClassRange) []gitIgnoreClassRange {
	if len(ranges) == 0 {
		return nil
	}
	merged := make([]gitIgnoreClassRange, 0, len(ranges))
	current := ranges[0]
	for _, next := range ranges[1:] {
		if next.low <= current.high+1 {
			if next.high > current.high {
				current.high = next.high
			}
			continue
		}
		merged = append(merged, current)
		current = next
	}
	return append(merged, current)
}

func writeGitIgnoreRange(out *strings.Builder, span gitIgnoreClassRange) {
	out.WriteString(`\x{`)
	out.WriteString(strconv.FormatInt(int64(span.low), 16))
	if span.high != span.low {
		out.WriteString(`}-\x{`)
		out.WriteString(strconv.FormatInt(int64(span.high), 16))
	}
	out.WriteByte('}')
}

// Match reports whether a repository-relative path is ignored.
func (m *GitIgnoreMatcher) Match(path string, isDir bool) bool {
	if m == nil || path == "" || !utf8.ValidString(path) {
		return false
	}
	segments := strings.Split(path, "/")
	for i := 1; i < len(segments); i++ {
		prefix := strings.Join(segments[:i], "/")
		if m.ancestorIgnored(prefix) {
			return true
		}
	}
	return m.matchOne(path, isDir)
}

func (m *GitIgnoreMatcher) ancestorIgnored(prefix string) bool {
	if cached, ok := m.ancestorCache.Load(prefix); ok {
		if ignored, valid := cached.(bool); valid {
			return ignored
		}
	}
	ignored := m.matchOne(prefix, true)
	m.ancestorCache.Store(prefix, ignored)
	return ignored
}

func (m *GitIgnoreMatcher) matchOne(path string, isDir bool) bool {
	matched := false
	negated := false
	bestOrder := 0
	check := func(patterns []gitIgnoreIndexedPattern) {
		for _, entry := range patterns {
			if matched && entry.order <= bestOrder {
				continue
			}
			if !entry.pattern.matches(path, isDir) {
				continue
			}
			matched = true
			bestOrder = entry.order
			negated = entry.pattern.negated
		}
	}
	visit := func(baseDir string) {
		check(m.index[gitIgnoreIndexKey{baseDir: baseDir}])
		check(m.index[gitIgnoreIndexKey{baseDir: baseDir, anchored: true}])
		if isDir {
			check(m.index[gitIgnoreIndexKey{baseDir: baseDir, dirOnly: true}])
			check(m.index[gitIgnoreIndexKey{baseDir: baseDir, anchored: true, dirOnly: true}])
		}
	}
	visitGitIgnoreBaseDirs(path, visit)
	return matched && !negated
}

func visitGitIgnoreBaseDirs(path string, visit func(string)) {
	visit("")
	for i := range len(path) {
		if path[i] == '/' {
			visit(path[:i])
		}
	}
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
