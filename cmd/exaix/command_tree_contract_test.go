package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// exactlShortFlagPolicy defines the single allowed long option for each short flag.
// See docs/style.md#commands.
func exactlShortFlagPolicy() map[string]string {
	return map[string]string{
		"-o": "--output",
		"-q": "--quiet",
		"-y": "--yes",
		"-n": "--limit",
		"-s": "--status",
		"-r": "--reason",
		"-m": "--model",
		"-f": "--follow",
		"-P": "--pack",
		"-i": "--instructions",
		"-k": "--keywords",
		"-v": "--verbose",
	}
}

func exactlCommandPathTokens(usageLine string) []string {
	trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(usageLine), "usage:"))
	fields := strings.Fields(trimmed)
	if len(fields) == 0 || fields[0] != controllerProgram {
		return nil
	}
	var path []string
	for _, field := range fields[1:] {
		if strings.HasPrefix(field, "[") || strings.HasPrefix(field, "-") {
			break
		}
		if strings.HasPrefix(field, "<") && strings.HasSuffix(field, ">") {
			if strings.Contains(field, "|") {
				path = append(path, field)
			}
			break
		}
		path = append(path, field)
	}
	return path
}

func expandCommandPaths(tokens []string) []string {
	if len(tokens) == 0 {
		return nil
	}
	last := tokens[len(tokens)-1]
	if strings.HasPrefix(last, "<") && strings.HasSuffix(last, ">") && strings.Contains(last, "|") {
		prefix := strings.Join(tokens[:len(tokens)-1], " ")
		alts := strings.Split(strings.TrimSuffix(strings.TrimPrefix(last, "<"), ">"), "|")
		paths := make([]string, 0, len(alts))
		for _, alt := range alts {
			paths = append(paths, strings.TrimSpace(prefix+" "+alt))
		}
		return paths
	}
	return []string{strings.Join(tokens, " ")}
}

func TestExactlCommandTreeHasNoDuplicatePaths(t *testing.T) {
	seen := make(map[string]string)
	for line := range strings.SplitSeq(controllerUsage, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		tokens := exactlCommandPathTokens(trimmed)
		if len(tokens) < 2 {
			t.Errorf("usage line %q has fewer than two command path words (got %v, want <noun> [<sub-noun>] <verb>)",
				trimmed, tokens)
			continue
		}
		for _, cmdPath := range expandCommandPaths(tokens) {
			if prev, dup := seen[cmdPath]; dup {
				t.Errorf("duplicate exactl command path %q: first %q, second %q", cmdPath, prev, trimmed)
			}
			seen[cmdPath] = trimmed
		}
	}
	if len(seen) == 0 {
		t.Fatal("controllerUsage produced zero exactl command paths")
	}
}

func TestExactlShortFlagsFollowPolicy(t *testing.T) {
	policy := exactlShortFlagPolicy()
	shortFlagPattern := regexp.MustCompile(`^-[a-zA-Z]$`)

	for line := range strings.SplitSeq(controllerUsage, "\n") {
		for token := range strings.FieldsSeq(line) {
			clean := strings.Trim(token, "[](),")
			if !shortFlagPattern.MatchString(clean) {
				continue
			}
			if _, ok := policy[clean]; !ok {
				t.Errorf("controllerUsage uses undocumented short flag %q in %q", clean, strings.TrimSpace(line))
			}
		}
	}

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read cmd/exaix dir: %v", err)
	}
	fset := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checkFileShortFlags(t, fset, filepath.Clean(name), shortFlagPattern, policy)
	}
}

func checkFileShortFlags(
	t *testing.T, fset *token.FileSet, path string, pattern *regexp.Regexp, policy map[string]string,
) {
	t.Helper()
	file, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	ast.Inspect(file, func(node ast.Node) bool {
		lit, ok := node.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		value, unquoteErr := strconv.Unquote(lit.Value)
		if unquoteErr != nil || !pattern.MatchString(value) {
			return true
		}
		if _, allowed := policy[value]; !allowed {
			pos := fset.Position(lit.Pos())
			t.Errorf("%s:%d uses short flag %q outside exactlShortFlagPolicy", path, pos.Line, value)
		}
		return true
	})
}
