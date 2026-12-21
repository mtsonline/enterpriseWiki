package content

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
)

// Link previews (plan-sdk-linkvorschau-technik.md): the block
// "link-preview" shows what is behind an address that a plugin knows, in
// one of two ways the author chooses:
//
//   - "viewer" (only for those allowed): the page keeps only the address;
//     each reader's browser asks the wiki, which asks the plugin with the
//     reader's own connection (internal/app/linkpreviews.go);
//   - "stored" (stored for all): the wiki asks the plugin with the
//     connection of the person who saves, before the transaction of the
//     version, and keeps the answer in element_link_previews with the
//     version's language, in the same transaction; readers see it without
//     the plugin, guests only if the author allowed it. A fetch that fails
//     (no connection, plugin away) keeps what was stored for the address.
//
// The audit log names every publication (link_preview.publish).

// LinkPreviewMacro is the name of the block.
const LinkPreviewMacro = "link-preview"

// Link preview modes.
const (
	LinkPreviewViewer = "viewer"
	LinkPreviewStored = "stored"
)

// linkPreviewsMax is the most stored link previews of one version.
const linkPreviewsMax = 20

// StoredLinkPreview is a link preview kept with a page.
type StoredLinkPreview struct {
	URL         string    `json:"url"`
	Plugin      string    `json:"plugin"`
	Title       string    `json:"title"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	FetchedAt   time.Time `json:"fetched_at"`
	Guests      bool      `json:"guests"`
}

// LinkPreviewer fetches the preview of an address with the connection of
// the person of ctx (who saves); nil and an error when it cannot.
type LinkPreviewer func(ctx context.Context, url string) (*StoredLinkPreview, error)

// SetLinkPreviewer sets how stored link previews are fetched (the SDK
// plugins, internal/app/linkpreviews.go); nil: none are fetched.
func (s *Service) SetLinkPreviewer(f LinkPreviewer) {
	s.data.mu.Lock()
	defer s.data.mu.Unlock()
	s.data.previewer = f
}

// linkPreviewUse is a stored link preview of a version: the address,
// whether guests may see it, and what was fetched now (nil: nothing).
type linkPreviewUse struct {
	url     string
	guests  bool
	fetched *StoredLinkPreview
}

// prepareLinkPreviews fetches the stored link previews of a body before
// the transaction (a plugin may take seconds; no transaction waits for
// it). nil: the type has no blocks, so nothing changes.
func (s *Service) prepareLinkPreviews(ctx context.Context, typ string, body []byte) []linkPreviewUse {
	if importRun(ctx) != 0 {
		return nil // the full import asks no plugin about addresses outside
	}
	mh, ok := s.Type(typ).(MacroHTMLer)
	if !ok {
		return nil
	}
	src, ok := mh.MacroHTML(body)
	if !ok {
		return nil
	}
	s.data.mu.RLock()
	fetch := s.data.previewer
	s.data.mu.RUnlock()
	out := []linkPreviewUse{}
	seen := map[string]bool{}
	// also inside blocks shown only to some readers: the preview is shown
	// there as well, to those readers only
	for _, u := range macroUses(src, func(string) bool { return false }) {
		if u.Name != LinkPreviewMacro || u.Params["mode"] != LinkPreviewStored || len(out) >= linkPreviewsMax {
			continue
		}
		url := strings.TrimSpace(u.Params["href"])
		if url == "" || seen[url] {
			continue
		}
		seen[url] = true
		use := linkPreviewUse{url: url, guests: u.Params["guests"] == "true"}
		if fetch != nil {
			if p, err := fetch(ctx, url); err == nil && p != nil {
				p.URL, p.Guests = url, use.guests
				use.fetched = p
			}
		}
		out = append(out, use)
	}
	return out
}

// writeLinkPreviews keeps the stored link previews of a version in lang
// (in tx): addresses no longer on the page go, fetched ones are replaced,
// the others keep what was stored (with the choice of guests of now).
func (s *Service) writeLinkPreviews(ctx context.Context, tx pgx.Tx, id int64, lang string, uses []linkPreviewUse) error {
	if uses == nil {
		return nil
	}
	urls := make([]string, len(uses))
	for i, u := range uses {
		urls[i] = u.url
	}
	if _, err := tx.Exec(ctx, `DELETE FROM element_link_previews WHERE element_id = $1 AND lang = $2 AND NOT (url = ANY($3))`, id, lang, urls); err != nil {
		return err
	}
	uid := nullID(ctx)
	batch := &pgx.Batch{}
	for _, u := range uses {
		if p := u.fetched; p != nil {
			batch.Queue(`INSERT INTO element_link_previews (element_id, lang, url, plugin_id, title, description, status, fetched_at, fetched_by, guests)
				VALUES ($1, $2, $3, $4, $5, $6, $7, now(), $8, $9)
				ON CONFLICT (element_id, lang, url) DO UPDATE SET plugin_id = EXCLUDED.plugin_id, title = EXCLUDED.title, description = EXCLUDED.description,
					status = EXCLUDED.status, fetched_at = EXCLUDED.fetched_at, fetched_by = EXCLUDED.fetched_by, guests = EXCLUDED.guests`,
				id, lang, u.url, p.Plugin, p.Title, p.Description, p.Status, uid, u.guests)
			continue
		}
		batch.Queue(`UPDATE element_link_previews SET guests = $4 WHERE element_id = $1 AND lang = $2 AND url = $3`, id, lang, u.url, u.guests)
	}
	if batch.Len() > 0 {
		if err := tx.SendBatch(ctx, batch).Close(); err != nil {
			return err
		}
	}
	// a publication: who made what of another system visible, to whom
	for _, u := range uses {
		if u.fetched == nil {
			continue
		}
		if err := audit.Log(ctx, tx, "link_preview.publish", "element", id, nil,
			map[string]any{"url": u.url, "plugin": u.fetched.Plugin, "lang": lang, "guests": u.guests}); err != nil {
			return err
		}
	}
	return nil
}

// LinkPreviewOf returns the stored link preview of an address on an
// element in lang for its block (the page is shown, so the reader may see
// it); nil when none is stored or the reader is a guest and guests may not
// see it.
func (s *Service) LinkPreviewOf(ctx context.Context, rc RenderContext, url string) (*StoredLinkPreview, error) {
	var p StoredLinkPreview
	// acl: internal – the block of a page the reader is shown
	err := s.pool.QueryRow(ctx, `SELECT url, plugin_id, title, description, status, fetched_at, guests FROM element_link_previews
		WHERE element_id = $1 AND lang = $2 AND url = $3`, rc.ElementID, rc.Lang, url).Scan(&p.URL, &p.Plugin, &p.Title, &p.Description, &p.Status, &p.FetchedAt, &p.Guests)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !p.Guests && (rc.Principal == nil || rc.Principal.UserID <= 0) {
		return nil, nil
	}
	return &p, nil
}

// copyLinkPreviews copies the stored link previews of an element to its
// copy (in tx).
func copyLinkPreviews(ctx context.Context, tx pgx.Tx, from, to int64) error {
	// acl: internal – copy; callers check the element
	_, err := tx.Exec(ctx, `INSERT INTO element_link_previews (element_id, lang, url, plugin_id, title, description, status, fetched_at, fetched_by, guests)
		SELECT $2, lang, url, plugin_id, title, description, status, fetched_at, fetched_by, guests FROM element_link_previews WHERE element_id = $1`, from, to)
	return err
}

// linkPreviewModes are the modes of the block.
var linkPreviewModes = []string{LinkPreviewViewer, LinkPreviewStored}

// ValidLinkPreviewMode reports whether m is a mode of the block ("" is
// the default, viewer).
func ValidLinkPreviewMode(m string) bool { return m == "" || slices.Contains(linkPreviewModes, m) }
