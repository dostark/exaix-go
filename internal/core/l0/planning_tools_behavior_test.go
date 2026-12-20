package l0

import (
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	behaviorRepeats = 3
	largeSetRepeats = 128
)

func testPortal(
	alias string,
	agents []string,
	operations []leaf.PortalOperation,
) schemas.PortalPermissions {
	return schemas.PortalPermissions{
		Alias:         alias,
		AgentsAllowed: agents,
		Operations:    operations,
	}
}

func testMatchingPortal() schemas.PortalPermissions {
	return testPortal("docs", []string{"implementer"}, []leaf.PortalOperation{leaf.PortalOperationRead})
}

func offerToolNames(offer PlanningToolOffer) []string {
	names := make([]string, 0, len(offer.Offered))
	for _, tool := range offer.Offered {
		names = append(names, tool.Name)
	}
	return names
}

func requireOffer(
	t *testing.T,
	offer PlanningToolOffer,
	wantOffered, wantUnported []string,
) {
	t.Helper()
	gotOffered := offerToolNames(offer)
	if !slices.Equal(gotOffered, wantOffered) {
		t.Fatalf("Offered = %v, want %v", gotOffered, wantOffered)
	}
	if !slices.Equal(offer.Unported, wantUnported) {
		t.Fatalf("Unported = %v, want %v", offer.Unported, wantUnported)
	}
	offered := make(map[string]struct{}, len(gotOffered))
	for _, name := range gotOffered {
		offered[name] = struct{}{}
	}
	for _, name := range offer.Unported {
		if _, ok := offered[name]; ok {
			t.Fatalf("tool %q is both offered and unported", name)
		}
	}
}

func requireZeroOffer(t *testing.T, offer PlanningToolOffer) {
	t.Helper()
	if offer.Offered != nil || offer.Unported != nil {
		t.Fatalf("offer = %+v, want nil Offered and nil Unported", offer)
	}
}

func TestToolOfferRefusesInvalidUTF8(t *testing.T) {
	t.Run("effective skill tools rejects invalid union", testToolOfferRejectsInvalidUnion)
	t.Run("effective skill tools rejects invalid permitted", testToolOfferRejectsInvalidPermitted)
	t.Run("effective skill tools skips undeclared permitted", testToolOfferSkipsUndeclaredPermitted)
	t.Run("planning offer rejects invalid skill tools", testToolOfferRejectsInvalidSkillTools)
	t.Run("planning offer rejects invalid ported tools", testToolOfferRejectsInvalidPortedTools)
	t.Run("planning offer ignores invalid non-catalog access", testToolOfferIgnoresInvalidAccess)
	t.Run("portal operation baseline allows matching portal", testPortalOperationBaselineAllows)
	t.Run("portal operation rejects invalid alias", testPortalOperationRejectsInvalidAlias)
	t.Run("portal operation rejects invalid role", testPortalOperationRejectsInvalidRole)
	t.Run("portal operation rejects invalid portal alias", testPortalOperationRejectsInvalidPortalAlias)
	t.Run("portal operation rejects invalid agents", testPortalOperationRejectsInvalidAgents)
	t.Run("portal operation rejects invalid operations", testPortalOperationRejectsInvalidOperations)
	t.Run("portal operation ignores invalid non-matching portal", testPortalOperationIgnoresInvalidNonMatching)
}

func testToolOfferRejectsInvalidUnion(t *testing.T) {
	t.Helper()
	got := ResolveEffectiveSkillTools([][]string{{invalidUTF8Text()}}, nil, false)
	if got != nil {
		t.Fatalf("result = %v, want nil", got)
	}
}

func testToolOfferRejectsInvalidPermitted(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	got := ResolveEffectiveSkillTools([][]string{{readFile}}, []string{invalidUTF8Text()}, true)
	if got != nil {
		t.Fatalf("result = %v, want nil", got)
	}
}

