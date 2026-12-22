package site_seo

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// The longest own title and description (characters): search engines
// show about 60 and 160; the rest is room, not an invitation.
const (
	maxTitle       = 120
	maxDescription = 320
)

// Meta are the search engine settings of one page or category.
type Meta struct {
	NoIndex      bool              `json:"noindex"`
	Titles       map[string]string `json:"titles"`       // own title per language
	Descriptions map[string]string `json:"descriptions"` // own description per language
}

func (m *Meta) empty() bool { return !m.NoIndex && len(m.Titles) == 0 && len(m.Descriptions) == 0 }

// check cleans m: only configured languages, plain single-line text,
// empty texts dropped, the lengths kept.
func (s *site) check(m *Meta) error {
	langs := s.host.Content.Languages()
	var err error
	if m.Titles, err = cleanTexts(m.Titles, langs, maxTitle); err != nil {
		var e textError
		if errors.As(err, &e) {
			switch e.kind {
			case "language":
				return apperr.BadRequest("title for search engines: unknown language %q", e.lang)
			case "control":
				return apperr.BadRequest("title for search engines (%s): no line breaks or control characters", e.lang)
			}
			return apperr.BadRequest("title for search engines (%s): at most %d characters", e.lang, maxTitle)
		}
		return err
	}
	if m.Descriptions, err = cleanTexts(m.Descriptions, langs, maxDescription); err != nil {
		var e textError
		if errors.As(err, &e) {
			switch e.kind {
			case "language":
				return apperr.BadRequest("description for search engines: unknown language %q", e.lang)
			case "control":
				return apperr.BadRequest("description for search engines (%s): no line breaks or control characters", e.lang)
			}
			return apperr.BadRequest("description for search engines (%s): at most %d characters", e.lang, maxDescription)
		}
		return err
	}
	return nil
}

// textError names what is wrong with a text of one language.
type textError struct{ kind, lang string } // kind: language, control or long

func (e textError) Error() string { return e.kind + " " + e.lang }

// cleanTexts keeps the texts of configured languages that are plain
// single-line text of at most most characters (trimmed; empty ones are
// dropped).
func cleanTexts(in map[string]string, langs []string, most int) (map[string]string, error) {
	out := map[string]string{}
	for l, v := range in {
		if !contains(langs, l) {
			return nil, textError{"language", l}
		}
		v = strings.TrimSpace(v)
		if !utf8.ValidString(v) || strings.ContainsFunc(v, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return nil, textError{"control", l}
		}
		if utf8.RuneCountInString(v) > most {
			return nil, textError{"long", l}
		}
		if v != "" {
			out[l] = v
		}
	}
	return out, nil
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// column is the column of the row for a page (element) or category.
func column(typ string) string {
	if typ == "category" {
		return "category_id"
	}
	return "element_id"
}

// load reads the settings of a page or category (empty: none).
func (s *site) load(ctx context.Context, q db.Querier, typ string, id int64) (Meta, error) {
	m := Meta{Titles: map[string]string{}, Descriptions: map[string]string{}}
	// acl: internal – the callers checked the permission on the target
	err := q.QueryRow(ctx, `SELECT noindex, titles, descriptions FROM plugin_seo_pages WHERE `+column(typ)+` = $1`, id).Scan(&m.NoIndex, &m.Titles, &m.Descriptions)
	if errors.Is(err, pgx.ErrNoRows) {
		return m, nil
	}
	return m, err
}

// store writes checked settings in the transaction of the change; empty
// settings remove the row.
func (s *site) store(ctx context.Context, q db.Querier, typ string, id int64, m *Meta) error {
	col := column(typ)
	if m.empty() {
		// acl: internal – as above
		_, err := q.Exec(ctx, `DELETE FROM plugin_seo_pages WHERE `+col+` = $1`, id)
		return err
	}
	// acl: internal – as above
	_, err := q.Exec(ctx, `INSERT INTO plugin_seo_pages(`+col+`, noindex, titles, descriptions) VALUES ($1,$2,$3,$4)
		ON CONFLICT (`+col+`) DO UPDATE SET noindex = EXCLUDED.noindex, titles = EXCLUDED.titles, descriptions = EXCLUDED.descriptions, updated_at = now()`,
		id, m.NoIndex, m.Titles, m.Descriptions)
	return err
}

// field is the part "Search engines" of the editing of every page: sent as
// fields["site.seo"] and stored in the transaction of the page.
type field struct{ s *site }

func (f field) ID() string { return id }

// Check validates the settings sent with a page (saving a page already
// needs the permission to edit it).
func (f field) Check(_ context.Context, _ *content.Service, _, _ int64, _ string, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var m Meta
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return nil, apperr.BadRequest("settings for search engines: %v", err)
	}
	if err := f.s.check(&m); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}

// Store saves the checked settings with the page.
func (f field) Store(ctx context.Context, tx pgx.Tx, elementID int64, raw json.RawMessage) error {
	var m Meta
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	return f.s.storeAudited(ctx, tx, "element", elementID, &m)
}

