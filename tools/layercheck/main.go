// Command layercheck enforces the reserved package layers and the addon boundary.
//
// Boundary: tool. It parses the Go source files of all checked modules and writes nothing.
package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
)

const (
	exitFailure           = 1
	goosLinux             = "linux"
	verifiedRootDir       = "internal/verified"
	dafnyRuntimeModule    = "github.com/dafny-lang/DafnyRuntimeGo/v4"
	ruleVerifiedUnchecked = "verified-unchecked"
	ruleVerifiedOS        = "verified-os"
	ruleVerifiedHost      = "verified-host"
	ruleVerifiedImport    = "verified-import"
	ruleVerifiedAdapter   = "verified-adapter"
)

func verifiedAdapterFiles() []string {
	return []string{
		"internal/core/l0/reachability.go",
		"internal/core/l0/decision.go",
		"internal/core/l0/run_state.go",
		"internal/core/l0/policy.go",
		"internal/core/l0/dispatch.go",
		"internal/core/l0/planning_tools.go",
		"internal/core/l0/tool_confinement.go",
		"internal/core/l0/verified_generated_test.go",
	}
}

type module struct {
	root   string
	path   string
	prefix string
}

type target struct {
	goos   string
	goarch string
}

type diagnostic struct {
	file   string
	rule   string
	detail string
}

func targets() []target {
	return []target{
		{goosLinux, "amd64"},
		{goosLinux, "arm64"},
		{"darwin", "arm64"},
		{"windows", "amd64"},
	}
}

func main() {
	tags, err := parseCLIArgs(os.Args[1:])
	if err != nil {
		fail(err)
	}
	root, err := repoRoot()
	if err != nil {
		fail(err)
	}
	modules, err := loadModules(root)
	if err != nil {
		fail(err)
	}
	items := collectDiagnostics(modules, tags)
	if len(items) == 0 {
		fmt.Println("layercheck: ok")
		return
	}
	for _, item := range items {
		fmt.Printf("%s: %s: %s\n", item.file, item.rule, item.detail)
	}
	os.Exit(exitFailure)
}

func collectDiagnostics(modules []module, tags []string) []diagnostic {
	found := map[string]diagnostic{}
	for _, tgt := range targets() {
		for _, mod := range modules {
			for _, item := range moduleDiagnosticsWithTags(mod, tgt, tags) {
				found[item.file+"\x00"+item.rule+"\x00"+item.detail] = item
			}
		}
	}
	items := make([]diagnostic, 0, len(found))
	for _, item := range found {
		items = append(items, item)
	}
	sort.Slice(items, func(left, right int) bool {
		if items[left].file != items[right].file {
			return items[left].file < items[right].file
		}
		if items[left].rule != items[right].rule {
			return items[left].rule < items[right].rule
		}
		return items[left].detail < items[right].detail
	})
	return items
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "layercheck:", err)
	os.Exit(exitFailure)
}

func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "tools", "layercheck", "main.go")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("tools/layercheck not found")
		}
		dir = parent
	}
}

func loadModules(root string) ([]module, error) {
	roots := []string{
		root,
		filepath.Join(root, "editionstub"),
		filepath.Join(root, "tools", "sqlitequal"),
	}
	modules := make([]module, 0, len(roots))
	for _, candidate := range roots {
		if _, err := os.Stat(filepath.Join(candidate, "go.mod")); err != nil {
			continue
		}
		name, err := modulePath(filepath.Join(candidate, "go.mod"))
		if err != nil {
			return nil, err
		}
		rel, err := filepath.Rel(root, candidate)
		if err != nil {
			return nil, err
		}
		prefix := filepath.ToSlash(rel)
		if prefix == "." {
			prefix = ""
		}
		modules = append(modules, module{root: candidate, path: name, prefix: prefix})
	}
	return modules, nil
}

func modulePath(goMod string) (string, error) {
	// #nosec G304 -- The module path is under the repository root.
	data, err := os.ReadFile(goMod)
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if rest, found := strings.CutPrefix(line, "module "); found {
			return strings.TrimSpace(rest), nil
		}
	}
	return "", fmt.Errorf("module path missing in %s", goMod)
}

