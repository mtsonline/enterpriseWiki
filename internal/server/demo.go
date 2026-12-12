package server

// Demo content (Administration -> Demo): one click creates a demo area that
// shows as many features as possible; "remove demo" deletes everything it
// created without a trace. "Reset site" brings the whole site back to the
// state of its first start.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// demoTables maps the kinds of demo objects to their tables, in the order
// they are removed (dependent objects first).
var demoTables = []struct{ kind, table string }{
	{"comment", "plugin_comments"},
	{"event", "plugin_events"},
	{"property", "plugin_prop_defs"},
	{"newsletter", "plugin_newsletter_lists"},
	{"medium", "media"},
	{"element", "elements"},
	{"category", "categories"},
	{"group", "groups"},
	{"user", "users"},
}

// demoEntity maps kinds to the entity types of the audit log.
var demoEntity = map[string][]string{
	"element": {"element"}, "category": {"category"}, "medium": {"medium", "media"},
	"user": {"user"}, "group": {"group"},
	"event": {"event"}, "comment": {"comment"}, "property": {"property"},
	"newsletter": {"newsletter", "newsletter_issue"},
}

type demoStatus struct {
	Installed bool           `json:"installed"`
	CreatedAt *time.Time     `json:"created_at,omitempty"`
	Objects   map[string]int `json:"objects"`
	SiteName  string         `json:"site_name"`
	// Skipped: parts of the demo left out when it was created (a plugin
	// switched off, no permission); only in the answer to the creation
	Skipped []string `json:"skipped,omitempty"`
	// Visitor: the demo has the visitor account (demovisitor.go)
	Visitor bool `json:"visitor"`
	// Busy: the demo is being created, removed or built anew right now (by
	// hand or the daily rebuild); the other values may be in between then
	Busy bool `json:"busy"`
	// RebuildAt: the daily rebuild (demo.rebuild_at, "" = never)
	RebuildAt string `json:"rebuild_at"`
	// LastRebuild: the day of the last daily rebuild
	LastRebuild *time.Time `json:"last_rebuild,omitempty"`
}

