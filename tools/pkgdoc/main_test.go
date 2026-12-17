package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, root, name, body string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func problemsOf(t *testing.T, root string) []string {
	t.Helper()
	problems, _, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	return problems
}

func hasProblem(problems []string, fragment string) bool {
	for _, problem := range problems {
		if strings.Contains(problem, fragment) {
			return true
		}
	}
	return false
}

const goodLeaf = `// Package leaf holds the shared vocabulary of the module.
//
// Boundary: leaf. It imports only the standard library.
package leaf
`

func TestAcceptsPurposeAndBoundary(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", goodLeaf)
	writeFile(t, root, "cmd/exaix/main.go", `// Command exaix dispatches the roles of the edition binary.
//
// Boundary: command. It parses the role argument and calls the runtime.
package main
`)
	problems, count, err := check(root)
	if err != nil || len(problems) > 0 || count != 2 {
		t.Fatalf("problems %v, count %d, err %v", problems, count, err)
	}
}

func TestRejectsMissingComment(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/leaf.go", "package leaf\n")
	if problems := problemsOf(t, root); !hasProblem(problems, "internal/leaf: missing package comment") {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsWeakPurposeSentence(t *testing.T) {
	boundary := "\n//\n// Boundary: leaf. It imports only the standard library.\npackage leaf\n"
	cases := map[string]string{
		"wrong name": "// Package other holds the shared vocabulary of the module." + boundary,
		"too short":  "// Package leaf is small." + boundary,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			writeFile(t, root, "internal/leaf/doc.go", body)
			if problems := problemsOf(t, root); !hasProblem(problems, "purpose") {
				t.Fatalf("problems %v", problems)
			}
		})
	}
}

func TestCommandNameUsesTheDirectory(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "tools/inventory/main.go", `// Command wrong validates port classifications in two modes.
//
// Boundary: tool. It reads repository files and writes only the generated table.
package main
`)
	if problems := problemsOf(t, root); !hasProblem(problems, "Command inventory") {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsMissingBoundary(t *testing.T) {
	root := t.TempDir()
	comment := "// Package leaf holds the shared vocabulary of the module.\npackage leaf\n"
	writeFile(t, root, "internal/leaf/doc.go", comment)
	if problems := problemsOf(t, root); !hasProblem(problems, "boundary") {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsWrongLayerLabel(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", `// Package leaf holds the shared vocabulary of the module.
//
// Boundary: tool. It imports only the standard library.
package leaf
`)
	if problems := problemsOf(t, root); !hasProblem(problems, `layer "leaf"`) {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsShortBoundarySentence(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", `// Package leaf holds the shared vocabulary of the module.
//
// Boundary: leaf. Pure.
package leaf
`)
	if problems := problemsOf(t, root); !hasProblem(problems, "boundary sentence") {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsUnclassifiedDirectory(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "pkg/extra/extra.go", `// Package extra holds something that has no layer yet.
//
// Boundary: leaf. It imports only the standard library.
package extra
`)
	if problems := problemsOf(t, root); !hasProblem(problems, "no layer") {
		t.Fatalf("problems %v", problems)
	}
}

func TestRejectsCommentInSeveralFiles(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", goodLeaf)
	second := "// Package leaf has a second comment in another file.\npackage leaf\n"
	writeFile(t, root, "internal/leaf/other.go", second)
	if problems := problemsOf(t, root); !hasProblem(problems, "several files") {
		t.Fatalf("problems %v", problems)
	}
}

func TestIgnoresTestFilesAndTestdata(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", goodLeaf)
	writeFile(t, root, "internal/leaf/leaf_test.go", "package leaf\n")
	writeFile(t, root, "internal/leaf/testdata/fixture/fixture.go", "package fixture\n")
	problems, count, err := check(root)
	if err != nil || len(problems) > 0 || count != 1 {
		t.Fatalf("problems %v, count %d, err %v", problems, count, err)
	}
}

func TestCommittedTreePasses(t *testing.T) {
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(dir, "..", "..")
	problems, count, err := check(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(problems) > 0 || count == 0 {
		t.Fatalf("%d packages, problems: %v", count, problems)
	}
}

func TestPkgdocPlanwitnessFilesIgnored(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", goodLeaf)
	writeFile(t, root, "internal/leaf/extra_planwitness_test.go", `//go:build planwitness

// Package leaf has a witness comment that must be ignored.
package leaf
`)
	writeFile(t, root, "internal/leaf/tagged_witness.go", `//go:build planwitness

// Package leaf has a planwitness-tagged comment that must be ignored.
package leaf
`)
	writeFile(t, root, "internal/leaf/copyright_witness.go", `/* Copyright */
//go:build planwitness

// Package leaf has a copyright-header witness comment that must be ignored.
package leaf
`)
	writeFile(t, root, "internal/leaf/leading_witness.go", ` //go:build planwitness

// Package leaf has a leading-space witness comment that must be ignored.
package leaf
`)
	writeFile(t, root, "internal/leaf/chained_witness.go", `/* a */ /* b
*/
//go:build planwitness

// Package leaf has a chained-comment witness comment that must be ignored.
package leaf
`)
	writeFile(t, root, "internal/leaf/commented_control.go", `/*
//go:build planwitness
*/

package leaf
`)
	skip, err := isPlanwitnessGoFile(filepath.Join(root, "internal", "leaf", "commented_control.go"))
	if err != nil || skip {
		t.Fatalf("block-comment control classified as witness: skip=%v err=%v", skip, err)
	}
	writeFile(t, root, "internal/platform/cred_linux.go", `//go:build linux

// Package platform holds platform adapters for host integration.
//
// Boundary: platform. It may call host packages directly.
package platform
`)
	problems, count, err := check(root)
	if err != nil || len(problems) > 0 || count != 2 {
		t.Fatalf("problems=%v count=%d err=%v, want 0 problems across 2 packages", problems, count, err)
	}
	// Legitimate platform file with a duplicate package comment still fails.
	writeFile(t, root, "internal/platform/cred_windows.go", `//go:build windows

// Package platform duplicates the package comment on another platform.
package platform
`)
	if dupProblems := problemsOf(t, root); !hasProblem(dupProblems, "several files") {
		t.Fatalf("legitimate platform duplicate was not reported: %v", dupProblems)
	}
}

func TestPkgdocSkipsVerified(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "internal/leaf/doc.go", goodLeaf)
	writeFile(t, root, "internal/verified/reachability/ReachabilityModel/model.go", "package ReachabilityModel\n")
	writeFile(t, root, "internal/verified/stray.go", "package verified\n")
	problems, count, err := check(root)
	if err != nil || len(problems) > 0 || count != 1 {
		t.Fatalf("problems %v, count %d, err %v; want no problems across 1 package", problems, count, err)
	}
}
