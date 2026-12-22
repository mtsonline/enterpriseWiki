// Package core_carousel shows carousels at positions of the template. A
// carousel is an element of the type core.carousel (see element.go); it
// combines news (pages published with the option "as news"), own slides
// and the latest items of external RSS/Atom feeds (fetched in the
// background with the SSRF protection of netguard).
//
// A carousel is shown only to who may view its element. Configuring
// carousels needs core.carousel.manage and the permissions of the element,
// publishing news core.carousel.publish. News are only shown to people who
// may view the page.
package core_carousel

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/feedfetch"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/safe"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

// Plugin is the carousel plugin.
type Plugin struct {
	host *coreplugin.Host
	// fetching: the fetches of feeds running now, per carousel (feeds.go)
	fetching inflight
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Carousel is a carousel as the API shows it: its element (id, category,
// title as name) and its settings (the body of the element).
type Carousel struct {
	ID int64 `json:"id"`
	// CategoryID is the category of the element (default: the category Website, 0)
	CategoryID int64    `json:"category_id"`
	Name       string   `json:"name"`
	Position   string   `json:"position"`
	Audience   string   `json:"audience"` // all | guests | users
	Autoplay   int      `json:"autoplay"` // seconds, 0 = off
	MaxSlides  int      `json:"max_slides"`
	Feeds      []string `json:"feeds"`
	// Sources: the newest elements of these sources become slides
	Sources   string `json:"sources"`
	FeedItems int    `json:"feed_items"`
	Enabled   bool   `json:"enabled"`
	Order     int    `json:"order"`
	// AllowPrivate: feeds on internal addresses (only while config.yaml allows them)
	AllowPrivate bool `json:"allow_private"`
}

// Slide is one slide as shown.
type Slide struct {
	ID        int64      `json:"id,omitempty"`
	Kind      string     `json:"kind"` // manual | news | feed
	ElementID *int64     `json:"element_id,omitempty"`
	Title     string     `json:"title"`
	Text      string     `json:"text"`
	Link      string     `json:"link"`
	Image     string     `json:"image"`
	ImageAlt  string     `json:"image_alt"`
	StartsAt  *time.Time `json:"starts_at,omitempty"`
	EndsAt    *time.Time `json:"ends_at,omitempty"`
	Date      *time.Time `json:"date,omitempty"`   // news: published, feed: item date
	Source    string     `json:"source,omitempty"` // feed: host of the feed
	// Translations of an own slide: title, text and alternative text per
	// language (the fields above are the default language of the wiki).
	Translations map[string]SlideText `json:"translations,omitempty"`
}

// SlideText is an own slide in another language.
type SlideText struct {
	Title    string `json:"title"`
	Text     string `json:"text,omitempty"`
	ImageAlt string `json:"image_alt,omitempty"`
}

func manage(ctx context.Context) error { return perm.Require(ctx, ManagePerm) }

var posRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

func (c *Carousel) validate() error {
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 100 {
		return apperr.BadRequest("a name (max. 100 characters) is required")
	}
	// no position: the carousel shows only where it is placed (Administration
	// → Placement, e.g. for one category)
	if c.Position != "" && !posRe.MatchString(c.Position) {
		return apperr.BadRequest("invalid position")
	}
	switch c.Audience {
	case "all", "guests", "users":
	case "":
		c.Audience = "all"
	default:
		return apperr.BadRequest("audience must be all, guests or users")
	}
	if c.Autoplay != 0 && (c.Autoplay < 3 || c.Autoplay > 60) {
		return apperr.BadRequest("automatic rotation: 3 to 60 seconds (0 = off)")
	}
	if c.MaxSlides <= 0 || c.MaxSlides > 30 {
		c.MaxSlides = 10
	}
	if c.FeedItems <= 0 || c.FeedItems > 20 {
		c.FeedItems = 5
	}
	if _, err := content.ParseSources(c.Sources); err != nil {
		return err
	}
	feeds := []string{}
	for _, f := range c.Feeds {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		u, err := url.Parse(f)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return apperr.BadRequest("feed %q: use an http(s) address", f)
		}
		feeds = append(feeds, u.String())
	}
	if len(feeds) > 10 {
		return apperr.BadRequest("at most 10 feeds per carousel")
	}
	c.Feeds = feeds
	return nil
}

func (s *Slide) validate() error {
	s.Title, s.Text, s.Link = strings.TrimSpace(s.Title), strings.TrimSpace(s.Text), strings.TrimSpace(s.Link)
	if s.Title == "" || utf8.RuneCountInString(s.Title) > 200 || utf8.RuneCountInString(s.Text) > 600 {
		return apperr.BadRequest("title (max. 200) and text (max. 600 characters) are required")
	}
	if s.Link != "" && !safeLink(s.Link) {
		return apperr.BadRequest("the link must be a path on this site or an http(s) address")
	}
	if s.Image != "" && !safeLink(s.Image) {
		return apperr.BadRequest("invalid image address")
	}
	if s.Image != "" && strings.TrimSpace(s.ImageAlt) == "" {
		return apperr.BadRequest("an image needs an alternative text")
	}
	if s.StartsAt != nil && s.EndsAt != nil && s.EndsAt.Before(*s.StartsAt) {
		return apperr.BadRequest("the end is before the start")
	}
	return nil
}

// validateTranslations keeps the translations into the other languages of
// the wiki: an empty title drops a language, the limits are those of the
// slide.
func (s *Slide) validateTranslations(languages []string, defaultLang string) error {
	out := map[string]SlideText{}
	for lang, tr := range s.Translations {
		if lang == defaultLang || !slices.Contains(languages, lang) {
			return apperr.BadRequest("translation into %q: not another language of this wiki", lang)
		}
		tr.Title, tr.Text, tr.ImageAlt = strings.TrimSpace(tr.Title), strings.TrimSpace(tr.Text), strings.TrimSpace(tr.ImageAlt)
		if tr.Title == "" {
			continue
		}
		if utf8.RuneCountInString(tr.Title) > 200 || utf8.RuneCountInString(tr.Text) > 600 || utf8.RuneCountInString(tr.ImageAlt) > 200 {
			return apperr.BadRequest("translation into %q: title at most 200, text at most 600 characters", lang)
		}
		if s.Image != "" && tr.ImageAlt == "" {
			return apperr.BadRequest("translation into %q: an image needs an alternative text", lang)
		}
		out[lang] = tr
	}
	s.Translations = out
	return nil
}

// in returns the slide in lang (its translation, if there is one).
func (s Slide) in(lang string) Slide {
	if tr, ok := s.Translations[lang]; ok && tr.Title != "" {
		s.Title, s.Text = tr.Title, tr.Text
		if tr.ImageAlt != "" {
			s.ImageAlt = tr.ImageAlt
		}
	}
	s.Translations = nil
	return s
}

func safeLink(s string) bool {
	if strings.HasPrefix(s, "/") && !strings.HasPrefix(s, "//") {
		return true
	}
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
}

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("authors", "plugin_carousel_slides.created_by")
	p.host = host
	host.RegisterElementType(&Type{p: p})
	// a carousel deleted for good takes its placements with it
	content.RegisterElementBlock(TypeID + "/")
	// an empty carousel for the wishes of templates (without slides), in
	// the category Website
	host.Content.RegisterInstanceKind(content.InstanceKind{ID: TypeID, Plugin: host.Manifest.ID,
		Create: func(ctx context.Context, in content.InstanceRequest) (string, error) {
			c, err := p.create(ctx, Carousel{CategoryID: content.SiteCategory, Name: in.Name, Position: in.Position, Feeds: []string{}, Enabled: true})
			if err != nil {
				return "", err
			}
			return strconv.FormatInt(c.ID, 10), nil
		},
		Exists: func(ctx context.Context, key string) bool {
			var ok bool
			// acl: internal – whether a carousel created for a wish is still there (not in the trash)
			return host.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM elements WHERE id::text=$1 AND type=$2 AND deleted_at IS NULL)`, key, TypeID).Scan(&ok) == nil && ok
		},
		// (Administration → Content lists carousels as elements of their
		// type, with the permissions of elements: no list of instances)
	})
	host.Content.RegisterPublishOption(host.Manifest.ID, publishOption{p})
	host.RegisterWorker("feeds", 10*time.Minute, p.fetchAll)

	// ---------------------------------------------------------------- public
	// GET /shown – all carousels the caller may view, with their slides;
	// each is a block of its own in the placement ("core.carousel/<id>",
	// its position is the default)
	// action: core.carousel.shown
	host.Handle("GET", "/shown", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return p.shown(r.Context(), r.URL.Query().Get("lang"))
	})
	// GET /targets – carousels news can be published to (for the publish
	// dialog): switched on and visible to the caller
	// action: core.carousel.targets
	host.Handle("GET", "/targets", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if !perm.Has(ctx, PublishPerm) && !perm.Has(ctx, ManagePerm) {
			return []any{}, nil
		}
		all, err := p.list(ctx, host.DB, true)
		if err != nil {
			return nil, err
		}
		out := []Carousel{}
		for _, c := range all {
			if c.Enabled {
				out = append(out, c)
			}
		}
		return out, nil
	})

	// ---------------------------------------------------------------- administration
	// action: core.carousel.list
	host.Handle("GET", "/carousels", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := manage(r.Context()); err != nil {
			return nil, err
		}
		return p.list(r.Context(), host.DB, true)
	})
	save := func(r *http.Request, id int64) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		var c Carousel
		if err := h.Decode(r, &c); err != nil {
			return nil, err
		}
		var out *Carousel
		var err error
		if id == 0 {
			out, err = p.create(ctx, c)
		} else {
			out, err = p.update(ctx, id, c)
		}
		if err != nil {
			return nil, err
		}
		if len(out.Feeds) > 0 {
			// the feeds are read from other servers
			safe.Go(p.host.Log, "carousel feeds", func() { _ = p.fetchCarousel(context.WithoutCancel(ctx), *out) })
		}
		if id == 0 {
			return h.Created{V: out}, nil
		}
		return out, nil
	}
	// action: core.carousel.create
	host.Handle("POST", "/carousels", func(w http.ResponseWriter, r *http.Request) (any, error) { return save(r, 0) })
	// action: core.carousel.update
	host.Handle("PUT", "/carousels/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return save(r, id)
	})
	// DELETE moves the carousel to the trash (restorable with its slides
	// and placements)
	// action: core.carousel.delete
	host.Handle("DELETE", "/carousels/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, id, false); err != nil {
			return nil, err
		}
		if err := host.Content.DeleteElement(ctx, id); err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})
	// GET /carousels/{id}/slides – all slides (also future and expired ones) and the feed state
	// action: core.carousel.slides.list
	host.Handle("GET", "/carousels/{id}/slides", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, id, true); err != nil {
			return nil, err
		}
		slides, err := p.slides(ctx, id, false)
		if err != nil {
			return nil, err
		}
		type state struct {
			Feed      string     `json:"feed"`
			FetchedAt *time.Time `json:"fetched_at"`
			Error     string     `json:"error"`
			Items     int        `json:"items"`
		}
		rows, err := host.DB.Query(ctx, `SELECT s.feed, s.fetched_at, s.error, (SELECT count(*) FROM plugin_carousel_feed_items i WHERE i.carousel_element_id=s.carousel_element_id AND i.feed=s.feed)
			FROM plugin_carousel_feed_state s WHERE s.carousel_element_id=$1 ORDER BY s.feed`, id)
		if err != nil {
			return nil, err
		}
		feeds, err := pgx.CollectRows(rows, pgx.RowToStructByPos[state])
		if err != nil {
			return nil, err
		}
		return map[string]any{"slides": slides, "feeds": feeds}, nil
	})
	saveSlide := func(r *http.Request, carousel, id int64) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, carousel, true); err != nil {
			return nil, err
		}
		var s Slide
		if err := h.Decode(r, &s); err != nil {
			return nil, err
		}
		if id != 0 {
			var kind string
			if err := host.DB.QueryRow(ctx, `SELECT kind FROM plugin_carousel_slides WHERE id=$1 AND carousel_element_id=$2`, id, carousel).Scan(&kind); err != nil {
				return nil, apperr.NotFound("slide")
			}
			s.Kind = kind
		} else {
			s.Kind = "manual"
		}
		if s.Kind == "news" {
			// news: only the period and the order can be changed
			_, err := host.DB.Exec(ctx, `UPDATE plugin_carousel_slides SET starts_at=$3, ends_at=$4 WHERE id=$1 AND carousel_element_id=$2`, id, carousel, s.StartsAt, s.EndsAt)
			return h.NoContent{}, err
		}
		if err := s.validate(); err != nil {
			return nil, err
		}
		cfg := host.Config.Get().I18n
		if err := s.validateTranslations(cfg.Languages, cfg.DefaultLanguage); err != nil {
			return nil, err
		}
		var err error
		if id == 0 {
			err = host.DB.QueryRow(ctx, `INSERT INTO plugin_carousel_slides(carousel_element_id, kind, title, text, link, image, image_alt, starts_at, ends_at, position, created_by, translations)
				VALUES ($1,'manual',$2,$3,$4,$5,$6,$7,$8,(SELECT COALESCE(max(position)+1, 0) FROM plugin_carousel_slides WHERE carousel_element_id=$1),$9,$10) RETURNING id`,
				carousel, s.Title, s.Text, s.Link, s.Image, s.ImageAlt, s.StartsAt, s.EndsAt, identity.From(ctx).ID(), s.Translations).Scan(&s.ID)
		} else {
			s.ID = id
			_, err = host.DB.Exec(ctx, `UPDATE plugin_carousel_slides SET title=$3, text=$4, link=$5, image=$6, image_alt=$7, starts_at=$8, ends_at=$9, translations=$10 WHERE id=$1 AND carousel_element_id=$2`,
				id, carousel, s.Title, s.Text, s.Link, s.Image, s.ImageAlt, s.StartsAt, s.EndsAt, s.Translations)
		}
		if err != nil {
			return nil, err
		}
		_ = audit.Log(ctx, host.DB, "carousel.slide", "element", carousel, nil, s)
		if id == 0 {
			return h.Created{V: s}, nil
		}
		return s, nil
	}
	// action: core.carousel.slides.create
	host.Handle("POST", "/carousels/{id}/slides", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		return saveSlide(r, id, 0)
	})
	// action: core.carousel.slides.update
	host.Handle("PUT", "/carousels/{id}/slides/{slide}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		sid, err := h.PathID(r, "slide")
		if err != nil {
			return nil, err
		}
		return saveSlide(r, id, sid)
	})
	// action: core.carousel.slides.delete
	host.Handle("DELETE", "/carousels/{id}/slides/{slide}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		sid, err := h.PathID(r, "slide")
		if err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, id, true); err != nil {
			return nil, err
		}
		if _, err := host.DB.Exec(ctx, `DELETE FROM plugin_carousel_slides WHERE id=$1 AND carousel_element_id=$2`, sid, id); err != nil {
			return nil, err
		}
		_ = audit.Log(ctx, host.DB, "carousel.slide_delete", "element", id, map[string]any{"slide": sid}, nil)
		return h.NoContent{}, nil
	})
	// PUT /carousels/{id}/order {"slides": [3, 1, 2]}
	// action: core.carousel.order
	host.Handle("PUT", "/carousels/{id}/order", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := p.get(ctx, id, true); err != nil {
			return nil, err
		}
		var in struct {
			Slides []int64 `json:"slides"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			for i, sid := range in.Slides {
				if _, err := tx.Exec(ctx, `UPDATE plugin_carousel_slides SET position=$3 WHERE id=$1 AND carousel_element_id=$2`, sid, id, i); err != nil {
					return err
				}
			}
			return audit.Log(ctx, tx, "carousel.order", "element", id, nil, map[string]any{"slides": in.Slides})
		})
		return h.NoContent{}, err
	})
	// POST /carousels/{id}/refresh – fetch the feeds now
	// action: core.carousel.refresh
	host.Handle("POST", "/carousels/{id}/refresh", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ctx := r.Context()
		if err := manage(ctx); err != nil {
			return nil, err
		}
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		c, err := p.get(ctx, id, true)
		if err != nil {
			return nil, err
		}
		if err := p.fetchCarousel(ctx, *c); err != nil {
			return nil, apperr.BadRequest("%v", err) // the error is also shown in the feed state
		}
		return h.NoContent{}, audit.Log(ctx, host.DB, "carousel.refresh", "element", id, nil, nil)
	})
	return nil
}

