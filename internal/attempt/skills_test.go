package attempt_test

import (
	"errors"
	"slices"
	"strconv"
	"testing"

	"github.com/dostark/exaix-go/internal/attempt"
)

func skillEntry(name string, patterns ...string) attempt.SkillCatalogEntry {
	return attempt.SkillCatalogEntry{Name: name, FilePatterns: patterns}
}

func skillCatalog() []attempt.SkillCatalogEntry {
	return []attempt.SkillCatalogEntry{
		skillEntry("zeta-go", "*.go"),
		skillEntry("typescript-patterns", "*.ts", "*.tsx"),
		skillEntry("alpha-go", "*.ts", "*.go"),
		skillEntry("tsx-only", "*.tsx"),
		skillEntry("code-review", "*"),
		skillEntry("security-audit", "**/auth/**"),
		skillEntry("deep-go", "**/*.go"),
	}
}

func TestSelectAttemptSkillsDefaultsThenLanguageMatches(t *testing.T) {
	goLang, tsLang := attempt.AttemptLanguageGo, attempt.AttemptLanguageTS
	cases := []struct {
		name     string
		defaults []string
		lang     attempt.AttemptLanguage
		want     []string
	}{
		{"defaults only", []string{"security-audit", "code-review"}, "", []string{"security-audit", "code-review"}},
		{"go after defaults", []string{"code-review"}, goLang, []string{"code-review", "alpha-go", "zeta-go"}},
		{"ts and tsx", nil, tsLang, []string{"alpha-go", "tsx-only", "typescript-patterns"}},
		{"duplicate keeps first", []string{"zeta-go", "code-review", "zeta-go"}, goLang, []string{
			"zeta-go", "code-review", "alpha-go",
		}},
		{"no defaults and no language", nil, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := attempt.SelectAttemptSkills(tc.defaults, skillCatalog(), tc.lang)
			if err != nil || !slices.Equal(got, tc.want) {
				t.Fatalf("SelectAttemptSkills = %q, %v, want %q", got, err, tc.want)
			}
		})
	}
	catalog := skillCatalog()
	slices.Reverse(catalog)
	got, err := attempt.SelectAttemptSkills(nil, catalog, attempt.AttemptLanguageGo)
	if err != nil || !slices.Equal(got, []string{"alpha-go", "zeta-go"}) {
		t.Fatalf("reversed catalog = %q, %v, want name order", got, err)
	}
}

func TestSelectAttemptSkillsRefusesMissingDefaultAndOverCap(t *testing.T) {
	_, err := attempt.SelectAttemptSkills([]string{"code-review", "absent"}, skillCatalog(), "")
	if !errors.Is(err, attempt.ErrSkillMissing) {
		t.Fatalf("missing default error = %v, want ErrSkillMissing", err)
	}

	catalog := make([]attempt.SkillCatalogEntry, 0, attempt.MaxAttemptSkills+1)
	for i := range attempt.MaxAttemptSkills + 1 {
		catalog = append(catalog, skillEntry("go-"+strconv.Itoa(i), "*.go"))
	}
	if _, err = attempt.SelectAttemptSkills(nil, catalog, attempt.AttemptLanguageGo); !errors.Is(
		err, attempt.ErrAssetBudgetExceeded) {
		t.Fatalf("over-cap error = %v, want ErrAssetBudgetExceeded", err)
	}
	got, err := attempt.SelectAttemptSkills(nil, catalog[:attempt.MaxAttemptSkills], attempt.AttemptLanguageGo)
	if err != nil || len(got) != attempt.MaxAttemptSkills {
		t.Fatalf("at-cap selection = %d skills, %v, want %d", len(got), err, attempt.MaxAttemptSkills)
	}
	if attempt.ErrSkillMissing.Error() != attempt.ReasonSkillMissing ||
		attempt.ErrAssetBudgetExceeded.Error() != attempt.ReasonAssetBudgetExceeded {
		t.Fatal("selection errors must carry their journal reason codes")
	}
}

func TestSelectAttemptSkillsRejectsUnknownLanguage(t *testing.T) {
	for _, lang := range []attempt.AttemptLanguage{"python", "Go", "*.go"} {
		_, err := attempt.SelectAttemptSkills(nil, skillCatalog(), lang)
		if !errors.Is(err, attempt.ErrUnknownLanguage) {
			t.Fatalf("SelectAttemptSkills(%q) error = %v, want ErrUnknownLanguage", lang, err)
		}
	}
}

func TestCheckAssetsEnforcesFileAndByteBudgets(t *testing.T) {
	policy := attempt.DefaultAssetPolicy()
	if policy.MaxFiles != attempt.MaxAssetFiles || policy.MaxTotalBytes != attempt.MaxAssetBytes {
		t.Fatalf("default policy = %+v, want the named asset limits", policy)
	}
	files := map[string][]byte{}
	for i := range attempt.MaxAssetFiles {
		files["skills/s"+strconv.Itoa(i)+"/SKILL.md"] = []byte("x")
	}
	if err := attempt.CheckAssets(files, policy); err != nil {
		t.Fatalf("at the file cap: %v", err)
	}
	files["one-more"] = []byte("x")
	if err := attempt.CheckAssets(files, policy); !errors.Is(err, attempt.ErrAssetBudgetExceeded) {
		t.Fatalf("over the file cap: %v, want ErrAssetBudgetExceeded", err)
	}
	exact := map[string][]byte{"a": make([]byte, attempt.MaxAssetBytes-1), "b": {0}}
	if err := attempt.CheckAssets(exact, policy); err != nil {
		t.Fatalf("at the byte cap: %v", err)
	}
	exact["c"] = []byte{0}
	if err := attempt.CheckAssets(exact, policy); !errors.Is(err, attempt.ErrAssetBudgetExceeded) {
		t.Fatalf("over the byte cap: %v, want ErrAssetBudgetExceeded", err)
	}
}
