include "lifecycle.dfy"

abstract module LifecycleContracts {
  import opened LifecycleModel

  datatype TransitionResult =
    | TransitionLegal
    | TransitionIllegal(from: RunState, to: RunState)

  ghost function TransitionSpec(from: RunState, to: RunState): TransitionResult {
    if Legal(from, to) then TransitionLegal else TransitionIllegal(from, to)
  }

  predicate FoldRunPre(targetRunId: string, events: seq<Event>) {
    true
  }

  method FoldRun(targetRunId: string, events: seq<Event>) returns (r: FoldResult)
    requires FoldRunPre(targetRunId, events)
    ensures r == FoldSpec(targetRunId, events)

  lemma FoldRunWitness()
    ensures FoldRunPre("run-1", [])
  {
  }

  predicate CheckTransitionPre(from: RunState, to: RunState) {
    true
  }

  method CheckTransition(from: RunState, to: RunState) returns (r: TransitionResult)
    requires CheckTransitionPre(from, to)
    ensures r == TransitionSpec(from, to)
    ensures (r == TransitionLegal) <==> Legal(from, to)

  lemma CheckTransitionWitness()
    ensures CheckTransitionPre(Queued, Planning)
  {
  }
}
