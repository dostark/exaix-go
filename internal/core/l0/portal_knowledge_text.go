package l0

import (
	"regexp"
	"slices"
	"strings"

	"golang.org/x/text/unicode/norm"
)

var (
	absoluteOrDrivePattern = regexp.MustCompile(`^(?:/|[a-zA-Z]:)`)
	controlFormatPattern   = regexp.MustCompile(`[\p{Cc}\p{Cf}]`)
	controlFormatRuns      = regexp.MustCompile(`[\p{Cc}\p{Cf}]+`)
	termSeparatorPattern   = regexp.MustCompile(`[^\p{L}\p{N}]+`)
	spaceRunPattern        = regexp.MustCompile(`[` + jsSpaceClass + `]+`)
	markdownEscapePattern  = regexp.MustCompile("([\\\\`*_{}\\[\\]()#+\\-.!>|])")
)

// NormalizePortalPath cleans a portal relative path without a file system access.
// The second result is false for an absolute path, a control character, a parent step or an empty path.
func NormalizePortalPath(portalPath string) (string, bool) {
	slashPath := strings.ReplaceAll(norm.NFKC.String(portalPath), `\`, "/")
	if absoluteOrDrivePattern.MatchString(slashPath) || controlFormatPattern.MatchString(slashPath) {
		return "", false
	}
	var parts []string
	for part := range strings.SplitSeq(slashPath, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	if len(parts) == 0 || slices.Contains(parts, "..") {
		return "", false
	}
	return strings.Join(parts, "/"), true
}

// normalizePortalPaths keeps the paths that NormalizePortalPath accepts.
func normalizePortalPaths(paths []string) []string {
	normalized := make([]string, 0, len(paths))
	for _, portalPath := range paths {
		if clean, ok := NormalizePortalPath(portalPath); ok {
			normalized = append(normalized, clean)
		}
	}
	return normalized
}

// SanitizePortalKnowledgeText puts portal prose on one line and escapes the Markdown characters.
func SanitizePortalKnowledgeText(value string) string {
	text := controlFormatRuns.ReplaceAllString(norm.NFKC.String(value), " ")
	text = jsTrim(spaceRunPattern.ReplaceAllString(text, " "))
	return markdownEscapePattern.ReplaceAllString(text, `\$1`)
}

// terms splits a text into the set of its lower case letter and digit runs.
func terms(value string) map[string]struct{} {
	set := map[string]struct{}{}
	for _, term := range termSeparatorPattern.Split(strings.ToLower(norm.NFKC.String(value)), -1) {
		if term != "" {
			set[term] = struct{}{}
		}
	}
	return set
}

// matchedTermCount counts the query terms that each field contains.
func matchedTermCount(query map[string]struct{}, fields []string) int {
	count := 0
	for _, field := range fields {
		fieldTerms := terms(field)
		for term := range query {
			if _, ok := fieldTerms[term]; ok {
				count++
			}
		}
	}
	return count
}
