package journalstore

import "strings"

// ddlTokens splits SQL text into tokens without comments. Words fold to lower case and quoted text is
// kept as written, so a comment marker inside a literal cannot hide a later clause.
func ddlTokens(source string) []string {
	tokens := make([]string, 0)
	for rest := source; rest != ""; {
		token, remaining := nextToken(rest)
		if token != "" {
			tokens = append(tokens, token)
		}
		rest = remaining
	}
	return tokens
}

// nextToken returns the first token of source and the text after it. A comment or a space is no token.
func nextToken(source string) (token, rest string) {
	switch {
	case strings.HasPrefix(source, "--"):
		return "", after(source, "\n")
	case strings.HasPrefix(source, "/*"):
		return "", after(source[len("/*"):], "*/")
	case strings.IndexByte(" \t\r\n\f", source[0]) >= 0:
		return "", source[1:]
	case strings.IndexByte("'\"`", source[0]) >= 0:
		return quoted(source, source[0])
	case source[0] == '[':
		return quoted(source, ']')
	default:
		return word(source)
	}
}

// after returns the text that follows the first marker, or nothing when the marker is missing.
func after(source, marker string) string {
	_, rest, _ := strings.Cut(source, marker)
	return rest
}

// quoted returns one quoted token with its marks. A doubled closing mark stays inside the token.
func quoted(source string, closing byte) (token, rest string) {
	for index := 1; index < len(source); index++ {
		if source[index] != closing {
			continue
		}
		if index+1 < len(source) && source[index+1] == closing {
			index++
			continue
		}
		return source[:index+1], source[index+1:]
	}
	return source, ""
}

// word returns one run of name characters with ASCII letters in lower case, or one punctuation byte.
func word(source string) (token, rest string) {
	end := 0
	for end < len(source) && isNameByte(source[end]) {
		end++
	}
	if end == 0 {
		return source[:1], source[1:]
	}
	return lowerASCII(source[:end]), source[end:]
}

// lowerASCII folds ASCII letters only, as SQLite compares names. Unicode folding would accept a name that
// SQLite treats as another one.
func lowerASCII(text string) string {
	return strings.Map(func(char rune) rune {
		if char >= 'A' && char <= 'Z' {
			return char + ('a' - 'A')
		}
		return char
	}, text)
}

func isNameByte(char byte) bool {
	return char == '_' || char == '$' || char >= 0x80 ||
		(char >= '0' && char <= '9') || (char >= 'a' && char <= 'z') || (char >= 'A' && char <= 'Z')
}

// pinnedDDLTokens is the accepted activity definition, as SQLite stores it.
func pinnedDDLTokens() []string {
	statements := splitSchemaStatements(journalSchemaSQL)
	tokens := ddlTokens(statements[0])
	for index := 0; index+2 < len(tokens); index++ {
		if tokens[index] == "if" && tokens[index+1] == "not" && tokens[index+2] == "exists" {
			return append(tokens[:index:index], tokens[index+3:]...)
		}
	}
	return tokens
}
