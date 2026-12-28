// Package core_waf is the web application firewall of the wiki: every
// request goes through the OWASP Core Rule Set (CRS 4, in Coraza) before the
// wiki handles it, with the exclusions the wiki needs (the same file as
// docker/waf/ewiki-crs-exclusions.conf). Shipped but off (default_off): it
// is meant for installations without a firewall in front.
//
// Modes: "block" (default: switched on, it protects at once) refuses an
// attack with 403, "detect" only logs what would be blocked. Not checked: static files (/assets/) and the bodies
// of file uploads; a body is checked up to core.waf.body_kb, the rest
// passes unchecked (the wiki checks every input itself).
package core_waf

import (
	"bytes"
	"embed"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"mime/multipart"
	"net/http"
	"strings"
	"sync"
	"time"

	coreruleset "github.com/corazawaf/coraza-coreruleset/v4"
	"github.com/corazawaf/coraza/v3"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// Exclusions are the rules the wiki needs before the CRS (the same as
// docker/waf/ewiki-crs-exclusions.conf; a test keeps both equal).
//
//go:embed exclusions.conf
var Exclusions string

// Plugin is the web application firewall.
type Plugin struct {
	host *coreplugin.Host

	mu    sync.Mutex
	waf   coraza.WAF
	built string // settings the WAF was built with
	err   error
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(h *coreplugin.Host) error {
	p.host = h
	h.RegisterRequestFilter(p)
	// GET /api/v1/x/core.waf/status – mode and whether the rules loaded.
	// action: core.waf.status
	h.Handle("GET", "/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := h.RequirePerm(r, "core.waf.manage"); err != nil {
			return nil, err
		}
		mode, level := p.settings()
		_, err := p.get()
		st := map[string]any{"mode": mode, "paranoia": level, "rules": "CRS 4 (Coraza)", "body_kb": h.Limit("core.waf.body_kb"), "loaded": err == nil}
		if err != nil {
			st["error"] = err.Error()
		}
		return st, nil
	})
	return nil
}

// settings reads mode and paranoia level; anything unknown falls back to
// the defaults (block, level 1): only an explicit "detect" logs instead.
func (p *Plugin) settings() (mode string, level int) {
	s := p.host.Settings()
	mode = "block"
	if v, _ := s["mode"].(string); v == "detect" {
		mode = "detect"
	}
	level = 1
	switch v := s["paranoia"].(type) {
	case float64:
		if v == 2 {
			level = 2
		}
	case int:
		if v == 2 {
			level = 2
		}
	case string:
		if v == "2" {
			level = 2
		}
	}
	return mode, level
}

// Directives returns the configuration of the WAF for a paranoia level and
// a body limit (bytes).
func Directives(level int, bodyLimit int64) string {
	return fmt.Sprintf(`
SecRuleEngine On
SecRequestBodyAccess On
SecRequestBodyLimit %[2]d
SecRequestBodyInMemoryLimit %[2]d
SecRequestBodyNoFilesLimit %[2]d
SecRequestBodyLimitAction ProcessPartial
SecResponseBodyAccess Off
SecRule REQUEST_HEADERS:Content-Type "@rx ^application/json" "id:200001,phase:1,t:none,t:lowercase,pass,nolog,ctl:requestBodyProcessor=JSON"
Include @crs-setup.conf.example
SecAction "id:900000,phase:1,pass,t:none,nolog,setvar:tx.blocking_paranoia_level=%[1]d"
%[3]s
Include @owasp_crs/*.conf
`, level, bodyLimit, Exclusions)
}

// BuildWAF builds the firewall from its configuration (a variable, so tests
// can make loading the rules fail).
var BuildWAF = coraza.NewWAF

// get returns the WAF for the current settings, built once per change.
func (p *Plugin) get() (coraza.WAF, error) {
	_, level := p.settings()
	limit := p.host.Limit("core.waf.body_kb") << 10
	key := fmt.Sprint(level, "/", limit)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.built == key && (p.waf != nil || p.err != nil) {
		return p.waf, p.err
	}
	p.waf, p.err = BuildWAF(coraza.NewWAFConfig().WithRootFS(coreruleset.FS).WithDirectives(Directives(level, limit)))
	p.built = key
	if p.err != nil {
		p.host.Log.Error("waf: rules not loaded", "err", p.err)
	}
	return p.waf, p.err
}

// passOnError reports whether a request the firewall could not check
// passes (setting on_error "pass"); by default it is refused (decision of
// the project owner, 09.12.2026, security review R7).
func (p *Plugin) passOnError() bool {
	v, _ := p.host.Settings()["on_error"].(string)
	return v == "pass"
}

