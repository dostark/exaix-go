package readtools_test

import (
	"slices"
	"testing"

	"github.com/dostark/exaix-go/internal/broker/readtools"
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
		matched, err := readtools.MatchGlob(pattern, candidate)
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
