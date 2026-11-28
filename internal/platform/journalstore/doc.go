// Package journalstore owns the Go journal store and its recorded storage fixtures.
//
// Boundary: platform. Only this package imports the SQLite driver, and it may import Layer 1.
package journalstore
