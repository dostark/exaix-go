package schemas

import (
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const (
	pyprojectToolKey            = "tool"
	pyprojectPoetryKey          = "poetry"
	pyprojectDependenciesKey    = "dependencies"
	pyprojectDevDependenciesKey = "dev-dependencies"
	pyprojectGroupKey           = "group"
	pyprojectUVKey              = "uv"
	pyprojectSourcesKey         = "sources"
	pyprojectPathKey            = "path"
	pyprojectGitKey             = "git"
	pyprojectURLKey             = "url"
	pyprojectDevelopKey         = "develop"
	pyprojectFileScheme         = "file:"
)

// PyprojectDependencyEscape reports whether a pyproject.toml document has a Poetry
// or uv dependency source that escapes the offline dependency cache.
// A malformed TOML document returns an error so callers fail closed.
func PyprojectDependencyEscape(content string) (bool, error) {
	var document map[string]any
	if err := toml.Unmarshal([]byte(content), &document); err != nil {
		return false, err
	}
	tool, ok := document[pyprojectToolKey].(map[string]any)
	if !ok {
		return false, nil
	}
	if poetry, ok := tool[pyprojectPoetryKey].(map[string]any); ok && poetryDependencyEscape(poetry) {
		return true, nil
	}
	if uv, ok := tool[pyprojectUVKey].(map[string]any); ok && uvSourcesEscape(uv) {
		return true, nil
	}
	return false, nil
}

func poetryDependencyEscape(poetry map[string]any) bool {
	for _, key := range []string{pyprojectDependenciesKey, pyprojectDevDependenciesKey} {
		if value, ok := poetry[key]; ok && dependencyValueEscape(value) {
			return true
		}
	}
	groups, ok := poetry[pyprojectGroupKey].(map[string]any)
	if !ok {
		return false
	}
	for _, group := range groups {
		groupTable, ok := group.(map[string]any)
		if !ok {
			continue
		}
		if value, ok := groupTable[pyprojectDependenciesKey]; ok && dependencyValueEscape(value) {
			return true
		}
	}
	return false
}

func uvSourcesEscape(uv map[string]any) bool {
	sources, ok := uv[pyprojectSourcesKey]
	return ok && dependencyValueEscape(sources)
}

func dependencyValueEscape(value any) bool {
	switch item := value.(type) {
	case map[string]any:
		for key, child := range item {
			if dependencyKeyEscapes(key) || dependencyValueEscape(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(item, dependencyValueEscape)
	case string:
		return strings.Contains(strings.ToLower(item), pyprojectFileScheme)
	}
	return false
}

func dependencyKeyEscapes(key string) bool {
	lower := strings.ToLower(key)
	switch lower {
	case pyprojectPathKey, pyprojectGitKey, pyprojectURLKey, pyprojectDevelopKey:
		return true
	default:
		return strings.HasPrefix(lower, pyprojectFileScheme)
	}
}
