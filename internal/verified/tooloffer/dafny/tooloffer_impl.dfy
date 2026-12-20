include "tooloffer_contracts.dfy"

module ToolOfferImpl refines ToolOfferContracts {
  method ResolveOffer(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  ) returns (r: Offer)
  {
    var offered: set<string> := set t : string |
      t in catalog && t in access &&
        (|skillTools| == 0 || t in skillTools) && t in ported;
    var unported: set<string> := set t : string |
      t in catalog && t in access &&
        (|skillTools| == 0 || t in skillTools) && t !in ported;
    assert offered == ToolOfferModel.EvaluateOffer(catalog, access, skillTools, ported).offered;
    assert unported == ToolOfferModel.EvaluateOffer(catalog, access, skillTools, ported).unported;
    r := Offer(offered, unported);
  }

  method CheckPortalOperation(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string
  ) returns (r: bool)
  {
    var last: OptPortal := NoPortal;
    var i := 0;
    while i < |portals|
      invariant 0 <= i <= |portals|
      invariant FindLastFrom(portals[i..], alias, last) == FindLast(portals, alias)
      decreases |portals| - i
    {
      assert portals[i..][0] == portals[i];
      assert portals[i..][1..] == portals[i + 1..];
      var portal := portals[i];
      if portal.alias == alias {
        last := SomePortal(portal);
      }
      assert FindLastFrom(portals[i..], alias, last) == FindLast(portals, alias) ||
        FindLastFrom(portals[i..], alias, last) == FindLast(portals, alias);
      i := i + 1;
    }
    assert portals[i..] == [];
    assert last == FindLast(portals, alias);
    match last
    case NoPortal =>
      r := false;
    case SomePortal(portal) =>
      var roleAllowed := match portal.agentsAllowed
        case NoSet => true
        case SomeSet(values) => "*" in values || role in values;
      var operationPermitted := match portal.operations
        case NoSet => op == "read" || op == "write" || op == "git"
        case SomeSet(values) => op in values;
      assert roleAllowed == RoleAllowed(portal, role);
      assert operationPermitted == OperationPermitted(portal, op);
      r := roleAllowed && operationPermitted;
  }
}
