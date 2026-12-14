package main

import (
	"reflect"
	"testing"
)

func TestTokenizeKeepsLiteralsAndDropsComments(t *testing.T) {
	cases := []struct {
		name string
		src  string
		want []string
	}{
		{"line comment", "a // b c\nd", []string{"a", "d"}},
		{"nested block comment", "a /* x /* y */ z */ b", []string{"a", "b"}},
		{"comment marker in a string", `x := "a // b /* c"`, []string{"x", ":=", `"a // b /* c"`}},
		{"escaped quote", `s := "a\"b"`, []string{"s", ":=", `"a\"b"`}},
		{"verbatim string with a doubled quote", `s := @"a""b"`, []string{"s", ":=", `@"a""b"`}},
		{"character literal", `c := 'x'`, []string{"c", ":=", "'x'"}},
		{"escaped character literal", `c := '\n'`, []string{"c", ":=", `'\n'`}},
		{"escaped quote character", `c := '\'' + "x"`, []string{"c", ":=", `'\''`, "+", `"x"`}},
		{"unicode escape", `c := '\u0041'`, []string{"c", ":=", `'\u0041'`}},
		{"unicode code point", `c := '\U{1F600}'`, []string{"c", ":=", `'\U{1F600}'`}},
		{"primed identifier", "x' := x''", []string{"x'", ":=", "x''"}},
		{"destructor check", "s.Running?", []string{"s", ".", "Running?"}},
		{"attribute", "method {: extern} M()", []string{"method", "{:", "extern", "}", "M", "(", ")"}},
		{"range", "1..2", []string{"1", "..", "2"}},
		{"implication", "a ==> b <==> c", []string{"a", "==>", "b", "<==>", "c"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			for _, tok := range tokenize(tc.src) {
				got = append(got, string(tok.text))
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("tokenize(%q) = %q, want %q", tc.src, got, tc.want)
			}
		})
	}
}

func TestTokenizePositions(t *testing.T) {
	tokens := tokenize("a\n  /* x\n */ bc")
	if len(tokens) != 2 {
		t.Fatalf("got %d tokens, want 2", len(tokens))
	}
	if got := tokens[1]; got.line != 3 || got.col != 4 {
		t.Fatalf("second token at %d:%d, want 3:4", got.line, got.col)
	}
}

// TestTokenizeColumnsCountUTF16Units pins Dafny's column: 0-based, in UTF-16 code units, so a
// character outside the Basic Multilingual Plane counts two.
func TestTokenizeColumnsCountUTF16Units(t *testing.T) {
	tokens := tokenize("/* \U0001F600é */ L")
	if len(tokens) != 1 || tokens[0].col != 10 {
		t.Fatalf("got %v, want one token at column 10", tokens)
	}
}

func TestDigestIgnoresCommentsAndLayoutOnly(t *testing.T) {
	base := "ensures Next(s, t) // the step\nrequires StepPre(s)"
	cases := []struct {
		name string
		src  string
		same bool
	}{
		{"comment change", "ensures Next(s, t) /* other */\nrequires StepPre(s)", true},
		{"layout change", "ensures Next ( s,t )\n\n   requires StepPre( s )", true},
		{"weaker ensures", "ensures true\nrequires StepPre(s)", false},
		{"changed precondition", "ensures Next(s, t)\nrequires StepPre(t)", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := digest(tc.src) == digest(base); got != tc.same {
				t.Fatalf("same digest = %v, want %v", got, tc.same)
			}
		})
	}
}

func TestDigestKeepsStringBytes(t *testing.T) {
	pairs := [][2]string{
		{`const L := "a b"`, `const L := "a  b"`},
		{`const L := "a // b"`, `const L := "a // c"`},
		{`const L := @"a""b"`, `const L := @"a""c"`},
		{`const C := 'a'`, `const C := 'b'`},
	}
	for _, pair := range pairs {
		if digest(pair[0]) == digest(pair[1]) {
			t.Fatalf("%q and %q have the same digest", pair[0], pair[1])
		}
	}
}
