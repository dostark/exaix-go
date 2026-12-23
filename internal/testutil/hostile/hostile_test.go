package hostile_test

import (
	"math"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/testutil/hostile"
)

func TestStringsCoversHostileCategories(t *testing.T) {
	all := hostile.Strings()
	if len(all) == 0 {
		t.Fatal("Strings() returned empty slice")
	}
	for _, tc := range all {
		if tc.Name == "" {
			t.Fatalf("Strings() contains entry with empty Name: %+v", tc)
		}
	}
	checks := []struct {
		label string
		match func(string) bool
	}{
		{"invalid_utf8", func(s string) bool { return !utf8.ValidString(s) }},
		{"ansi_escape", func(s string) bool { return strings.Contains(s, "\x1b[") }},
		{"bidi_rlo", func(s string) bool { return strings.ContainsRune(s, '\u202e') }},
		{"nonchar_fffe", func(s string) bool { return strings.ContainsRune(s, '\ufffe') }},
		{"ideographic_space", func(s string) bool { return strings.ContainsRune(s, '\u3000') }},
		{"path_traversal", func(s string) bool { return strings.Contains(s, "../") }},
	}
	for _, chk := range checks {
		if !slices.ContainsFunc(all, func(tc hostile.NamedString) bool { return chk.match(tc.Value) }) {
			t.Errorf("Strings() missing expected category %s", chk.label)
		}
	}
}

func TestStringsReturnsFreshSlice(t *testing.T) {
	all := hostile.Strings()
	firstName := all[0].Name
	all[0].Name = "mutated"
	if hostile.Strings()[0].Name != firstName {
		t.Fatal("Strings() returned shared backing array")
	}
}

func TestControlBlankAndPathCorpora(t *testing.T) {
	if len(hostile.ControlAndBidiStrings()) == 0 {
		t.Fatal("ControlAndBidiStrings() returned empty slice")
	}
	blanks := hostile.BlankStrings()
	if len(blanks) == 0 {
		t.Fatal("BlankStrings() returned empty slice")
	}
	for _, tc := range blanks {
		if strings.TrimSpace(tc.Value) != "" {
			t.Fatalf("BlankStrings() entry %q is not blank: %q", tc.Name, tc.Value)
		}
	}
	if len(hostile.PathTraversalStrings()) == 0 {
		t.Fatal("PathTraversalStrings() returned empty slice")
	}
}

func TestFloatBoundsCoversEdgeCases(t *testing.T) {
	floats := hostile.FloatBounds()
	for _, tc := range floats {
		if tc.Name == "" {
			t.Fatalf("FloatBounds() contains entry with empty Name: %+v", tc)
		}
	}
	checks := []struct {
		label string
		match func(float64) bool
	}{
		{"nan", math.IsNaN},
		{"pos_inf", func(v float64) bool { return math.IsInf(v, 1) }},
		{"neg_inf", func(v float64) bool { return math.IsInf(v, -1) }},
		{"negative", func(v float64) bool { return v < 0 }},
		{"nano_usd_overflow", func(v float64) bool { return v >= hostile.NanoUSDOverflowUSD }},
	}
	for _, chk := range checks {
		if !slices.ContainsFunc(floats, func(tc hostile.NamedFloat) bool { return chk.match(tc.Value) }) {
			t.Errorf("FloatBounds() missing expected category %s", chk.label)
		}
	}
}

func TestInt64BoundsCoversEdgeCases(t *testing.T) {
	ints := hostile.Int64Bounds()
	for _, want := range []int64{0, -1, math.MaxInt64, math.MinInt64, hostile.MaxSafeJSInt + 1} {
		if !slices.ContainsFunc(ints, func(tc hostile.NamedInt64) bool { return tc.Value == want }) {
			t.Errorf("Int64Bounds() missing %d", want)
		}
	}
}

func TestReflectedSecrets(t *testing.T) {
	const sentinel = "sk-test-secret-sentinel-99"
	cases := hostile.ReflectedSecrets(sentinel)
	if len(cases) == 0 {
		t.Fatal("ReflectedSecrets() returned empty slice")
	}
	for _, tc := range cases {
		if !strings.Contains(tc.Value, sentinel) {
			t.Fatalf("ReflectedSecrets entry %q does not contain secret sentinel", tc.Name)
		}
	}
}
