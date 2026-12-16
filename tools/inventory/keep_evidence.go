package main

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// fixtureDirName holds passive input that the go tool ignores, so it declares nothing.
const (
	fixtureDirName      = "testdata"
	planwitnessFilePart = "_planwitness"
	planwitnessBuildTag = "planwitness"
)

// isPlanwitnessFile reports whether filePath is named *_planwitness*.go or carries a pre-package
// build constraint referencing planwitness.
func isPlanwitnessFile(filePath string) (bool, error) {
	if strings.Contains(filepath.Base(filePath), planwitnessFilePart) {
		return true, nil
	}
	// #nosec G304 -- filePath comes from walking repository source or test directories.
	data, err := os.ReadFile(filePath)
	if err != nil {
		return false, err
	}
	inBlock := false
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if !inBlock && (constraint.IsGoBuild(line) || constraint.IsPlusBuild(line)) &&
			lineHasPlanwitness(line) {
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

func lineHasPlanwitness(line string) bool {
	text := line
	if expr, err := constraint.Parse(line); err == nil {
		text = expr.String()
	}
	tokens := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return slices.Contains(tokens, planwitnessBuildTag)
}

// productionDirs hold the Go code that can implement a kept value or table.
func productionDirs() []string { return []string{"internal", "cmd"} }

// goStringLiterals returns every string literal of the non-test Go files of the production directories.
func goStringLiterals(root string) (map[string]bool, error) {
	literals := map[string]bool{}
	files := token.NewFileSet()
	for _, dir := range productionDirs() {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			return collectProductionLiterals(files, path, entry, walkErr, literals)
		})
		if err != nil {
			return nil, err
		}
	}
	return literals, nil
}

func collectProductionLiterals(
	files *token.FileSet, filePath string, entry fs.DirEntry, walkErr error, literals map[string]bool,
) error {
	if walkErr != nil {
		return walkErr
	}
	if entry.IsDir() && entry.Name() == fixtureDirName {
		return filepath.SkipDir
	}
	if entry.IsDir() || !strings.HasSuffix(filePath, ".go") || strings.HasSuffix(filePath, "_test.go") {
		return nil
	}
	skip, skipErr := isPlanwitnessFile(filePath)
	if skipErr != nil || skip {
		return skipErr
	}
	return addLiterals(files, filePath, literals)
}

func addLiterals(files *token.FileSet, path string, literals map[string]bool) error {
	file, err := parser.ParseFile(files, path, nil, parser.SkipObjectResolution)
	if err != nil {
		return err
	}
	ast.Inspect(file, func(node ast.Node) bool {
		literal, ok := node.(*ast.BasicLit)
		if !ok || literal.Kind != token.STRING {
			return true
		}
		if value, unquoteErr := strconv.Unquote(literal.Value); unquoteErr == nil {
			literals[value] = true
		}
		return true
	})
	return nil
}

// missingDeclarations reports each kept name that no production Go string literal declares.
func missingDeclarations(root, label string, kept []string) []string {
	literals, err := goStringLiterals(root)
	if err != nil {
		return []string{fmt.Sprintf("%s: read Go sources: %v", label, err)}
	}
	var problems []string
	for _, name := range kept {
		if !literals[name] {
			problems = append(problems, label+": keep "+name+" has no Go declaration")
		}
	}
	return problems
}

func keptEvents(inv domainEvents) []string {
	var kept []string
	for _, entry := range inv.Entries {
		if entry.Class == classKeep {
			kept = append(kept, entry.Value)
		}
	}
	return kept
}

func keptTables(inv storageTables) []string {
	var kept []string
	for _, entry := range inv.Entries {
		if entry.Class == storageClassKeep {
			kept = append(kept, entry.Table)
		}
	}
	return kept
}
