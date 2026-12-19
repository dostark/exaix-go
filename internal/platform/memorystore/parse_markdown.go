package memorystore

import "strings"

const (
	examplesHeader     = "**Examples:**"
	tagsHeader         = "**Tags:**"
	alternativesHeader = "**Alternatives considered:**"
	idMarkerPrefix     = "<!-- id: "
	idMarkerSuffix     = " -->"
)

type markdownPattern struct {
	ID          string
	Name        string
	Description string
	Examples    []string
	Tags        []string
}

type markdownDecision struct {
	ID           string
	Date         string
	Decision     string
	Rationale    string
	Alternatives []string
	Tags         []string
}

func splitSections(content string) [][]string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	sections := make([][]string, 0)
	current := make([]string, 0)
	for _, line := range lines {
		if strings.HasPrefix(line, "## ") {
			if len(current) > 0 {
				sections = append(sections, current)
			}
			current = []string{line}
			continue
		}
		if current != nil {
			current = append(current, line)
		}
	}
	if len(current) > 0 {
		sections = append(sections, current)
	}
	return sections
}

func takeIDMarker(lines []string) (id string, content []string) {
	content = make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if id == "" && strings.HasPrefix(trimmed, idMarkerPrefix) && strings.HasSuffix(trimmed, idMarkerSuffix) {
			id = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, idMarkerPrefix), idMarkerSuffix))
			continue
		}
		content = append(content, line)
	}
	return id, content
}

func bodyUntilMarker(lines []string, markers ...string) string {
	end := len(lines)
	for index, line := range lines {
		for _, marker := range markers {
			if strings.HasPrefix(line, marker) {
				end = index
				break
			}
		}
		if end != len(lines) {
			break
		}
	}
	return strings.TrimSpace(strings.Join(lines[:end], "\n"))
}

func parseListLine(lines []string, prefix string) []string {
	for _, line := range lines {
		if !strings.HasPrefix(line, prefix) {
			continue
		}
		rest := strings.TrimSpace(strings.TrimPrefix(line, prefix))
		if rest == "" {
			return nil
		}
		parts := strings.Split(rest, ", ")
		values := make([]string, 0, len(parts))
		for _, part := range parts {
			if trimmed := strings.TrimSpace(part); trimmed != "" {
				values = append(values, trimmed)
			}
		}
		return values
	}
	return nil
}

func parseExamples(lines []string) []string {
	start := -1
	for index, line := range lines {
		if strings.HasPrefix(line, examplesHeader) {
			start = index
			break
		}
	}
	if start < 0 {
		return nil
	}
	examples := make([]string, 0)
	for _, line := range lines[start+1:] {
		if strings.HasPrefix(line, "**") || strings.TrimSpace(line) == "" {
			break
		}
		if rest, ok := strings.CutPrefix(line, "- "); ok {
			examples = append(examples, rest)
		}
	}
	return examples
}

func parsePatternsMarkdown(content string) []markdownPattern {
	patterns := make([]markdownPattern, 0)
	for _, section := range splitSections(content) {
		name := strings.TrimSpace(strings.TrimPrefix(section[0], "## "))
		id, lines := takeIDMarker(section[1:])
		description := bodyUntilMarker(lines, examplesHeader, tagsHeader)
		if name == "" || description == "" {
			continue
		}
		patterns = append(patterns, markdownPattern{
			ID: id, Name: name, Description: description,
			Examples: parseExamples(lines), Tags: parseListLine(lines, tagsHeader),
		})
	}
	return patterns
}

func parseDecisionHeader(header string) (date, decision string, ok bool) {
	rest := strings.TrimPrefix(header, "## ")
	date, decision, ok = strings.Cut(rest, ": ")
	if !ok || len(date) != len("2006-01-02") {
		return "", "", false
	}
	return date, strings.TrimSpace(decision), true
}

func parseDecisionsMarkdown(content string) []markdownDecision {
	decisions := make([]markdownDecision, 0)
	for _, section := range splitSections(content) {
		date, decision, ok := parseDecisionHeader(section[0])
		if !ok {
			continue
		}
		id, lines := takeIDMarker(section[1:])
		decisions = append(decisions, markdownDecision{
			ID: id, Date: date, Decision: decision,
			Rationale:    bodyUntilMarker(lines, alternativesHeader, tagsHeader),
			Alternatives: parseListLine(lines, alternativesHeader),
			Tags:         parseListLine(lines, tagsHeader),
		})
	}
	return decisions
}
