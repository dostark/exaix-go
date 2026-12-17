// Command magicvalues reports repeated Go vocabulary literals.
//
// Boundary: tool. It reads Go source files and writes diagnostics.
package main

import (
	"fmt"
	"go/ast"
	"go/build/constraint"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

const (
	exitFailure                = 1
	minPackageOccurrences      = 3
	minCrossPackageOccurrences = 4
	vocabularyPattern          = `^[a-zA-Z][a-zA-Z0-9_.-]{3,}$`
	planwitnessNamePart        = "_planwitness"
	planwitnessTagName         = "planwitness"
)

func main() {
	occurrences, files, err := collectVocabulary()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitFailure)
	}
	if reportVocabulary(occurrences) {
		os.Exit(exitFailure)
	}
	fmt.Printf("magic-values: ok (%d Go source files)\n", files)
}

func collectVocabulary() (positions map[string][]token.Position, files int, walkErr error) {
	positions = make(map[string][]token.Position)
	fset := token.NewFileSet()
	vocabulary := regexp.MustCompile(vocabularyPattern)
	walkErr = filepath.WalkDir(".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return checkDirectory(path, entry.Name())
		}
		if !isSourceFile(entry) {
			return nil
		}
		skip, skipErr := isPlanwitnessSource(path)
		if skipErr != nil {
			return skipErr
		}
		if skip {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, parser.ParseComments|parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		if !ast.IsGenerated(file) {
			files++
			recordVocabulary(file, fset, vocabulary, positions)
		}
		return nil
	})
	return positions, files, walkErr
}

func checkDirectory(path, name string) error {
	if path == "." {
		return nil
	}
	slashPath := filepath.ToSlash(path)
	if slashPath == "internal/verified" || strings.HasPrefix(slashPath, "internal/verified/") {
		return fs.SkipDir
	}
	if strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_") || name == "testdata" || name == "vendor" {
		return fs.SkipDir
	}
	return nil
}

func isSourceFile(entry fs.DirEntry) bool {
	name := entry.Name()
	return entry.Type().IsRegular() &&
		strings.HasSuffix(name, ".go") &&
		!strings.HasSuffix(name, "_test.go") &&
		!strings.Contains(name, planwitnessNamePart)
}

func isPlanwitnessSource(filePath string) (bool, error) {
	// #nosec G304 -- filePath comes from WalkDir under the working directory.
	data, err := os.ReadFile(filePath)
	if err != nil {
		return false, err
	}
	inBlock := false
	for raw := range strings.SplitSeq(string(data), "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if !inBlock && (constraint.IsGoBuild(line) || constraint.IsPlusBuild(line)) &&
			hasWitnessBuildTag(line) {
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

func hasWitnessBuildTag(line string) bool {
	text := line
	if expr, err := constraint.Parse(line); err == nil {
		text = expr.String()
	}
	fields := strings.FieldsFunc(text, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '.'
	})
	return slices.Contains(fields, planwitnessTagName)
}

func recordVocabulary(
	file *ast.File,
	fset *token.FileSet,
	vocabulary *regexp.Regexp,
	positions map[string][]token.Position,
) {
	ast.PreorderStack(file, nil, func(node ast.Node, parents []ast.Node) bool {
		switch current := node.(type) {
		case *ast.GenDecl:
			return current.Tok != token.CONST && current.Tok != token.IMPORT
		case *ast.BasicLit:
			if current.Kind != token.STRING || isStructuralLiteral(current, parents[len(parents)-1]) {
				break
			}
			value, err := strconv.Unquote(current.Value)
			if err == nil && vocabulary.MatchString(value) {
				positions[value] = append(positions[value], fset.PositionFor(current.Pos(), false))
			}
		}
		return true
	})
}

func isStructuralLiteral(literal *ast.BasicLit, parent ast.Node) bool {
	switch node := parent.(type) {
	case *ast.Field:
		return node.Tag == literal
	case *ast.CallExpr:
		selector, ok := node.Fun.(*ast.SelectorExpr)
		if !ok || selector.Sel.Name != "Join" {
			return false
		}
		receiver, ok := selector.X.(*ast.Ident)
		return ok && receiver.Name == "filepath"
	default:
		return false
	}
}

func reportVocabulary(occurrences map[string][]token.Position) bool {
	found := false
	for _, value := range slices.Sorted(maps.Keys(occurrences)) {
		positions := occurrences[value]
		packageCounts := make(map[string]int)
		for _, position := range positions {
			packageCounts[filepath.Dir(position.Filename)]++
		}
		spansPackages := len(packageCounts) > 1 && len(positions) >= minCrossPackageOccurrences
		for _, position := range positions {
			if spansPackages || packageCounts[filepath.Dir(position.Filename)] >= minPackageOccurrences {
				fmt.Printf("%s: magic-values: repeated string %q\n", position, value)
				found = true
			}
		}
	}
	return found
}