// storeAudited saves the settings of a page or category with an audit
// entry (element.seo, category.seo) that names them before and after;
// unchanged settings write no entry.
func (s *site) storeAudited(ctx context.Context, tx pgx.Tx, typ string, id int64, m *Meta) error {
	before, err := s.load(ctx, tx, typ, id)
	if err != nil {
		return err
	}
	if err := s.store(ctx, tx, typ, id, m); err != nil {
		return err
	}
	after, err := s.load(ctx, tx, typ, id)
	if err != nil {
		return err
	}
	if reflect.DeepEqual(before, after) {
		return nil
	}
	return audit.Log(ctx, tx, typ+".seo", typ, id, map[string]any{"seo": before}, map[string]any{"seo": after})
}

// head is the hook on the head of pages rendered for guests: the own
// title and description, no indexing, structured data (jsonld.go), the
// addresses in the languages the page is written in.
func (s *site) head(ctx context.Context, h *content.PageHead) {
	typ := "element"
	if h.Type != "element" {
		typ = "category" // a category or the start page (the root category)
	}
	m, err := s.load(ctx, s.host.DB, typ, h.ID)
	if err != nil {
		s.host.Log.Warn("search engines: reading the settings of a page failed", "type", typ, "id", h.ID, "err", err)
		return
	}
	if v := m.Titles[h.Lang]; v != "" {
		h.Title = v
	}
	if v := m.Descriptions[h.Lang]; v != "" {
		h.Description = v
	}
	h.NoIndex = h.NoIndex || m.NoIndex
	if !h.NoIndex {
		s.structured(ctx, h, typ)
	}
	if h.NoIndex || s.base() == "" {
		return // no alternates for a page that is not to be indexed
	}
	langs, err := s.writtenIn(ctx, typ, h.ID)
	if err != nil {
		s.host.Log.Warn("search engines: reading the languages of a page failed", "type", typ, "id", h.ID, "err", err)
		return
	}
	paths, err := s.host.Content.PathsMany(ctx, typ, []int64{h.ID})
	if err != nil {
		s.host.Log.Warn("search engines: reading the paths of a page failed", "type", typ, "id", h.ID, "err", err)
		return
	}
	e := entry{typ: typ, id: h.ID, langs: langs}
	addrs, langOf := addresses(e, paths[h.ID], s.host.Content.Languages(), s.host.Content.DefaultLanguage())
	if len(addrs) < 2 {
		return // one address for every language: nothing to tell apart
	}
	h.Alternates = map[string]string{}
	for _, a := range addrs {
		h.Alternates[langOf[a]] = s.base() + a
	}
}

// writtenIn returns the languages a page or category has a title in.
func (s *site) writtenIn(ctx context.Context, typ string, id int64) ([]string, error) {
	table := "elements"
	if typ == "category" {
		table = "categories"
	}
	var langs []string
	// acl: internal – the page is shown to a guest already (prerender)
	err := s.host.DB.QueryRow(ctx, `SELECT ARRAY(SELECT jsonb_object_keys(titles)) FROM `+table+` WHERE id = $1`, id).Scan(&langs)
	return langs, err
}

// metaRoutes registers the routes of the settings of pages and
// categories.
func (s *site) metaRoutes() {
	// GET /elements/{id}/meta: the settings of a page, for its editor
	// (only who may edit the page).
	// action: site.seo.elements.get
	s.host.Handle("GET", "/elements/{id}/meta", func(w http.ResponseWriter, r *http.Request) (any, error) {
		eid, err := httpx.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		if _, err := s.host.Content.ElementAccess(r.Context(), eid, acl.Edit); err != nil {
			return nil, err
		}
		return s.load(r.Context(), s.host.DB, "element", eid)
	})
	// GET /categories/{id}/meta: the settings of a category (only who
	// may manage it).
	// action: site.seo.categories.get
	s.host.Handle("GET", "/categories/{id}/meta", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cid, err := s.manageCategory(r)
		if err != nil {
			return nil, err
		}
		return s.load(r.Context(), s.host.DB, "category", cid)
	})
	// PUT /categories/{id}/meta: change the settings of a category; the
	// views for guests are renewed with the change.
	// action: site.seo.categories.update
	s.host.Handle("PUT", "/categories/{id}/meta", func(w http.ResponseWriter, r *http.Request) (any, error) {
		cid, err := s.manageCategory(r)
		if err != nil {
			return nil, err
		}
		var m Meta
		if err := httpx.Decode(r, &m); err != nil {
			return nil, err
		}
		if err := s.check(&m); err != nil {
			return nil, err
		}
		ctx := r.Context()
		tx, err := s.host.DB.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = tx.Rollback(ctx) }()
		if err := s.storeAudited(ctx, tx, "category", cid, &m); err != nil {
			return nil, err
		}
		after, err := s.host.Content.TouchCategoryTx(ctx, tx, cid)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(ctx); err != nil {
			return nil, err
		}
		after()
		return s.load(ctx, s.host.DB, "category", cid)
	})
}

// manageCategory checks that the caller may manage the category of the
// request and returns its id.
func (s *site) manageCategory(r *http.Request) (int64, error) {
	cid, err := httpx.PathID(r, "id")
	if err != nil {
		return 0, err
	}
	p := identity.From(r.Context())
	if p == nil {
		return 0, apperr.ErrUnauthorized
	}
	if !s.host.ACL.Can(r.Context(), p, cid, acl.Manage) {
		return 0, apperr.Forbidden("search engine settings of this category")
	}
	return cid, nil
}
