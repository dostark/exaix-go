package main

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

const (
	testFileSuffix   = "_test.go"
	testPrefix       = "Test"
	testMain         = "TestMain"
	rootModule       = "."
	goModFile        = "go.mod"
	testDataDir      = "testdata"
	vendorDir        = "vendor"
	witnessMarker    = "_planwitness"
	planwitnessIdent = "planwitness"
)

// packageTests names the tests of one package that read a staged document.
type packageTests struct {
	// Module is the module directory relative to the root; "." is the root module.
	Module string
	// Dir is the package directory relative to Module, written as "./<dir>".
	Dir string
	// Tests are the sorted names of the tests that read a staged document.
	Tests []string
	// Whole is set when a reader is not reached by any test, so the whole package runs.
	Whole bool
}

// declaration is one top-level function, variable or constant of a test package.
type declaration struct {
	refs  map[string]bool
	reads bool
}

// selectDocTests finds, in every package under root, the tests that read one of the documents.
// A test reads a document when it, or a function or variable it refers to, holds a string literal
// that names the document's file name.
func selectDocTests(root string, docs []string) ([]packageTests, error) {
	names := make([]string, 0, len(docs))
	for _, doc := range docs {
		names = append(names, path.Base(doc))
	}
	byDir, err := testFilesByDir(root)
	if err != nil {
		return nil, err
	}
	dirs := make([]string, 0, len(byDir))
	for dir := range byDir {
		dirs = append(dirs, dir)
	}
	sort.Strings(dirs)
	var selected []packageTests
	for _, dir := range dirs {
		tests, found, err := selectInPackage(byDir[dir], names)
		if err != nil {
			return nil, err
		}
		if !found {
			continue
		}
		tests.Module, tests.Dir = moduleOf(root, dir)
		selected = append(selected, tests)
	}
	return selected, nil
}

// testFilesByDir maps each package directory to its test files. It skips test data, vendored code
// and hidden directories.
func testFilesByDir(root string) (map[string][]string, error) {
	byDir := map[string][]string{}
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
		return collectTestFile(root, current, entry, walkErr, byDir)
	})
	if err != nil {
		return nil, fmt.Errorf("walk %s: %w", root, err)
	}
	return byDir, nil
}

func collectTestFile(root, current string, entry fs.DirEntry, walkErr error, byDir map[string][]string) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() {
		name := entry.Name()
		if current != root && (name == testDataDir || name == vendorDir || strings.HasPrefix(name, ".")) {
			return filepath.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(current, testFileSuffix) {
		return nil
	}
	skip, err := isPlanwitnessFile(current)
	if err != nil || skip {
		return err
	}
	dir := filepath.Dir(current)
	byDir[dir] = append(byDir[dir], current)
	return nil
}

// selectInPackage returns the tests that reach a reading declaration, or Whole when some reading
// declaration is reached by no test. It reports found = false when nothing in the package reads.
func selectInPackage(files, names []string) (selection packageTests, found bool, err error) {
	decls, candidates, err := parsePackage(files, names)
	if err != nil {
		return packageTests{}, false, err
	}
	readers := map[string]bool{}
	for name, decl := range decls {
		if decl.reads {
			readers[name] = true
		}
	}
	if len(readers) == 0 {
		return packageTests{}, false, nil
	}
	reachedReaders := map[string]bool{}
	for _, test := range candidates {
		hit := false
		for name := range reachable(decls, test) {
			if readers[name] {
				reachedReaders[name] = true
				hit = true
			}
		}
		if hit {
			selection.Tests = append(selection.Tests, test)
		}
	}
	if len(reachedReaders) < len(readers) {
		return packageTests{Whole: true}, true, nil
	}
	sort.Strings(selection.Tests)
	return selection, true, nil
}

func parsePackage(files, names []string) (decls map[string]*declaration, tests []string, err error) {
	fset := token.NewFileSet()
	decls = map[string]*declaration{}
	for _, file := range files {
		skip, skipErr := isPlanwitnessFile(file)
		if skipErr != nil {
			return nil, nil, skipErr
		}
		if skip {
			continue
		}
		fileTests, parseErr := parsePackageFile(fset, file, names, decls)
		if parseErr != nil {
			return nil, nil, parseErr
		}
		tests = append(tests, fileTests...)
	}
	return decls, tests, nil
}

func parsePackageFile(
	fset *token.FileSet, file string, names []string, decls map[string]*declaration,
) ([]string, error) {
	parsed, err := parser.ParseFile(fset, file, nil, 0)
	if err != nil {
		return nil, fmt.Errorf("parse %s: %w", file, err)
	}
	var tests []string
	for _, node := range parsed.Decls {
		switch decl := node.(type) {
		case *ast.FuncDecl:
			merge(decls, decl.Name.Name, decl, names)
			if decl.Recv == nil && strings.HasPrefix(decl.Name.Name, testPrefix) && decl.Name.Name != testMain {
				tests = append(tests, decl.Name.Name)
			}
		case *ast.GenDecl:
			mergeSpecs(decls, decl, names)
		}
	}
	return tests, nil
}

func mergeSpecs(decls map[string]*declaration, decl *ast.GenDecl, names []string) {
	for _, spec := range decl.Specs {
		value, ok := spec.(*ast.ValueSpec)
		if !ok {
			continue
		}
		for _, ident := range value.Names {
			merge(decls, ident.Name, value, names)
		}
	}
}

// merge records the identifiers that node refers to and whether it names a document.
func merge(decls map[string]*declaration, name string, node ast.Node, names []string) {
	decl, ok := decls[name]
	if !ok {
		decl = &declaration{refs: map[string]bool{}}
		decls[name] = decl
	}
	ast.Inspect(node, func(current ast.Node) bool {
		switch value := current.(type) {
		case *ast.Ident:
			decl.refs[value.Name] = true
		case *ast.BasicLit:
			if value.Kind == token.STRING && namesDocument(value.Value, names) {
				decl.reads = true
			}
		}
		return true
	})
}

func namesDocument(literal string, names []string) bool {
	text, err := strconv.Unquote(literal)
	if err != nil {
		return false
	}
	for _, name := range names {
		if text == name || strings.HasSuffix(text, "/"+name) {
			return true
		}
	}
	return false
}

// reachable returns every declaration that start refers to, directly or through others.
func reachable(decls map[string]*declaration, start string) map[string]bool {
	seen := map[string]bool{start: true}
	queue := []string{start}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		decl, ok := decls[current]
		if !ok {
			continue
		}
		for ref := range decl.refs {
			if _, known := decls[ref]; known && !seen[ref] {
				seen[ref] = true
				queue = append(queue, ref)
			}
		}
	}
	return seen
}

