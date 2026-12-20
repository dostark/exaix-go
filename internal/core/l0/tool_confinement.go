package l0

import (
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"

	_dafny "github.com/dafny-lang/DafnyRuntimeGo/v4/dafny"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/verified/confinement/ConfinementImpl"
	"github.com/dostark/exaix-go/internal/verified/confinement/ConfinementModel"
)

const (
	confinementDeniedMessage = "Access denied: path is outside the request portal"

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
	expectedAlias, err := dafnyText("confinement portal alias", portalAlias)
	if err != nil {
		return "", false
	}
	absolute := strings.HasPrefix(value, "/")
	if !absolute && strings.HasPrefix(value, "@") {
		alias, rest, hasSlash := strings.Cut(value[1:], "/")
		aliasSeq, err := dafnyText("confinement path alias", alias)
		if err != nil {
			return "", false
		}
		if !hasSlash {
			rest = ""
		}
		return confineVerifiedPath(
			absolute,
			ConfinementModel.Companion_OptAlias_.Create_SomeAlias_(aliasSeq),
			expectedAlias,
			rest,
		)
	}
	if absolute {
		return confineVerifiedPath(
			true, ConfinementModel.Companion_OptAlias_.Create_NoAlias_(), expectedAlias, value,
		)
	}
	return normalizeConfinementPath(value, expectedAlias)
}

func normalizeConfinementPath(value string, expectedAlias _dafny.Sequence) (string, bool) {
	return confineVerifiedPath(
		false,
		ConfinementModel.Companion_OptAlias_.Create_NoAlias_(),
		expectedAlias,
		value,
	)
}

func confineVerifiedPath(
	absolute bool,
	pathAlias ConfinementModel.OptAlias,
	expectedAlias _dafny.Sequence,
	relative string,
) (string, bool) {
	segments, ok := dafnyConfinementSegments(relative)
	if !ok {
		return "", false
	}
	input := ConfinementModel.Companion_Input_.Create_Input_(absolute, pathAlias, segments)
	result := ConfinementImpl.Companion_Default___.ConfinePath(input, expectedAlias)
	if result.Is_Denied() {
		return "", false
	}
	if !result.Is_Relative() {
		return "", false
	}
	return decodeConfinementPath(result.Dtor_path())
}

func dafnyConfinementSegments(value string) (_dafny.Sequence, bool) {
	cleaned := strings.ReplaceAll(value, "\x00", "")
	cleaned = strings.ReplaceAll(cleaned, "\\", "/")
	for strings.Contains(cleaned, "//") {
		cleaned = strings.ReplaceAll(cleaned, "//", "/")
	}
	parts := strings.Split(cleaned, "/")
	segments := make([]any, 0, len(parts))
	for _, part := range parts {
		segment, ok := dafnyConfinementSegment(part)
		if !ok {
			return nil, false
		}
		segments = append(segments, segment)
	}
	return _dafny.SeqOf(segments...), true
}

func dafnyConfinementSegment(segment string) (ConfinementModel.Segment, bool) {
	switch {
	case segment == "":
		return ConfinementModel.Companion_Segment_.Create_Empty_(), true
	case segment == ".":
		return ConfinementModel.Companion_Segment_.Create_Dot_(), true
	case strings.Contains(segment, ".."):
		return ConfinementModel.Companion_Segment_.Create_DotDot_(), true
	default:
		text, err := dafnyText("confinement segment", segment)
		if err != nil {
			return ConfinementModel.Segment{}, false
		}
		return ConfinementModel.Companion_Segment_.Create_Name_(text), true
	}
}

func decodeConfinementPath(path _dafny.Sequence) (string, bool) {
	parts := make([]string, 0, int(path.Cardinality()))
	for iter := _dafny.Iterate(path.Elements()); ; {
		value, ok := iter()
		if !ok {
			break
		}
		text, ok := value.(_dafny.Sequence)
		if !ok {
			return "", false
		}
		parts = append(parts, text.VerbatimString(false))
	}
	return strings.Join(parts, "/"), true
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
