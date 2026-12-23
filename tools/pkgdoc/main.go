// Command pkgdoc checks that every Go package states its purpose and its boundary in one package comment.
//
// Boundary: tool. It reads Go source files under the working directory and writes nothing.
package main

import (
	"fmt"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
)

const (
	exitFailure      = 1
	minPurposeWords  = 5
	minBoundaryWords = 4
	boundaryPrefix   = "Boundary:"
	witnessPart      = "_planwitness"
	witnessTag       = "planwitness"
)

// layerRule maps a directory tree to the layer label that its package comments must claim.
type layerRule struct {
	prefix string
	label  string
}

// layers lists the trees of docs/layout.md. The first matching rule wins.
func layers() []layerRule {
	return []layerRule{
		{"internal/leaf", "leaf"},
		{"internal/schemas", "schemas"},
		{"internal/core/l0", "layer 0"},
		{"internal/core/l1", "layer 1"},
		{"internal/attempt", "attempt"},
		{"internal/broker", "broker"},
		{"internal/daemon", "daemon"},
		{"internal/platform", "platform"},
		{"internal/testutil", "test utility"},
		{"sdk", "public"},
		{"runtime", "public"},
		{"cmd", "command"},
		{"tools", "tool"},
		{"editionstub", "edition stub"},
	}
}

type sourceFile struct {
	name    string
	pkg     string
	comment string
}

func main() {
	root := "."
	if len(os.Args) > 1 {
		root = os.Args[1]
	}
	problems, count, err := check(root)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	if len(problems) > 0 {
		for _, problem := range problems {
			fmt.Fprintln(os.Stderr, problem)
		}
		os.Exit(exitFailure)
	}
	fmt.Printf("pkgdoc: ok (%d packages)\n", count)
}

// check returns one problem per violation and the number of packages that it inspected.
func check(root string) (problems []string, count int, err error) {
	packages, err := collect(root)
	if err != nil {
		return nil, 0, err
	}
	directories := make([]string, 0, len(packages))
	for directory := range packages {
		directories = append(directories, directory)
	}
	sort.Strings(directories)
	for _, directory := range directories {
		problems = append(problems, checkPackage(directory, packages[directory])...)
	}
	return problems, len(directories), nil
}

// collect parses the package clause and comment of every non-test Go file, grouped by directory.
func collect(root string) (map[string][]sourceFile, error) {
	packages := map[string][]sourceFile{}
	fset := token.NewFileSet()
	// #nosec G703 -- The root is the working directory or an argument of a developer-run tool.
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, walkErr error) error {
		return collectSourceFile(root, path, entry, walkErr, fset, packages)
	})
	return packages, err
}

func collectSourceFile(
	root, filePath string, entry fs.DirEntry, walkErr error, fset *token.FileSet, packages map[string][]sourceFile,
) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() {
		if shouldSkipDirectory(root, filePath, entry.Name()) {
			return filepath.SkipDir
		}
		return nil
	}
	if !strings.HasSuffix(filePath, ".go") || strings.HasSuffix(filePath, "_test.go") {
		return nil
	}
	relativeFile, err := filepath.Rel(root, filePath)
	if err != nil {
		return err
	}
	if isVerifiedPath(filepath.ToSlash(relativeFile)) {
		return nil
	}
	skip, skipErr := isPlanwitnessGoFile(filePath)
	if skipErr != nil || skip {
		return skipErr
	}
	file, err := parseFile(fset, filePath)
	if err != nil {
		return err
	}
	directory := filepath.ToSlash(filepath.Dir(relativeFile))
	packages[directory] = append(packages[directory], file)
	return nil
}

func shouldSkipDirectory(root, filePath, name string) bool {
	if filePath == root {
		return false
	}
	if skipDirectory(name) {
		return true
	}
	relative, err := filepath.Rel(root, filePath)
	return err == nil && isVerifiedPath(filepath.ToSlash(relative))
}

func skipDirectory(name string) bool {
	return strings.HasPrefix(name, ".") || name == "testdata" || name == "vendor"
}

