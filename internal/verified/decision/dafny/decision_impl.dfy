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
}
