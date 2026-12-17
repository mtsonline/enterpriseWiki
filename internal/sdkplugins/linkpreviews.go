package sdkplugins

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Link previews of SDK plugins (manifest: link_previews; plan
// plan-sdk-linkvorschau-technik.md): for addresses that match a pattern,
// the plugin says what is behind them (title, description, status),
// reading the target through one of its connections. The wiki asks it
// with the person whose connection is used: the reader ("only for those
// allowed") or the person who saves the page ("stored for all").

// ServesLinkPreviews is the extension service of link previews.
const ServesLinkPreviews = "LinkPreviews"

// linkPreviewsMax is the most link previews a plugin declares, and
// linkPatternsMax the most patterns of one.
const (
	linkPreviewsMax = 10
	linkPatternsMax = 20
)

// linkPattern is a checked pattern: scheme and host exactly, the path with
// "*" for one part of it (never a "/").
type linkPattern struct {
	scheme, host string // host as hostTarget gives it
	path         *regexp.Regexp
}

// LinkPreview is a declared link preview of a usable plugin.
type LinkPreview struct {
	Plugin     string
	Name       string
	Connection Connection
	patterns   []linkPattern
}

// checkLinkPreviews: names like those of connections, each once; patterns
// of an https address (http only to this computer) whose host is a host of
// the connection, which must be declared; serves: LinkPreviews.
func checkLinkPreviews(mf *pluginv1.Manifest) (map[string][]linkPattern, error) {
	defs := mf.GetLinkPreviews()
	if len(defs) == 0 {
		return nil, nil
	}
	if len(defs) > linkPreviewsMax {
		return nil, fmt.Errorf("link_previews: at most %d", linkPreviewsMax)
	}
	serves := false
	for _, s := range mf.GetServes() {
		serves = serves || s == ServesLinkPreviews
	}
	if !serves {
		return nil, fmt.Errorf("link_previews need serves: [%s]", ServesLinkPreviews)
	}
	out := map[string][]linkPattern{}
	for _, d := range defs {
		name := d.GetName()
		if !personalNameRe.MatchString(name) {
			return nil, fmt.Errorf("link preview %q: a name of lower-case letters, digits, - and _ (at most 40)", name)
		}
		if out[name] != nil {
			return nil, fmt.Errorf("link preview %s is listed twice", name)
		}
		var conn *pluginv1.ConnectionDef
		for _, c := range mf.GetConnections() {
			if c.GetName() == d.GetConnection() {
				conn = c
			}
		}
		if conn == nil {
			return nil, fmt.Errorf("link preview %s: connection %q is not a connection of the manifest", name, d.GetConnection())
		}
		if len(d.GetPatterns()) == 0 || len(d.GetPatterns()) > linkPatternsMax {
			return nil, fmt.Errorf("link preview %s: between 1 and %d patterns", name, linkPatternsMax)
		}
		for _, p := range d.GetPatterns() {
			lp, err := parseLinkPattern(p, conn.GetHosts())
			if err != nil {
				return nil, fmt.Errorf("link preview %s: pattern %q: %w", name, p, err)
			}
			out[name] = append(out[name], lp)
		}
	}
	return out, nil
}

// parseLinkPattern checks a pattern such as
// https://tracker.example.com/browse/* against the hosts of its connection.
func parseLinkPattern(p string, hosts []string) (linkPattern, error) {
	scheme, rest, ok := strings.Cut(p, "://")
	if !ok || (scheme != "https" && scheme != "http") {
		return linkPattern{}, errors.New("an https address (http only to this computer)")
	}
	hostPart, path, _ := strings.Cut(rest, "/")
	switch {
	case strings.Contains(p, "{"):
		return linkPattern{}, errors.New("settings references are not offered yet")
	case strings.ContainsAny(hostPart, "*@"):
		return linkPattern{}, errors.New("\"*\" only in the path, and no user")
	case strings.ContainsAny(path, "?#") || strings.Contains(path, "**"):
		return linkPattern{}, errors.New("a path without query or fragment; \"*\" stands for one part of it")
	}
	if err := checkServiceURL(scheme+"://"+hostPart+"/", hosts); err != nil {
		return linkPattern{}, err
	}
	host, err := hostTarget(hostPart)
	if err != nil {
		return linkPattern{}, err
	}
	parts := strings.Split(path, "*")
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	re := regexp.MustCompile(`^/` + strings.Join(parts, `[^/]+`) + `$`)
	return linkPattern{scheme: scheme, host: host, path: re}, nil
}

// match reports whether the address u (parsed) matches the pattern.
func (lp linkPattern) match(u *url.URL) bool {
	if u.Scheme != lp.scheme || u.User != nil {
		return false
	}
	host, err := hostTarget(u.Host)
	if err != nil || host != lp.host {
		return false
	}
	return lp.path.MatchString(u.EscapedPath())
}

// maxLinkURL is the longest address a link preview is asked for.
const maxLinkURL = 2048

// LinkPreviewFor returns the link preview of a usable plugin whose pattern
// matches the address (the first in the order of the plugins and their
// manifests); false when none does.
func (m *Manager) LinkPreviewFor(raw string) (LinkPreview, bool) {
	if m == nil || len(raw) > maxLinkURL {
		return LinkPreview{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" {
		return LinkPreview{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || len(e.linkPreviews) == 0 {
			continue
		}
		for _, d := range e.manifest.GetLinkPreviews() {
			for _, lp := range e.linkPreviews[d.GetName()] {
				if !lp.match(u) {
					continue
				}
				for _, c := range e.manifest.GetConnections() {
					if c.GetName() == d.GetConnection() {
						return LinkPreview{Plugin: e.info.ID, Name: d.GetName(), patterns: e.linkPreviews[d.GetName()],
							Connection: Connection{Plugin: e.info.ID, Def: c, AllowInternal: e.conf.AllowInternal}}, true
					}
				}
			}
		}
	}
	return LinkPreview{}, false
}

// Preview asks the plugin for the preview of an address (it must match one
// of its patterns), with the call token of the person in req's context.
func (m *Manager) Preview(ctx context.Context, pluginID string, req *pluginv1.PreviewRequest, c sdkhost.Call) (*pluginv1.PreviewResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Preview(ctx, req, c)
}
