package useragent

import "testing"

// TestIsBot finds programs that name themselves, and none at all.
func TestIsBot(t *testing.T) {
	for ua, want := range map[string]bool{
		"Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)": true,
		"curl/8.11.0": true,
		"Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 HeadlessChrome/159.0": true,
		"": true,
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0": false,
	} {
		if got := IsBot(ua); got != want {
			t.Errorf("IsBot(%q) = %v", ua, got)
		}
	}
}

// TestNoTracking: GPC or DNT set to 1, nothing else.
func TestNoTracking(t *testing.T) {
	for _, c := range []struct {
		gpc, dnt string
		want     bool
	}{{"1", "", true}, {"", "1", true}, {"0", "0", false}, {"", "", false}, {"yes", "", false}} {
		if got := NoTracking(c.gpc, c.dnt); got != c.want {
			t.Errorf("NoTracking(%q, %q) = %v", c.gpc, c.dnt, got)
		}
	}
}
