package l0

import (
	"errors"

	"github.com/dostark/exaix-go/internal/leaf"
	"github.com/dostark/exaix-go/internal/schemas"
)

// ErrFallbackChainInvalid reports a malformed, cyclic or unbounded fallback chain.
var ErrFallbackChainInvalid = errors.New("fallback_chain_invalid")

// RouteID identifies one provider route by its provider type and model.
type RouteID struct {
	Provider leaf.ProviderType
	Model    string
}

// Key returns the stable map key of a route identity.
func (id RouteID) Key() string {
	return string(id.Provider) + "-" + id.Model
}

// RouteRequest carries the logical call payload that a fallback hop must preserve.
type RouteRequest struct {
	AttemptID      string
	TraceID        string
	Classification leaf.DataClassification
	MaxTokens      *int64
	Temperature    *float64
	Task           string
	Restriction    leaf.RouteRestriction
	Prompt         string
	Round          *ProviderRoundRequest
}

// PlanFallback validates a chain and returns the distinct candidate hops after failed.
// A restricted request on a valid chain returns no candidates.
func PlanFallback(chain []RouteID, failed RouteID, req RouteRequest) ([]RouteID, error) {
	if err := validateFallbackChain(chain, failed); err != nil {
		return nil, err
	}
	if req.Restriction != leaf.RouteRestrictionNone {
		return nil, nil
	}
	for index, candidate := range chain {
		if candidate != failed {
			continue
		}
		if index == len(chain)-1 {
			return []RouteID{}, nil
		}
		out := make([]RouteID, len(chain)-index-1)
		copy(out, chain[index+1:])
		return out, nil
	}
	return nil, ErrFallbackChainInvalid
}

func validateFallbackChain(chain []RouteID, failed RouteID) error {
	if len(chain) == 0 || len(chain) > schemas.MaxFallbackChainLength {
		return ErrFallbackChainInvalid
	}
	seen := make(map[RouteID]struct{}, len(chain))
	failedPresent := false
	for _, id := range chain {
		if id == failed {
			failedPresent = true
		}
		if err := validateRouteID(id); err != nil {
			return err
		}
		if _, duplicate := seen[id]; duplicate {
			return ErrFallbackChainInvalid
		}
		seen[id] = struct{}{}
	}
	if !failedPresent {
		return ErrFallbackChainInvalid
	}
	return nil
}

func validateRouteID(id RouteID) error {
	if id.Provider == "" || id.Model == "" {
		return ErrFallbackChainInvalid
	}
	if _, err := leaf.ParseProviderType(string(id.Provider)); err != nil {
		return ErrFallbackChainInvalid
	}
	return nil
}