func testToolOfferSkipsUndeclaredPermitted(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	got := ResolveEffectiveSkillTools([][]string{{readFile}}, []string{invalidUTF8Text()}, false)
	if !slices.Equal(got, []string{readFile}) {
		t.Fatalf("result = %v, want [%s]", got, readFile)
	}
}

func testToolOfferRejectsInvalidSkillTools(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	got := ResolvePlanningToolOffer(
		[]string{readFile},
		[][]string{{readFile, invalidUTF8Text()}},
		[]string{readFile},
	)
	requireZeroOffer(t, got)
}

func testToolOfferRejectsInvalidPortedTools(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	got := ResolvePlanningToolOffer([]string{readFile}, nil, []string{invalidUTF8Text()})
	requireZeroOffer(t, got)
}

func testToolOfferIgnoresInvalidAccess(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	got := ResolvePlanningToolOffer(
		[]string{invalidUTF8Text(), readFile, listDirectory},
		nil,
		[]string{readFile, listDirectory},
	)
	requireOffer(t, got, []string{readFile, listDirectory}, nil)
	if got.Unported != nil {
		t.Fatalf("Unported = %#v, want nil", got.Unported)
	}
}

func testPortalOperationBaselineAllows(t *testing.T) {
	t.Helper()
	portals := []schemas.PortalPermissions{testMatchingPortal()}
	if !CheckPortalOperationAllowed(portals, "docs", "implementer", leaf.PortalOperationRead) {
		t.Fatal("baseline matching portal denied")
	}
}

func testPortalOperationRejectsInvalidAlias(t *testing.T) {
	t.Helper()
	portals := []schemas.PortalPermissions{testMatchingPortal()}
	if CheckPortalOperationAllowed(portals, invalidUTF8Text(), "implementer", leaf.PortalOperationRead) {
		t.Fatal("invalid alias allowed")
	}
}

func testPortalOperationRejectsInvalidRole(t *testing.T) {
	t.Helper()
	portals := []schemas.PortalPermissions{testPortal("docs", []string{"*"}, nil)}
	if CheckPortalOperationAllowed(portals, "docs", invalidUTF8Text(), leaf.PortalOperationRead) {
		t.Fatal("invalid role allowed")
	}
}

func testPortalOperationRejectsInvalidPortalAlias(t *testing.T) {
	t.Helper()
	invalid := invalidUTF8Text()
	portals := []schemas.PortalPermissions{testPortal(invalid, nil, nil)}
	if CheckPortalOperationAllowed(portals, invalid, "implementer", leaf.PortalOperationRead) {
		t.Fatal("invalid matching portal alias allowed")
	}
}

func testPortalOperationRejectsInvalidAgents(t *testing.T) {
	t.Helper()
	portals := []schemas.PortalPermissions{
		testPortal("docs", []string{"*", invalidUTF8Text()}, nil),
	}
	if CheckPortalOperationAllowed(portals, "docs", "implementer", leaf.PortalOperationRead) {
		t.Fatal("invalid agents allowed")
	}
}

func testPortalOperationRejectsInvalidOperations(t *testing.T) {
	t.Helper()
	portals := []schemas.PortalPermissions{
		testPortal("docs", nil, []leaf.PortalOperation{leaf.PortalOperation(invalidUTF8Text())}),
	}
	if CheckPortalOperationAllowed(portals, "docs", "implementer", leaf.PortalOperationRead) {
		t.Fatal("invalid operations allowed")
	}
}

func testPortalOperationIgnoresInvalidNonMatching(t *testing.T) {
	t.Helper()
	invalid := invalidUTF8Text()
	portals := []schemas.PortalPermissions{
		testPortal(invalid, []string{invalid}, []leaf.PortalOperation{leaf.PortalOperation(invalid)}),
		testMatchingPortal(),
	}
	if !CheckPortalOperationAllowed(portals, "docs", "implementer", leaf.PortalOperationRead) {
		t.Fatal("matching portal denied after invalid non-matching portal")
	}
}

