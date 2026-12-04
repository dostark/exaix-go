//go:build !linux

package workeripc

import "github.com/dostark/exaix-go/internal/attempt"

// NewChannel refuses non-Linux targets with attempt.ErrUnsupportedProfile.
func NewChannel(_ ChannelConfig) (AttemptChannel, error) {
	return nil, attempt.ErrUnsupportedProfile
}
