include "dispatch_contracts.dfy"

module DispatchImpl refines DispatchContracts {
  method Evaluate(req: Request) returns (r: DispatchStatus)
  {
    if req.policy != PApproved {
      return BlockedPolicy;
    }
    var workAllowed := match req.run.deliverable
      case InvalidDeliverable => false
      case OtherDeliverable => req.purpose == OtherWork
      case CodeChange => true;
    assert workAllowed == WorkAllowed(req);
    if !workAllowed {
      return BlockedPolicy;
    }
    if !req.run.parentSet && req.run.hasChildClass {
      return BlockedGrant;
    }
    if req.run.parentSet {
      var decisionAllowed := match req.decision
        case NoDecision => true
        case Decision(runId, repoId, integrationSet) =>
          runId == req.run.runId && (!integrationSet || repoId == req.run.repoId);
      var grantAllowed := match req.grant
        case NoGrant => true
        case Grant(runId, resourceId) =>
          runId == req.run.runId && resourceId == req.run.repoId;
      var childAllowed := req.run.runId != "" && req.run.repoId != "" &&
        decisionAllowed && grantAllowed;
      assert childAllowed == ChildApprovalAllowed(req);
      if !childAllowed {
        return BlockedGrant;
      }
    }

    var runOver := match req.budget.runCap
      case NoCap => false
      case Cap(limit) =>
        match req.budget.runSpend
          case Invalid => true
          case Valid(s) =>
            match req.budget.estimate
              case Invalid => true
              case Valid(e) => limit < 0 || s < 0 || e < 0 || s + e > limit;
    assert runOver == OverCap(req.budget.runSpend, req.budget.runCap, req.budget.estimate);
    if runOver {
      return BlockedBudget(RunScope);
    }

    var repoOver := match req.budget.repoCap
      case NoCap => false
      case Cap(limit) =>
        match req.budget.repoSpend
          case Invalid => true
          case Valid(s) =>
            match req.budget.estimate
              case Invalid => true
              case Valid(e) => limit < 0 || s < 0 || e < 0 || s + e > limit;
    assert repoOver == OverCap(req.budget.repoSpend, req.budget.repoCap, req.budget.estimate);
    if repoOver {
      return BlockedBudget(RepoScope);
    }

    var dailyOver := match req.budget.dailyCap
      case NoCap => false
      case Cap(limit) =>
        match req.budget.dailySpend
          case Invalid => true
          case Valid(s) =>
            match req.budget.estimate
              case Invalid => true
              case Valid(e) => limit < 0 || s < 0 || e < 0 || s + e > limit;
    assert dailyOver == OverCap(req.budget.dailySpend, req.budget.dailyCap, req.budget.estimate);
    if dailyOver {
      return BlockedBudget(DailyScope);
    }

    if req.budget.runningSlots >= req.budget.maxSlots {
      return Queued;
    }
    r := Allowed;
  }
}