func isVerifiedPath(path string) bool {
	return path == "internal/verified" || strings.HasPrefix(path, "internal/verified/")
}

func isPlanwitnessGoFile(filePath string) (bool, error) {
	if strings.Contains(filepath.Base(filePath), witnessPart) {
		return true, nil
	}
	// #nosec G304 G703 -- filePath comes from walking the developer working tree.
	data, err := os.ReadFile(filePath)
	if err != nil {
		return false, err
	}
	inBlock := false
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if !inBlock && (constraint.IsGoBuild(line) || constraint.IsPlusBuild(line)) &&
			hasWitnessTag(line) {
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

func hasWitnessTag(line string) bool {
	text := line
	if expr, err := constraint.Parse(line); err == nil {
		text = expr.String()
	}
	parts := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return slices.Contains(parts, witnessTag)
}

func parseFile(fset *token.FileSet, path string) (sourceFile, error) {
	// #nosec G703 -- The path comes from walking the working tree.
	parsed, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.PackageClauseOnly)
	if err != nil {
		return sourceFile{}, err
	}
	file := sourceFile{name: filepath.Base(path), pkg: parsed.Name.Name}
	if parsed.Doc != nil {
		file.comment = parsed.Doc.Text()
	}
	return file, nil
}

func checkPackage(directory string, files []sourceFile) []string {
	var documented []sourceFile
	for _, file := range files {
		if file.comment != "" {
			documented = append(documented, file)
		}
	}
	switch len(documented) {
	case 0:
		return []string{directory + ": missing package comment"}
	case 1:
	default:
		names := make([]string, len(documented))
		for i, file := range documented {
			names[i] = file.name
		}
		return []string{fmt.Sprintf("%s: package comment in several files: %s", directory, strings.Join(names, ", "))}
	}
	paragraphs := strings.Split(strings.TrimSpace(documented[0].comment), "\n\n")
	problems := checkPurpose(directory, documented[0].pkg, paragraphs[0])
	return append(problems, checkBoundary(directory, paragraphs[1:])...)
}

func checkPurpose(directory, pkg, first string) []string {
	want := "Package " + pkg
	if pkg == "main" {
		want = "Command " + filepath.Base(directory)
	}
	sentence := firstSentence(first)
	if !strings.HasPrefix(sentence, want+" ") || len(strings.Fields(sentence)) < minPurposeWords {
		return []string{fmt.Sprintf(
			"%s: purpose sentence must start with %q and have at least %d words",
			directory, want+" ...", minPurposeWords)}
	}
	return nil
}

func checkBoundary(directory string, paragraphs []string) []string {
	label := layerOf(directory)
	if label == "" {
		return []string{directory + ": no layer for this directory: add it to the layer table and docs/layout.md"}
	}
	for _, paragraph := range paragraphs {
		if !strings.HasPrefix(paragraph, boundaryPrefix) {
			continue
		}
		claimed, sentence, _ := strings.Cut(strings.TrimSpace(strings.TrimPrefix(paragraph, boundaryPrefix)), ".")
		if strings.TrimSpace(claimed) != label {
			return []string{fmt.Sprintf("%s: boundary layer %q does not match layer %q of this directory",
				directory, strings.TrimSpace(claimed), label)}
		}
		if len(strings.Fields(sentence)) < minBoundaryWords {
			return []string{fmt.Sprintf("%s: boundary sentence needs at least %d words", directory, minBoundaryWords)}
		}
		return nil
	}
	return []string{fmt.Sprintf("%s: boundary missing: add a paragraph that starts with %q and the layer %q",
		directory, boundaryPrefix, label)}
}

// firstSentence returns the text up to the first full stop, with whitespace collapsed.
func firstSentence(paragraph string) string {
	flat := strings.Join(strings.Fields(paragraph), " ")
	if before, _, found := strings.Cut(flat, ". "); found {
		return before + "."
	}
	return flat
}

func layerOf(directory string) string {
	for _, rule := range layers() {
		if directory == rule.prefix || strings.HasPrefix(directory, rule.prefix+"/") {
			return rule.label
		}
	}
	return ""
}
