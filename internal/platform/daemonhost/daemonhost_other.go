//go:build !linux

package daemonhost

// RuntimeDir owns an opened, verified runtime directory handle for one workspace.
type RuntimeDir struct{}

// Lock owns the exclusive workspace flock handle for one daemon process.
type Lock struct{}

// OpenRuntimeDir refuses non-Linux targets with ErrUnsupportedProfile.
func OpenRuntimeDir(_, _ string) (*RuntimeDir, error) {
	return nil, ErrUnsupportedProfile
}

// OpenExistingRuntimeDir refuses non-Linux targets with ErrUnsupportedProfile.
func OpenExistingRuntimeDir(_, _ string) (*RuntimeDir, error) {
	return nil, ErrUnsupportedProfile
}

// Path returns an empty string on unsupported profiles.
func (d *RuntimeDir) Path() string { return "" }

// JournalPath returns an empty string on unsupported profiles.
func (d *RuntimeDir) JournalPath() string { return "" }

// JournalExists refuses non-Linux targets with ErrUnsupportedProfile.
func (d *RuntimeDir) JournalExists() (bool, error) { return false, ErrUnsupportedProfile }

// Close releases the runtime directory handle.
func (d *RuntimeDir) Close() error { return nil }

// Lock refuses non-Linux targets with ErrUnsupportedProfile.
func (d *RuntimeDir) Lock() (*Lock, error) { return nil, ErrUnsupportedProfile }

// Close releases the workspace lock.
func (l *Lock) Close() error { return nil }
