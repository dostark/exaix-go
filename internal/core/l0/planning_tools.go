package l0

import (
	"fmt"
	"math"
	"slices"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
	"github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferImpl"
	"github.com/dostark/exaix-go/internal/verified/tooloffer/ToolOfferModel"
)

const (
	singleCallLimit = 1

	minPlanningRounds = 1
	maxPlanningRounds = 10

	minPlanningResultTokens = 256
	maxPlanningResultTokens = 50000

	minPlanningCallsPerRound = 1
	maxPlanningCallsPerRound = 20

	minToolsCallsPerTurn  = 1
	maxToolsCallsPerTurn  = 20
	minToolsConcurrent    = 1
	maxToolsConcurrent    = 8
	minToolsResponseCalls = 1
	maxToolsResponseCalls = 128
	minToolsArgBytes      = 1024
	maxToolsArgBytes      = 1048576
	minToolsReplayBytes   = 16384
	maxToolsReplayBytes   = 16777216
	minToolsResultTokens  = 128
	maxToolsResultTokens  = 16384

	schemaTypeObject  = "object"
	schemaTypeString  = "string"
	schemaTypeNumber  = "number"
	schemaTypeBoolean = "boolean"

	toolParamPath          = "path"
	toolParamPattern       = "pattern"
	toolParamCaseSensitive = "case_sensitive"
	toolParamRepoPath      = "repo_path"
	toolParamScope         = "scope"
	toolParamFrom          = "from"
	toolParamKind          = "kind"
	toolParamName          = "name"
	toolParamFile          = "file"
	toolParamLimit         = "limit"
	toolParamDepth         = "depth"
	toolParamQuery         = "query"

	symbolKindFunction  = "function"
	symbolKindClass     = "class"
	symbolKindInterface = "interface"
	symbolKindConst     = "const"
	symbolKindType      = "type"
	symbolKindEnum      = "enum"
)

// ToolsRoundPolicy holds the resolved per-round bounds for one native tool loop.
type ToolsRoundPolicy struct {
	Mode             leaf.ToolsRoundMode
	ExecutionCap     int
	Concurrency      int
	MaxResponseCalls int
	MaxArgumentBytes int
	MaxReplayBytes   int
	ResultTokenCap   int
}

// PlanningToolOffer splits granted planning catalog tools into offered and unported sets.
type PlanningToolOffer struct {
	Offered  []Tool
	Unported []string
}

func boundedFloatToInt(name string, raw float64, minVal, maxVal int) (int, error) {
	if math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 0, fmt.Errorf("%s must be a finite integer", name)
	}
	if math.Trunc(raw) != raw {
		return 0, fmt.Errorf("%s must be a whole integer", name)
	}
	if raw < float64(minVal) || raw > float64(maxVal) {
		return 0, fmt.Errorf("%s (%g) must be between %d and %d", name, raw, minVal, maxVal)
	}
	return int(raw), nil
}

func validateToolsRoundBounds(tools schemas.ToolsConfig) error {
	if _, err := leaf.ParseToolsRoundMode(string(tools.ParallelCalls)); err != nil {
		return err
	}
	checks := []struct {
		name           string
		val, minV, max int
	}{
		{"tools.max_calls_per_turn", tools.MaxCallsPerTurn, minToolsCallsPerTurn, maxToolsCallsPerTurn},
		{"tools.max_concurrent_calls", tools.MaxConcurrentCalls, minToolsConcurrent, maxToolsConcurrent},
		{"tools.max_response_calls", tools.MaxResponseCalls, minToolsResponseCalls, maxToolsResponseCalls},
		{"tools.max_call_argument_bytes", tools.MaxCallArgumentBytes, minToolsArgBytes, maxToolsArgBytes},
		{"tools.max_round_replay_bytes", tools.MaxRoundReplayBytes, minToolsReplayBytes, maxToolsReplayBytes},
		{"tools.max_result_tokens", tools.MaxResultTokens, minToolsResultTokens, maxToolsResultTokens},
	}
	for _, c := range checks {
		if c.val < c.minV || c.val > c.max {
			return fmt.Errorf("%s (%d) must be between %d and %d", c.name, c.val, c.minV, c.max)
		}
	}
	return nil
}

