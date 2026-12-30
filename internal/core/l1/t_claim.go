package l1

import (
	"slices"
	"strings"

	"github.com/dostark/exaix-go/internal/core/l0"
	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

const maxTClaimDriftRowBytes = 8192

// TClaimDriftState is the strict bounded payload of one t_claim.drift journal row.
type TClaimDriftState struct {
	RunID            leaf.RunID            `json:"run_id"`
	SubmittedBaseSHA string                `json:"submitted_base_sha"`
	CurrentBaseSHA   string                `json:"current_base_sha"`
	Entries          []l0.DriftNoticeEntry `json:"entries"`
	Additions        int                   `json:"additions"`
	Deletions        int                   `json:"deletions"`
}

// DecodeTClaimDriftState decodes one t_claim.drift payload under strict keys and drift bounds.
func DecodeTClaimDriftState(raw []byte, limits schemas.Limits) (TClaimDriftState, error) {
	if len(raw) > maxTClaimDriftRowBytes {
		return TClaimDriftState{}, invalidDecodedField("t_claim.drift")
	}
	var state TClaimDriftState
	if err := schemas.DecodeJSONStruct(raw, &state, limits, true); err != nil {
		return TClaimDriftState{}, err
	}
	if _, err := leaf.ParseRunID(string(state.RunID)); err != nil {
		return TClaimDriftState{}, invalidDecodedField("run_id")
	}
	if !validTClaimBaseSHA(state.SubmittedBaseSHA) || !validTClaimBaseSHA(state.CurrentBaseSHA) {
		return TClaimDriftState{}, invalidDecodedField("base_sha")
	}
	notice, err := l0.EvaluateDriftNotice(state.Entries)
	if err != nil {
		return TClaimDriftState{}, invalidDecodedField("entries")
	}
	if !slices.Equal(notice.Entries, state.Entries) || notice.Additions != state.Additions ||
		notice.Deletions != state.Deletions {
		return TClaimDriftState{}, invalidDecodedField("entries")
	}
	return state, nil
}

func validTClaimBaseSHA(raw string) bool {
	if len(raw) != 40 && len(raw) != 64 || raw == strings.Repeat("0", len(raw)) {
		return false
	}
	for index := range len(raw) {
		c := raw[index]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
