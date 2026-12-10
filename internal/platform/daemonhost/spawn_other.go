//go:build !linux

package daemonhost

import "context"

// SpawnDetached refuses non-Linux targets with ErrUnsupportedProfile.
func SpawnDetached(_ context.Context, _ SpawnOptions) (*SpawnedDaemon, error) {
	return nil, ErrUnsupportedProfile
}

// Stop does nothing on non-Linux targets, which never start a child.
func (s *SpawnedDaemon) Stop(_ context.Context) error { return nil }
