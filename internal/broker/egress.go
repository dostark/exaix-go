package broker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const (
	maxDestinationIDBytes = 63
	sha256ZeroDigest      = "0000000000000000000000000000000000000000000000000000000000000000"
)

// EgressRequest describes one outbound provider send candidate for policy evaluation.
type EgressRequest struct {
	AttemptID        string
	TraceID          string
	ConfigGeneration string
	Route            l0.CompatibleRoute
	Purpose          leaf.EgressPurpose
	Classification   leaf.DataClassification
	Ordinal          int
	Body             []byte
	BodySHA256       leaf.Digest
}

// EgressDecision reports the policy outcome, matched destination ID, and refusal reason.
type EgressDecision struct {
	Allowed       bool
	DestinationID string
	Reason        leaf.ProviderReason
}

// EgressConfigured reports whether a route has a policy match for the purpose and class.
// The broker still authorizes the exact encoded byte count separately for every send.
func EgressConfigured(cfg schemas.SecurityEgressConfig, allowNet []string, req EgressRequest) bool {
	origin, reason := validateEgressRoute(req.Route)
	if reason != "" {
		return false
	}
	_, reason = evaluateDestinationPolicy(cfg, allowNet, origin, req, 0)
	return reason == ""
}

// EgressPermit binds an immutable request to a single physical HTTP send.
type EgressPermit struct {
	claimed          *atomic.Bool
	attemptID        string
	traceID          string
	configGeneration string
	destinationID    string
	origin           string
	purpose          leaf.EgressPurpose
	classification   leaf.DataClassification
	route            l0.CompatibleRoute
	credentialRef    string
	ordinal          int
	body             []byte
	bodySHA256       leaf.Digest
}

// Valid reports whether p was constructed by AuthorizeEgress and retains an intact body and route binding.
func (p EgressPermit) Valid() bool {
	return p.claimed != nil && p.attemptID != "" && p.traceID != "" && p.configGeneration != "" &&
		validEgressDestinationID(p.destinationID) && p.ordinal >= 1 && len(p.body) > 0 &&
		p.purpose.Valid() && p.classification.Valid() && p.origin != "" && p.credentialRef != "" &&
		p.bodySHA256 != "" && p.bodySHA256 != sha256ZeroDigest
}

// ClaimSend consumes the permit once, including across copies of the permit.
// The transport calls it after validation and before resolving credentials.
func (p EgressPermit) ClaimSend() bool {
	return p.claimed != nil && p.claimed.CompareAndSwap(false, true)
}

// AttemptID returns the bound attempt identifier.
func (p EgressPermit) AttemptID() string { return p.attemptID }

// TraceID returns the bound correlation trace identifier.
func (p EgressPermit) TraceID() string { return p.traceID }

// ConfigGeneration returns the daemon configuration digest active at authorization.
func (p EgressPermit) ConfigGeneration() string { return p.configGeneration }

// DestinationID returns the matched egress registry entry identifier.
func (p EgressPermit) DestinationID() string { return p.destinationID }

// Origin returns the canonical origin authorized for this send.
func (p EgressPermit) Origin() string { return p.origin }

// Purpose returns the authorized egress purpose.
func (p EgressPermit) Purpose() leaf.EgressPurpose { return p.purpose }

// Classification returns the bound payload data classification.
func (p EgressPermit) Classification() leaf.DataClassification { return p.classification }

// Route returns a copy of the resolved provider route.
func (p EgressPermit) Route() l0.CompatibleRoute { return p.route }

// CredentialRef returns the fixed credential variable name bound to the route.
func (p EgressPermit) CredentialRef() string { return p.credentialRef }

// Ordinal returns the 1-based physical send ordinal within the logical call.
func (p EgressPermit) Ordinal() int { return p.ordinal }

// Body returns a defensive copy of the exact authorized HTTP request bytes.
func (p EgressPermit) Body() []byte { return bytes.Clone(p.body) }

// BodyLen returns the exact byte length of the authorized HTTP request body.
func (p EgressPermit) BodyLen() int { return len(p.body) }

