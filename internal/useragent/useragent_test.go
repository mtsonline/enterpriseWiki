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

// TestParseBrowser: the family, major version and system of common
// browsers, also of those built on others.
func TestParseBrowser(t *testing.T) {
	for ua, want := range map[string]Browser{
		"Mozilla/5.0 (X11; Linux x86_64; rv:140.0) Gecko/20100101 Firefox/140.0":                                                                  {"Firefox", "140", "Linux"},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36":                         {"Chrome", "159", "Windows"},
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36 Edg/159.0.0.0":           {"Edge", "159", "Windows"},
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Safari/605.1.15":                   {"Safari", "19", "macOS"},
		"Mozilla/5.0 (iPhone; CPU iPhone OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/19.1 Mobile/15E148 Safari/604.1": {"Safari", "19", "iOS"},
		"Mozilla/5.0 (iPad; CPU OS 19_1 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) CriOS/159.0 Mobile/15E148 Safari/604.1":           {"Chrome", "159", "iPadOS"},
		"Mozilla/5.0 (Linux; Android 16; SM-S928B) AppleWebKit/537.36 (KHTML, like Gecko) SamsungBrowser/29.0 Chrome/150.0 Mobile Safari/537.36":  {"Samsung Internet", "29", "Android"},
		"Mozilla/5.0 (X11; CrOS x86_64 16000.0.0) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0 Safari/537.36 OPR/120.0":                    {"Opera", "120", "ChromeOS"},
		"something else": {"other", "", "other"},
	} {
		if got := ParseBrowser(ua); got != want {
			t.Errorf("%s: %+v, want %+v", ua, got, want)
		}
	}
}
