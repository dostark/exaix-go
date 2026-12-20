include "tooloffer.dfy"

abstract module ToolOfferContracts {
  import opened ToolOfferModel

  predicate ResolveOfferPre(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  ) {
    true
  }

  method ResolveOffer(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  ) returns (r: Offer)
    requires ResolveOfferPre(catalog, access, skillTools, ported)
    ensures r == EvaluateOffer(catalog, access, skillTools, ported)

  lemma ResolveOfferWitness()
    ensures ResolveOfferPre({"a", "b"}, {"b", "c"}, {"b"}, {"b"})
  {
  }

  predicate CheckPortalOperationPre(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string
  ) {
    true
  }

  method CheckPortalOperation(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string
  ) returns (r: bool)
    requires CheckPortalOperationPre(portals, alias, role, op)
    ensures r == OperationAllowed(portals, alias, role, op)

  lemma CheckPortalOperationWitness()
    ensures CheckPortalOperationPre([DefaultPortal()], "docs", "anyone", "read")
  {
  }
}
