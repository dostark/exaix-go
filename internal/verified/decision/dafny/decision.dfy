module DecisionModel {
  datatype Gate = GatePlan | GateAction | GateIntegration

  datatype PlanScope = PlanScope(
    planDigest: string,
    criteria: set<string>,
    holdouts: set<string>,
    holdoutsValid: bool
  )

  datatype ActionScope = ActionScope(
    action: string,
    resourceId: string,
    operationId: string,
    argumentsDigest: string
  )

  datatype IntegrationScope = IntegrationScope(
    repositoryId: string,
    targetRef: string,
    baseRevision: string,
    candidateTree: string
  )

  datatype DecisionScope = DecisionScope(
    present: bool,
    plan: PlanScope,
    action: ActionScope,
    integration: IntegrationScope
  )

  datatype ConsumeResult =
    | ConsumeAllowed
    | ScopeMismatch
    | AlreadyConsumed

  predicate SameDigestSet(a: set<string>, b: set<string>) {
    a == b
  }

  predicate PlanScopeMatches(decisionScope: PlanScope, expectedScope: PlanScope) {
    decisionScope.planDigest == expectedScope.planDigest &&
    SameDigestSet(decisionScope.criteria, expectedScope.criteria) &&
    SameDigestSet(decisionScope.holdouts, expectedScope.holdouts) &&
    decisionScope.holdoutsValid && expectedScope.holdoutsValid
  }

  predicate ScopeMatches(
    gate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  ) {
    if !decisionScope.present || !expectedScope.present then
      false
    else
      match gate
      case GatePlan => PlanScopeMatches(decisionScope.plan, expectedScope.plan)
      case GateAction => decisionScope.action == expectedScope.action
      case GateIntegration => decisionScope.integration == expectedScope.integration
  }

  ghost function ConsumeSpec(
    alreadyConsumed: bool,
    decisionId: string,
    decisionRun: string,
    expectedRun: string,
    decisionGate: Gate,
    expectedGate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  ): ConsumeResult {
    if decisionId == "" || expectedRun == "" || decisionRun != expectedRun ||
      decisionGate != expectedGate || !ScopeMatches(expectedGate, decisionScope, expectedScope) then
      ScopeMismatch
    else if alreadyConsumed then
      AlreadyConsumed
    else
      ConsumeAllowed
  }

  lemma SameDigestSetOrderIndependent(a: set<string>, b: set<string>)
    ensures SameDigestSet(a, b) == SameDigestSet(b, a)
  {
  }

  lemma DigestSetEqualityIgnoresOrder(a: set<string>, b: set<string>)
    ensures (forall x :: x in a <==> x in b) <==> SameDigestSet(a, b)
  {
  }

  lemma PlanScopeMatchExact(decisionScope: DecisionScope, expectedScope: DecisionScope)
    requires ScopeMatches(GatePlan, decisionScope, expectedScope)
    ensures decisionScope.present && expectedScope.present
    ensures decisionScope.plan.planDigest == expectedScope.plan.planDigest
    ensures SameDigestSet(decisionScope.plan.criteria, expectedScope.plan.criteria)
    ensures SameDigestSet(decisionScope.plan.holdouts, expectedScope.plan.holdouts)
    ensures decisionScope.plan.holdoutsValid && expectedScope.plan.holdoutsValid
  {
  }

  lemma ActionScopeMatchExact(decisionScope: DecisionScope, expectedScope: DecisionScope)
    requires ScopeMatches(GateAction, decisionScope, expectedScope)
    ensures decisionScope.present && expectedScope.present
    ensures decisionScope.action.action == expectedScope.action.action
    ensures decisionScope.action.resourceId == expectedScope.action.resourceId
    ensures decisionScope.action.operationId == expectedScope.action.operationId
    ensures decisionScope.action.argumentsDigest == expectedScope.action.argumentsDigest
  {
  }

  lemma IntegrationScopeMatchExact(decisionScope: DecisionScope, expectedScope: DecisionScope)
    requires ScopeMatches(GateIntegration, decisionScope, expectedScope)
    ensures decisionScope.present && expectedScope.present
    ensures decisionScope.integration.repositoryId == expectedScope.integration.repositoryId
    ensures decisionScope.integration.targetRef == expectedScope.integration.targetRef
    ensures decisionScope.integration.baseRevision == expectedScope.integration.baseRevision
    ensures decisionScope.integration.candidateTree == expectedScope.integration.candidateTree
  {
  }

  lemma SingleUseConsumedRefusesRepeat(
    decisionId: string,
    decisionRun: string,
    expectedRun: string,
    decisionGate: Gate,
    expectedGate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  )
    requires decisionId != ""
    requires expectedRun != ""
    requires decisionRun == expectedRun
    requires decisionGate == expectedGate
    requires ScopeMatches(expectedGate, decisionScope, expectedScope)
    ensures ConsumeSpec(false, decisionId, decisionRun, expectedRun, decisionGate, expectedGate,
      decisionScope, expectedScope) == ConsumeAllowed
    ensures ConsumeSpec(true, decisionId, decisionRun, expectedRun, decisionGate, expectedGate,
      decisionScope, expectedScope) == AlreadyConsumed
  {
  }

  lemma AllowedRequiresUnconsumed(
    alreadyConsumed: bool,
    decisionId: string,
    decisionRun: string,
    expectedRun: string,
    decisionGate: Gate,
    expectedGate: Gate,
    decisionScope: DecisionScope,
    expectedScope: DecisionScope
  )
    ensures ConsumeSpec(alreadyConsumed, decisionId, decisionRun, expectedRun, decisionGate,
      expectedGate, decisionScope, expectedScope) != ConsumeAllowed || !alreadyConsumed
  {
  }

  lemma CriterionWitness()
    ensures ConsumeSpec(false, "dec-1", "run-1", "run-1", GatePlan, GatePlan,
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", "")),
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", ""))) == ConsumeAllowed
    ensures ConsumeSpec(true, "dec-1", "run-1", "run-1", GatePlan, GatePlan,
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", "")),
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", ""))) == AlreadyConsumed
    ensures ConsumeSpec(false, "", "run-1", "run-1", GatePlan, GatePlan,
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", "")),
      DecisionScope(true, PlanScope("plan-1", {"crit-1"}, {}, true),
        ActionScope("", "", "", ""), IntegrationScope("", "", "", ""))) == ScopeMismatch
  {
  }
}
