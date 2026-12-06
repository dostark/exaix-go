package egress

import "net/netip"

// IANA special-purpose registries, checked 2026-12-06. A broader prefix covers its
// more specific entries. Block special uses even when IANA marks them globally reachable.
// https://www.iana.org/assignments/iana-ipv4-special-registry/
// https://www.iana.org/assignments/iana-ipv6-special-registry/
func specialPurposePrefixes() []netip.Prefix {
	return []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),
		netip.MustParsePrefix("10.0.0.0/8"),
		netip.MustParsePrefix("100.64.0.0/10"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("169.254.0.0/16"),
		netip.MustParsePrefix("172.16.0.0/12"),
		netip.MustParsePrefix("192.0.0.0/24"),
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("192.31.196.0/24"),
		netip.MustParsePrefix("192.52.193.0/24"),
		netip.MustParsePrefix("192.88.99.0/24"), // The deprecated block also covers the active 6a44 relay.
		netip.MustParsePrefix("192.168.0.0/16"),
		netip.MustParsePrefix("192.175.48.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("240.0.0.0/4"),
		netip.MustParsePrefix("::/128"),
		netip.MustParsePrefix("::1/128"),
		netip.MustParsePrefix("64:ff9b::/96"),
		netip.MustParsePrefix("64:ff9b:1::/48"),
		netip.MustParsePrefix("100::/64"),
		netip.MustParsePrefix("100:0:0:1::/64"),
		netip.MustParsePrefix("2001::/23"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("2002::/16"),
		netip.MustParsePrefix("2620:4f:8000::/48"),
		netip.MustParsePrefix("3fff::/20"),
		netip.MustParsePrefix("5f00::/16"),
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
	}
}

// IANA limits public IPv6 unicast assignments to this block.
// https://www.iana.org/assignments/ipv6-address-space/
const assignedGlobalIPv6 = "2000::/3"

func selectPublicAddress(answers []netip.Addr) (netip.Addr, bool) {
	var first netip.Addr
	prefixes := specialPurposePrefixes()
	globalIPv6 := netip.MustParsePrefix(assignedGlobalIPv6)
	for _, answer := range answers {
		if answer.Zone() != "" {
			return netip.Addr{}, false
		}
		ip := answer.Unmap()
		if !isPublicAddress(ip, globalIPv6, prefixes) {
			return netip.Addr{}, false
		}
		if !first.IsValid() || ip.Compare(first) < 0 {
			first = ip
		}
	}
	return first, first.IsValid()
}

func isPublicAddress(ip netip.Addr, globalIPv6 netip.Prefix, special []netip.Prefix) bool {
	if !ip.IsGlobalUnicast() || (ip.Is6() && !globalIPv6.Contains(ip)) {
		return false
	}
	for _, prefix := range special {
		if prefix.Contains(ip) {
			return false
		}
	}
	return true
}
