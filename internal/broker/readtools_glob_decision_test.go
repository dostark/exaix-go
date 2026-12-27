package broker

import (
	"slices"
	"testing"
)

func TestGlobDecisionCases(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		pattern    string
		candidates []string
		want       []string
		wantErr    string
	}{
		{
			name:       "globstar matches nested and root files",
			pattern:    "**/*.ts",
			candidates: []string{"a.ts", "src/b.ts", "src/sub/c.ts", "src/d.go"},
			want:       []string{"a.ts", "src/b.ts", "src/sub/c.ts"},
		},
		{
			name:       "single star does not cross slash",
			pattern:    "src/*.go",
			candidates: []string{"src/a.go", "src/sub/b.go", "a.go"},
			want:       []string{"src/a.go"},
		},
		{
			name:       "character class and question mark",
			pattern:    "file_[ab]?.txt",
			candidates: []string{"file_a1.txt", "file_b2.txt", "file_c1.txt", "file_a12.txt"},
			want:       []string{"file_a1.txt", "file_b2.txt"},
		},
		{
			name:       "unclosed character class rejected",
			pattern:    "[unclosed",
			candidates: []string{"a"},
			wantErr:    "unsupported glob syntax",
		},
		{
			name:       "nested brace rejected",
			pattern:    "src/{alpha.ts,{beta.js,nested/gamma.ts}}",
			candidates: []string{"src/alpha.ts"},
			wantErr:    "unsupported glob syntax",
		},
		{
			name:       "extended glob operators rejected",
			pattern:    "src/@(alpha|beta).ts",
			candidates: []string{"src/alpha.ts"},
			wantErr:    "unsupported glob syntax",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			checkGlobCase(t, tc.pattern, tc.candidates, tc.want, tc.wantErr)
		})
	}
}

func checkGlobCase(t *testing.T, pattern string, candidates, want []string, wantErr string) {
	t.Helper()
	var got []string
	for _, candidate := range candidates {
		matched, err := matchGlob(pattern, candidate)
		if err != nil {
			if wantErr == "" || err.Error() != wantErr {
				t.Fatalf("MatchGlob(%q, %q) err = %v, want %q", pattern, candidate, err, wantErr)
			}
			return
		}
		if matched {
			got = append(got, candidate)
		}
	}
	if wantErr != "" {
		t.Fatalf("expected error %q, got matches %v", wantErr, got)
	}
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("matches = %v, want %v", got, want)
	}
}

func TestGlobCharacters(t *testing.T) {
	t.Parallel()
	names := []string{
		"-.txt", "März.txt", "[id].txt", "^.txt", "a", "a\nb.txt", "a.txt", "dir/c.txt", "x\ny/c.txt",
		"漢.txt", "漢字/漢.txt", "😀.txt",
	}
	for pattern, want := range map[string][]string{
		"März.txt":     {"März.txt"},
		"漢*":           {"漢.txt"},
		"**/漢.txt":     {"漢.txt", "漢字/漢.txt"},
		"漢字/*":         {"漢字/漢.txt"},
		"{漢,a}.txt":    {"a.txt", "漢.txt"},
		"😀.txt":        {"😀.txt"},
		"[ä漢].txt":     {"漢.txt"},
		"?.txt":        {"-.txt", "^.txt", "a.txt", "漢.txt", "😀.txt"},
		"a*b.txt":      {"a\nb.txt"},
		"a?b.txt":      {"a\nb.txt"},
		"**/c.txt":     {"dir/c.txt", "x\ny/c.txt"},
		"**":           names,
		"**/*.txt":     slices.DeleteFunc(slices.Clone(names), func(name string) bool { return name == "a" }),
		"./a.txt":      {"a.txt"},
		"dir//c.txt":   {"dir/c.txt"},
		"dir/./c.txt":  {"dir/c.txt"},
		"././**/c.txt": {"dir/c.txt", "x\ny/c.txt"},
		// Only a directory has a name that ends with a separator, and the names are files.
		"a.txt/": nil,
		"dir/":   nil,
		// A negated class does not match the separator, and a hyphen at its start or end stays a character.
		"dir[!a]c.txt":  nil,
		"dir[^a]c.txt":  nil,
		"dir[!-a]c.txt": nil,
		"[!a].txt":      {"-.txt", "^.txt", "漢.txt", "😀.txt"},
		"[^a].txt":      {"-.txt", "^.txt", "漢.txt", "😀.txt"},
		"[!-a].txt":     {"^.txt", "漢.txt", "😀.txt"},
		"[!a-].txt":     {"^.txt", "漢.txt", "😀.txt"},
		"[!--a].txt":    {"漢.txt", "😀.txt"},
		"[!^].txt":      {"-.txt", "a.txt", "漢.txt", "😀.txt"},
		"[[]id].txt":    {"[id].txt"},
	} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			checkGlobCase(t, pattern, names, want, "")
		})
	}
	for _, pattern := range []string{
		`\[id\].txt`, `a\*.txt`, `dir/\[id\].txt`, `{a,\[id\]}.txt`, "[[:alpha:]].txt", "[![:alpha:]].txt", "[^].txt",
		"[!].txt", "[]].txt",
	} {
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			checkGlobCase(t, pattern, names, nil, unsupportedGlobSyntax)
		})
	}
}
