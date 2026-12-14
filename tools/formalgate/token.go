package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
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

// Escape lengths: a backslash and one character, and the hex digits of a \uXXXX escape. An
// identifier that starts with a quote and has quoteIdentLong characters after it may hold any
// identifier characters.
const (
	escapeLength   = 2
	unicodeDigits  = 4
	quoteIdentLong = 3
)

// Lexical markers.
const (
	lineComment  = "//"
	blockOpen    = "/*"
	blockClose   = "*/"
	verbatimOpen = `@"`
	hexPrefix    = "0x"
)

// Dafny's white space, the identifier characters besides ASCII letters and digits, and the
// characters after a backslash in a one-character escape.
const (
	whiteSpace    = " \t\r\n"
	identSpecials = "'_?"
	simpleEscapes = `'"\0nrt`
)

// token is one Dafny token with its position as Dafny reports one: a 1-based line and a 0-based
// column in UTF-16 code units. Text holds the source bytes unchanged.
type token struct {
	kind tokenKind
	text lexeme
	line int
	col  int
}

// operators are the multi-character tokens of the Dafny 4.11.0 scanner, longest first. Dafny
// scans !!, <-, << and >> as single-character tokens, so they are not here. The token !in is
// separate: it needs a character after it that is not an identifier character.
func operators() []string {
	return []string{
		"<==>", "...", "-->", "<==", "==>", "{:", "::", ":=", ":|", ":-", "==", "!=", "<=", ">=",
		"&&", "||", "..", "=>", "->", "~>",
	}
}

// notIn is the one operator whose scan depends on the character after it.
const notIn = "!in"

// lexer walks a Dafny source and tracks the position of its cursor.
type lexer struct {
	src  string
	pos  int
	line int
	col  int
}

// tokenize splits a Dafny source into tokens as the Dafny 4.11.0 scanner does, and drops
// comments and white space. Dafny's white space is a space, a tab, a carriage return and a line
// feed. A character that starts no Dafny token becomes a token of its own, and Dafny rejects the
// file. The scan never fails: an unterminated literal or comment ends at the end of the source.
func tokenize(src string) []token {
	lx := &lexer{src: src, line: 1}
	var tokens []token
	for lx.pos < len(lx.src) {
		rest := lx.src[lx.pos:]
		switch {
		case strings.IndexByte(whiteSpace, rest[0]) >= 0:
			lx.advance(1)
		case strings.HasPrefix(rest, lineComment):
			lx.skipLine()
		case strings.HasPrefix(rest, blockOpen):
			lx.skipBlock()
		default:
			tokens = append(tokens, lx.next(rest))
		}
	}
	return tokens
}

