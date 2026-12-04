package broker

import (
	"fmt"
	"path"
	"slices"
	"time"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/core/l1"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	soloTenant           leaf.TenantID = "solo-local"
	soloPolicyRev        leaf.Digest   = "a5c4fbad5fd04bd70de36f3ac9d801ded8a5882f9087e2726179391d14e6c5b9"
	soloBindingID                      = "solo-local-portal"
	portalResourcePrefix               = "portal/"
)

// SecurityContext contains identity facts verified by the local daemon.
type SecurityContext struct {
	PrincipalID leaf.SubjectID
	TenantID    leaf.TenantID
	AuthnMethod string
}

// ReadRequest identifies a file and grant. The daemon derives Action from the operation.
type ReadRequest struct {
	TraceID string
	Alias   string
	Action  leaf.ActionKind
	GrantID leaf.GrantID
	Path    string
}

// Grant binds a portal action to one principal, tenant, policy revision and activation.
type Grant struct {
	ID             leaf.GrantID
	PrincipalID    leaf.SubjectID
	TenantID       leaf.TenantID
	PolicyRevision leaf.Digest
	Alias          string
	Generation     uint64
	Action         leaf.ActionKind
	ExpiresAt      time.Time
}

// GrantState reports the lookup result and revocation state for the requested grant.
type GrantState struct {
	Grant   Grant
	Found   bool
	Revoked bool
}

// PortalState reports configuration eligibility and the current activation.
type PortalState struct {
	Configured bool
	Eligible   bool
	Active     bool
	Generation uint64
}

// Reason identifies a broker refusal.
type Reason string

const (
	// ReasonUnknownPortal means the alias has no configuration entry.
	ReasonUnknownPortal Reason = "unknown_portal"
	// ReasonPortalIneligible means the configuration does not permit activation for reads.
	ReasonPortalIneligible Reason = "portal_ineligible"
	// ReasonGrantNotFound means the requested grant is absent.
	ReasonGrantNotFound Reason = "grant_not_found"
	// ReasonPrincipalMismatch means the grant belongs to a different principal or tenant.
	ReasonPrincipalMismatch Reason = "principal_mismatch"
	// ReasonGrantRevoked means the grant was revoked.
	ReasonGrantRevoked Reason = "grant_revoked"
	// ReasonGrantExpired means the grant has reached its expiry.
	ReasonGrantExpired Reason = "grant_expired"
	// ReasonGrantPortalMismatch means the grant is for a different alias.
	ReasonGrantPortalMismatch Reason = "grant_portal_mismatch"
	// ReasonUnregisteredAction means the requested action is unsupported or differs from the grant.
	ReasonUnregisteredAction Reason = "unregistered_action"
	// ReasonPortalInactive means the portal has no active root.
	ReasonPortalInactive Reason = "portal_inactive"
	// ReasonStaleGeneration means the grant names a different activation.
	ReasonStaleGeneration Reason = "stale_generation"
	// ReasonPolicyDenied means the activated policy did not approve the request.
	ReasonPolicyDenied Reason = "policy_denied"
)

// ReadDecision carries the result and the policy cause when evaluation ran.
type ReadDecision struct {
	Allowed     bool
	Reason      Reason
	PolicyCause string
}

// SoloPortalPolicy returns the compiled installation policy and its pinned revision.
func SoloPortalPolicy() l1.TrustedPolicyBinding {
	const document = `{
  "schema_version": 1,
  "policy_id": "solo-portal-read",
  "digest": "` + string(soloPolicyRev) + `",
  "default_outcome": "deny",
  "rules": [{"namespace": "security", "outcome": "allow", "action": "read", "resource": "portal/*"}],
  "integration": {"required_checks": []}
}`
	return l1.TrustedPolicyBinding{
		Tenant: soloTenant, Scope: l1.PolicySourceInstallation,
		ExpectedRevision: soloPolicyRev, Bytes: []byte(document),
	}
}

// AuthorizePortalRead returns the first refusal or the approved policy decision.
// The caller supplies verified context and state. File validation and I/O belong to the reader.
func AuthorizePortalRead(
	sc SecurityContext, req ReadRequest, grant GrantState, portal PortalState, policy l1.ActivatedPolicy, now time.Time,
) ReadDecision {
	if reason := bindingRefusal(sc, req, grant, portal, now); reason != "" {
		return ReadDecision{Reason: reason}
	}
	if policy.Tenant() != soloTenant {
		return ReadDecision{Reason: ReasonPolicyDenied}
	}
	input, err := portalPolicyInput(sc, req, grant.Grant, portal, policy)
	if err != nil {
		return ReadDecision{Reason: ReasonPolicyDenied}
	}
	result := l0.EvaluatePolicy(input)
	if result.Outcome != l0.EvalOutcomeApproved {
		return ReadDecision{Reason: ReasonPolicyDenied, PolicyCause: result.Event.Cause}
	}
	return ReadDecision{Allowed: true, PolicyCause: result.Event.Cause}
}

