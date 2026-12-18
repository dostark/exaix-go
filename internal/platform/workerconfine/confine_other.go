//go:build !linux

package workerconfine

// Apply refuses non-Linux hosts because Landlock is Linux-only.
func Apply(Paths, int) (abi int, err error) {
	return 0, ErrUnsupported
}
