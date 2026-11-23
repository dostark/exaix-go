package schemas

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode"
)

const (
	minEnumSetSize   = 3
	constantsFile    = "constants.go"
	sharedFileCount  = 2
	testFileSuffix   = "_test.go"
	layoutRuleSource = "docs/style.md#constants-and-magic-values"
)

// TestConstantsFollowLayoutRules enforces the placement rule for unexported literal constants.
// Typed constants are closed sets and stay beside their type. A literal constant used by two
// or more files lives in constants.go. A literal constant used by one file lives in that file.
func TestConstantsFollowLayoutRules(t *testing.T) {
	t.Parallel()

	found := scanLiteralConstants(t)
	var violations []string
	for name, declFile := range found.declaredIn {
		users := found.usedIn[name]
		switch {
		case len(users) >= sharedFileCount && declFile != constantsFile:
			violations = append(violations, fmt.Sprintf(
				"%s is declared in %s but used in %s: move it to %s",
				name, declFile, strings.Join(users, ", "), constantsFile))
		case len(users) == 1 && declFile != users[0]:
			violations = append(violations, fmt.Sprintf(
				"%s is declared in %s but only %s uses it: declare it there",
				name, declFile, users[0]))
		}
	}
	slices.Sort(violations)
	for _, v := range violations {
		t.Error(v)
	}
	if len(violations) > 0 {
		t.Logf("rule: %s", layoutRuleSource)
	}
}

// literalConstants records where unexported literal constants are declared and used.
type literalConstants struct {
	declaredIn map[string]string
	usedIn     map[string][]string
}

func scanLiteralConstants(t *testing.T) literalConstants {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	fset := token.NewFileSet()
	found := literalConstants{declaredIn: map[string]string{}, usedIn: map[string][]string{}}
	declIdents := map[*ast.Ident]bool{}
	parsed := map[string]*ast.File{}
	for _, name := range files {
		if strings.HasSuffix(name, testFileSuffix) {
			continue
		}
		file, perr := parser.ParseFile(fset, name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		parsed[name] = file
		for _, id := range literalConstantNames(file, false) {
			found.declaredIn[id.Name] = name
			declIdents[id] = true
		}
	}
	for name, file := range parsed {
		for _, used := range usedConstantNames(file, found.declaredIn, declIdents) {
			found.usedIn[used] = append(found.usedIn[used], name)
		}
	}
	for _, users := range found.usedIn {
		slices.Sort(users)
	}
	return found
}

func usedConstantNames(file *ast.File, declared map[string]string, declIdents map[*ast.Ident]bool) []string {
	seen := map[string]bool{}
	var names []string
	ast.Inspect(file, func(n ast.Node) bool {
		id, ok := n.(*ast.Ident)
		if !ok || declIdents[id] || seen[id.Name] {
			return true
		}
		if _, isConst := declared[id.Name]; isConst {
			seen[id.Name] = true
			names = append(names, id.Name)
		}
		return true
	})
	return names
}

func literalConstantNames(file *ast.File, includeExported bool) []*ast.Ident {
	var out []*ast.Ident
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			if vs, isValue := spec.(*ast.ValueSpec); isValue {
				out = append(out, literalNamesInSpec(vs, includeExported)...)
			}
		}
	}
	return out
}

func literalNamesInSpec(vs *ast.ValueSpec, includeExported bool) []*ast.Ident {
	var out []*ast.Ident
	for i, id := range vs.Names {
		if vs.Type == nil && i < len(vs.Values) && isLiteralExpr(vs.Values[i]) &&
			(includeExported || !isExportedName(id.Name)) {
			out = append(out, id)
		}
	}
	return out
}

func isLiteralExpr(expr ast.Expr) bool {
	switch e := expr.(type) {
	case *ast.BasicLit:
		return e.Kind == token.INT || e.Kind == token.FLOAT || e.Kind == token.STRING
	case *ast.Ident:
		return e.Name == "true" || e.Name == "false"
	case *ast.ParenExpr:
		return isLiteralExpr(e.X)
	case *ast.UnaryExpr:
		return isLiteralExpr(e.X)
	case *ast.BinaryExpr:
		return isLiteralExpr(e.X) && isLiteralExpr(e.Y)
	default:
		return false
	}
}

func isExportedName(name string) bool {
	for _, r := range name {
		return unicode.IsUpper(r)
	}
	return false
}

// setAllowances names the constant sets that may stay untyped, with the reason.
func setAllowances() map[string]string {
	return map[string]string{
		"size": "profile table values: the magic-number lint rejects inline literals in the table",
	}
}

// TestUntypedConstantSetsAreTypes fails when three or more untyped literal constants share a
// leading word. Such a set has one role, so it is a named type with typed constants or a
// struct. Names that start with key, msg, default, min or max follow their own grouping rules.
func TestUntypedConstantSetsAreTypes(t *testing.T) {
	t.Parallel()

	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("glob: %v", err)
	}
	sets := map[string][]string{}
	for _, name := range files {
		if strings.HasSuffix(name, testFileSuffix) {
			continue
		}
		file, perr := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if perr != nil {
			t.Fatalf("parse %s: %v", name, perr)
		}
		for _, id := range literalConstantNames(file, true) {
			if word, ok := setWord(id.Name); ok {
				sets[word] = append(sets[word], id.Name)
			}
		}
	}
	allowed := setAllowances()
	for word, names := range sets {
		if _, ok := allowed[word]; ok || len(names) < minEnumSetSize {
			continue
		}
		slices.Sort(names)
		t.Errorf("%d untyped constants start with %q (%s): make them a typed set or a struct",
			len(names), word, strings.Join(names, ", "))
	}
}

// setWord returns the leading word of a constant name, or false for names with their own rules.
func setWord(name string) (string, bool) {
	lower := strings.ToLower(name)
	for _, prefix := range []string{"key", "msg", "default", "min", "max"} {
		if strings.HasPrefix(lower, prefix) {
			return "", false
		}
	}
	for _, suffix := range []string{"Key", "Pattern", "Literal"} {
		if strings.HasSuffix(name, suffix) {
			return "", false
		}
	}
	runes := []rune(name)
	end := 1
	for end < len(runes) && !unicode.IsUpper(runes[end]) {
		end++
	}
	return string(runes[:end]), true
}
