package schemas

import (
	"fmt"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// MaxHeldChangePaths bounds the changed paths in one held-change descriptor.
	MaxHeldChangePaths = MaxCollectionEntries
	// MaxHeldChangeBytes bounds the encoded size of one held-change descriptor.
	MaxHeldChangeBytes = MaxDocumentBytes

	// Config keys.
	keyAttemptID      = "attempt_id"
	keyKeptDir        = "kept_dir"
	keyManifestDigest = "manifest_digest"
	keyChangedPaths   = "changed_paths"

	// Bounds.
	maxHeldChangeAttemptIDBytes = 128
	maxHeldChangePathDepth      = 64
)

// HeldChangeDescriptor records the kept workspace and changed paths of a scope-quarantined attempt.
type HeldChangeDescriptor struct {
	SchemaVersion  int         `json:"schema_version"`
	RunID          leaf.RunID  `json:"run_id"`
	AttemptID      string      `json:"attempt_id"`
	KeptDir        string      `json:"kept_dir"`
	ManifestDigest leaf.Digest `json:"manifest_digest"`
	ChangedPaths   []string    `json:"changed_paths"`
}

// EncodeHeldChangeDescriptor emits the canonical JSON bytes of one held-change descriptor.
func EncodeHeldChangeDescriptor(descriptor HeldChangeDescriptor) ([]byte, error) {
	if descriptor.SchemaVersion != supportedSchemaVersion {
		return nil, invalidSchemaValue("held change descriptor schema_version")
	}
	if len(descriptor.ChangedPaths) > MaxHeldChangePaths {
		return nil, collectionLimitError(keyChangedPaths, MaxHeldChangePaths)
	}
	if err := validateHeldChangeUTF8(descriptor); err != nil {
		return nil, err
	}
	fields := []encodeField{
		fieldValue(keySchemaVersion, descriptor.SchemaVersion),
		fieldValue(keyRunID, string(descriptor.RunID)),
		fieldValue(keyAttemptID, descriptor.AttemptID),
		fieldValue(keyKeptDir, descriptor.KeptDir),
		fieldValue(keyManifestDigest, string(descriptor.ManifestDigest)),
		fieldValue(keyChangedPaths, nonNilStrings(descriptor.ChangedPaths)),
	}
	return encodeValidated(fields, func(raw []byte) error {
		if len(raw) > MaxHeldChangeBytes {
			return checkByteLimit(raw, Limits{MaxDocumentBytes: MaxHeldChangeBytes})
		}
		_, err := DecodeHeldChangeDescriptor(raw, DefaultLimits())
		return err
	})
}

// DecodeHeldChangeDescriptor decodes and strictly validates one held-change descriptor under limits.
func DecodeHeldChangeDescriptor(raw []byte, limits Limits) (HeldChangeDescriptor, error) {
	if !utf8.Valid(raw) {
		return HeldChangeDescriptor{}, invalidSchemaValue("held change descriptor text")
	}
	resolved := resolveHeldChangeLimits(limits)
	val, err := DecodeJSON(raw, resolved)
	if err != nil {
		return HeldChangeDescriptor{}, err
	}
	return decodeHeldChangeDescriptorValue(val, resolved)
}

func resolveHeldChangeLimits(limits Limits) Limits {
	resolved := resolveLimits(limits)
	if resolved.MaxDocumentBytes > MaxHeldChangeBytes {
		resolved.MaxDocumentBytes = MaxHeldChangeBytes
	}
	if resolved.MaxCollectionEntries > MaxHeldChangePaths {
		resolved.MaxCollectionEntries = MaxHeldChangePaths
	}
	return resolved
}

func heldChangeKeys() []string {
	return []string{
		keySchemaVersion, keyRunID, keyAttemptID, keyKeptDir, keyManifestDigest, keyChangedPaths,
	}
}

