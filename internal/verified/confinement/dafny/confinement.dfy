module ConfinementModel {
  datatype Segment = Name(text: string) | Empty | Dot | DotDot

  datatype OptAlias = NoAlias | SomeAlias(value: string)

  datatype Input = Input(absolute: bool, pathAlias: OptAlias, segments: seq<Segment>)

  datatype NormResult = NormOk(path: seq<string>) | NormDenied

  datatype ConfineResult = Denied | Relative(path: seq<string>)

  ghost predicate HasDotDot(segs: seq<Segment>)
    decreases |segs|
  {
    if |segs| == 0 then
      false
    else
      segs[0] == DotDot || HasDotDot(segs[1..])
  }

  ghost predicate NameSafe(s: Segment) {
    match s
    case Name(text) => text != "" && text != "." && text != ".."
    case _ => true
  }

  ghost predicate SafeNames(segs: seq<Segment>) {
    forall i :: 0 <= i < |segs| ==> NameSafe(segs[i])
  }

  ghost predicate AccSafe(acc: seq<string>) {
    forall j :: 0 <= j < |acc| ==> acc[j] != "" && acc[j] != "." && acc[j] != ".."
  }

  lemma DropDotsPreservesSafeNames(segs: seq<Segment>)
    requires SafeNames(segs)
    ensures SafeNames(DropDots(segs))
    decreases |segs|
  {
    if |segs| > 0 {
      DropDotsPreservesSafeNames(segs[1..]);
    }
  }

  ghost function DropDots(segs: seq<Segment>): seq<Segment>
    decreases |segs|
  {
    if |segs| == 0 then
      []
    else if segs[0] == Dot then
      DropDots(segs[1..])
    else
      [segs[0]] + DropDots(segs[1..])
  }

  ghost function NormalizeFrom(kept: seq<Segment>, i: int, acc: seq<string>): NormResult
    requires 0 <= i <= |kept|
    decreases |kept| - i
  {
    if i == |kept| then
      if |kept| > 0 && kept[|kept| - 1] == Empty && |acc| > 0 then
        NormOk(acc + [""])
      else
        NormOk(acc)
    else
      match kept[i]
      case Name(text) => NormalizeFrom(kept, i + 1, acc + [text])
      case Empty => NormalizeFrom(kept, i + 1, acc)
      case Dot => NormalizeFrom(kept, i + 1, acc)
      case DotDot => NormDenied
  }

  ghost function NormalizeKept(kept: seq<Segment>): NormResult {
    if |kept| > 0 && kept[0] == Empty then
      if |kept| == 1 then NormOk([]) else NormDenied
    else
      NormalizeFrom(kept, 0, [])
  }

  ghost function Normalize(segs: seq<Segment>): NormResult {
    if !SafeNames(segs) then
      NormDenied
    else if HasDotDot(segs) then
      NormDenied
    else
      NormalizeKept(DropDots(segs))
  }

  ghost predicate WellFormedPath(path: seq<string>) {
    forall i :: 0 <= i < |path| ==>
      path[i] != "." && path[i] != ".." &&
        (path[i] != "" || (i == |path| - 1 && i > 0))
  }

  ghost function ConfineNormalized(input: Input): ConfineResult {
    match Normalize(input.segments)
    case NormDenied => Denied
    case NormOk(path) => Relative(path)
  }

  ghost function Confine(input: Input, expectedAlias: string): ConfineResult {
    if input.absolute then
      Denied
    else
      match input.pathAlias
      case NoAlias => ConfineNormalized(input)
      case SomeAlias(alias) =>
        if alias != expectedAlias then Denied else ConfineNormalized(input)
  }

  lemma NoEmptyNameAccepted(kept: seq<Segment>, i: int, acc: seq<string>)
    requires 0 <= i <= |kept|
    requires SafeNames(kept)
    requires AccSafe(acc)
    decreases |kept| - i
    ensures match NormalizeFrom(kept, i, acc)
      case NormDenied => true
      case NormOk(path) =>
        (forall j :: 0 <= j < |path| ==> path[j] != "." && path[j] != "..") &&
          (forall j :: 0 <= j < |path| - 1 ==> path[j] != "") &&
          ((|path| > 0 && path[|path| - 1] == "") ==> |path| > 1)
  {
    if i == |kept| {
      if |kept| > 0 && kept[|kept| - 1] == Empty && |acc| > 0 {
        // The final empty entry represents a preserved trailing slash.
      }
    } else {
      assert NameSafe(kept[i]);
      match kept[i]
      case Name(text) =>
        assert text != "" && text != "." && text != "..";
        assert AccSafe(acc + [text]);
        NoEmptyNameAccepted(kept, i + 1, acc + [text]);
      case Empty =>
        NoEmptyNameAccepted(kept, i + 1, acc);
      case Dot =>
        NoEmptyNameAccepted(kept, i + 1, acc);
      case DotDot =>
    }
  }

  lemma NormalizeOutputShape(segs: seq<Segment>)
    requires SafeNames(segs)
    ensures match Normalize(segs)
      case NormDenied => true
      case NormOk(path) => WellFormedPath(path)
  {
    if !HasDotDot(segs) {
      DropDotsPreservesSafeNames(segs);
      var kept := DropDots(segs);
      if |kept| > 0 && kept[0] == Empty {
        if |kept| == 1 {
          assert WellFormedPath([]);
        }
      } else {
        NoEmptyNameAccepted(kept, 0, []);
        assert match NormalizeKept(kept)
          case NormDenied => true
          case NormOk(path) => WellFormedPath(path);
      }
    }
  }

  lemma DotDotAlwaysDenied(segs: seq<Segment>)
    requires SafeNames(segs)
    requires HasDotDot(segs)
    ensures Normalize(segs) == NormDenied
  {
  }

  lemma TraversalAlwaysDenied(segs: seq<Segment>)
    requires SafeNames(segs)
    requires HasDotDot(segs)
    ensures Normalize(segs) == NormDenied
  {
  }

  lemma AbsolutePathDenied(input: Input, expectedAlias: string)
    requires input.absolute
    ensures Confine(input, expectedAlias) == Denied
  {
  }

  lemma ForeignAliasDenied(input: Input, expectedAlias: string, alias: string)
    requires input.pathAlias == SomeAlias(alias)
    requires alias != expectedAlias
    ensures Confine(input, expectedAlias) == Denied
  {
  }

  lemma TraversalDenied(input: Input, expectedAlias: string)
    requires !input.absolute
    requires SafeNames(input.segments)
    requires HasDotDot(input.segments)
    ensures Confine(input, expectedAlias) == Denied
  {
    DotDotAlwaysDenied(input.segments);
    match input.pathAlias
    case NoAlias =>
    case SomeAlias(alias) =>
  }

  lemma ConfineOutputShape(input: Input, expectedAlias: string)
    requires SafeNames(input.segments)
    ensures match Confine(input, expectedAlias)
      case Denied => true
      case Relative(path) => WellFormedPath(path)
  {
    if !input.absolute {
      match input.pathAlias
      case NoAlias =>
        NormalizeOutputShape(input.segments);
      case SomeAlias(alias) =>
        if alias == expectedAlias {
          NormalizeOutputShape(input.segments);
        }
    }
  }

  lemma DotAndEmptyNormalized()
    ensures Normalize([Dot, Name("a"), Empty, Dot, Name("b"), Empty]) == NormOk(["a", "b", ""])
  {
  }

  lemma CriterionWitness()
    ensures Confine(Input(false, NoAlias, [Name("src"), Dot, Name("main.go")]), "docs") ==
      Relative(["src", "main.go"])
    ensures Confine(Input(true, NoAlias, [Name("etc"), Name("passwd")]), "docs") == Denied
    ensures Confine(Input(false, NoAlias, [DotDot, Name("secret")]), "docs") == Denied
    ensures Confine(Input(false, NoAlias, [Name("a"), Empty, Name("b")]), "docs") ==
      Relative(["a", "b"])
    ensures Confine(Input(false, NoAlias, [Name("a"), Empty]), "docs") ==
      Relative(["a", ""])
    ensures Confine(Input(false, NoAlias, [Empty, Name("a")]), "docs") == Denied
    ensures Confine(Input(false, SomeAlias("other"), [Name("src")]), "docs") == Denied
    ensures Confine(Input(false, SomeAlias("docs"), [Name("src")]), "docs") == Relative(["src"])
  {
  }
}
