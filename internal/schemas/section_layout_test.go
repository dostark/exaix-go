package schemas

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func domainlessFileWords() []string {
	return []string{"extra", "sections", "misc", "other", "runtime", "more", "stuff"}
}

func sectionFuncPrefixes() []string { return []string{"decode", "default", "parse"} }

// TestSectionDeclarationsLiveTogether enforces the file layout rule. A type and the
// default, decode and parse functions named after it share one file, and a file name
// carries a domain.
func TestSectionDeclarationsLiveTogether(t *testing.T) {
	t.Parallel()

	typeFile, funcFile := scanDeclarationFiles(t)
	var violations []string
	for fn, fnFile := range funcFile {
		typeName, ok := sectionTypeOf(fn, typeFile)
		if ok && typeFile[typeName] != fnFile {
			violations = append(violations, fn+" is in "+fnFile+" but type "+typeName+" is in "+typeFile[typeName])
		}
	}
	slices.Sort(violations)
	for _, v := range violations {
		t.Error(v)
	}
}

func scanDeclarationFiles(t *testing.T) (typeFile, funcFile map[string]string) {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	typeFile = map[string]string{}
	funcFile = map[string]string{}
	for _, name := range files {
		if strings.HasSuffix(name, testFileSuffix) {
			continue
		}
		checkFileName(t, name)
		file, perr := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		recordDeclarations(file, name, typeFile, funcFile)
	}
	return typeFile, funcFile
}

func checkFileName(t *testing.T, name string) {
	t.Helper()
	for _, word := range domainlessFileWords() {
		if strings.Contains(strings.TrimSuffix(name, ".go"), "_"+word) {
			t.Errorf("%s: a file name must name a domain, not %q", name, word)
		}
	}
}

func recordDeclarations(file *ast.File, name string, typeFile, funcFile map[string]string) {
	for _, decl := range file.Decls {
		switch d := decl.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				funcFile[d.Name.Name] = name
			}
		case *ast.GenDecl:
			for _, spec := range d.Specs {
				if ts, ok := spec.(*ast.TypeSpec); ok {
					typeFile[ts.Name.Name] = name
				}
			}
		}
	}
}

// sectionTypeOf returns the type that a function named decode<Type>, default<Type> or
// parse<Type> belongs to. A trailing Value in the name is ignored.
func sectionTypeOf(fn string, typeFile map[string]string) (string, bool) {
	for _, prefix := range sectionFuncPrefixes() {
		rest, found := strings.CutPrefix(fn, prefix)
		if !found || rest == "" {
			continue
		}
		for _, candidate := range []string{rest, strings.TrimSuffix(rest, "Value")} {
			if _, isType := typeFile[candidate]; isType {
				return candidate, true
			}
		}
	}
	return "", false
}
