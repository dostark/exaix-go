package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func headingFixture(t *testing.T) (root, parent string) {
	t.Helper()
	parent = t.TempDir()
	root = filepath.Join(parent, "go")
	for _, dir := range []string{root, filepath.Join(parent, "exaix-dev-docs")} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	guide := filepath.Join(root, "guide.md")
	body := "## Read `Go` & [SDK](guide.md)\n## Same\n## Same\n## Custom {#exact}\n" +
		"~~~go\n## Hidden\n~~~\n<a name=\"legacy\"></a>\n"
	for _, name := range []string{guide, filepath.Join(parent, "exaix-dev-docs", "guide.md")} {
		if err := os.WriteFile(name, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root, parent
}

func TestHeadingLinks(t *testing.T) {
	root, parent := headingFixture(t)
	page := filepath.Join(root, "README.md")
	for _, tc := range []struct {
		link   string
		parent string
		valid  bool
	}{
		{"#local", "", true},
		{"#renamed", "", false},
		{"guide.md#same-1", "", true},
		{"guide.md#same-2", "", false},
		{"guide.md#read-go--sdk", "", true},
		{"guide.md#exact", "", true},
		{"guide.md#legacy", "", true},
		{"guide.md#hidden", "", false},
		{"../exaix-dev-docs/guide.md#removed", "", true},
		{"../exaix-dev-docs/guide.md#exact", parent, true},
		{"../exaix-dev-docs/guide.md#removed", parent, false},
	} {
		t.Run(tc.link, func(t *testing.T) {
			if err := os.WriteFile(page, []byte("# Local\n[see]("+tc.link+")\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			problems := links(root, tc.parent, page)
			if tc.valid && len(problems) != 0 {
				t.Fatal(problems)
			}
			if !tc.valid && (len(problems) != 1 || !strings.Contains(problems[0], tc.link)) {
				t.Fatalf("want diagnostic naming %s, got %v", tc.link, problems)
			}
		})
	}
}