func moduleDiagnosticsWithTags(module module, target target, tags []string) []diagnostic {
	context := build.Default
	context.GOOS = target.goos
	context.GOARCH = target.goarch
	context.CgoEnabled = true
	context.BuildTags = append([]string(nil), tags...)
	var items []diagnostic
	err := filepath.WalkDir(module.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if skipErr := skipDir(entry.Name()); skipErr != nil {
				return skipErr
			}
			if path != module.root {
				if _, modErr := os.Stat(filepath.Join(path, "go.mod")); modErr == nil {
					return filepath.SkipDir
				}
			}
			return nil
		}
		found, err := fileDiagnostics(module, context, target.goos, path, entry)
		items = append(items, found...)
		return err
	})
	if err != nil {
		items = append(items, diagnostic{file: ".", rule: "walk", detail: err.Error()})
	}
	return items
}

func skipDir(name string) error {
	switch name {
	case ".git", "vendor", "testdata", ".build":
		return filepath.SkipDir
	default:
		return nil
	}
}

type pureServiceRule struct {
	prefix string
	label  string
}

func pureServiceLayers() []pureServiceRule {
	return []pureServiceRule{
		{prefix: "internal/attempt", label: "attempt"},
		{prefix: "internal/broker", label: "broker"},
		{prefix: "internal/daemon", label: "daemon"},
	}
}

func matchPureService(relativeDir string) (pureServiceRule, bool) {
	for _, rule := range pureServiceLayers() {
		if isUnderPath(relativeDir, rule.prefix) {
			return rule, true
		}
	}
	return pureServiceRule{}, false
}

func repoRelativePaths(mod module, dir, fullPath string) (repoDir, repoFile string, err error) {
	relativeDir, err := filepath.Rel(mod.root, dir)
	if err != nil {
		return "", "", err
	}
	relativeDir = filepath.ToSlash(relativeDir)
	if relativeDir == "." {
		relativeDir = ""
	}
	relativeFile, err := filepath.Rel(mod.root, fullPath)
	if err != nil {
		return "", "", err
	}
	return joinRepoPath(mod.prefix, relativeDir), joinRepoPath(mod.prefix, filepath.ToSlash(relativeFile)), nil
}

func fileDiagnostics(
	module module, context build.Context, goos, path string, entry fs.DirEntry,
) ([]diagnostic, error) {
	if !strings.HasSuffix(entry.Name(), ".go") {
		return nil, nil
	}
	dir := filepath.Dir(path)
	repoDir, repoFile, err := repoRelativePaths(module, dir, path)
	if err != nil {
		return nil, err
	}
	if layout := verifiedLayoutDiagnostics(module, repoDir, repoFile); len(layout) > 0 {
		return layout, nil
	}
	isWitness, policyItems, err := witnessPolicyDiagnostics(module, repoFile, path)
	if err != nil || len(policyItems) > 0 {
		return policyItems, err
	}
	if isUnderPath(repoDir, verifiedRootDir) {
		return parseAndCheckFile(module, goos, repoDir, repoFile, path, isWitness), nil
	}
	matched, err := context.MatchFile(dir, entry.Name())
	if err != nil || !matched {
		return nil, err
	}
	return parseAndCheckFile(module, goos, repoDir, repoFile, path, isWitness), nil
}

func parseAndCheckFile(
	module module, goos, repoDir, repoFile, path string, isWitness bool,
) []diagnostic {
	layerOne := isUnderPath(repoDir, "internal/core/l1")
	_, pureService := matchPureService(repoDir)
	verified := isUnderPath(repoDir, verifiedRootDir)
	mode := parser.ImportsOnly
	if layerOne || pureService || isWitness || verified {
		mode = parser.ParseComments | parser.SkipObjectResolution
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, mode)
	if err != nil {
		return []diagnostic{{file: repoFile, rule: "parse", detail: err.Error()}}
	}
	var items []diagnostic
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || externalSchemaSelfImport(module, repoDir, repoFile, file.Name.Name, importPath) {
			continue
		}
		items = append(items, importDiagnostics(module, goos, repoDir, repoFile, importPath, isWitness)...)
	}
	return append(items, astDiagnosticsWithWitness(module, repoDir, repoFile, file, isWitness)...)
}

