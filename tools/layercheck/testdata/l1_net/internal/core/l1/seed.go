package l1

import "net"

// Seed parses an address.
func Seed() net.IP {
	return net.ParseIP("127.0.0.1")
}