func TestToolOfferNeverWidensBeyondGrantAndSkillIntersection(t *testing.T) {
	t.Run("effective skill tools dedupes and narrows only when declared",
		testEffectiveSkillToolsDeclaredNarrowing)
	t.Run("effective skill tools handles nil and empty matched lists",
		testEffectiveSkillToolsEmptyMatchedLists)
	t.Run("planning offer narrows by access skill and ported sets",
		testPlanningOfferNarrowingCases)
	t.Run("catalog order output follows PlanningToolCatalog",
		testPlanningOfferCatalogOrder)
	t.Run("large duplicate sets do not widen", testToolOfferLargeDuplicateSets)
}

func testEffectiveSkillToolsDeclaredNarrowing(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	gitInfo := string(leaf.ToolGitInfo)
	matched := [][]string{
		{listDirectory, readFile, listDirectory},
		{readFile, gitInfo},
	}
	wantUndeclared := []string{listDirectory, readFile, gitInfo}
	got := ResolveEffectiveSkillTools(matched, []string{gitInfo}, false)
	if !slices.Equal(got, wantUndeclared) {
		t.Fatalf("undeclared permitted result = %v, want %v", got, wantUndeclared)
	}
	got = ResolveEffectiveSkillTools(matched, []string{readFile, readFile, "not_in_union"}, true)
	if !slices.Equal(got, []string{readFile}) {
		t.Fatalf("declared permitted result = %v, want [%s]", got, readFile)
	}
	got = ResolveEffectiveSkillTools(matched, []string{}, false)
	if !slices.Equal(got, wantUndeclared) {
		t.Fatalf("empty undeclared permitted result = %v, want %v", got, wantUndeclared)
	}
	got = ResolveEffectiveSkillTools(matched, []string{}, true)
	if got == nil || len(got) != 0 {
		t.Fatalf("empty declared permitted result = %#v, want non-nil empty slice", got)
	}
}

func testEffectiveSkillToolsEmptyMatchedLists(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	cases := []struct {
		name string
		got  []string
	}{
		{"nil lists", ResolveEffectiveSkillTools(nil, nil, false)},
		{"empty lists", ResolveEffectiveSkillTools([][]string{nil, {}}, nil, false)},
		{"declared empty", ResolveEffectiveSkillTools([][]string{nil, {}}, []string{readFile}, true)},
		{"empty list", ResolveEffectiveSkillTools([][]string{{}}, []string{}, false)},
	}
	for _, tc := range cases {
		if tc.got == nil || len(tc.got) != 0 {
			t.Fatalf("%s: result = %#v, want non-nil empty slice", tc.name, tc.got)
		}
	}
}

