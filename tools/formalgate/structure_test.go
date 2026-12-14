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

// TestParseFileTellsClauseBracesFromBodies pins which brace after a clause opens the body: a
// match block, a display or a brace after a keyword never does.
func TestParseFileTellsClauseBracesFromBodies(t *testing.T) {
	t.Parallel()
	cases := map[string]bool{
		"lemma A(x: int) ensures match x { case 0 => false case _ => false }":        false,
		"lemma B(x: int) ensures match x { case _ => true } { }":                     true,
		"lemma C(x: int) ensures match x case _ => true { }":                         true,
		"lemma D(x: int) ensures match (x) { case _ => match x { case _ => true } }": false,
		"lemma E(x: int) ensures x in multiset{1}":                                   false,
		"lemma F() ensures if true then {1} == {1} else false { }":                   true,
		"lemma G() ensures var s := {1}; s == s":                                     false,
		"lemma H(x: int) ensures x as T<bool> == x as T<bool> { }":                   true,
		"lemma I(s: set<int>) ensures s > {1}":                                       false,
		"lemma J(x: int) ensures match x as T<seq<int>> { case _ => true }":          false,
		"lemma K(x: int) ensures x < y > {1}":                                        true,
	}
	for src, want := range cases {
		f := parseFile("m.dfy", "module M {\n"+src+"\n}\n")
		if len(f.rejected) != 0 || len(f.modules) != 1 || len(f.modules[0].decls) != 1 {
			t.Errorf("%q: rejected = %+v", src, f.rejected)
			continue
		}
		if got := f.modules[0].decls[0].hasBody; got != want {
			t.Errorf("%q: hasBody = %v, want %v", src, got, want)
		}
	}
}

// TestParseFileReadsEveryToken pins that a form outside the subset fails in a body, a value and
// a clause too, and that a module may carry an allowed attribute.
func TestParseFileReadsEveryToken(t *testing.T) {
	t.Parallel()
	rejected := map[string]lexeme{
		"lemma L() { opaque { } }":                                 "opaque",
		"method M() { assert true by { } }":                        "by",
		"const X := 1 @Print method F() { }":                       tokAt,
		"function F(): int { var f := (x: int) reads {} => x; 1 }": "reads",
		"function least(): int { 1 }":                              "least",
		"lemma L() ensures reveal() { }":                           "reveal",
		"method M() { var a := new int[3]; }":                      "new",
		"function F(x: int): bv8 { 0 }":                            "bv8",
	}
	for src, word := range rejected {
		f := parseFile("m.dfy", "module M {\n"+src+"\n}\n")
		if len(f.rejected) != 1 || f.rejected[0].word != word {
			t.Errorf("%q: rejected = %+v, want one at %q", src, f.rejected, word)
		}
	}
	for _, src := range []string{
		"module {:trigger} M { }",
		"abstract module {:trigger} M { }",
		"module M { method N() { expect true; print 1; } }",
	} {
		if f := parseFile("m.dfy", src); len(f.rejected) != 0 {
			t.Errorf("%q: rejected = %+v, want none", src, f.rejected)
		}
	}
}

// TestParseFileReadsIncludePaths pins that an include path is the text of its string, and that a
// string with an escape or a doubled quote is outside the subset.
func TestParseFileReadsIncludePaths(t *testing.T) {
	t.Parallel()
	for src, want := range map[string]string{`include "a.dfy"`: "a.dfy", `include @"a\b.dfy"`: `a\b.dfy`} {
		f := parseFile("t.dfy", src+"\n")
		if len(f.rejected) != 0 || len(f.includes) != 1 || f.includes[0].path != want {
			t.Errorf("%s: includes = %+v, rejected = %+v, want %q", src, f.includes, f.rejected, want)
		}
	}
	for _, src := range []string{`include "a\\b.dfy"`, `include "\U{61}.dfy"`, `include @"a""b.dfy"`} {
		f := parseFile("t.dfy", src+"\n")
		if len(f.rejected) != 1 || f.rejected[0].word != kwInclude || len(f.includes) != 0 {
			t.Errorf("%s: includes = %+v, rejected = %+v, want a rejection", src, f.includes, f.rejected)
		}
	}
}
