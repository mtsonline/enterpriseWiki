package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/png"
	"os"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/media"
	"github.com/mtsonline/enterprisewiki/internal/storage"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Preview pictures and search text of SDK plugins (manifest thumbnails with
// the provider grant files.inspect confirmed at the installation; see
// internal/sdkplugins/thumbnails.go and plan-sdk-vorschaubilder-technik.md).
//
//   - When a file is stored whose type a plugin names, a row in
//     file_previews is queued in the same transaction (queuePreview).
//   - The job files.previews streams the file to the plugin, at most
//     core.plugins.sdk_preview_seconds per file and only files up to
//     core.plugins.sdk_preview_mb; a failure is tried again later, at most
//     previewAttempts times.
//   - The answer is checked: the picture must be PNG or WebP, at most
//     maxPreviewBytes and within the pixel limit of the wiki; it is
//     decoded, scaled down and encoded anew as PNG, so nothing of the
//     plugin's bytes reaches a browser. The text is plain text, cut to the
//     limit of the search index.
//   - The text goes into the search index of the files that hold it
//     (content.AddFileText); only who may see a file finds it.
//   - The picture is shown only through GET /api/v1/files/{hash}/preview,
//     with the rights of the file and the watermark of confidential
//     content (internal/server/api_files.go), and only while the plugin
//     still makes previews of the type.

// Limits of an answer.
const (
	maxPreviewBytes  = 2 << 20 // the picture as the plugin sends it
	maxPreviewSide   = 1024    // the longest side of the stored picture
	previewAttempts  = 5
	previewBatch     = 10
	maxPreviewErrLen = 300
)

// queuePreview is the storage.StoredFunc of the site: a file whose type a
// usable plugin names gets a row to work off.
func (a *App) queuePreview(ctx context.Context, tx pgx.Tx, f *storage.File) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	t, ok := a.Instance.SDK.ThumbnailerFor(f.Mime)
	if !ok {
		return nil
	}
	_, err := tx.Exec(ctx, `INSERT INTO file_previews (hash, plugin_id, plugin_version) VALUES ($1, $2, $3)
		ON CONFLICT (hash, plugin_id) DO NOTHING`, f.Hash, t.Plugin, t.Version)
	return err
}

// previewRow is a queued preview.
type previewRow struct {
	Hash, Plugin string
	Attempts     int
}

// makePreviews is the job files.previews: it takes the due rows (others
// processes skip them while they are worked on) and asks the plugins.
func (a *App) makePreviews(ctx context.Context) error {
	if err := a.forgetRemovedPreviews(ctx); err != nil {
		return err
	}
	cfg := a.Config.Get()
	wait := time.Duration(limits.Value(cfg, limits.SDKPreviewSeconds))*time.Second + time.Minute
	// claimed: until the time limit is over another process leaves them
	rows, err := a.DB.Query(ctx, `UPDATE file_previews p SET attempts = p.attempts + 1, next_at = now() + $1::interval
		FROM (SELECT hash, plugin_id FROM file_previews WHERE status = 'pending' AND next_at <= now()
			ORDER BY next_at LIMIT $2 FOR UPDATE SKIP LOCKED) d
		WHERE p.hash = d.hash AND p.plugin_id = d.plugin_id
		RETURNING p.hash, p.plugin_id, p.attempts`, fmt.Sprintf("%d seconds", int(wait.Seconds())), previewBatch)
	if err != nil {
		return err
	}
	due, err := pgx.CollectRows(rows, pgx.RowToStructByPos[previewRow])
	if err != nil {
		return err
	}
	for _, r := range due {
		if err := a.makePreview(ctx, r); err != nil {
			return err
		}
	}
	return nil
}

// makePreview asks the plugin for the preview of one file and stores the
// answer, a later try, or the end with the reason. The returned error is
// one of the database only.
func (a *App) makePreview(ctx context.Context, r previewRow) error {
	f, err := a.Files.Get(ctx, r.Hash)
	if err != nil {
		return a.endPreview(ctx, r, "skipped", "the file is gone")
	}
	cfg := a.Config.Get()
	if f.Size > int64(limits.Value(cfg, limits.SDKPreviewMB))<<20 {
		return a.endPreview(ctx, r, "skipped", "the file is larger than core.plugins.sdk_preview_mb")
	}
	if t, ok := a.Instance.SDK.ThumbnailerFor(f.Mime); !ok || t.Plugin != r.Plugin {
		return a.endPreview(ctx, r, "skipped", "the plugin no longer makes previews of this type")
	}
	res, err := a.askPreview(ctx, cfg, r.Plugin, f)
	if err == nil {
		var p checkedPreview
		if p, err = checkPreview(res); err == nil {
			return a.storePreview(ctx, r, f, p)
		}
	}
	msg := cut(err.Error(), maxPreviewErrLen)
	if r.Attempts >= previewAttempts {
		return a.endPreview(ctx, r, "failed", msg)
	}
	// 2, 4, 8, 16 minutes
	_, err = a.DB.Exec(ctx, `UPDATE file_previews SET error = $3, next_at = now() + make_interval(mins => $4)
		WHERE hash = $1 AND plugin_id = $2 AND status = 'pending'`, r.Hash, r.Plugin, msg, 1<<r.Attempts)
	return err
}

