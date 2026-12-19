module DispatchModel {
  datatype Purpose = Implementer | OtherWork

  datatype Deliverable = CodeChange | OtherDeliverable | InvalidDeliverable

  datatype PolicyEval = PDenied | PApprovalRequired | PApproved

  datatype BudgetScope = RunScope | RepoScope | DailyScope

  datatype OptScope = NoBlock | Blocked(scope: BudgetScope)

  datatype DispatchStatus = Allowed | Queued | BlockedPolicy | BlockedBudget(scope: BudgetScope) | BlockedGrant

  datatype Amount = Valid(value: int) | Invalid

  datatype OptionalCap = NoCap | Cap(value: int)

  datatype Budget = Budget(
    runSpend: Amount,
    runCap: OptionalCap,
    repoSpend: Amount,
    repoCap: OptionalCap,
    dailySpend: Amount,
    dailyCap: OptionalCap,
    estimate: Amount,
    runningSlots: int,
    maxSlots: int
  )

  datatype DecisionRef = NoDecision | Decision(runId: string, repoId: string, integrationSet: bool)

  datatype GrantRef = NoGrant | Grant(runId: string, resourceId: string)

  datatype Run = Run(
    runId: string,
    repoId: string,
    deliverable: Deliverable,
    parentSet: bool,
    hasChildClass: bool
  )

  datatype Request = Request(
    run: Run,
    purpose: Purpose,
    policy: PolicyEval,
    decision: DecisionRef,
    grant: GrantRef,
    budget: Budget
  )

  ghost predicate WorkAllowed(req: Request) {
    match req.run.deliverable
    case InvalidDeliverable => false
    case OtherDeliverable => req.purpose == OtherWork
    case CodeChange => true
  }

  ghost function DecisionAllowed(req: Request): bool {
    match req.decision
    case NoDecision => true
    case Decision(runId, repoId, integrationSet) =>
      runId == req.run.runId && (!integrationSet || repoId == req.run.repoId)
  }

  ghost function GrantAllowed(req: Request): bool {
    match req.grant
    case NoGrant => true
    case Grant(runId, resourceId) =>
      runId == req.run.runId && resourceId == req.run.repoId
  }

  ghost predicate ChildApprovalAllowed(req: Request) {
    req.run.runId != "" && req.run.repoId != "" &&
      DecisionAllowed(req) && GrantAllowed(req)
  }

  ghost function OverCap(spend: Amount, cap: OptionalCap, estimate: Amount): bool {
    match cap
    case NoCap => false
    case Cap(limit) =>
      match spend
      case Invalid => true
      case Valid(s) =>
        match estimate
        case Invalid => true
        case Valid(e) => limit < 0 || s < 0 || e < 0 || s + e > limit
  }

  ghost function BudgetBlock(budget: Budget): OptScope {
    if OverCap(budget.runSpend, budget.runCap, budget.estimate) then
      Blocked(RunScope)
    else if OverCap(budget.repoSpend, budget.repoCap, budget.estimate) then
      Blocked(RepoScope)
    else if OverCap(budget.dailySpend, budget.dailyCap, budget.estimate) then
      Blocked(DailyScope)
    else
      NoBlock
  }

  ghost function EvaluateDispatch(req: Request): DispatchStatus {
    if req.policy != PApproved then
      BlockedPolicy
    else if !WorkAllowed(req) then
      BlockedPolicy
    else if !req.run.parentSet && req.run.hasChildClass then
      BlockedGrant
    else if req.run.parentSet && !ChildApprovalAllowed(req) then
      BlockedGrant
    else
      match BudgetBlock(req.budget)
      case Blocked(scope) => BlockedBudget(scope)
      case NoBlock =>
        if req.budget.runningSlots >= req.budget.maxSlots then
          Queued
        else
          Allowed
  }

  lemma PolicyDenialPrecedesOtherChecks(req: Request)
    requires req.policy != PApproved
    ensures EvaluateDispatch(req) == BlockedPolicy
  {
  }

  lemma InvalidWorkDenied(req: Request)
    requires req.policy == PApproved
    requires !WorkAllowed(req)
    ensures EvaluateDispatch(req) == BlockedPolicy
  {
  }

  lemma RootChildClassBlocked(req: Request)
    requires req.policy == PApproved
    requires WorkAllowed(req)
    requires !req.run.parentSet && req.run.hasChildClass
    ensures EvaluateDispatch(req) == BlockedGrant
  {
  }

  lemma DecisionOtherRunRefused(req: Request)
    requires req.run.parentSet
    requires req.run.runId != "" && req.run.repoId != ""
    requires req.decision.Decision?
    requires req.decision.runId != req.run.runId
    ensures !DecisionAllowed(req)
    ensures !ChildApprovalAllowed(req)
  {
  }

  lemma DecisionOtherRepoRefused(req: Request)
    requires req.run.parentSet
    requires req.run.runId != "" && req.run.repoId != ""
    requires req.decision.Decision?
    requires req.decision.integrationSet
    requires req.decision.repoId != req.run.repoId
    ensures !DecisionAllowed(req)
    ensures !ChildApprovalAllowed(req)
  {
  }

  lemma GrantOtherRunRefused(req: Request)
    requires req.run.parentSet
    requires req.run.runId != "" && req.run.repoId != ""
    requires req.grant.Grant?
    requires req.grant.runId != req.run.runId
    ensures !GrantAllowed(req)
    ensures !ChildApprovalAllowed(req)
  {
  }

  lemma GrantOtherRepoRefused(req: Request)
    requires req.run.parentSet
    requires req.run.runId != "" && req.run.repoId != ""
    requires req.grant.Grant?
    requires req.grant.resourceId != req.run.repoId
    ensures !GrantAllowed(req)
    ensures !ChildApprovalAllowed(req)
  {
  }

  lemma InvalidEstimateBlocksFirstCappedScope(budget: Budget)
    requires budget.runCap.Cap?
    requires budget.estimate.Invalid?
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma NegativeCapBlocks(budget: Budget)
    requires budget.runCap.Cap? && budget.runCap.value < 0
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma SpendOverRunCapBlocks(budget: Budget)
    requires budget.runCap.Cap?
    requires budget.runSpend.Valid?
    requires budget.estimate.Valid?
    requires budget.runSpend.value + budget.estimate.value > budget.runCap.value
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma SpendOverRepoCapBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap?
    requires budget.repoSpend.Valid?
    requires budget.estimate.Valid?
    requires budget.repoSpend.value + budget.estimate.value > budget.repoCap.value
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma NegativeSpendBlocksFirstCappedScope(budget: Budget)
    requires budget.runCap.Cap?
    requires budget.runSpend.Valid?
    requires budget.runSpend.value < 0
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma InvalidRunSpendBlocksFirstCappedScope(budget: Budget)
    requires budget.runCap.Cap?
    requires budget.runSpend.Invalid?
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma NegativeEstimateBlocksFirstCappedScope(budget: Budget)
    requires budget.runCap.Cap?
    requires budget.estimate.Valid?
    requires budget.estimate.value < 0
    ensures BudgetBlock(budget) == Blocked(RunScope)
  {
  }

  lemma InvalidRepoSpendBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap?
    requires budget.repoSpend.Invalid?
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma InvalidRepoEstimateBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap?
    requires budget.estimate.Invalid?
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma NegativeRepoSpendBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap?
    requires budget.repoSpend.Valid?
    requires budget.repoSpend.value < 0
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma NegativeRepoEstimateBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap?
    requires budget.estimate.Valid?
    requires budget.estimate.value < 0
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma InvalidDailySpendBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap?
    requires budget.dailySpend.Invalid?
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  lemma InvalidDailyEstimateBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap?
    requires budget.estimate.Invalid?
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  lemma SpendOverDailyCapBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap?
    requires budget.dailySpend.Valid?
    requires budget.estimate.Valid?
    requires budget.dailySpend.value + budget.estimate.value > budget.dailyCap.value
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  lemma NegativeDailySpendBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap?
    requires budget.dailySpend.Valid?
    requires budget.dailySpend.value < 0
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  lemma NegativeDailyEstimateBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap?
    requires budget.estimate.Valid?
    requires budget.estimate.value < 0
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  lemma NegativeRepoCapBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires budget.repoCap.Cap? && budget.repoCap.value < 0
    ensures BudgetBlock(budget) == Blocked(RepoScope)
  {
  }

  lemma NegativeDailyCapBlocks(budget: Budget)
    requires !OverCap(budget.runSpend, budget.runCap, budget.estimate)
    requires !OverCap(budget.repoSpend, budget.repoCap, budget.estimate)
    requires budget.dailyCap.Cap? && budget.dailyCap.value < 0
    ensures BudgetBlock(budget) == Blocked(DailyScope)
  {
  }

  ghost function ValidBudget(): Budget {
    Budget(
      Valid(0),
      NoCap,
      Valid(0),
      NoCap,
      Valid(0),
      NoCap,
      Valid(0),
      0,
      1
    )
  }

  ghost function AllowedRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      ValidBudget()
    )
  }

  ghost function PolicyDeniedRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PDenied,
      NoDecision,
      NoGrant,
      ValidBudget()
    )
  }

  ghost function ChildWrongRunRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, true, false),
      Implementer,
      PApproved,
      Decision("run-2", "repo-1", false),
      NoGrant,
      ValidBudget()
    )
  }

  ghost function OverBudgetRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      Budget(
        Valid(1),
        Cap(100),
        Valid(8),
        Cap(10),
        Valid(0),
        NoCap,
        Valid(3),
        0,
        1
      )
    )
  }

  ghost function WorkDeniedRequest(): Request {
    Request(
      Run("run-1", "repo-1", OtherDeliverable, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      ValidBudget()
    )
  }

  ghost function RootChildRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, true),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      ValidBudget()
    )
  }

  ghost function NegativeSpendRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      Budget(
        Valid(-1),
        Cap(100),
        Valid(0),
        NoCap,
        Valid(0),
        NoCap,
        Valid(0),
        0,
        1
      )
    )
  }

  ghost function DailyCapRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      Budget(
        Valid(1),
        Cap(100),
        Valid(1),
        Cap(100),
        Valid(4),
        Cap(5),
        Valid(2),
        0,
        1
      )
    )
  }

  ghost function InvalidEstimateRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      Budget(
        Valid(0),
        Cap(100),
        Valid(0),
        NoCap,
        Valid(0),
        NoCap,
        Invalid,
        0,
        1
      )
    )
  }

  ghost function InvalidDailySpendRequest(): Request {
    Request(
      Run("run-1", "repo-1", CodeChange, false, false),
      Implementer,
      PApproved,
      NoDecision,
      NoGrant,
      Budget(
        Valid(0),
        NoCap,
        Valid(0),
        NoCap,
        Invalid,
        Cap(10),
        Valid(0),
        0,
        1
      )
    )
  }

  lemma CriterionWitness()
    ensures EvaluateDispatch(AllowedRequest()) == Allowed
    ensures EvaluateDispatch(PolicyDeniedRequest()) == BlockedPolicy
    ensures EvaluateDispatch(WorkDeniedRequest()) == BlockedPolicy
    ensures EvaluateDispatch(RootChildRequest()) == BlockedGrant
    ensures EvaluateDispatch(ChildWrongRunRequest()) == BlockedGrant
    ensures EvaluateDispatch(OverBudgetRequest()) == BlockedBudget(RepoScope)
    ensures EvaluateDispatch(NegativeSpendRequest()) == BlockedBudget(RunScope)
    ensures EvaluateDispatch(DailyCapRequest()) == BlockedBudget(DailyScope)
    ensures EvaluateDispatch(InvalidEstimateRequest()) == BlockedBudget(RunScope)
    ensures EvaluateDispatch(InvalidDailySpendRequest()) == BlockedBudget(DailyScope)
  {
  }
}
