package egress

import (
	"net/netip"
	"testing"
)

func TestAddressPolicyRefusesPrivateRanges(t *testing.T) {
	for _, raw := range []string{
		"0.0.0.0", "0.255.0.1", "10.1.2.3", "100.127.255.255", "127.1.2.3", "169.254.1.1", "172.16.0.1",
		"192.0.0.9", "192.0.2.1", "192.31.196.1", "192.52.193.1", "192.88.99.2", "192.168.1.1",
		"192.175.48.1", "198.19.0.1", "198.51.100.1", "203.0.113.1", "224.1.0.1", "240.0.0.1",
		"255.255.255.255", "::", "::1", "64:ff9b::a00:1", "64:ff9b:1::1", "100::1", "100:0:0:1::1",
		"2001:1::1", "2001:2::1", "2001:3::1", "2001:4:112::1", "2001:20::1", "2001:30::1",
		"2001:db8::1", "2002::1", "2620:4f:8000::1", "3fff:fff::1", "5f00::1", "fc00::1",
		"fe80::1", "fec0::1", "ff00::1", "4000::1",
	} {
		t.Run(raw, func(t *testing.T) {
			if _, ok := selectPublicAddress([]netip.Addr{netip.MustParseAddr(raw)}); ok {
				t.Fatalf("forbidden address %s accepted", raw)
			}
		})
	}
}

func TestAddressPolicyRejectsMixedAndMappedAnswers(t *testing.T) {
	public := netip.MustParseAddr("8.8.8.8")
	for _, tc := range []struct {
		name    string
		answers []netip.Addr
		want    netip.Addr
	}{
		{name: "empty answer"},
		{name: "invalid answer", answers: []netip.Addr{public, {}}},
		{name: "mixed", answers: []netip.Addr{public, netip.MustParseAddr("127.0.0.1")}},
		{name: "mapped private", answers: []netip.Addr{public, netip.MustParseAddr("::ffff:10.1.2.3")}},
		{name: "zoned global", answers: []netip.Addr{netip.MustParseAddr("2606:4700::1%fixture")}},
		{
			name: "public IPv6", answers: []netip.Addr{netip.MustParseAddr("2606:4700::1")},
			want: netip.MustParseAddr("2606:4700::1"),
		},
		{name: "ordered normalized answers", answers: []netip.Addr{
			netip.MustParseAddr("2606:4700::1"), netip.MustParseAddr("9.9.9.9"), netip.MustParseAddr("::ffff:8.8.8.8"),
		}, want: public},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := selectPublicAddress(tc.answers)
			if ok != tc.want.IsValid() || got != tc.want {
				t.Fatalf("address = %s (%v), want %s", got, ok, tc.want)
			}
		})
	}
}