func parsePlanningRoundBounds(planning schemas.PlanningConfig) (tokens, capCalls int, err error) {
	if _, err = boundedFloatToInt(
		"planning.max_tool_rounds",
		planning.MaxToolRounds,
		minPlanningRounds,
		maxPlanningRounds,
	); err != nil {
		return 0, 0, err
	}
	tokens, err = boundedFloatToInt(
		"planning.max_tool_result_tokens",
		planning.MaxToolResultTokens,
		minPlanningResultTokens,
		maxPlanningResultTokens,
	)
	if err != nil {
		return 0, 0, err
	}
	capCalls, err = boundedFloatToInt(
		"planning.max_tool_calls_per_round",
		planning.MaxToolCallsPerRound,
		minPlanningCallsPerRound,
		maxPlanningCallsPerRound,
	)
	if err != nil {
		return 0, 0, err
	}
	return tokens, capCalls, nil
}

// ResolveToolsRoundPolicy resolves the round limits for one planning or execution loop turn.
func ResolveToolsRoundPolicy(
	tools schemas.ToolsConfig,
	planning schemas.PlanningConfig,
	loop leaf.ToolsRoundLoop,
) (ToolsRoundPolicy, error) {
	if _, err := leaf.ParseToolsRoundLoop(string(loop)); err != nil {
		return ToolsRoundPolicy{}, err
	}
	if err := validateToolsRoundBounds(tools); err != nil {
		return ToolsRoundPolicy{}, err
	}
	planningTokens, planningCap, err := parsePlanningRoundBounds(planning)
	if err != nil {
		return ToolsRoundPolicy{}, err
	}
	if tools.MaxResponseCalls < tools.MaxCallsPerTurn || tools.MaxResponseCalls < planningCap {
		return ToolsRoundPolicy{}, fmt.Errorf(
			"tools.max_response_calls (%d) must be at least the loop caps "+
				"(tools.max_calls_per_turn %d, planning cap %d)",
			tools.MaxResponseCalls, tools.MaxCallsPerTurn, planningCap,
		)
	}
	executionCap := tools.MaxCallsPerTurn
	resultTokenCap := tools.MaxResultTokens
	if loop == leaf.ToolsRoundLoopPlanning {
		executionCap = planningCap
		resultTokenCap = planningTokens
	}
	concurrency := tools.MaxConcurrentCalls
	if tools.ParallelCalls == leaf.ToolsRoundModeOff {
		executionCap = singleCallLimit
		concurrency = singleCallLimit
	}
	return ToolsRoundPolicy{
		Mode:             tools.ParallelCalls,
		ExecutionCap:     executionCap,
		Concurrency:      concurrency,
		MaxResponseCalls: tools.MaxResponseCalls,
		MaxArgumentBytes: tools.MaxCallArgumentBytes,
		MaxReplayBytes:   tools.MaxRoundReplayBytes,
		ResultTokenCap:   resultTokenCap,
	}, nil
}

func toolParamSchema(typ, desc string, enumVals ...string) ToolParameterSchema {
	return ToolParameterSchema{
		Type:        typ,
		Description: new(desc),
		Enum:        enumVals,
	}
}

func readFileToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolReadFile),
		Description: "Return the full text content of a file at the given path. Use when you need to read or " +
			"analyze file contents; for searching within files use search_text; for finding files by pattern " +
			"use search_files. Returns file text as a string in data.content.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPath: toolParamSchema(schemaTypeString, "Path to the file to read"),
			},
			Required: []string{toolParamPath},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func listDirectoryToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolListDirectory),
		Description: "List files and directories at the given path. Use when you need to explore a directory or " +
			"verify a file exists; for pattern-matching files use search_files. Returns data.entries as an " +
			"array of { name, isDirectory } objects.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPath: toolParamSchema(
					schemaTypeString,
					"Path to the directory to list (optional, defaults to the workspace root)",
				),
			},
			Required: []string{},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func searchFilesToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolSearchFiles),
		Description: "Find files matching a glob pattern (e.g. '**/*.ts') under a directory. Use when you need " +
			"to locate files by name pattern; for searching file contents use search_text; for listing all " +
			"items use list_directory. Returns data.files as an array of absolute file paths.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPattern: toolParamSchema(
					schemaTypeString,
					"Glob pattern to match (e.g., '*.ts', '**/*.md')",
				),
				toolParamPath: toolParamSchema(
					schemaTypeString,
					"Directory to search in (optional, defaults to the workspace root)",
				),
			},
			Required: []string{toolParamPattern},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func searchTextToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolGrepSearch),
		Description: "Search files under a directory for a string or regex pattern and return line-level matches. " +
			"Use for code and text search within the workspace; prefer over read_file when scanning many files " +
			"for a specific pattern. Returns an array of { file, line, content } match objects up to the " +
			"configured max_results limit.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPattern: toolParamSchema(
					schemaTypeString,
					"Regex or literal string to search for",
				),
				toolParamPath: toolParamSchema(
					schemaTypeString,
					"Root directory to search in (relative to workspace or portal)",
				),
				toolParamCaseSensitive: toolParamSchema(
					schemaTypeBoolean,
					"Case sensitive search (default: true)",
				),
			},
			Required: []string{toolParamPattern, toolParamPath},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func gitInfoToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolGitInfo),
		Description: "Retrieve git repository information: working-tree status, current branch name, or diff " +
			"summary. Use when you need to inspect repo state without running run_command directly; scope " +
			"'status' returns changed files, 'branch' returns the branch name, 'diff_summary' returns a diff " +
			"stat. Returns parsed git output in data.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamRepoPath: toolParamSchema(
					schemaTypeString,
					"Path to git repository root (default: workspace root)",
				),
				toolParamScope: toolParamSchema(
					schemaTypeString,
					"Information to retrieve (default: status)",
					"status", "branch", "diff_summary",
				),
			},
			Required: []string{toolParamRepoPath},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func queryRelationshipsToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolQueryRelationships),
		Description: "List relationship edges leading forward from a layer name or file path in the current " +
			"portal's knowledge graph (populated by 'portal knowledge analyze' standard/deep mode). Combines " +
			"persisted file-import edges with layer-membership edges computed on demand. Use when you need to " +
			"discover which files a layer contains or which files a given file imports internally; for the " +
			"reverse direction (who imports a file) use find_dependents. Optionally filter by edge kind. " +
			"Returns an array of edge records in data, or an error if no portal-knowledge service is available " +
			"or the current execution root is not a configured portal.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamFrom: toolParamSchema(
					schemaTypeString,
					"A layer name or portal-relative file path to list outgoing edges from",
				),
				toolParamKind: toolParamSchema(
					schemaTypeString,
					"Optional edge-kind filter",
					"layer_contains_file", "file_imports_file_internal",
				),
			},
			Required: []string{toolParamFrom},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func findDependentsToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolWhoDependsOn),
		Description: "List relationship edges pointing INTO a file path or a symbol in the current portal's " +
			"knowledge graph — the reverse of query_relationships. Pass '<file>#<symbolName>' to answer " +
			"\"who calls this function or uses this type\" from the symbol-level graph; pass a bare file path " +
			"to find every file that imports it internally. Use before changing or removing a symbol's or a " +
			"file's exports. Prefer this over search_text for call-graph questions: a text search cannot scope " +
			"a name to one file, and across a large portal the same name recurs, so it reports unrelated " +
			"matches. Returns an array of edge records in data, or an error if no portal-knowledge service is " +
			"available or the current execution root is not a configured portal.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPath: toolParamSchema(
					schemaTypeString,
					"A portal-relative file path, or a '<file>#<symbolName>' symbol endpoint "+
						"such as 'src/util.ts#format', to find dependents of",
				),
			},
			Required: []string{toolParamPath},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func querySymbolsToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolQuerySymbols),
		Description: "List cached AST symbols (functions, classes, interfaces, consts, types, enums) from the " +
			"current portal's knowledge graph, ranked by connectivity. Reads only the last cached analysis — " +
			"never triggers a new one. Use when you need to discover exported symbols by name, kind, or file " +
			"without reading files directly. Optionally filter by a case-insensitive name substring, exact " +
			"kind, or exact portal-relative file. For module-to-module import edges use get_module_dependencies " +
			"instead. Returns an array of symbol records (name, kind, file, signature, doc, pageRankScore) in " +
			"data.symbols, capped at 50 and possibly truncated (data.truncated), or an error if no cached " +
			"knowledge exists for this portal.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamName: toolParamSchema(
					schemaTypeString,
					"Optional case-insensitive substring to match against symbol names",
				),
				toolParamKind: toolParamSchema(
					schemaTypeString,
					"Optional exact symbol-kind filter",
					symbolKindFunction, symbolKindClass, symbolKindInterface,
					symbolKindConst, symbolKindType, symbolKindEnum,
				),
				toolParamFile: toolParamSchema(
					schemaTypeString,
					"Optional exact portal-relative file path filter",
				),
				toolParamLimit: toolParamSchema(
					schemaTypeNumber,
					"Maximum symbols to return (default and cap: 50)",
				),
			},
			Required: []string{},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func getModuleDependenciesToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolGetModuleDependencies),
		Description: "Breadth-first traverse cached internal import edges (file_imports_file_internal) forward " +
			"from a portal-relative file path, up to a bounded depth. Reads only the last cached analysis — " +
			"never triggers a new one. Use to understand what a file transitively depends on before changing " +
			"it. For the reverse direction (who imports a file) use find_dependents, which is single-hop only. " +
			"Returns an array of edge records in data.edges, capped at 50 and possibly truncated " +
			"(data.truncated), or an error if no cached knowledge exists for this portal.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamPath: toolParamSchema(
					schemaTypeString,
					"A portal-relative file path to traverse import edges from",
				),
				toolParamDepth: toolParamSchema(
					schemaTypeNumber,
					"Maximum hops to traverse forward (default 1, cap 3)",
				),
			},
			Required: []string{toolParamPath},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

