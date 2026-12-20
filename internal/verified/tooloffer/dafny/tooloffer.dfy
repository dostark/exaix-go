module ToolOfferModel {
  datatype Offer = Offer(offered: set<string>, unported: set<string>)

  datatype OptStringSet = NoSet | SomeSet(values: set<string>)

  datatype Portal = Portal(alias: string, agentsAllowed: OptStringSet, operations: OptStringSet)

  datatype OptPortal = NoPortal | SomePortal(portal: Portal)

  ghost function EvaluateOffer(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  ): Offer {
    Offer(
      set t | t in catalog && t in access &&
        (|skillTools| == 0 || t in skillTools) && t in ported,
      set t | t in catalog && t in access &&
        (|skillTools| == 0 || t in skillTools) && t !in ported
    )
  }

  ghost function FindLastFrom(portals: seq<Portal>, alias: string, acc: OptPortal): OptPortal
    decreases |portals|
  {
    if |portals| == 0 then
      acc
    else if portals[0].alias == alias then
      FindLastFrom(portals[1..], alias, SomePortal(portals[0]))
    else
      FindLastFrom(portals[1..], alias, acc)
  }

  ghost function FindLast(portals: seq<Portal>, alias: string): OptPortal {
    FindLastFrom(portals, alias, NoPortal)
  }

  ghost function RoleAllowed(portal: Portal, role: string): bool {
    match portal.agentsAllowed
    case NoSet => true
    case SomeSet(values) => "*" in values || role in values
  }

  ghost function OperationPermitted(portal: Portal, op: string): bool {
    match portal.operations
    case NoSet => op == "read" || op == "write" || op == "git"
    case SomeSet(values) => op in values
  }

  ghost predicate PortalAllows(portal: Portal, role: string, op: string) {
    RoleAllowed(portal, role) && OperationPermitted(portal, op)
  }

  ghost function OperationAllowed(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string
  ): bool {
    match FindLast(portals, alias)
    case NoPortal => false
    case SomePortal(portal) => PortalAllows(portal, role, op)
  }

  lemma OfferedWithinCatalogAccessAndPorted(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  )
    ensures forall t :: t in EvaluateOffer(catalog, access, skillTools, ported).offered ==>
      t in catalog && t in access && t in ported
  {
  }

  lemma UnportedWithinCatalogAccessAndNotPorted(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  )
    ensures forall t :: t in EvaluateOffer(catalog, access, skillTools, ported).unported ==>
      t in catalog && t in access && t !in ported
  {
  }

  lemma OfferedAndUnportedDisjoint(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  )
    ensures EvaluateOffer(catalog, access, skillTools, ported).offered *
      EvaluateOffer(catalog, access, skillTools, ported).unported == {}
  {
  }

  lemma SkillToolsOnlyNarrow(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  )
    requires |skillTools| > 0
    ensures forall t :: t in EvaluateOffer(catalog, access, skillTools, ported).offered ==>
      t in skillTools
    ensures forall t :: t in EvaluateOffer(catalog, access, skillTools, ported).unported ==>
      t in skillTools
  {
  }

  lemma OfferPartitionsGrantedCatalog(
    catalog: set<string>,
    access: set<string>,
    skillTools: set<string>,
    ported: set<string>
  )
    ensures forall t ::
      (t in EvaluateOffer(catalog, access, skillTools, ported).offered ||
          t in EvaluateOffer(catalog, access, skillTools, ported).unported) <==>
        (t in catalog && t in access && (|skillTools| == 0 || t in skillTools))
    ensures forall t ::
      t in EvaluateOffer(catalog, access, skillTools, ported).offered <==>
        (t in catalog && t in access && (|skillTools| == 0 || t in skillTools) && t in ported)
    ensures forall t ::
      t in EvaluateOffer(catalog, access, skillTools, ported).unported <==>
        (t in catalog && t in access && (|skillTools| == 0 || t in skillTools) && t !in ported)
  {
  }

  lemma UnknownPortalRefused(portals: seq<Portal>, alias: string, role: string, op: string)
    requires FindLast(portals, alias) == NoPortal
    ensures !OperationAllowed(portals, alias, role, op)
  {
  }

  lemma ForeignRoleRefused(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string,
    portal: Portal,
    agents: set<string>
  )
    requires FindLast(portals, alias) == SomePortal(portal)
    requires portal.agentsAllowed == SomeSet(agents)
    requires "*" !in agents && role !in agents
    ensures !OperationAllowed(portals, alias, role, op)
  {
    assert !RoleAllowed(portal, role);
  }

  lemma MissingOperationRefused(
    portals: seq<Portal>,
    alias: string,
    role: string,
    op: string,
    portal: Portal,
    operations: set<string>
  )
    requires FindLast(portals, alias) == SomePortal(portal)
    requires portal.operations == SomeSet(operations) && op !in operations
    ensures !OperationAllowed(portals, alias, role, op)
  {
    assert !OperationPermitted(portal, op);
  }

  lemma DefaultPortalAllowsAnyRoleAndOperation(portal: Portal, role: string, op: string)
    requires portal.agentsAllowed == NoSet
    requires portal.operations == NoSet
    requires op == "read" || op == "write" || op == "git"
    ensures RoleAllowed(portal, role)
    ensures OperationPermitted(portal, op)
    ensures PortalAllows(portal, role, op)
  {
  }

  lemma DefaultOperationsRejectUnknown(portal: Portal, op: string)
    requires portal.operations == NoSet
    requires op != "read" && op != "write" && op != "git"
    ensures !OperationPermitted(portal, op)
  {
  }

  lemma EmptyRestrictionsDeny(portal: Portal, role: string, op: string)
    requires portal.agentsAllowed == SomeSet({})
    ensures !RoleAllowed(portal, role)
  {
  }

  ghost function DefaultPortal(): Portal {
    Portal("docs", NoSet, NoSet)
  }

  ghost function RestrictedPortal(): Portal {
    Portal("code", SomeSet({"reviewer"}), SomeSet({"read"}))
  }

  ghost function ShadowedPortal(): seq<Portal> {
    [DefaultPortal(), RestrictedPortal()]
  }

  ghost function ShadowedDuplicate(): seq<Portal> {
    [
      Portal("code", NoSet, NoSet),
      Portal("code", SomeSet({"reviewer"}), SomeSet({"read"}))
    ]
  }

  lemma CriterionWitness()
    ensures EvaluateOffer({"a", "b"}, {"b", "c"}, {"b"}, {"b"}).offered == {"b"}
    ensures EvaluateOffer({"a", "b"}, {"b", "c"}, {"b"}, {"b"}).unported == {}
    ensures EvaluateOffer({"a", "b"}, {"a", "b"}, {}, {"b"}).offered == {"b"}
    ensures EvaluateOffer({"a", "b"}, {"a", "b"}, {}, {"b"}).unported == {"a"}
    ensures OperationAllowed([DefaultPortal()], "docs", "anyone", "write")
    ensures !OperationAllowed([DefaultPortal()], "docs", "anyone", "delete")
    ensures !OperationAllowed([DefaultPortal()], "other", "anyone", "write")
    ensures !OperationAllowed(ShadowedDuplicate(), "code", "reviewer", "write")
    ensures OperationAllowed(ShadowedDuplicate(), "code", "reviewer", "read")
  {
  }
}
