package useragent

import (
	"regexp"
	"strings"
)

// Browser is what a browser name tells about the browser and the system:
// the family and major version of the browser and the operating system.
// Only these coarse values are kept, never the whole browser name, which
// can single a person out.
type Browser struct {
	Name    string // Firefox, Chrome, Safari, Edge, Opera, Samsung Internet, other
	Version string // the major version, "" if unknown
	OS      string // Windows, macOS, iOS, iPadOS, Android, Linux, ChromeOS, other
}

// browserRules are tried in order: browsers built on others name those
// too (Edge and Opera say Chrome, Chrome says Safari), so the more
// specific ones come first.
var browserRules = []struct {
	name string
	re   *regexp.Regexp
}{
	{"Edge", regexp.MustCompile(`\bEdg(?:e|A|iOS)?/(\d+)`)},
	{"Opera", regexp.MustCompile(`\b(?:OPR|Opera)/(\d+)`)},
	{"Samsung Internet", regexp.MustCompile(`\bSamsungBrowser/(\d+)`)},
	{"Firefox", regexp.MustCompile(`\b(?:Firefox|FxiOS)/(\d+)`)},
	{"Chrome", regexp.MustCompile(`\b(?:Chrome|CriOS)/(\d+)`)},
	{"Safari", regexp.MustCompile(`\bVersion/(\d+)[.\d]* (?:Mobile/\S+ )?Safari/`)},
}

// ParseBrowser reads the browser and the system from a browser name.
func ParseBrowser(ua string) Browser {
	b := Browser{Name: "other", OS: osOf(ua)}
	for _, r := range browserRules {
		if m := r.re.FindStringSubmatch(ua); m != nil {
			b.Name, b.Version = r.name, m[1]
			break
		}
	}
	if len(b.Version) > 4 {
		b.Version = ""
	}
	return b
}

// osOf reads the operating system from a browser name.
func osOf(ua string) string {
	switch {
	case strings.Contains(ua, "iPad"):
		return "iPadOS"
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPod"):
		return "iOS"
	case strings.Contains(ua, "Android"):
		return "Android"
	case strings.Contains(ua, "CrOS"):
		return "ChromeOS"
	case strings.Contains(ua, "Windows"):
		return "Windows"
	case strings.Contains(ua, "Macintosh"), strings.Contains(ua, "Mac OS X"):
		return "macOS"
	case strings.Contains(ua, "Linux"), strings.Contains(ua, "X11"):
		return "Linux"
	}
	return "other"
}
