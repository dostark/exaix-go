package schemas

import "github.com/dostark/exaix-go/internal/leaf"

// MemoryTrust classifies where a memory entry came from and how far a consumer may rely on it.
type MemoryTrust string

// MemoryTrust values form the closed set of memory provenance labels.
const (
	MemoryTrustUntrusted        MemoryTrust = "untrusted"
	MemoryTrustOperator         MemoryTrust = "operator"
	MemoryTrustOperatorVerified MemoryTrust = "operator-verified"
	MemoryTrustRunDerived       MemoryTrust = "run-derived"
	MemoryTrustImported         MemoryTrust = "imported"
)

// ParseMemoryTrust returns the trust label for raw, or untrusted for an absent or unknown label.
func ParseMemoryTrust(raw string) MemoryTrust {
	switch MemoryTrust(raw) {
	case MemoryTrustOperator, MemoryTrustOperatorVerified, MemoryTrustRunDerived, MemoryTrustImported:
		return MemoryTrust(raw)
	default:
		return MemoryTrustUntrusted
	}
}

// MemoryProvenance records where one indexed memory entry came from.
type MemoryProvenance struct {
	TraceID   string `json:"trace_id"`
	RunID     string `json:"run_id,omitempty"`
	Principal string `json:"principal"`
	Source    string `json:"source"`
	CreatedAt string `json:"created_at"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

// MemoryHit is one ranked memory search result.
type MemoryHit struct {
	ID         string           `json:"id"`
	Kind       leaf.MemoryType  `json:"kind"`
	Portal     string           `json:"portal,omitempty"`
	Title      string           `json:"title"`
	Snippet    string           `json:"snippet"`
	Tags       []string         `json:"tags"`
	Trust      MemoryTrust      `json:"trust"`
	Provenance MemoryProvenance `json:"provenance"`
	Score      float64          `json:"score"`
}
