module ReachabilityModel {
  datatype OptDigest = Absent | Present(digest: string)

  datatype Event =
    | Recorded(key: string, digest: string)
    | Wired(key: string, digest: string)

  datatype Row = Row(added: string, wired: OptDigest)

  datatype FoldErr = Conflict | WiredBeforeRecorded

  datatype FoldResult =
    | FoldOk(rows: map<string, Row>)
    | FoldErrResult(err: FoldErr)

  datatype ObservedRow = ObservedRow(runId: string, key: string, wired: OptDigest)

  datatype ExpectedEntry = ExpectedEntry(key: string, digest: string)

  datatype ClosureErr =
    | ExpectedAbsent
    | DuplicateExpected
    | RunMismatch
    | UnexpectedKey
    | DuplicateRow

  datatype ClosureResult =
    | ClosureOk(unresolved: set<string>)
    | ClosureErrResult(err: ClosureErr)

  datatype ExpectedMapResult =
    | ExpMapOk(entries: map<string, string>)
    | ExpMapDup

  datatype ObservedMapResult =
    | ObsMapOk(rows: map<string, ObservedRow>)
    | ObsMapErr(err: ClosureErr)

  ghost function ApplyEvent(rows: map<string, Row>, ev: Event): FoldResult {
    match ev
    case Recorded(key, digest) =>
      if key !in rows then
        FoldOk(rows[key := Row(digest, Absent)])
      else if rows[key].added != digest then
        FoldErrResult(Conflict)
      else
        FoldOk(rows)
    case Wired(key, digest) =>
      if key !in rows then
        FoldErrResult(WiredBeforeRecorded)
      else
        match rows[key].wired
        case Absent => FoldOk(rows[key := Row(rows[key].added, Present(digest))])
        case Present(existing) =>
          if existing != digest then
            FoldErrResult(Conflict)
          else
            FoldOk(rows)
  }

  ghost function FoldFrom(rows: map<string, Row>, events: seq<Event>): FoldResult
    decreases |events|
  {
    if |events| == 0 then
      FoldOk(rows)
    else
      match ApplyEvent(rows, events[0])
      case FoldErrResult(err) => FoldErrResult(err)
      case FoldOk(nextRows) => FoldFrom(nextRows, events[1..])
  }

  ghost function FoldSpec(events: seq<Event>): FoldResult {
    FoldFrom(map[], events)
  }

  ghost function BuildExpectedMapFrom(
    acc: map<string, string>,
    expected: seq<ExpectedEntry>
  ): ExpectedMapResult
    decreases |expected|
  {
    if |expected| == 0 then
      ExpMapOk(acc)
    else if expected[0].key in acc then
      ExpMapDup
    else
      BuildExpectedMapFrom(acc[expected[0].key := expected[0].digest], expected[1..])
  }

  ghost function BuildExpectedMap(expected: seq<ExpectedEntry>): ExpectedMapResult {
    BuildExpectedMapFrom(map[], expected)
  }

  ghost function CheckRowsFrom(
    expectedRun: string,
    expMap: map<string, string>,
    acc: map<string, ObservedRow>,
    rows: seq<ObservedRow>
  ): ObservedMapResult
    decreases |rows|
  {
    if |rows| == 0 then
      ObsMapOk(acc)
    else if rows[0].runId != expectedRun then
      ObsMapErr(RunMismatch)
    else if rows[0].key !in expMap then
      ObsMapErr(UnexpectedKey)
    else if rows[0].key in acc then
      ObsMapErr(DuplicateRow)
    else
      CheckRowsFrom(expectedRun, expMap, acc[rows[0].key := rows[0]], rows[1..])
  }

  ghost function UnresolvedKeys(
    expMap: map<string, string>,
    obs: map<string, ObservedRow>
  ): set<string> {
    set k | k in expMap && (k !in obs || obs[k].wired != Present(expMap[k]))
  }

  ghost function ClosureSpec(
    verified: bool,
    expectedRun: string,
    rows: seq<ObservedRow>,
    expected: seq<ExpectedEntry>
  ): ClosureResult {
    if !verified then
      ClosureErrResult(ExpectedAbsent)
    else
      match BuildExpectedMap(expected)
      case ExpMapDup => ClosureErrResult(DuplicateExpected)
      case ExpMapOk(expMap) =>
        match CheckRowsFrom(expectedRun, expMap, map[], rows)
        case ObsMapErr(err) => ClosureErrResult(err)
        case ObsMapOk(obs) => ClosureOk(UnresolvedKeys(expMap, obs))
  }

