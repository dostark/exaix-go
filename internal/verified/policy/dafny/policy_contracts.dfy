include "policy.dfy"

abstract module PolicyContracts {
  import opened PolicyModel

  predicate DecidePre(inp: Input) {
    true
  }

  method Decide(inp: Input) returns (r: EvalOutcome)
    requires DecidePre(inp)
    ensures r == PolicyModel.Evaluate(inp)

  lemma DecideWitness()
    ensures DecidePre(AllowInput())
  {
  }
}
