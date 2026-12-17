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
}
