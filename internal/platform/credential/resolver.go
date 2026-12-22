package credential

import (
	"context"
	"errors"
	"slices"
)

type chainResolver struct {
	sources    []Source
	extraNames []string
}

// NewResolver queries sources in order and falls through only on ErrNotFound.
func NewResolver(sources ...Source) Source {
	return NewResolverWithExtraNames(nil, sources...)
}

// NewResolverWithExtraNames queries sources in order and also allows the validated extra names.
func NewResolverWithExtraNames(extraKeyNames []string, sources ...Source) Source {
	kept := make([]Source, 0, len(sources))
	for _, src := range sources {
		if src != nil {
			kept = append(kept, src)
		}
	}
	return chainResolver{sources: kept, extraNames: validExtraCredentialNames(extraKeyNames)}
}

func validExtraCredentialNames(names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if validExtraCredentialName(name) && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

func validExtraCredentialName(name string) bool {
	if name == "" || name[0] < 'A' || name[0] > 'Z' {
		return false
	}
	for i := 1; i < len(name); i++ {
		ch := name[i]
		isUpper := ch >= 'A' && ch <= 'Z'
		isDigit := ch >= '0' && ch <= '9'
		if !isUpper && !isDigit && ch != '_' {
			return false
		}
	}
	return true
}

func (r chainResolver) Lookup(ctx context.Context, name string) (LookupResult, error) {
	if err := ctx.Err(); err != nil {
		return LookupResult{Source: SourceNone}, err
	}
	if !ValidCredentialName(name) && !slices.Contains(r.extraNames, name) {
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
