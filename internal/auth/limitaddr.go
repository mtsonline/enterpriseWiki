package auth

import "net/netip"

// LimitAddr is what a limit per address counts (security review N2): an
// IPv4 address as it is, an IPv6 address by its /64 network. A single
// connection usually gets a whole /64, so counting each IPv6 address on
// its own would let one client use billions of addresses to get past the
// limits. An IPv4 address mapped into IPv6 counts as IPv4; a value that is
// no address stays as it is.
func LimitAddr(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	a = a.Unmap()
	if a.Is4() {
		return a.String()
	}
	p, err := a.WithZone("").Prefix(64)
	if err != nil {
		return ip
	}
	return p.String()
}