// slides loads the own and news slides of a carousel (current ones only if active).
func (p *Plugin) slides(ctx context.Context, carousel int64, active bool) ([]Slide, error) {
	rows, err := p.host.DB.Query(ctx, `SELECT id, kind, element_id, title, text, link, image, image_alt, starts_at, ends_at, created_at, translations
		FROM plugin_carousel_slides WHERE carousel_element_id=$1 AND (NOT $2 OR ((starts_at IS NULL OR starts_at <= now()) AND (ends_at IS NULL OR ends_at > now())))
		ORDER BY position, id`, carousel, active)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Slide, error) {
		var s Slide
		var created time.Time
		err := r.Scan(&s.ID, &s.Kind, &s.ElementID, &s.Title, &s.Text, &s.Link, &s.Image, &s.ImageAlt, &s.StartsAt, &s.EndsAt, &created, &s.Translations)
		if s.Kind == "news" {
			s.Date = &created
		}
		return s, err
	})
}

// shown returns the carousels the caller sees, with their slides and their
// default position.
func (p *Plugin) shown(ctx context.Context, lang string) ([]map[string]any, error) {
	me := identity.From(ctx)
	signedIn := me != nil && me.ID() != 0
	cars, err := p.list(ctx, p.host.DB, true)
	if err != nil {
		return nil, err
	}
	if lang == "" {
		lang = p.host.Config.Get().I18n.DefaultLanguage
	}
	out := []map[string]any{}
	for _, c := range cars {
		if !c.Enabled || (c.Audience == "guests" && signedIn) || (c.Audience == "users" && !signedIn) {
			continue
		}
		list, err := p.slides(ctx, c.ID, true)
		if err != nil {
			return nil, err
		}
		visible := make([]Slide, 0, len(list))
		for _, s := range list {
			if s.Kind == "news" {
				if s.ElementID == nil {
					continue
				}
				v, err := p.host.Content.GetElement(ctx, *s.ElementID, lang, false)
				if err != nil {
					continue // not visible to the caller (or deleted)
				}
				s.Title = v.Title // in the language of the viewer
				if v.URL != "" {
					s.Link = v.URL
				}
			}
			visible = append(visible, s.in(lang))
		}
		items, err := p.feedSlides(ctx, c)
		if err != nil {
			return nil, err
		}
		visible = append(visible, items...)
		els, err := p.sourceSlides(ctx, c, lang, visible)
		if err != nil {
			return nil, err
		}
		visible = append(visible, els...)
		if len(visible) > c.MaxSlides {
			visible = visible[:c.MaxSlides]
		}
		// an image of a server that is not allowed is left out: the browser
		// would not load it (Content-Security-Policy), and asking that server
		// would tell it who reads the page (media.image_allow)
		cfg := p.host.Config.Get()
		for i := range visible {
			if visible[i].Image != "" && !cfg.ImageAllowed(visible[i].Image) {
				visible[i].Image = ""
			}
		}
		if len(visible) == 0 {
			continue
		}
		out = append(out, map[string]any{"id": c.ID, "name": c.Name, "autoplay": c.Autoplay, "position": c.Position, "order": c.Order, "slides": visible})
	}
	return out, nil
}

