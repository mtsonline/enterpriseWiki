// Package useragent reads the browser name (User-Agent) of a request, for
// the counts of views: the core's counter and the statistics plugin
// leave out the same programs.
package useragent

import (
	"slices"
	"strings"
)

// botMarks are parts of the browser name of programs that read pages:
// search engines, previews of links, tools and browsers run without a
// screen. A program that hides is not found; the counts stay a guide,
// not a proof.
var botMarks = []string{"bot", "crawl", "spider", "slurp", "archiver", "facebookexternalhit", "embedly", "preview",
	"headless", "lighthouse", "python-", "curl/", "wget/", "go-http-client", "okhttp", "java/", "libwww", "httpclient", "scrapy", "phantomjs"}

// IsBot reports whether a browser name is one of a program (or empty).
func IsBot(ua string) bool {
	ua = strings.ToLower(ua)
	return ua == "" || slices.ContainsFunc(botMarks, func(m string) bool { return strings.Contains(ua, m) })
}

// NoTracking reports whether the browser asks not to be tracked: Global
// Privacy Control (Sec-GPC: 1) or the older Do Not Track (DNT: 1).
func NoTracking(gpc, dnt string) bool {
	return gpc == "1" || dnt == "1"
}