func bindingRefusal(sc SecurityContext, req ReadRequest, grant GrantState, portal PortalState, now time.Time) Reason {
	g := grant.Grant
	switch {
	case !portal.Configured:
		return ReasonUnknownPortal
	case !portal.Eligible:
		return ReasonPortalIneligible
	case !grant.Found || g.ID == "" || g.ID != req.GrantID:
		return ReasonGrantNotFound
	case g.PrincipalID != sc.PrincipalID || g.TenantID != sc.TenantID:
		return ReasonPrincipalMismatch
	case grant.Revoked:
		return ReasonGrantRevoked
	case !now.Before(g.ExpiresAt):
		return ReasonGrantExpired
	case g.Alias != req.Alias:
		return ReasonGrantPortalMismatch
	case req.Action != leaf.ActionKindRead || g.Action != req.Action:
		return ReasonUnregisteredAction
	case !portal.Active:
		return ReasonPortalInactive
	case g.Generation != portal.Generation:
		return ReasonStaleGeneration
	default:
		return ""
	}
}

func portalPolicyInput(
	sc SecurityContext, req ReadRequest, grant Grant, portal PortalState, policy l1.ActivatedPolicy,
) (l0.PolicyEvalInput, error) {
	const envelopeFormat = `{"schema_version":1,"binding_id":%q,"operator_policy_revision":%q}`
	envelope := fmt.Appendf(nil, envelopeFormat, soloBindingID, policy.Revision())
	digest, err := schemas.EnvelopeDigest(envelope, schemas.AuthorityBindingsDigestSpec())
	if err != nil {
		return l0.PolicyEvalInput{}, err
	}
	return l0.PolicyEvalInput{
		Authority: l0.VerifiedAuthority{
			ImmediatePrincipal: sc.PrincipalID, TenantID: sc.TenantID,
			BindingRecord: schemas.AuthorityBindingRecord{
				AuthorityBindingID: soloBindingID, AuthorityBindingDigest: digest,
			},
			RawAuthorityEnvelope:       envelope,
			ExpectedResourceGeneration: grant.Generation,
			ObservedResourceGeneration: portal.Generation,
			ExpectedPolicyRevision:     string(grant.PolicyRevision),
		},
		Action:            req.Action,
		ResourceID:        leaf.ResourceID(portalResourcePrefix + req.Alias),
		ResourceTenantID:  soloTenant,
		RegisteredActions: map[leaf.ActionKind]bool{leaf.ActionKindRead: true},
		Policy:            policy.Snapshot(),
		DecisionRef:       leaf.DecisionID(req.TraceID),
		Profile:           l0.DeploymentProfileSolo,
		Gate:              leaf.DecisionGateAction,
	}, nil
}

// PortalEligibility reports whether one configuration entry can be activated for reads.
// The returned entry is zero unless eligible. The caller supplies activation state separately.
func PortalEligibility(portals []schemas.PortalPermissions, alias string) (schemas.PortalPermissions, PortalState) {
	var entry schemas.PortalPermissions
	var state PortalState
	for _, portal := range portals {
		if portal.Alias != alias {
			continue
		}
		if state.Configured {
			return schemas.PortalPermissions{}, state
		}
		state.Configured = true
		entry = portal
	}
	state.Eligible = state.Configured && validPortalAlias(alias) && path.IsAbs(entry.TargetPath) &&
		(entry.Operations == nil || slices.Contains(entry.Operations, leaf.PortalOperationRead))
	if !state.Eligible {
		return schemas.PortalPermissions{}, state
	}
	return entry, state
}

func validPortalAlias(alias string) bool {
	if alias == "" || len(alias) > leaf.MaxPortalAliasBytes || !asciiAlphanumeric(alias[0]) {
		return false
	}
	for i := 1; i < len(alias); i++ {
		switch b := alias[i]; b {
		case '.', '_', '-':
		default:
			if !asciiAlphanumeric(b) {
				return false
			}
		}
	}
	return true
}

func asciiAlphanumeric(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9'
}
