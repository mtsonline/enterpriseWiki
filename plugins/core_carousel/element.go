package core_carousel

// Carousels are elements of the type core.carousel (decision of the project
// owner, 01.12.2026): they live in a category – the category Website (0)
// unless another one is chosen – with its permissions, the trash, versions
// and the audit of elements. The body holds the settings of the carousel;
// the name is the title of the element. Slides and feed items stay in the
// tables of the plugin and belong to the element (carousel_element_id):
// news slides point to pages and feed items are a cache, neither belongs
// into versions.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TypeID is the element type of carousels.
const TypeID = "core.carousel"

// ManagePerm is needed, in addition to the permissions of the element, to
// create, change or delete a carousel and its slides.
const ManagePerm = "core.carousel.manage"

// PublishPerm shows a published page as news in a carousel.
const PublishPerm = "core.carousel.publish"

// settings is the body of a carousel element (Carousel without the
// element's id, name and category).
type settings struct {
	Position  string   `json:"position"`
	Audience  string   `json:"audience"`
	Autoplay  int      `json:"autoplay"`
	MaxSlides int      `json:"max_slides"`
	Feeds     []string `json:"feeds"`
	Sources   string   `json:"sources"`
	FeedItems int      `json:"feed_items"`
	Enabled   bool     `json:"enabled"`
	Order     int      `json:"order"`
	// AllowPrivate: the feeds of this carousel may be on internal
	// addresses – only while config.yaml allows them (feeds.allow_private)
	AllowPrivate bool `json:"allow_private"`
}

func (c Carousel) settings() settings {
	return settings{Position: c.Position, Audience: c.Audience, Autoplay: c.Autoplay, MaxSlides: c.MaxSlides, Feeds: c.Feeds,
		Sources: c.Sources, FeedItems: c.FeedItems, Enabled: c.Enabled, Order: c.Order, AllowPrivate: c.AllowPrivate}
}

func (c *Carousel) apply(s settings) {
	c.Position, c.Audience, c.Autoplay, c.MaxSlides, c.Feeds = s.Position, s.Audience, s.Autoplay, s.MaxSlides, s.Feeds
	c.Sources, c.FeedItems, c.Enabled, c.Order, c.AllowPrivate = s.Sources, s.FeedItems, s.Enabled, s.Order, s.AllowPrivate
	if c.Feeds == nil {
		c.Feeds = []string{}
	}
}

// decodeSettings reads and checks a stored or sent body.
func decodeSettings(raw json.RawMessage) (settings, error) {
	var s settings
	if len(raw) > 0 {
		dec := json.NewDecoder(strings.NewReader(string(raw)))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&s); err != nil {
			return s, apperr.BadRequest("invalid carousel: %v", err)
		}
	}
	c := Carousel{Name: "-"}
	c.apply(s)
	if err := c.validate(); err != nil {
		return s, err
	}
	return c.settings(), nil
}

// Type is the element type core.carousel.
type Type struct{ p *Plugin }

