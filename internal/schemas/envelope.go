package schemas

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"maps"
	"math"
	"slices"
	"strconv"

	"github.com/dostark/exaix-go/internal/leaf"
)

// Bounds and supported version for the authority envelope.
const (
	EnvelopeVersion1 = 1
	MaxEnvelopeBytes = 1 << 16
	MaxEnvelopeDepth = 8
)

const (
	// Config keys.
	authorityVersionKey = "schema_version"
	authorityBindingKey = "binding_id"
	authorityDigestKey  = "digest"
	authoritySkillsKey  = "skills"
	authorityRootsKey   = "portal_roots"
)

// DigestSpec identifies top-level authority members excluded from hashing or treated as sets.
type DigestSpec struct {
	Exclude []string
	Sets    []string
}

// AuthorityBindingsDigestSpec returns the exclusions and sets of the authority binding contract.
func AuthorityBindingsDigestSpec() DigestSpec {
	return DigestSpec{
		Exclude: []string{authorityBindingKey, authorityDigestKey},
		Sets:    []string{authoritySkillsKey, authorityRootsKey},
	}
}

func authorityEnvelopeKeys() []string {
	return []string{
		authorityVersionKey, authorityBindingKey, authorityDigestKey, "operator_policy_revision",
		"principal_grant_revision", "entitlement_revision", "approved_plan", "blueprint",
		authoritySkillsKey, "security_mode", authorityRootsKey, "worker", "route",
	}
}

// DecodeAuthorityEnvelope accepts a bounded JSON object with schema_version 1.
// It rejects duplicate names throughout and unknown top-level names.
// Member names are case-sensitive. Integral numbers must be safe integers.
// Callers validate required binding claims and authorize their use.
func DecodeAuthorityEnvelope(raw []byte) (Value, error) {
	value, err := DecodeJSON(raw, Limits{MaxDocumentBytes: MaxEnvelopeBytes, MaxNestingDepth: MaxEnvelopeDepth})
	if err != nil {
		return Value{}, err
	}
	if value.Kind != KindMap {
		return Value{}, envelopeIssue(nil, IssueInvalidType, "expected an authority envelope object")
	}
	if _, issues := ValidateObjectKeys(value.Fields, authorityEnvelopeKeys(), UnknownKeysStrict, nil); len(issues) > 0 {
		return Value{}, &ValidationError{Issues: issues}
	}
	if err := checkEnvelopeVersion(value.Fields[authorityVersionKey]); err != nil {
		return Value{}, err
	}
	if err := checkEnvelopeNumbers(value, nil); err != nil {
		return Value{}, err
	}
	return value, nil
}

func checkEnvelopeVersion(version Value) error {
	path := Path{KeySeg(authorityVersionKey)}
	if version.Kind != KindInt {
		return envelopeIssue(path, IssueInvalidType, "expected an integer schema version")
	}
	if version.Number != strconv.Itoa(EnvelopeVersion1) {
		return envelopeIssue(path, IssueInvalidValue, "unsupported authority envelope version")
	}
	return nil
}

func checkEnvelopeNumbers(value Value, path Path) error {
	if value.Kind == KindInt || value.Kind == KindFloat {
		number, err := strconv.ParseFloat(value.Number, floatBits)
		if err != nil || (math.Trunc(number) == number && math.Abs(number) > maxSafeInteger) {
			return envelopeIssue(path, IssueInvalidValue, "authority envelope number is outside the supported range")
		}
	}
	for _, key := range slices.Sorted(maps.Keys(value.Fields)) {
		if err := checkEnvelopeNumbers(value.Fields[key], path.Append(KeySeg(key))); err != nil {
			return err
		}
	}
	for index, child := range value.Items {
		if err := checkEnvelopeNumbers(child, path.Append(IndexSeg(index))); err != nil {
			return err
		}
	}
	return nil
}