func decodeHeldChangeDescriptorValue(val Value, limits Limits) (HeldChangeDescriptor, error) {
	kept, issues := decodeObjectKeys(val, heldChangeKeys(), UnknownKeysStrict, nil)
	if val.Kind != KindMap {
		return HeldChangeDescriptor{}, &ValidationError{Issues: issues}
	}
	var out HeldChangeDescriptor
	_, issues = requireSchemaVersion(kept, keySchemaVersion, nil, issues)
	out.SchemaVersion = supportedSchemaVersion
	out.RunID, issues = requireHeldChangeRunID(kept, issues)
	out.AttemptID, issues = requireHeldChangeAttemptID(kept, issues)
	out.KeptDir, issues = requireHeldChangeKeptDir(kept, issues)
	out.ManifestDigest, issues = requireEnum(kept, keyManifestDigest, leaf.ParseDigest, nil, issues)
	out.ChangedPaths, issues = decodeHeldChangePaths(kept, limits.MaxCollectionEntries, issues)
	if len(issues) > 0 {
		return HeldChangeDescriptor{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func requireHeldChangeRunID(fields map[string]Value, issues []Issue) (leaf.RunID, []Issue) {
	runID, next := requireEnum(fields, keyRunID, leaf.ParseRunID, nil, issues)
	if len(next) > len(issues) {
		return "", next
	}
	raw := string(runID)
	if !validHeldChangeText(raw, maxHeldChangeAttemptIDBytes) || strings.ContainsAny(raw, `/\`) ||
		raw == "." || raw == ".." {
		return "", append(next, Issue{
			Path: Path{}.Append(KeySeg(keyRunID)), Code: IssueInvalidValue, Message: "invalid run_id",
		})
	}
	return runID, next
}

func requireHeldChangeAttemptID(fields map[string]Value, issues []Issue) (string, []Issue) {
	value, ok := fields[keyAttemptID]
	fieldPath := Path{}.Append(KeySeg(keyAttemptID))
	if !ok || value.Kind != KindString {
		return "", append(issues, Issue{Path: fieldPath, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if !isValidUUID(value.Text) || strings.ToLower(value.Text) != value.Text {
		return "", append(issues, Issue{
			Path: fieldPath, Code: IssueInvalidValue, Message: "invalid " + keyAttemptID,
		})
	}
	return value.Text, issues
}

func requireHeldChangeKeptDir(fields map[string]Value, issues []Issue) (string, []Issue) {
	value, ok := fields[keyKeptDir]
	fieldPath := Path{}.Append(KeySeg(keyKeptDir))
	if !ok || value.Kind != KindString {
		return "", append(issues, Issue{Path: fieldPath, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if !ValidHeldChangeKeptDir(value.Text) {
		return "", append(issues, Issue{
			Path: fieldPath, Code: IssueInvalidValue, Message: "invalid " + keyKeptDir,
		})
	}
	return value.Text, issues
}

// ValidHeldChangeKeptDir reports whether dir is a clean absolute directory path a held-change descriptor may carry.
func ValidHeldChangeKeptDir(dir string) bool {
	if !validHeldChangeText(dir, leaf.MaxPortalPathBytes) {
		return false
	}
	if !strings.HasPrefix(dir, "/") || strings.Contains(dir, "\\") {
		return false
	}
	return dir != "/" && path.Clean(dir) == dir
}

func validHeldChangePath(raw string) bool {
	if !validHeldChangeText(raw, leaf.MaxPortalPathBytes) {
		return false
	}
	if strings.HasPrefix(raw, "/") || strings.HasSuffix(raw, "/") || strings.Contains(raw, "\\") {
		return false
	}
	parts := strings.Split(raw, "/")
	if len(parts) > maxHeldChangePathDepth {
		return false
	}
	for _, segment := range parts {
		if segment == "" || segment == "." || segment == ".." || isHeldChangeGitComponent(segment) {
			return false
		}
	}
	return true
}

func isHeldChangeGitComponent(part string) bool {
	trimmed := strings.TrimRight(strings.ToLower(part), ". ")
	return trimmed == gitDirName || trimmed == "git~1"
}

func decodeHeldChangePaths(
	fields map[string]Value, maxEntries int, issues []Issue,
) ([]string, []Issue) {
	value, ok := fields[keyChangedPaths]
	base := Path{}.Append(KeySeg(keyChangedPaths))
	if !ok || value.Kind != KindList {
		return nil, append(issues, Issue{Path: base, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(value.Items) > maxEntries {
		return nil, append(issues, Issue{
			Path: base, Code: IssueLimitExceeded,
			Message: fmt.Sprintf("changed_paths exceeds %d entries", maxEntries),
		})
	}
	paths := make([]string, 0, len(value.Items))
	prev := ""
	for index, item := range value.Items {
		itemPath := base.Append(IndexSeg(index))
		if item.Kind != KindString {
			issues = append(issues, Issue{Path: itemPath, Code: IssueInvalidType, Message: msgExpectedString})
			continue
		}
		if !validHeldChangePath(item.Text) {
			issues = append(issues, Issue{Path: itemPath, Code: IssueInvalidValue, Message: "invalid path"})
			continue
		}
		if index > 0 && item.Text <= prev {
			issues = append(issues, Issue{
				Path: itemPath, Code: IssueInvalidValue, Message: "paths must be sorted and unique",
			})
			continue
		}
		prev = item.Text
		paths = append(paths, item.Text)
	}
	return paths, issues
}

func validateHeldChangeUTF8(descriptor HeldChangeDescriptor) error {
	values := []string{
		string(descriptor.RunID), descriptor.AttemptID, descriptor.KeptDir, string(descriptor.ManifestDigest),
	}
	for _, value := range values {
		if !utf8.ValidString(value) {
			return invalidSchemaValue("held change descriptor text")
		}
	}
	for _, path := range descriptor.ChangedPaths {
		if !utf8.ValidString(path) {
			return invalidSchemaValue("held change descriptor path")
		}
	}
	return nil
}

func validHeldChangeText(value string, maxBytes int) bool {
	if value == "" || len(value) > maxBytes || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) || unicode.In(r, unicode.Cf) || r == '\u2028' || r == '\u2029' {
			return false
		}
	}
	return true
}
