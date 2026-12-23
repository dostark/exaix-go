package hostile

import (
	"fmt"
	"math"
)

const (
	// MaxSafeJSInt is the largest exact integer in IEEE-754 double precision (2^53 - 1).
	MaxSafeJSInt int64 = 9007199254740991

	// NanoUSDOverflowUSD is the smallest USD value whose int64 nano-USD conversion overflows math.MaxInt64.
	NanoUSDOverflowUSD = 9223372036.854776

	hugeFiniteFloat = 1e300
	tinyPositiveUSD = 1e-18
	negativeOne     = -1
)

// NamedString pairs a descriptive test case name with an adversarial string value.
type NamedString struct {
	Name  string
	Value string
}

// NamedFloat pairs a descriptive test case name with an adversarial float64 value.
type NamedFloat struct {
	Name  string
	Value float64
}

// NamedInt64 pairs a descriptive test case name with an adversarial int64 value.
type NamedInt64 struct {
	Name  string
	Value int64
}

// Strings returns a fresh corpus covering invalid UTF-8, ASCII and Unicode control characters,
// bidirectional overrides, non-characters, non-ASCII whitespace, blank strings, and path traversal.
func Strings() []NamedString {
	controls := ControlAndBidiStrings()
	blanks := BlankStrings()
	paths := PathTraversalStrings()
	out := make([]NamedString, 0, len(controls)+len(blanks)+len(paths)+1)
	out = append(out, NamedString{Name: "invalid_utf8", Value: "bad-\xff-\xfe-bytes"})
	out = append(out, controls...)
	out = append(out, blanks...)
	out = append(out, paths...)
	return out
}

// ControlAndBidiStrings returns a fresh corpus of ASCII Cc controls, ANSI escapes, Unicode Cf
// format and bidirectional override characters, and Unicode non-characters.
func ControlAndBidiStrings() []NamedString {
	return []NamedString{
		{Name: "nul_byte", Value: "before\x00after"},
		{Name: "bell_control", Value: "alert\x07text"},
		{Name: "ansi_escape", Value: "\x1b[31mred\x1b[0m"},
		{Name: "crlf_injection", Value: "line1\r\nX-Injected: yes"},
		{Name: "bidi_rlo", Value: "safe\u202eevil"},
		{Name: "bidi_lri", Value: "safe\u2066evil"},
		{Name: "zero_width_space", Value: "name\u200bpart"},
		{Name: "bom_prefix", Value: "\ufeffprefixed"},
		{Name: "nonchar_fffe", Value: "bad\ufffechar"},
		{Name: "nonchar_ffff", Value: "bad\uffffchar"},
	}
}

// BlankStrings returns a fresh corpus of empty, ASCII-whitespace, and Unicode-whitespace strings.
func BlankStrings() []NamedString {
	return []NamedString{
		{Name: "empty", Value: ""},
		{Name: "ascii_spaces", Value: "   "},
		{Name: "tabs_and_newlines", Value: "\t\r\n"},
		{Name: "ideographic_space", Value: "\u3000"},
		{Name: "em_space", Value: "\u2003"},
		{Name: "nbsp_space", Value: "\u00a0"},
	}
}

// PathTraversalStrings returns a fresh corpus of path traversal, absolute, drive, and NUL paths.
func PathTraversalStrings() []NamedString {
	return []NamedString{
		{Name: "dotdot_escape", Value: "../etc/passwd"},
		{Name: "nested_dotdot", Value: "a/../../b"},
		{Name: "unix_absolute", Value: "/etc/passwd"},
		{Name: "windows_drive", Value: `C:\Windows\System32`},
		{Name: "backslash_sep", Value: `dir\..\secret`},
		{Name: "nul_in_path", Value: "ok/file\x00.txt"},
	}
}

// FloatBounds returns a fresh corpus of boundary and non-finite float64 values for cost and limit tests.
func FloatBounds() []NamedFloat {
	negZero := math.Copysign(0, negativeOne)
	return []NamedFloat{
		{Name: "zero", Value: 0},
		{Name: "negative_zero", Value: negZero},
		{Name: "negative_one", Value: negativeOne},
		{Name: "nan", Value: math.NaN()},
		{Name: "pos_inf", Value: math.Inf(1)},
		{Name: "neg_inf", Value: math.Inf(negativeOne)},
		{Name: "tiny_positive", Value: tinyPositiveUSD},
		{Name: "nano_usd_overflow", Value: NanoUSDOverflowUSD},
		{Name: "huge_finite", Value: hugeFiniteFloat},
		{Name: "max_float64", Value: math.MaxFloat64},
	}
}

// Int64Bounds returns a fresh corpus of boundary int64 values including JS safe-integer limits.
func Int64Bounds() []NamedInt64 {
	return []NamedInt64{
		{Name: "zero", Value: 0},
		{Name: "negative_one", Value: negativeOne},
		{Name: "one", Value: 1},
		{Name: "max_safe_js_int", Value: MaxSafeJSInt},
		{Name: "max_safe_js_int_plus_one", Value: MaxSafeJSInt + 1},
		{Name: "max_int64", Value: math.MaxInt64},
		{Name: "min_int64", Value: math.MinInt64},
	}
}

// ReflectedSecrets returns fresh payloads embedding secret in plain, JSON-value, JSON-key, and nested forms.
func ReflectedSecrets(secret string) []NamedString {
	return []NamedString{
		{Name: "plain_secret", Value: secret},
		{Name: "embedded_message", Value: fmt.Sprintf("upstream rejected key %s in header", secret)},
		{Name: "json_value", Value: fmt.Sprintf(`{"error":{"message":"invalid %s"}}`, secret)},
		{Name: "json_nested_key", Value: fmt.Sprintf(`{"tool_args":{%q:"ok"}}`, secret)},
	}
}