func testPlanningOfferNarrowingCases(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	searchFiles := string(leaf.ToolSearchFiles)
	gitInfo := string(leaf.ToolGitInfo)
	searchMemory := string(leaf.ToolSearchMemory)
	cases := []struct {
		name         string
		access       []string
		skillTools   [][]string
		ported       []string
		wantOffered  []string
		wantUnported []string
	}{
		{
			name:         "duplicate and non-catalog names do not widen",
			access:       []string{readFile, readFile, "write_file", searchFiles, listDirectory},
			skillTools:   [][]string{{readFile, readFile, "run_command"}},
			ported:       []string{readFile, "write_file", readFile},
			wantOffered:  []string{readFile},
			wantUnported: nil,
		},
		{
			name:         "skill narrowing preserves catalog order",
			access:       []string{gitInfo, searchFiles, readFile, listDirectory},
			skillTools:   [][]string{{readFile, gitInfo}, {searchFiles, readFile}},
			ported:       []string{gitInfo, readFile, searchFiles, readFile},
			wantOffered:  []string{readFile, searchFiles, gitInfo},
			wantUnported: nil,
		},
		{
			name:         "granted ported split stays disjoint",
			access:       []string{searchMemory, listDirectory, readFile, gitInfo},
			skillTools:   nil,
			ported:       []string{readFile, gitInfo},
			wantOffered:  []string{readFile, gitInfo},
			wantUnported: []string{listDirectory, searchMemory},
		},
		{
			name:         "skill narrowing also narrows unported",
			access:       []string{readFile, listDirectory, gitInfo},
			skillTools:   [][]string{{readFile, gitInfo}},
			ported:       []string{gitInfo},
			wantOffered:  []string{gitInfo},
			wantUnported: []string{readFile},
		},
		{
			name:         "nil matched skill lists do not narrow",
			access:       []string{gitInfo, readFile},
			skillTools:   nil,
			ported:       []string{readFile, gitInfo},
			wantOffered:  []string{readFile, gitInfo},
			wantUnported: nil,
		},
		{
			name:         "empty matched skill lists do not narrow",
			access:       []string{gitInfo, readFile},
			skillTools:   [][]string{nil, {}},
			ported:       []string{readFile, gitInfo},
			wantOffered:  []string{readFile, gitInfo},
			wantUnported: nil,
		},
		{
			name:         "empty access leaves both slices nil",
			access:       []string{},
			skillTools:   nil,
			ported:       nil,
			wantOffered:  nil,
			wantUnported: nil,
		},
		{
			name:         "non-catalog access only leaves both slices nil",
			access:       []string{"write_file", "run_command"},
			skillTools:   nil,
			ported:       nil,
			wantOffered:  nil,
			wantUnported: nil,
		},
		{
			name:         "skill excluding all access leaves both slices nil",
			access:       []string{gitInfo},
			skillTools:   [][]string{{readFile}},
			ported:       []string{gitInfo},
			wantOffered:  nil,
			wantUnported: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			offer := ResolvePlanningToolOffer(tc.access, tc.skillTools, tc.ported)
			requireOffer(t, offer, tc.wantOffered, tc.wantUnported)
			if len(tc.wantOffered) == 0 && len(tc.wantUnported) == 0 {
				requireZeroOffer(t, offer)
			}
		})
	}
}

func testPlanningOfferCatalogOrder(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	grepSearch := string(leaf.ToolGrepSearch)
	searchMemory := string(leaf.ToolSearchMemory)
	catalogNames := make([]string, 0, len(PlanningToolCatalog()))
	for _, tool := range PlanningToolCatalog() {
		catalogNames = append(catalogNames, tool.Name)
	}
	access := slices.Clone(catalogNames)
	slices.Reverse(access)
	ported := []string{readFile, grepSearch, searchMemory}
	offer := ResolvePlanningToolOffer(access, nil, ported)
	var wantOffered, wantUnported []string
	for _, name := range catalogNames {
		if slices.Contains(ported, name) {
			wantOffered = append(wantOffered, name)
			continue
		}
		wantUnported = append(wantUnported, name)
	}
	requireOffer(t, offer, wantOffered, wantUnported)
}

func testToolOfferLargeDuplicateSets(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	access := make([]string, 0, largeSetRepeats*4)
	skills := make([]string, 0, largeSetRepeats*3)
	ported := make([]string, 0, largeSetRepeats)
	for range largeSetRepeats {
		access = append(access, readFile, listDirectory, readFile, "write_file")
		skills = append(skills, readFile, listDirectory, "run_command")
		ported = append(ported, readFile)
	}
	offer := ResolvePlanningToolOffer(access, [][]string{skills}, ported)
	requireOffer(t, offer, []string{readFile}, []string{listDirectory})
	union := ResolveEffectiveSkillTools([][]string{skills}, nil, false)
	wantUnion := []string{readFile, listDirectory, "run_command"}
	if !slices.Equal(union, wantUnion) {
		t.Fatalf("union = %v, want %v", union, wantUnion)
	}
}