func (s *Server) routesDemo() {
	s.registerDemoRebuild()
	// action: core.demo.rebuild
	s.handle("POST /api/v1/admin/demo/rebuild", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		if err := s.demoLocked(r.Context(), func() error { return s.rebuildDemo(r.Context()) }); err != nil {
			return nil, err
		}
		return s.demoStatus(r.Context())
	})
	// action: core.demo.settings
	s.handle("PUT /api/v1/admin/demo/settings", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in config.Demo
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if _, _, ok := config.ParseClock(in.RebuildAt); in.RebuildAt != "" && !ok {
			return nil, apperr.BadRequest("rebuild_at must be a time HH:MM (24 hours) or empty")
		}
		if err := s.app.Config.Update(func(c *config.Config) error { c.Demo = in; return nil }); err != nil {
			return nil, err
		}
		_ = audit.Log(r.Context(), s.app.DB, "demo.settings", "site", 0, nil, in)
		return s.demoStatus(r.Context())
	})
	// action: core.demo.status
	s.handle("GET /api/v1/admin/demo", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return s.demoStatus(r.Context())
	})
	// action: core.demo.create
	s.handle("POST /api/v1/admin/demo", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		// optional: {"visitor": true} also creates the visitor account
		var in struct {
			Visitor bool `json:"visitor"`
		}
		if r.ContentLength != 0 {
			if err := h.Decode(r, &in); err != nil {
				return nil, err
			}
		}
		var skipped []string
		err := s.demoLocked(r.Context(), func() (err error) { skipped, err = s.createDemo(r.Context(), in.Visitor); return err })
		if err != nil {
			return nil, err
		}
		st, err := s.demoStatus(r.Context())
		if st != nil {
			st.Skipped = skipped
		}
		return st, err
	})
	// action: core.demo.remove
	s.handle("DELETE /api/v1/admin/demo", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		return h.NoContent{}, s.demoLocked(r.Context(), func() error { return s.removeDemo(r.Context()) })
	})
	// action: core.demo.reset
	s.handle("POST /api/v1/admin/reset", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			Confirm  string `json:"confirm"`
			Password string `json:"password"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if err := s.resetSite(r.Context(), in.Confirm, in.Password); err != nil {
			return nil, err
		}
		return map[string]string{"status": "reset"}, nil
	})
}

func (s *Server) demoStatus(ctx context.Context) (*demoStatus, error) {
	st := &demoStatus{Objects: map[string]int{}, SiteName: s.app.Config.Get().UI.SiteName}
	rows, err := s.app.DB.Query(ctx, `SELECT kind, count(*), min(created_at) FROM demo_objects GROUP BY kind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var n int
		var at time.Time
		if err := rows.Scan(&k, &n, &at); err != nil {
			return nil, err
		}
		if k != "home" && k != "creator" { // the start page set by the demo and who created it are no objects
			st.Objects[k] = n
		}
		if st.CreatedAt == nil || at.Before(*st.CreatedAt) {
			st.CreatedAt = &at
		}
	}
	st.Installed = len(st.Objects) > 0
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	st.RebuildAt = s.app.Config.Get().Demo.RebuildAt
	if st.Busy, err = s.demoBusy(ctx); err != nil {
		return nil, err
	}
	if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN demo_objects o ON o.kind='user' AND o.ref=u.id::text WHERE u.demo_visitor),
		(SELECT max(at) FROM demo_rebuilds)`).Scan(&st.Visitor, &st.LastRebuild); err != nil {
		return nil, err
	}
	return st, nil
}

// ---------------------------------------------------------------- creating

// demoRun executes API calls in-process with the rights of the
// administrator who started the demo and records what they created.
type demoRun struct {
	s       *Server
	ctx     context.Context
	langs   []string // active languages, default first
	err     error
	status  int      // HTTP status of the failed call
	skipped []string // optional parts that were not possible
	// the start pages of the categories (see demoStartPages)
	pages demoPages
	// visitor: also the visitor account (demovisitor.go)
	visitor bool
}

// optional runs a part of the demo that depends on plugins, settings or
// permissions: if it is refused (plugin off, no permission), the demo goes
// on without it.
func (d *demoRun) optional(name string, fn func()) {
	if d.err != nil {
		return
	}
	fn()
	if d.err != nil && (d.status == http.StatusForbidden || d.status == http.StatusNotFound || d.status == http.StatusBadRequest) {
		d.s.log.Info("demo: part skipped", "part", name, "err", d.err)
		d.skipped = append(d.skipped, name)
		d.err, d.status = nil, 0
	}
}

func (d *demoRun) track(kind string, ref any) {
	if d.err != nil {
		return
	}
	_, err := d.s.app.DB.Exec(d.ctx, `INSERT INTO demo_objects(kind, ref) VALUES ($1,$2) ON CONFLICT DO NOTHING`, kind, fmt.Sprint(ref))
	if err != nil {
		d.err = err
	}
}

// call performs one API request; out receives the JSON answer.
func (d *demoRun) call(method, path string, body any, out any) {
	if d.err != nil {
		return
	}
	var rd io.Reader
	ct := "application/json"
	switch b := body.(type) {
	case nil:
	case *multipartBody:
		rd, ct = b.buf, b.ct
	default:
		data, err := json.Marshal(b)
		if err != nil {
			d.err = err
			return
		}
		rd = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, rd).WithContext(d.ctx)
	req.Header.Set("Content-Type", ct)
	if host := d.s.app.Config.Get().Server.BaseURL; host != "" {
		if i := strings.Index(host, "://"); i >= 0 {
			req.Host = strings.SplitN(host[i+3:], "/", 2)[0]
		}
	}
	rec := httptest.NewRecorder()
	d.s.Handler().ServeHTTP(rec, req)
	if rec.Code >= 300 {
		d.status = rec.Code
		d.err = fmt.Errorf("demo: %s %s: %d %s", method, path, rec.Code, strings.TrimSpace(rec.Body.String()))
		return
	}
	if out != nil && rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			d.err = fmt.Errorf("demo: %s %s: %w", method, path, err)
		}
	}
}

type idResp struct {
	ID int64 `json:"id"`
}

// create calls POST and records the new object.
func (d *demoRun) create(kind, path string, body any) int64 {
	var r idResp
	d.call(http.MethodPost, path, body, &r)
	if d.err == nil {
		if r.ID == 0 {
			d.err = fmt.Errorf("demo: POST %s returned no id", path)
			return 0
		}
		d.track(kind, r.ID)
	}
	return r.ID
}

type multipartBody struct {
	buf *bytes.Buffer
	ct  string
}

func multipartFile(meta any, name string, data []byte) *multipartBody {
	buf := &bytes.Buffer{}
	mw := multipart.NewWriter(buf)
	if meta != nil {
		m, _ := json.Marshal(meta)
		_ = mw.WriteField("meta", string(m))
	}
	fw, _ := mw.CreateFormFile("file", name)
	_, _ = fw.Write(data)
	_ = mw.Close()
	return &multipartBody{buf: buf, ct: mw.FormDataContentType()}
}

// demoLocked runs fn while it holds the lock of the demo of this site:
// creating, removing and rebuilding never overlap, neither a rebuild by hand
// with the daily one nor two nodes of a cluster (else one removes what the
// other is building, and the visitor account was lost). The lock is a
// PostgreSQL advisory lock on a connection of its own; it goes with the
// connection if the node dies.
func (s *Server) demoLocked(ctx context.Context, fn func() error) error {
	conn, err := s.app.DB.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	key := s.demoLockKey()
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock(hashtext($1))`, key); err != nil {
		return err
	}
	defer func() { _, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, key) }()
	return fn()
}