func astDiagnosticsWithWitness(
	module module, relativeDir, relativeFile string, file *ast.File, isWitness bool,
) []diagnostic {
	var items []diagnostic
	if isWitness {
		items = append(items, witnessHostExemptionDiagnostics(relativeFile, file)...)
	}
	if isUnderPath(relativeDir, verifiedRootDir) {
		items = append(items, verifiedOSDiagnostics(relativeFile, file)...)
	}
	if isUnderPath(relativeDir, "internal/core/l1") {
		return append(items, layerOneDiagnostics(relativeFile, file, isWitness)...)
	}
	if rule, ok := matchPureService(relativeDir); ok {
		return append(items, pureServiceDiagnostics(module, relativeFile, rule.label, file)...)
	}
	return items
}

func externalSchemaSelfImport(module module, directory, filename, packageName, importPath string) bool {
	return directory == "internal/schemas" && strings.HasSuffix(filename, "_test.go") &&
		packageName == "schemas_test" && importPath == module.path+"/internal/schemas"
}

func importDiagnostics(
	module module, goos, relativeDir, relativeFile, importPath string, isWitness bool,
) []diagnostic {
	items := testutilImportDiagnostics(module, relativeDir, relativeFile, importPath)
	internal := isUnderImport(importPath, module.path+"/internal")
	testutilImport := isUnderImport(importPath, module.path+"/internal/testutil")
	isTestFile := strings.HasSuffix(relativeFile, "_test.go")
	switch {
	case isUnderPath(relativeDir, "internal/leaf") && internal:
		items = append(items, diagnostic{
			relativeFile, "leaf", "leaf packages import no internal package: " + importPath,
		})
	case isUnderPath(relativeDir, "internal/schemas") && internal &&
		!isUnderImport(importPath, module.path+"/internal/leaf") &&
		(!isTestFile || !testutilImport):
		items = append(items, diagnostic{
			relativeFile, "schemas", "schemas may import only internal/leaf: " + importPath,
		})
	}
	if isUnderPath(relativeDir, "internal/core/l0") {
		if isUnderImport(importPath, module.path+"/internal/core/l1") {
			items = append(items, diagnostic{relativeFile, "l0-layer", "Layer 0 imports Layer 1: " + importPath})
		}
		if isIO(importPath) {
			items = append(items, diagnostic{relativeFile, "l0-io", "Layer 0 imports I/O package: " + importPath})
		}
		if isUnderImport(importPath, module.path+"/internal/platform") {
			items = append(items, diagnostic{
				relativeFile, "l0-platform", "Layer 0 imports the platform: " + importPath,
			})
		}
	}
	items = append(items, runtimeBoundaryDiagnostics(goos, relativeDir, relativeFile, importPath, isWitness)...)
	return append(items, verifiedImportDiagnostics(module, relativeDir, relativeFile, importPath)...)
}

func testutilImportDiagnostics(module module, relativeDir, relativeFile, importPath string) []diagnostic {
	internal := isUnderImport(importPath, module.path+"/internal")
	testutilImport := isUnderImport(importPath, module.path+"/internal/testutil")
	isTestFile := strings.HasSuffix(relativeFile, "_test.go")
	if isUnderPath(relativeDir, "internal/testutil") {
		if isIO(importPath) || (internal && (!isTestFile || !testutilImport)) {
			return []diagnostic{{
				relativeFile, "testutil", "internal/testutil imports only non-I/O stdlib packages: " + importPath,
			}}
		}
		return nil
	}
	if testutilImport && !isTestFile {
		return []diagnostic{{
			relativeFile, "testutil-production", "production code must not import internal/testutil: " + importPath,
		}}
	}
	return nil
}

func runtimeBoundaryDiagnostics(goos, relativeDir, relativeFile, importPath string, isWitness bool) []diagnostic {
	var items []diagnostic
	if importPath == "C" && !isUnderPath(relativeDir, "cmd/exaix_native") {
		items = append(items, diagnostic{relativeFile, "cgo", `import "C" is allowed only under cmd/exaix_native`})
	}
	if isSQLiteDriver(importPath) && !sqliteDriverAllowed(relativeDir, relativeFile, isWitness) {
		items = append(items, diagnostic{
			relativeFile, "sqlite-driver",
			"the SQLite driver is allowed only in journalstore, configstore, memorystore, sqlitefile, sqlitequal " +
				"and cmd/exaix tests: " + importPath,
		})
	}
	if isHTTPImport(importPath) && !httpEgressAllowed(relativeDir, relativeFile, isWitness) {
		items = append(items, diagnostic{
			relativeFile, "http-egress",
			"runtime net/http imports are allowed only in internal/platform/egress: " + importPath,
		})
	}
	if isTokenizerImport(importPath) && !isUnderPath(relativeDir, "internal/platform/tokenizer") {
		items = append(items, diagnostic{
			relativeFile, "tokenizer-module",
			"github.com/tiktoken-go/tokenizer is allowed only in internal/platform/tokenizer: " + importPath,
		})
	}
	if isLandlockImport(importPath) && !isUnderPath(relativeDir, "internal/platform/workerconfine") {
		items = append(items, diagnostic{
			relativeFile, "landlock-module",
			"github.com/landlock-lsm/go-landlock is allowed only in internal/platform/workerconfine: " + importPath,
		})
	}
	if isDBusImport(importPath) && !dbusImportAllowed(goos, relativeDir) {
		items = append(items, diagnostic{
			relativeFile, "dbus-keychain",
			"github.com/godbus/dbus/v5 is allowed only in the Linux internal/platform/credential adapter: " +
				importPath,
		})
	}
	return items
}