// unchecked answers a request the firewall could not check.
func (p *Plugin) unchecked(r *http.Request, clientIP string, err error) error {
	pass := p.passOnError()
	p.host.Log.Warn("waf: request not checked", "err", err, "passed", pass, "ip", clientIP, "method", r.Method, "path", r.URL.Path)
	if pass {
		return nil
	}
	return &apperr.Error{Status: http.StatusForbidden, Code: "waf_unchecked", Msg: "the web application firewall could not check this request"}
}

// FilterRequest implements coreplugin.RequestFilter.
func (p *Plugin) FilterRequest(r *http.Request, clientIP string) error {
	if (r.Method == http.MethodGet || r.Method == http.MethodHead) && strings.HasPrefix(r.URL.Path, "/assets/") {
		return nil // static files of the wiki itself
	}
	waf, err := p.get()
	if err != nil {
		// the rules are compiled in and normally load; if not, the setting
		// on_error decides (logged either way)
		return p.unchecked(r, clientIP, err)
	}
	mode, _ := p.settings()
	limit := p.host.Limit("core.waf.body_kb") << 10
	tx := waf.NewTransaction()
	defer func() {
		tx.ProcessLogging()
		_ = tx.Close()
	}()
	tx.ProcessConnection(clientIP, 0, "", 0)
	tx.ProcessURI(r.URL.RequestURI(), r.Method, r.Proto)
	tx.AddRequestHeader("Host", r.Host)
	for k, vs := range r.Header {
		// the length is given once, below: a client that sends the header
		// would otherwise give it twice, which the rules read as not numeric
		if k == "Content-Length" {
			continue
		}
		for _, v := range vs {
			tx.AddRequestHeader(k, v)
		}
	}
	// Go takes Content-Length and Transfer-Encoding out of the headers and
	// keeps them in the request; the rules get them from there. A POST, PUT
	// or PATCH without a body counts as "Content-Length: 0", as clients send
	// it: Go reads a request without either header as one without a body,
	// so it cannot tell the two apart, and nothing is hidden by that.
	switch {
	case len(r.TransferEncoding) > 0:
		tx.AddRequestHeader("Transfer-Encoding", strings.Join(r.TransferEncoding, ", "))
	case r.ContentLength > 0:
		tx.AddRequestHeader("Content-Length", fmt.Sprint(r.ContentLength))
	case r.ContentLength == 0 && (r.Method == http.MethodPost || r.Method == http.MethodPut || r.Method == http.MethodPatch):
		tx.AddRequestHeader("Content-Length", "0")
	}
	it := tx.ProcessRequestHeaders()
	if it == nil {
		ct := strings.ToLower(r.Header.Get("Content-Type"))
		if r.Body != nil && r.Body != http.NoBody {
			buf, err := io.ReadAll(io.LimitReader(r.Body, limit))
			// the handler reads the same bytes, then the rest
			r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
			if err != nil {
				return err // e.g. the body is larger than the request limit
			}
			if strings.HasPrefix(ct, "multipart/") {
				// the fields of a form with files, not the files: those the
				// wiki checks by their content
				for _, f := range multipartFields(r.Header.Get("Content-Type"), buf, limit) {
					tx.AddPostRequestArgument(f[0], f[1])
				}
			} else if _, _, err := tx.WriteRequestBody(buf); err != nil {
				return p.unchecked(r, clientIP, err)
			}
		}
		if it, err = tx.ProcessRequestBody(); err != nil {
			return p.unchecked(r, clientIP, err)
		}
	}
	if it == nil {
		return nil
	}
	var rules []string
	for _, m := range tx.MatchedRules() {
		if id := m.Rule().ID(); id < 949000 && m.Message() != "" {
			rules = append(rules, fmt.Sprintf("%d %s", id, m.Message()))
		}
	}
	p.host.Log.Warn("waf: request "+map[bool]string{true: "blocked", false: "would be blocked (mode detect)"}[mode == "block"],
		"id", tx.ID(), "ip", clientIP, "method", r.Method, "path", r.URL.Path, "rules", strings.Join(rules, "; "), "at", time.Now().UTC().Format(time.RFC3339))
	if mode != "block" {
		return nil
	}
	return &apperr.Error{Status: http.StatusForbidden, Code: "waf_blocked", Msg: "the web application firewall refused this request"}
}

// multipartFields are the fields without a file name in the first bytes
// (buf) of a multipart body, as name and value; a field cut off at the end
// of buf counts with the part that is there.
func multipartFields(contentType string, buf []byte, limit int64) [][2]string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil || params["boundary"] == "" {
		return nil
	}
	mr := multipart.NewReader(bytes.NewReader(buf), params["boundary"])
	var out [][2]string
	for {
		part, err := mr.NextPart()
		if err != nil {
			return out // the end, or the end of the bytes read
		}
		if part.FileName() == "" {
			v, _ := io.ReadAll(io.LimitReader(part, limit))
			out = append(out, [2]string{part.FormName(), string(v)})
		}
	}
}

type readCloser struct {
	io.Reader
	io.Closer
}