// moduleOf returns the module directory of dir relative to root and the package path inside it.
func moduleOf(root, dir string) (module, pkg string) {
	for current := dir; ; current = filepath.Dir(current) {
		if current == root || current == "." || current == string(filepath.Separator) {
			break
		}
		if _, err := os.Stat(filepath.Join(current, goModFile)); err == nil {
			moduleDir, _ := filepath.Rel(root, current)
			inside, _ := filepath.Rel(current, dir)
			return filepath.ToSlash(moduleDir), "./" + filepath.ToSlash(inside)
		}
	}
	inside, _ := filepath.Rel(root, dir)
	return rootModule, "./" + filepath.ToSlash(inside)
}

// testCommands turns the selection into go command arguments, one command per package.
func testCommands(selected []packageTests) [][]string {
	commands := make([][]string, 0, len(selected))
	for _, pkg := range selected {
		var args []string
		if pkg.Module != rootModule {
			args = append(args, "-C", pkg.Module)
		}
		args = append(args, "test", "-count=1")
		if !pkg.Whole {
			args = append(args, "-run", "^("+strings.Join(pkg.Tests, "|")+")$")
		}
		commands = append(commands, append(args, pkg.Dir))
	}
	return commands
}

func isPlanwitnessFile(filePath string) (bool, error) {
	if strings.Contains(filepath.Base(filePath), witnessMarker) {
		return true, nil
	}
	// #nosec G304 -- filePath comes from walking the repository tree.
	data, err := os.ReadFile(filePath)
	if err != nil {
		return false, err
	}
	inBlock := false
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if !inBlock && (constraint.IsGoBuild(line) || constraint.IsPlusBuild(line)) &&
			hasPlanwitnessToken(line) {
			return true, nil
		}
		var stop bool
		inBlock, stop = advancePrePackageComment(line, inBlock)
		if stop {
			return false, nil
		}
	}
	return false, nil
}

func advancePrePackageComment(line string, inBlock bool) (nextInBlock, stop bool) {
	for line != "" {
		if inBlock {
			if index := strings.Index(line, "*/"); index >= 0 {
				inBlock = false
				line = strings.TrimSpace(line[index+2:])
				continue
			}
			return true, false
		}
		if strings.HasPrefix(line, "//") {
			return false, false
		}
		if strings.HasPrefix(line, "/*") {
			inBlock = true
			line = strings.TrimSpace(line[2:])
			continue
		}
		return false, true
	}
	return inBlock, false
}

func hasPlanwitnessToken(line string) bool {
	text := line
	if expr, err := constraint.Parse(line); err == nil {
		text = expr.String()
	}
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return slices.Contains(tokens, planwitnessIdent)
}
