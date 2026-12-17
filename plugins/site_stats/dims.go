package site_stats

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
)

// The kinds of counts besides the pages: sums per day and value, never of
// a person.
const (
	dimReferrer   = "referrer"    // the domain of another site a reader came from
	dimDevice     = "device"      // desktop, tablet or phone
	dimLang       = "lang"        // the language of the interface
	dimSearch     = "search"      // a term searched for
	dimSearchNone = "search_none" // a term searched for that found nothing
)

// dimKey is one daily sum of a kind and value.
type dimKey struct {
	day, dim, value string
}

// The longest value kept: a domain (RFC 1035) and a search term.
const (
	maxDomain = 253
	maxTerm   = 100
)

var (
	domainRE = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z][a-z0-9-]{0,61}[a-z0-9]$`)
	langRE   = regexp.MustCompile(`^[a-zA-Z]{2,3}(-[a-zA-Z0-9]{2,8})?$`)
)

// referrer reads the domain a reader came from (see referrerDomain).
func (s *site) referrer(ref string) string {
	return referrerDomain(ref, s.host.Config.Get().Server.BaseURL)
}

// referrerDomain is the domain of ref if it is a well-formed domain of
// another site than the wiki at baseURL, without "www."; else empty.
func referrerDomain(ref, baseURL string) string {
	d := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(ref)), "www.")
	if len(d) > maxDomain || !domainRE.MatchString(d) {
		return ""
	}
	if u, err := url.Parse(baseURL); err == nil && strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.") == d {
		return ""
	}
	return d
}

// deviceOf sorts a browser into desktop, tablet or phone by its name (a
// guide: a browser may say anything).
func deviceOf(ua string) string {
	ua = strings.ToLower(ua)
	switch {
	case strings.Contains(ua, "ipad"), strings.Contains(ua, "tablet"), strings.Contains(ua, "android") && !strings.Contains(ua, "mobile"):
		return "tablet"
	case strings.Contains(ua, "mobi"), strings.Contains(ua, "iphone"), strings.Contains(ua, "android"):
		return "phone"
	}
	return "desktop"
}

// term makes a search term comparable: lower case, spaces collapsed,
// control characters dropped, at most maxTerm characters.
func term(q string) string {
	f := strings.FieldsFunc(strings.ToLower(q), func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) })
	t := []rune(strings.Join(f, " "))
	if len(t) > maxTerm {
		t = t[:maxTerm]
	}
	return string(t)
}

// searched is what the application reports after a search.
type searched struct {
	Query   string `json:"query"`
	Results int    `json:"results"`
}

// countSearch counts a term searched for, as a sum per day (never with a
// person), under the same rules as a page. It answers 204 in every case.
func (s *site) countSearch(w http.ResponseWriter, r *http.Request) (any, error) {
	var in searched
	if err := httpx.Decode(r, &in); err != nil {
		return nil, err
	}
	if in.Results < 0 {
		return nil, apperr.BadRequest("results is a number of 0 or more")
	}
	// the search belongs to no category: the instance of the whole site
	st, ok, err := s.siteSettings(r.Context())
	t := term(in.Query)
	if err != nil || !ok || !st.Search || t == "" {
		return httpx.NoContent{}, err
	}
	if _, ok, err := s.counted(r, st); err != nil || !ok {
		return httpx.NoContent{}, err
	}
	day := time.Now().UTC().Format(time.DateOnly)
	dims := []dimKey{{day, dimSearch, t}}
	if in.Results == 0 {
		dims = append(dims, dimKey{day, dimSearchNone, t})
	}
	full := s.add(key{}, nil, dims...)
	full = s.addHit("search", "", 0, nil, t) || full
	if full {
		s.flushSoon(r)
	}
	return httpx.NoContent{}, nil
}