func searchMemoryToolDef() Tool {
	return Tool{
		Name: string(leaf.ToolSearchMemory),
		Description: "Search project and global memory (patterns, decisions, learnings) for the current portal. " +
			"The portal is always the current execution root — any 'portal' argument is ignored. Use to recall " +
			"prior decisions, established patterns, or approved cross-project learnings relevant to the task " +
			"at hand. Returns an array of scored memory results in data, or an error if no memory service is " +
			"available.",
		Parameters: ToolSchema{
			Type: schemaTypeObject,
			Properties: map[string]ToolParameterSchema{
				toolParamQuery: toolParamSchema(schemaTypeString, "Free-text search query"),
				toolParamLimit: toolParamSchema(schemaTypeNumber, "Maximum number of results to return"),
			},
			Required: []string{toolParamQuery},
		},
		SideEffectScope: new(leaf.ToolSideEffectNone),
	}
}

// PlanningToolCatalog returns the read-only planning tool catalog in canonical order.
func PlanningToolCatalog() []Tool {
	return []Tool{
		readFileToolDef(),
		listDirectoryToolDef(),
		searchFilesToolDef(),
		searchTextToolDef(),
		gitInfoToolDef(),
		queryRelationshipsToolDef(),
		findDependentsToolDef(),
		querySymbolsToolDef(),
		getModuleDependenciesToolDef(),
		searchMemoryToolDef(),
	}
}

func toStringSet(items []string) map[string]struct{} {
	set := make(map[string]struct{}, len(items))
	for _, item := range items {
		set[item] = struct{}{}
	}
	return set
}

