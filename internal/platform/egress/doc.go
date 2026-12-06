// Package egress executes broker-authorized outbound HTTP requests through single-use platform connections.
//
// Boundary: platform. It owns network dialing, credential injection, and bounded response reading.
package egress
