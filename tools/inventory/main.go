// Command inventory validates Factory port classifications in classify and close modes.
//
// Boundary: tool. It reads the inventory files and writes only the generated flag table of the tooling guide.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	exitFailure            = 1
	versionBasic           = 1
	versionSchemas         = 2
	classify               = "classify"
	closeMode              = "close"
	unknownStrict          = "strict"
	unknownStrip           = "strip"
	unknownPassthrough     = "passthrough"
	unknownNotObject       = "not_applicable"
	classKeep              = "keep"
	classRedesign          = "redesign"
	oracleFieldSensitivity = "field-sensitivity"
	oracleDifferential     = "differential"
	oracleExample          = "example"
	evidenceVersion        = 1
)

// decoderPattern is the name of a decoder: the file stem of its module and the exported symbol.
var decoderPattern = regexp.MustCompile(`^[a-z0-9_]+\.[A-Za-z0-9_]+$`)

type audit struct {
	Roots  []string `json:"roots"`
	Lookup string   `json:"lookup"`
}

type evidence struct {
	Suite         string `json:"suite"`
	Decoder       string `json:"decoder"`
	Target        string `json:"target"`
	Replacement   string `json:"replacement"`
	SpecTest      string `json:"spec_test"`
	Disposition   string `json:"disposition"`
	Phase         string `json:"phase"`
	ConfigKey     string `json:"config_key"`
	CaseID        string `json:"case_id"`
	AssertionTest string `json:"assertion_test"`
}

type entry struct {
	Module         string   `json:"module"`
	Symbol         string   `json:"symbol"`
	Kind           string   `json:"kind"`
	Class          string   `json:"class"`
	FactoryConcept string   `json:"factory_concept"`
	Reason         string   `json:"reason"`
	Callers        []string `json:"callers"`
	Audit          *audit   `json:"audit"`
	Evidence       evidence `json:"evidence"`
	UnknownKeys    string   `json:"unknown_keys"`
	Step           int      `json:"step"`
}

// evidenceRow records the named tests that exercise one frozen identity. A keep row names the decoder and its
// oracle. A redesign row names the replacement and its passing spec test.
type evidenceRow struct {
	Module        string   `json:"module"`
	Symbol        string   `json:"symbol"`
	Class         string   `json:"class"`
	Decoder       string   `json:"decoder"`
	Target        string   `json:"target"`
	Replacement   string   `json:"replacement"`
	SpecTest      string   `json:"spec_test"`
	Oracle        string   `json:"oracle"`
	Positive      []string `json:"positive"`
	Negative      []string `json:"negative"`
	Mentions      string   `json:"mentions"`
	Reason        string   `json:"reason"`
	Suite         string   `json:"suite"`
	Generation    string   `json:"generation"`
	CaseID        string   `json:"case_id"`
	CaseDigest    string   `json:"case_digest"`
	Assertion     string   `json:"assertion"`
	AssertionTest string   `json:"assertion_test"`
	Owner         string   `json:"owner"`
	Handoff       string   `json:"handoff"`
}

type evidenceIndex struct {
	SchemaVersion int           `json:"schema_version"`
	Area          string        `json:"area"`
	Entries       []evidenceRow `json:"entries"`
}

// harnessManifest lists the decoders that the schemas property tests run, split by subject kind.
type harnessManifest struct {
	Typed     []string `json:"typed"`
	RealFiles []string `json:"real_files"`
}

type inventory struct {
	SchemaVersion int     `json:"schema_version"`
	Area          string  `json:"area"`
	Entries       []entry `json:"entries"`
}

type export struct {
	Module string `json:"module"`
	Symbol string `json:"symbol"`
}

type exports struct {
	Exports   []export       `json:"exports"`
	Reexports []reexportEdge `json:"reexports,omitempty"`
}

type suites struct {
	Suites []string `json:"suites"`
}

type phases struct {
	Phases []string `json:"phases"`
}

type replay struct {
	Digest string `json:"digest"`
	OK     bool   `json:"ok"`
}

type replays struct {
	Suites map[string]replay `json:"suites"`
}

type specs struct {
	Specs map[string]bool `json:"specs"`
}

