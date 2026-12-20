include "confinement.dfy"

abstract module ConfinementContracts {
  import opened ConfinementModel

  predicate ConfinePathPre(input: Input, expectedAlias: string) {
    true
  }

  method ConfinePath(input: Input, expectedAlias: string) returns (r: ConfineResult)
    requires ConfinePathPre(input, expectedAlias)
    ensures r == Confine(input, expectedAlias)

  lemma ConfinePathWitness()
    ensures ConfinePathPre(Input(false, NoAlias, [Name("src")]), "docs")
  {
  }
}