func TestPortalOperationUsesLastMatchingAliasAndDefaults(t *testing.T) {
	read := leaf.PortalOperationRead
	write := leaf.PortalOperationWrite
	git := leaf.PortalOperationGit
	duplicate := []schemas.PortalPermissions{
		testPortal("docs", nil, []leaf.PortalOperation{read, write}),
		testPortal("docs", []string{"reviewer"}, []leaf.PortalOperation{read}),
	}
	cases := []struct {
		name      string
		portals   []schemas.PortalPermissions
		alias     string
		role      string
		op        leaf.PortalOperation
		wantAllow bool
	}{
		{
			name:      "absent alias refused",
			portals:   []schemas.PortalPermissions{testPortal("docs", nil, nil)},
			alias:     "other",
			role:      "implementer",
			op:        read,
			wantAllow: false,
		},
		{
			name:      "empty portal list refused",
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: false,
		},
		{
			name:      "duplicate alias last match allows read",
			portals:   duplicate,
			alias:     "docs",
			role:      "reviewer",
			op:        read,
			wantAllow: true,
		},
		{
			name:      "duplicate alias last match refuses write",
			portals:   duplicate,
			alias:     "docs",
			role:      "reviewer",
			op:        write,
			wantAllow: false,
		},
		{
			name:      "duplicate alias last match restricts role",
			portals:   duplicate,
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: false,
		},
		{
			name: "later portal allows after earlier refusal",
			portals: []schemas.PortalPermissions{
				testPortal("docs", []string{"reviewer"}, []leaf.PortalOperation{write}),
				testPortal("docs", []string{"implementer"}, []leaf.PortalOperation{read}),
			},
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: true,
		},
		{
			name:      "wildcard explicit agent allows any role",
			portals:   []schemas.PortalPermissions{testPortal("docs", []string{"*"}, nil)},
			alias:     "docs",
			role:      "anyone",
			op:        read,
			wantAllow: true,
		},
		{
			name:      "explicit agent allows listed role",
			portals:   []schemas.PortalPermissions{testPortal("docs", []string{"reviewer"}, nil)},
			alias:     "docs",
			role:      "reviewer",
			op:        write,
			wantAllow: true,
		},
		{
			name:      "explicit agent refuses other role",
			portals:   []schemas.PortalPermissions{testPortal("docs", []string{"reviewer"}, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        write,
			wantAllow: false,
		},
		{
			name:      "nil agents restrictions are wildcard",
			portals:   []schemas.PortalPermissions{testPortal("docs", nil, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: true,
		},
		{
			name:      "empty agents restrictions deny",
			portals:   []schemas.PortalPermissions{testPortal("docs", []string{}, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: false,
		},
		{
			name:      "nil operations default to read",
			portals:   []schemas.PortalPermissions{testPortal("docs", nil, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        read,
			wantAllow: true,
		},
		{
			name:      "nil operations default to write",
			portals:   []schemas.PortalPermissions{testPortal("docs", nil, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        write,
			wantAllow: true,
		},
		{
			name:      "nil operations default to git",
			portals:   []schemas.PortalPermissions{testPortal("docs", nil, nil)},
			alias:     "docs",
			role:      "implementer",
			op:        git,
			wantAllow: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckPortalOperationAllowed(tc.portals, tc.alias, tc.role, tc.op)
			if got != tc.wantAllow {
				t.Fatalf("CheckPortalOperationAllowed(%q, %q, %q) = %v, want %v",
					tc.alias, tc.role, tc.op, got, tc.wantAllow)
			}
		})
	}
}

func TestPortalOperationRefusesUnknownOperations(t *testing.T) {
	read := leaf.PortalOperationRead
	write := leaf.PortalOperationWrite
	unknown := leaf.PortalOperation("delete")
	mixed := []leaf.PortalOperation{read, unknown}
	cases := []struct {
		name      string
		portals   []schemas.PortalPermissions
		alias     string
		role      string
		op        leaf.PortalOperation
		wantAllow bool
	}{
		{
			name: "unknown requested op with unknown explicit list",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, []leaf.PortalOperation{unknown}),
			},
			alias: "docs", role: "reviewer", op: unknown, wantAllow: false,
		},
		{
			name: "unknown requested op with mixed explicit list",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, mixed),
			},
			alias: "docs", role: "reviewer", op: unknown, wantAllow: false,
		},
		{
			name: "known requested op with mixed explicit list refused",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, mixed),
			},
			alias: "docs", role: "reviewer", op: read, wantAllow: false,
		},
		{
			name: "earlier matching portal with unknown entry refused",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, mixed),
				testPortal("docs", nil, []leaf.PortalOperation{read}),
			},
			alias: "docs", role: "reviewer", op: read, wantAllow: false,
		},
		{
			name: "default operations refuse unknown requested op",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, nil),
			},
			alias: "docs", role: "reviewer", op: unknown, wantAllow: false,
		},
		{
			name: "explicit valid list refuses other requested op",
			portals: []schemas.PortalPermissions{
				testPortal("docs", nil, []leaf.PortalOperation{read}),
			},
			alias: "docs", role: "reviewer", op: write, wantAllow: false,
		},
		{
			name: "non-matching portal with unknown entry ignored",
			portals: []schemas.PortalPermissions{
				testPortal("other", nil, []leaf.PortalOperation{unknown}),
				testPortal("docs", nil, []leaf.PortalOperation{read}),
			},
			alias: "docs", role: "reviewer", op: read, wantAllow: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckPortalOperationAllowed(tc.portals, tc.alias, tc.role, tc.op)
			if got != tc.wantAllow {
				t.Fatalf("CheckPortalOperationAllowed(%q, %q, %q) = %v, want %v",
					tc.alias, tc.role, tc.op, got, tc.wantAllow)
			}
		})
	}
}