type context struct {
	exports          exports
	suites           map[string]bool
	phases           map[string]bool
	replays          map[string]replay
	specs            map[string]bool
	decoders         map[string]bool
	evidence         evidenceIndex
	evidenceLoaded   bool
	harnessLoaded    bool
	harnessTyped     map[string]bool
	harnessReal      map[string]bool
	tests            map[string]bool
	testBodies       map[string]string
	coreL1Receipt    coreL1ReplayReceipt
	coreL1Manifest   coreL1ReplayReceipt
	coreL1Assertions map[string]bool
}

func main() {
	mode := flag.String("mode", classify, "classify, close, docs-check, or docs-update")
	inventoryPath := flag.String("inventory", "port/inventory/example.json", "inventory JSON")
	exportsPath := flag.String("exports", "port/inventory/reference_exports.json", "frozen export list")
	suitesPath := flag.String("suites", "port/inventory/suites.json", "known suite list")
	phasesPath := flag.String("phases", "port/inventory/phases.json", "known phase list")
	replayPath := flag.String("replay", "port/inventory/replay.json", "replay receipt")
	resultsPath := flag.String("results", "port/inventory/specs.json", "spec results")
	evidencePath := flag.String("evidence", "port/inventory/schema_evidence.json", "schemas behavior evidence")
	coreL1EvidencePath := flag.String(
		"core-l1-evidence", "port/inventory/core_l1_evidence.json", "core-l1 executed evidence",
	)
	replayReceiptPath := flag.String("replay-receipt", "", "core-l1 strict replay receipt")
	coreL1ManifestPath := flag.String("core-l1-manifest", "", "core-l1 selector for the published manifest")
	coreL1AssertionsPath := flag.String("core-l1-assertions", "", "core-l1 assertion results from go test -json")
	harnessPath := flag.String("harness", "internal/schemas/testdata/sensitivity/harness_schemas.json",
		"schemas property-test subjects")
	storageSchemaPath := flag.String("storage-schema",
		"internal/platform/journalstore/testdata/reference/storage_schema.json", "recorded storage schema")
	testsPath := flag.String("tests", "internal/schemas", "Go test directory for the evidence names")
	flag.Parse()
	if runDocsMode(*mode) {
		return
	}
	inv, err := loadInventory(*inventoryPath)
	if err != nil {
		fail(err)
	}
	if done, code := runSpecialInventory(
		*inventoryPath, *exportsPath, *storageSchemaPath, *phasesPath, *mode,
	); done {
		if code != 0 {
			os.Exit(code)
		}
		return
	}
	selection := selectEvidence(inv, *mode, *evidencePath, *coreL1EvidencePath, *testsPath, *harnessPath)
	ctx, err := loadContext(contextPaths{
		exports: *exportsPath, suites: *suitesPath, phases: *phasesPath, replay: *replayPath,
		results: *resultsPath, evidence: selection.evidence, tests: selection.tests, harness: selection.harness,
	})
	if err != nil {
		fail(err)
	}
	if inv.Area == areaCoreL1 && *mode == closeMode {
		if err := attachCoreL1Proof(&ctx, *replayReceiptPath, *coreL1ManifestPath, *coreL1AssertionsPath); err != nil {
			fail(err)
		}
	}
	problems := validate(inv, ctx, *mode)
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		os.Exit(exitFailure)
	}
	fmt.Printf("inventory %s: ok (%d entries)\n", *mode, len(inv.Entries))
}

type evidenceSelection struct {
	evidence string
	tests    string
	harness  string
}

func selectEvidence(
	inv inventory, mode, evidencePath, coreL1Path, testsPath, harnessPath string,
) evidenceSelection {
	switch {
	case inv.SchemaVersion == versionSchemas:
		return evidenceSelection{evidencePath, testsPath, harnessPath}
	case inv.SchemaVersion == versionCoreL0 && inv.Area == areaCoreL0 && mode == closeMode:
		return evidenceSelection{evidencePath, testsPath, ""}
	case inv.SchemaVersion == versionCoreL0 && inv.Area == areaCoreL1 && mode == closeMode:
		return evidenceSelection{coreL1Path, coreL1TestDirs, ""}
	case inv.SchemaVersion == versionCoreL0 && inv.Area == areaStorageJournal && mode == closeMode:
		return evidenceSelection{evidencePath, testsPath, ""}
	default:
		return evidenceSelection{}
	}
}

