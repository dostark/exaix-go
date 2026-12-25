package broker

import (
	"errors"
	"regexp"
	"strings"
)

const unsupportedGlobSyntax = "unsupported glob syntax"

var errUnsupportedGlobSyntax = errors.New(unsupportedGlobSyntax)

// MatchGlob reports whether one forward-slash relative path matches the supported glob dialect.
// It supports *, ?, [...], ** and one level of {a,b} alternatives. Extended globs and nested
// braces return the unsupported glob syntax error.
func MatchGlob(pattern, name string) (bool, error) {
	re, err := compileGlob(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(name), nil
}

func compileGlob(pattern string) (*regexp.Regexp, error) {
	if hasExtendedGlob(pattern) {
		return nil, errUnsupportedGlobSyntax
	}
	fragment, err := globFragment(pattern)
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile("^" + fragment + "$")
	if err != nil {
		return nil, errUnsupportedGlobSyntax
	}
	return re, nil
}

func hasExtendedGlob(pattern string) bool {
	for _, marker := range []string{"@(", "!(", "+(", "*(", "?("} {
		if strings.Contains(pattern, marker) {
			return true
		}
	}
	return false
}

func globFragment(pattern string) (string, error) {
	var out strings.Builder
	for index := 0; index < len(pattern); {
		next, err := writeGlobToken(&out, pattern, index)
		if err != nil {
			return "", err
		}
		index = next
	}
	return out.String(), nil
}

func writeGlobToken(out *strings.Builder, pattern string, index int) (int, error) {
	switch pattern[index] {
	case '{':
		return writeGlobBrace(out, pattern, index)
	case '}':
		return 0, errUnsupportedGlobSyntax
	case '[':
		return writeGlobClass(out, pattern, index)
	case '*':
		return writeGlobStar(out, pattern, index), nil
	case '?':
		out.WriteString("[^/]")
		return index + 1, nil
	default:
		out.WriteString(regexp.QuoteMeta(string(pattern[index])))
		return index + 1, nil
	}
}

func writeGlobBrace(out *strings.Builder, pattern string, start int) (int, error) {
	end := strings.IndexByte(pattern[start+1:], '}')
	if end < 0 {
		return 0, errUnsupportedGlobSyntax
	}
	end += start + 1
	body := pattern[start+1 : end]
	if strings.ContainsAny(body, "{}") {
		return 0, errUnsupportedGlobSyntax
	}
	alternatives := strings.Split(body, ",")
	out.WriteString("(?:")
	for position, alternative := range alternatives {
		if position > 0 {
			out.WriteByte('|')
		}
		fragment, err := globFragment(alternative)
		if err != nil {
			return 0, err
		}
		out.WriteString(fragment)
	}
	out.WriteByte(')')
	return end + 1, nil
}

func writeGlobStar(out *strings.Builder, pattern string, index int) int {
	if index+1 >= len(pattern) || pattern[index+1] != '*' {
		out.WriteString("[^/]*")
		return index + 1
	}
	index += 2
	for index < len(pattern) && pattern[index] == '*' {
		index++
	}
	if index < len(pattern) && pattern[index] == '/' {
		out.WriteString("(?:.*/)?")
		return index + 1
	}
	out.WriteString(".*")
	return index
}

func writeGlobClass(out *strings.Builder, pattern string, start int) (int, error) {
	end := start + 1
	if end < len(pattern) && (pattern[end] == '!' || pattern[end] == '^') {
		end++
	}
	for end < len(pattern) && pattern[end] != ']' {
		end++
	}
	if end >= len(pattern) {
		return 0, errUnsupportedGlobSyntax
	}
	body := pattern[start+1 : end]
	if err := writeGlobClassBody(out, body); err != nil {
		return 0, err
	}
	return end + 1, nil
}

func writeGlobClassBody(out *strings.Builder, body string) error {
	if body == "" || body == "!" {
		return errUnsupportedGlobSyntax
	}
	out.WriteByte('[')
	if body[0] == '!' || body[0] == '^' {
		out.WriteByte('^')
		body = body[1:]
	}
	for index := range len(body) {
		switch body[index] {
		case '\\', ']', '[', '^':
			out.WriteByte('\\')
			out.WriteByte(body[index])
		default:
			out.WriteByte(body[index])
		}
	}
	out.WriteByte(']')
	return nil
}
