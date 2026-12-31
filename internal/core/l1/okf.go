package l1

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrOKFInvalid reports an OKF Markdown document or entry that fails validation.
var ErrOKFInvalid = errors.New("okf_invalid")

// OKFStatus is the lifecycle state of a git-tracked OKF memory entry.
type OKFStatus string

// Closed set of valid OKF entry statuses.
const (
	OKFStatusPending    OKFStatus = "pending"
	OKFStatusActive     OKFStatus = "active"
	OKFStatusStale      OKFStatus = "stale"
	OKFStatusSuperseded OKFStatus = "superseded"
	OKFStatusDeleted    OKFStatus = "deleted"
)

const (
	okfKeyID         = "id"
	okfKeyTraceID    = "trace_id"
	okfKeyPortal     = "portal"
	okfKeyCodeHash   = "code_hash"
	okfKeyTrustLevel = "trust_level"
	okfKeySource     = "source"
	okfKeyStatus     = "status"
	okfKeySupersedes = "supersedes"
	okfKeyTitle      = "title"
	okfKeyTags       = "tags"
	okfKeyCreatedAt  = "created_at"
	okfKeyPrincipal  = "principal"

	okfFrontmatterFence = "---"
	okfHeadingPrefix    = "# "
)

const (
	okfTrustRankUnknown = iota - 1
	okfTrustRankUntrusted
	okfTrustRankRunDerived
	okfTrustRankImported
	okfTrustRankOperator
	okfTrustRankOperatorVerified
)

// OKFEntry represents one git-tracked OKF YAML+Markdown memory entry.
type OKFEntry struct {
	ID         string
	TraceID    string
	Portal     string
	CodeHash   string
	TrustLevel schemas.MemoryTrust
	Source     string
	Status     OKFStatus
	Supersedes string
	Title      string
	Tags       []string
	CreatedAt  string
	Principal  string
	Body       string
}

// ParseOKFStatus parses raw into a closed OKFStatus value, failing closed on unknown values.
func ParseOKFStatus(raw string) (OKFStatus, bool) {
	switch OKFStatus(raw) {
	case OKFStatusPending, OKFStatusActive, OKFStatusStale, OKFStatusSuperseded, OKFStatusDeleted:
		return OKFStatus(raw), true
	default:
		return "", false
	}
}

// ParseOKFEntry decodes one YAML+Markdown OKF document using bounded schemas.DecodeYAML.
func ParseOKFEntry(raw []byte) (OKFEntry, error) {
	if !utf8.Valid(raw) {
		return OKFEntry{}, fmt.Errorf("%w: invalid utf-8", ErrOKFInvalid)
	}
	normalized := strings.ReplaceAll(string(raw), "\r\n", "\n")
	frontmatter, body, found := splitFrontmatter(normalized)
	if !found {
		return OKFEntry{}, fmt.Errorf("%w: missing frontmatter", ErrOKFInvalid)
	}
	val, err := schemas.DecodeYAML([]byte(frontmatter), schemas.DefaultLimits())
	if err != nil {
		return OKFEntry{}, fmt.Errorf("%w: %w", ErrOKFInvalid, err)
	}
	if val.Kind != schemas.KindMap {
		return OKFEntry{}, fmt.Errorf("%w: frontmatter must be a mapping", ErrOKFInvalid)
	}
	return buildOKFEntry(val.Fields, strings.TrimSpace(body))
}

func buildOKFEntry(fields map[string]schemas.Value, body string) (OKFEntry, error) {
	if err := rejectUnknownOKFKeys(fields); err != nil {
		return OKFEntry{}, err
	}
	entry := OKFEntry{
		TrustLevel: schemas.MemoryTrustUntrusted,
		Status:     OKFStatusPending,
		Body:       body,
	}
	if err := populateOKFStrings(fields, &entry); err != nil {
		return OKFEntry{}, err
	}
	if err := populateOKFEnumsAndTags(fields, &entry); err != nil {
		return OKFEntry{}, err
	}
	if entry.Title == "" {
		entry.Title = deriveOKFTitle(entry.ID, entry.Body)
	}
	if err := validateOKFEntry(entry); err != nil {
		return OKFEntry{}, err
	}
	return entry, nil
}