func (s *Server) demoLockKey() string { return "ewiki.demo:" + s.app.Site }

// demoBusy reports whether the demo is being created, removed or built
// anew right now (someone holds the lock of demoLocked). It only tries the
// lock and gives it back at once.
func (s *Server) demoBusy(ctx context.Context) (bool, error) {
	conn, err := s.app.DB.Acquire(ctx)
	if err != nil {
		return false, err
	}
	defer conn.Release()
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtext($1))`, s.demoLockKey()).Scan(&got); err != nil {
		return false, err
	}
	if got {
		_, err = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtext($1))`, s.demoLockKey())
	}
	return !got, err
}

func (s *Server) createDemo(ctx context.Context, visitor bool) ([]string, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID == 0 {
		return nil, apperr.BadRequest("the demo needs an administrator account (CLI: --as USER)")
	}
	st, err := s.demoStatus(ctx)
	if err != nil {
		return nil, err
	}
	if st.Installed {
		return nil, apperr.New(http.StatusConflict, "demo_installed", "the demo is already installed")
	}
	dp := *p
	dp.Via = "demo" // in-process, exactly the administrator's rights
	d := &demoRun{s: s, ctx: identity.With(ctx, &dp), visitor: visitor}
	cfg := s.app.Config.Get()
	d.langs = append([]string{cfg.I18n.DefaultLanguage}, slices.DeleteFunc(slices.Clone(cfg.I18n.Languages), func(l string) bool { return l == cfg.I18n.DefaultLanguage })...)
	start := time.Now().Add(-time.Second)
	// who created it: a daily rebuild runs with this administrator's rights
	d.track("creator", p.UserID)
	buildDemo(d)
	// files the demo uploaded (removed together with the demo)
	if d.err == nil {
		rows, err := s.app.DB.Query(ctx, `SELECT hash FROM files WHERE created_by=$1 AND created_at >= $2`, p.UserID, start)
		if err == nil {
			hashes, cerr := pgx.CollectRows(rows, pgx.RowTo[string])
			err = cerr
			for _, hs := range hashes {
				d.track("file", hs)
			}
		}
		if err != nil && d.err == nil {
			d.err = err
		}
	}
	if d.err != nil {
		s.log.Warn("demo: creation failed, removing the partial demo", "err", d.err)
		if rerr := s.removeDemo(ctx); rerr != nil {
			s.log.Error("demo: removing the partial demo failed", "err", rerr)
		}
		return nil, apperr.New(http.StatusInternalServerError, "demo_failed", d.err.Error())
	}
	s.app.Bus.Publish(ctx, "*", "")
	return d.skipped, audit.Log(ctx, s.app.DB, "demo.create", "site", 0, nil, nil)
}