func runDocsMode(mode string) bool {
	if mode != docsCheck && mode != docsUpdate {
		return false
	}
	if err := syncReference(flag.CommandLine, mode); err != nil {
		fail(err)
	}
	return true
}

// runSpecialInventory dispatches an inventory that has its own kind.
func runSpecialInventory(
	inventoryPath, exportsPath, storageSchemaPath, phasesPath, mode string,
) (done bool, code int) {
	if done, code = runStorageInventory(inventoryPath, storageSchemaPath, phasesPath, mode); done {
		return done, code
	}
	return runDomainEventInventory(inventoryPath, exportsPath, phasesPath, mode)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(exitFailure)
}

func loadInventory(file string) (inventory, error) {
	var value inventory
	// #nosec G304 -- The inventory path is fixed under the repository root.
	data, err := os.ReadFile(file)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

type contextPaths struct {
	exports  string
	suites   string
	phases   string
	replay   string
	results  string
	evidence string
	tests    string
	harness  string
}

type evidenceData struct {
	index         evidenceIndex
	tests         map[string]bool
	bodies        map[string]string
	harnessTyped  map[string]bool
	harnessReal   map[string]bool
	loaded        bool
	harnessLoaded bool
}

func loadContext(paths contextPaths) (context, error) {
	var ctx context
	var list exports
	if err := decode(paths.exports, &list); err != nil {
		return ctx, err
	}
	var suiteList suites
	if err := decode(paths.suites, &suiteList); err != nil {
		return ctx, err
	}
	var phaseList phases
	if err := decode(paths.phases, &phaseList); err != nil {
		return ctx, err
	}
	var replayList replays
	if err := decode(paths.replay, &replayList); err != nil {
		return ctx, err
	}
	var specList specs
	if err := decode(paths.results, &specList); err != nil {
		return ctx, err
	}
	data, err := loadEvidenceData(paths.evidence, paths.tests, paths.harness)
	if err != nil {
		return ctx, err
	}
	ctx = context{
		exports:        list,
		suites:         set(suiteList.Suites),
		phases:         set(phaseList.Phases),
		replays:        replayList.Suites,
		specs:          specList.Specs,
		evidence:       data.index,
		evidenceLoaded: data.loaded,
		harnessLoaded:  data.harnessLoaded,
		harnessTyped:   data.harnessTyped,
		harnessReal:    data.harnessReal,
		tests:          data.tests,
		testBodies:     data.bodies,
	}
	return ctx, nil
}

func loadEvidenceData(evidencePath, testsPath, harnessPath string) (evidenceData, error) {
	var data evidenceData
	if evidencePath != "" {
		if err := decode(evidencePath, &data.index); err != nil {
			return data, err
		}
		names, bodies, err := goTestNames(testsPath)
		if err != nil {
			return data, err
		}
		data.tests, data.bodies = names, bodies
		data.loaded = true
	}
	if harnessPath != "" {
		var manifest harnessManifest
		if err := decode(harnessPath, &manifest); err != nil {
			return data, err
		}
		if len(manifest.Typed) == 0 && len(manifest.RealFiles) == 0 {
			return data, fmt.Errorf("harness manifest %s has no entries", harnessPath)
		}
		data.harnessTyped = set(manifest.Typed)
		data.harnessReal = set(manifest.RealFiles)
		data.harnessLoaded = true
	}
	return data, nil
}

// goTestNames returns the test function names and bodies in the Go test files of one or more comma-separated dirs.
func goTestNames(dirs string) (names map[string]bool, bodies map[string]string, err error) {
	names = map[string]bool{}
	bodies = map[string]string{}
	for rawDir := range strings.SplitSeq(dirs, ",") {
		files, err := testFiles(strings.TrimSpace(rawDir))
		if err != nil {
			return nil, nil, err
		}
		for _, file := range files {
			if err := parseTestFile(file, names, bodies); err != nil {
				return nil, nil, err
			}
		}
	}
	return names, bodies, nil
}

func testFiles(dir string) ([]string, error) {
	info, err := os.Stat(dir)
	if err != nil {
		return nil, fmt.Errorf("test directory %s: %w", dir, err)
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("test path %s is not a directory", dir)
	}
	matches, err := filepath.Glob(filepath.Join(dir, "*_test.go"))
	if err != nil {
		return nil, err
	}
	files := make([]string, 0, len(matches))
	for _, candidate := range matches {
		skip, skipErr := isPlanwitnessFile(candidate)
		if skipErr != nil {
			return nil, skipErr
		}
		if !skip {
			files = append(files, candidate)
		}
	}
	if len(files) == 0 {
		return nil, fmt.Errorf("no Go test files in %s", dir)
	}
	return files, nil
}

func parseTestFile(file string, names map[string]bool, bodies map[string]string) error {
	skip, err := isPlanwitnessFile(file)
	if err != nil || skip {
		return err
	}
	// #nosec G304 -- The test directory is a tool flag under the repository root.
	src, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	fset := token.NewFileSet()
	parsed, err := parser.ParseFile(fset, file, src, 0)
	if err != nil {
		return err
	}
	for _, decl := range parsed.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if !ok || fn.Recv != nil ||
			(!strings.HasPrefix(fn.Name.Name, "Test") && !strings.HasPrefix(fn.Name.Name, "Fuzz")) {
			continue
		}
		names[fn.Name.Name] = true
		if fn.Body != nil {
			start := fset.Position(fn.Body.Pos()).Offset
			end := fset.Position(fn.Body.End()).Offset
			bodies[fn.Name.Name] = string(src[start:end])
		}
	}
	return nil
}

