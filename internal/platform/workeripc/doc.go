// Package workeripc serves the per-attempt worker socket with token authentication and bounded JSON lines.
//
// Boundary: platform. Each attempt gets its own socket, separate from the operator control socket.
package workeripc
