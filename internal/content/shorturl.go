package content

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// AppPrefix is the first segment of every page of the interface and of the
// addresses other systems call (SCIM): /app/admin, /app/search, … Content
// owns the rest of the top level (decision of the project owner,
// 02.12.2026).
const AppPrefix = "app"

// reserved are the only first path segments the application uses itself;
// short URLs and the segments of the top level (pages of the category
// Website, top-level categories) never take them:
//   - app: the interface (web/src/main.ts and the plugins, checked by
//     TestReservedCoversRoutes) and SCIM;
//   - api, healthz, readyz: the API and the probes of the operation;
//   - tls-allowed: asked by the proxy before it gets a certificate (it stays
//     at the root, so a proxy whose configuration is older keeps working);
//   - .well-known: fixed by standards (change-password, ACME, …);
//   - admin, login, logout: lead to the pages under /app, as people expect
//     from other systems;
//   - e, c: the lasting links /e/12 and /c/7, stored in pages, e-mails,
//     feeds and bookmarks.
//
// Files of the interface (/assets/…, /brand/…, /favicon.ico) have a dot in
// their name, which no segment of content has: they never collide.
var reserved = map[string]bool{
	AppPrefix: true, "api": true, "healthz": true, "readyz": true, "tls-allowed": true, ".well-known": true,
	"admin": true, "login": true, "logout": true,
	"e": true, "c": true,
}

// Reserved reports whether the application uses name as the first segment
// of its own addresses.
func Reserved(name string) bool { return reserved[name] }

// NormalizeShortURL cleans a short URL ("Mein Kalender" -> "mein-kalender",
// "/team/hr/" -> "team/hr"). An empty result removes the short URL.
func NormalizeShortURL(raw string) (string, error) {
	raw = strings.Trim(strings.TrimSpace(raw), "/")
	if raw == "" {
		return "", nil
	}
	var segs []string
	for _, seg := range strings.Split(raw, "/") {
		s := Slugify(seg)
		if s == "" {
			return "", apperr.BadRequest("invalid short URL %q: use letters, digits and - (segments separated by /)", raw)
		}
		segs = append(segs, s)
	}
	if len(segs) > 4 {
		return "", apperr.BadRequest("a short URL may have at most 4 segments")
	}
	out := strings.Join(segs, "/")
	if len(out) > 120 {
		return "", apperr.BadRequest("a short URL may have at most 120 characters")
	}
	if Reserved(segs[0]) {
		return "", apperr.BadRequest("the short URL /%s is reserved by the application", segs[0])
	}
	return out, nil
}

// setShortURL stores a (normalized) short URL after checking that it is not
// used by another element or category, and that its first segment is not a
// segment of the top level (a page of the category Website or a top-level
// category, current or former): the top level is one namespace. The lock of
// the segments comes first, as in syncSlug, so neither side slips in.
func (s *Service) setShortURL(ctx context.Context, tx pgx.Tx, etype string, id int64, short string) error {
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ewiki.slugs'))`); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('ewiki.short_url'))`); err != nil {
		return err
	}
	if short != "" {
		taken, err := shortTaken(ctx, tx, short, etype, id)
		if err != nil {
			return err
		}
		if taken {
			free, err := freeShortURL(ctx, tx, short, etype, id)
			if err != nil {
				return err
			}
			return apperr.Conflict("the address /%s is already used by another page, category or short URL; free is for example /%s", short, free)
		}
	}
	table := "elements"
	if etype == "category" {
		table = "categories"
	}
	var old *string
	if err := tx.QueryRow(ctx, `SELECT short_url FROM `+table+` WHERE id=$1`, id).Scan(&old); err != nil {
		return err
	}
	if old != nil && *old != "" && *old != short {
		// the former short URL keeps working (redirect) until it is used again
		if err := addAlias(ctx, tx, "short", 0, *old, etype, id); err != nil {
			return err
		}
	}
	if short != "" {
		if _, err := tx.Exec(ctx, `DELETE FROM url_aliases WHERE scope='short' AND slug=$1`, short); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE `+table+` SET short_url=NULLIF($2, '') WHERE id=$1`, id, short)
	return err
}

// shortTaken reports whether a short URL cannot be used by the target:
// another element or category has it, or its first segment is a segment of
// the top level of another target (current or former).
func shortTaken(ctx context.Context, q db.Querier, short, etype string, id int64) (bool, error) {
	first, _, _ := strings.Cut(short, "/")
	var n int
	// acl: internal – uniqueness of addresses
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM elements WHERE short_url=$1 AND NOT ($3 = 'element' AND id = $4))
		+ (SELECT count(*) FROM categories WHERE short_url=$1 AND NOT ($3 = 'category' AND id = $4))
		+ (SELECT count(*) FROM path_slugs p
			LEFT JOIN elements e ON p.target_type='element' AND e.id=p.target_id
			LEFT JOIN categories c ON p.target_type='category' AND c.id=p.target_id
			WHERE p.parent_id=0 AND p.slug=$2 AND NOT (p.target_type=$3 AND p.target_id=$4)
			  AND COALESCE(e.deleted_at, c.deleted_at) IS NULL AND (e.id IS NOT NULL OR c.id IS NOT NULL))
		+ (SELECT count(*) FROM url_aliases WHERE scope='path' AND parent_id=0 AND slug=$2 AND NOT (target_type=$3 AND target_id=$4))`,
		short, first, etype, id).Scan(&n)
	return n > 0, err
}

