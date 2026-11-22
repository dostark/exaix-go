// Package platform is an internal seam that must not be imported by an edition module.
//
// Boundary: platform. It is internal to the module, and an edition module must not import it.
package platform

// Name returns the platform seam name.
func Name() string { return "platform" }
