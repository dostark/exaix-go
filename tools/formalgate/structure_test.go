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
	}
	for _, tc := range cases {
		if got := isSingleCall(tokenize(tc.expr), "StepPre"); got != tc.want {
			t.Errorf("isSingleCall(%q) = %v, want %v", tc.expr, got, tc.want)
		}
	}
}