func dafnyStringSet[T ~string](field string, values []T) (_dafny.Set, error) {
	converted := make([]any, 0, len(values))
	for _, value := range values {
		text, err := dafnyText(field, string(value))
		if err != nil {
			return _dafny.SetOf(), err
		}
		converted = append(converted, text)
	}
	return _dafny.SetOf(converted...), nil
}

func dafnySetMembers(set _dafny.Set) ([]string, bool) {
	members := make([]string, 0, int(set.Cardinality().Uint32()))
	for iter := _dafny.Iterate(set.Elements()); ; {
		value, ok := iter()
		if !ok {
			break
		}
		text, ok := value.(_dafny.Sequence)
		if !ok {
			return nil, false
		}
		members = append(members, text.VerbatimString(false))
	}
	return members, true
}

func dafnyOptStringSet[T ~string](field string, values []T) (ToolOfferModel.OptStringSet, error) {
	if values == nil {
		return ToolOfferModel.Companion_OptStringSet_.Create_NoSet_(), nil
	}
	set, err := dafnyStringSet(field, values)
	if err != nil {
		return ToolOfferModel.OptStringSet{}, err
	}
	return ToolOfferModel.Companion_OptStringSet_.Create_SomeSet_(set), nil
}

func validPortalOperation(op leaf.PortalOperation) bool {
	switch op {
	case leaf.PortalOperationRead, leaf.PortalOperationWrite, leaf.PortalOperationGit:
		return true
	default:
		return false
	}
}

func orderedSkillToolUnion(matchedSkillTools [][]string) []string {
	seen := make(map[string]struct{})
	union := make([]string, 0)
	for _, list := range matchedSkillTools {
		for _, tool := range list {
			if _, ok := seen[tool]; ok {
				continue
			}
			seen[tool] = struct{}{}
			union = append(union, tool)
		}
	}
	return union
}

func dedupInOrder(items []string) []string {
	seen := make(map[string]struct{}, len(items))
	unique := make([]string, 0, len(items))
	for _, item := range items {
		if _, ok := seen[item]; ok {
			continue
		}
		seen[item] = struct{}{}
		unique = append(unique, item)
	}
	return unique
}