func rejectUnknownOKFKeys(fields map[string]schemas.Value) error {
	for key := range fields {
		switch key {
		case okfKeyID, okfKeyTraceID, okfKeyPortal, okfKeyCodeHash,
			okfKeyTrustLevel, okfKeySource, okfKeyStatus, okfKeySupersedes,
			okfKeyTitle, okfKeyTags, okfKeyCreatedAt, okfKeyPrincipal:
		default:
			return fmt.Errorf("%w: unknown key %q", ErrOKFInvalid, key)
		}
	}
	return nil
}

func populateOKFStrings(fields map[string]schemas.Value, entry *OKFEntry) error {
	targets := []struct {
		key string
		dst *string
	}{
		{okfKeyID, &entry.ID},
		{okfKeyTraceID, &entry.TraceID},
		{okfKeyPortal, &entry.Portal},
		{okfKeyCodeHash, &entry.CodeHash},
		{okfKeySource, &entry.Source},
		{okfKeySupersedes, &entry.Supersedes},
		{okfKeyTitle, &entry.Title},
		{okfKeyCreatedAt, &entry.CreatedAt},
		{okfKeyPrincipal, &entry.Principal},
	}
	for _, target := range targets {
		val, ok := fields[target.key]
		if !ok || val.Kind == schemas.KindNull {
			continue
		}
		if val.Kind != schemas.KindString {
			return fmt.Errorf("%w: %s must be string", ErrOKFInvalid, target.key)
		}
		*target.dst = val.Text
	}
	return nil
}

func populateOKFEnumsAndTags(fields map[string]schemas.Value, entry *OKFEntry) error {
	if err := populateOKFStatus(fields, entry); err != nil {
		return err
	}
	if err := populateOKFTrust(fields, entry); err != nil {
		return err
	}
	return populateOKFTags(fields, entry)
}

func populateOKFStatus(fields map[string]schemas.Value, entry *OKFEntry) error {
	val, ok := fields[okfKeyStatus]
	if !ok || val.Kind == schemas.KindNull {
		return nil
	}
	if val.Kind != schemas.KindString {
		return fmt.Errorf("%w: status must be string", ErrOKFInvalid)
	}
	parsed, valid := ParseOKFStatus(val.Text)
	if !valid {
		return fmt.Errorf("%w: invalid status %q", ErrOKFInvalid, val.Text)
	}
	entry.Status = parsed
	return nil
}

func populateOKFTrust(fields map[string]schemas.Value, entry *OKFEntry) error {
	val, ok := fields[okfKeyTrustLevel]
	if !ok || val.Kind == schemas.KindNull {
		return nil
	}
	if val.Kind != schemas.KindString {
		return fmt.Errorf("%w: trust_level must be string", ErrOKFInvalid)
	}
	trust, valid := parseStrictMemoryTrust(val.Text)
	if !valid {
		return fmt.Errorf("%w: invalid trust_level %q", ErrOKFInvalid, val.Text)
	}
	entry.TrustLevel = trust
	return nil
}

func populateOKFTags(fields map[string]schemas.Value, entry *OKFEntry) error {
	val, ok := fields[okfKeyTags]
	if !ok || val.Kind == schemas.KindNull {
		return nil
	}
	tags, err := parseOKFTags(val)
	if err != nil {
		return err
	}
	entry.Tags = tags
	return nil
}

func parseStrictMemoryTrust(raw string) (schemas.MemoryTrust, bool) {
	switch schemas.MemoryTrust(raw) {
	case schemas.MemoryTrustUntrusted,
		schemas.MemoryTrustOperator,
		schemas.MemoryTrustOperatorVerified,
		schemas.MemoryTrustRunDerived,
		schemas.MemoryTrustImported:
		return schemas.MemoryTrust(raw), true
	default:
		return "", false
	}
}

func parseOKFTags(val schemas.Value) ([]string, error) {
	if val.Kind != schemas.KindList {
		return nil, fmt.Errorf("%w: tags must be list", ErrOKFInvalid)
	}
	tags := make([]string, 0, len(val.Items))
	for _, item := range val.Items {
		if item.Kind != schemas.KindString {
			return nil, fmt.Errorf("%w: tag must be string", ErrOKFInvalid)
		}
		if hasControlRune(item.Text) {
			return nil, fmt.Errorf("%w: tag contains control character", ErrOKFInvalid)
		}
		trimmed := strings.TrimSpace(item.Text)
		if trimmed != "" {
			tags = append(tags, trimmed)
		}
	}
	return tags, nil
}

