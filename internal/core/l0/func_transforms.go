package l0

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	headerLinePattern = regexp.MustCompile(
		`(?m)(^|[\r\x{2028}\x{2029}])(#{1,6} ` + jsDotClass + `+)\n([^\n#])`)
	firstHeaderPattern  = regexp.MustCompile(`^(#[` + jsSpaceClass + `]` + jsDotClass + `+?)\n`)
	startsWithHeaderRe  = regexp.MustCompile(`^#{1,6}[` + jsSpaceClass + `]`)
	templatePlaceholder = regexp.MustCompile(`\{\{(\w+)\}\}`)
)

// Passthrough returns its input unchanged.
func Passthrough(input string) string { return input }

func normalizeMarkdownHeaders(input string) string {
	return headerLinePattern.ReplaceAllString(input, "${1}${2}\n\n${3}")
}

func startsWithHeader(input string) bool {
	return startsWithHeaderRe.MatchString(jsTrimStart(input))
}

// MergeAsContext joins step outputs under numbered step headings. A title heading of the first input leads the result.
func MergeAsContext(inputs []string) string {
	if len(inputs) == 0 {
		return ""
	}
	prefix := ""
	updated := slices.Clone(inputs)
	if match := firstHeaderPattern.FindStringSubmatch(updated[0]); match != nil {
		prefix = match[1] + "\n\n"
		updated[0] = updated[0][len(match[0]):]
	}
	hasHeaderInput := slices.ContainsFunc(updated, startsWithHeader)
	parts := make([]string, len(updated))
	for index, input := range updated {
		normalized := normalizeMarkdownHeaders(input)
		separator := ""
		if (index == 0 && prefix != "") || startsWithHeader(normalized) {
			separator = "\n"
		}
		parts[index] = fmt.Sprintf("## Step %d\n%s%s", index+1, separator, normalized)
	}
	output := prefix + strings.Join(parts, "\n\n")
	if hasHeaderInput && !strings.HasSuffix(output, "\n") {
		output += "\n"
	}
	return output
}

// ExtractSection returns the body of the first level two section whose heading contains sectionName.
func ExtractSection(input, sectionName string) (string, error) {
	inSection := false
	var content []string
	for line := range strings.SplitSeq(input, "\n") {
		heading := strings.HasPrefix(line, "## ")
		if !inSection && heading && strings.Contains(line, sectionName) {
			inSection = true
			continue
		}
		if inSection && heading {
			break
		}
		if inSection {
			content = append(content, line)
		}
	}
	if !inSection {
		return "", ReferenceError("Section '" + sectionName + "' not found")
	}
	for len(content) > 0 && jsTrim(content[0]) == "" {
		content = content[1:]
	}
	for len(content) > 0 && jsTrim(content[len(content)-1]) == "" {
		content = content[:len(content)-1]
	}
	return strings.Join(content, "\n"), nil
}

// AppendToRequest labels the original request and a step output.
func AppendToRequest(request, stepOutput string) string {
	requestPart := "Original:"
	if request != "" {
		requestPart = "Original: " + request
	}
	outputPart := "Step Output:"
	if stepOutput != "" {
		outputPart = "Step Output: " + stepOutput
	}
	return requestPart + "\n\n" + outputPart
}

// templateValue renders a JSON value like the reference: strings and scalars as text, null and containers as JSON.
func templateValue(raw json.RawMessage) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	switch {
	case strings.HasPrefix(trimmed, `"`):
		var text string
		err := json.Unmarshal(raw, &text)
		return text, err
	case strings.HasPrefix(trimmed, "{"), strings.HasPrefix(trimmed, "["):
		var out bytes.Buffer
		err := json.Compact(&out, raw)
		return out.String(), err
	case trimmed == "null", trimmed == "true", trimmed == "false":
		return trimmed, nil
	}
	number, err := strconv.ParseFloat(trimmed, 64)
	if err != nil {
		return "", errors.New("template context values must be JSON values")
	}
	return jsNumberString(number), nil
}

// TemplateFill replaces each {{name}} placeholder with its context value, one name after the other.
// Values are literal text. Go has no replacement pattern syntax.
func TemplateFill(template string, context map[string]json.RawMessage) (string, error) {
	var variables []string
	for _, match := range templatePlaceholder.FindAllStringSubmatch(template, -1) {
		if !slices.Contains(variables, match[1]) {
			variables = append(variables, match[1])
		}
	}
	result := template
	for _, variable := range variables {
		raw, ok := context[variable]
		if !ok {
			return "", ReferenceError("Missing context variable: " + variable)
		}
		value, err := templateValue(raw)
		if err != nil {
			return "", err
		}
		result = strings.ReplaceAll(result, "{{"+variable+"}}", value)
	}
	return result, nil
}