// ResolveEffectiveSkillTools unions declared tools across matched skills and narrows them to permitted.
func ResolveEffectiveSkillTools(matchedSkillTools [][]string, permitted []string, permittedDeclared bool) []string {
	union := orderedSkillToolUnion(matchedSkillTools)
	unionSet, err := dafnyStringSet("skill tool", union)
	if err != nil {
		return nil
	}
	accessSet := unionSet
	if permittedDeclared {
		accessSet, err = dafnyStringSet("permitted tool", permitted)
		if err != nil {
			return nil
		}
	}
	result := ToolOfferImpl.Companion_Default___.ResolveOffer(
		unionSet, accessSet, _dafny.SetOf(), unionSet,
	)
	offered, ok := dafnySetMembers(result.Dtor_offered())
	if !ok {
		return nil
	}
	allowed := toStringSet(offered)
	filtered := make([]string, 0, len(union))
	for _, tool := range union {
		if _, ok := allowed[tool]; ok {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

func filterCatalogAccess(catalog []Tool, access []string) []string {
	catalogSet := make(map[string]struct{}, len(catalog))
	for _, tool := range catalog {
		catalogSet[tool.Name] = struct{}{}
	}
	granted := make([]string, 0, len(access))
	seen := make(map[string]struct{}, len(access))
	for _, name := range access {
		_, inCatalog := catalogSet[name]
		_, dup := seen[name]
		if !inCatalog || dup {
			continue
		}
		seen[name] = struct{}{}
		granted = append(granted, name)
	}
	return granted
}

func hasAnySkillTools(matchedSkillTools [][]string) bool {
	return slices.ContainsFunc(matchedSkillTools, func(list []string) bool { return len(list) > 0 })
}

// ResolvePlanningToolOffer narrows the planning catalog by role access, skill tools, and ported tools.
func ResolvePlanningToolOffer(access []string, matchedSkillTools [][]string, ported []string) PlanningToolOffer {
	catalog := PlanningToolCatalog()
	catalogNames := make([]string, 0, len(catalog))
	for _, tool := range catalog {
		catalogNames = append(catalogNames, tool.Name)
	}
	granted := filterCatalogAccess(catalog, access)
	catalogSet, err := dafnyStringSet("catalog tool", catalogNames)
	if err != nil {
		return PlanningToolOffer{}
	}
	accessSet, err := dafnyStringSet("catalog access", granted)
	if err != nil {
		return PlanningToolOffer{}
	}
	skillSet := _dafny.SetOf()
	if hasAnySkillTools(matchedSkillTools) {
		skillSet, err = dafnyStringSet("skill tool", orderedSkillToolUnion(matchedSkillTools))
		if err != nil {
			return PlanningToolOffer{}
		}
	}
	portedSet, err := dafnyStringSet("ported tool", dedupInOrder(ported))
	if err != nil {
		return PlanningToolOffer{}
	}
	result := ToolOfferImpl.Companion_Default___.ResolveOffer(catalogSet, accessSet, skillSet, portedSet)
	offered, ok := dafnySetMembers(result.Dtor_offered())
	if !ok {
		return PlanningToolOffer{}
	}
	unported, ok := dafnySetMembers(result.Dtor_unported())
	if !ok {
		return PlanningToolOffer{}
	}
	offeredSet := toStringSet(offered)
	unportedSet := toStringSet(unported)
	var offer PlanningToolOffer
	for _, tool := range catalog {
		if _, ok := offeredSet[tool.Name]; ok {
			offer.Offered = append(offer.Offered, tool)
			continue
		}
		if _, ok := unportedSet[tool.Name]; ok {
			offer.Unported = append(offer.Unported, tool.Name)
		}
	}
	return offer
}

func matchingPortals(
	portals []schemas.PortalPermissions,
	alias string,
) ([]schemas.PortalPermissions, bool) {
	matched := make([]schemas.PortalPermissions, 0, len(portals))
	for _, portal := range portals {
		if portal.Alias != alias {
			continue
		}
		for _, op := range portal.Operations {
			if !validPortalOperation(op) {
				return nil, false
			}
		}
		matched = append(matched, portal)
	}
	return matched, true
}

func dafnyPortal(portal schemas.PortalPermissions) (ToolOfferModel.Portal, error) {
	alias, err := dafnyText("portal alias", portal.Alias)
	if err != nil {
		return ToolOfferModel.Portal{}, err
	}
	agents, err := dafnyOptStringSet("portal agents", portal.AgentsAllowed)
	if err != nil {
		return ToolOfferModel.Portal{}, err
	}
	operations, err := dafnyOptStringSet("portal operations", portal.Operations)
	if err != nil {
		return ToolOfferModel.Portal{}, err
	}
	return ToolOfferModel.Companion_Portal_.Create_Portal_(alias, agents, operations), nil
}

// CheckPortalOperationAllowed reports whether agentRole may perform op on alias.
func CheckPortalOperationAllowed(
	portals []schemas.PortalPermissions,
	alias, agentRole string,
	op leaf.PortalOperation,
) bool {
	if !validPortalOperation(op) {
		return false
	}
	matched, ok := matchingPortals(portals, alias)
	if !ok || len(matched) == 0 {
		return false
	}
	encoded := make([]any, 0, len(matched))
	for _, portal := range matched {
		value, err := dafnyPortal(portal)
		if err != nil {
			return false
		}
		encoded = append(encoded, value)
	}
	aliasSeq, err := dafnyText("portal alias", alias)
	if err != nil {
		return false
	}
	roleSeq, err := dafnyText("agent role", agentRole)
	if err != nil {
		return false
	}
	opSeq, err := dafnyText("portal operation", string(op))
	if err != nil {
		return false
	}
	return ToolOfferImpl.Companion_Default___.CheckPortalOperation(
		_dafny.SeqOf(encoded...), aliasSeq, roleSeq, opSeq,
	)
}