func validateOKFEntry(entry OKFEntry) error {
	if strings.TrimSpace(entry.ID) == "" || hasControlRune(entry.ID) {
		return fmt.Errorf("%w: invalid id", ErrOKFInvalid)
	}
	if _, ok := ParseOKFStatus(string(entry.Status)); !ok {
		return fmt.Errorf("%w: invalid status %q", ErrOKFInvalid, entry.Status)
	}
	if _, ok := parseStrictMemoryTrust(string(entry.TrustLevel)); !ok {
		return fmt.Errorf("%w: invalid trust_level %q", ErrOKFInvalid, entry.TrustLevel)
	}
	if entry.Supersedes != "" && entry.Supersedes == entry.ID {
		return fmt.Errorf("%w: entry cannot supersede itself", ErrOKFInvalid)
	}
	metadataFields := []string{
		entry.TraceID, entry.Portal, entry.CodeHash, entry.Source,
		entry.Supersedes, entry.Title, entry.CreatedAt, entry.Principal,
	}
	if slices.ContainsFunc(metadataFields, hasControlRune) {
		return fmt.Errorf("%w: control character in metadata", ErrOKFInvalid)
	}
	if slices.ContainsFunc(entry.Tags, hasControlRune) {
		return fmt.Errorf("%w: tag contains control character", ErrOKFInvalid)
	}
	return nil
}

func deriveOKFTitle(id, body string) string {
	for line := range strings.SplitSeq(body, "\n") {
		trimmed := strings.TrimSpace(line)
		if heading, ok := strings.CutPrefix(trimmed, okfHeadingPrefix); ok {
			if clean := strings.TrimSpace(heading); clean != "" && !hasControlRune(clean) {
				return clean
			}
		}
	}
	return id
}

