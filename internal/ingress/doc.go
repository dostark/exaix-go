// Package ingress is the canonical untrusted-by-default gateway for external events.
//
// Boundary: ingress. It imports only non-host standard library packages, internal/leaf,
// internal/schemas, internal/core/l0 and itself; identity and admission arrive through
// injected ports.
package ingress