// TypeID implements content.ElementType.
func (t *Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (t *Type) Labels() map[string]string {
	return map[string]string{"en": "Carousel", "de": "Karussell"}
}

// Normalize implements content.ElementType: valid settings.
func (t *Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	s, err := decodeSettings(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(s)
}

// Render implements content.ElementType: the page of the element only says
// what the carousel is; it is shown where it is placed, with its slides.
func (t *Type) Render(_ context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	if _, err := decodeSettings(raw); err != nil {
		return "", err
	}
	if rc.Lang == "de" {
		return "<p>Ein Karussell. Es erscheint dort, wo es platziert ist.</p>", nil
	}
	return "<p>A carousel. It is shown where it is placed.</p>", nil
}

// Text implements content.ElementType (carousels are never in the search).
func (t *Type) Text(json.RawMessage) string { return "" }

// EmptyBody implements content.ElementType: shown only where it is placed.
func (t *Type) EmptyBody() json.RawMessage {
	raw, _ := json.Marshal(Carousel{Enabled: true, Audience: "all", MaxSlides: 10, FeedItems: 5, Feeds: []string{}}.settings())
	return raw
}

// Unlisted implements content.Unlisted: carousels are shown where they are
// placed, never in listings, sources, feeds or the search.
func (t *Type) Unlisted() bool { return true }

// CheckCreate implements content.Guard: creating a carousel needs
// ManagePerm besides the permission to create in the category.
func (t *Type) CheckCreate(ctx context.Context, _ *content.Service, _ int64) error {
	return perm.Require(ctx, ManagePerm)
}

// CheckChange implements content.Guard: changing, moving, deleting or
// restoring a carousel needs ManagePerm besides the permissions of the
// element. Feeds on internal addresses can only be switched on while
// config.yaml allows them (the first of two stages; a carousel that has
// them on keeps them, switching off is always possible). A carousel has one
// language (its slides carry the languages): no translations.
func (t *Type) CheckChange(ctx context.Context, _ *content.Service, el *content.Element, oldBody, newBody json.RawMessage) error {
	if err := perm.Require(ctx, ManagePerm); err != nil {
		return err
	}
	// (a new element or a copy has no id yet: its first body is no translation)
	if el.ID != 0 && oldBody == nil && newBody != nil {
		return apperr.BadRequest("a carousel has one language: its slides are translated in the carousel itself")
	}
	if newBody == nil {
		return nil
	}
	var was, now settings
	_ = json.Unmarshal(oldBody, &was)
	if err := json.Unmarshal(newBody, &now); err != nil {
		return apperr.BadRequest("invalid carousel: %v", err)
	}
	if now.AllowPrivate && !was.AllowPrivate && !t.p.host.Config.Get().Feeds.AllowPrivate {
		return apperr.BadRequest("feeds on internal addresses can only be allowed once feeds.allow_private is set in config.yaml")
	}
	return nil
}

type querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// list returns the carousels (not in the trash) with their settings,
// ordered by their order and id. viewer limits them to the carousels the
// caller may view; without it every carousel is returned (the background
// fetching of feeds, which shows nothing).
func (p *Plugin) list(ctx context.Context, q querier, viewer bool) ([]Carousel, error) {
	args := []any{TypeID}
	where := ""
	if viewer {
		f, err := p.host.ACL.ElementFilter(ctx, identity.From(ctx), acl.View)
		if err != nil {
			return nil, err
		}
		where = " AND " + f.SQL("e", &args)
	}
	// acl: filtered by ElementFilter for viewers; without it only for the
	// fetching of feeds in the background (see list)
	rows, err := q.Query(ctx, `SELECT e.id, e.category_id, COALESCE(NULLIF(e.titles->>e.original_lang, ''), ''), r.body
		FROM elements e
		JOIN LATERAL (SELECT body FROM element_revisions WHERE element_id = e.id AND lang = e.original_lang ORDER BY rev DESC LIMIT 1) r ON true
		WHERE e.type = $1 AND e.deleted_at IS NULL`+where+`
		ORDER BY (r.body->>'order')::int, e.id`, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Carousel, error) {
		var c Carousel
		var raw json.RawMessage
		if err := r.Scan(&c.ID, &c.CategoryID, &c.Name, &raw); err != nil {
			return c, err
		}
		var s settings
		if err := json.Unmarshal(raw, &s); err != nil {
			return c, err
		}
		c.apply(s)
		return c, nil
	})
}

// get returns a carousel the caller may view; edit also requires the
// permission to edit its element (slides, feeds, order). The settings come
// from the list of carousels the caller may view: the element API gives
// the body only to its editors.
func (p *Plugin) get(ctx context.Context, id int64, edit bool) (*Carousel, error) {
	el, err := p.host.Content.GetElement(ctx, id, "", false)
	if err != nil {
		return nil, err
	}
	if el.Type != TypeID {
		return nil, apperr.NotFound("carousel")
	}
	if edit && !hasPerm(el.Permissions, "edit") {
		return nil, apperr.Forbidden("only who may edit the carousel changes its slides")
	}
	all, err := p.list(ctx, p.host.DB, true)
	if err != nil {
		return nil, err
	}
	for _, c := range all {
		if c.ID == id {
			return &c, nil
		}
	}
	return nil, apperr.NotFound("carousel")
}

func hasPerm(perms []string, p string) bool {
	for _, x := range perms {
		if x == p {
			return true
		}
	}
	return false
}

// guestView is the rule a new carousel in the category Website gets: the
// category has no rules of its own (only the administration sees it), but
// its carousels are for everybody; news slides are shown only to who may
// view their page.
var guestView = content.ElementRuleInput{SubjectType: "guest", Permissions: acl.View}

// create makes a carousel an element of its category (default: the
// category Website, which gets the rule guestView).
func (p *Plugin) create(ctx context.Context, in Carousel) (*Carousel, error) {
	if err := in.validate(); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(in.settings())
	lang := p.host.Config.Get().I18n.DefaultLanguage
	el, err := p.host.Content.CreateElement(ctx, content.ElementInput{CategoryID: in.CategoryID, Type: TypeID, Lang: lang, Title: in.Name, Body: body})
	if err != nil {
		return nil, err
	}
	if in.CategoryID == content.SiteCategory {
		if _, err := p.host.Content.AddElementRule(ctx, el.ID, guestView); err != nil {
			// without its rule nobody but the administration would see it
			_ = p.host.Content.DeleteElement(ctx, el.ID)
			return nil, err
		}
	}
	return p.get(ctx, el.ID, false)
}

// update saves a new version of a carousel's settings (in its language).
func (p *Plugin) update(ctx context.Context, id int64, in Carousel) (*Carousel, error) {
	cur, err := p.host.Content.GetElement(ctx, id, "", false)
	if err != nil {
		return nil, err
	}
	if cur.Type != TypeID {
		return nil, apperr.NotFound("carousel")
	}
	if err := in.validate(); err != nil {
		return nil, err
	}
	body, _ := json.Marshal(in.settings())
	if _, err := p.host.Content.SaveElement(ctx, id, content.SaveInput{Lang: cur.OriginalLang, Title: in.Name, Body: body}); err != nil {
		return nil, err
	}
	// the items of feeds that are no longer part of the carousel
	if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_carousel_feed_items WHERE carousel_element_id=$1 AND NOT (feed = ANY($2))`, id, in.Feeds); err != nil {
		return nil, err
	}
	return p.get(ctx, id, false)
}