// BodySHA256 returns the lowercase SHA-256 digest of the authorized HTTP request body.
func (p EgressPermit) BodySHA256() leaf.Digest { return p.bodySHA256 }

// EgressDestinationRequest describes one outbound request to a registered non-provider destination.
type EgressDestinationRequest struct {
	AttemptID        string
	TraceID          string
	ConfigGeneration string
	Origin           string
	Purpose          leaf.EgressPurpose
	Classification   leaf.DataClassification
	Ordinal          int
	Body             []byte
	// Query is the canonicalizable URL query of an empty-body GET call. Exactly
	// one of Body and Query carries the digest input of a destination call.
	Query      string
	BodySHA256 leaf.Digest
}

// EgressDestinationBinding is an immutable approved non-provider destination origin.
type EgressDestinationBinding struct {
	claimed          *atomic.Bool
	attemptID        string
	traceID          string
	configGeneration string
	destinationID    string
	origin           string
	purpose          leaf.EgressPurpose
	classification   leaf.DataClassification
	ordinal          int
	bodySHA256       leaf.Digest
}

// Valid reports whether b was constructed by AuthorizeDestinationEgress and binds every field.
func (b EgressDestinationBinding) Valid() bool {
	return b.claimed != nil && b.attemptID != "" && b.traceID != "" && b.configGeneration != "" &&
		validEgressDestinationID(b.destinationID) && b.origin != "" && b.purpose.Valid() &&
		b.classification.Valid() && b.ordinal >= 1 && b.bodySHA256 != "" &&
		b.bodySHA256 != sha256ZeroDigest
}

// ClaimSend consumes the binding once, including across copies of the binding.
// The transport calls it after validation and before resolving credentials.
func (b EgressDestinationBinding) ClaimSend() bool {
	return b.claimed != nil && b.claimed.CompareAndSwap(false, true)
}

// DestinationID returns the matched egress registry entry identifier.
func (b EgressDestinationBinding) DestinationID() string { return b.destinationID }

// Origin returns the canonical origin authorized for this destination.
func (b EgressDestinationBinding) Origin() string { return b.origin }

// Purpose returns the authorized egress purpose.
func (b EgressDestinationBinding) Purpose() leaf.EgressPurpose { return b.purpose }

// Classification returns the trusted payload classification bound to the destination.
func (b EgressDestinationBinding) Classification() leaf.DataClassification { return b.classification }

// AttemptID returns the bound attempt identifier.
func (b EgressDestinationBinding) AttemptID() string { return b.attemptID }

// TraceID returns the bound correlation trace identifier.
func (b EgressDestinationBinding) TraceID() string { return b.traceID }

// ConfigGeneration returns the daemon configuration digest active at authorization.
func (b EgressDestinationBinding) ConfigGeneration() string { return b.configGeneration }

// Ordinal returns the 1-based physical send ordinal within the logical call.
func (b EgressDestinationBinding) Ordinal() int { return b.ordinal }

// BodySHA256 returns the digest over the bound body, or over the canonical
// query for an empty-body GET call.
func (b EgressDestinationBinding) BodySHA256() leaf.Digest { return b.bodySHA256 }

// AuthorizeDestinationEgress evaluates destination, network, purpose, classification, and size rules.
func AuthorizeDestinationEgress(
	cfg schemas.SecurityEgressConfig, allowNet []string, req EgressDestinationRequest,
) (EgressDestinationBinding, EgressDecision) {
	bodyCopy, digest, ok := validateDestinationScope(req)
	if !ok {
		return EgressDestinationBinding{}, EgressDecision{Reason: leaf.ProviderScopeDenied}
	}
	origin, err := leaf.ParseCanonicalEgressOrigin(req.Origin)
	if err != nil {
		return EgressDestinationBinding{}, EgressDecision{Reason: leaf.ProviderProfileMismatch}
	}
	policyRequest := EgressRequest{
		AttemptID: req.AttemptID, TraceID: req.TraceID, ConfigGeneration: req.ConfigGeneration,
		Purpose: req.Purpose, Classification: req.Classification, Ordinal: req.Ordinal,
		Body: bodyCopy, BodySHA256: digest,
	}
	dest, denyReason := evaluateDestinationPolicy(cfg, allowNet, origin, policyRequest, len(bodyCopy))
	if denyReason != "" {
		return EgressDestinationBinding{}, EgressDecision{DestinationID: dest.ID, Reason: denyReason}
	}
	binding := EgressDestinationBinding{
		claimed:   new(atomic.Bool),
		attemptID: req.AttemptID, traceID: req.TraceID, configGeneration: req.ConfigGeneration,
		destinationID: dest.ID, origin: origin.Origin, purpose: req.Purpose,
		classification: req.Classification, ordinal: req.Ordinal, bodySHA256: digest,
	}
	return binding, EgressDecision{Allowed: true, DestinationID: dest.ID}
}

