package server

// The visitor account of the demo (decision of the project owner,
// 03.12.2026): guests only ever view, so the demo can create an account
// "demo" with the password "demo" for visitors who want to try more. Its
// password is known to all, so the server protects the account itself:
// nothing of it can be changed (password, profile, addresses, keys, sign-in
// methods), its sessions are not listed (they show the devices of other
// visitors) and failed sign-ins never lock it (auth.LocalProvider). It
// lives as long as the demo and goes with it.

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/auth"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/worker"
)

// DemoVisitorPassword is the password of the demo visitor account. It is
// shown on the sign-in page; it is shorter than the minimum length, which
// only this account may have (set by the demo, never through the API).
const DemoVisitorPassword = "demo"

// errDemoVisitor answers a change the demo visitor may not make.
var errDemoVisitor = apperr.New(http.StatusForbidden, "demo_visitor", "the demo account cannot change this")

// demoVisitorWrites are the parts of the own account the demo visitor may
// still change (shared by all visitors, harmless): the inbox, watches and
// the consent to the privacy policy. Every other change below /api/v1/me
// is refused, so that a new route there is protected by default.
var demoVisitorWrites = []string{
	"/api/v1/me/inbox",
	"/api/v1/me/watches",
	"/api/v1/me/watch-assignments",
	"/api/v1/me/consent",
}

// demoVisitorRefuses reports whether the request of p must be refused
// because p is the demo visitor: changes to the own account and to its
// sign-in methods, and the list of its sessions.
func demoVisitorRefuses(r *http.Request, p *identity.Principal) bool {
	if p == nil || !p.DemoVisitor {
		return false
	}
	path := r.URL.Path
	under := func(prefix string) bool { return path == prefix || strings.HasPrefix(path, prefix+"/") }
	// the sessions of the shared account are those of other visitors
	if under("/api/v1/me/sessions") {
		return true
	}
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	if under("/api/v1/me") {
		for _, ok := range demoVisitorWrites {
			if under(ok) {
				return false
			}
		}
		return true
	}
	// enrolling sign-in methods and the routes of their plugins
	return under("/api/v1/auth/mfa/enroll") || strings.HasPrefix(path, "/api/v1/x/mfa.") ||
		under("/api/v1/auth/password-reset")
}

// demoVisitorName is the user name of the visitor account of this site
// (accounts may be shared by the sites of an instance).
func (s *Server) demoVisitorName() string {
	if s.app.Site != "main" {
		return "demo-" + s.app.Site
	}
	return "demo"
}

