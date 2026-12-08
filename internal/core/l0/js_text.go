package l0

import (
	"strconv"
	"strings"
	"unicode/utf16"
)

// jsSpaceClass lists the code points that the JavaScript \s class matches. It goes inside a regular expression bracket.
const jsSpaceClass = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

const supplementaryPlane = 0x10000

// utf16Length counts UTF-16 code units, the unit of the JavaScript String.length property.
func utf16Length(text string) int {
	units := 0
	for _, r := range text {
		units++
		if r >= supplementaryPlane {
			units++
		}
	}
	return units
}

// utf16Prefix returns the first units UTF-16 code units, like the JavaScript substring(0, units).
// A surrogate pair split by the cut leaves a lone half, which becomes U+FFFD.
func utf16Prefix(text string, units int) string {
	encoded := utf16.Encode([]rune(text))
	if len(encoded) <= units {
		return text
	}
	return string(utf16.Decode(encoded[:units]))
}

// jsDotClass is the JavaScript dot class: any code point that is not a line terminator.
const jsDotClass = `[^\n\r\x{2028}\x{2029}]`

// jsTrimStart removes the leading characters that JavaScript String.prototype.trimStart removes.
func jsTrimStart(value string) string {
	return strings.TrimLeftFunc(value, isJSWhitespace)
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
