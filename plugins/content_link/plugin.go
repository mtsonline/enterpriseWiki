// Package content_link provides the link element: an entry in categories
// and lists (title, description, preview image) that leads to another page
// of the wiki or to an external address. Readers are taken there directly;
// people who may edit the entry see where it leads (content.Linker).
package content_link

import (
	"bytes"
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"net/url"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// TypeID is the element type.
const TypeID = "content.link"

// MaxURL is the longest external address.
const MaxURL = 2048

// Plugin is the link element plugin.
type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { sub, _ := fs.Sub(locales, "locales"); return sub }

// Setup registers the element type.
func (p *Plugin) Setup(h *coreplugin.Host) error {
	h.RegisterElementType(Type{})
	return nil
}

// Body is where a link element leads: a page of the wiki or an external
// address, exactly one of them.
type Body struct {
	ElementID int64  `json:"element_id,omitempty"`
	URL       string `json:"url,omitempty"`
}

// Type is the element type "Link".
type Type struct{}

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string {
	return map[string]string{"en": "Link", "de": "Link"}
}

// EmptyBody implements content.ElementType: no target chosen yet.
func (Type) EmptyBody() json.RawMessage { return json.RawMessage(`{}`) }

// decode reads a body strictly (unknown fields are refused).
func decode(raw json.RawMessage) (*Body, error) {
	b := &Body{}
	if len(bytes.TrimSpace(raw)) == 0 {
		return b, nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(b); err != nil {
		return nil, apperr.BadRequest("invalid link: %v", err)
	}
	b.URL = strings.TrimSpace(b.URL)
	return b, nil
}

// checkURL allows absolute http and https addresses with a host and without
// user data (no "https://user:password@…"), at most MaxURL long. Other
// schemes (javascript:, data:, file: …) are refused.
func checkURL(raw string) (string, error) {
	if len(raw) > MaxURL {
		return "", apperr.BadRequest("url: at most %d characters", MaxURL)
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Opaque != "" {
		return "", apperr.BadRequest("url: an address starting with https:// (or http://)")
	}
	if u.User != nil {
		return "", apperr.BadRequest("url: an address without user name or password")
	}
	return u.String(), nil
}

// Normalize implements content.ElementType: a page or an address, not both.
// An empty link (just created) is kept; it leads nowhere until it is set.
func (Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	b, err := decode(raw)
	if err != nil {
		return nil, err
	}
	switch {
	case b.ElementID < 0:
		return nil, apperr.BadRequest("element_id: the page the link leads to")
	case b.ElementID > 0 && b.URL != "":
		return nil, apperr.BadRequest("a link leads to a page or to an address, not both")
	case b.URL != "":
		if b.URL, err = checkURL(b.URL); err != nil {
			return nil, err
		}
	}
	return json.Marshal(b)
}

// Prepare implements content.Preparer: a page must be one the person saving
// may view, listed (no block) and not a link itself (no chains), checked
// with their permissions.
func (t Type) Prepare(ctx context.Context, svc *content.Service, _ int64, _, _ string, raw json.RawMessage) (json.RawMessage, error) {
	norm, err := t.Normalize(raw)
	if err != nil {
		return nil, err
	}
	b, _ := decode(norm)
	if b.ElementID == 0 {
		return norm, nil
	}
	// once when saving: the page with the permissions of the person saving
	dst, err := svc.GetElement(ctx, b.ElementID, "", false)
	if err != nil {
		return nil, apperr.BadRequest("the page the link leads to was not found")
	}
	if dst.Type == TypeID || svc.Unlisted(dst.Type) {
		return nil, apperr.BadRequest("a link leads to a page, not to another link or a block")
	}
	return norm, nil
}

// Target implements content.Linker: the address of the page (when the
// viewer may view it) or the external address.
func (Type) Target(ctx context.Context, rc content.RenderContext, raw json.RawMessage) string {
	b, err := decode(raw)
	if err != nil {
		return ""
	}
	if b.URL != "" {
		u, err := checkURL(b.URL)
		if err != nil {
			return ""
		}
		return u
	}
	if b.ElementID <= 0 || rc.Service == nil {
		return ""
	}
	vis, err := rc.Service.VisibleElements(ctx, []int64{b.ElementID})
	if err != nil || !vis[b.ElementID] {
		return ""
	}
	if p := rc.Service.Path(ctx, "element", b.ElementID, rc.Lang); p != "" {
		return p
	}
	return "/e/" + strconv.FormatInt(b.ElementID, 10)
}

// Text implements content.ElementType: nothing beyond the title and the
// description (the search finds the target itself).
func (Type) Text(json.RawMessage) string { return "" }

// Render implements content.ElementType: where the link leads, for people
// who may edit it and for readers before they are taken there (and without
// JavaScript, e.g. robots); a note when it leads nowhere the viewer may go.
func (t Type) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	de := rc.Lang == "de"
	target := t.Target(ctx, rc, raw)
	if target == "" {
		text := "This link leads nowhere you may go."
		if de {
			text = "Dieser Link führt nirgendwohin, wo Sie hindürfen."
		}
		return fmt.Sprintf(`<p class="ew-muted" role="note">%s</p>`, text), nil
	}
	lead, shown, extra := "This entry leads to", target, ""
	if de {
		lead = "Dieser Eintrag führt zu"
	}
	if strings.HasPrefix(target, "http") {
		if u, err := url.Parse(target); err == nil {
			shown = u.Host + strings.TrimSuffix(u.EscapedPath(), "/")
		}
		extra = ` rel="noopener noreferrer"`
	}
	return fmt.Sprintf(`<p class="ewl" data-ew-widget="link" data-element="%d">%s <a class="ewl-target" href="%s"%s>%s</a></p>`,
		rc.ElementID, lead, html.EscapeString(target), extra, html.EscapeString(shown)), nil
}
