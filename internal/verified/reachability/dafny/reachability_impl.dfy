include "reachability_contracts.dfy"

module ReachabilityImpl refines ReachabilityContracts {
  method FoldLedger(events: seq<Event>) returns (r: FoldResult)
  {
    var rows: map<string, Row> := map[];
    var i := 0;
    while i < |events|
      invariant 0 <= i <= |events|
      invariant FoldFrom(rows, events[i..]) == FoldSpec(events)
      decreases |events| - i
    {
      assert events[i..][0] == events[i];
      assert events[i..][1..] == events[i + 1..];
      var ev := events[i];
      match ev {
        case Recorded(key, digest) =>
          if key !in rows {
            rows := rows[key := Row(digest, Absent)];
          } else if rows[key].added != digest {
            return FoldErrResult(Conflict);
          }
        case Wired(key, digest) =>
          if key !in rows {
            return FoldErrResult(WiredBeforeRecorded);
          } else {
            match rows[key].wired {
              case Absent =>
                rows := rows[key := Row(rows[key].added, Present(digest))];
              case Present(existing) =>
                if existing != digest {
                  return FoldErrResult(Conflict);
                }
            }
          }
      }
      i := i + 1;
    }
    assert events[i..] == [];
    r := FoldOk(rows);
  }

  method CheckClosure(
    verified: bool,
    expectedRun: string,
    rows: seq<ObservedRow>,
    expected: seq<ExpectedEntry>
  ) returns (r: ClosureResult)
  {
    if !verified {
      return ClosureErrResult(ExpectedAbsent);
    }

    var expMap: map<string, string> := map[];
    var i := 0;
    while i < |expected|
      invariant 0 <= i <= |expected|
      invariant BuildExpectedMapFrom(expMap, expected[i..]) == BuildExpectedMap(expected)
      invariant forall x :: x in expMap <==> (exists m :: 0 <= m < i && expected[m].key == x)
      decreases |expected| - i
    {
      assert expected[i..][0] == expected[i];
      assert expected[i..][1..] == expected[i + 1..];
      var entry := expected[i];
      if entry.key in expMap {
        return ClosureErrResult(DuplicateExpected);
      }
      expMap := expMap[entry.key := entry.digest];
      i := i + 1;
    }
    assert expected[i..] == [];
    assert BuildExpectedMap(expected) == ExpMapOk(expMap);

    var obs: map<string, ObservedRow> := map[];
    var j := 0;
    while j < |rows|
      invariant 0 <= j <= |rows|
      invariant CheckRowsFrom(expectedRun, expMap, obs, rows[j..]) == CheckRowsFrom(expectedRun, expMap, map[], rows)
      decreases |rows| - j
    {
      assert rows[j..][0] == rows[j];
      assert rows[j..][1..] == rows[j + 1..];
      var row := rows[j];
      if row.runId != expectedRun {
        return ClosureErrResult(RunMismatch);
      }
      if row.key !in expMap {
        return ClosureErrResult(UnexpectedKey);
      }
      if row.key in obs {
        assert rows[j..][0] == row;
        assert CheckRowsFrom(expectedRun, expMap, obs, rows[j..]) == ObsMapErr(DuplicateRow);
        assert CheckRowsFrom(expectedRun, expMap, map[], rows) == ObsMapErr(DuplicateRow);
        return ClosureErrResult(DuplicateRow);
      }
      obs := obs[row.key := row];
      assert CheckRowsFrom(expectedRun, expMap, obs, rows[j + 1..]) == CheckRowsFrom(expectedRun, expMap, map[], rows);
      j := j + 1;
    }
    assert rows[j..] == [];
    assert CheckRowsFrom(expectedRun, expMap, map[], rows) == ObsMapOk(obs);

    var unresolved: set<string> := {};
    var k := 0;
    while k < |expected|
      invariant 0 <= k <= |expected|
      invariant forall x :: x in unresolved <==>
        (exists m :: 0 <= m < k && expected[m].key == x && (x !in obs || obs[x].wired != Present(expMap[x])))
      decreases |expected| - k
    {
      var key := expected[k].key;
      assert key in expMap;
      if key !in obs || obs[key].wired != Present(expMap[key]) {
        unresolved := unresolved + {key};
      }
      k := k + 1;
    }
    assert unresolved == UnresolvedKeys(expMap, obs);
    r := ClosureOk(unresolved);
  }
}