  // --- Criterion lemmas ---

  lemma ApplyRecordedIdempotentPreservesWiring(rows: map<string, Row>, key: string, digest: string)
    requires key in rows && rows[key].added == digest
    ensures ApplyEvent(rows, Recorded(key, digest)) == FoldOk(rows)
  {
  }

  lemma ApplyRecordedConflictRefused(rows: map<string, Row>, key: string, digest: string)
    requires key in rows && rows[key].added != digest
    ensures ApplyEvent(rows, Recorded(key, digest)) == FoldErrResult(Conflict)
  {
  }

  lemma ApplyWiredBeforeRecordedRefused(rows: map<string, Row>, key: string, digest: string)
    requires key !in rows
    ensures ApplyEvent(rows, Wired(key, digest)) == FoldErrResult(WiredBeforeRecorded)
  {
  }

  lemma ApplyWiredConflictRefused(rows: map<string, Row>, key: string, existing: string, digest: string)
    requires key in rows && rows[key].wired == Present(existing) && existing != digest
    ensures ApplyEvent(rows, Wired(key, digest)) == FoldErrResult(Conflict)
  {
  }

  lemma FoldMonotonicity(rows: map<string, Row>, events: seq<Event>, key: string)
    requires key in rows
    ensures FoldFrom(rows, events).FoldOk? ==>
      key in FoldFrom(rows, events).rows &&
      FoldFrom(rows, events).rows[key].added == rows[key].added &&
      (rows[key].wired.Present? ==> FoldFrom(rows, events).rows[key].wired == rows[key].wired)
    decreases |events|
  {
    if |events| > 0 {
      var step := ApplyEvent(rows, events[0]);
      if step.FoldOk? {
        FoldMonotonicity(step.rows, events[1..], key);
      }
    }
  }

  lemma UnverifiedNeverCloses(
    expectedRun: string,
    rows: seq<ObservedRow>,
    expected: seq<ExpectedEntry>
  )
    ensures ClosureSpec(false, expectedRun, rows, expected) == ClosureErrResult(ExpectedAbsent)
  {
  }

  lemma UnresolvedMatchesExactEvidence(
    expMap: map<string, string>,
    obs: map<string, ObservedRow>,
    key: string
  )
    requires key in expMap
    ensures key !in UnresolvedKeys(expMap, obs) <==>
      (key in obs && obs[key].wired == Present(expMap[key]))
  {
  }

  lemma DuplicateRowInAccRefused(
    expectedRun: string,
    expMap: map<string, string>,
    acc: map<string, ObservedRow>,
    row: ObservedRow
  )
    requires row.runId == expectedRun && row.key in expMap && row.key in acc
    ensures CheckRowsFrom(expectedRun, expMap, acc, [row]) == ObsMapErr(DuplicateRow)
  {
  }

  lemma CriterionWitness()
    ensures FoldSpec([Recorded("a", "d1"), Wired("a", "d2")]).FoldOk?
    ensures FoldSpec([Wired("a", "d2")]) == FoldErrResult(WiredBeforeRecorded)
    ensures ClosureSpec(
      true,
      "run-1",
      [ObservedRow("run-1", "a", Present("d2"))],
      [ExpectedEntry("a", "d2")]
    ) == ClosureOk({})
  {
    var r1 := ApplyEvent(map[], Recorded("a", "d1"));
    assert r1 == FoldOk(map["a" := Row("d1", Absent)]);
    var r2 := ApplyEvent(r1.rows, Wired("a", "d2"));
    assert r2 == FoldOk(map["a" := Row("d1", Present("d2"))]);
    assert FoldSpec([Recorded("a", "d1"), Wired("a", "d2")]) == r2;
    assert FoldSpec([Wired("a", "d2")]) == FoldErrResult(WiredBeforeRecorded);
    var expRes := BuildExpectedMap([ExpectedEntry("a", "d2")]);
    assert expRes == ExpMapOk(map["a" := "d2"]);
    var obsRes := CheckRowsFrom("run-1", expRes.entries, map[], [ObservedRow("run-1", "a", Present("d2"))]);
    assert obsRes == ObsMapOk(map["a" := ObservedRow("run-1", "a", Present("d2"))]);
    assert UnresolvedKeys(expRes.entries, obsRes.rows) == {};
  }
}