func hasControlRune(text string) bool {
	for _, r := range text {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

// FormatOKFEntry serializes one validated OKFEntry to canonical YAML+Markdown bytes.
func FormatOKFEntry(entry OKFEntry) ([]byte, error) {
	if entry.Status == "" {
		entry.Status = OKFStatusPending
	}
	if entry.TrustLevel == "" {
		entry.TrustLevel = schemas.MemoryTrustUntrusted
	}
	if err := validateOKFEntry(entry); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString(okfFrontmatterFence + "\n")
	writeOKFField(&b, okfKeyID, entry.ID)
	writeOptionalOKFField(&b, okfKeyTraceID, entry.TraceID)
	writeOptionalOKFField(&b, okfKeyPortal, entry.Portal)
	writeOptionalOKFField(&b, okfKeyCodeHash, entry.CodeHash)
	writeOKFField(&b, okfKeyTrustLevel, string(entry.TrustLevel))
	writeOptionalOKFField(&b, okfKeySource, entry.Source)
	writeOKFField(&b, okfKeyStatus, string(entry.Status))
	writeOptionalOKFField(&b, okfKeySupersedes, entry.Supersedes)
	writeOptionalOKFField(&b, okfKeyTitle, entry.Title)
	writeOptionalOKFField(&b, okfKeyCreatedAt, entry.CreatedAt)
	writeOptionalOKFField(&b, okfKeyPrincipal, entry.Principal)
	if len(entry.Tags) > 0 {
		quoted := make([]string, 0, len(entry.Tags))
		for _, tag := range entry.Tags {
			quoted = append(quoted, strconv.Quote(tag))
		}
		b.WriteString(okfKeyTags + ": [" + strings.Join(quoted, ", ") + "]\n")
	}
	b.WriteString(okfFrontmatterFence + "\n")
	if body := strings.TrimSpace(entry.Body); body != "" {
		b.WriteString("\n" + body + "\n")
	}
	return []byte(b.String()), nil
}

func writeOKFField(b *strings.Builder, key, value string) {
	b.WriteString(key + ": " + strconv.Quote(value) + "\n")
}

func writeOptionalOKFField(b *strings.Builder, key, value string) {
	if value != "" {
		writeOKFField(b, key, value)
	}
}

// SupersedeOKFEntry constructs a replacement OKF entry that supersedes prior without mutating prior.
func SupersedeOKFEntry(prior, replacement OKFEntry) (OKFEntry, error) {
	if strings.TrimSpace(prior.ID) == "" || strings.TrimSpace(replacement.ID) == "" {
		return OKFEntry{}, fmt.Errorf("%w: supersede requires non-empty ids", ErrOKFInvalid)
	}
	if prior.ID == replacement.ID {
		return OKFEntry{}, fmt.Errorf("%w: replacement id must differ from prior id", ErrOKFInvalid)
	}
	next := replacement
	next.Supersedes = prior.ID
	if next.Portal == "" {
		next.Portal = prior.Portal
	}
	if next.Status == "" {
		next.Status = OKFStatusPending
	}
	if next.TrustLevel == "" {
		next.TrustLevel = schemas.MemoryTrustUntrusted
	}
	if err := validateOKFEntry(next); err != nil {
		return OKFEntry{}, err
	}
	return next, nil
}

func okfTrustRank(trust schemas.MemoryTrust) int {
	switch trust {
	case schemas.MemoryTrustUntrusted:
		return okfTrustRankUntrusted
	case schemas.MemoryTrustRunDerived:
		return okfTrustRankRunDerived
	case schemas.MemoryTrustImported:
		return okfTrustRankImported
	case schemas.MemoryTrustOperator:
		return okfTrustRankOperator
	case schemas.MemoryTrustOperatorVerified:
		return okfTrustRankOperatorVerified
	default:
		return okfTrustRankUnknown
	}
}

func canSupersedeOKF(superseder, target OKFEntry) bool {
	if superseder.Supersedes == "" || superseder.Supersedes != target.ID {
		return false
	}
	if superseder.Status == OKFStatusPending || superseder.Status == OKFStatusDeleted {
		return false
	}
	if superseder.TrustLevel == schemas.MemoryTrustUntrusted {
		return false
	}
	if superseder.Portal != target.Portal {
		return false
	}
	supersederRank := okfTrustRank(superseder.TrustLevel)
	targetRank := okfTrustRank(target.TrustLevel)
	return supersederRank >= okfTrustRankUntrusted && supersederRank >= targetRank
}

// ResolveOKFSupersedeChain returns a copy of entries where any entry targeted by a non-pending,
// non-deleted, non-untrusted, same-portal entry with equal or higher trust rank is marked
// OKFStatusSuperseded.
func ResolveOKFSupersedeChain(entries []OKFEntry) []OKFEntry {
	superseders := make(map[string][]OKFEntry)
	for _, entry := range entries {
		if entry.Supersedes == "" || entry.Status == OKFStatusPending || entry.Status == OKFStatusDeleted {
			continue
		}
		if entry.TrustLevel == schemas.MemoryTrustUntrusted {
			continue
		}
		superseders[entry.Supersedes] = append(superseders[entry.Supersedes], entry)
	}
	resolved := slices.Clone(entries)
	for i := range resolved {
		if resolved[i].Status == OKFStatusDeleted {
			continue
		}
		for _, candidate := range superseders[resolved[i].ID] {
			if canSupersedeOKF(candidate, resolved[i]) {
				resolved[i].Status = OKFStatusSuperseded
				break
			}
		}
	}
	return resolved
}

// IsOKFCodeHashStale reports whether entry carries a code_hash anchor that differs from currentCodeHash.
func IsOKFCodeHashStale(entry OKFEntry, currentCodeHash string) bool {
	anchor := strings.TrimSpace(entry.CodeHash)
	current := strings.TrimSpace(currentCodeHash)
	if anchor == "" || current == "" {
		return false
	}
	return anchor != current
}

// ApplyOKFStaleness transitions an active entry to OKFStatusStale when its code_hash anchor is stale.
func ApplyOKFStaleness(entry OKFEntry, currentCodeHash string) OKFEntry {
	if entry.Status == OKFStatusActive && IsOKFCodeHashStale(entry, currentCodeHash) {
		entry.Status = OKFStatusStale
	}
	return entry
}
