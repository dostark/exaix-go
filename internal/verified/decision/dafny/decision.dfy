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

  datatype GrantState =
    | GrantPending
    | GrantApproved
    | GrantConsumed
    | GrantRevoked
    | GrantExpired

  datatype GrantEvent =
    | GrantUnset
    | GrantStateValue(state: GrantState)
    | GrantUnknown

  datatype GrantScope = GrantScope(
    operationId: string,
    tenantId: string,
    resourceId: string,
    policyRevision: string,
    contentDigest: string
  )

  datatype GrantFoldResult =
    | GrantFoldOk(state: GrantState)
    | GrantMissingState(index: nat)
    | GrantIllegalMove(index: nat, fromState: GrantState)

  datatype GrantCheckResult =
    | CheckUsable
    | CheckNotApproved
    | CheckConsumed
    | CheckRevoked
    | CheckExpired
    | CheckScopeMismatch

  predicate IsLegalGrantMove(from: GrantState, to: GrantState) {
    match from
    case GrantPending => to == GrantApproved || to == GrantRevoked || to == GrantExpired
    case GrantApproved => to == GrantConsumed || to == GrantRevoked || to == GrantExpired
    case GrantConsumed => false
    case GrantRevoked => false
    case GrantExpired => false
  }

  ghost function FoldGrantFrom(state: GrantState, events: seq<GrantEvent>, offset: nat): GrantFoldResult
    decreases |events|
  {
    if |events| == 0 then
      GrantFoldOk(state)
    else
      match events[0]
      case GrantUnset => GrantMissingState(offset)
      case GrantUnknown => GrantIllegalMove(offset, state)
      case GrantStateValue(next) =>
        if IsLegalGrantMove(state, next) then
          FoldGrantFrom(next, events[1..], offset + 1)
        else
          GrantIllegalMove(offset, state)
  }

  function ApplyGrantExpiry(result: GrantFoldResult, expired: bool): GrantFoldResult {
    match result
    case GrantFoldOk(state) =>
      if expired && (state == GrantPending || state == GrantApproved) then
        GrantFoldOk(GrantExpired)
      else
        GrantFoldOk(state)
    case GrantMissingState(index) => GrantMissingState(index)
    case GrantIllegalMove(index, state) => GrantIllegalMove(index, state)
  }

  ghost function FoldGrantSpec(events: seq<GrantEvent>, expired: bool): GrantFoldResult {
    ApplyGrantExpiry(FoldGrantFrom(GrantPending, events, 0), expired)
  }

  predicate ScopeEquals(grantScope: GrantScope, expectedScope: GrantScope) {
    grantScope.operationId == expectedScope.operationId &&
    grantScope.tenantId == expectedScope.tenantId &&
    grantScope.resourceId == expectedScope.resourceId &&
    grantScope.policyRevision == expectedScope.policyRevision &&
    grantScope.contentDigest == expectedScope.contentDigest
  }

  ghost function CheckGrantSpec(
    state: GrantState,
    grantScope: GrantScope,
    expectedScope: GrantScope
  ): GrantCheckResult {
    match state
    case GrantPending => CheckNotApproved
    case GrantConsumed => CheckConsumed
    case GrantRevoked => CheckRevoked
    case GrantExpired => CheckExpired
    case GrantApproved =>
      if ScopeEquals(grantScope, expectedScope) then
        CheckUsable
      else
        CheckScopeMismatch
  }

  lemma TerminalStatesHaveNoLegalMove(from: GrantState, to: GrantState)
    requires from == GrantConsumed || from == GrantRevoked || from == GrantExpired
    ensures !IsLegalGrantMove(from, to)
  {
  }

  lemma UnknownEventNeverLegal(state: GrantState, events: seq<GrantEvent>)
    requires events == [GrantUnknown]
    ensures FoldGrantFrom(state, events, 0) == GrantIllegalMove(0, state)
  {
  }

  lemma ConsumptionOnlyFromApproved(from: GrantState)
    requires IsLegalGrantMove(from, GrantConsumed)
    ensures from == GrantApproved
  {
  }

  lemma ExpiryOnlyFromOpenState(from: GrantState)
    requires IsLegalGrantMove(from, GrantExpired)
    ensures from == GrantPending || from == GrantApproved
  {
  }

  lemma ApplyExpiryOnlyOpenStates(state: GrantState, expired: bool)
    requires expired && (state == GrantPending || state == GrantApproved)
    ensures ApplyGrantExpiry(GrantFoldOk(state), expired) == GrantFoldOk(GrantExpired)
  {
  }

  lemma ApplyExpiryKeepsTerminalStates(state: GrantState, expired: bool)
    requires state == GrantConsumed || state == GrantRevoked || state == GrantExpired
    ensures ApplyGrantExpiry(GrantFoldOk(state), expired) == GrantFoldOk(state)
  {
  }

  lemma ConsumedSingleUse(to: GrantState, grantScope: GrantScope, expectedScope: GrantScope)
    ensures !IsLegalGrantMove(GrantConsumed, to)
    ensures CheckGrantSpec(GrantConsumed, grantScope, expectedScope) == CheckConsumed
  {
  }

  lemma GrantCriterionWitness()
    ensures FoldGrantSpec([GrantStateValue(GrantApproved)], false) == GrantFoldOk(GrantApproved)
    ensures FoldGrantSpec(
      [GrantStateValue(GrantApproved), GrantStateValue(GrantConsumed)], false
    ) == GrantFoldOk(GrantConsumed)
    ensures FoldGrantSpec(
      [GrantStateValue(GrantApproved), GrantStateValue(GrantConsumed), GrantStateValue(GrantApproved)],
      false
    ) == GrantIllegalMove(2, GrantConsumed)
    ensures FoldGrantSpec([], true) == GrantFoldOk(GrantExpired)
    ensures FoldGrantSpec([GrantStateValue(GrantApproved)], true) == GrantFoldOk(GrantExpired)
    ensures FoldGrantSpec([GrantStateValue(GrantRevoked)], true) == GrantFoldOk(GrantRevoked)
    ensures FoldGrantSpec([GrantUnset], false) == GrantMissingState(0)
    ensures FoldGrantSpec([GrantUnknown], false) == GrantIllegalMove(0, GrantPending)
    ensures CheckGrantSpec(
      GrantApproved, GrantScope("op", "t", "r", "rev", "d"), GrantScope("op", "t", "r", "rev", "d")
    ) == CheckUsable
    ensures CheckGrantSpec(
      GrantConsumed, GrantScope("op", "t", "r", "rev", "d"), GrantScope("op", "t", "r", "rev", "d")
    ) == CheckConsumed
  {
  }
}