// sourceSlides are the newest elements of the carousel's sources the
// viewer may see (title, summary, preview image).
func (p *Plugin) sourceSlides(ctx context.Context, c Carousel, lang string, have []Slide) ([]Slide, error) {
	srcs, err := content.ParseSources(c.Sources)
	if err != nil || len(srcs) == 0 {
		return nil, nil
	}
	set, err := p.host.Content.ResolveSources(ctx, srcs)
	if err != nil || set.Empty() {
		return nil, err
	}
	list, _, err := p.host.Content.ListIn(ctx, content.ListOptions{Sources: set, Lang: lang, Order: "created", Limit: c.FeedItems, SummaryLen: 200, SkipListings: true})
	if err != nil {
		return nil, err
	}
	seen := map[int64]bool{}
	for _, s := range have {
		if s.ElementID != nil {
			seen[*s.ElementID] = true
		}
	}
	out := make([]Slide, 0, len(list))
	for _, e := range list {
		if seen[e.ID] {
			continue // already a news slide
		}
		id, created := e.ID, e.CreatedAt
		s := Slide{Kind: "news", ElementID: &id, Title: e.Title, Text: e.Summary, Link: fmt.Sprintf("/e/%d", e.ID), Date: &created, ImageAlt: e.Title}
		if v, err := p.host.Content.GetElement(ctx, e.ID, lang, true); err == nil {
			if v.URL != "" {
				s.Link = v.URL
			}
			if v.PreviewImage != "" {
				s.Image = v.PreviewImage
				if !strings.Contains(s.Image, "/") {
					s.Image = "/api/v1/files/" + s.Image
				}
			} else {
				s.Image = firstImage(v.HTML)
			}
		}
		out = append(out, s)
	}
	return out, nil
}

