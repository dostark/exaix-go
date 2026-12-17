include "reachability.dfy"

abstract module ReachabilityContracts {
  import opened ReachabilityModel

  predicate FoldLedgerPre(events: seq<Event>) {
    true
  }

  method FoldLedger(events: seq<Event>) returns (r: FoldResult)
    requires FoldLedgerPre(events)
    ensures r == FoldSpec(events)

  lemma FoldLedgerWitness()
    ensures FoldLedgerPre([])
  {
  }

  predicate CheckClosurePre(
    verified: bool,
    expectedRun: string,
    rows: seq<ObservedRow>,
    expected: seq<ExpectedEntry>
  ) {
    true
  }

  method CheckClosure(
    verified: bool,
    expectedRun: string,
    rows: seq<ObservedRow>,
    expected: seq<ExpectedEntry>
  ) returns (r: ClosureResult)
    requires CheckClosurePre(verified, expectedRun, rows, expected)
    ensures r == ClosureSpec(verified, expectedRun, rows, expected)

  lemma CheckClosureWitness()
    ensures CheckClosurePre(true, "run-1", [], [])
  {
  }
}
