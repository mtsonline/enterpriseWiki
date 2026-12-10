package auth

import (
	"fmt"
	"testing"
	"time"
)

// TestLimitAddr: IPv6 counts by its /64 network, IPv4 (also mapped) by
// its address.
func TestLimitAddr(t *testing.T) {
	for in, want := range map[string]string{
		"192.0.2.7":                 "192.0.2.7",
		"::ffff:192.0.2.7":          "192.0.2.7",
		"2001:db8:1:2:aaaa::1":      "2001:db8:1:2::/64",
		"2001:db8:1:2:ffff:ffff::9": "2001:db8:1:2::/64",
		"2001:db8:1:3::1":           "2001:db8:1:3::/64",
		"fe80::1%eth0":              "fe80::/64",
		"not an address":            "not an address",
	} {
		if got := LimitAddr(in); got != want {
			t.Errorf("LimitAddr(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestLimiterTrim (security review N3): many keys made at will do not
// reset the counter of an attack in progress.
func TestLimiterTrim(t *testing.T) {
	l := newLimiter()
	for i := 0; i < 5; i++ {
		l.allow("ip:192.0.2.1", 30, 5*time.Minute)
	}
	for i := 0; i < limiterKeys+10; i++ {
		l.allow(fmt.Sprintf("user:random-%d", i), 20, 5*time.Minute)
	}
	if !l.exceeded("ip:192.0.2.1", 5, 5*time.Minute) {
		t.Fatal("the counter of the attack was reset")
	}
	if len(l.hits) > limiterKeys {
		t.Fatalf("the limiter holds %d keys", len(l.hits))
	}
}