func isTokenizerImport(importPath string) bool {
	const bpeModulePath = "github.com/tiktoken-go/tokenizer"
	return importPath == bpeModulePath || strings.HasPrefix(importPath, bpeModulePath+"/")
}

func isLandlockImport(importPath string) bool {
	const landlockModulePath = "github.com/landlock-lsm/go-landlock"
	return importPath == landlockModulePath || strings.HasPrefix(importPath, landlockModulePath+"/")
}

func isDBusImport(importPath string) bool {
	return importPath == "github.com/godbus/dbus/v5" || strings.HasPrefix(importPath, "github.com/godbus/dbus/v5/")
}

func dbusImportAllowed(goos, directory string) bool {
	return goos == goosLinux && isUnderPath(directory, "internal/platform/credential")
}

func isHTTPImport(importPath string) bool {
	return importPath == "net/http" || strings.HasPrefix(importPath, "net/http/")
}

func httpEgressAllowed(directory, filename string, isWitness bool) bool {
	return isUnderPath(directory, "internal/platform/egress") ||
		isUnderPath(directory, "tools") ||
		(!isWitness && strings.HasSuffix(filename, "_test.go"))
}

func isSQLiteDriver(importPath string) bool {
	return importPath == "modernc.org/sqlite" || strings.HasPrefix(importPath, "modernc.org/sqlite/")
}

// sqliteDriverAllowed permits the driver in the SQLite stores, shared file rules,
// qualification tool and cmd/exaix test setup.
func sqliteDriverAllowed(directory, filename string, isWitness bool) bool {
	for _, allowed := range []string{
		"internal/platform/journalstore",
		"internal/platform/configstore",
		"internal/platform/memorystore",
		"internal/platform/sqlitefile",
		"tools/sqlitequal",
	} {
		if isUnderPath(directory, allowed) {
			return true
		}
	}
	return !isWitness && directory == "cmd/exaix" && strings.HasSuffix(filename, "_test.go")
}

func verifiedLayoutDiagnostics(module module, relativeDir, relativeFile string) []diagnostic {
	if relativeDir == verifiedRootDir {
		return []diagnostic{{
			relativeFile, ruleVerifiedUnchecked,
			"a Go file is not allowed directly in internal/verified",
		}}
	}
	if !isUnderPath(relativeDir, verifiedRootDir) {
		return nil
	}
	rest := strings.TrimPrefix(relativeDir, verifiedRootDir+"/")
	component, _, _ := strings.Cut(rest, "/")
	if component == "" {
		return []diagnostic{{
			relativeFile, ruleVerifiedUnchecked,
			"a Go file is not allowed directly in internal/verified",
		}}
	}
	if strings.HasPrefix(component, ".") {
		return []diagnostic{{
			relativeFile, ruleVerifiedUnchecked,
			"internal/verified/" + component + " has a dot-prefixed component name",
		}}
	}
	dafnyDir := filepath.Join(module.root, "internal", "verified", component, "dafny")
	if info, err := os.Stat(dafnyDir); err != nil || !info.IsDir() {
		return []diagnostic{{
			relativeFile, ruleVerifiedUnchecked,
			"internal/verified/" + component + " has no dafny folder",
		}}
	}
	return nil
}

