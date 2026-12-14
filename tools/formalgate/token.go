package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// tokenKind is the lexical class of a Dafny token.
type tokenKind int

const (
	kindIdent tokenKind = iota
	kindNumber
	kindString
	kindChar
	kindPunct
)

// lexeme is the source text of one token.
type lexeme string

// attributeOpen opens an attribute such as {:axiom}. The lexer keeps it as one token.
const attributeOpen lexeme = "{:"

// Escape lengths: a backslash and one character, and the hex digits of a \uXXXX escape.
const (
	escapeLength  = 2
	unicodeDigits = 4
)

// Lexical markers.
const (
	lineComment  = "//"
	blockOpen    = "/*"
	blockClose   = "*/"
	verbatimOpen = `@"`
)

// token is one Dafny token with its position as Dafny reports one: a 1-based line and a 0-based
// column in UTF-16 code units. Text holds the source bytes unchanged.
type token struct {
	kind tokenKind
	text lexeme
	line int
	col  int
}

// operators are the multi-character operators, longest first, so that a layout change
// cannot split one of them into two tokens.
func operators() []string {
	return []string{
		"<==>", "==>", "<==", "!==", "::", ":=", ":|", ":-", "==", "!=", "<=", ">=",
		"&&", "||", "..", "!!", "=>", "->", "<-",
	}
}

// lexer walks a Dafny source and tracks the position of its cursor.
type lexer struct {
	src  string
	pos  int
	line int
	col  int
}

// tokenize splits a Dafny source into tokens and drops comments and white space.
// It never fails: an unterminated literal or comment ends at the end of the source.
func tokenize(src string) []token {
	lx := &lexer{src: src, line: 1}
	var tokens []token
	for lx.pos < len(lx.src) {
		rest := lx.src[lx.pos:]
		r, size := utf8.DecodeRuneInString(rest)
		switch {
		case unicode.IsSpace(r):
			lx.advance(size)
		case strings.HasPrefix(rest, lineComment):
			lx.skipLine()
		case strings.HasPrefix(rest, blockOpen):
			lx.skipBlock()
		default:
			tokens = append(tokens, lx.next(rest, r))
		}
	}
	return tokens
}

func (lx *lexer) next(rest string, r rune) token {
	start := token{line: lx.line, col: lx.col}
	var n int
	switch {
	case isIdentStart(r):
		start.kind, n = kindIdent, identLength(rest)
	case unicode.IsDigit(r):
		start.kind, n = kindNumber, numberLength(rest)
	case r == '"':
		start.kind, n = kindString, stringLength(rest)
	case strings.HasPrefix(rest, verbatimOpen):
		start.kind, n = kindString, verbatimLength(rest)
	case r == '\'' && charLength(rest) > 0:
		start.kind, n = kindChar, charLength(rest)
	default:
		start.kind, n = kindPunct, punctLength(rest)
	}
	start.text = lexeme(rest[:n])
	lx.advance(n)
	return start
}

// advance moves the cursor by n bytes and keeps the line and column current. The column counts
// UTF-16 code units, as Dafny's does, so a character outside the Basic Multilingual Plane
// counts two.
func (lx *lexer) advance(n int) {
	for _, r := range lx.src[lx.pos : lx.pos+n] {
		if r == '\n' {
			lx.line++
			lx.col = 0
			continue
		}
		lx.col += max(utf16.RuneLen(r), 1)
	}
	lx.pos += n
}

func (lx *lexer) skipLine() {
	end := strings.IndexByte(lx.src[lx.pos:], '\n')
	if end < 0 {
		end = len(lx.src) - lx.pos
	}
	lx.advance(end)
}

// skipBlock skips a block comment. Dafny block comments nest.
func (lx *lexer) skipBlock() {
	depth := 0
	n := 0
	rest := lx.src[lx.pos:]
	for n < len(rest) {
		switch {
		case strings.HasPrefix(rest[n:], blockOpen):
			depth++
			n += len(blockOpen)
		case strings.HasPrefix(rest[n:], blockClose):
			depth--
			n += len(blockClose)
			if depth == 0 {
				lx.advance(n)
				return
			}
		default:
			_, size := utf8.DecodeRuneInString(rest[n:])
			n += size
		}
	}
	lx.advance(n)
}

func isIdentStart(r rune) bool {
	return r == '_' || unicode.IsLetter(r)
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || unicode.IsDigit(r) || r == '?' || r == '\''
}

func identLength(s string) int {
	n := 0
	for n < len(s) {
		r, size := utf8.DecodeRuneInString(s[n:])
		if n > 0 && !isIdentPart(r) {
			break
		}
		n += size
	}
	return n
}

// numberLength reads digits, letters and underscores, and a dot only before a digit, so that
// a range such as 1..2 stays three tokens.
func numberLength(s string) int {
	n := 0
	for n < len(s) {
		c := s[n]
		isDot := c == '.' && n+1 < len(s) && s[n+1] >= '0' && s[n+1] <= '9'
		if !isDot && c != '_' && !isASCIIAlnum(c) {
			break
		}
		n++
	}
	return n
}

func isASCIIAlnum(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func stringLength(s string) int {
	for n := 1; n < len(s); n++ {
		switch s[n] {
		case '\\':
			n++
		case '"':
			return n + 1
		}
	}
	return len(s)
}

// verbatimLength reads @"..." in which a doubled quote stands for one quote.
func verbatimLength(s string) int {
	for n := len(verbatimOpen); n < len(s); n++ {
		if s[n] != '"' {
			continue
		}
		if n+1 < len(s) && s[n+1] == '"' {
			n++
			continue
		}
		return n + 1
	}
	return len(s)
}

// charLength returns the length of a character literal at the start of s, or 0 when s does
// not start one. An identifier keeps its own primes, so a quote here never follows one.
func charLength(s string) int {
	n := 1
	if n < len(s) && s[n] == '\\' {
		n = escapeEnd(s, n)
	} else if n < len(s) {
		_, size := utf8.DecodeRuneInString(s[n:])
		n += size
	}
	if n > 0 && n < len(s) && s[n] == '\'' {
		return n + 1
	}
	return 0
}

// escapeEnd returns the end of the escape that starts at the backslash at i: \uXXXX, \U{...}
// or one escaped character. It returns 0 when the escape does not end.
func escapeEnd(s string, i int) int {
	switch {
	case i+1 >= len(s):
		return 0
	case s[i+1] == 'u':
		return min(i+escapeLength+unicodeDigits, len(s))
	case s[i+1] == 'U':
		end := strings.IndexByte(s[i:], '}')
		if end < 0 {
			return 0
		}
		return i + end + 1
	default:
		return i + escapeLength
	}
}

func punctLength(s string) int {
	if strings.HasPrefix(s, string(attributeOpen)) {
		return len(attributeOpen)
	}
	for _, op := range operators() {
		if strings.HasPrefix(s, op) {
			return len(op)
		}
	}
	_, size := utf8.DecodeRuneInString(s)
	return size
}

// canonical returns the canonical form of a Dafny source: its tokens with one space between
// them. Comments and layout do not change it. Every token, literals included, keeps its bytes.
func canonical(src string) string {
	tokens := tokenize(src)
	texts := make([]string, len(tokens))
	for i, tok := range tokens {
		texts[i] = string(tok.text)
	}
	return strings.Join(texts, " ")
}

// digest returns the SHA-256 of the canonical form, in hexadecimal.
func digest(src string) string {
	sum := sha256.Sum256([]byte(canonical(src)))
	return hex.EncodeToString(sum[:])
}
