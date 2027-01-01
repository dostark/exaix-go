// Package localapi provides the inbound-only Team TLS HTTP surface.
//
// Boundary: platform. It imports net/http for the server side only. The
// forbidigo rules in .golangci.yml ban outbound HTTP clients in its non-test
// files, and the http-egress depguard rule carves this package out of the
// egress-only net/http ban.
package localapi