// EvaluateEgress evaluates destination, network, purpose, classification, and size rules without a permit.
func EvaluateEgress(
	cfg schemas.SecurityEgressConfig, allowNet []string, req EgressRequest,
) EgressDecision {
	return evaluateEgress(cfg, allowNet, req).decision
}

// AuthorizeEgress evaluates destination, network, purpose, classification, and size rules in order.
func AuthorizeEgress(
	cfg schemas.SecurityEgressConfig, allowNet []string, req EgressRequest,
) (EgressPermit, EgressDecision) {
	evaluated := evaluateEgress(cfg, allowNet, req)
	if !evaluated.decision.Allowed {
		return EgressPermit{}, evaluated.decision
	}
	permit := EgressPermit{
		claimed:          new(atomic.Bool),
		attemptID:        req.AttemptID,
		traceID:          req.TraceID,
		configGeneration: req.ConfigGeneration,
		destinationID:    evaluated.decision.DestinationID,
		origin:           evaluated.origin.Origin,
		purpose:          req.Purpose,
		classification:   req.Classification,
		route:            req.Route,
		credentialRef:    req.Route.KeyEnv,
		ordinal:          req.Ordinal,
		body:             evaluated.bodyCopy,
		bodySHA256:       evaluated.digest,
	}
	return permit, evaluated.decision
}

type egressEvaluation struct {
	bodyCopy []byte
	digest   leaf.Digest
	origin   leaf.EgressOrigin
	decision EgressDecision
}

func evaluateEgress(
	cfg schemas.SecurityEgressConfig, allowNet []string, req EgressRequest,
) egressEvaluation {
	bodyCopy, digest, ok := validateEgressRequestScope(req)
	if !ok {
		return egressEvaluation{decision: EgressDecision{Reason: leaf.ProviderScopeDenied}}
	}
	routeOrigin, routeReason := validateEgressRoute(req.Route)
	if routeReason != "" {
		return egressEvaluation{decision: EgressDecision{Reason: routeReason}}
	}
	dest, denyReason := evaluateDestinationPolicy(cfg, allowNet, routeOrigin, req, len(bodyCopy))
	if denyReason != "" {
		return egressEvaluation{decision: EgressDecision{DestinationID: dest.ID, Reason: denyReason}}
	}
	return egressEvaluation{
		bodyCopy: bodyCopy, digest: digest, origin: routeOrigin,
		decision: EgressDecision{Allowed: true, DestinationID: dest.ID},
	}
}

// DestinationCeiling returns the registered destination classification ceiling and whether the route
// is allowed for generation. A denied destination still reports its matched ceiling when one matches.
func DestinationCeiling(
	cfg schemas.SecurityEgressConfig, allowNet []string, route l0.CompatibleRoute,
) (leaf.DataClassification, bool) {
	origin, reason := validateEgressRoute(route)
	if reason != "" {
		return "", false
	}
	dest, found := matchRegisteredDestination(cfg.Destinations, origin.Origin)
	if !found {
		return "", false
	}
	if !origin.AllowedByNet(allowNet) || !slices.Contains(dest.Purposes, leaf.EgressPurposeGeneration) {
		return dest.MaxClassification, false
	}
	return dest.MaxClassification, true
}