// askPreview streams the file to the plugin within the time limit.
func (a *App) askPreview(ctx context.Context, cfg *config.Config, plugin string, f *storage.File) (*pluginv1.ThumbnailResponse, error) {
	file, err := os.Open(a.Files.Path(f.Hash)) // #nosec G304 -- path of a stored file, from its checked hash
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	tctx, cancel := context.WithTimeout(ctx, time.Duration(limits.Value(cfg, limits.SDKPreviewSeconds))*time.Second)
	defer cancel()
	head := &pluginv1.FileHead{Ref: &pluginv1.ObjectRef{Kind: "file", Id: f.Hash}, Name: f.Name, ContentType: f.Mime, Size: f.Size}
	res, err := a.Instance.SDK.Thumbnail(tctx, plugin, head, file)
	if err != nil && tctx.Err() != nil {
		return nil, errors.New("the plugin did not answer in time")
	}
	return res, err
}

// checkedPreview is an answer that passed checkPreview.
type checkedPreview struct {
	picture       []byte // PNG made by the wiki, nil without a picture
	width, height int
	text          string
	pages         int
}

// checkPreview checks the answer of a plugin and makes the picture anew.
func checkPreview(res *pluginv1.ThumbnailResponse) (checkedPreview, error) {
	var p checkedPreview
	if pic := res.GetPicture(); len(pic.GetData()) > 0 {
		ct, _, _ := strings.Cut(strings.ToLower(pic.GetContentType()), ";")
		if ct = strings.TrimSpace(ct); ct != "image/png" && ct != "image/webp" {
			return p, fmt.Errorf("the picture must be PNG or WebP, not %q", ct)
		}
		if len(pic.GetData()) > maxPreviewBytes {
			return p, fmt.Errorf("the picture is larger than %d MB", maxPreviewBytes>>20)
		}
		img, format, err := media.Decode(pic.GetData())
		if err != nil {
			return p, fmt.Errorf("the picture cannot be read: %w", err)
		}
		if "image/"+format != ct {
			return p, fmt.Errorf("the picture is %s, not %s as stated", format, ct)
		}
		img = media.Thumbnail(img, maxPreviewSide)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			return p, err
		}
		p.picture, p.width, p.height = buf.Bytes(), img.Bounds().Dx(), img.Bounds().Dy()
	}
	p.text = plainText(res.GetText())
	if n := res.GetPages(); n > 0 && n <= 100000 {
		p.pages = int(n)
	}
	if p.picture == nil && p.text == "" {
		return p, errors.New("the answer has neither a picture nor text")
	}
	return p, nil
}

// plainText keeps letters, digits, punctuation and spaces of s (no
// control characters), with single spaces, cut to the limit of the
// search index.
func plainText(s string) string {
	s = strings.ToValidUTF8(s, " ")
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == utf8.RuneError {
			return ' '
		}
		return r
	}, s)
	return cut(strings.Join(strings.Fields(s), " "), storage.MaxText)
}

// cut shortens s to at most n bytes without splitting a character.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	s = s[:n]
	for !utf8.ValidString(s) {
		s = s[:len(s)-1]
	}
	return s
}