func validateEvidence(inv inventory, ctx context) []string {
	var problems []string
	if ctx.evidence.SchemaVersion != evidenceVersion {
		problems = append(problems, fmt.Sprintf("unsupported evidence schema version %d", ctx.evidence.SchemaVersion))
	}
	if ctx.evidence.Area != inv.Area {
		problems = append(problems, "evidence area "+ctx.evidence.Area+" does not match "+inv.Area)
	}
	expected := expectedEvidence(inv)
	seen := map[string]bool{}
	fieldRows := map[string]evidenceRow{}
	for _, row := range ctx.evidence.Entries {
		problems = append(problems, validateEvidenceRow(row, expected, ctx, seen)...)
		if row.Class == classKeep && row.Oracle == oracleFieldSensitivity {
			fieldRows[row.Decoder] = row
		}
	}
	for identity := range expected {
		if !seen[identity] {
			problems = append(problems, identity+": has no evidence row")
		}
	}
	problems = append(problems, validateHarness(ctx, fieldRows)...)
	return problems
}

// validateHarness requires the evidence field-sensitivity rows and the harness manifest to name the same decoders,
// with the harness test that matches each subject kind.
func validateHarness(ctx context, rows map[string]evidenceRow) []string {
	if !ctx.harnessLoaded {
		return []string{"harness manifest is not loaded"}
	}
	var problems []string
	for name := range ctx.harnessTyped {
		row, ok := rows[name]
		if !ok {
			problems = append(problems, "harness entry "+name+" has no field-sensitivity evidence")
			continue
		}
		if !slices.Contains(row.Positive, typedHarnessTest) {
			problems = append(problems, name+": a typed subject needs "+typedHarnessTest)
		}
	}
	for name := range ctx.harnessReal {
		row, ok := rows[name]
		if !ok {
			problems = append(problems, "harness entry "+name+" has no field-sensitivity evidence")
			continue
		}
		if !slices.Contains(row.Positive, realHarnessTest) {
			problems = append(problems, name+": a real-file subject needs "+realHarnessTest)
		}
	}
	for name := range rows {
		if !ctx.harnessTyped[name] && !ctx.harnessReal[name] {
			problems = append(problems, name+": field-sensitivity evidence is not in the harness manifest")
		}
	}
	return problems
}

func expectedEvidence(inv inventory) map[string]entry {
	expected := map[string]entry{}
	for _, item := range inv.Entries {
		if item.Class == classKeep || item.Class == classRedesign {
			expected[item.Module+"#"+item.Symbol] = item
		}
	}
	return expected
}

