// Command layercheck enforces cross-OS build-tag rules, the cgo ban, and test-file
// host/wall-clock boundaries that golangci-lint does not check on a single host.
//
// Boundary: tool. It parses the Go source files of the module and writes nothing.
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
	"sort"
	"strconv"
	"strings"
)

const (
	exitFailure       = 1
	goosLinux         = "linux"
	hostTestDirective = "//layercheck:host-test"
	timePackage       = "time"
)

type module struct {
	root string
	path string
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

type pureServiceRule struct {
	prefix string
	label  string
}

func targets() []target {
	return []target{
		{goosLinux, "amd64"},
		{goosLinux, "arm64"},
		{"darwin", "arm64"},
		{"windows", "amd64"},
	}
}

func pureServiceLayers() []pureServiceRule {
	return []pureServiceRule{
		{prefix: "internal/attempt", label: "attempt"},
		{prefix: "internal/broker", label: "broker"},
		{prefix: "internal/daemon", label: "daemon"},
		{prefix: "internal/harness", label: "harness"},
		{prefix: "internal/ingress", label: "ingress"},
	}
}

func main() {
	if len(os.Args) > 1 {
		fail(fmt.Errorf("unexpected arguments: %v", os.Args[1:]))
	}
	root, err := repoRoot()
	if err != nil {
		fail(err)
	}
	mod, err := loadModule(root)
	if err != nil {
		fail(err)
	}
	items := collectDiagnostics(mod)
	if len(items) == 0 {
		fmt.Println("layercheck: ok")
		return
	}
	for _, item := range items {
		fmt.Printf("%s: %s: %s\n", item.file, item.rule, item.detail)
	}
	os.Exit(exitFailure)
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

func loadModule(root string) (module, error) {
	// #nosec G304 -- The module path is under the repository root.
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return module{}, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if rest, found := strings.CutPrefix(strings.TrimSpace(line), "module "); found {
			return module{root: root, path: strings.TrimSpace(rest)}, nil
		}
	}
	return module{}, errors.New("module path missing in go.mod")
}

func collectDiagnostics(mod module) []diagnostic {
	found := map[string]diagnostic{}
	for _, tgt := range targets() {
		for _, item := range moduleDiagnostics(mod, tgt) {
			found[item.file+"\x00"+item.rule+"\x00"+item.detail] = item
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

func moduleDiagnostics(mod module, tgt target) []diagnostic {
	ctx := build.Default
	ctx.GOOS = tgt.goos
	ctx.GOARCH = tgt.goarch
	ctx.CgoEnabled = true
	var items []diagnostic
	err := filepath.WalkDir(mod.root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return skipModuleDir(mod.root, path, entry.Name())
		}
		if !strings.HasSuffix(entry.Name(), ".go") {
			return nil
		}
		found, fileErr := fileDiagnostics(mod, ctx, tgt.goos, path, entry.Name())
		items = append(items, found...)
		return fileErr
	})
	if err != nil {
		items = append(items, diagnostic{file: ".", rule: "walk", detail: err.Error()})
	}
	return items
}

func skipModuleDir(root, path, name string) error {
	switch name {
	case ".git", "vendor", "testdata", ".build":
		return filepath.SkipDir
	}
	if path != root {
		if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
			return filepath.SkipDir
		}
	}
	return nil
}

func fileDiagnostics(mod module, ctx build.Context, goos, path, name string) ([]diagnostic, error) {
	dir := filepath.Dir(path)
	matched, err := ctx.MatchFile(dir, name)
	if err != nil || !matched {
		return nil, err
	}
	relDir, err := filepath.Rel(mod.root, dir)
	if err != nil {
		return nil, err
	}
	relFile, err := filepath.Rel(mod.root, path)
	if err != nil {
		return nil, err
	}
	repoDir := filepath.ToSlash(relDir)
	if repoDir == "." {
		repoDir = ""
	}
	return parseAndCheckFile(mod, goos, repoDir, filepath.ToSlash(relFile), path), nil
}

func parseAndCheckFile(mod module, goos, repoDir, repoFile, path string) []diagnostic {
	layerOne := isUnderPath(repoDir, "internal/core/l1")
	pureRule, pureService := matchPureService(repoDir)
	mode := parser.ImportsOnly
	if layerOne || pureService {
		mode = parser.ParseComments | parser.SkipObjectResolution
	}
	file, err := parser.ParseFile(token.NewFileSet(), path, nil, mode)
	if err != nil {
		return []diagnostic{{file: repoFile, rule: "parse", detail: err.Error()}}
	}
	var items []diagnostic
	for _, spec := range file.Imports {
		importPath, unquoteErr := strconv.Unquote(spec.Path.Value)
		if unquoteErr != nil {
			continue
		}
		if importPath == "C" {
			items = append(items, diagnostic{repoFile, "cgo", `import "C" is forbidden`})
		}
		if isDBusImport(importPath) && (goos != goosLinux || !isUnderPath(repoDir, "internal/platform/credential")) {
			items = append(items, diagnostic{
				repoFile, "dbus-keychain",
				"github.com/godbus/dbus/v5 is allowed only in the Linux internal/platform/credential adapter: " +
					importPath,
			})
		}
	}
	if layerOne {
		return append(items, layerOneDiagnostics(repoFile, file)...)
	}
	if pureService {
		return append(items, pureServiceDiagnostics(mod, repoFile, pureRule.label, file)...)
	}
	return items
}

func matchPureService(relativeDir string) (pureServiceRule, bool) {
	for _, rule := range pureServiceLayers() {
		if isUnderPath(relativeDir, rule.prefix) {
			return rule, true
		}
	}
	return pureServiceRule{}, false
}

func isUnderPath(path, prefix string) bool {
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}

func isDBusImport(importPath string) bool {
	return importPath == "github.com/godbus/dbus/v5" || strings.HasPrefix(importPath, "github.com/godbus/dbus/v5/")
}

func isHostImport(path string) bool {
	switch path {
	case "os", "net", "syscall", "io/ioutil", "plugin":
		return true
	case "net/url", "net/netip", "net/mail":
		return false
	}
	return strings.HasPrefix(path, "os/") || strings.HasPrefix(path, "syscall/") || strings.HasPrefix(path, "net/")
}

func layerOneDiagnostics(relativeFile string, file *ast.File) []diagnostic {
	var items []diagnostic
	exempt, exemptItems := layerOneHostExemption(relativeFile, file)
	items = append(items, exemptItems...)
	if exempt {
		return items
	}
	for _, spec := range file.Imports {
		if importPath, err := strconv.Unquote(spec.Path.Value); err == nil && isHostImport(importPath) {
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

func pureServiceDiagnostics(mod module, relativeFile, label string, file *ast.File) []diagnostic {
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
		if isUnderPath(importPath, mod.path+"/internal/platform") {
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
	wallClock := map[string]bool{
		"Now": true, "Since": true, "Until": true, "Sleep": true, "After": true,
		"AfterFunc": true, "Tick": true, "NewTimer": true, "NewTicker": true,
	}
	ast.Inspect(file, func(node ast.Node) bool {
		selector, ok := node.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		if ident, ok := selector.X.(*ast.Ident); ok && aliases[ident.Name] && wallClock[selector.Sel.Name] {
			items = append(items, diagnostic{
				relativeFile, rule, label + " reads the wall clock: time." + selector.Sel.Name,
			})
		}
		return true
	})
	return items
}
