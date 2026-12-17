package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/notify"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Exports of SDK plugins (plan-sdk-import-export-technik.md; manifest in
// internal/sdkplugins/exporters.go). A person asks for pages or
// categories in a format of a plugin; a background job (plugin.exports)
// asks the plugin with the person's call token, so it reads only what the
// person may see, stores the result in the file store and tells the
// person. Only the person may fetch it, for ExportDays; then it is
// removed. What the wiki checks before: the format exists, its options
// fit the schema, every page or category is visible to the person, and
// the person's exports of the day.

const (
	// ExportDays is how long an export can be fetched (as a copy of one's
	// own data).
	ExportDays = 7
	// exportKind is the kind of the notification that an export is ready.
	exportKind = "plugin_export"
	// maxExportObjects is the most pages and categories of one export.
	maxExportObjects = 50
)

func init() { notify.RegisterKind(exportKind, "") }

// ExportFormat is a format of a plugin as the interface offers it.
type ExportFormat struct {
	Plugin      string               `json:"plugin"`
	Exporter    string               `json:"exporter"`
	Label       map[string]string    `json:"label"`
	Description map[string]string    `json:"description,omitempty"`
	Options     []content.MacroParam `json:"options"`
}

// ExportFormats lists the formats of the plugins.
func (a *App) ExportFormats() []ExportFormat {
	out := []ExportFormat{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out
	}
	for _, e := range a.Instance.SDK.Exporters() {
		out = append(out, ExportFormat{Plugin: e.Plugin, Exporter: e.Def.GetName(), Label: e.Def.GetLabel().GetText(),
			Description: e.Def.GetDescription().GetText(), Options: schemaParams(e.Def.GetConfig().GetJson())})
	}
	return out
}

// ExportObject is a page ("element") or category to export.
type ExportObject struct {
	Kind string `json:"kind"`
	ID   int64  `json:"id"`
}

// ExportInput is what a person asks to export.
type ExportInput struct {
	Plugin    string          `json:"plugin"`
	Exporter  string          `json:"exporter"`
	Objects   []ExportObject  `json:"objects"`
	Recursive bool            `json:"recursive"`
	Options   json.RawMessage `json:"options"`
	Lang      string          `json:"lang"`
}

// Export is an export as the person sees it.
type Export struct {
	ID          int64      `json:"id"`
	Plugin      string     `json:"plugin"`
	Exporter    string     `json:"exporter"`
	Status      string     `json:"status"`
	RequestedAt time.Time  `json:"requested_at"`
	FinishedAt  *time.Time `json:"finished_at,omitempty"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Name        string     `json:"name,omitempty"`
	Size        *int64     `json:"size,omitempty"`
	Error       string     `json:"error,omitempty"`
}

// RequestExport records an export of the person of ctx after the checks
// above; the job is woken at once.
func (a *App) RequestExport(ctx context.Context, in ExportInput) (Export, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return Export{}, apperr.ErrUnauthorized
	}
	var found bool
	var options []byte
	for _, e := range a.Instance.SDK.Exporters() {
		if e.Plugin != in.Plugin || e.Def.GetName() != in.Exporter {
			continue
		}
		found = true
		raw := []byte(in.Options)
		if len(raw) == 0 || string(raw) == "null" {
			raw = []byte("{}")
		}
		var v any
		if len(raw) > 4<<10 || json.Unmarshal(raw, &v) != nil {
			return Export{}, apperr.BadRequest("the options of an export are a JSON object of at most 4 KB")
		}
		if obj, ok := v.(map[string]any); !ok || (e.Options == nil && len(obj) > 0) {
			return Export{}, apperr.BadRequest("the options of an export are a JSON object of at most 4 KB")
		}
		if e.Options != nil && e.Options.Validate(v) != nil {
			return Export{}, apperr.BadRequest("the options do not fit the format")
		}
		options = raw
	}
	if !found {
		return Export{}, apperr.NotFound("format")
	}
	if len(in.Objects) == 0 || len(in.Objects) > maxExportObjects {
		return Export{}, apperr.BadRequest("an export holds 1 to 50 pages or categories")
	}
	var elements []int64
	for _, o := range in.Objects {
		switch {
		case o.ID <= 0:
			return Export{}, apperr.NotFound("page")
		case o.Kind == "element":
			elements = append(elements, o.ID)
		case o.Kind == "category":
			if !a.ACL.Can(ctx, p, o.ID, acl.View) {
				return Export{}, apperr.NotFound("category")
			}
		default:
			return Export{}, apperr.BadRequest("an export holds pages (element) and categories (category)")
		}
	}
	seen, err := a.Content.VisibleElements(ctx, elements)
	if err != nil {
		return Export{}, err
	}
	for _, id := range elements {
		if !seen[id] {
			return Export{}, apperr.NotFound("page")
		}
	}
	objects, err := json.Marshal(in.Objects)
	if err != nil {
		return Export{}, err
	}
	perDay := limits.Value(a.Config.Get(), limits.SDKExportsDay)
	var e Export
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_exports WHERE user_id = $1 AND requested_at > now() - interval '1 day'`, p.UserID).Scan(&n); err != nil {
			return err
		}
		if n >= perDay {
			return apperr.TooMany("at most %d exports a day (expert setting %s)", perDay, limits.SDKExportsDay)
		}
		return tx.QueryRow(ctx, `INSERT INTO plugin_exports (user_id, plugin, exporter, objects, recursive, options, lang)
			VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id, plugin, exporter, status, requested_at`,
			p.UserID, in.Plugin, in.Exporter, objects, in.Recursive, options, exportLang(in.Lang)).Scan(&e.ID, &e.Plugin, &e.Exporter, &e.Status, &e.RequestedAt)
	})
	if err != nil {
		return Export{}, err
	}
	a.Workers.Trigger("plugin.exports")
	return e, nil
}

