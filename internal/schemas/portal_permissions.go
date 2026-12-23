package schemas

import (
	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	keyAction = "action"
	keyMode2  = "mode"
)

const (
	// Config keys.
	keyPortalDefaultBranch = "default_branch"
	keyAlias               = "alias"
	keyTargetPath          = "target_path"
	keyExecStrategy        = "execution_strategy"
	keyAgentsAllowed       = "agents_allowed"
	keyPermissions         = "permissions"
	keySecurityMode        = "security"
	keyVerification2       = "verification"
	keyResource            = "resource"
	keyConditions          = "conditions"
	keyTimeWindow          = "timeWindow"
	keyIPWhitelist         = "ipWhitelist"
	keyMaxOperations       = "maxOperations"
	keyStart               = "start"
	keyEnd                 = "end"
	keyAuditEnabled        = "audit_enabled"
	keyLogAllActions       = "log_all_actions"

	// Defaults.
	defaultPortalBranch = "main"
)

// PermissionConditions limits when a permission applies.
type PermissionConditions struct {
	TimeStart     Field[string]
	TimeEnd       Field[string]
	IPWhitelist   Field[[]string]
	MaxOperations Field[float64]
}

// PortalPermission grants actions on one resource pattern.
type PortalPermission struct {
	Resource   string
	Actions    []leaf.PermissionAction
	Conditions Field[PermissionConditions]
}

// PortalSecurityConfig holds the security mode and audit settings of a portal.
type PortalSecurityConfig struct {
	Mode          leaf.SecurityMode
	AuditEnabled  bool
	LogAllActions bool
}

// PortalPermissions is the portal definition that an operator writes. Every name in it is a
// claim until the admission boundary resolves it against trusted bindings.
type PortalPermissions struct {
	Alias             string
	TargetPath        string
	Description       Field[string]
	DefaultBranch     string
	ExecutionStrategy Field[leaf.PortalExecutionStrategy]
	Created           Field[string]
	AgentsAllowed     []string
	Operations        []leaf.PortalOperation
	Permissions       Field[[]PortalPermission]
	Security          Field[PortalSecurityConfig]
	SessionDelegate   Field[SessionDelegateConfig]
	Verification      Field[PortalVerification]
}

func registerPortalPermissionsDecoders(registry map[string]Decoder) {
	registry["portal_permissions.PortalPermissionsSchema"] = yamlStructuredDecoder(decodePortalPermissionsValue)
}