func validateEgressRequestScope(req EgressRequest) ([]byte, leaf.Digest, bool) {
	return validateEgressScope(
		req.AttemptID, req.TraceID, req.ConfigGeneration, req.Ordinal, req.Body, req.BodySHA256,
	)
}

func validateEgressScope(
	attemptID, traceID, configGeneration string, ordinal int, body []byte, bodySHA leaf.Digest,
) ([]byte, leaf.Digest, bool) {
	if attemptID == "" || traceID == "" || configGeneration == "" || ordinal < 1 || len(body) == 0 {
		return nil, "", false
	}
	bodyCopy := bytes.Clone(body)
	digest := computeBodyDigest(bodyCopy)
	if bodySHA != "" && bodySHA != digest {
		return nil, "", false
	}
	return bodyCopy, digest, true
}

// validateDestinationScope binds one destination call. A POST binds its body
// digest; an empty-body GET binds the digest of its canonical query instead.
// Exactly one of Body and Query may carry the digest input.
func validateDestinationScope(req EgressDestinationRequest) ([]byte, leaf.Digest, bool) {
	if req.AttemptID == "" || req.TraceID == "" || req.ConfigGeneration == "" || req.Ordinal < 1 {
		return nil, "", false
	}
	hasBody := len(req.Body) > 0
	hasQuery := req.Query != ""
	if hasBody == hasQuery {
		return nil, "", false
	}
	if hasQuery {
		canonical, err := canonicalDestinationQuery(req.Query)
		if err != nil {
			return nil, "", false
		}
		digest := computeBodyDigest([]byte(canonical))
		if req.BodySHA256 != "" && req.BodySHA256 != digest {
			return nil, "", false
		}
		return nil, digest, true
	}
	bodyCopy := bytes.Clone(req.Body)
	digest := computeBodyDigest(bodyCopy)
	if req.BodySHA256 != "" && req.BodySHA256 != digest {
		return nil, "", false
	}
	return bodyCopy, digest, true
}

// canonicalDestinationQuery returns the sorted-key encoding of a URL query.
func canonicalDestinationQuery(query string) (string, error) {
	values, err := url.ParseQuery(query)
	if err != nil {
		return "", err
	}
	return values.Encode(), nil
}

func evaluateDestinationPolicy(
	cfg schemas.SecurityEgressConfig,
	allowNet []string,
	routeOrigin leaf.EgressOrigin,
	req EgressRequest,
	bodyBytes int,
) (schemas.EgressDestination, leaf.ProviderReason) {
	dest, found := matchRegisteredDestination(cfg.Destinations, routeOrigin.Origin)
	if !found {
		return schemas.EgressDestination{}, leaf.ProviderDestinationUnregistered
	}
	if !routeOrigin.AllowedByNet(allowNet) {
		return dest, leaf.ProviderNetPermissionDenied
	}
	if !req.Purpose.Valid() || !slices.Contains(dest.Purposes, req.Purpose) {
		return dest, leaf.ProviderPurposeNotAllowed
	}
	if !req.Classification.Valid() || req.Classification.Exceeds(dest.MaxClassification) {
		return dest, leaf.ProviderClassificationDenied
	}
	maxPayload, ok := effectivePayloadCap(cfg.MaxPayloadBytes)
	if !ok || bodyBytes > maxPayload {
		return dest, leaf.ProviderPayloadTooLarge
	}
	return dest, ""
}