// shortStartTaken reports whether a segment of the top level would collide
// with the short URL (current or former) of another target: the same name
// or the first segment of a longer one.
func shortStartTaken(ctx context.Context, q db.Querier, slug, etype string, id int64) (bool, error) {
	var n int
	// acl: internal – uniqueness of addresses
	err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM elements WHERE (short_url=$1 OR short_url LIKE $1 || '/%') AND deleted_at IS NULL AND NOT ($2 = 'element' AND id = $3))
		+ (SELECT count(*) FROM categories WHERE (short_url=$1 OR short_url LIKE $1 || '/%') AND deleted_at IS NULL AND NOT ($2 = 'category' AND id = $3))
		+ (SELECT count(*) FROM url_aliases WHERE scope='short' AND (slug=$1 OR slug LIKE $1 || '/%') AND NOT (target_type=$2 AND target_id=$3))`,
		slug, etype, id).Scan(&n)
	return n > 0, err
}

// freeShortURL proposes a free variant of a short URL (its first segment
// with -2, -3 …).
func freeShortURL(ctx context.Context, q db.Querier, short, etype string, id int64) (string, error) {
	first, rest, nested := strings.Cut(short, "/")
	for i := 2; i < 1000; i++ {
		cand := fmt.Sprintf("%s-%d", first, i)
		if nested {
			cand += "/" + rest
		}
		taken, err := shortTaken(ctx, q, cand, etype, id)
		if err != nil {
			return "", err
		}
		if !taken {
			return cand, nil
		}
	}
	return fmt.Sprintf("%s-%s%d", first, etype[:1], id), nil
}

// SetShortURL changes the short URL of an element or category (Edit permission).
func (s *Service) SetShortURL(ctx context.Context, etype string, id int64, raw string) (string, error) {
	short, err := NormalizeShortURL(raw)
	if err != nil {
		return "", err
	}
	// edit permission on the element (its own rights) or the category
	switch etype {
	case "element":
		if _, err = s.ElementCategory(ctx, id, acl.Edit); err != nil {
			return "", err
		}
	case "category":
		if err := s.require(ctx, id, acl.Edit); err != nil {
			return "", err
		}
	default:
		return "", apperr.BadRequest("type must be element or category")
	}
	var noted int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.setShortURL(ctx, tx, etype, id, short); err != nil {
			return err
		}
		// with the transaction: never a second connection while one is held
		return s.andNote(ctx, tx, &noted, "update", etype, id, audit.Log(ctx, tx, etype+".short_url", etype, id, nil, map[string]string{"short_url": short}))
	})
	if err != nil {
		return "", err
	}
	s.fireNoted(ctx, noted, "update", etype, id)
	return short, nil
}

// Resolved is the target of a short URL.
type Resolved struct {
	Type string `json:"type"` // element | category
	ID   int64  `json:"id"`
	// Path is the current address (readable path in the language of the
	// address, or the short URL); Redirect is set when the address was a
	// former one (old path or short URL): show Path instead. Paths holds the
	// readable path per language.
	Path     string            `json:"path"`
	Redirect bool              `json:"redirect"`
	Lang     string            `json:"lang,omitempty"` // language of the readable path
	Paths    map[string]string `json:"paths"`
}

// Resolve finds the element or category of an address the caller may view:
// a readable path (/a/b/c), a short URL or a former one of both. Addresses
// of the application itself (Reserved) are never content.
func (s *Service) Resolve(ctx context.Context, raw string) (*Resolved, error) {
	raw = strings.Trim(strings.TrimSpace(raw), "/")
	first, _, _ := strings.Cut(raw, "/")
	if raw == "" || Reserved(strings.ToLower(first)) {
		return nil, apperr.NotFound("page")
	}
	if s.cfg.Get().UI.ReadableURLs {
		var segs []string
		for _, seg := range strings.Split(raw, "/") {
			if seg, err := url.PathUnescape(seg); err == nil && seg != "" {
				segs = append(segs, strings.ToLower(seg))
			}
		}
		if len(segs) == 0 || len(segs) > 30 {
			return nil, apperr.NotFound("page")
		}
		r, aliased, lang, err := s.resolvePath(ctx, segs)
		if err == nil {
			if err := s.checkVisible(ctx, r); err != nil {
				return nil, err
			}
			r.Paths = s.Paths(ctx, r.Type, r.ID)
			if lang == "" || r.Paths[lang] == "" {
				lang = s.DefaultLanguage()
			}
			r.Lang, r.Path = lang, r.Paths[lang]
			// former segments or segments of several languages mixed: to the path of one language
			valid := false
			for _, p := range r.Paths {
				valid = valid || p == "/"+strings.ToLower(raw)
			}
			r.Redirect = aliased || (r.Path != "" && !valid)
			return r, nil
		}
		if st, _, _ := apperr.Status(err); st != http.StatusNotFound {
			return nil, err
		}
		// not a readable path: perhaps a short URL
	}
	short, err := NormalizeShortURL(raw)
	if err != nil || short == "" {
		return nil, apperr.NotFound("page")
	}
	r := &Resolved{}
	// acl: checked below (checkVisible: CanElement)
	err = s.pool.QueryRow(ctx, `SELECT 'element', e.id FROM elements e WHERE e.short_url=$1 AND e.deleted_at IS NULL
		UNION ALL SELECT 'category', c.id FROM categories c WHERE c.short_url=$1 AND c.deleted_at IS NULL LIMIT 1`, short).Scan(&r.Type, &r.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		// a former short URL
		err = s.pool.QueryRow(ctx, `SELECT target_type, target_id FROM url_aliases WHERE scope='short' AND slug=$1`, short).Scan(&r.Type, &r.ID)
		r.Redirect = err == nil
	}
	if err != nil {
		return nil, apperr.NotFound("page")
	}
	if err := s.checkVisible(ctx, r); err != nil {
		return nil, err
	}
	if r.Redirect {
		// to the current short URL, or else the readable path
		var cur *string
		table := "elements"
		if r.Type == "category" {
			table = "categories"
		}
		_ = s.pool.QueryRow(ctx, `SELECT short_url FROM `+table+` WHERE id=$1`, r.ID).Scan(&cur)
		if cur != nil && *cur != "" {
			r.Path = "/" + *cur
		}
	}
	r.Paths = s.Paths(ctx, r.Type, r.ID)
	if r.Path == "" {
		r.Path = r.Paths[s.DefaultLanguage()]
	}
	return r, nil
}

// NormalizeImageURL checks an image address for link previews: a path on this
// site (/api/v1/files/…, /assets/…) or an http(s) URL. "" is allowed.
func NormalizeImageURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, " \t\r\n\"'<>\\") {
		return "", apperr.BadRequest("invalid image address")
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw, nil
	}
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != "" {
		return raw, nil
	}
	return "", apperr.BadRequest("invalid image address: use a path like /api/v1/files/… or an http(s) URL")
}
