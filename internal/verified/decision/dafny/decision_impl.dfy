include "decision_contracts.dfy"

module DecisionImpl refines DecisionContracts {
  method Consume(
    alreadyConsumed: bool,
    decisionId: string,
    decisionRun: string,
    expectedRun: string,
    decisionGate: Gate,
    expectedGate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  ) returns (r: ConsumeResult)
  {
    if decisionId == "" || expectedRun == "" || decisionRun != expectedRun ||
      decisionGate != expectedGate || !ScopeMatches(expectedGate, decisionScope, expectedScope) {
      r := ScopeMismatch;
    } else if alreadyConsumed {
      r := AlreadyConsumed;
    } else {
      r := ConsumeAllowed;
    }
  }

  method FoldGrant(events: seq<GrantEvent>, expired: bool) returns (r: GrantFoldResult)
  {
    var state := GrantPending;
    var i := 0;
    while i < |events|
      invariant 0 <= i <= |events|
      invariant FoldGrantFrom(state, events[i..], i) == FoldGrantFrom(GrantPending, events, 0)
      decreases |events| - i
    {
      assert events[i..][0] == events[i];
      assert events[i..][1..] == events[i + 1..];
      if events[i].GrantUnset? {
        return GrantMissingState(i);
      } else if events[i].GrantUnknown? {
        return GrantIllegalMove(i, state);
      } else {
        var next := events[i].state;
        if !IsLegalGrantMove(state, next) {
          return GrantIllegalMove(i, state);
        }
        state := next;
      }
      i := i + 1;
    }
    assert events[i..] == [];
    assert FoldGrantFrom(state, events[i..], i) == GrantFoldOk(state);
    r := ApplyGrantExpiry(GrantFoldOk(state), expired);
    assert r == FoldGrantSpec(events, expired);
  }

  method CheckGrant(
    state: GrantState,
    grantScope: GrantScope,
    expectedScope: GrantScope
  ) returns (r: GrantCheckResult)
  {
    match state {
      case GrantPending => r := CheckNotApproved;
      case GrantConsumed => r := CheckConsumed;
      case GrantRevoked => r := CheckRevoked;
      case GrantExpired => r := CheckExpired;
      case GrantApproved =>
        if ScopeEquals(grantScope, expectedScope) {
          r := CheckUsable;
        } else {
          r := CheckScopeMismatch;
        }
    }
  }
}
