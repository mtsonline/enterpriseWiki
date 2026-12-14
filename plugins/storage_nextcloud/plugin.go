// Package storage_nextcloud connects each person's Nextcloud to the media
// library: files are taken from it (an upload from Nextcloud, with every
// check of an upload) and media are saved to it (only what the person may
// download).
//
// A person connects with Login Flow v2: Nextcloud signs the person in and
// gives the wiki an app password only for itself, which the person can
// remove in Nextcloud at any time; the wiki keeps it sealed by the vault
// and removes it in Nextcloud when the connection ends. The wiki never sees
// the Nextcloud password. Everything runs with the person's own account,
// so nobody reaches files of others.
package storage_nextcloud

import (
	"context"
	"embed"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

const (
	id = "storage.nextcloud"
	// flowTTL is how long a sign-in in Nextcloud may take (Nextcloud
	// itself keeps it 20 minutes).
	flowTTL = 20 * time.Minute
)

func init() {
	secrets.Register(secrets.Column{Table: "plugin_storage_nextcloud_accounts", Key: "user_id::text", Value: "app_password", Purpose: "storage.nextcloud.keys_accounts"})
	secrets.Register(secrets.Column{Table: "plugin_storage_nextcloud_flows", Key: "user_id::text", Value: "token", Purpose: "storage.nextcloud.keys_accounts"})
}

func accountAAD(uid int64) string {
	return secrets.AAD("plugin_storage_nextcloud_accounts", strconv.FormatInt(uid, 10))
}

func flowAAD(uid int64) string {
	return secrets.AAD("plugin_storage_nextcloud_flows", strconv.FormatInt(uid, 10))
}

// Plugin connects Nextcloud Files.
type Plugin struct {
	host *coreplugin.Host

	mu  sync.Mutex
	cl  *nc
	sig string
}

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Setup registers the routes.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("accounts", "plugin_storage_nextcloud_accounts.user_id:own", "plugin_storage_nextcloud_flows.user_id:own")
	p.host = host
	p.routes()
	return nil
}

