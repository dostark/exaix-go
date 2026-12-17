include "decision.dfy"

abstract module DecisionContracts {
  import opened DecisionModel

  predicate ConsumePre(
    alreadyConsumed: bool,
    decisionId: string,
    decisionRun: string,
    expectedRun: string,
    decisionGate: Gate,
    expectedGate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  ) {
    true
  }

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
    requires ConsumePre(alreadyConsumed, decisionId, decisionRun, expectedRun,
      decisionGate, expectedGate, decisionScope, expectedScope)
    ensures r == ConsumeSpec(alreadyConsumed, decisionId, decisionRun, expectedRun,
      decisionGate, expectedGate, decisionScope, expectedScope)

  lemma ConsumeWitness()
    ensures ConsumePre(false, "dec-1", "run-1", "run-1", GatePlan, GatePlan,
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", "")),
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", "")))
  {
  }

  predicate FoldGrantPre(events: seq<GrantEvent>, expired: bool) {
    true
  }

  method FoldGrant(events: seq<GrantEvent>, expired: bool) returns (r: GrantFoldResult)
    requires FoldGrantPre(events, expired)
    ensures r == FoldGrantSpec(events, expired)

  lemma FoldGrantWitness()
    ensures FoldGrantPre([], false)
  {
  }

  predicate CheckGrantPre(state: GrantState, grantScope: GrantScope, expectedScope: GrantScope) {
    true
  }

  method CheckGrant(
    state: GrantState,
    grantScope: GrantScope,
    expectedScope: GrantScope
  ) returns (r: GrantCheckResult)
    requires CheckGrantPre(state, grantScope, expectedScope)
    ensures r == CheckGrantSpec(state, grantScope, expectedScope)

  lemma CheckGrantWitness()
    ensures CheckGrantPre(GrantApproved, GrantScope("op", "t", "r", "rev", "d"),
      GrantScope("op", "t", "r", "rev", "d"))
  {
  }
}
