package broker

import (
	"errors"
	"path"
	"regexp"
	"strings"
	"unicode/utf8"
)

const unsupportedGlobSyntax = "unsupported glob syntax"

var errUnsupportedGlobSyntax = errors.New(unsupportedGlobSyntax)

// compileGlob translates a pattern for the relative names of a walk. The caller refuses a pattern that can leave
// the search root.
func compileGlob(pattern string) (*regexp.Regexp, error) {
	if hasExtendedGlob(pattern) {
		return nil, errUnsupportedGlobSyntax
	}
	cleaned := path.Clean(pattern)
	if strings.HasSuffix(pattern, "/") {
		// The pattern names a directory. Without the separator it can match a file.
		cleaned += "/"
	}
	fragment, err := globFragment(cleaned)
	if err != nil {
		return nil, err
	}
	re, err := regexp.Compile("(?s)^" + fragment + "$")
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
	case '}', '\\':
		return 0, errUnsupportedGlobSyntax
	case '[':
		return writeGlobClass(out, pattern, index)
	case '*':
		return writeGlobStar(out, pattern, index), nil
	case '?':
		out.WriteString("[^/]")
		return index + 1, nil
	default:
		_, size := utf8.DecodeRuneInString(pattern[index:])
		out.WriteString(regexp.QuoteMeta(pattern[index : index+size]))
		return index + size, nil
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
	if body == "" || body == "!" || body == "^" || strings.Contains(body, "[:") {
		return errUnsupportedGlobSyntax
	}
	out.WriteByte('[')
	if body[0] == '!' || body[0] == '^' {
		// The separator is a range, so that a hyphen after it stays a character.
		out.WriteString("^/-/")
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
