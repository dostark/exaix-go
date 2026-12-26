package l0

import (
	"strconv"
	"strings"
)

// jsSpaceClass lists the code points that the JavaScript \s class matches. It goes inside a regular expression bracket.
const jsSpaceClass = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

// truncateRunes returns at most limit Unicode code points from text without splitting a rune.
func truncateRunes(text string, limit int) string {
	if limit <= 0 {
		return ""
	}
	count := 0
	for i := range text {
		if count == limit {
			return text[:i]
		}
		count++
	}
	return text
}

// jsDotClass is the JavaScript dot class: any code point that is not a line terminator.
const jsDotClass = `[^\n\r\x{2028}\x{2029}]`

// jsLineStart matches where the JavaScript m flag lets ^ match: the text start, or a consumed line terminator.
const jsLineStart = `(?:^|[\n\r\x{2028}\x{2029}])`

// dottedCapitalI is the one code point whose JavaScript lowercase form is two code points.
const dottedCapitalI = "İ"

// jsLowerCase lowercases like JavaScript String.prototype.toLowerCase. Go maps U+0130 to "i"; JavaScript maps it
// to "i" followed by U+0307, so a dotted capital I never completes an ASCII word.
func jsLowerCase(value string) string {
	return strings.ToLower(strings.ReplaceAll(value, dottedCapitalI, "i̇"))
}

// jsIgnoreCaseASCII prepares text for a lowercase ASCII pattern with the JavaScript i flag and no u flag. That flag
// folds ASCII letters only, while the Go (?i) flag also folds U+017F to s and U+212A to k.
func jsIgnoreCaseASCII(value string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + ('a' - 'A')
		}
		return r
	}, value)
}

// jsNumberString formats a number like the JavaScript Number to string conversion.
func jsNumberString(value float64) string {
	const (
		jsExponentUpper = 21
		jsExponentLower = -6
	)
	if value == 0 {
		return "0"
	}
	// The shortest exponent form gives the exact decimal exponent of the shortest digits.
	text := strconv.FormatFloat(value, 'e', -1, 64)
	mantissa, power, _ := strings.Cut(text, "e")
	exponent, err := strconv.Atoi(power)
	if err == nil && (exponent >= jsExponentUpper || exponent < jsExponentLower) {
		sign := power[:1]
		digits := strings.TrimLeft(power[1:], "0")
		return mantissa + "e" + sign + digits
	}
	return strconv.FormatFloat(value, 'f', -1, 64)
}