// exportLang is the language of an export: a language tag, else English.
func exportLang(lang string) string {
	if langRe.MatchString(lang) {
		return lang
	}
	return "en"
}

// Exports lists the exports of the person uid that have not expired.
func (a *App) Exports(ctx context.Context, uid int64) ([]Export, error) {
	rows, err := a.DB.Query(ctx, `SELECT id, plugin, exporter, status, requested_at, finished_at, expires_at, name, size, error FROM plugin_exports
		WHERE user_id = $1 AND (expires_at IS NULL OR expires_at > now()) ORDER BY requested_at DESC, id DESC LIMIT 20`, uid)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Export, error) {
		var e Export
		err := r.Scan(&e.ID, &e.Plugin, &e.Exporter, &e.Status, &e.RequestedAt, &e.FinishedAt, &e.ExpiresAt, &e.Name, &e.Size, &e.Error)
		return e, err
	})
}

// ExportFileOf is a finished export as it is fetched.
type ExportFileOf struct {
	Hash, Name, ContentType string
}

// ExportFile returns the file of a finished export of the person uid that
// has not expired; NotFound for anything else (also for those of others).
func (a *App) ExportFile(ctx context.Context, uid, id int64) (*ExportFileOf, error) {
	var f ExportFileOf
	var hash *string
	err := a.DB.QueryRow(ctx, `SELECT file, name, content_type FROM plugin_exports WHERE id = $1 AND user_id = $2 AND status = 'done' AND expires_at > now()`,
		id, uid).Scan(&hash, &f.Name, &f.ContentType)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && hash == nil) {
		return nil, apperr.NotFound("export")
	}
	if err != nil {
		return nil, err
	}
	f.Hash = *hash
	return &f, nil
}

// RunExports is the job plugin.exports (the tests run it directly): it
// removes expired exports, tries again those a stopped node left, and
// builds the ones asked for, each claimed with SKIP LOCKED.
func (a *App) RunExports(ctx context.Context) error {
	if _, err := a.DB.Exec(ctx, `DELETE FROM plugin_exports WHERE expires_at <= now() OR (status = 'failed' AND requested_at < now() - interval '7 days')`); err != nil {
		return err
	}
	minutes := limits.Value(a.Config.Get(), limits.SDKExportMinutes)
	if _, err := a.DB.Exec(ctx, `UPDATE plugin_exports SET status = 'pending' WHERE status = 'running' AND started_at < now() - make_interval(mins => $1::int + 10)`, minutes); err != nil {
		return err
	}
	for range 10 {
		var id, uid int64
		err := a.DB.QueryRow(ctx, `UPDATE plugin_exports SET status = 'running', started_at = now() WHERE id = (
				SELECT id FROM plugin_exports WHERE status = 'pending' ORDER BY requested_at LIMIT 1 FOR UPDATE SKIP LOCKED)
			RETURNING id, user_id`).Scan(&id, &uid)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := a.buildExport(ctx, id, uid); err != nil {
			a.Log.Warn("SDK plugin: an export failed", "export", id, "err", err)
			msg := err.Error()
			if len(msg) > 2000 {
				msg = msg[:2000]
			}
			if _, err := a.DB.Exec(ctx, `UPDATE plugin_exports SET status = 'failed', finished_at = now(), error = $2 WHERE id = $1`, id, msg); err != nil {
				return err
			}
		}
	}
	return nil
}