func validateEvidenceRow(row evidenceRow, expected map[string]entry, ctx context, seen map[string]bool) []string {
	identity := row.Module + "#" + row.Symbol
	if seen[identity] {
		return []string{"duplicate evidence row " + identity}
	}
	seen[identity] = true
	item, ok := expected[identity]
	if !ok {
		return []string{identity + ": evidence row names an unknown identity"}
	}
	var problems []string
	if row.Class != item.Class {
		problems = append(problems, identity+": evidence class "+row.Class+" does not match "+item.Class)
	}
	switch item.Class {
	case classKeep:
		problems = append(problems, validateKeepEvidence(identity, row, item, ctx)...)
	case classRedesign:
		problems = append(problems, validateRedesignEvidence(identity, row, item)...)
	}
	return problems
}

func validateKeepEvidence(identity string, row evidenceRow, item entry, ctx context) []string {
	var problems []string
	if row.Decoder != item.Evidence.Decoder {
		problems = append(problems, identity+": evidence decoder "+row.Decoder+" does not match "+item.Evidence.Decoder)
	}
	if !knownOracle(row.Oracle) {
		problems = append(problems, identity+": unknown oracle "+row.Oracle)
	}
	if len(row.Positive) == 0 {
		problems = append(problems, identity+": has no positive test")
	}
	if row.Oracle == oracleFieldSensitivity && !namesOneOf(row.Positive, harnessTests()...) {
		problems = append(problems, identity+": field-sensitivity evidence needs a harness test")
	}
	if row.Oracle != oracleFieldSensitivity {
		if strings.TrimSpace(row.Reason) == "" {
			problems = append(problems, identity+": a non-property oracle needs a reason")
		}
		if !evidenceMentions(row, ctx.testBodies) {
			problems = append(problems, identity+": no positive test mentions "+mentionToken(row))
		}
	}
	problems = append(problems, unknownTestNames(identity, row.Positive, ctx.tests)...)
	problems = append(problems, unknownTestNames(identity, row.Negative, ctx.tests)...)
	return problems
}

func validateRedesignEvidence(identity string, row evidenceRow, item entry) []string {
	var problems []string
	if row.Replacement != item.Evidence.Replacement || row.SpecTest != item.Evidence.SpecTest {
		problems = append(problems, identity+": evidence does not name the inventory replacement and spec test")
	}
	return problems
}

// evidenceMentions reports whether a positive test body names the decoder or the declared mention token.
func evidenceMentions(row evidenceRow, bodies map[string]string) bool {
	mention := mentionToken(row)
	for _, name := range row.Positive {
		if strings.Contains(bodies[name], mention) {
			return true
		}
	}
	return false
}

func mentionToken(row evidenceRow) string {
	if mention := strings.TrimSpace(row.Mentions); mention != "" {
		return mention
	}
	return row.Decoder
}

func unknownTestNames(identity string, names []string, tests map[string]bool) []string {
	var problems []string
	for _, name := range names {
		if !tests[name] {
			problems = append(problems, identity+": unknown test "+name)
		}
	}
	return problems
}

func knownOracle(name string) bool {
	switch name {
	case oracleFieldSensitivity, oracleDifferential, oracleExample:
		return true
	}
	return false
}

const (
	typedHarnessTest = "TestKeptDecoderFieldSensitivity"
	realHarnessTest  = "TestRealFileFieldSensitivity"
)

func harnessTests() []string {
	return []string{typedHarnessTest, realHarnessTest}
}

func namesOneOf(names []string, wanted ...string) bool {
	for _, name := range names {
		if slices.Contains(wanted, name) {
			return true
		}
	}
	return false
}