// next scans the token at the start of rest. Like Dafny's scanner, it takes the longest token.
func (lx *lexer) next(rest string) token {
	start := token{line: lx.line, col: lx.col}
	var n int
	c := rest[0]
	switch {
	case c == '\'':
		start.kind, n = quoteToken(rest)
	case isIdentChar(c) && !isDigit(c):
		start.kind, n = kindIdent, identRun(rest)
	case isDigit(c):
		start.kind, n = kindNumber, numberLength(rest)
	case c == '"':
		start.kind, n = kindString, stringLength(rest)
	case strings.HasPrefix(rest, verbatimOpen):
		start.kind, n = kindString, verbatimLength(rest)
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

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

func isHexDigit(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}

// isIdentChar reports whether c is a Dafny identifier character: an ASCII letter or digit, or
// one of ' _ ?. Dafny letters are ASCII only.
func isIdentChar(c byte) bool {
	return isDigit(c) || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || strings.IndexByte(identSpecials, c) >= 0
}

// identRun returns the length of the run of identifier characters at the start of s.
func identRun(s string) int {
	n := 0
	for n < len(s) && isIdentChar(s[n]) {
		n++
	}
	return n
}

// quoteToken scans a token that starts with a quote. Dafny has two: a character literal, and an
// identifier such as ' or 'a or 'ab or 'a'b, which the grammar's ident rule allows. The longer
// one wins; they never have the same length.
func quoteToken(s string) (kind tokenKind, n int) {
	ident := quoteIdentLength(s)
	if c := charLength(s); c > ident {
		return kindChar, c
	}
	return kindIdent, ident
}

// quoteIdentLength follows the grammar: a quote and at most one identifier character; a quote
// and two, the second not a quote; or a quote and three or more.
func quoteIdentLength(s string) int {
	run := identRun(s[1:])
	switch {
	case run >= quoteIdentLong:
		return 1 + run
	case run == quoteIdentLong-1 && s[quoteIdentLong-1] != '\'':
		return quoteIdentLong
	default:
		return 1 + min(run, 1)
	}
}

// charLength returns the length of a character literal at the start of s, or 0 when s does
// not start one: a quote, one character or one escape of Dafny's list, and a quote.
func charLength(s string) int {
	if len(s) < len("'x") {
		return 0
	}
	n := 1
	if s[1] == '\\' {
		n = escapeEnd(s, 1)
	} else if s[1] != '\'' && s[1] != '\r' && s[1] != '\n' {
		_, size := utf8.DecodeRuneInString(s[1:])
		n += size
	}
	if n > 1 && n < len(s) && s[n] == '\'' {
		return n + 1
	}
	return 0
}

// escapeEnd returns the end of the escape that starts at the backslash at i, or 0 when no escape
// of Dafny's list starts there: \' \" \\ \0 \n \r \t, \u and four hex digits, or \U{hex}.
func escapeEnd(s string, i int) int {
	switch {
	case i+1 >= len(s):
		return 0
	case strings.IndexByte(simpleEscapes, s[i+1]) >= 0:
		return i + escapeLength
	case s[i+1] == 'u':
		end := i + escapeLength + unicodeDigits
		if end > len(s) || hexRun(s[i+escapeLength:end]) != unicodeDigits {
			return 0
		}
		return end
	case s[i+1] == 'U' && i+escapeLength < len(s) && s[i+escapeLength] == '{':
		start := i + escapeLength + 1
		if start >= len(s) || !isHexDigit(s[start]) {
			return 0
		}
		end := start + digitRun(s[start:], isHexDigit)
		if end >= len(s) || s[end] != '}' {
			return 0
		}
		return end + 1
	default:
		return 0
	}
}

// hexRun returns the number of hex digits at the start of s.
func hexRun(s string) int {
	n := 0
	for n < len(s) && isHexDigit(s[n]) {
		n++
	}
	return n
}

// digitRun returns the length of digits at the start of s, with single underscores between
// them: digit {['_'] digit}. s starts with a digit.
func digitRun(s string, digit func(byte) bool) int {
	n := 1
	for n < len(s) {
		switch {
		case digit(s[n]):
			n++
		case s[n] == '_' && n+1 < len(s) && digit(s[n+1]):
			n += 2
		default:
			return n
		}
	}
	return n
}

// numberLength scans a number as Dafny does: hex digits after 0x, or decimal digits with an
// optional fraction and exponent. A number never takes a letter after it, so 0method is two
// tokens.
func numberLength(s string) int {
	if strings.HasPrefix(s, hexPrefix) && len(s) > len(hexPrefix) && isHexDigit(s[len(hexPrefix)]) {
		return len(hexPrefix) + digitRun(s[len(hexPrefix):], isHexDigit)
	}
	n := digitRun(s, isDigit)
	if n+1 < len(s) && s[n] == '.' && isDigit(s[n+1]) {
		n += 1 + digitRun(s[n+1:], isDigit)
	}
	return n + exponentLength(s[n:])
}

// exponentLength returns the length of an exponent e[-]digits at the start of s, or 0.
func exponentLength(s string) int {
	n := 1
	if len(s) > n && s[0] == 'e' && s[n] == '-' {
		n++
	}
	if len(s) > n && s[0] == 'e' && isDigit(s[n]) {
		return n + digitRun(s[n:], isDigit)
	}
	return 0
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

// punctLength scans an operator or one character.
func punctLength(s string) int {
	if strings.HasPrefix(s, notIn) && (len(s) == len(notIn) || !isIdentChar(s[len(notIn)])) {
		return len(notIn)
	}
	for _, op := range operators() {
		if strings.HasPrefix(s, op) {
			return len(op)
		}
	}
	_, size := utf8.DecodeRuneInString(s)
	return size
}

// canonical returns the canonical form of a Dafny source: each token as its byte length, a
// colon and its bytes, one token per line. Comments and layout do not change it. Every token,
// literals included, keeps its bytes, and the length prefix keeps two token sequences apart
// even when their texts join to the same bytes.
func canonical(src string) string {
	var b strings.Builder
	for _, tok := range tokenize(src) {
		fmt.Fprintf(&b, "%d:%s\n", len(tok.text), tok.text)
	}
	return b.String()
}

// digest returns the SHA-256 of the canonical form, in hexadecimal.
func digest(src string) string {
	sum := sha256.Sum256([]byte(canonical(src)))
	return hex.EncodeToString(sum[:])
}
