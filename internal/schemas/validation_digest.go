package schemas

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"slices"
	"sort"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	validationBindingVersion = 1
	validationPreimagePrefix = "exaix.validation.v1\x00"
	keyHidden                = "hidden"
	keyValidation            = "validation"
)

// ValidationBindingEntry is one validation entry bound by a validation digest.
type ValidationBindingEntry struct {
	Kind   string
	Digest leaf.Digest
	Hidden bool
}

// ValidationBindingDigest hashes the versioned validation binding of one portal alias.
func ValidationBindingDigest(
	portals []PortalPermissions, alias string, validation []ValidationBindingEntry,
) (leaf.Digest, error) {
	if err := validateBindingAlias(alias); err != nil {
		return "", err
	}
	portal, err := uniqueBoundPortal(portals, alias)
	if err != nil {
		return "", err
	}
	entries, err := normalizeValidationEntries(validation)
	if err != nil {
		return "", err
	}
	var verification any
	if portal.Verification.IsSet() {
		encoded, encodeErr := encodeValidationVerification(portal.Verification.Value)
		if encodeErr != nil {
			return "", encodeErr
		}
		verification = encoded
	}
	binding := map[string]any{
		keyVersion:      validationBindingVersion,
		keyPortalAlias:  alias,
		keyVerification: verification,
		keyValidation:   encodeValidationEntries(entries),
	}
	canonical, err := marshalCanonicalBinding(binding)
	if err != nil {
		return "", invalidSchemaValue("validation binding")
	}
	preimage := make([]byte, 0, len(validationPreimagePrefix)+len(canonical))
	preimage = append(preimage, validationPreimagePrefix...)
	preimage = append(preimage, canonical...)
	sum := sha256.Sum256(preimage)
	return leaf.Digest(hex.EncodeToString(sum[:])), nil
}

// validateBindingAlias accepts the text portal-alias rule shared with portal submission rows.
// Repository identifiers named "portal/<alias>" use the stricter path-safe rule in l0.RepositoryAlias.
func validateBindingAlias(alias string) error {
	if _, err := leaf.ParseResourceID(alias); err != nil {
		return invalidSchemaValue("portal alias")
	}
	return nil
}

func uniqueBoundPortal(portals []PortalPermissions, alias string) (PortalPermissions, error) {
	matched := false
	var portal PortalPermissions
	for _, entry := range portals {
		if entry.Alias != alias {
			continue
		}
		if matched {
			return PortalPermissions{}, invalidSchemaValue("duplicate portal alias")
		}
		matched = true
		portal = entry
	}
	if !matched {
		return PortalPermissions{}, invalidSchemaValue("missing portal alias")
	}
	return portal, nil
}

func normalizeValidationEntries(validation []ValidationBindingEntry) ([]ValidationBindingEntry, error) {
	entries := make([]ValidationBindingEntry, len(validation))
	for i, entry := range validation {
		if entry.Kind == "" || !utf8.ValidString(entry.Kind) {
			return nil, invalidSchemaValue("validation kind")
		}
		if _, err := leaf.ParseDigest(string(entry.Digest)); err != nil {
			return nil, invalidSchemaValue("validation digest")
		}
		entries[i] = entry
	}
	sort.SliceStable(entries, func(i, j int) bool {
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind < entries[j].Kind
		}
		if entries[i].Digest != entries[j].Digest {
			return entries[i].Digest < entries[j].Digest
		}
		return !entries[i].Hidden && entries[j].Hidden
	})
	return entries, nil
}

func encodeValidationEntries(entries []ValidationBindingEntry) []any {
	out := make([]any, len(entries))
	for i, entry := range entries {
		out[i] = map[string]any{
			keyKind: entry.Kind, keyDigest: string(entry.Digest), keyHidden: entry.Hidden,
		}
	}
	return out
}

func encodeValidationVerification(verification PortalVerification) (any, error) {
	if len(verification.Checks) == 0 {
		return nil, invalidSchemaValue("verification checks")
	}
	if verification.MaxRepairAttempts < 0 || verification.MaxRepairAttempts > maxVerificationRepairs {
		return nil, invalidSchemaValue("verification max repair attempts")
	}
	if verification.CheckTimeoutMs < 1 || verification.CheckTimeoutMs > maxSafeInteger {
		return nil, invalidSchemaValue("verification check timeout ms")
	}
	if verification.OutputMaxChars < 1 || verification.OutputMaxChars > maxSafeInteger {
		return nil, invalidSchemaValue("verification output max chars")
	}
	checks := make([]any, len(verification.Checks))
	for i, check := range verification.Checks {
		encoded, err := encodeVerificationCheck(check)
		if err != nil {
			return nil, err
		}
		checks[i] = encoded
	}
	return map[string]any{
		keyChecks:     checks,
		keyMaxRepair:  verification.MaxRepairAttempts,
		keyCheckTimeo: verification.CheckTimeoutMs,
		keyOutputMax:  verification.OutputMaxChars,
	}, nil
}

func encodeVerificationCheck(check VerificationCheck) (any, error) {
	switch check.Kind {
	case checkKindDenoTask:
		if !check.DenoTask.IsSet() || check.DenoLint.IsSet() {
			return nil, invalidSchemaValue("deno task check")
		}
		return encodeDenoTaskCheck(check.DenoTask.Value)
	case checkKindDenoLint:
		if !check.DenoLint.IsSet() || check.DenoTask.IsSet() {
			return nil, invalidSchemaValue("deno lint check")
		}
		return encodeDenoLintCheck(check.DenoLint.Value)
	default:
		return nil, invalidSchemaValue("verification kind")
	}
}

func encodeDenoTaskCheck(task DenoTaskCheck) (any, error) {
	if _, err := parseDenoTask(task.Task); err != nil {
		return nil, invalidSchemaValue("deno task")
	}
	if !utf8.ValidString(task.Path) || !isConfinedRelativePath(task.Path) {
		return nil, invalidSchemaValue("deno task path")
	}
	if slices.ContainsFunc(task.Args, isUnsafeDenoTaskArg) {
		return nil, invalidSchemaValue("deno task args")
	}
	args := task.Args
	if args == nil {
		args = []string{}
	}
	return map[string]any{
		keyKind: checkKindDenoTask, keyTask: task.Task, keyPath: task.Path, keyArgs2: args,
	}, nil
}

func encodeDenoLintCheck(lint DenoLintCheck) (any, error) {
	if !matchesPattern(lintPolicyNamePattern, lint.Policy) {
		return nil, invalidSchemaValue("deno lint policy")
	}
	if len(lint.Include) == 0 {
		return nil, invalidSchemaValue("deno lint include")
	}
	include := lint.Include
	exclude := lint.Exclude
	if exclude == nil {
		exclude = []string{}
	}
	for _, glob := range include {
		if glob == "" || !utf8.ValidString(glob) || !isSafeIncludeGlob(glob) {
			return nil, invalidSchemaValue("deno lint include")
		}
	}
	for _, glob := range exclude {
		if glob == "" || !utf8.ValidString(glob) || !isSafeIncludeGlob(glob) {
			return nil, invalidSchemaValue("deno lint exclude")
		}
	}
	return map[string]any{
		keyKind: checkKindDenoLint, keyPolicy: lint.Policy, keyInclude: include, keyExclude: exclude,
	}, nil
}

func isUnsafeDenoTaskArg(arg string) bool {
	return !utf8.ValidString(arg) || isForbiddenVerificationArg(arg)
}

func marshalCanonicalBinding(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}
