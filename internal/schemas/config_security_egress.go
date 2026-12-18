package schemas

import (
	"fmt"
	"slices"

	"github.com/dostark/exaix-go/internal/leaf"
)

const (
	// Config keys.
	keyEgress            = "egress"
	keyMaxPayloadBytes   = "max_payload_bytes"
	keyDestinations      = "destinations"
	keyOrigin            = "origin"
	keyPurposes          = "purposes"
	keyMaxClassification = "max_classification"

	// Patterns.
	egressDestinationIDPattern = `^[a-z0-9][a-z0-9-]{0,62}$`

	// DefaultEgressMaxPayloadBytes is the default 4 MiB outbound payload ceiling.
	DefaultEgressMaxPayloadBytes = 4 << 20
	// MinEgressMaxPayloadBytes is the smallest configurable outbound payload ceiling.
	MinEgressMaxPayloadBytes = 1024
	// MaxEgressMaxPayloadBytes is the largest configurable outbound payload ceiling.
	MaxEgressMaxPayloadBytes = 16 << 20
)

// SecurityConfig holds the [security] configuration block.
type SecurityConfig struct {
	Egress SecurityEgressConfig
}

// SecurityEgressConfig holds the [security.egress] outbound destination registry and payload cap.
type SecurityEgressConfig struct {
	MaxPayloadBytes int
	Destinations    []EgressDestination
}

// EgressDestination describes one approved outbound destination origin.
type EgressDestination struct {
	ID                string
	Origin            string
	Purposes          []leaf.EgressPurpose
	MaxClassification leaf.DataClassification
	MaxCostPerDay     *float64
}

func defaultSecurityConfig() SecurityConfig {
	return SecurityConfig{Egress: defaultSecurityEgressConfig()}
}

func defaultSecurityEgressConfig() SecurityEgressConfig {
	return SecurityEgressConfig{
		MaxPayloadBytes: DefaultEgressMaxPayloadBytes,
		Destinations:    []EgressDestination{},
	}
}

func decodeSecurityConfig(
	val Value, fallback SecurityConfig, base Path, issues []Issue,
) (SecurityConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(val, []string{keyEgress}, UnknownKeysStrict, base)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.Egress, issues = decodeConfigBlock(
		kept, keyEgress, out.Egress, base, issues, decodeSecurityEgressConfig,
	)
	return out, issues
}

func decodeSecurityEgressConfig(
	val Value, fallback SecurityEgressConfig, base Path, issues []Issue,
) (SecurityEgressConfig, []Issue) {
	kept, kIssues := decodeObjectKeys(
		val, []string{keyMaxPayloadBytes, keyDestinations}, UnknownKeysStrict, base,
	)
	issues = append(issues, kIssues...)
	if val.Kind != KindMap {
		return fallback, issues
	}
	out := fallback
	out.MaxPayloadBytes, issues = optionalIntDefault(
		kept, keyMaxPayloadBytes, out.MaxPayloadBytes,
		rangeInt(MinEgressMaxPayloadBytes, MaxEgressMaxPayloadBytes), base, issues,
	)
	if dv, ok := kept[keyDestinations]; ok {
		out.Destinations, issues = decodeEgressDestinations(dv, base.Append(KeySeg(keyDestinations)), issues)
	}
	return out, issues
}

