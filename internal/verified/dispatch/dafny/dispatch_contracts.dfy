include "dispatch.dfy"

abstract module DispatchContracts {
  import opened DispatchModel

  predicate EvaluatePre(req: Request) {
    true
  }

  method Evaluate(req: Request) returns (r: DispatchStatus)
    requires EvaluatePre(req)
    ensures r == DispatchModel.EvaluateDispatch(req)

  lemma EvaluateWitness()
    ensures EvaluatePre(AllowedRequest())
  {
  }
}
