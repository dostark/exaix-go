package leaf

import (
	"errors"
	"net/netip"
	"strconv"
	"strings"
)

const (
	egressSchemeHTTP  = "http"
	egressSchemeHTTPS = "https"
	loopbackIPv4Host  = "127.0.0.1"

	defaultHTTPPort  uint16 = 80
	defaultHTTPSPort uint16 = 443
	tcpPortBitWidth         = 16
	maxDNSNameBytes         = 253
	maxDNSLabelBytes        = 63
	minVisibleASCII         = 0x21
	maxVisibleASCII         = 0x7e
	rankPublic              = 1
	rankInternal            = 2
	rankConfidential        = 3
	rankRestricted          = 4
)

// ErrInvalidEgressOrigin reports an origin that fails canonicalization or transport rules.
var ErrInvalidEgressOrigin = errors.New("invalid egress origin")

// DataClassification ranks payload sensitivity for outbound destination checks.
type DataClassification string

// DataClassification values rank monotonically from public to restricted.
const (
	DataClassificationPublic       DataClassification = "public"
	DataClassificationInternal     DataClassification = "internal"
	DataClassificationConfidential DataClassification = "confidential"
	DataClassificationRestricted   DataClassification = "restricted"
)

// ParseDataClassification validates a DataClassification string.
func ParseDataClassification(raw string) (DataClassification, error) {
	return parseEnum(
		"data classification",
		raw,
		DataClassificationPublic,
		DataClassificationInternal,
		DataClassificationConfidential,
		DataClassificationRestricted,
	)
}

// Valid reports whether c is a declared classification level.
func (c DataClassification) Valid() bool {
	return classificationRank(c) > 0
}

// Exceeds reports whether c ranks above ceiling. Unknown classifications fail closed.
func (c DataClassification) Exceeds(ceiling DataClassification) bool {
	left := classificationRank(c)
	right := classificationRank(ceiling)
	if left == 0 || right == 0 {
		return true
	}
	return left > right
}

func classificationRank(c DataClassification) int {
	switch c {
	case DataClassificationPublic:
		return rankPublic
	case DataClassificationInternal:
		return rankInternal
	case DataClassificationConfidential:
		return rankConfidential
	case DataClassificationRestricted:
		return rankRestricted
	default:
		return 0
	}
}

// ClassificationForSecurityMode maps an execution mode to its outbound data classification.
func ClassificationForSecurityMode(mode SecurityMode) (DataClassification, bool) {
	switch mode {
	case SecurityModeSandboxed:
		return DataClassificationInternal, true
	case SecurityModeHybrid:
		return DataClassificationRestricted, true
	default:
		return "", false
	}
}

// EgressPurpose identifies the declared reason for an outbound request.
type EgressPurpose string

// EgressPurposeGeneration authorizes provider generation sends.
const EgressPurposeGeneration EgressPurpose = "generation"

// EgressPurposePhoneBridge authorizes the Solo phone-bridge destination sends.
const EgressPurposePhoneBridge EgressPurpose = "phone_bridge"

// ParseEgressPurpose validates an EgressPurpose string.
func ParseEgressPurpose(raw string) (EgressPurpose, error) {
	return parseEnum("egress purpose", raw, EgressPurposeGeneration, EgressPurposePhoneBridge)
}

// Valid reports whether p is a declared egress purpose.
func (p EgressPurpose) Valid() bool {
	return p == EgressPurposeGeneration || p == EgressPurposePhoneBridge
}

// EgressOrigin holds a canonicalized outbound origin and its authority components.
type EgressOrigin struct {
	Origin string
	Scheme string
	Host   string
	Port   uint16
	IPv6   bool
}

// DefaultPort returns the default TCP port of the origin scheme.
func (o EgressOrigin) DefaultPort() uint16 {
	if o.Scheme == egressSchemeHTTP {
		return defaultHTTPPort
	}
	return defaultHTTPSPort
}

// AuthorityHost returns the canonical host, bracketed when it is an IPv6 literal.
func (o EgressOrigin) AuthorityHost() string {
	if o.IPv6 {
		return "[" + o.Host + "]"
	}
	return o.Host
}

// HostPort returns the canonical host and explicit effective port.
func (o EgressOrigin) HostPort() string {
	return o.AuthorityHost() + ":" + strconv.FormatUint(uint64(o.Port), 10)
}

// AllowedByNet reports whether allowNet grants the origin's canonical host and effective port.
func (o EgressOrigin) AllowedByNet(allowNet []string) bool {
	if o.Origin == "" || len(allowNet) == 0 {
		return false
	}
	hostOnly := o.AuthorityHost()
	withPort := o.HostPort()
	isDefaultPort := o.Port == o.DefaultPort()
	for _, entry := range allowNet {
		if entry == withPort || (isDefaultPort && entry == hostOnly) {
			return true
		}
	}
	return false
}

// ParseEgressOrigin canonicalizes an authored origin and requires an explicit port on loopback HTTP.
func ParseEgressOrigin(raw string) (EgressOrigin, error) {
	return parseEgressOrigin(raw, true)
}

// ParseCanonicalEgressOrigin parses an already-canonicalized origin where default ports are omitted.
func ParseCanonicalEgressOrigin(raw string) (EgressOrigin, error) {
	parsed, err := parseEgressOrigin(raw, false)
	if err != nil || parsed.Origin != raw {
		return EgressOrigin{}, ErrInvalidEgressOrigin
	}
	return parsed, nil
}

