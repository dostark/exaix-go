module PolicyModel {
  datatype Outcome = DenyRule | AskRule | AllowRule

  datatype Summary = NoRule | DenyFound | AskFound | AllowFound

  datatype BaseOutcome = BaseDeny | BaseAsk | BaseAllow

  datatype EvalOutcome = Denied | ApprovalRequired | Approved

  datatype Rule = Rule(
    actionMatches: bool,
    patternInvalid: bool,
    patternMatches: bool,
    outcome: Outcome
  )

  datatype Policy = Policy(rules: seq<Rule>, defaultOutcome: Outcome)

  datatype Authority = Authority(
    bindingMatches: bool,
    complete: bool,
    sameTenant: bool,
    freshGeneration: bool,
    policyRevisionMatches: bool,
    delegationSatisfied: bool
  )

  datatype Gate = PlanGate | ActionGate | IntegrationGate | UnknownGate

  datatype Profile = Solo | Shared | Regulated | UnknownProfile

  datatype ApproverKind = NoApprover | Person | PolicyApprover

  datatype Approver = Approver(kind: ApproverKind, subject: string)

  datatype Input = Input(
    authority: Authority,
    policy: Policy,
    gate: Gate,
    profile: Profile,
    privileged: bool,
    planAutoApproveOptIn: bool,
    criticReviewPassed: bool,
    requester: string,
    approver: Approver
  )

  ghost function MergeAsk(second: Summary): Summary {
    match second
    case NoRule => AskFound
    case DenyFound => DenyFound
    case AskFound => AskFound
    case AllowFound => AskFound
  }

  ghost function MergeAllow(second: Summary): Summary {
    match second
    case NoRule => AllowFound
    case DenyFound => DenyFound
    case AskFound => AskFound
    case AllowFound => AllowFound
  }

  ghost function Merge(first: Summary, second: Summary): Summary {
    match first
    case NoRule => second
    case DenyFound => DenyFound
    case AskFound => MergeAsk(second)
    case AllowFound => MergeAllow(second)
  }

  ghost function ScanRules(inp: Input, i: int): Summary
    requires 0 <= i <= |inp.policy.rules|
    decreases |inp.policy.rules| - i
  {
    if i == |inp.policy.rules| then
      NoRule
    else if !inp.policy.rules[i].actionMatches then
      ScanRules(inp, i + 1)
    else if inp.policy.rules[i].patternInvalid then
      DenyFound
    else if !inp.policy.rules[i].patternMatches then
      ScanRules(inp, i + 1)
    else
      match inp.policy.rules[i].outcome
      case DenyRule => Merge(DenyFound, ScanRules(inp, i + 1))
      case AskRule => Merge(AskFound, ScanRules(inp, i + 1))
      case AllowRule => Merge(AllowFound, ScanRules(inp, i + 1))
  }

  ghost function BaseOf(inp: Input): BaseOutcome {
    match ScanRules(inp, 0)
    case DenyFound => BaseDeny
    case AskFound => BaseAsk
    case AllowFound => BaseAllow
    case NoRule =>
      match inp.policy.defaultOutcome
      case DenyRule => BaseDeny
      case AskRule => BaseAsk
      case AllowRule => BaseDeny
  }

  ghost predicate AuthorityAllowed(a: Authority) {
    a.bindingMatches && a.complete && a.sameTenant && a.freshGeneration &&
      a.policyRevisionMatches && a.delegationSatisfied
  }

  ghost predicate HasPersonApprover(inp: Input) {
    inp.approver.kind == Person && inp.approver.subject != ""
  }

  ghost predicate HasIndependentApprover(inp: Input) {
    HasPersonApprover(inp) && inp.requester != "" && inp.approver.subject != inp.requester
  }

  ghost function RequireApprover(satisfied: bool): EvalOutcome {
    if satisfied then Approved else ApprovalRequired
  }

  ghost function GateDecision(inp: Input, base: BaseOutcome): EvalOutcome {
    if inp.gate == UnknownGate then
      Denied
    else if inp.profile == UnknownProfile then
      Denied
    else if inp.gate == IntegrationGate then
      RequireApprover(HasIndependentApprover(inp))
    else if inp.gate == PlanGate &&
      (inp.privileged || !inp.planAutoApproveOptIn || !inp.criticReviewPassed) then
      RequireApprover(HasPersonApprover(inp))
    else if base == BaseAsk then
      RequireApprover(HasPersonApprover(inp))
    else if inp.privileged && inp.profile != Solo then
      RequireApprover(HasPersonApprover(inp))
    else
      Approved
  }

  ghost function Evaluate(inp: Input): EvalOutcome {
    if !AuthorityAllowed(inp.authority) then
      Denied
    else
      match BaseOf(inp)
      case BaseDeny => Denied
      case BaseAsk => GateDecision(inp, BaseAsk)
      case BaseAllow => GateDecision(inp, BaseAllow)
  }

  lemma MergeDenyWins(s: Summary)
    ensures Merge(DenyFound, s) == DenyFound
    ensures Merge(s, DenyFound) == DenyFound
  {
    match s
    case NoRule =>
    case DenyFound =>
    case AskFound =>
    case AllowFound =>
  }

  lemma MergeAskWinsOverAllow()
    ensures Merge(AskFound, AllowFound) == AskFound
    ensures Merge(AllowFound, AskFound) == AskFound
  {
  }

  lemma DenyRuleWinsInScan(inp: Input, i: int)
    requires 0 <= i < |inp.policy.rules|
    requires inp.policy.rules[i].actionMatches
    requires !inp.policy.rules[i].patternInvalid
    requires inp.policy.rules[i].patternMatches
    requires inp.policy.rules[i].outcome == DenyRule
    ensures ScanRules(inp, i) == DenyFound
  {
    MergeDenyWins(ScanRules(inp, i + 1));
  }

  lemma InvalidPatternDeniedInScan(inp: Input, i: int)
    requires 0 <= i < |inp.policy.rules|
    requires inp.policy.rules[i].actionMatches
    requires inp.policy.rules[i].patternInvalid
    ensures ScanRules(inp, i) == DenyFound
  {
  }

  lemma DefaultAllowDenied(inp: Input)
    requires |inp.policy.rules| == 0
    requires inp.policy.defaultOutcome == AllowRule
    ensures BaseOf(inp) == BaseDeny
  {
  }

  lemma DefaultAllowDeniedEvaluation(inp: Input)
    requires AuthorityAllowed(inp.authority)
    requires |inp.policy.rules| == 0
    requires inp.policy.defaultOutcome == AllowRule
    ensures Evaluate(inp) == Denied
  {
  }

  lemma DefaultAllowDeniedNoMatch(inp: Input)
    requires AuthorityAllowed(inp.authority)
    requires ScanRules(inp, 0) == NoRule
    requires inp.policy.defaultOutcome == AllowRule
    ensures BaseOf(inp) == BaseDeny
    ensures Evaluate(inp) == Denied
  {
  }

  lemma AskRequiresHuman(inp: Input)
    requires inp.gate == ActionGate
    requires inp.profile != UnknownProfile
    requires BaseOf(inp) == BaseAsk
    requires !HasPersonApprover(inp)
    ensures GateDecision(inp, BaseAsk) == ApprovalRequired
  {
  }

  lemma DenySuffixPropagates(inp: Input, start: int, i: int)
    requires 0 <= start <= i <= |inp.policy.rules|
    requires ScanRules(inp, i) == DenyFound
    decreases i - start
    ensures ScanRules(inp, start) == DenyFound
  {
    if start < i {
      DenySuffixPropagates(inp, start + 1, i);
      MergeDenyWins(ScanRules(inp, start + 1));
    }
  }

  lemma DenyRuleDeniesEvaluation(inp: Input, i: int)
    requires AuthorityAllowed(inp.authority)
    requires 0 <= i < |inp.policy.rules|
    requires inp.policy.rules[i].actionMatches
    requires !inp.policy.rules[i].patternInvalid
    requires inp.policy.rules[i].patternMatches
    requires inp.policy.rules[i].outcome == DenyRule
    ensures Evaluate(inp) == Denied
  {
    DenyRuleWinsInScan(inp, i);
    DenySuffixPropagates(inp, 0, i);
  }

  lemma InvalidPatternDeniesEvaluation(inp: Input, i: int)
    requires AuthorityAllowed(inp.authority)
    requires 0 <= i < |inp.policy.rules|
    requires inp.policy.rules[i].actionMatches
    requires inp.policy.rules[i].patternInvalid
    ensures Evaluate(inp) == Denied
  {
    InvalidPatternDeniedInScan(inp, i);
    DenySuffixPropagates(inp, 0, i);
  }

  lemma BindingMismatchDenied(inp: Input)
    requires !inp.authority.bindingMatches
    ensures Evaluate(inp) == Denied
  {
  }

  lemma IncompleteAuthorityDenied(inp: Input)
    requires !inp.authority.complete
    ensures Evaluate(inp) == Denied
  {
  }

  lemma CrossTenantDenied(inp: Input)
    requires !inp.authority.sameTenant
    ensures Evaluate(inp) == Denied
  {
  }

  lemma StaleGenerationDenied(inp: Input)
    requires !inp.authority.freshGeneration
    ensures Evaluate(inp) == Denied
  {
  }

  lemma PolicyRevisionDenied(inp: Input)
    requires !inp.authority.policyRevisionMatches
    ensures Evaluate(inp) == Denied
  {
  }

  lemma UndelegatedActionDenied(inp: Input)
    requires !inp.authority.delegationSatisfied
    ensures Evaluate(inp) == Denied
  {
  }

  lemma IntegrationRequiresIndependentHuman(inp: Input)
    requires inp.gate == IntegrationGate
    requires inp.profile != UnknownProfile
    requires !HasIndependentApprover(inp)
    ensures GateDecision(inp, BaseAllow) == ApprovalRequired
  {
  }

  lemma PlanGateRequiresHuman(inp: Input)
    requires inp.gate == PlanGate
    requires inp.profile != UnknownProfile
    requires inp.privileged || !inp.planAutoApproveOptIn || !inp.criticReviewPassed
    requires !HasPersonApprover(inp)
    ensures GateDecision(inp, BaseAllow) == ApprovalRequired
  {
  }

  lemma PrivilegedSharedRequiresHuman(inp: Input)
    requires inp.gate == ActionGate
    requires inp.profile != UnknownProfile
    requires inp.privileged && inp.profile != Solo
    requires !HasPersonApprover(inp)
    ensures GateDecision(inp, BaseAllow) == ApprovalRequired
  {
  }

  lemma UnknownGateDenied(inp: Input)
    requires AuthorityAllowed(inp.authority)
    requires inp.gate == UnknownGate
    ensures Evaluate(inp) == Denied
  {
  }

  lemma UnknownProfileDenied(inp: Input)
    requires AuthorityAllowed(inp.authority)
    requires inp.profile == UnknownProfile
    ensures Evaluate(inp) == Denied
  {
  }

  ghost function AllowInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([Rule(true, false, true, AllowRule)], DenyRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function DefaultAllowInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([], AllowRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function NoMatchDefaultAllowInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([Rule(false, false, false, DenyRule)], AllowRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function DenyPrecedenceInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([
        Rule(true, false, true, AllowRule),
        Rule(true, false, true, AskRule),
        Rule(true, false, true, DenyRule)
      ], AllowRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function InvalidPatternInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([Rule(true, true, false, AllowRule)], DenyRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function MismatchInput(): Input {
    Input(
      Authority(false, true, true, true, true, true),
      Policy([Rule(true, false, true, AllowRule)], DenyRule),
      ActionGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  ghost function IntegrationNoHumanInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([Rule(true, false, true, AllowRule)], DenyRule),
      IntegrationGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(NoApprover, "")
    )
  }

  ghost function UnknownGateInput(): Input {
    Input(
      Authority(true, true, true, true, true, true),
      Policy([Rule(true, false, true, AllowRule)], DenyRule),
      UnknownGate,
      Solo,
      false,
      false,
      false,
      "user-1",
      Approver(Person, "user-1")
    )
  }

  lemma CriterionWitness()
    ensures Evaluate(AllowInput()) == Approved
    ensures Evaluate(DefaultAllowInput()) == Denied
    ensures Evaluate(NoMatchDefaultAllowInput()) == Denied
    ensures Evaluate(DenyPrecedenceInput()) == Denied
    ensures Evaluate(InvalidPatternInput()) == Denied
    ensures Evaluate(MismatchInput()) == Denied
    ensures GateDecision(IntegrationNoHumanInput(), BaseAllow) == ApprovalRequired
    ensures Evaluate(UnknownGateInput()) == Denied
  {
  }
}
