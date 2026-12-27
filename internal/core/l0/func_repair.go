package l0

import (
	"regexp"
	"strings"
)

const (
	repairExtractObject     = "extract_json_object"
	repairNewlinesInStrings = "newlines_in_strings"
)

var (
	trailingCommaObjectPattern = regexp.MustCompile(`,([` + jsSpaceClass + `]*\})`)
	trailingCommaArrayPattern  = regexp.MustCompile(`,([` + jsSpaceClass + `]*\])`)
	unquotedKeyPattern         = regexp.MustCompile(
		`(\{|,)[` + jsSpaceClass + `]*([a-zA-Z_][a-zA-Z0-9_]*)[` + jsSpaceClass + `]*:`)
	keyColonPattern = regexp.MustCompile(`^[` + jsSpaceClass + `]*:`)
)

// RepairResult is a repaired JSON text and the names of the repairs that changed it.
type RepairResult struct {
	Repaired       string   `json:"repaired"`
	AppliedRepairs []string `json:"appliedRepairs"`
}

type repairRule struct {
	name    string
	applies func(string) bool
	repair  func(string) string
}

func repairRules() []repairRule {
	rule := func(name string, pattern *regexp.Regexp, replacement string) repairRule {
		return repairRule{
			name:    name,
			applies: pattern.MatchString,
			repair:  func(input string) string { return pattern.ReplaceAllString(input, replacement) },
		}
	}
	return []repairRule{
		rule("trailing_comma_object", trailingCommaObjectPattern, "${1}"),
		rule("trailing_comma_array", trailingCommaArrayPattern, "${1}"),
		{name: "single_quotes", applies: hasSingleQuotedKey, repair: quoteSingleQuotedKeys},
		rule("unquoted_keys", unquotedKeyPattern, `${1}"${2}":`),
		{
			name:    "line_comments",
			applies: func(input string) bool { return strings.Contains(input, "//") },
			repair:  stripLineComments,
		},
		{
			name:    "block_comments",
			applies: func(input string) bool { return strings.Contains(input, "/*") },
			repair:  stripBlockComments,
		},
		{
			name:    "escaped_quotes",
			applies: func(input string) bool { return strings.Contains(input, `\'`) },
			repair:  func(input string) string { return strings.ReplaceAll(input, `\'`, "'") },
		},
		{
			name:    repairNewlinesInStrings,
			applies: func(input string) bool { return strings.Contains(input, "\n") },
			repair:  escapeNewlinesInStrings,
		},
	}
}

// singleQuotedKeys returns the byte ranges of 'text' spans that a colon follows.
// The reference pattern uses a look-ahead for the colon, which the Go regular expression engine lacks.
func singleQuotedKeys(input string) [][2]int {
	var spans [][2]int
	for start := 0; start < len(input); start++ {
		if input[start] != '\'' {
			continue
		}
		length := strings.IndexByte(input[start+1:], '\'')
		if length < 0 {
			break
		}
		end := start + 1 + length
		if keyColonPattern.MatchString(input[end+1:]) {
			spans = append(spans, [2]int{start, end})
			start = end
		}
	}
	return spans
}

func hasSingleQuotedKey(input string) bool { return len(singleQuotedKeys(input)) > 0 }

func quoteSingleQuotedKeys(input string) string {
	var out strings.Builder
	last := 0
	for _, span := range singleQuotedKeys(input) {
		out.WriteString(input[last:span[0]])
		out.WriteByte('"')
		out.WriteString(input[span[0]+1 : span[1]])
		out.WriteByte('"')
		last = span[1] + 1
	}
	out.WriteString(input[last:])
	return out.String()
}

// stripLineComments removes // comments outside double-quoted JSON strings.
func stripLineComments(input string) string {
	return stripCommentsOutsideStrings(input, false)
}

// stripBlockComments removes /* ... */ comments outside double-quoted JSON strings.
func stripBlockComments(input string) string {
	// Text after the last end mark has no complete comment. A search for an end mark there scans the rest of the
	// text for each start mark.
	const endMark = "*/"
	last := strings.LastIndex(input, endMark)
	if last < 0 {
		return input
	}
	last += len(endMark)
	return stripCommentsOutsideStrings(input[:last], true) + input[last:]
}

func stripCommentsOutsideStrings(input string, block bool) string {
	var out strings.Builder
	out.Grow(len(input))
	for i := 0; i < len(input); {
		if input[i] == '"' {
			end := scanJSONStringEnd(input, i)
			out.WriteString(input[i:end])
			i = end
			continue
		}
		if skip := commentSpanLen(input[i:], block); skip > 0 {
			i += skip
			continue
		}
		out.WriteByte(input[i])
		i++
	}
	return out.String()
}

// scanJSONStringEnd returns the exclusive index after the JSON string starting at start.
func scanJSONStringEnd(input string, start int) int {
	for i := start + 1; i < len(input); i++ {
		if input[i] == '\\' {
			i++
			continue
		}
		if input[i] == '"' {
			return i + 1
		}
	}
	return len(input)
}

func commentSpanLen(rest string, block bool) int {
	if !block && strings.HasPrefix(rest, "//") {
		if nl := strings.IndexByte(rest, '\n'); nl >= 0 {
			return nl
		}
		return len(rest)
	}
	if block && strings.HasPrefix(rest, "/*") {
		if end := strings.Index(rest[len("/*"):], "*/"); end >= 0 {
			return end + len("/*") + len("*/")
		}
	}
	return 0
}

// escapeNewlinesInStrings escapes a newline inside a JSON string with a scan that tracks the string context.
func escapeNewlinesInStrings(input string) string {
	var out strings.Builder
	inString, escaped := false, false
	for _, char := range input {
		if inString && char == '\n' {
			out.WriteString(`\n`)
			continue
		}
		switch {
		case escaped:
			escaped = false
		case char == '\\':
			escaped = true
		case char == '"':
			inString = !inString
		}
		out.WriteRune(char)
	}
	return out.String()
}

// extractJSONObjectSpan returns the widest brace span of input, or input itself without one.
func extractJSONObjectSpan(input string) string {
	first, last := strings.IndexByte(input, '{'), strings.LastIndexByte(input, '}')
	if first < 0 || last < first {
		return input
	}
	return input[first : last+1]
}

// RepairJSON repairs the common JSON mistakes of a model output. It reports the repairs that changed the text.
// The reference keeps match state in global patterns, so it can skip a repair after an earlier call.
// This port has no such state.
func RepairJSON(input string) RepairResult {
	repaired := jsTrim(input)
	applied := []string{}
	if extracted := extractJSONObjectSpan(repaired); extracted != repaired {
		repaired = extracted
		applied = append(applied, repairExtractObject)
	}
	for _, rule := range repairRules() {
		if !rule.applies(repaired) {
			continue
		}
		before := repaired
		repaired = rule.repair(repaired)
		if before != repaired {
			applied = append(applied, rule.name)
		}
	}
	return RepairResult{Repaired: repaired, AppliedRepairs: applied}
}
