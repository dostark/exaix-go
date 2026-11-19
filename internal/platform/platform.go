// Package platform is an internal seam that must not be imported by an edition module.
package platform

// Name returns the platform seam name.
func Name() string { return "platform" }
