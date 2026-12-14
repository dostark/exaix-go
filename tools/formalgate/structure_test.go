package main

import (
	"reflect"
	"testing"
)

const structureSource = `include "a.dfy"

abstract module Contracts refines Base {
  import opened Model
  const Limit: int := 3
  type Alias = int
  type Opaque
  ghost function F(x: int): set<int>
    ensures F(x) == {x}
  {
    {x}
  }
  lemma L()
    requires P(1)
    ensures Q({1, 2}) && R(1)
  method {:axiom} Run<T>(s: T) returns (t: T)
    requires RunPre(s)
    ensures t == s
    decreases 0
  predicate P(x: int) { x in {1} }
  datatype D = A | B(x: int)
}
`

// declShape is what the test compares of one declaration.
type declShape struct {
	Kind     lexeme
	Name     string
	Params   bool
	HasBody  bool
	Requires int
	Ensures  int
}

func TestParseFileFindsModulesImportsAndDeclarations(t *testing.T) {
	t.Parallel()
	f := parseFile("c.dfy", structureSource)
	if len(f.rejected) != 0 {
		t.Fatalf("rejected = %+v", f.rejected)
	}
	if len(f.includes) != 1 || f.includes[0].path != "a.dfy" {
		t.Fatalf("includes = %+v", f.includes)
	}
	if len(f.modules) != 1 {
		t.Fatalf("modules = %d, want 1", len(f.modules))
	}
	m := f.modules[0]
	if m.name != "Contracts" || !m.abstract || m.refines != "Base" || m.imports[0].target != "Model" {
		t.Fatalf("module = %+v", m)
	}
	if got := f.moduleAt(position{5, 3}); got != m {
		t.Fatalf("moduleAt(5,3) = %v, want the module", got)
	}
	got := make([]declShape, 0, len(m.decls))
	for _, d := range m.decls {
		got = append(got, declShape{d.kind, d.name, d.params, d.hasBody, len(d.requires), len(d.ensures)})
	}
	want := []declShape{
		{kwConst, "Limit", false, true, 0, 0},
		{kwType, "Alias", false, true, 0, 0},
		{kwType, "Opaque", false, false, 0, 0},
		{kwFunction, "F", true, true, 0, 1},
		{kwLemma, "L", false, false, 1, 1},
		{kwMethod, "Run", true, false, 1, 1},
		{kwPredicate, "P", true, true, 0, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("declarations:\n got %+v\nwant %+v", got, want)
	}
}

func TestParseFileRejectsFormsOutsideTheSubset(t *testing.T) {
	t.Parallel()
	inModule := []struct {
		src  string
		word lexeme
	}{
		{"class K { }", kwClass},
		{"trait T { }", kwTrait},
		{"iterator I() { }", "iterator"},
		{"newtype N = int", kwNewtype},
		{"codatatype S = S(s: S)", kwCodata},
		{"module Inner { }", kwModule},
		{"export E reveals *", "export"},
		{"static lemma L() { }", "static"},
		{"opaque function F(): int { 1 }", "opaque"},
		{"twostate lemma L() { }", "twostate"},
		{"ghost method M() { }", kwGhost},
		{"var x: int", "var"},
		{"function F(): int { 1 } by method { return 1; }", "by"},
		{"function F(): int reads {} { 1 }", "reads"},
		{"method M() modifies {} { }", "modifies"},
		{"import M = Lib", tokEquals},
		{"import A.B", "A"},
		{"datatype D = A { lemma L() { } }", tokOpen},
		{"lemma {:extern} L() { }", attributeOpen},
		{"lemma L() { assert {:only} true; }", attributeOpen},
		{"{ }", tokOpen},
	}
	for _, tc := range inModule {
		f := parseFile("m.dfy", "module M {\n"+tc.src+"\n}\n")
		if len(f.rejected) == 0 || f.rejected[0].word != tc.word {
			t.Errorf("%q: rejected = %+v, want one at %q", tc.src, f.rejected, tc.word)
		}
	}
	topLevel := []struct {
		src  string
		word lexeme
	}{
		{"lemma L() { }", kwLemma},
		{"import opened M", kwImport},
		{"class {:attr} C { }", kwClass},
		{"module A.B { }", "A"},
		{`module {:options "--allow-warnings"} M { }`, attributeOpen},
		{"include M", kwInclude},
	}
	for _, tc := range topLevel {
		f := parseFile("t.dfy", tc.src+"\n")
		if len(f.rejected) == 0 || f.rejected[0].word != tc.word {
			t.Errorf("%q: rejected = %+v, want one at %q", tc.src, f.rejected, tc.word)
		}
	}
}

func TestIsSingleCall(t *testing.T) {
	t.Parallel()
	cases := []struct {
		expr string
		want bool
	}{
		{"StepPre(s)", true},
		{"StepPre(f(s, (t)))", true},
		{"StepPre(s) && true", false},
		{"StepPre", false},
		{"Other(s)", false},
		{"StepPre(s)(t)", false},
		{"(StepPre(s))", true},
		{"((StepPre(s)))", true},
		{"(StepPre(s)) && (t)", false},
	}
	for _, tc := range cases {
		if got := isSingleCall(tokenize(tc.expr), "StepPre"); got != tc.want {
			t.Errorf("isSingleCall(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
}

func TestDecodeString(t *testing.T) {
	t.Parallel()
	cases := map[lexeme]string{
		`"a.dfy"`:       "a.dfy",
		`@"a.dfy"`:      "a.dfy",
		`@"a""b.dfy"`:   `a"b.dfy`,
		`"a\"b.dfy"`:    `a"b.dfy`,
		`"a\\b.dfy"`:    `a\b.dfy`,
		`"a\u0041.dfy"`: `a\u0041.dfy`,
	}
	for lit, want := range cases {
		if got := decodeString(lit); got != want {
			t.Errorf("decodeString(%s) = %q, want %q", lit, got, want)
		}
	}
}