// storePreview keeps the checked answer and adds its text to the search
// index of the files that hold it, in one transaction.
func (a *App) storePreview(ctx context.Context, r previewRow, f *storage.File, p checkedPreview) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE file_previews SET status = 'done', error = '', picture = $3, width = $4, height = $5,
				text = $6, pages = $7, made_at = now()
			WHERE hash = $1 AND plugin_id = $2 AND status = 'pending'`, r.Hash, r.Plugin, p.picture, p.width, p.height, p.text, p.pages)
		if err != nil || tag.RowsAffected() == 0 {
			return err
		}
		_, err = a.Content.AddFileText(ctx, tx, f.Hash, p.text)
		return err
	})
}

// endPreview ends a row without a preview (skipped or failed), with the
// reason for the administration.
func (a *App) endPreview(ctx context.Context, r previewRow, status, reason string) error {
	_, err := a.DB.Exec(ctx, `UPDATE file_previews SET status = $3, error = $4 WHERE hash = $1 AND plugin_id = $2 AND status = 'pending'`,
		r.Hash, r.Plugin, status, reason)
	return err
}

// forgetRemovedPreviews deletes the previews of plugins that were removed
// (on the main site the removal deletes them at once, sdkremove.go).
func (a *App) forgetRemovedPreviews(ctx context.Context) error {
	rows, err := a.Instance.Shared.Query(ctx, `SELECT DISTINCT plugin_id FROM sdk_packages p WHERE state = 'removed'
		AND NOT EXISTS (SELECT 1 FROM sdk_packages q WHERE q.plugin_id = p.plugin_id AND q.state NOT IN ('removed', 'retired', 'refused', 'failed'))`)
	if err != nil {
		return err
	}
	removed, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(removed) == 0 {
		return err
	}
	_, err = a.DB.Exec(ctx, `DELETE FROM file_previews WHERE plugin_id = ANY($1)`, removed)
	return err
}

// FilePreview is a preview picture of a file, ready to show.
type FilePreview struct {
	Plugin  string            `json:"plugin"`
	Name    map[string]string `json:"plugin_name"`
	Width   int               `json:"width"`
	Height  int               `json:"height"`
	Pages   int               `json:"pages"`
	Picture []byte            `json:"-"`
}

// FilePreviewOf returns the preview picture of the file with hash, made by
// the plugin that makes previews of its type now (none while the plugin is
// off or its grant was taken back). Rights are the caller's business.
func (a *App) FilePreviewOf(ctx context.Context, hash string, withPicture bool) (*FilePreview, bool) {
	if a.Instance == nil || a.Instance.SDK == nil || !storage.ValidHash(hash) {
		return nil, false
	}
	f, err := a.Files.Get(ctx, hash)
	if err != nil {
		return nil, false
	}
	t, ok := a.Instance.SDK.ThumbnailerFor(f.Mime)
	if !ok {
		return nil, false
	}
	p := FilePreview{Plugin: t.Plugin, Name: t.Name}
	pic := "NULL::bytea"
	if withPicture {
		pic = "picture"
	}
	// acl: internal – the caller checked that the file may be seen
	err = a.DB.QueryRow(ctx, `SELECT width, height, pages, `+pic+` FROM file_previews
		WHERE hash = $1 AND plugin_id = $2 AND status = 'done' AND picture IS NOT NULL`, hash, t.Plugin).Scan(&p.Width, &p.Height, &p.Pages, &p.Picture)
	if err != nil {
		return nil, false
	}
	return &p, true
}

// previewText is the storage.TextOfFunc of the site: the text a plugin
// made of the file.
func (a *App) previewText(ctx context.Context, f *storage.File) string {
	if a.Instance == nil || a.Instance.SDK == nil {
		return ""
	}
	t, ok := a.Instance.SDK.ThumbnailerFor(f.Mime)
	if !ok {
		return ""
	}
	var text string
	if a.DB.QueryRow(ctx, `SELECT text FROM file_previews WHERE hash = $1 AND plugin_id = $2 AND status = 'done'`, f.Hash, t.Plugin).Scan(&text) != nil {
		return ""
	}
	return text
}

// PreviewCounts are the previews of one plugin on the site, by state.
type PreviewCounts struct {
	// Types are the file types the plugin makes previews of.
	Types     []string `json:"types"`
	Pending   int      `json:"pending"`
	Done      int      `json:"done"`
	Failed    int      `json:"failed"`
	Skipped   int      `json:"skipped"`
	LastError string   `json:"last_error"`
}

// PreviewCountsOf counts the previews of the plugin on the site, for the
// administration; only for a plugin that makes previews (with the grant).
func (a *App) PreviewCountsOf(ctx context.Context, pluginID string) (*PreviewCounts, error) {
	c := PreviewCounts{Types: []string{}}
	for _, p := range a.Instance.SDK.List() {
		if p.ID == pluginID {
			c.Types = p.Thumbnails
		}
	}
	if len(c.Types) == 0 {
		return nil, apperr.NotFound("previews of the plugin")
	}
	err := a.DB.QueryRow(ctx, `SELECT count(*) FILTER (WHERE status = 'pending'), count(*) FILTER (WHERE status = 'done'),
			count(*) FILTER (WHERE status = 'failed'), count(*) FILTER (WHERE status = 'skipped'),
			coalesce((SELECT error FROM file_previews WHERE plugin_id = $1 AND error <> '' ORDER BY next_at DESC LIMIT 1), '')
		FROM file_previews WHERE plugin_id = $1`, pluginID).Scan(&c.Pending, &c.Done, &c.Failed, &c.Skipped, &c.LastError)
	if err != nil {
		return nil, err
	}
	return &c, nil
}