// ---------------------------------------------------------------- removing

func (s *Server) removeDemo(ctx context.Context) error {
	refs := map[string][]string{}
	rows, err := s.app.DB.Query(ctx, `SELECT kind, ref FROM demo_objects ORDER BY seq`)
	if err != nil {
		return err
	}
	for rows.Next() {
		var k, r string
		if err := rows.Scan(&k, &r); err != nil {
			rows.Close()
			return err
		}
		refs[k] = append(refs[k], r)
	}
	rows.Close()
	if len(refs) == 0 {
		return nil
	}
	ids := func(k string) []int64 {
		var out []int64
		for _, r := range refs[k] {
			if n, err := strconv.ParseInt(r, 10, 64); err == nil {
				out = append(out, n)
			}
		}
		return out
	}
	// never when a category of the demo is held or holds one (the hold of
	// a person who set it in the demo area stops removing and rebuilding)
	if cats := ids("category"); len(cats) > 0 {
		var held bool
		if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM categories c JOIN categories h
			ON h.legal_hold AND (h.path @> c.path OR h.path <@ c.path) WHERE c.id = ANY($1))`, cats).Scan(&held); err != nil {
			return err
		}
		if held {
			return content.ErrLegalHold
		}
	}
	// the visitor account: deleted as every account is (its rules and the
	// rules it gave are cleaned up like those of any person)
	if err := s.removeDemoVisitor(ctx, ids("user")); err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
		// the whole demo area: also what others added inside it
		if cats := ids("category"); len(cats) > 0 {
			tree := `WITH RECURSIVE t AS (SELECT id FROM categories WHERE id = ANY($1)
				UNION SELECT c.id FROM categories c JOIN t ON c.parent_id = t.id) `
			for _, q := range []struct{ kind, sql string }{
				{"category", tree + `SELECT id::text FROM t`},
				// acl: internal – demo cleanup (administrators)
				{"element", tree + `SELECT e.id::text FROM elements e WHERE e.category_id IN (SELECT id FROM t)`},
			} {
				rows, err := tx.Query(ctx, q.sql, cats)
				if err != nil {
					return err
				}
				more, err := pgx.CollectRows(rows, pgx.RowTo[string])
				if err != nil {
					return err
				}
				for _, m := range more {
					if !slices.Contains(refs[q.kind], m) {
						refs[q.kind] = append(refs[q.kind], m)
					}
				}
			}
		}
		// references by type and id (no foreign keys)
		if err := content.RemoveRefs(ctx, tx, ids("element"), ids("category")); err != nil {
			return err
		}
		for _, t := range demoTables {
			list := ids(t.kind)
			if len(list) == 0 {
				continue
			}
			if t.kind == "category" {
				// children first; the whole subtree belongs to the demo
				// (also what others added inside the demo area)
				tree := `WITH RECURSIVE t AS (SELECT id FROM categories WHERE id = ANY($1)
					UNION SELECT c.id FROM categories c JOIN t ON c.parent_id = t.id) `
				// acl: internal – demo cleanup (administrators)
				if _, err := tx.Exec(ctx, tree+`DELETE FROM elements WHERE category_id IN (SELECT id FROM t)`, list); err != nil {
					return fmt.Errorf("demo elements of categories: %w", err)
				}
				if _, err := tx.Exec(ctx, tree+`DELETE FROM categories WHERE id IN (SELECT id FROM t)`, list); err != nil {
					return fmt.Errorf("demo categories: %w", err)
				}
				continue
			}
			q := `DELETE FROM ` + pgx.Identifier{t.table}.Sanitize() + ` WHERE id = ANY($1)`
			if t.kind == "user" {
				q += ` AND provider = 'demo'` // never a real account
			}
			if _, err := tx.Exec(ctx, q, list); err != nil {
				return fmt.Errorf("demo %s: %w", t.kind, err)
			}
		}
		// the change log of the search: one entry per removed element, so an
		// external search engine removes it too (none without one)
		if list := ids("element"); len(list) > 0 {
			if _, err := tx.Exec(ctx, `DELETE FROM search_changes WHERE element_id = ANY($1)`, list); err != nil {
				return err
			}
			var external bool
			if err := tx.QueryRow(ctx, `SELECT to_regclass('plugin_search_state') IS NOT NULL AND EXISTS (SELECT 1 FROM plugin_search_state)`).Scan(&external); err != nil {
				return err
			}
			if external {
				if _, err := tx.Exec(ctx, `INSERT INTO search_changes(element_id) SELECT unnest($1::bigint[])`, list); err != nil {
					return err
				}
			}
		}
		// traces in the audit log
		for kind, types := range demoEntity {
			if list := ids(kind); len(list) > 0 {
				if _, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE entity_type = ANY($1) AND entity_id = ANY($2)`, types, list); err != nil {
					return err
				}
			}
		}
		if _, err := tx.Exec(ctx, `DELETE FROM audit_log WHERE action = 'demo.create'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM demo_objects`)
		return err
	})
	if err != nil {
		return err
	}
	if _, err := s.app.Files.RemoveUnreferenced(ctx, refs["file"]); err != nil {
		return err
	}
	// the category Website: its look and the arrangement of its page as
	// before the demo (the look only while it is still the demo's; an
	// administrator may have chosen another one meanwhile)
	for _, r := range refs["site"] {
		var before struct {
			Template   string            `json:"template"`
			Placements []json.RawMessage `json:"placements"`
		}
		if json.Unmarshal([]byte(r), &before) != nil {
			continue
		}
		const look = "theme.cms.modern"
		err := pgx.BeginFunc(ctx, s.app.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE categories SET template=$2 WHERE id=$1 AND template=$3`, content.SiteCategory, before.Template, look); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM placements WHERE level='category' AND target='0' AND template=$1`, look); err != nil {
				return err
			}
			for _, row := range before.Placements {
				if _, err := tx.Exec(ctx, `INSERT INTO placements SELECT (jsonb_populate_record(NULL::placements, $1::jsonb || jsonb_build_object('id', nextval(pg_get_serial_sequence('placements', 'id'))))).*`, row); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	s.app.Bus.Publish(ctx, "*", "")
	s.app.Cache.Invalidate(ctx, "demo")
	return audit.Log(ctx, s.app.DB, "demo.remove", "site", 0, nil, nil)
}

// ---------------------------------------------------------------- site reset

// resetSite deletes all content, accounts (except the caller's) and
// settings of the site, as at its first start. confirm must be the site's
// name; local accounts confirm with their password.
func (s *Server) resetSite(ctx context.Context, confirm, password string) error {
	p := identity.From(ctx)
	if p == nil || p.UserID == 0 {
		return apperr.BadRequest("the reset needs the administrator who stays (CLI: --as USER)")
	}
	switch p.Via {
	case "session", "ssh", "cli-as":
	default:
		return apperr.New(http.StatusForbidden, "not_allowed", "a site reset needs a signed-in administrator (no API key)")
	}
	cfg := s.app.Config.Get()
	if strings.TrimSpace(confirm) != cfg.UI.SiteName {
		return apperr.BadRequest("type the name of the site to confirm")
	}
	if p.Via != "cli-as" && p.Provider == "local" {
		var hash *string
		if err := s.app.DB.QueryRow(ctx, `SELECT password_hash FROM users WHERE id=$1`, p.UserID).Scan(&hash); err != nil {
			return err
		}
		if hash == nil || !auth.VerifyPassword(*hash, password) {
			return apperr.New(http.StatusForbidden, "wrong_password", "wrong password")
		}
	}
	// resetting deletes everything: never while a legal hold is set
	// (decision of the project owner, 04.12.2026)
	if held, err := s.app.Content.AnyLegalHold(ctx); err != nil || held {
		if err != nil {
			return err
		}
		return content.ErrLegalHold
	}
	// the demo first: its accounts may live in the shared schema
	if err := s.demoLocked(ctx, func() error { return s.removeDemo(ctx) }); err != nil {
		return err
	}
	shared := !s.app.SeparateAccounts
	var others int
	if err := s.app.Instance.Shared.QueryRow(ctx, `SELECT count(*) FROM sites WHERE name <> $1`, s.app.Site).Scan(&others); err != nil {
		return err
	}
	firstStart := !shared || others == 0 // the accounts belong to this site alone
	// TRUNCATE locks every table one after the other; a job that writes
	// meanwhile can lock them the other way round. PostgreSQL then breaks
	// one side off; if that is the reset, it runs again.
	err := db.TxRetry(ctx, s.app.DB, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = current_schema()
			AND tablename NOT IN ('schema_migrations', 'users') ORDER BY tablename`)
		if err != nil {
			return err
		}
		tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		if len(tables) > 0 {
			names := make([]string, len(tables))
			for i, t := range tables {
				names[i] = pgx.Identifier{t}.Sanitize()
			}
			if _, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(names, ", ")+` RESTART IDENTITY CASCADE`); err != nil {
				return fmt.Errorf("reset: %w", err)
			}
		}
		// a site at its first start has the category Website again
		if err := content.EnsureSiteCategory(ctx, tx); err != nil {
			return fmt.Errorf("reset: %w", err)
		}
		if firstStart {
			// accounts: only the administrator who resets stays
			q := `DELETE FROM users WHERE id <> $1`
			if shared {
				q = `DELETE FROM public.users WHERE id <> $1`
				for _, t := range []string{"public.user_groups", "public.groups", "public.roles"} {
					if _, err := tx.Exec(ctx, `DELETE FROM `+t); err != nil {
						return fmt.Errorf("reset %s: %w", t, err)
					}
				}
			}
			if _, err := tx.Exec(ctx, q, p.UserID); err != nil {
				return fmt.Errorf("reset accounts: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if err := s.app.Files.Wipe(); err != nil {
		return err
	}
	// settings of the site as at the first start (instance settings, address,
	// languages, e-mail and the name stay)
	if err := s.app.Config.Update(func(c *config.Config) error {
		d := config.Defaults()
		d.Mode, d.Database, d.License, d.Sites, d.Server, d.Storage = c.Mode, c.Database, c.License, c.Sites, c.Server, c.Storage
		d.I18n, d.Mail = c.I18n, c.Mail
		d.UI.SiteName = c.UI.SiteName
		// what config.yaml fixes stays as it is
		if err := s.app.Config.CopyFixed(c, d); err != nil {
			return err
		}
		*c = *d
		return nil
	}); err != nil {
		return err
	}
	// roles, the administrator and the welcome page, as "ewiki setup" does
	adminRole, err := s.app.Auth.EnsureRole(ctx, "Administrators", "Full access to everything", true)
	if err != nil {
		return err
	}
	editors, err := s.app.Auth.EnsureRole(ctx, "Editors", "Create and edit content where granted", false)
	if err != nil {
		return err
	}
	if _, err := s.app.Auth.EnsureRole(ctx, "Readers", "Read content where granted", false); err != nil {
		return err
	}
	if _, err := s.app.DB.Exec(ctx, `INSERT INTO user_roles(user_id, role_id) VALUES ($1,$2) ON CONFLICT DO NOTHING`, p.UserID, adminRole); err != nil {
		return err
	}
	s.app.Bus.Publish(ctx, "*", "")
	s.app.Cache.Invalidate(ctx, "reset")
	sctx := identity.With(ctx, identity.CLI())
	if err := s.app.SeedWelcome(sctx, editors); err != nil {
		return err
	}
	s.app.Bus.Publish(ctx, "*", "")
	return audit.Log(ctx, s.app.DB, "site.reset", "site", 0, nil, map[string]any{"by": p.Handle()})
}
