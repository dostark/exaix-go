include "lifecycle_contracts.dfy"

module LifecycleImpl refines LifecycleContracts {
  method FoldRun(targetRunId: string, events: seq<Event>) returns (r: FoldResult)
  {
    var current: RunState := Queued;
    var i := 0;
    while i < |events|
      invariant 0 <= i <= |events|
      invariant FoldFrom(targetRunId, current, events[i..]) == FoldSpec(targetRunId, events)
      decreases |events| - i
    {
      assert events[i..][0] == events[i];
      assert events[i..][1..] == events[i + 1..];
      var ev := events[i];
      if ev.StateChanged? && ev.runId == targetRunId {
        var state := ev.state;
        if state.Absent? {
          assert ApplyEvent(current, targetRunId, ev) == FoldInvalidState(ev.runId);
          FailedFirstEventStopsFold(targetRunId, current, ev, events[i + 1..], ev.runId);
          return FoldInvalidState(ev.runId);
        } else {
          var next := state.state;
          var check := CheckTransition(current, next);
          if check.TransitionIllegal? {
            assert ApplyEvent(current, targetRunId, ev) == FoldIllegalMove(current, next);
            IllegalFirstEventStopsFold(targetRunId, current, ev, events[i + 1..], current, next);
            return FoldIllegalMove(current, next);
          }
          current := next;
        }
      }
      i := i + 1;
    }
    assert events[i..] == [];
    r := FoldOk(current);
  }

  method CheckTransition(from: RunState, to: RunState) returns (r: TransitionResult)
  {
    var table: map<RunState, set<RunState>> := map[
      Queued := {Planning},
      Planning := {AwaitingPlanApproval, Parked, Failed, Completed},
      AwaitingPlanApproval := {Executing, Cancelled, Planning, Completed},
      Executing := {Verifying, Parked, Failed},
      Verifying := {Executing, AwaitingIntegrationApproval, Parked},
      AwaitingIntegrationApproval := {Integrating, Executing},
      Integrating := {Integrated, Executing},
      Parked := {Executing, Cancelled, Planning, Escalated}
    ];
    var legal := from in table && to in table[from];
    if legal {
      r := TransitionLegal;
    } else {
      r := TransitionIllegal(from, to);
    }
  }
}