func decodePermissionConditionsValue(val Value, base Path) (PermissionConditions, error) {
	known := []string{keyTimeWindow, keyIPWhitelist, keyMaxOperations}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PermissionConditions{}, &ValidationError{Issues: issues}
	}
	var out PermissionConditions
	if wv, ok := kept[keyTimeWindow]; ok {
		wp := base.Append(KeySeg(keyTimeWindow))
		window, wIssues := decodeObjectKeys(wv, []string{keyStart, keyEnd}, UnknownKeysStrip, wp)
		issues = append(issues, wIssues...)
		if wv.Kind == KindMap {
			var start, end string
			start, issues = requireString(window, keyStart, wp, issues)
			end, issues = requireString(window, keyEnd, wp, issues)
			out.TimeStart, out.TimeEnd = Set(start), Set(end)
		}
	}
	out.IPWhitelist, issues = optionalStringList(kept, keyIPWhitelist, base, issues)
	out.MaxOperations, issues = optionalFloatField(kept, keyMaxOperations, posFloat(), base, issues)
	if len(issues) > 0 {
		return PermissionConditions{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePortalPermissionValue(val Value, base Path) (PortalPermission, error) {
	kept, issues := decodeObjectKeys(val, []string{keyResource, keyAction, keyConditions}, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalPermission{}, &ValidationError{Issues: issues}
	}
	var out PortalPermission
	out.Resource, issues = requireString(kept, keyResource, base, issues)
	out.Actions, issues = decodePermissionActions(kept, base, issues)
	out.Conditions, issues = optionalDecoded(kept, keyConditions, base, decodePermissionConditionsValue, issues)
	if len(issues) > 0 {
		return PortalPermission{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

// decodePermissionActions reads a single action or an array of actions.
func decodePermissionActions(kept map[string]Value, base Path, issues []Issue) ([]leaf.PermissionAction, []Issue) {
	av, ok := kept[keyAction]
	p := base.Append(KeySeg(keyAction))
	if !ok {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedString})
	}
	if av.Kind == KindList {
		actions, errs := decodeList(av, p, func(item Value, ip Path) (leaf.PermissionAction, error) {
			return parseEnumField(item, ip, leaf.ParsePermissionAction)
		}, nil)
		return actions, append(issues, errs...)
	}
	action, err := parseEnumField(av, p, leaf.ParsePermissionAction)
	if err != nil {
		return nil, append(issues, extractIssues(err)...)
	}
	return []leaf.PermissionAction{action}, issues
}

func decodePortalSecurityValue(val Value, base Path) (PortalSecurityConfig, error) {
	known := []string{keyMode2, keyAuditEnabled, keyLogAllActions}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalSecurityConfig{}, &ValidationError{Issues: issues}
	}
	var out PortalSecurityConfig
	out.Mode, issues = optionalEnumDefault(
		kept, keyMode2, leaf.SecurityModeSandboxed, leaf.ParseSecurityMode, base, issues,
	)
	out.AuditEnabled, issues = boolDefault(kept, keyAuditEnabled, true, base, issues)
	out.LogAllActions, issues = boolDefault(kept, keyLogAllActions, true, base, issues)
	if len(issues) > 0 {
		return PortalSecurityConfig{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func portalPermissionsKeys() []string {
	return []string{
		keyAlias, keyTargetPath, keyDescription, keyPortalDefaultBranch, keyExecStrategy, keyCreated, keyAgentsAllowed,
		keyOperations, keyPermissions, keySecurityMode, keySessionDelegate, keyVerification2,
	}
}

func decodePortalPermissionsValue(val Value, base Path) (PortalPermissions, error) {
	kept, issues := decodeObjectKeys(val, portalPermissionsKeys(), UnknownKeysStrip, base)
	if val.Kind != KindMap {
		return PortalPermissions{}, &ValidationError{Issues: issues}
	}
	var out PortalPermissions
	out.Alias, issues = requireString(kept, keyAlias, base, issues)
	out.TargetPath, issues = requireString(kept, keyTargetPath, base, issues)
	out.Description, issues = optionalStringField(kept, keyDescription, base, issues)
	branch, next := optionalStringField(kept, keyPortalDefaultBranch, base, issues)
	issues = next
	out.DefaultBranch = ApplyDefault(branch, defaultPortalBranch)
	out.ExecutionStrategy, issues = optionalEnumField(
		kept, keyExecStrategy, leaf.ParsePortalExecutionStrategy, base, issues,
	)
	out.Created, issues = optionalStringField(kept, keyCreated, base, issues)
	out.AgentsAllowed, issues = optionalStringSliceDefault(
		kept, keyAgentsAllowed, []string{wildcardAgent}, base, issues,
	)
	out.Operations, issues = decodePortalOperations(kept, base, issues)
	out.Permissions, issues = optionalDecodedList(kept, keyPermissions, base, decodePortalPermissionValue, issues)
	out.Security, issues = optionalDecoded(kept, keySecurityMode, base, decodePortalSecurityValue, issues)
	out.SessionDelegate, issues = optionalDecoded(
		kept, keySessionDelegate, base, decodeSessionDelegateConfigValue, issues,
	)
	out.Verification, issues = optionalDecoded(kept, keyVerification2, base, decodePortalVerificationValue, issues)
	if len(issues) > 0 {
		return PortalPermissions{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodePortalOperations(kept map[string]Value, base Path, issues []Issue) ([]leaf.PortalOperation, []Issue) {
	ov, ok := kept[keyOperations]
	if !ok {
		return []leaf.PortalOperation{
			leaf.PortalOperationRead, leaf.PortalOperationWrite, leaf.PortalOperationGit,
		}, issues
	}
	return decodeList(ov, base.Append(KeySeg(keyOperations)), func(item Value, p Path) (leaf.PortalOperation, error) {
		return parseEnumField(item, p, leaf.ParsePortalOperation)
	}, issues)
}
