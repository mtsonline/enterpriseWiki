package auth

import "testing"

// TestValidTimeZone: empty and the IANA names the server knows pass; the
// server's own "Local", unknown names and anything that is no name fail.
func TestValidTimeZone(t *testing.T) {
	for _, ok := range []string{"", "UTC", "Europe/Vienna", "America/Argentina/Buenos_Aires", "Etc/GMT+2", "America/Port-au-Prince"} {
		if !ValidTimeZone(ok) {
			t.Errorf("%q refused", ok)
		}
	}
	for _, bad := range []string{"Local", "Mars/Olympus", "../etc/passwd", "/etc/localtime", "Europe/Vienna\n", "Europe//Vienna", "europe vienna",
		"Europe/Vienna/x/y", "A" + string(make([]byte, 70))} {
		if ValidTimeZone(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}