func verifiedImportDiagnostics(
	module module, relativeDir, relativeFile, importPath string,
) []diagnostic {
	if isUnderPath(relativeDir, verifiedRootDir) {
		if verifiedImportAllowed(module, relativeDir, importPath) {
			return nil
		}
		rule := ruleVerifiedImport
		detail := "internal/verified imports a package outside its allowed set: " + importPath
		if isHostImport(importPath) {
			rule = ruleVerifiedHost
			detail = "internal/verified imports host package: " + importPath
		}
		return []diagnostic{{relativeFile, rule, detail}}
	}
	if (isVerifiedImport(module, importPath) || isDafnyRuntimeImport(importPath)) &&
		!verifiedAdapterAllowed(relativeFile) {
		return []diagnostic{{
			relativeFile, ruleVerifiedAdapter,
			"only allowlisted l0 adapters may import internal/verified or the Dafny runtime: " + importPath,
		}}
	}
	return nil
}

func verifiedImportAllowed(module module, relativeDir, importPath string) bool {
	if importPath == "os" {
		return true
	}
	if isHostImport(importPath) {
		return false
	}
	if isDafnyRuntimeImport(importPath) || sameVerifiedComponentImport(module, relativeDir, importPath) {
		return true
	}
	return isStandardLibraryImport(importPath)
}

func sameVerifiedComponentImport(module module, relativeDir, importPath string) bool {
	rest, ok := strings.CutPrefix(relativeDir, verifiedRootDir+"/")
	if !ok {
		return false
	}
	component, _, _ := strings.Cut(rest, "/")
	if component == "" {
		return false
	}
	return isUnderImport(importPath, module.path+"/"+verifiedRootDir+"/"+component)
}

func isStandardLibraryImport(importPath string) bool {
	first, _, _ := strings.Cut(importPath, "/")
	return first != "" && !strings.Contains(first, ".")
}

func isVerifiedImport(module module, importPath string) bool {
	return isUnderImport(importPath, module.path+"/"+verifiedRootDir)
}

func isDafnyRuntimeImport(importPath string) bool {
	return importPath == dafnyRuntimeModule || strings.HasPrefix(importPath, dafnyRuntimeModule+"/")
}

func verifiedAdapterAllowed(relativeFile string) bool {
	return slices.Contains(verifiedAdapterFiles(), relativeFile)
}

func verifiedOSDiagnostics(relativeFile string, file *ast.File) []diagnostic {
	aliases, items := verifiedOSAliases(relativeFile, file)
	if len(aliases) == 0 {
		return items
	}
	allowed := verifiedOSAllowedSelectors(file, aliases)
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok || allowed[selector] {
			return true
		}
		if problem := verifiedOSSelectorProblem(selector, aliases); problem != "" {
			items = append(items, diagnostic{relativeFile, ruleVerifiedOS, problem})
		}
		return true
	})
	return items
}

func verifiedOSAliases(relativeFile string, file *ast.File) (map[string]bool, []diagnostic) {
	aliases := map[string]bool{}
	var items []diagnostic
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || importPath != "os" {
			continue
		}
		if spec.Name == nil {
			aliases["os"] = true
			continue
		}
		switch spec.Name.Name {
		case ".":
			items = append(items, diagnostic{
				relativeFile, ruleVerifiedOS, "internal/verified uses a dot import of os",
			})
		case "_":
		default:
			aliases[spec.Name.Name] = true
		}
	}
	return aliases, items
}

func verifiedOSAllowedSelectors(file *ast.File, aliases map[string]bool) map[*ast.SelectorExpr]bool {
	allowed := map[*ast.SelectorExpr]bool{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.VAR {
			continue
		}
		for _, spec := range gen.Specs {
			valueSpec, ok := spec.(*ast.ValueSpec)
			if !ok || valueSpec.Type != nil || len(valueSpec.Names) != 1 ||
				valueSpec.Names[0].Name != "_" || len(valueSpec.Values) != 1 {
				continue
			}
			if selector := osArgsSelector(valueSpec.Values[0], aliases); selector != nil {
				allowed[selector] = true
			}
		}
	}
	return allowed
}

func osArgsSelector(expr ast.Expr, aliases map[string]bool) *ast.SelectorExpr {
	selector, ok := expr.(*ast.SelectorExpr)
	if !ok || selector.Sel.Name != "Args" {
		return nil
	}
	ident, ok := selector.X.(*ast.Ident)
	if !ok || !aliases[ident.Name] {
		return nil
	}
	return selector
}

