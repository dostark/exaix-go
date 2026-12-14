package main

import (
	"reflect"
	"testing"
)

const structureSource = `include "a.dfy"

abstract module Outer.Contracts refines Base {
  import opened M = Lib.Model
  module Inner {
    import Other
  }
  const Limit: int := 3
  type Alias = int
  type Opaque
  function F(x: int): set<int>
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
  predicate P(x: int) { x in {1} }
  function G(): int { 1 } by method { return 1; }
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
	if len(f.includes) != 1 || f.includes[0].path != "a.dfy" {
		t.Fatalf("includes = %+v", f.includes)
	}
	if len(f.modules) != 2 {
		t.Fatalf("modules = %d, want 2", len(f.modules))
	}
	outer, inner := f.modules[0], f.modules[1]
	if outer.path != "Outer.Contracts" || !outer.abstract || outer.refines != "Base" ||
		inner.path != "Outer.Contracts.Inner" {
		t.Fatalf("modules = %+v and %+v", outer, inner)
	}
	if outer.imports[0].target != "Lib.Model" || inner.imports[0].target != "Other" {
		t.Fatalf("imports = %+v and %+v", outer.imports, inner.imports)
	}
	if got := f.moduleAt(position{6, 5}); got != inner {
		t.Fatalf("moduleAt(6,5) = %v, want the inner module", got)
	}
	got := make([]declShape, 0, len(outer.decls))
	for _, d := range outer.decls {
		got = append(got, declShape{d.kind, d.name, d.params, d.hasBody, len(d.requires), len(d.ensures)})
	}
	want := []declShape{
		{kwConst, "Limit", false, true, 0, 0},
		{kwType, "Alias", false, true, 0, 0},
		{kwType, "Opaque", false, false, 0, 0},
		{"function", "F", true, true, 0, 1},
		{kwLemma, "L", false, false, 1, 1},
		{kwMethod, "Run", true, false, 1, 1},
		{"predicate", "P", true, true, 0, 0},
		{"function", "G", false, true, 0, 0},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("declarations:\n got %+v\nwant %+v", got, want)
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

const memberSource = `class {:attr} Outside { }
module M {
  class {:attr} K extends T {
    static lemma L()
      ensures false
  }
  datatype D = A | B {
    function F(): int { 1 }
  }
  method Top()
}
lemma Loose()
import opened Lib
`

func TestParseFileReadsMemberBlocks(t *testing.T) {
	t.Parallel()
	f := parseFile("m.dfy", memberSource)
	got := make([]string, 0, len(f.decls))
	for _, d := range f.decls {
		got = append(got, d.qualified())
	}
	if want := []string{"M.K.L", "M.D.F", "M.Top", "Loose"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("declarations = %v, want %v", got, want)
	}
	if want := []int{1, 12, 13}; !reflect.DeepEqual(f.outside, want) {
		t.Fatalf("outside = %v, want %v", f.outside, want)
	}
	if d := f.declAt(4, 18, "L"); d == nil || d.qualified() != "M.K.L" {
		t.Fatalf("declAt(4, 18, L) = %v", d)
	}
}
