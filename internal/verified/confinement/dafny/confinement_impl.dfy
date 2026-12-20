include "confinement_contracts.dfy"

module ConfinementImpl refines ConfinementContracts {
  method ConfinePath(input: Input, expectedAlias: string) returns (r: ConfineResult)
  {
    if input.absolute {
      assert Confine(input, expectedAlias) == Denied;
      r := Denied;
      return;
    }
    var aliasAllowed := match input.pathAlias
      case NoAlias => true
      case SomeAlias(alias) => alias == expectedAlias;
    if !aliasAllowed {
      assert Confine(input, expectedAlias) == Denied;
      r := Denied;
      return;
    }
    assert Confine(input, expectedAlias) == ConfineNormalized(input);

    var segments := input.segments;
    var safe := true;
    var hasDotDot := false;
    var kept: seq<Segment> := [];
    var i := 0;
    while i < |segments|
      invariant 0 <= i <= |segments|
      invariant safe == (forall j :: 0 <= j < i ==> NameSafe(segments[j]))
      invariant HasDotDot(segments) == (hasDotDot || HasDotDot(segments[i..]))
      invariant DropDots(segments) == kept + DropDots(segments[i..])
      invariant forall k :: 0 <= k < |kept| ==> kept[k] != DotDot || hasDotDot
      decreases |segments| - i
    {
      var seg := segments[i];
      assert segments[i..] == [seg] + segments[i + 1..];
      assert HasDotDot(segments[i..]) == (seg == DotDot || HasDotDot(segments[i + 1..]));
      var segSafe := match seg
        case Name(text) => text != "" && text != "." && text != ".."
        case _ => true;
      assert segSafe == NameSafe(seg);
      if !segSafe {
        safe := false;
      }
      if seg == DotDot {
        hasDotDot := true;
      }
      if seg != Dot {
        kept := kept + [seg];
      }
      assert DropDots(segments[i..]) == (if seg == Dot then DropDots(segments[i + 1..]) else [seg] + DropDots(segments[i + 1..]));
      i := i + 1;
    }
    assert DropDots(segments) == kept;
    assert HasDotDot(segments) == hasDotDot;

    if !safe || hasDotDot {
      assert !SafeNames(segments) || HasDotDot(segments);
      assert Normalize(segments) == NormDenied;
      assert ConfineNormalized(input) == Denied;
      assert Confine(input, expectedAlias) == Denied;
      r := Denied;
      return;
    }
    assert SafeNames(segments);
    assert !HasDotDot(segments);
    assert Normalize(segments) == NormalizeKept(kept);
    assert NormalizeKept(kept) == if |kept| > 0 && kept[0] == Empty then
      (if |kept| == 1 then NormOk([]) else NormDenied)
    else
      NormalizeFrom(kept, 0, []);

    if |kept| > 0 && kept[0] == Empty {
      if |kept| == 1 {
        assert Normalize(segments) == NormOk([]);
        assert ConfineNormalized(input) == Relative([]);
        assert Confine(input, expectedAlias) == Relative([]);
        r := Relative([]);
      } else {
        assert Normalize(segments) == NormDenied;
        assert ConfineNormalized(input) == Denied;
        assert Confine(input, expectedAlias) == Denied;
        r := Denied;
      }
      return;
    }

    var acc: seq<string> := [];
    var j := 0;
    while j < |kept|
      invariant 0 <= j <= |kept|
      invariant NormalizeFrom(kept, 0, []) == NormalizeFrom(kept, j, acc)
      decreases |kept| - j
    {
      assert kept[j] != DotDot;
      match kept[j] {
        case Name(text) =>
          acc := acc + [text];
        case Empty =>
          assert kept[j] == Empty;
        case Dot =>
          assert kept[j] == Dot;
        case DotDot =>
          assert false;
      }
      j := j + 1;
    }
    assert NormalizeFrom(kept, 0, []) == NormalizeFrom(kept, |kept|, acc);
    var final := acc;
    if |kept| > 0 && kept[|kept| - 1] == Empty && |acc| > 0 {
      final := acc + [""];
    }
    assert NormalizeFrom(kept, |kept|, acc) == NormOk(final);
    assert NormalizeFrom(kept, 0, []) == NormOk(final);
    assert Normalize(segments) == NormOk(final);
    assert ConfineNormalized(input) == Relative(final);
    assert Confine(input, expectedAlias) == Relative(final);
    r := Relative(final);
  }
}
