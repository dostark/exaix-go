package attempt

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

const (
	// ReasonSkillMissing reports a default skill that is not in the skill catalog.
	ReasonSkillMissing = "skill_missing"
	// ReasonSkillInvalid reports a skill whose files fail their schema or name check.
	ReasonSkillInvalid = "skill_invalid"
	// ReasonAssetBudgetExceeded reports a skill set or asset tree over its limit.
	ReasonAssetBudgetExceeded = "asset_budget_exceeded"
)

// ErrSkillMissing reports a default skill that is not in the skill catalog.
var ErrSkillMissing = errors.New(ReasonSkillMissing)

// ErrAssetBudgetExceeded reports a skill set or asset tree over its limit.
var ErrAssetBudgetExceeded = errors.New(ReasonAssetBudgetExceeded)

// ErrUnknownLanguage reports a language outside the closed attempt language set.
var ErrUnknownLanguage = errors.New("unknown_language")

// SkillCatalogEntry names one catalog skill and the file patterns of its sidecar triggers.
type SkillCatalogEntry struct {
	Name         string
	FilePatterns []string
}

// SelectAttemptSkills returns the Blueprint defaults in order, then the language skills in name order.
// It drops duplicates, keeping the first position, and refuses more than MaxAttemptSkills without truncating.
// An empty language adds no language skills.
func SelectAttemptSkills(defaults []string, catalog []SkillCatalogEntry, lang AttemptLanguage) ([]string, error) {
	var patterns []string
	if lang != "" {
		var ok bool
		if patterns, ok = AttemptLanguagePatterns(lang); !ok {
			return nil, ErrUnknownLanguage
		}
	}
	var selected []string
	add := func(name string) {
		if !slices.Contains(selected, name) {
			selected = append(selected, name)
		}
	}
	for _, name := range defaults {
		if !slices.ContainsFunc(catalog, func(e SkillCatalogEntry) bool { return e.Name == name }) {
			return nil, fmt.Errorf("%w: %s", ErrSkillMissing, name)
		}
		add(name)
	}
	sorted := slices.SortedFunc(slices.Values(catalog), func(a, b SkillCatalogEntry) int {
		return strings.Compare(a.Name, b.Name)
	})
	for _, entry := range sorted {
		if slices.ContainsFunc(entry.FilePatterns, func(p string) bool { return slices.Contains(patterns, p) }) {
			add(entry.Name)
		}
	}
	if len(selected) > MaxAttemptSkills {
		return nil, ErrAssetBudgetExceeded
	}
	return selected, nil
}

// AssetPolicy bounds the read-only asset tree of one attempt.
type AssetPolicy struct {
	MaxFiles      int
	MaxTotalBytes int64
}

// DefaultAssetPolicy returns the MaxAssetFiles and MaxAssetBytes limits.
func DefaultAssetPolicy() AssetPolicy {
	return AssetPolicy{MaxFiles: MaxAssetFiles, MaxTotalBytes: MaxAssetBytes}
}

// CheckAssets refuses an asset set with more files or bytes than the policy allows.
func CheckAssets(files map[string][]byte, policy AssetPolicy) error {
	if len(files) > policy.MaxFiles {
		return ErrAssetBudgetExceeded
	}
	var total int64
	for _, data := range files {
		total += int64(len(data))
		if total > policy.MaxTotalBytes {
			return ErrAssetBudgetExceeded
		}
	}
	return nil
}
