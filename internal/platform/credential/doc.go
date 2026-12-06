// Package credential resolves bounded provider secrets from daemon-scoped sources without exposing raw bytes.
//
// Boundary: platform. It reads allowlisted boot environment snapshots and platform secret stores.
package credential
