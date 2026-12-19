include "policy_contracts.dfy"

module PolicyImpl refines PolicyContracts {
  method Decide(inp: Input) returns (r: EvalOutcome)
  {
    if !(inp.authority.bindingMatches && inp.authority.complete && inp.authority.sameTenant &&
      inp.authority.freshGeneration && inp.authority.policyRevisionMatches &&
      inp.authority.delegationSatisfied) {
      return Denied;
    }
    var summary: Summary := NoRule;
    var i := 0;
    while i < |inp.policy.rules|
      invariant 0 <= i <= |inp.policy.rules|
      invariant Merge(summary, ScanRules(inp, i)) == ScanRules(inp, 0)
      decreases |inp.policy.rules| - i
    {
      assert inp.policy.rules[i..][0] == inp.policy.rules[i];
      assert inp.policy.rules[i..][1..] == inp.policy.rules[i + 1..];
      var rule := inp.policy.rules[i];
      if rule.actionMatches {
        if rule.patternInvalid {
          summary := DenyFound;
        } else if rule.patternMatches {
          if rule.outcome == DenyRule {
            summary := DenyFound;
          } else if rule.outcome == AskRule {
            if summary != DenyFound {
              summary := AskFound;
            }
          } else {
            if summary == NoRule {
              summary := AllowFound;
            }
          }
        }
      }
      i := i + 1;
    }
    assert inp.policy.rules[i..] == [];
    assert summary == ScanRules(inp, 0);
    var base: BaseOutcome := BaseDeny;
    if summary == AskFound {
      base := BaseAsk;
    } else if summary == AllowFound {
      base := BaseAllow;
    } else if summary == NoRule {
      if inp.policy.defaultOutcome == AskRule {
        base := BaseAsk;
      }
    }
    assert base == BaseOf(inp);
    if base == BaseDeny {
      return Denied;
    }
    if inp.gate == UnknownGate {
      r := Denied;
    } else if inp.profile == UnknownProfile {
      r := Denied;
    } else if inp.gate == IntegrationGate {
      if inp.approver.kind == Person && inp.approver.subject != "" &&
        inp.requester != "" && inp.approver.subject != inp.requester {
        r := Approved;
      } else {
        r := ApprovalRequired;
      }
    } else if inp.gate == PlanGate &&
      (inp.privileged || !inp.planAutoApproveOptIn || !inp.criticReviewPassed) {
      if inp.approver.kind == Person && inp.approver.subject != "" {
        r := Approved;
      } else {
        r := ApprovalRequired;
      }
    } else if base == BaseAsk {
      if inp.approver.kind == Person && inp.approver.subject != "" {
        r := Approved;
      } else {
        r := ApprovalRequired;
      }
    } else if inp.privileged && inp.profile != Solo {
      if inp.approver.kind == Person && inp.approver.subject != "" {
        r := Approved;
      } else {
        r := ApprovalRequired;
      }
    } else {
      r := Approved;
    }
  }
}
