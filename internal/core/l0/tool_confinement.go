package l0

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	confinementDeniedMessage = "Access denied: path is outside the request portal"
	prefixSearchDivisor      = 2

	confinedParamFileAlias    = "file_path"
	confinedParamFilePath     = "filePath"
	confinedParamFilepath     = "filepath"
	confinedParamTargetFile   = "target_file"
	confinedParamAbsolutePath = "absolute_path"
	confinedParamDirPath      = "dir_path"
	confinedParamDirectory    = "directory"
	confinedParamFolder       = "folder"
)

// CheckToolConfinement validates the confirmed path parameters of one tool call and strips the portal alias.
// It returns portal-relative parameters, or a denial message when the call leaves the portal root.
func CheckToolConfinement(
	tool string,
	params ToolParams,
	portalAlias string,
) (relative ToolParams, denied string) {
	if escapesSearchRoot(tool, params) {
		return nil, confinementDeniedMessage
	}
	relative = make(ToolParams, 0, len(params))
	for _, param := range params {
		if !isConfinedParam(param.Key) {
			relative = append(relative, param)
			continue
		}
		if !utf8.Valid(param.Value) {
			return nil, confinementDeniedMessage
		}
		value, ok := jsonStringValue(param.Value)
		if !ok || value == "" {
			relative = append(relative, param)
			continue
		}
		confined, allowed := confinePortalPath(value, portalAlias)
		if !allowed {
			return nil, confinementDeniedMessage
		}
		relative = append(relative, ToolParam{Key: param.Key, Value: stringParamValue(confined)})
	}
	return relative, ""
}

func isConfinedParam(key string) bool {
	switch key {
	case toolParamPath, confinedParamFileAlias, confinedParamFilePath, confinedParamFilepath,
		toolParamRepoPath, toolParamFrom, toolParamFile, confinedParamTargetFile,
		confinedParamAbsolutePath, confinedParamDirPath, confinedParamDirectory, confinedParamFolder:
		return true
	default:
		return false
	}
}

func confinePortalPath(value, portalAlias string) (string, bool) {
	if !utf8.ValidString(portalAlias) || !utf8.ValidString(value) {
		return "", false
	}
	if strings.HasPrefix(value, "/") {
		return "", false
	}
	relative := value
	if strings.HasPrefix(value, "@") {
		alias, rest, hasSlash := strings.Cut(value[1:], "/")
		if alias != portalAlias {
			return "", false
		}
		if !hasSlash {
			rest = ""
		}
		relative = rest
	}
	return normalizeConfinementRelative(relative)
}

func normalizeConfinementRelative(value string) (string, bool) {
	cleaned := strings.ReplaceAll(value, "\x00", "")
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	for strings.Contains(cleaned, "//") {
		cleaned = strings.ReplaceAll(cleaned, "//", "/")
	}
	parts := strings.Split(cleaned, "/")
	kept := make([]string, 0, len(parts))
	for _, part := range parts {
		if strings.Contains(part, "..") {
			return "", false
		}
		if part == "." {
			continue
		}
		kept = append(kept, part)
	}
	if len(kept) > 0 && kept[0] == "" {
		if len(kept) == 1 {
			return "", true
		}
		return "", false
	}
	acc := make([]string, 0, len(kept))
	for _, seg := range kept {
		if seg != "" {
			acc = append(acc, seg)
		}
	}
	if len(kept) > 0 && kept[len(kept)-1] == "" && len(acc) > 0 {
		acc = append(acc, "")
	}
	return strings.Join(acc, "/"), true
}

func escapesSearchRoot(tool string, params ToolParams) bool {
	if tool != string(leaf.ToolSearchFiles) {
		return false
	}
	pattern, ok := paramString(params, toolParamPattern)
	if !ok {
		return false
	}
	if isAbsolutePattern(pattern) {
		return true
	}
	segments := strings.FieldsFunc(pattern, func(r rune) bool {
		return r == '/' || r == '\\'
	})
	return slices.Contains(segments, "..")
}

func isAbsolutePattern(pattern string) bool {
	if strings.HasPrefix(pattern, "/") || strings.HasPrefix(pattern, "\\") {
		return true
	}
	if len(pattern) < 2 || pattern[1] != ':' {
		return false
	}
	first := pattern[0]
	return (first >= 'A' && first <= 'Z') || (first >= 'a' && first <= 'z')
}

func paramString(params ToolParams, key string) (string, bool) {
	for _, param := range params {
		if param.Key != key {
			continue
		}
		return jsonStringValue(param.Value)
	}
	return "", false
}

func jsonStringValue(raw json.RawMessage) (string, bool) {
	var value string
	if err := json.Unmarshal(raw, &value); err != nil {
		return "", false
	}
	return value, true
}

func encodeJSONString(value string) string {
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return `""`
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func stringParamValue(value string) json.RawMessage {
	return json.RawMessage(encodeJSONString(value))
}

// CapToolResultTokens truncates text over maxTokens with the kept suffix.
// It counts with tok, or with the chars-per-token estimate when tok is nil or fails.
func CapToolResultTokens(text string, maxTokens int, tok Tokenizer) string {
	if safeTokenCount(tok, text) <= maxTokens {
		return text
	}
	estimate := func(candidate string) (int, error) {
		return safeTokenCount(tok, candidate), nil
	}
	prefix, _ := tokenBoundedPrefix(text, maxTokens, estimate)
	return prefix + leaf.PlanningToolResultTruncatedSuffix
}

func safeTokenCount(tok Tokenizer, text string) int {
	if tok != nil {
		if count, err := tok.CountTokens(text, ""); err == nil {
			return count
		}
	}
	return EstimateTokens(text)
}

// tokenBoundedPrefix returns the longest prefix, in UTF-16 code units, that the estimate keeps within maxTokens.
func tokenBoundedPrefix(content string, maxTokens int, estimate func(string) (int, error)) (string, error) {
	if content == "" || maxTokens <= 0 {
		return "", nil
	}
	units := utf16.Encode([]rune(content))
	low, high, best := 1, len(units), ""
	for low <= high {
		length := (low + high) / prefixSearchDivisor
		candidate := string(utf16.Decode(units[:length]))
		tokens, err := estimate(candidate)
		if err != nil {
			return "", err
		}
		if tokens <= maxTokens {
			best, low = candidate, length+1
		} else {
			high = length - 1
		}
	}
	return best, nil
}