func parseEgressOrigin(raw string, requireExplicitHTTPPort bool) (EgressOrigin, error) {
	scheme, authority, err := splitOriginScheme(raw)
	if err != nil {
		return EgressOrigin{}, err
	}
	auth, err := splitOriginAuthority(authority)
	if err != nil {
		return EgressOrigin{}, err
	}
	port, err := resolveOriginPort(scheme, auth.portText, auth.hasPort)
	if err != nil {
		return EgressOrigin{}, err
	}
	if scheme == egressSchemeHTTP &&
		(auth.ipv6 || auth.host != loopbackIPv4Host || (requireExplicitHTTPPort && !auth.hasPort)) {
		return EgressOrigin{}, ErrInvalidEgressOrigin
	}
	parsed := EgressOrigin{Scheme: scheme, Host: auth.host, Port: port, IPv6: auth.ipv6}
	parsed.Origin = parsed.Scheme + "://" + parsed.AuthorityHost()
	if parsed.Port != parsed.DefaultPort() {
		parsed.Origin = parsed.Scheme + "://" + parsed.HostPort()
	}
	return parsed, nil
}

type originAuthority struct {
	host     string
	portText string
	ipv6     bool
	hasPort  bool
}

func splitOriginScheme(raw string) (scheme, authority string, err error) {
	if raw == "" || !allVisibleASCII(raw) {
		return "", "", ErrInvalidEgressOrigin
	}
	schemePart, rest, hasSep := strings.Cut(raw, "://")
	if !hasSep || rest == "" || strings.ContainsAny(rest, "/?#@\\%") {
		return "", "", ErrInvalidEgressOrigin
	}
	lower := strings.ToLower(schemePart)
	if lower != egressSchemeHTTP && lower != egressSchemeHTTPS {
		return "", "", ErrInvalidEgressOrigin
	}
	return lower, rest, nil
}

func splitOriginAuthority(authority string) (originAuthority, error) {
	if strings.HasPrefix(authority, "[") {
		return parseBracketedOriginHost(authority)
	}
	hostPart, portPart, hasColon := strings.Cut(authority, ":")
	if hasColon && (portPart == "" || strings.Contains(portPart, ":")) {
		return originAuthority{}, ErrInvalidEgressOrigin
	}
	canonicalHost, err := canonicalizeOriginHost(hostPart)
	if err != nil {
		return originAuthority{}, err
	}
	return originAuthority{host: canonicalHost, portText: portPart, hasPort: hasColon}, nil
}

func parseBracketedOriginHost(authority string) (originAuthority, error) {
	addrText, tail, closed := strings.Cut(authority[1:], "]")
	if !closed || addrText == "" {
		return originAuthority{}, ErrInvalidEgressOrigin
	}
	addr, parseErr := netip.ParseAddr(addrText)
	if parseErr != nil || !addr.Is6() || addr.Zone() != "" {
		return originAuthority{}, ErrInvalidEgressOrigin
	}
	if tail == "" {
		return originAuthority{host: addr.String(), ipv6: true}, nil
	}
	if !strings.HasPrefix(tail, ":") || len(tail) == 1 {
		return originAuthority{}, ErrInvalidEgressOrigin
	}
	return originAuthority{host: addr.String(), portText: tail[1:], ipv6: true, hasPort: true}, nil
}

func canonicalizeOriginHost(hostPart string) (string, error) {
	if hostPart == "" || strings.HasPrefix(hostPart, ".") || strings.HasSuffix(hostPart, ".") {
		return "", ErrInvalidEgressOrigin
	}
	if addr, err := netip.ParseAddr(hostPart); err == nil {
		if !addr.Is4() || hostPart != addr.String() {
			return "", ErrInvalidEgressOrigin
		}
		return addr.String(), nil
	}
	lower := strings.ToLower(hostPart)
	if !validASCIIDNSName(lower) {
		return "", ErrInvalidEgressOrigin
	}
	return lower, nil
}

func resolveOriginPort(scheme, portText string, hasPort bool) (uint16, error) {
	if !hasPort {
		if scheme == egressSchemeHTTP {
			return defaultHTTPPort, nil
		}
		return defaultHTTPSPort, nil
	}
	for i := range len(portText) {
		if portText[i] < '0' || portText[i] > '9' {
			return 0, ErrInvalidEgressOrigin
		}
	}
	parsed, err := strconv.ParseUint(portText, 10, tcpPortBitWidth)
	if err != nil || parsed == 0 {
		return 0, ErrInvalidEgressOrigin
	}
	return uint16(parsed), nil
}

func validASCIIDNSName(host string) bool {
	if len(host) > maxDNSNameBytes {
		return false
	}
	labels := strings.Split(host, ".")
	for _, label := range labels {
		if !validASCIIDNSLabel(label) {
			return false
		}
	}
	last := labels[len(labels)-1]
	for i := range len(last) {
		if last[i] >= 'a' && last[i] <= 'z' {
			return true
		}
	}
	return false
}

func validASCIIDNSLabel(label string) bool {
	if label == "" || len(label) > maxDNSLabelBytes || label[0] == '-' || label[len(label)-1] == '-' {
		return false
	}
	for i := range len(label) {
		ch := label[i]
		isAlphaNum := (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
		if !isAlphaNum && ch != '-' {
			return false
		}
	}
	return true
}

func allVisibleASCII(s string) bool {
	for i := range len(s) {
		if s[i] < minVisibleASCII || s[i] > maxVisibleASCII {
			return false
		}
	}
	return true
}
