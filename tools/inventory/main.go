// Command inventory validates Factory port classifications in classify and close modes.
//
// Boundary: tool. It reads the inventory files and writes only the generated flag table of the tooling guide.
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	exitFailure        = 1
	versionBasic       = 1
	versionSchemas     = 2
	classify           = "classify"
	closeMode          = "close"
	unknownStrict      = "strict"
	unknownStrip       = "strip"
	unknownPassthrough = "passthrough"
	unknownNotObject   = "not_applicable"
	classKeep          = "keep"
	classRedesign      = "redesign"
)

// decoderPattern is the name of a decoder: the file stem of its module and the exported symbol.
var decoderPattern = regexp.MustCompile(`^[a-z0-9_]+\.[A-Za-z0-9_]+$`)

type audit struct {
	Roots  []string `json:"roots"`
	Lookup string   `json:"lookup"`
}

type evidence struct {
	Suite       string `json:"suite"`
	Decoder     string `json:"decoder"`
	Replacement string `json:"replacement"`
	SpecTest    string `json:"spec_test"`
	Disposition string `json:"disposition"`
	Phase       string `json:"phase"`
}

type entry struct {
	Module         string   `json:"module"`
	Symbol         string   `json:"symbol"`
	Class          string   `json:"class"`
	FactoryConcept string   `json:"factory_concept"`
	Reason         string   `json:"reason"`
	Callers        []string `json:"callers"`
	Audit          *audit   `json:"audit"`
	Evidence       evidence `json:"evidence"`
	UnknownKeys    string   `json:"unknown_keys"`
	Step           int      `json:"step"`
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
	Exports []export `json:"exports"`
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
	exports  exports
	suites   map[string]bool
	phases   map[string]bool
	replays  map[string]replay
	specs    map[string]bool
	decoders map[string]bool
}

func main() {
	mode := flag.String("mode", classify, "classify, close, docs-check, or docs-update")
	inventoryPath := flag.String("inventory", "port/inventory/example.json", "inventory JSON")
	exportsPath := flag.String("exports", "port/inventory/reference_exports.json", "frozen export list")
	suitesPath := flag.String("suites", "port/inventory/suites.json", "known suite list")
	phasesPath := flag.String("phases", "port/inventory/phases.json", "known phase list")
	replayPath := flag.String("replay", "port/inventory/replay.json", "replay receipt")
	resultsPath := flag.String("results", "port/inventory/specs.json", "spec results")
	flag.Parse()
	if *mode == docsCheck || *mode == docsUpdate {
		if err := syncReference(flag.CommandLine, *mode); err != nil {
			fail(err)
		}
		return
	}
	ctx, err := loadContext(*exportsPath, *suitesPath, *phasesPath, *replayPath, *resultsPath)
	if err != nil {
		fail(err)
	}
	inv, err := loadInventory(*inventoryPath)
	if err != nil {
		fail(err)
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

func fail(err error) {
	fmt.Fprintln(os.Stderr, err)
	os.Exit(exitFailure)
}

func loadInventory(path string) (inventory, error) {
	var value inventory
	// #nosec G304 -- The inventory path is fixed under the repository root.
	data, err := os.ReadFile(path)
	if err != nil {
		return value, err
	}
	if err := json.Unmarshal(data, &value); err != nil {
		return value, err
	}
	return value, nil
}

func loadContext(exportsPath, suitesPath, phasesPath, replayPath, resultsPath string) (context, error) {
	var ctx context
	var list exports
	if err := decode(exportsPath, &list); err != nil {
		return ctx, err
	}
	var suiteList suites
	if err := decode(suitesPath, &suiteList); err != nil {
		return ctx, err
	}
	var phaseList phases
	if err := decode(phasesPath, &phaseList); err != nil {
		return ctx, err
	}
	var replayList replays
	if err := decode(replayPath, &replayList); err != nil {
		return ctx, err
	}
	var specList specs
	if err := decode(resultsPath, &specList); err != nil {
		return ctx, err
	}
	ctx = context{
		exports: list,
		suites:  set(suiteList.Suites),
		phases:  set(phaseList.Phases),
		replays: replayList.Suites,
		specs:   specList.Specs,
	}
	return ctx, nil
}

func decode(path string, target any) error {
	// #nosec G304 -- The path is fixed under the repository root.
	data, err := os.ReadFile(path)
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

func validate(inv inventory, ctx context, mode string) []string {
	var problems []string
	if mode != classify && mode != closeMode {
		return []string{"unknown mode " + mode}
	}
	if inv.SchemaVersion != versionBasic && inv.SchemaVersion != versionSchemas {
		problems = append(problems, "unsupported schema version")
	}
	if strings.TrimSpace(inv.Area) == "" {
		problems = append(problems, "area is empty")
	}
	if mode == closeMode && inv.SchemaVersion == versionSchemas && ctx.decoders == nil {
		ctx.decoders = registeredDecoders()
	}
	identities := map[string]bool{}
	covered := map[string]bool{}
	decoders := map[string]bool{}
	for _, item := range inv.Entries {
		problems = append(problems, validateEntry(item, ctx, mode, inv.SchemaVersion)...)
		if inv.SchemaVersion == versionSchemas {
			problems = append(problems, validateSchemasFields(item)...)
		}
		identity := item.Module + "#" + item.Symbol
		if identities[identity] {
			problems = append(problems, "duplicate entry "+identity)
		}
		identities[identity] = true
		covered[identity] = true
		problems = append(problems, trackDecoder(item, inv.SchemaVersion, decoders)...)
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
	name := strings.TrimSpace(item.Evidence.Decoder)
	if name == "" {
		return []string{identity + ": keep needs a decoder"}
	}
	if !decoderPattern.MatchString(name) {
		return []string{identity + ": invalid decoder " + name}
	}
	if mode == closeMode && !ctx.decoders[name] {
		return []string{identity + ": no registered decoder " + name}
	}
	return nil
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
