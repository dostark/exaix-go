package credential

import (
	"context"
	"errors"
)

type chainResolver struct {
	sources []Source
}

// NewResolver queries sources in order and falls through only on ErrNotFound.
func NewResolver(sources ...Source) Source {
	kept := make([]Source, 0, len(sources))
	for _, src := range sources {
		if src != nil {
			kept = append(kept, src)
		}
	}
	return chainResolver{sources: kept}
}

func (r chainResolver) Lookup(ctx context.Context, name string) (LookupResult, error) {
	if err := ctx.Err(); err != nil {
		return LookupResult{Source: SourceNone}, err
	}
	if !ValidCredentialName(name) {
		return LookupResult{Source: SourceNone}, ErrUnavailable
	}
	if len(r.sources) == 0 {
		return LookupResult{Source: SourceNone}, ErrNotFound
	}
	last := LookupResult{Source: SourceNone}
	for _, src := range r.sources {
		if err := ctx.Err(); err != nil {
			return last, err
		}
		res, err := src.Lookup(ctx, name)
		if err == nil {
			if res.Secret.IsZero() {
				return LookupResult{Source: res.Source}, ErrUnavailable
			}
			return res, nil
		}
		if errors.Is(err, ErrNotFound) {
			last = LookupResult{Source: res.Source}
			continue
		}
		return LookupResult{Source: res.Source}, err
	}
	return last, ErrNotFound
}