func TestToolOfferDistinguishesNilFromEmptyRestrictions(t *testing.T) {
	t.Run("portal nil and empty restrictions differ", testPortalNilAndEmptyRestrictions)
	t.Run("empty planning offers keep nil slices", testPlanningOfferEmptyNilSlices)
	t.Run("single-sided planning offers keep nil slice", testPlanningOfferSingleSidedNilSlice)
	t.Run("effective skill tools empty result stays non-nil", testEffectiveSkillToolsNonNilEmptyShape)
}

func testPortalNilAndEmptyRestrictions(t *testing.T) {
	t.Helper()
	read := leaf.PortalOperationRead
	cases := []struct {
		name       string
		agents     []string
		operations []leaf.PortalOperation
		wantAllow  bool
	}{
		{"nil agents and operations allow", nil, nil, true},
		{"nil agents empty operations deny", nil, []leaf.PortalOperation{}, false},
		{"empty agents nil operations deny", []string{}, nil, false},
		{"empty agents and operations deny", []string{}, []leaf.PortalOperation{}, false},
		{"explicit wildcard agents nil operations allow", []string{"*"}, nil, true},
		{"explicit role nil operations allow", []string{"reviewer"}, nil, true},
	}
	for _, tc := range cases {
		portals := []schemas.PortalPermissions{testPortal("docs", tc.agents, tc.operations)}
		got := CheckPortalOperationAllowed(portals, "docs", "reviewer", read)
		if got != tc.wantAllow {
			t.Fatalf("%s: allowed = %v, want %v", tc.name, got, tc.wantAllow)
		}
	}
}

func testPlanningOfferEmptyNilSlices(t *testing.T) {
	t.Helper()
	requireZeroOffer(t, ResolvePlanningToolOffer([]string{}, nil, nil))
	requireZeroOffer(t, ResolvePlanningToolOffer(nil, nil, nil))
}

func testPlanningOfferSingleSidedNilSlice(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	gitInfo := string(leaf.ToolGitInfo)
	offered := ResolvePlanningToolOffer([]string{readFile}, nil, []string{readFile})
	if offered.Offered == nil {
		t.Fatal("Offered = nil, want non-nil")
	}
	requireOffer(t, offered, []string{readFile}, nil)
	if offered.Unported != nil {
		t.Fatalf("Unported = %#v, want nil", offered.Unported)
	}
	unported := ResolvePlanningToolOffer([]string{gitInfo}, nil, nil)
	if unported.Offered != nil {
		t.Fatalf("Offered = %#v, want nil", unported.Offered)
	}
	if !slices.Equal(unported.Unported, []string{gitInfo}) {
		t.Fatalf("Unported = %v, want [%s]", unported.Unported, gitInfo)
	}
}