func decodeEgressDestinations(val Value, base Path, issues []Issue) ([]EgressDestination, []Issue) {
	if val.Kind != KindList {
		return []EgressDestination{}, append(issues, Issue{
			Path: base, Code: IssueInvalidType, Message: msgExpectedArray,
		})
	}
	seenIDs := make(map[string]bool, len(val.Items))
	seenOrigins := make(map[string]bool, len(val.Items))
	out := make([]EgressDestination, 0, len(val.Items))
	for i, item := range val.Items {
		itemPath := base.Append(IndexSeg(i))
		dest, err := decodeEgressDestinationValue(item, itemPath)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		dup := false
		if seenIDs[dest.ID] {
			dup = true
			issues = append(issues, Issue{
				Path:    itemPath.Append(KeySeg(keyID2)),
				Code:    IssueCustom,
				Message: fmt.Sprintf("duplicate destination id %q", dest.ID),
			})
		}
		if seenOrigins[dest.Origin] {
			dup = true
			issues = append(issues, Issue{
				Path:    itemPath.Append(KeySeg(keyOrigin)),
				Code:    IssueCustom,
				Message: fmt.Sprintf("duplicate destination origin %q", dest.Origin),
			})
		}
		seenIDs[dest.ID] = true
		seenOrigins[dest.Origin] = true
		if !dup {
			out = append(out, dest)
		}
	}
	return out, issues
}

func decodeEgressDestinationValue(val Value, base Path) (EgressDestination, error) {
	known := []string{keyID2, keyOrigin, keyPurposes, keyMaxClassification, keyMaxCostPerDay}
	kept, issues := decodeObjectKeys(val, known, UnknownKeysStrict, base)
	if val.Kind != KindMap {
		return EgressDestination{}, &ValidationError{Issues: issues}
	}
	var out EgressDestination
	out.ID, issues = requirePatternString(kept, keyID2, egressDestinationIDPattern, base, issues)
	out.Origin, issues = decodeRequiredEgressOrigin(kept, base, issues)
	out.Purposes, issues = decodeRequiredEgressPurposes(kept, base, issues)
	out.MaxClassification, issues = requireEnum(
		kept, keyMaxClassification, leaf.ParseDataClassification, base, issues,
	)
	if rawCost, ok := kept[keyMaxCostPerDay]; ok {
		cost, costIssues := parseFloatBounded(rawCost, base.Append(KeySeg(keyMaxCostPerDay)), floatBounds{gtZero: true})
		issues = append(issues, costIssues...)
		if len(costIssues) == 0 {
			out.MaxCostPerDay = &cost
		}
	}
	if len(issues) > 0 {
		return EgressDestination{}, &ValidationError{Issues: issues}
	}
	return out, nil
}

func decodeRequiredEgressOrigin(fields map[string]Value, base Path, issues []Issue) (string, []Issue) {
	raw, next := requireString(fields, keyOrigin, base, issues)
	if len(next) > len(issues) {
		return "", next
	}
	parsed, err := leaf.ParseEgressOrigin(raw)
	if err != nil {
		return "", append(next, Issue{
			Path:    base.Append(KeySeg(keyOrigin)),
			Code:    IssueInvalidString,
			Message: err.Error(),
		})
	}
	return parsed.Origin, next
}

func decodeRequiredEgressPurposes(
	fields map[string]Value, base Path, issues []Issue,
) ([]leaf.EgressPurpose, []Issue) {
	p := base.Append(KeySeg(keyPurposes))
	v, ok := fields[keyPurposes]
	if !ok || v.Kind != KindList {
		return nil, append(issues, Issue{Path: p, Code: IssueInvalidType, Message: msgExpectedArray})
	}
	if len(v.Items) == 0 {
		return nil, append(issues, Issue{Path: p, Code: IssueTooSmall, Message: msgMustNotBeEmpty})
	}
	out := make([]leaf.EgressPurpose, 0, len(v.Items))
	for i, elem := range v.Items {
		ep := p.Append(IndexSeg(i))
		parsed, err := parseEnumField(elem, ep, leaf.ParseEgressPurpose)
		if err != nil {
			issues = append(issues, extractIssues(err)...)
			continue
		}
		if slices.Contains(out, parsed) {
			issues = append(issues, Issue{
				Path:    ep,
				Code:    IssueCustom,
				Message: fmt.Sprintf("duplicate egress purpose %q", parsed),
			})
			continue
		}
		out = append(out, parsed)
	}
	return out, issues
}