// client returns the client for the current settings (nil: not set up).
func (p *Plugin) client() (*nc, error) {
	m := p.host.Settings()
	base, _ := m["url"].(string)
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	insecure, _ := m["insecure_http"].(bool)
	if base == "" {
		return nil, nil
	}
	low := strings.ToLower(base)
	if !strings.HasPrefix(low, "https://") && !(insecure && strings.HasPrefix(low, "http://")) {
		return nil, apperr.BadRequest("Nextcloud Files: the address must start with https://")
	}
	if strings.ContainsAny(base, " \t\r\n?#@") {
		return nil, apperr.BadRequest("Nextcloud Files: the address is not valid")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cl != nil && p.sig == base {
		return p.cl, nil
	}
	p.cl = &nc{base: base, http: &http.Client{Timeout: 5 * time.Minute, Transport: p.host.TrustTransport(),
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	p.sig = base
	return p.cl, nil
}

func (p *Plugin) connected() (*nc, error) {
	c, err := p.client()
	if err != nil {
		return nil, err
	}
	if c == nil {
		return nil, apperr.Conflict("Nextcloud Files is not set up: enter the address of Nextcloud")
	}
	return c, nil
}

// account returns the login and app password of the calling person.
func (p *Plugin) account(ctx context.Context) (*nc, string, string, error) {
	uid := identity.From(ctx).ID()
	if uid == 0 {
		return nil, "", "", apperr.ErrUnauthorized
	}
	c, err := p.connected()
	if err != nil {
		return nil, "", "", err
	}
	var login string
	var sealed []byte
	err = p.host.DB.QueryRow(ctx, `SELECT login_name, app_password FROM plugin_storage_nextcloud_accounts WHERE user_id=$1`, uid).Scan(&login, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", "", apperr.Conflict("connect your Nextcloud first (profile)")
	}
	if err != nil {
		return nil, "", "", err
	}
	pw, err := p.host.Secrets.Open(sealed, accountAAD(uid))
	if err != nil {
		return nil, "", "", err
	}
	return c, login, string(pw), nil
}

// failed turns an error of Nextcloud into an answer of the wiki.
func failed(err error) error {
	var ae *apperr.Error
	switch {
	case errors.As(err, &ae), errors.Is(err, context.Canceled):
		return err
	case errors.Is(err, errDenied):
		return apperr.Conflict("Nextcloud refused the connection: connect your Nextcloud again (profile)")
	case errors.Is(err, errMissing):
		return apperr.NotFound("file or folder in Nextcloud")
	case errors.Is(err, errForeign):
		return apperr.Conflict("the sign-in in Nextcloud belongs to another server: start connecting again")
	case errors.Is(err, errExists):
		return apperr.Conflict("a file with this name exists in Nextcloud")
	}
	return apperr.Busy("Nextcloud Files: %s", err.Error())
}

// Account is the connection of the own account (GET /me).
type Account struct {
	Configured  bool       `json:"configured"`
	Connected   bool       `json:"connected"`
	LoginName   string     `json:"login_name,omitempty"`
	ConnectedAt *time.Time `json:"connected_at,omitempty"`
}

func (p *Plugin) routes() {
	host := p.host
	me := func(r *http.Request) (int64, error) {
		uid := identity.From(r.Context()).ID()
		if uid == 0 {
			return 0, apperr.ErrUnauthorized
		}
		return uid, nil
	}

	// GET /me: whether the own Nextcloud is connected
	// action: storage.nextcloud.me
	host.Handle("GET", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		c, _ := p.client()
		a := Account{Configured: c != nil}
		var at time.Time
		err = host.DB.QueryRow(r.Context(), `SELECT login_name, connected_at FROM plugin_storage_nextcloud_accounts WHERE user_id=$1`, uid).Scan(&a.LoginName, &at)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return nil, err
		default:
			a.Connected, a.ConnectedAt = true, &at
		}
		return a, nil
	})

	// POST /me/connect: start the sign-in in Nextcloud (the person opens
	// login_url; then POST /me/connect/finish)
	// action: storage.nextcloud.me.connect
	host.Handle("POST", "/me/connect", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		// sign-ins that were never finished are dropped
		if _, err := host.DB.Exec(r.Context(), `DELETE FROM plugin_storage_nextcloud_flows WHERE expires_at <= now()`); err != nil {
			return nil, err
		}
		f, err := c.startFlow(r.Context())
		if err != nil {
			return nil, failed(err)
		}
		sealed, err := host.Secrets.Seal([]byte(f.Poll.Token), flowAAD(uid))
		if err != nil {
			return nil, err
		}
		if _, err := host.DB.Exec(r.Context(), `INSERT INTO plugin_storage_nextcloud_flows(user_id, token, endpoint, expires_at) VALUES ($1,$2,$3,$4)
			ON CONFLICT (user_id) DO UPDATE SET token=EXCLUDED.token, endpoint=EXCLUDED.endpoint, expires_at=EXCLUDED.expires_at`,
			uid, sealed, f.Poll.Endpoint, time.Now().Add(flowTTL)); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]string{"login_url": f.Login}}, nil
	})

	// POST /me/connect/finish: take the app password once the person
	// signed in (202 while the sign-in is not finished)
	// action: storage.nextcloud.me.finish
	host.Handle("POST", "/me/connect/finish", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		var sealed []byte
		var endpoint string
		err = host.DB.QueryRow(r.Context(), `SELECT token, endpoint FROM plugin_storage_nextcloud_flows WHERE user_id=$1 AND expires_at > now()`, uid).Scan(&sealed, &endpoint)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("sign-in in Nextcloud")
		}
		if err != nil {
			return nil, err
		}
		token, err := host.Secrets.Open(sealed, flowAAD(uid))
		if err != nil {
			return nil, err
		}
		cr, err := c.poll(r.Context(), endpoint, string(token))
		if errors.Is(err, errPending) {
			return h.Accepted{V: map[string]bool{"connected": false}}, nil
		}
		if err != nil {
			return nil, failed(err)
		}
		pw, err := host.Secrets.Seal([]byte(cr.AppPassword), accountAAD(uid))
		if err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(r.Context(), host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(r.Context(), `DELETE FROM plugin_storage_nextcloud_flows WHERE user_id=$1`, uid); err != nil {
				return err
			}
			if _, err := tx.Exec(r.Context(), `INSERT INTO plugin_storage_nextcloud_accounts(user_id, login_name, app_password) VALUES ($1,$2,$3)
				ON CONFLICT (user_id) DO UPDATE SET login_name=EXCLUDED.login_name, app_password=EXCLUDED.app_password, connected_at=now()`,
				uid, cr.LoginName, pw); err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, id+".connect", "user", uid, nil, map[string]string{"login_name": cr.LoginName})
		})
		if err != nil {
			return nil, err
		}
		return map[string]bool{"connected": true}, nil
	})

	// DELETE /me: end the connection (the app password is removed in Nextcloud too)
	// action: storage.nextcloud.me.disconnect
	host.Handle("DELETE", "/me", func(w http.ResponseWriter, r *http.Request) (any, error) {
		uid, err := me(r)
		if err != nil {
			return nil, err
		}
		if c, login, pw, err := p.account(r.Context()); err == nil {
			c.revoke(r.Context(), login, pw)
		}
		err = pgx.BeginFunc(r.Context(), host.DB, func(tx pgx.Tx) error {
			var login string
			err := tx.QueryRow(r.Context(), `DELETE FROM plugin_storage_nextcloud_accounts WHERE user_id=$1 RETURNING login_name`, uid).Scan(&login)
			if errors.Is(err, pgx.ErrNoRows) {
				return apperr.NotFound("connection to Nextcloud")
			}
			if err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, id+".disconnect", "user", uid, map[string]string{"login_name": login}, nil)
		})
		if err != nil {
			return nil, err
		}
		return h.NoContent{}, nil
	})

	// GET /files?path=/folder: the files and folders of the own Nextcloud
	// action: storage.nextcloud.files
	host.Handle("GET", "/files", func(w http.ResponseWriter, r *http.Request) (any, error) {
		c, login, pw, err := p.account(r.Context())
		if err != nil {
			return nil, err
		}
		dir, err := cleanPath(r.URL.Query().Get("path"))
		if err != nil {
			return nil, apperr.BadRequest("invalid path")
		}
		entries, err := c.list(r.Context(), login, pw, dir, int(host.Limit(id+".entries")))
		if err != nil {
			return nil, failed(err)
		}
		if entries == nil {
			entries = []Entry{}
		}
		return map[string]any{"path": dir, "entries": entries}, nil
	})

	// POST /import: copy a file of the own Nextcloud into the media library
	// (an upload: rights in the category, size, quota and filters)
	// action: storage.nextcloud.import
	host.Handle("POST", "/import", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			Path        string              `json:"path"`
			CategoryID  int64               `json:"category_id"`
			Title       string              `json:"title"`
			Alt         string              `json:"alt"`
			Description string              `json:"description"`
			Download    *bool               `json:"download"`
			Watermark   media.WatermarkSpec `json:"watermark"`
			ACL         []media.Rule        `json:"acl"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, login, pw, err := p.account(r.Context())
		if err != nil {
			return nil, err
		}
		file, err := cleanPath(in.Path)
		if err != nil || file == "/" {
			return nil, apperr.BadRequest("invalid path")
		}
		if in.CategoryID <= 0 {
			return nil, apperr.BadRequest("category_id is required")
		}
		body, err := c.get(r.Context(), login, pw, file)
		if err != nil {
			return nil, failed(err)
		}
		defer body.Close()
		// a file larger than the limit of uploads stops at the limit (the
		// media library refuses it)
		limited := io.LimitReader(body, host.Files.MaxBytes()+1)
		md, err := host.Media.Upload(r.Context(), media.UploadInput{CategoryID: in.CategoryID, Name: path.Base(file), Title: in.Title, Alt: in.Alt,
			Description: in.Description, Download: in.Download, Watermark: in.Watermark, ACL: in.ACL}, limited)
		if err != nil {
			return nil, err
		}
		return h.Created{V: md}, nil
	})

	// POST /export: save a medium in the own Nextcloud (only what one may
	// download; an existing file is never overwritten)
	// action: storage.nextcloud.export
	host.Handle("POST", "/export", func(w http.ResponseWriter, r *http.Request) (any, error) {
		var in struct {
			MediaID int64  `json:"media_id"`
			Folder  string `json:"folder"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, login, pw, err := p.account(r.Context())
		if err != nil {
			return nil, err
		}
		dir, err := cleanPath(in.Folder)
		if err != nil {
			return nil, apperr.BadRequest("invalid path")
		}
		d, err := host.Media.Deliver(r.Context(), in.MediaID, media.DeliverInput{Download: true})
		if err != nil {
			return nil, err
		}
		if d.ViewOnly || d.Data == nil {
			return nil, apperr.Forbidden("this medium may only be viewed, not downloaded")
		}
		name := path.Base("/" + strings.ReplaceAll(d.Name, "/", "_"))
		target := path.Join(dir, name)
		if err := c.put(r.Context(), login, pw, target, d.Data, d.Mime); err != nil {
			return nil, failed(err)
		}
		if err := audit.Log(r.Context(), host.DB, id+".export", "media", in.MediaID, nil, map[string]string{"path": target}); err != nil {
			return nil, err
		}
		return h.Created{V: map[string]string{"path": target}}, nil
	})

	// POST /test: reach Nextcloud with the settings
	// action: storage.nextcloud.test
	host.Handle("POST", "/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := host.RequirePerm(r, id+".manage"); err != nil {
			return nil, err
		}
		c, err := p.connected()
		if err != nil {
			return nil, err
		}
		v, err := c.status(r.Context())
		if err != nil {
			return nil, apperr.Busy("Nextcloud Files: %s", err.Error())
		}
		return map[string]string{"version": v}, nil
	})
}
