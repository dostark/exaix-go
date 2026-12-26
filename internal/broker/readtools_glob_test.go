package broker

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

type globDialectCase struct {
	Pattern string   `json:"pattern"`
	Matches []string `json:"matches"`
	Error   *string  `json:"error"`
}

type globDialectFixture struct {
	GlobDialect []globDialectCase `json:"glob_dialect"`
}

func loadGlobDialect(t *testing.T) []globDialectCase {
	t.Helper()
	var fixture globDialectFixture
	if err := json.Unmarshal(readToolsFixtureJSON, &fixture); err != nil {
		t.Fatal(err)
	}
	if len(fixture.GlobDialect) == 0 {
		t.Fatal("read_tools fixture has no glob_dialect")
	}
	return fixture.GlobDialect
}

func matchGlob(pattern, name string) (bool, error) {
	re, err := compileGlob(pattern)
	if err != nil {
		return false, err
	}
	return re.MatchString(name), nil
}

//nolint:gocyclo,gocognit // The dialect test vectors are kept together with their fixture.
func TestMatchGlobDialect(t *testing.T) {
	candidates := []string{
		"node_modules/pkg/ignored.ts", "src/alpha.ts", "src/beta.js", "src/nested/gamma.ts",
	}
	for _, tc := range loadGlobDialect(t) {
		t.Run(tc.Pattern, func(t *testing.T) {
			refused := strings.Contains(tc.Pattern, "@(") || strings.Contains(tc.Pattern, "!(") ||
				strings.Contains(tc.Pattern, "+(") || strings.Contains(tc.Pattern, "*(") ||
				strings.Contains(tc.Pattern, "?(") || strings.Contains(tc.Pattern, "{{") ||
				strings.Contains(tc.Pattern, "{beta.js,")
			var got []string
			var firstErr error
			for _, candidate := range candidates {
				matched, err := matchGlob(tc.Pattern, candidate)
				if err != nil {
					firstErr = err
					break
				}
				if matched {
					got = append(got, candidate)
				}
			}
			if refused {
				if firstErr == nil || firstErr.Error() != "unsupported glob syntax" {
					t.Fatalf("error = %v, want unsupported glob syntax", firstErr)
				}
				return
			}
			if firstErr != nil {
				t.Fatal(firstErr)
			}
			if !slices.Equal(got, tc.Matches) {
				t.Fatalf("matches = %v, want %v", got, tc.Matches)
			}
		})
	}
	t.Run("root-level doublestar and invalid syntax", func(t *testing.T) {
		matched, err := matchGlob("**/*.ts", "root.ts")
		if err != nil || !matched {
			t.Fatalf("root-level doublestar = %t, %v", matched, err)
		}
		for _, pattern := range []string{"src/{a,{b,c}}", "src/{a,b", "src/[ab", "src/@(a|b).ts"} {
			if _, err := matchGlob(pattern, "src/a"); err == nil || err.Error() != "unsupported glob syntax" {
				t.Fatalf("%s error = %v, want unsupported glob syntax", pattern, err)
			}
		}
	})
}