// demoVisitor creates the visitor account with the demo: a group with the
// permissions of an editor in the demo area, the account in it. A person
// with the same user name already there: the demo goes on without it.
func demoVisitor(d *demoRun, r *demoRefs) {
	if d.err != nil {
		return
	}
	name := d.s.demoVisitorName()
	var taken bool
	if err := d.s.app.DB.QueryRow(d.ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE provider='local' AND lower(username)=lower($1))`, name).Scan(&taken); err != nil {
		d.err = err
		return
	}
	if taken {
		d.s.log.Info("demo: visitor account skipped, the user name is taken", "username", name)
		d.skipped = append(d.skipped, "visitor")
		return
	}
	grp := d.create("group", "/api/v1/admin/groups", map[string]any{"name": "Demo: Besucher" + r.suffix,
		"description": "Demo"})
	d.call(http.MethodPost, fmt.Sprintf("/api/v1/categories/%d/acl", r.root), map[string]any{"subject_type": "group", "subject_id": grp, "preset": "editor"}, nil)
	// a long random password first (the API asks for the minimum length);
	// the known one is set below, for this account only
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		d.err = err
		return
	}
	// random letters may lack a class the password rule asks for (three of
	// lowercase, uppercase, digits, symbols): one of each is added
	uid := d.create("user", "/api/v1/admin/users", map[string]any{"username": name, "password": base64.RawURLEncoding.EncodeToString(buf) + "aA1-", "display_name": "Demo"})
	d.call(http.MethodPut, fmt.Sprintf("/api/v1/admin/groups/%d/members/%d", grp, uid), nil, nil)
	if d.err != nil {
		return
	}
	hash, err := auth.HashPassword(DemoVisitorPassword)
	if err != nil {
		d.err = err
		return
	}
	if _, err := d.s.app.DB.Exec(d.ctx, `UPDATE users SET password_hash=$2, demo_visitor=true WHERE id=$1`, uid, hash); err != nil {
		d.err = err
	}
}

// demoVisitorLogin is the hint of the sign-in page: user name and password
// of the visitor account while it exists (nil otherwise).
func (s *Server) demoVisitorLogin(ctx context.Context) (map[string]string, error) {
	var name string
	// acl: public – the account is made to be known (demo)
	err := s.app.DB.QueryRow(ctx, `SELECT u.username FROM users u JOIN demo_objects o ON o.kind='user' AND o.ref=u.id::text
		WHERE u.demo_visitor AND NOT u.disabled LIMIT 1`).Scan(&name)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return map[string]string{"username": name, "password": DemoVisitorPassword}, nil
}

// removeDemoVisitor deletes the visitor account among the users of the demo
// (the other demo people cannot sign in and go with the demo tables).
func (s *Server) removeDemoVisitor(ctx context.Context, users []int64) error {
	if len(users) == 0 {
		return nil
	}
	rows, err := s.app.DB.Query(ctx, `SELECT id FROM users WHERE id = ANY($1) AND demo_visitor`, users)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	// internal: the demo removes what it created, with the rights of the system
	sys := identity.With(ctx, identity.CLI())
	for _, id := range ids {
		if err := s.app.Auth.DeleteUser(sys, id); err != nil {
			return fmt.Errorf("demo visitor: %w", err)
		}
	}
	return nil
}

// ---------------------------------------------------------------- daily rebuild

// rebuildDemo removes the demo and creates it anew (with the visitor
// account if it had one), with the rights of the administrator who created
// it: everything visitors changed is gone. The rebuild never has more
// rights than that administrator has now.
func (s *Server) rebuildDemo(ctx context.Context) error {
	var creator int64
	err := s.app.DB.QueryRow(ctx, `SELECT ref::bigint FROM demo_objects WHERE kind='creator' LIMIT 1`).Scan(&creator)
	if errors.Is(err, pgx.ErrNoRows) {
		return apperr.BadRequest("the demo is not installed")
	}
	if err != nil {
		return err
	}
	p, err := s.app.Auth.LoadPrincipal(ctx, creator)
	if err != nil || !p.Admin() {
		return apperr.BadRequest("the administrator who created the demo is no administrator any more: create the demo again")
	}
	var visitor bool
	if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM users u JOIN demo_objects o ON o.kind='user' AND o.ref=u.id::text WHERE u.demo_visitor)`).Scan(&visitor); err != nil {
		return err
	}
	actx := identity.With(ctx, p)
	if err := s.removeDemo(actx); err != nil {
		return err
	}
	if _, err := s.createDemo(actx, visitor); err != nil {
		return err
	}
	return audit.Log(actx, s.app.DB, "demo.rebuild", "site", 0, nil, map[string]any{"visitor": visitor})
}

// registerDemoRebuild: the job that rebuilds the demo once a day at the
// time of demo.rebuild_at (time of the server). The day is written first
// (demo_rebuilds), so it runs once a day, also in a cluster and after a
// restart; a missed time runs at the next check the same day.
func (s *Server) registerDemoRebuild() {
	if s.app.Workers == nil {
		return
	}
	s.app.Workers.Register(worker.Job{Name: "demo.rebuild", Interval: time.Minute,
		Active: func() bool { return s.app.Config.Get().Demo.RebuildAt != "" },
		Run: func(ctx context.Context) error {
			hour, minute, ok := config.ParseClock(s.app.Config.Get().Demo.RebuildAt)
			if !ok {
				return nil
			}
			now := time.Now()
			if now.Before(time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())) {
				return nil
			}
			var installed bool
			if err := s.app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM demo_objects WHERE kind='creator')`).Scan(&installed); err != nil || !installed {
				return err
			}
			tag, err := s.app.DB.Exec(ctx, `INSERT INTO demo_rebuilds(day) VALUES ($1::date) ON CONFLICT DO NOTHING`, now.Format("2006-01-02"))
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			return s.demoLocked(ctx, func() error { return s.rebuildDemo(ctx) })
		}})
}
