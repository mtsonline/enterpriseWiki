// Package netguard provides HTTP clients for requests that content authors
// can trigger (HTTP macro, workflow webhooks): only URLs on an allow list,
// no connections to internal addresses (checked after DNS resolution, so DNS
// rebinding does not help) unless explicitly allowed, redirects re-checked.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

// Allowed reports whether u is below one of the allowed prefixes (same
// scheme and host, path prefix on a segment boundary or exact prefix match).
// Where an entry restricts the path, a path that the server could resolve
// to another place is refused: dot segments, also percent-encoded or with
// parameters ("..;"), and encoded slashes or backslashes (security review
// N4). An entry for the whole host allows any path.
func Allowed(u *url.URL, allow []string) bool {
	if u.Scheme != "http" && u.Scheme != "https" || u.User != nil || u.Host == "" {
		return false
	}
	for _, a := range allow {
		pu, err := url.Parse(strings.TrimSpace(a))
		if err != nil || pu.Host == "" {
			continue
		}
		if !strings.EqualFold(pu.Scheme, u.Scheme) || !strings.EqualFold(pu.Host, u.Host) {
			continue
		}
		prefix := pu.EscapedPath()
		path := u.EscapedPath()
		whole := prefix == "" || prefix == "/"
		if !whole && movablePath(path) {
			continue
		}
		if whole || path == prefix || strings.HasPrefix(path, strings.TrimSuffix(prefix, "/")+"/") ||
			(strings.HasSuffix(prefix, "/") && strings.HasPrefix(path, prefix)) {
			if pu.RawQuery == "" || strings.HasPrefix(u.RawQuery, pu.RawQuery) {
				return true
			}
		}
	}
	return false
}

// movablePath reports whether a server could resolve an (escaped) path to
// another place than it reads: a dot segment, plain, percent-encoded (also
// twice) or followed by parameters, or an encoded slash or backslash.
func movablePath(escaped string) bool {
	low := strings.ToLower(escaped)
	if strings.Contains(low, `\`) || strings.Contains(low, "%2f") || strings.Contains(low, "%5c") || strings.Contains(low, "%25") {
		return true
	}
	for _, seg := range strings.Split(low, "/") {
		seg, _, _ = strings.Cut(strings.ReplaceAll(seg, "%2e", "."), ";")
		if seg == "." || seg == ".." {
			return true
		}
	}
	return false
}

// internalNets are the ranges that are not public unicast beyond what the
// methods of net.IP find (security review N5): "this network", IETF
// protocol assignments, benchmarking, documentation, reserved and the
// deprecated site-local IPv6 range, IPv4-compatible IPv6, NAT64 for local
// use (RFC 8215, where the IPv4 address may sit anywhere) and Teredo.
var internalNets = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4",
		"::/96", "64:ff9b:1::/48", "100::/64", "2001::/32", "2001:db8::/32", "fec0::/10",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// Internal reports whether ip is not a public unicast address. IPv6
// addresses that carry an IPv4 address (NAT64, 6to4) are judged by it.
func Internal(ip net.IP) bool {
	a, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	a = a.Unmap()
	if v4, ok := embeddedIPv4(a); ok {
		return Internal(v4.AsSlice())
	}
	for _, p := range internalNets {
		if p.Contains(a) {
			return true
		}
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() || ip.Equal(net.IPv4bcast)
}

var (
	nat64     = netip.MustParsePrefix("64:ff9b::/96")
	sixToFour = netip.MustParsePrefix("2002::/16")
)

// embeddedIPv4 returns the IPv4 address that a NAT64 or 6to4 address
// leads to.
func embeddedIPv4(a netip.Addr) (netip.Addr, bool) {
	if !a.Is6() {
		return netip.Addr{}, false
	}
	b := a.As16()
	switch {
	case nat64.Contains(a):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case sixToFour.Contains(a):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

// ErrBlocked is returned for connections to internal addresses.
var ErrBlocked = errors.New("address is internal (blocked unless the configuration allows internal addresses for this function)")

// Hint adds to a blocked connection which setting allows internal addresses
// for the calling function (e.g. "feeds.allow_private in config.yaml");
// other errors are returned unchanged.
func Hint(err error, setting string) error {
	if err == nil || !errors.Is(err, ErrBlocked) {
		return err
	}
	return fmt.Errorf("%w; allowed by %s", err, setting)
}

// Client builds an HTTP client enforcing the rules.
func Client(allow []string, allowPrivate bool, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second, Control: func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip := net.ParseIP(host)
		if ip == nil {
			return fmt.Errorf("invalid address %q", host)
		}
		if !allowPrivate && Internal(ip) {
			return ErrBlocked
		}
		return nil
	}}
	tr := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
		MaxIdleConns:          4,
		IdleConnTimeout:       30 * time.Second,
	}
	// A configured proxy would bypass the address check; only use it when
	// internal addresses are allowed anyway.
	if !allowPrivate {
		tr.Proxy = nil
	}
	return &http.Client{Transport: tr, Timeout: timeout, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many redirects")
		}
		if !Allowed(req.URL, allow) {
			return fmt.Errorf("redirect to %s is not on the allow list", req.URL.Redacted())
		}
		return nil
	}}
}
