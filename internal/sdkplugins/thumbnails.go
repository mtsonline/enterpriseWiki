package sdkplugins

import (
	"context"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"

	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Preview pictures and search text of SDK plugins (manifest: thumbnails,
// serves Thumbnails; plan-sdk-vorschaubilder-technik.md). A plugin makes
// them for file types the wiki cannot show itself (drawings, models,
// office formats without an office server). It sees the whole file, so,
// like an upload scanner, it needs the provider grant files.inspect,
// which the administration confirms when it installs the plugin
// (decision of the project owner of 16.12.2026). The wiki asks it in a
// job after the upload and checks every answer (internal/app/sdkthumbs.go).

// ServesThumbnails is the extension service of preview makers.
const ServesThumbnails = "Thumbnails"

// Limits of the manifest.
const (
	maxThumbnailDefs     = 10
	maxThumbnailPatterns = 20
)

// thumbnailPattern is a file type ("application/vnd.dwg") or a whole
// kind of types ("model/*").
var thumbnailPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]{0,62}/(\*|[a-z0-9][a-z0-9!#$&^_.+-]{0,126})$`)

// checkThumbnails: thumbnails need serves Thumbnails and the grant
// files.inspect, and the other way round; each entry names file types.
// Pictures and PDFs the wiki shows itself, so image/* is refused, and so
// is */* (a plugin must not ask for every file).
func checkThumbnails(mf *pluginv1.Manifest) error {
	defs := mf.GetThumbnails()
	serves := slices.Contains(mf.GetServes(), ServesThumbnails)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("thumbnails need serves: [%s]", ServesThumbnails)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs thumbnails", ServesThumbnails)
	case len(defs) == 0:
		return nil
	case len(defs) > maxThumbnailDefs:
		return fmt.Errorf("at most %d thumbnails", maxThumbnailDefs)
	case !slices.ContainsFunc(mf.GetGrants(), func(g *pluginv1.Grant) bool { return g.GetKey() == GrantFilesInspect }):
		return fmt.Errorf("thumbnails need the grant %s (the plugin receives the files of these types)", GrantFilesInspect)
	}
	names := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !macroLocalRe.MatchString(name):
			return fmt.Errorf("thumbnails %q: a name of lower-case letters, digits, - and _ (at most 31)", name)
		case names[name]:
			return fmt.Errorf("thumbnails %s is listed twice", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("thumbnails %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("thumbnails %s: config, output, icon and preview are not offered", name)
		}
		names[name] = true
		ps := d.GetPatterns()
		if len(ps) == 0 || len(ps) > maxThumbnailPatterns {
			return fmt.Errorf("thumbnails %s: 1 to %d file types", d.GetName(), maxThumbnailPatterns)
		}
		for _, p := range ps {
			switch {
			case !thumbnailPattern.MatchString(p):
				return fmt.Errorf("thumbnails %s: %q is not a file type (type/subtype or type/*)", d.GetName(), p)
			case strings.HasPrefix(p, "image/"), p == "application/pdf":
				return fmt.Errorf("thumbnails %s: %q the wiki shows itself", d.GetName(), p)
			}
		}
	}
	return nil
}

// TypeMatches reports whether the file type ct matches one of patterns
// (exactly, or "type/*" for the whole kind). Parameters (";
// charset=...") are not part of the type.
func TypeMatches(patterns []string, ct string) bool {
	ct, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(ct)), ";")
	ct = strings.TrimSpace(ct)
	kind, _, ok := strings.Cut(ct, "/")
	if !ok {
		return false
	}
	for _, p := range patterns {
		if p == ct || p == kind+"/*" {
			return true
		}
	}
	return false
}

// Thumbnailer is a usable plugin that makes previews of a file type.
type Thumbnailer struct {
	Plugin  string
	Version string
	// Name is the plugin's name by language (shown with the preview).
	Name map[string]string
}

// ThumbnailerFor returns the usable plugin that makes previews of the
// file type ct (the first by plugin id, so the choice is stable), or
// false. Usable: it runs or can start, and the grant files.inspect is
// confirmed.
func (m *Manager) ThumbnailerFor(ct string) (Thumbnailer, bool) {
	if m == nil {
		return Thumbnailer{}, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var found []Thumbnailer
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, GrantFilesInspect) {
			continue
		}
		for _, d := range e.manifest.GetThumbnails() {
			if TypeMatches(d.GetPatterns(), ct) {
				found = append(found, Thumbnailer{Plugin: e.info.ID, Version: e.manifest.GetVersion(), Name: e.info.Name})
				break
			}
		}
	}
	if len(found) == 0 {
		return Thumbnailer{}, false
	}
	slices.SortFunc(found, func(a, b Thumbnailer) int { return strings.Compare(a.Plugin, b.Plugin) })
	return found[0], true
}

// Thumbnail streams a file to the plugin for its preview, starting it if
// needed; the deadline of ctx applies.
func (m *Manager) Thumbnail(ctx context.Context, pluginID string, head *pluginv1.FileHead, r io.Reader) (*pluginv1.ThumbnailResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.Thumbnail(ctx, head, r)
}
