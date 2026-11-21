package l0

import "net"

// Seed resolves a host.
func Seed(host string) ([]string, error) {
	return net.LookupHost(host)
}