// exportTypeRe is the shape of the content type of an export.
var exportTypeRe = regexp.MustCompile(`^[a-z]+/[a-z0-9.+-]{1,80}$`)

// exportNameRe keeps a file name of an export to plain characters.
var exportNameRe = regexp.MustCompile(`[^A-Za-z0-9._ -]+`)

// buildExport asks the plugin for the export with the rights of the person
// as they are now, stores the result within the limits and tells the
// person, the end recorded with the notification in one transaction.
func (a *App) buildExport(ctx context.Context, id, uid int64) error {
	var in ExportInput
	var objects, options []byte
	if err := a.DB.QueryRow(ctx, `SELECT plugin, exporter, objects, recursive, options, lang FROM plugin_exports WHERE id = $1`, id).
		Scan(&in.Plugin, &in.Exporter, &objects, &in.Recursive, &options, &in.Lang); err != nil {
		return err
	}
	if err := json.Unmarshal(objects, &in.Objects); err != nil {
		return err
	}
	p, err := a.Auth.LoadPrincipal(ctx, uid)
	if err != nil {
		return fmt.Errorf("the person: %w", err)
	}
	pctx := identity.With(ctx, p)
	cfg := a.Config.Get()
	tctx, cancel := context.WithTimeout(pctx, time.Duration(limits.Value(cfg, limits.SDKExportMinutes))*time.Minute)
	defer cancel()
	tmp, err := os.CreateTemp("", "ewiki-export-*")
	if err != nil {
		return err
	}
	defer func() { _ = tmp.Close(); _ = os.Remove(tmp.Name()) }()
	maxBytes := limits.Bytes(cfg, limits.SDKExportMB)
	var name, ctype string
	var size int64
	req := &pluginv1.ExportRequest{Format: in.Exporter, Recursive: in.Recursive, OptionsJson: string(options), Language: in.Lang}
	for _, o := range in.Objects {
		req.Objects = append(req.Objects, &pluginv1.ObjectRef{Kind: o.Kind, Id: fmt.Sprint(o.ID)})
	}
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: in.Lang, Identity: p}
	err = a.Instance.SDK.Export(tctx, in.Plugin, req, call, func(part *pluginv1.ExportPart) error {
		switch {
		case part.GetHead() != nil:
			if name != "" {
				return errors.New("the plugin named the file twice")
			}
			h := part.GetHead()
			if !exportTypeRe.MatchString(h.GetContentType()) {
				return fmt.Errorf("the plugin gave no valid content type: %q", h.GetContentType())
			}
			name = strings.TrimSpace(exportNameRe.ReplaceAllString(h.GetName(), "_"))
			if name == "" || len(name) > 120 {
				name = "export"
			}
			ctype = h.GetContentType()
		case part.GetChunk() != nil:
			if name == "" {
				return errors.New("data before the name of the file")
			}
			size += int64(len(part.GetChunk().GetData()))
			if size > maxBytes {
				return fmt.Errorf("the export is larger than %d MB (expert setting %s)", maxBytes>>20, limits.SDKExportMB)
			}
			_, err := tmp.Write(part.GetChunk().GetData())
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	if name == "" {
		return errors.New("the plugin sent no file")
	}
	if _, err := tmp.Seek(0, io.SeekStart); err != nil {
		return err
	}
	f, err := a.Files.PutLimited(ctx, tmp, name, maxBytes)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE plugin_exports SET status = 'done', finished_at = now(), expires_at = now() + make_interval(days => $5),
			file = $2, name = $3, content_type = $4, size = $6, error = '' WHERE id = $1`, id, f.Hash, name, ctype, ExportDays, size); err != nil {
			return err
		}
		_, err := a.Notify.SendQ(ctx, tx, []int64{uid}, notify.Message{Kind: exportKind, EntityType: "plugin_export", EntityID: id, Link: "/app/profile#ew-exports",
			Text: func(l string) (string, string) {
				p := map[string]string{"name": name, "days": fmt.Sprint(ExportDays)}
				return a.I18n.T(ctx, l, "export.ready_title", p), a.I18n.T(ctx, l, "export.ready_body", p)
			}})
		return err
	})
}