func validateEgressRoute(route l0.CompatibleRoute) (leaf.EgressOrigin, leaf.ProviderReason) {
	switch route.Kind {
	case l0.RouteKindCompatibleChat:
		return validateCompatibleEgressRoute(route)
	case l0.RouteKindOpenRouter:
		return validateOpenRouterEgressRoute(route)
	default:
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
}

func validateCompatibleEgressRoute(route l0.CompatibleRoute) (leaf.EgressOrigin, leaf.ProviderReason) {
	if route.Profile == schemas.CompatibleProfileSelfHosted {
		return leaf.EgressOrigin{}, leaf.ProviderProfileUnsupported
	}
	wantKeyEnv := l0.CompatibleCredentialEnv(route.Profile)
	if wantKeyEnv == "" || route.ProviderID == "" || route.Model == "" || route.Endpoint == "" ||
		route.Origin == "" || route.KeyEnv != wantKeyEnv || route.MaxResponseBytes < 1 {
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
	parsedOrigin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil {
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
	if !strings.HasPrefix(route.Endpoint, parsedOrigin.Origin+"/") ||
		strings.ContainsAny(route.Endpoint, "?#") {
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
	return parsedOrigin, ""
}

func validateOpenRouterEgressRoute(route l0.CompatibleRoute) (leaf.EgressOrigin, leaf.ProviderReason) {
	if route.Profile != schemas.CompatibleProfileOpenRouter || route.Model == "" ||
		route.ProviderID != "openrouter-"+route.Model || route.Origin != l0.OpenRouterOrigin ||
		route.Endpoint != route.Origin+l0.OpenRouterChatPath || !validOpenRouterKeyEnv(route.KeyEnv) ||
		route.MaxResponseBytes < 1 || !validOpenRouterSiteField(route.OpenRouterSiteName) ||
		!validOpenRouterSiteField(route.OpenRouterSiteURL) {
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
	parsedOrigin, err := leaf.ParseCanonicalEgressOrigin(route.Origin)
	if err != nil || parsedOrigin.Origin != l0.OpenRouterOrigin {
		return leaf.EgressOrigin{}, leaf.ProviderProfileMismatch
	}
	return parsedOrigin, ""
}

func validOpenRouterKeyEnv(value string) bool {
	if value == "" || value[0] < 'A' || value[0] > 'Z' {
		return false
	}
	for i := 1; i < len(value); i++ {
		ch := value[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

func validOpenRouterSiteField(value string) bool {
	if value == "" || !utf8.ValidString(value) {
		return false
	}
	for _, r := range value {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func matchRegisteredDestination(
	destinations []schemas.EgressDestination, canonicalOrigin string,
) (schemas.EgressDestination, bool) {
	seenIDs := make(map[string]bool, len(destinations))
	seenOrigins := make(map[string]bool, len(destinations))
	var matched schemas.EgressDestination
	hasMatch := false
	for _, entry := range destinations {
		parsed, err := parseDestinationOrigin(entry.Origin)
		if err != nil || !validEgressDestinationID(entry.ID) ||
			len(entry.Purposes) == 0 || !entry.MaxClassification.Valid() ||
			seenIDs[entry.ID] || seenOrigins[parsed.Origin] {
			return schemas.EgressDestination{}, false
		}
		seenIDs[entry.ID] = true
		seenOrigins[parsed.Origin] = true
		if parsed.Origin == canonicalOrigin {
			entry.Origin = parsed.Origin
			matched = entry
			hasMatch = true
		}
	}
	return matched, hasMatch
}

func parseDestinationOrigin(raw string) (leaf.EgressOrigin, error) {
	if canonical, err := leaf.ParseCanonicalEgressOrigin(raw); err == nil {
		return canonical, nil
	}
	return leaf.ParseEgressOrigin(raw)
}

func effectivePayloadCap(configured int) (int, bool) {
	if configured == 0 {
		return schemas.DefaultEgressMaxPayloadBytes, true
	}
	if configured < schemas.MinEgressMaxPayloadBytes || configured > schemas.MaxEgressMaxPayloadBytes {
		return 0, false
	}
	return configured, true
}

func validEgressDestinationID(id string) bool {
	if id == "" || len(id) > maxDestinationIDBytes || !lowerAlphaNum(id[0]) {
		return false
	}
	for i := 1; i < len(id); i++ {
		if id[i] != '-' && !lowerAlphaNum(id[i]) {
			return false
		}
	}
	return true
}

func lowerAlphaNum(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
}

func computeBodyDigest(body []byte) leaf.Digest {
	sum := sha256.Sum256(body)
	return leaf.Digest(hex.EncodeToString(sum[:]))
}
