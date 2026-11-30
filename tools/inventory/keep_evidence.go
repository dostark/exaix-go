package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
)

// fixtureDirName holds passive input that the go tool ignores, so it declares nothing.
const fixtureDirName = "testdata"

// productionDirs hold the Go code that can implement a kept value or table.
func productionDirs() []string { return []string{"internal", "cmd"} }

// goStringLiterals returns every string literal of the non-test Go files of the production directories.
func goStringLiterals(root string) (map[string]bool, error) {
	literals := map[string]bool{}
	files := token.NewFileSet()
	for _, dir := range productionDirs() {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if entry.IsDir() && entry.Name() == fixtureDirName {
				return filepath.SkipDir
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			return addLiterals(files, path, literals)
		})
		if err != nil {
			return nil, err
		}
	}
	return literals, nil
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
