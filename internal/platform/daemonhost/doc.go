// Package daemonhost manages the host runtime directory and workspace lock for the daemon.
//
// Boundary: platform. It is the only package allowed to use host locking and directory controls for the daemon.
package daemonhost
