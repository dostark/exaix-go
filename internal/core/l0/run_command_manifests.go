package l0

import (
	"encoding/json"
	"slices"
	"strings"
)

const (
	manifestNpmPackageFileName  = "package.json"
	manifestNpmLockFileName     = "package-lock.json"
	manifestRequirementsName    = "requirements.txt"
	npmRegistryResolvedPrefix   = "https://registry.npmjs.org/"
	requirementsHashPrefix      = "--hash"
	requirementsHashValueSep    = "="
	manifestNpmLinkKey          = "link"
	manifestNpmFileKey          = "file"
	manifestNpmResolvedKey      = "resolved"
	manifestNpmVersionKey       = "version"
	manifestNpmFromKey          = "from"
	manifestNpmWorkspacesKey    = "workspaces"
	manifestNpmPackagesKey      = "packages"
	manifestOverridesKey        = "overrides"
	manifestDependenciesKey     = "dependencies"
	manifestDevDependenciesKey  = "devDependencies"
	manifestOptDependenciesKey  = "optionalDependencies"
	manifestPeerDependenciesKey = "peerDependencies"
	manifestControlChars        = "\\\x00\r\n"
)

func npmPackageJSONHasEscape(content string) bool {
	var root map[string]any
	if err := json.Unmarshal([]byte(content), &root); err != nil || root == nil {
		return true
	}
	if npmDependencySectionsEscape(root) {
		return true
	}
	if overrides, present := root[manifestOverridesKey]; present && npmManifestValueEscapes(overrides) {
		return true
	}
	if workspaces, present := root[manifestNpmWorkspacesKey]; present && npmWorkspacesEscape(workspaces) {
		return true
	}
	return false
}

func npmDependencySectionsEscape(root map[string]any) bool {
	for _, section := range []string{
		manifestDependenciesKey, manifestDevDependenciesKey, manifestOptDependenciesKey,
		manifestPeerDependenciesKey,
	} {
		value, present := root[section]
		if !present {
			continue
		}
		deps, ok := value.(map[string]any)
		if !ok {
			return true
		}
		for _, spec := range deps {
			text, ok := spec.(string)
			if !ok || npmPackageSpecEscapes(text) {
				return true
			}
		}
	}
	return false
}

func npmWorkspacesEscape(value any) bool {
	switch typed := value.(type) {
	case []any:
		return slices.ContainsFunc(typed, npmWorkspaceEntryEscapes)
	case map[string]any:
		packages, present := typed[manifestNpmPackagesKey]
		if !present || len(typed) != 1 {
			return true
		}
		return npmWorkspacesEscape(packages)
	default:
		return true
	}
}

func npmWorkspaceEntryEscapes(entry any) bool {
	text, ok := entry.(string)
	return !ok || npmWorkspacePathEscapes(text)
}

func npmWorkspacePathEscapes(value string) bool {
	return value == "" || strings.ContainsAny(value, manifestControlChars) ||
		strings.ContainsAny(value, "\\:") || strings.HasPrefix(value, "/") ||
		strings.HasPrefix(value, "~") || npmPathHasParentSegment(value)
}

func npmPathHasParentSegment(value string) bool {
	return strings.Contains("/"+value+"/", "/../")
}

func npmPackageSpecEscapes(spec string) bool {
	if spec == "" || strings.ContainsAny(spec, manifestControlChars) || strings.ContainsAny(spec, "/\\") {
		return true
	}
	lower := strings.ToLower(spec)
	for _, prefix := range []string{
		"file:", "link:", "portal:", "workspace:", "git", "github:", "gitlab:",
		"bitbucket:", "http:", "https:", "ssh:", "npm:",
	} {
		if strings.HasPrefix(lower, prefix) {
			return true
		}
	}
	return strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "~") || strings.Contains(spec, ":")
}