func verifiedOSSelectorProblem(selector *ast.SelectorExpr, aliases map[string]bool) string {
	ident, ok := selector.X.(*ast.Ident)
	if !ok || !aliases[ident.Name] {
		return ""
	}
	return "internal/verified references os." + selector.Sel.Name
}

func isUnderPath(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func isUnderImport(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func isIO(path string) bool {
	switch path {
	case "os", "net", "os/exec", "syscall":
		return true
	default:
		return false
	}
}

const (
	hostTestDirective = "//layercheck:host-test"
	timePackage       = "time"
)

// wallClockFunctions read the wall clock or wait on it. Typed time values and time arithmetic stay allowed.
func wallClockFunctions() map[string]bool {
	return map[string]bool{
		"Now": true, "Since": true, "Until": true, "Sleep": true, "After": true,
		"AfterFunc": true, "Tick": true, "NewTimer": true, "NewTicker": true,
	}
}

// pureNetPackages are net subpackages that parse values and open no connection.
func pureNetPackages() map[string]bool {
	return map[string]bool{"net/url": true, "net/netip": true, "net/mail": true}
}

func isHostImport(path string) bool {
	switch path {
	case "os", "net", "syscall", "io/ioutil", "plugin":
		return true
	}
	if strings.HasPrefix(path, "os/") || strings.HasPrefix(path, "syscall/") {
		return true
	}
	return strings.HasPrefix(path, "net/") && !pureNetPackages()[path]
}

// layerOneDiagnostics checks one Layer 1 file for host imports and wall-clock use.
// Only an ordinary test file that states a reason with the host-test directive may use either.
func layerOneDiagnostics(relativeFile string, file *ast.File, isWitness bool) []diagnostic {
	var items []diagnostic
	if !isWitness {
		exempt, exemptItems := layerOneHostExemption(relativeFile, file)
		items = append(items, exemptItems...)
		if exempt {
			return items
		}
	}
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err == nil && isHostImport(importPath) {
			items = append(items, diagnostic{relativeFile, "l1-host", "Layer 1 imports host package: " + importPath})
		}
	}
	return append(items, clockDiagnostics(relativeFile, "l1-clock", "Layer 1", file)...)
}

func layerOneHostExemption(relativeFile string, file *ast.File) (exempt bool, items []diagnostic) {
	for _, group := range file.Comments {
		for _, comment := range group.List {
			reason, found := strings.CutPrefix(comment.Text, hostTestDirective)
			if !found {
				continue
			}
			switch {
			case !strings.HasSuffix(relativeFile, "_test.go"):
				items = append(items, diagnostic{
					relativeFile, "l1-exemption", "only a test file may carry a host exemption",
				})
			case strings.TrimSpace(reason) == "":
				items = append(items, diagnostic{
					relativeFile, "l1-exemption", "the host-test exemption needs a reason",
				})
			default:
				exempt = true
			}
		}
	}
	return exempt, items
}

func pureServiceDiagnostics(module module, relativeFile, label string, file *ast.File) []diagnostic {
	var items []diagnostic
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil {
			continue
		}
		if isHostImport(importPath) {
			items = append(items, diagnostic{
				relativeFile, label + "-host", label + " imports host package: " + importPath,
			})
		}
		if isUnderImport(importPath, module.path+"/internal/platform") {
			items = append(items, diagnostic{
				relativeFile, label + "-platform", label + " imports the platform: " + importPath,
			})
		}
	}
	return append(items, clockDiagnostics(relativeFile, label+"-clock", label, file)...)
}

func clockDiagnostics(relativeFile, rule, label string, file *ast.File) []diagnostic {
	aliases := map[string]bool{}
	var items []diagnostic
	for _, spec := range file.Imports {
		importPath, err := strconv.Unquote(spec.Path.Value)
		if err != nil || importPath != timePackage {
			continue
		}
		switch {
		case spec.Name == nil:
			aliases[timePackage] = true
		case spec.Name.Name == ".":
			items = append(items, diagnostic{relativeFile, rule, label + " uses a dot import of time"})
		case spec.Name.Name != "_":
			aliases[spec.Name.Name] = true
		}
	}
	if len(aliases) == 0 {
		return items
	}
	clock := wallClockFunctions()
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if ident, ok := selector.X.(*ast.Ident); ok && aliases[ident.Name] && clock[selector.Sel.Name] {
			items = append(items, diagnostic{
				relativeFile, rule, label + " reads the wall clock: time." + selector.Sel.Name,
			})
		}
		return true
	})
	return items
}