func testEffectiveSkillToolsNonNilEmptyShape(t *testing.T) {
	t.Helper()
	got := ResolveEffectiveSkillTools(nil, nil, false)
	if got == nil || len(got) != 0 {
		t.Fatalf("result = %#v, want non-nil empty slice", got)
	}
}

func TestToolOfferRepeatedCallsAreDeterministic(t *testing.T) {
	t.Run("planning offer repeats equal ordered slices", testToolOfferRepeatsPlanningOffer)
	t.Run("effective skill tools repeats equal slices", testEffectiveSkillToolsRepeats)
	t.Run("portal operation repeats equal bool results", testPortalOperationRepeats)
}

func testToolOfferRepeatsPlanningOffer(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	gitInfo := string(leaf.ToolGitInfo)
	access := []string{gitInfo, string(leaf.ToolSearchMemory), readFile, listDirectory}
	skills := [][]string{{readFile, gitInfo}, {string(leaf.ToolSearchFiles)}}
	ported := []string{readFile, listDirectory}
	first := ResolvePlanningToolOffer(access, skills, ported)
	requireOffer(t, first, []string{readFile}, []string{gitInfo})
	wantOffered := offerToolNames(first)
	wantUnported := slices.Clone(first.Unported)
	for i := range behaviorRepeats {
		got := ResolvePlanningToolOffer(access, skills, ported)
		if !slices.Equal(offerToolNames(got), wantOffered) {
			t.Fatalf("run %d: Offered = %v, want %v", i, offerToolNames(got), wantOffered)
		}
		if !slices.Equal(got.Unported, wantUnported) {
			t.Fatalf("run %d: Unported = %v, want %v", i, got.Unported, wantUnported)
		}
	}
}

func testEffectiveSkillToolsRepeats(t *testing.T) {
	t.Helper()
	readFile := string(leaf.ToolReadFile)
	listDirectory := string(leaf.ToolListDirectory)
	gitInfo := string(leaf.ToolGitInfo)
	matched := [][]string{{listDirectory, readFile}, {readFile, gitInfo}}
	permitted := []string{readFile, gitInfo}
	first := ResolveEffectiveSkillTools(matched, permitted, true)
	if !slices.Equal(first, []string{readFile, gitInfo}) {
		t.Fatalf("first result = %v, want [%s %s]", first, readFile, gitInfo)
	}
	for i := range behaviorRepeats {
		got := ResolveEffectiveSkillTools(matched, permitted, true)
		if !slices.Equal(got, first) {
			t.Fatalf("run %d: result = %v, want %v", i, got, first)
		}
	}
	first = ResolveEffectiveSkillTools(matched, []string{readFile}, false)
	if !slices.Equal(first, []string{listDirectory, readFile, gitInfo}) {
		t.Fatalf("undeclared result = %v", first)
	}
	for i := range behaviorRepeats {
		got := ResolveEffectiveSkillTools(matched, []string{readFile}, false)
		if !slices.Equal(got, first) {
			t.Fatalf("undeclared run %d: result = %v, want %v", i, got, first)
		}
	}
}

func testPortalOperationRepeats(t *testing.T) {
	t.Helper()
	read := leaf.PortalOperationRead
	portals := []schemas.PortalPermissions{
		testPortal("docs", []string{"reviewer"}, []leaf.PortalOperation{read}),
	}
	for i := range behaviorRepeats {
		if !CheckPortalOperationAllowed(portals, "docs", "reviewer", read) {
			t.Fatalf("allow run %d: result = false, want true", i)
		}
		if CheckPortalOperationAllowed(portals, "docs", "implementer", read) {
			t.Fatalf("deny run %d: result = true, want false", i)
		}
	}
}