func npmManifestValueEscapes(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for _, child := range typed {
			if npmManifestValueEscapes(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(typed, npmManifestValueEscapes)
	case string:
		return npmPackageSpecEscapes(typed)
	}
	return false
}

func npmLockJSONHasEscape(content string) bool {
	var root any
	if err := json.Unmarshal([]byte(content), &root); err != nil || root == nil {
		return true
	}
	if _, ok := root.(map[string]any); !ok {
		return true
	}
	return npmLockValueEscapes(root)
}

func npmLockValueEscapes(value any) bool {
	switch typed := value.(type) {
	case map[string]any:
		for key, child := range typed {
			if npmLockKeyEscapes(key) || npmLockMemberEscapes(key, child) {
				return true
			}
			if npmLockValueEscapes(child) {
				return true
			}
		}
	case []any:
		return slices.ContainsFunc(typed, npmLockValueEscapes)
	}
	return false
}

func npmLockKeyEscapes(key string) bool {
	if key == "" {
		return false
	}
	return strings.ContainsAny(key, manifestControlChars) || strings.ContainsAny(key, "\\:") ||
		strings.HasPrefix(key, "/") || strings.HasPrefix(key, "~") || npmPathHasParentSegment(key)
}

func npmLockMemberEscapes(key string, value any) bool {
	switch key {
	case manifestNpmResolvedKey:
		text, ok := value.(string)
		return !ok || npmResolvedEscapes(text)
	case manifestNpmLinkKey:
		linked, ok := value.(bool)
		return !ok || linked
	case manifestNpmFileKey:
		text, ok := value.(string)
		return !ok || text != ""
	case manifestNpmVersionKey, manifestNpmFromKey:
		text, ok := value.(string)
		return !ok || npmLockSpecEscapes(text)
	default:
		return false
	}
}

func npmLockSpecEscapes(value string) bool {
	if value == "" || strings.ContainsAny(value, manifestControlChars) {
		return true
	}
	if strings.HasPrefix(strings.ToLower(value), npmRegistryResolvedPrefix) {
		return false
	}
	return npmPackageSpecEscapes(value)
}

func npmResolvedEscapes(value string) bool {
	if value == "" || strings.ContainsAny(value, manifestControlChars) {
		return true
	}
	return !strings.HasPrefix(strings.ToLower(value), npmRegistryResolvedPrefix)
}

func requirementsHasEscape(content string) bool {
	for _, line := range manifestLines(content) {
		if index := strings.IndexByte(line, '#'); index >= 0 {
			line = strings.TrimSpace(line[:index])
		}
		if line != "" && requirementsLineEscapes(line) {
			return true
		}
	}
	return false
}

func requirementsLineEscapes(line string) bool {
	if strings.ContainsAny(line, manifestControlChars) {
		return true
	}
	tokens := strings.Fields(line)
	for index := 0; index < len(tokens); index++ {
		token := tokens[index]
		if requirementsOptionEscapes(token) {
			return true
		}
		if requirementsHashToken(token) {
			next, ok := advanceRequirementsHash(tokens, index)
			if !ok {
				return true
			}
			index = next
			continue
		}
		if token == "@" || requirementsReferenceEscapes(token) {
			return true
		}
	}
	return false
}

func requirementsHashToken(token string) bool {
	return token == requirementsHashPrefix ||
		strings.HasPrefix(token, requirementsHashPrefix+requirementsHashValueSep)
}

func advanceRequirementsHash(tokens []string, index int) (int, bool) {
	if tokens[index] != requirementsHashPrefix {
		return index, true
	}
	if index+1 >= len(tokens) || requirementsReferenceEscapes(tokens[index+1]) {
		return 0, false
	}
	return index + 1, true
}

func requirementsOptionEscapes(token string) bool {
	if !strings.HasPrefix(token, "-") || token == "-" {
		return false
	}
	return token != requirementsHashPrefix && !strings.HasPrefix(token, requirementsHashPrefix+requirementsHashValueSep)
}

func requirementsReferenceEscapes(token string) bool {
	if token == "" || strings.ContainsAny(token, manifestControlChars) ||
		strings.HasPrefix(token, ".") || strings.HasPrefix(token, "/") ||
		strings.HasPrefix(token, "~") || strings.Contains(token, "/") ||
		strings.Contains(token, "://") || strings.HasPrefix(token, "file:") ||
		strings.HasPrefix(token, "git+") || strings.HasPrefix(token, "hg+") ||
		strings.HasPrefix(token, "svn+") || strings.HasPrefix(token, "bzr+") {
		return true
	}
	lower := strings.ToLower(token)
	for _, suffix := range []string{".whl", ".tar.gz", ".tar.bz2", ".zip"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}