func decode(file string, target any) error {
	// #nosec G304 -- The path is fixed under the repository root.
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func set(values []string) map[string]bool {
	result := map[string]bool{}
	for _, value := range values {
		result[value] = true
	}
	return result
}

func validateHeader(inv inventory) []string {
	var problems []string
	if inv.SchemaVersion != versionBasic && inv.SchemaVersion != versionSchemas && inv.SchemaVersion != versionCoreL0 {
		problems = append(problems, "unsupported schema version")
	}
	if strings.TrimSpace(inv.Area) == "" {
		problems = append(problems, "area is empty")
	}
	return problems
}

func validate(inv inventory, ctx context, mode string) []string {
	if mode != classify && mode != closeMode {
		return []string{"unknown mode " + mode}
	}
	problems := validateHeader(inv)
	if inv.SchemaVersion == versionCoreL0 {
		var areaProblems []string
		ctx, areaProblems = prepareVersion3Context(inv, ctx)
		problems = append(problems, areaProblems...)
	}
	if mode == closeMode && inv.SchemaVersion == versionSchemas && ctx.decoders == nil {
		ctx.decoders = registeredDecoders()
	}
	problems = append(problems, validateEntries(inv, ctx, mode)...)
	if mode == closeMode && inv.SchemaVersion == versionSchemas && ctx.evidenceLoaded {
		problems = append(problems, validateEvidence(inv, ctx)...)
	}
	if mode == closeMode && inv.SchemaVersion == versionCoreL0 {
		problems = append(problems, validateVersion3Close(inv, ctx)...)
	}
	problems = append(problems, validateExports(inv, ctx)...)
	return problems
}

func validateEntries(inv inventory, ctx context, mode string) []string {
	var problems []string
	identities := map[string]bool{}
	decoders := map[string]bool{}
	for _, item := range inv.Entries {
		problems = append(problems, validateEntry(item, ctx, mode, inv.SchemaVersion)...)
		if inv.SchemaVersion == versionSchemas {
			problems = append(problems, validateSchemasFields(item)...)
		}
		if inv.SchemaVersion == versionCoreL0 {
			switch inv.Area {
			case areaCoreL0, areaStorageJournal:
				problems = append(problems, validateCoreL0Fields(item)...)
			case areaCoreL1:
				problems = append(problems, validateCoreL1Fields(item, ctx)...)
			}
		}
		identity := item.Module + "#" + item.Symbol
		if identities[identity] {
			problems = append(problems, "duplicate entry "+identity)
		}
		identities[identity] = true
		problems = append(problems, trackDecoder(item, inv.SchemaVersion, decoders)...)
	}
	return problems
}

func validateExports(inv inventory, ctx context) []string {
	var problems []string
	covered := map[string]bool{}
	for _, item := range inv.Entries {
		covered[item.Module+"#"+item.Symbol] = true
	}
	for _, item := range ctx.exports.Exports {
		identity := item.Module + "#" + item.Symbol
		if !covered[identity] {
			problems = append(problems, "missing inventory entry "+identity)
		}
	}
	return problems
}

func validateEntry(item entry, ctx context, mode string, version int) []string {
	var problems []string
	identity := item.Module + "#" + item.Symbol
	if strings.HasPrefix(item.Module, "/") || strings.Contains(item.Module, "..") {
		problems = append(problems, identity+": invalid module path")
	}
	if !knownExport(item, ctx) {
		problems = append(problems, identity+": not in the frozen export list")
	}
	if strings.TrimSpace(item.FactoryConcept) == "" {
		problems = append(problems, identity+": missing factory concept")
	}
	if strings.TrimSpace(item.Reason) == "" {
		problems = append(problems, identity+": missing reason")
	}
	if len(item.Callers) == 0 && (item.Audit == nil || len(item.Audit.Roots) == 0 || item.Audit.Lookup == "") {
		problems = append(problems, identity+": empty callers need audited roots and lookup basis")
	}
	problems = append(problems, validateClass(item, ctx, mode, version)...)
	return problems
}

// trackDecoder records the decoder of a version 2 keep entry and reports a name that two entries share.
func trackDecoder(item entry, version int, decoders map[string]bool) []string {
	name := item.Evidence.Decoder
	if version != versionSchemas || item.Class != classKeep || name == "" {
		return nil
	}
	if decoders[name] {
		return []string{"duplicate decoder " + name}
	}
	decoders[name] = true
	return nil
}

// validateSchemasFields checks the fields that only a version 2 inventory carries.
func validateSchemasFields(item entry) []string {
	var problems []string
	identity := item.Module + "#" + item.Symbol
	if item.Class == classKeep {
		switch item.UnknownKeys {
		case unknownStrict, unknownStrip, unknownPassthrough, unknownNotObject:
		case "":
			problems = append(problems, identity+": keep needs unknown_keys")
		default:
			problems = append(problems, identity+": invalid unknown_keys "+item.UnknownKeys)
		}
	}
	if (item.Class == classKeep || item.Class == classRedesign) && item.Step <= 0 {
		problems = append(problems, identity+": "+item.Class+" needs a step")
	}
	return problems
}

func knownExport(item entry, ctx context) bool {
	for _, exported := range ctx.exports.Exports {
		if exported.Module == item.Module && exported.Symbol == item.Symbol {
			return true
		}
	}
	return false
}

func validateClass(item entry, ctx context, mode string, version int) []string {
	switch item.Class {
	case classKeep:
		return validateKeep(item, ctx, mode, version)
	case classRedesign:
		return validateRedesign(item, ctx, mode)
	case "omit":
		return validateOmit(item)
	case "move":
		return validateMove(item, ctx, mode)
	default:
		return []string{item.Module + "#" + item.Symbol + ": invalid class " + item.Class}
	}
}

func validateKeep(item entry, ctx context, mode string, version int) []string {
	identity := item.Module + "#" + item.Symbol
	if version == versionSchemas {
		return validateDecoder(item, identity, ctx, mode)
	}
	if version == versionCoreL0 {
		return validateCoreL0Keep(item, identity)
	}
	if strings.TrimSpace(item.Evidence.Suite) == "" {
		return []string{identity + ": keep needs a suite"}
	}
	if !ctx.suites[item.Evidence.Suite] {
		return []string{identity + ": unknown keep suite"}
	}
	if mode == closeMode {
		receipt, ok := ctx.replays[item.Evidence.Suite]
		if !ok || !receipt.OK || len(receipt.Digest) != 64 {
			return []string{identity + ": keep suite has no verified replay"}
		}
	}
	return nil
}

// validateDecoder checks the evidence of a version 2 keep entry: the name of the Go decoder that reads the schema.
func validateDecoder(item entry, identity string, ctx context, mode string) []string {
	var problems []string
	name := strings.TrimSpace(item.Evidence.Decoder)
	if name == "" {
		return []string{identity + ": keep needs a decoder"}
	}
	if !decoderPattern.MatchString(name) {
		return []string{identity + ": invalid decoder " + name}
	}
	if mode == closeMode {
		canonical := canonicalDecoder(item)
		if name != canonical {
			problems = append(problems, identity+": decoder "+name+" is not the canonical decoder "+canonical)
		}
	}
	if mode == closeMode && !ctx.decoders[name] {
		problems = append(problems, identity+": no registered decoder "+name)
	}
	return problems
}

// canonicalDecoder derives the decoder name from the frozen identity: the module stem and the exported symbol.
func canonicalDecoder(item entry) string {
	base := path.Base(item.Module)
	return strings.TrimSuffix(base, path.Ext(base)) + "." + item.Symbol
}

func registeredDecoders() map[string]bool {
	names := make(map[string]bool)
	for name := range schemas.Decoders() {
		names[name] = true
	}
	return names
}

func validateRedesign(item entry, ctx context, mode string) []string {
	identity := item.Module + "#" + item.Symbol
	if strings.TrimSpace(item.Evidence.Replacement) == "" || strings.TrimSpace(item.Evidence.SpecTest) == "" {
		return []string{identity + ": redesign needs a replacement and spec test"}
	}
	if mode == closeMode && !ctx.specs[item.Evidence.SpecTest] {
		return []string{identity + ": redesign spec test has not passed"}
	}
	if mode == closeMode && ctx.tests != nil && !ctx.tests[item.Evidence.SpecTest] {
		return []string{identity + ": redesign spec test " + item.Evidence.SpecTest + " does not exist"}
	}
	return nil
}

func validateOmit(item entry) []string {
	if strings.TrimSpace(item.Evidence.Disposition) == "" {
		return []string{item.Module + "#" + item.Symbol + ": omit needs a caller disposition"}
	}
	return nil
}

func validateMove(item entry, ctx context, mode string) []string {
	identity := item.Module + "#" + item.Symbol
	if strings.TrimSpace(item.Evidence.Phase) == "" {
		return []string{identity + ": move needs a target phase"}
	}
	if mode == closeMode && !ctx.phases[item.Evidence.Phase] {
		return []string{identity + ": move target phase does not exist"}
	}
	return nil
}