func (p *Plugin) feedSlides(ctx context.Context, c Carousel) ([]Slide, error) {
	if len(c.Feeds) == 0 {
		return nil, nil
	}
	rows, err := p.host.DB.Query(ctx, `SELECT feed, title, link, summary, image, published_at FROM (
			SELECT *, row_number() OVER (PARTITION BY feed ORDER BY published_at DESC NULLS LAST, fetched_at DESC) AS n
			FROM plugin_carousel_feed_items WHERE carousel_element_id=$1 AND feed = ANY($2)) x
		WHERE n <= $3 ORDER BY published_at DESC NULLS LAST`, c.ID, c.Feeds, c.FeedItems)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Slide, error) {
		var s Slide
		var feed string
		err := r.Scan(&feed, &s.Title, &s.Link, &s.Text, &s.Image, &s.Date)
		s.Kind = "feed"
		if u, e := url.Parse(feed); e == nil {
			s.Source = strings.TrimPrefix(u.Host, "www.")
		}
		return s, err
	})
}

// ---------------------------------------------------------------- publish option "as news"

type publishOption struct{ p *Plugin }

func (publishOption) ID() string { return "core.carousel" }

// Apply adds the published page as news to the chosen carousels:
// {"carousels": [1, 2], "until": "2026-12-31"}.
func (o publishOption) Apply(ctx context.Context, svc *content.Service, el *content.ElementView, value json.RawMessage) error {
	if !perm.Has(ctx, "core.carousel.publish") && !perm.Has(ctx, "core.carousel.manage") {
		return apperr.ErrForbidden
	}
	var in struct {
		Carousels []int64 `json:"carousels"`
		Until     string  `json:"until"`
	}
	if err := json.Unmarshal(value, &in); err != nil {
		return err
	}
	if len(in.Carousels) == 0 {
		return nil
	}
	var until *time.Time
	if in.Until != "" {
		t, err := time.Parse("2006-01-02", in.Until)
		if err != nil {
			return apperr.BadRequest("until: YYYY-MM-DD")
		}
		t = t.Add(24 * time.Hour)
		until = &t
	}
	full, err := svc.GetElement(ctx, el.ID, el.Lang, true)
	if err != nil {
		return err
	}
	text, img := summary(full.HTML, 240), firstImage(full.HTML)
	if full.PreviewImage != "" {
		img = full.PreviewImage
		if !strings.Contains(img, "/") {
			img = "/api/v1/files/" + img
		}
	}
	// only carousels that are switched on and that the caller may view
	cars, err := o.p.list(ctx, o.p.host.DB, true)
	if err != nil {
		return err
	}
	targets := []int64{}
	for _, c := range cars {
		if c.Enabled {
			targets = append(targets, c.ID)
		}
	}
	uid := identity.From(ctx).ID()
	for _, cid := range in.Carousels {
		if _, err := o.p.host.DB.Exec(ctx, `INSERT INTO plugin_carousel_slides(carousel_element_id, kind, element_id, title, text, link, image, image_alt, ends_at, position, created_by)
			SELECT $1, 'news', $2, $3, $4, $5, $6, $3, $7, (SELECT COALESCE(min(position)-1, 0) FROM plugin_carousel_slides WHERE carousel_element_id=$1), $8
			WHERE $1 = ANY($9::bigint[])
			ON CONFLICT (carousel_element_id, element_id) WHERE kind = 'news' DO UPDATE SET title=EXCLUDED.title, text=EXCLUDED.text, image=EXCLUDED.image,
				ends_at=EXCLUDED.ends_at, created_at=now()`,
			cid, el.ID, full.Title, text, fmt.Sprintf("/e/%d", el.ID), img, until, uid, targets); err != nil {
			return err
		}
		_ = audit.Log(ctx, o.p.host.DB, "carousel.news", "element", cid, nil, map[string]any{"element_id": el.ID, "until": in.Until})
	}
	return nil
}

func summary(src string, max int) string { return feedfetch.Summary(src, max) }
func firstImage(src string) string       { return feedfetch.FirstImage(src) }