func envelopeIssue(path Path, code IssueCode, message string) error {
	return &ValidationError{Issues: []Issue{{Path: path, Code: code, Message: message}}}
}

// EnvelopeDigest returns lowercase SHA-256 of the RFC 8785 authority envelope.
// It applies DecodeAuthorityEnvelope before processing the digest spec.
// Excluded members are omitted. Set arrays are sorted by canonical bytes.
// Duplicate set elements fail. Other arrays preserve their order.
// The version always participates in the digest.
// Callers use the same spec to generate and verify a digest.
func EnvelopeDigest(raw []byte, spec DigestSpec) (leaf.Digest, error) {
	envelope, err := DecodeAuthorityEnvelope(raw)
	if err != nil {
		return "", err
	}
	if specErr := validateDigestSpec(spec); specErr != nil {
		return "", specErr
	}
	var members map[string]jsontext.Value
	if decodeErr := jsonv2.Unmarshal(raw, &members); decodeErr != nil {
		return "", envelopeIssue(nil, IssueSyntaxError, "could not read envelope members")
	}
	for _, name := range spec.Exclude {
		delete(members, name)
	}
	if setErr := canonicalizeEnvelopeSets(members, envelope, spec.Sets); setErr != nil {
		return "", setErr
	}
	canonical, err := jsonv2.Marshal(members)
	if err != nil {
		return "", envelopeIssue(nil, IssueInvalidValue, "could not serialize envelope members")
	}
	value := jsontext.Value(canonical)
	if err := value.Canonicalize(); err != nil {
		return "", envelopeIssue(nil, IssueInvalidValue, "could not canonicalize authority envelope")
	}
	hash := sha256.Sum256(value)
	return leaf.Digest(hex.EncodeToString(hash[:])), nil
}

func validateDigestSpec(spec DigestSpec) error {
	known := authorityEnvelopeKeys()
	seen := make(map[string]struct{}, len(spec.Exclude)+len(spec.Sets))
	for _, group := range [][]string{spec.Exclude, spec.Sets} {
		for _, name := range group {
			if name == authorityVersionKey || !slices.Contains(known, name) {
				return envelopeIssue(nil, IssueInvalidValue, "digest spec names an unsupported member")
			}
			if _, exists := seen[name]; exists {
				return envelopeIssue(nil, IssueInvalidValue, "digest spec repeats a member")
			}
			seen[name] = struct{}{}
		}
	}
	return nil
}

func canonicalizeEnvelopeSets(members map[string]jsontext.Value, envelope Value, sets []string) error {
	for _, name := range sets {
		raw, ok := members[name]
		if !ok {
			continue
		}
		path := Path{KeySeg(name)}
		if envelope.Fields[name].Kind != KindList {
			return envelopeIssue(path, IssueInvalidType, "expected a set array")
		}
		sorted, err := canonicalSet(raw, path)
		if err != nil {
			return err
		}
		members[name] = sorted
	}
	return nil
}

func canonicalSet(raw jsontext.Value, path Path) (jsontext.Value, error) {
	var items []jsontext.Value
	if err := jsonv2.Unmarshal(raw, &items); err != nil {
		return nil, envelopeIssue(path, IssueInvalidValue, "could not read set array")
	}
	for index := range items {
		if err := items[index].Canonicalize(); err != nil {
			itemPath := path.Append(IndexSeg(index))
			return nil, envelopeIssue(itemPath, IssueInvalidValue, "could not canonicalize set element")
		}
	}
	slices.SortFunc(items, func(a, b jsontext.Value) int { return bytes.Compare(a, b) })
	for index, item := range items {
		if index > 0 && bytes.Equal(items[index-1], item) {
			return nil, envelopeIssue(path, IssueInvalidValue, "duplicate set element")
		}
	}
	encoded, err := jsonv2.Marshal(items)
	if err != nil {
		return nil, envelopeIssue(path, IssueInvalidValue, "could not serialize set array")
	}
	return encoded, nil
}
