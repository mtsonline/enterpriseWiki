// Package library lists the stored files of every source in one place, for
// the media library (decision of the project owner of 26.12.2026): files
// of the media library itself, attachments, pictures and files in the text
// of pages and their drafts, and files of places plugins announce (e.g.
// files sent with a form).
//
// The places outside the media library are recorded in the table
// file_refs (columns plugin and plugin_ref for the places of plugins).
// Triggers of the database keep it up to date in the transaction of every
// change: those of the core for versions and drafts of elements, those of
// a plugin in its migrations for its tables (e.g. content.forms for its
// submissions), so that no way of writing or deleting can miss a row.
//
// Rules:
//   - A file is listed once, with the places the caller may see; a file
//     without such a place is not listed at all.
//   - The rights are those of the place: a medium its own (media.Service),
//     an element the right to view it, a draft those of drafts
//     (content.Service.VisibleDrafts), a template the right to change it
//     (content.Service.ChangeableTemplates), a place of a plugin what the
//     plugin says (Source.Visible).
//   - Deleted elements and media (in the trash) are no places.
package library

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Kinds of places of the core; a plugin's places have its plugin id.
const (
	KindMedia      = "media"      // a file of the media library
	KindAttachment = "attachment" // an element of type core.attachment
	KindPage       = "page"       // any other element (picture or file in the text, preview picture)
	KindDraft      = "draft"      // a draft of an element
	KindTemplate   = "template"   // a template of pages or blocks
)

// Place is where a file is shown.
type Place struct {
	Kind       string `json:"kind"`
	ID         int64  `json:"id,omitempty"`  // medium, element or draft
	Ref        string `json:"ref,omitempty"` // the place of a plugin
	Title      string `json:"title"`
	CategoryID int64  `json:"category_id,omitempty"`
	// Type is the element type of an element or draft.
	Type string `json:"type,omitempty"`
	// URL is the address of the place in the interface.
	URL string `json:"url"`
	// File is the address to view or download the file at this place
	// (empty: only at the place itself).
	File string `json:"file,omitempty"`
	// ViewOnly: a medium the caller may view but not download.
	ViewOnly bool `json:"view_only,omitempty"`
	// Label: the key of the translation naming the kind of a plugin's place.
	Label string `json:"label,omitempty"`
	// LabelNames: the name of the kind of the place by language, for
	// plugins that bring their names along (SDK plugins) instead of Label.
	LabelNames map[string]string `json:"label_names,omitempty"`
}

// File is a stored file with the places the caller may see.
type File struct {
	Hash      string    `json:"hash"`
	Name      string    `json:"name"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"` // when the wiki first stored it
	UpdatedAt time.Time `json:"updated_at"` // the newest of its places (see ListInput.Sort)
	// Places: newest first (the last change of the place).
	Places []Place `json:"places"`
}

// Source is a kind of place of a plugin.
type Source struct {
	// ID is the plugin id; it is the kind of its places.
	ID string
	// Label is the key of the plugin's translations that names its kind of
	// place in the interface (e.g. "forms.media_source").
	Label string
	// Names name the kind by language where the plugin has no translations
	// in the interface (SDK plugins: the label of their manifest).
	Names map[string]string
	// Visible returns, for the places of files, those the caller (identity
	// in ctx) may see, each with title and addresses (Place.URL, File). It
	// is called once per page of the list with up to a few thousand refs
	// and must not query once per ref.
	Visible func(ctx context.Context, refs []Ref) (map[Ref]Place, error)
}

// Ref is the place Ref of a plugin showing the file Hash.
type Ref struct {
	Ref  string
	Hash string
}

// Media are the checks of the media library the list needs.
type Media interface {
	// VisibleMedia returns which of the media the caller may view; the
	// value tells whether the caller may only view it (no download).
	VisibleMedia(ctx context.Context, ids []int64) (map[int64]bool, error)
}

// Drafts are the checks of drafts and templates the list needs.
type Drafts interface {
	// VisibleDrafts returns which of the drafts the caller may see.
	VisibleDrafts(ctx context.Context, ids []int64) (map[int64]bool, error)
	// ChangeableTemplates returns which of the templates the caller may
	// change (only they see the files of a template).
	ChangeableTemplates(ctx context.Context, ids []int64) (map[int64]bool, error)
}

// Service lists the files.
type Service struct {
	pool   *pgxpool.Pool
	acl    *acl.Service
	media  Media
	drafts Drafts

	mu      sync.RWMutex
	sources map[string]Source
	// dynamic lists sources that come and go while the wiki runs (SDK
	// plugins that publish files)
	dynamic func() []Source
}

// New returns the service.
func New(pool *pgxpool.Pool, a *acl.Service, m Media, d Drafts) *Service {
	return &Service{pool: pool, acl: a, media: m, drafts: d, sources: map[string]Source{}}
}

// RegisterSource announces the places of a plugin.
func (s *Service) RegisterSource(src Source) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sources[src.ID] = src
}

// SetDynamicSources sets the lister of sources that come and go while the
// wiki runs (the SDK plugins that publish files); asked on every list.
func (s *Service) SetDynamicSources(f func() []Source) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dynamic = f
}

func (s *Service) source(id string) (Source, bool) {
	s.mu.RLock()
	src, ok := s.sources[id]
	dynamic := s.dynamic
	s.mu.RUnlock()
	if ok || dynamic == nil {
		return src, ok
	}
	for _, d := range dynamic() {
		if d.ID == id {
			return d, true
		}
	}
	return Source{}, false
}

// SourceInfo names a source of plugins for the filter of the list.
type SourceInfo struct {
	ID         string            `json:"id"`
	Label      string            `json:"label,omitempty"`
	LabelNames map[string]string `json:"label_names,omitempty"`
}

// Sources lists the sources of plugins (those registered and the dynamic
// ones), ordered by id.
func (s *Service) Sources() []SourceInfo {
	s.mu.RLock()
	all := make([]Source, 0, len(s.sources))
	for _, src := range s.sources {
		all = append(all, src)
	}
	dynamic := s.dynamic
	s.mu.RUnlock()
	if dynamic != nil {
		all = append(all, dynamic()...)
	}
	out := make([]SourceInfo, 0, len(all))
	seen := map[string]bool{}
	for _, src := range all {
		if seen[src.ID] {
			continue
		}
		seen[src.ID] = true
		out = append(out, SourceInfo{ID: src.ID, Label: src.Label, LabelNames: src.Names})
	}
	slices.SortFunc(out, func(a, b SourceInfo) int { return strings.Compare(a.ID, b.ID) })
	return out
}

// ListInput filters the list.
type ListInput struct {
	// Kinds: only places of these kinds (empty: all).
	Kinds []string
	// CategoryID: only places in this category (with Recursive also in
	// its subcategories); places of plugins have no category.
	CategoryID int64
	Recursive  bool
	Query      string // part of the name of the file or the title of a place
	Type       string // image, video, audio, pdf, document, other
	// Sort: "updated" (the newest place first: the last change of a
	// medium, page or draft, or when a plugin's place got the file;
	// default), "name", "size".
	Sort   string
	Limit  int
	Offset int
}

// Page is a page of the list. More tells whether more files follow.
type Page struct {
	Files []File `json:"files"`
	More  bool   `json:"more"`
}

// scanPage is how many files one query reads before the rights of places
// are checked; maxPages limits the reading for one page of the list (a
// caller who sees few of many files gets a shorter page with More).
const (
	scanPage = 200
	maxPages = 25
)

// List returns the files the caller may see, each with its visible places.
func (s *Service) List(ctx context.Context, in ListInput) (*Page, error) {
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 50
	}
	if in.Offset < 0 || in.Offset > 100000 {
		return nil, apperr.BadRequest("invalid offset")
	}
	p := identity.From(ctx)
	view, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	edit, err := s.acl.ElementFilter(ctx, p, acl.Edit)
	if err != nil {
		return nil, err
	}
	args := []any{}
	arg := func(v any) string {
		args = append(args, v)
		return "$" + strconv.Itoa(len(args))
	}
	uid := int64(0)
	if p != nil {
		uid = p.ID()
	}
	// Places of elements are filtered by the right to view in the query;
	// drafts by a wider condition (the right to edit the element or the
	// category, or the author), checked exactly below; media and places
	// of plugins below.
	places := `SELECT v.hash, '` + KindMedia + `' AS kind, m.id, NULL::text AS ref, m.category_id AS cat,
			CASE WHEN m.title <> '' THEN m.title ELSE m.name END AS title, '' AS etype, m.updated_at AS at
		FROM media m JOIN media_versions v ON v.media_id = m.id AND v.version = m.current WHERE m.deleted_at IS NULL
	UNION ALL
	-- acl: the right to view the element (ElementFilter) in the query
	SELECT r.hash, CASE WHEN e.type = 'core.attachment' THEN '` + KindAttachment + `' ELSE '` + KindPage + `' END, e.id, NULL, e.category_id,
			COALESCE(e.titles->>e.original_lang, ''), e.type, e.updated_at
		FROM file_refs r JOIN elements e ON e.id = r.element_id WHERE e.deleted_at IS NULL AND ` + view.SQLWith("e", arg) + `
	UNION ALL
	-- acl: a wider condition here (ElementFilter edit), canSeeDraft in visible
	SELECT r.hash, '` + KindDraft + `', d.id, NULL, d.category_id, d.title, d.type, d.updated_at
		FROM file_refs r JOIN element_drafts d ON d.id = r.draft_id LEFT JOIN elements e ON e.id = d.element_id
		WHERE ` + arg(uid) + `::bigint > 0 AND (d.via IS NOT NULL OR d.created_by = ` + arg(uid) + `::bigint
			OR (e.id IS NOT NULL AND ` + edit.SQLWith("e", arg) + `)
			OR (e.id IS NULL AND ` + acl.InList("d.category_id", arg(edit.Cats), "bigint") + `))
	UNION ALL
	SELECT r.hash, '` + KindTemplate + `', t.id, NULL, COALESCE(t.space_id, 0), t.name, t.type, t.updated_at
		FROM file_refs r JOIN element_templates t ON t.id = r.template_id WHERE ` + arg(uid) + `::bigint > 0
	UNION ALL
	SELECT r.hash, r.plugin, 0, r.plugin_ref, 0, '', '', r.created_at FROM file_refs r WHERE r.plugin IS NOT NULL`
	where := []string{"TRUE"}
	if len(in.Kinds) > 0 {
		for _, k := range in.Kinds {
			if k == "" || len(k) > 64 {
				return nil, apperr.BadRequest("invalid source")
			}
		}
		where = append(where, "p.kind = ANY("+arg(in.Kinds)+"::text[])")
	}
	if in.CategoryID > 0 {
		if in.Recursive {
			where = append(where, "p.cat IN (SELECT id FROM categories WHERE path <@ (SELECT path FROM categories WHERE id="+arg(in.CategoryID)+"))")
		} else {
			where = append(where, "p.cat = "+arg(in.CategoryID))
		}
	}
	if q := strings.TrimSpace(in.Query); q != "" {
		if len(q) > 200 {
			return nil, apperr.BadRequest("search text too long")
		}
		like := arg("%" + escapeLike(q) + "%")
		where = append(where, "(f.name ILIKE "+like+" OR p.title ILIKE "+like+")")
	}
	switch in.Type {
	case "":
	case "image", "video", "audio":
		where = append(where, "f.mime LIKE "+arg(in.Type+"/%"))
	case "pdf":
		where = append(where, "f.mime = 'application/pdf'")
	case "document":
		where = append(where, "(f.mime LIKE 'application/vnd.%' OR f.mime LIKE 'application/msword%' OR f.mime = 'application/rtf' OR f.mime LIKE 'text/%')")
	case "other":
		where = append(where, `NOT (f.mime LIKE 'image/%' OR f.mime LIKE 'video/%' OR f.mime LIKE 'audio/%' OR f.mime = 'application/pdf'
			OR f.mime LIKE 'application/vnd.%' OR f.mime LIKE 'application/msword%' OR f.mime = 'application/rtf' OR f.mime LIKE 'text/%')`)
	default:
		return nil, apperr.BadRequest("unknown type %q", in.Type)
	}
	order := "max(p.at) DESC, f.hash"
	switch in.Sort {
	case "", "updated":
	case "name":
		order = "lower(f.name), f.hash"
	case "size":
		order = "f.size DESC, f.hash"
	default:
		return nil, apperr.BadRequest("unknown order %q", in.Sort)
	}
	q := `SELECT f.hash, f.name, f.mime, f.size, f.created_at, max(p.at),
			json_agg(json_build_object('kind', p.kind, 'id', p.id, 'ref', p.ref, 'cat', p.cat, 'title', p.title, 'type', p.etype) ORDER BY p.at DESC, p.kind, p.id)
		FROM (` + places + `) p JOIN files f ON f.hash = p.hash
		WHERE ` + strings.Join(where, " AND ") + `
		GROUP BY f.hash ORDER BY ` + order
	out := &Page{Files: []File{}}
	skip := in.Offset
	for page := 0; page < maxPages; page++ {
		rows, err := s.pool.Query(ctx, q+fmt.Sprintf(" LIMIT %d OFFSET %d", scanPage+1, page*scanPage), acl.Planned(args)...)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, scanFile)
		if err != nil {
			return nil, err
		}
		more := len(list) > scanPage
		if more {
			list = list[:scanPage]
		}
		if err := s.visible(ctx, list); err != nil {
			return nil, err
		}
		for _, f := range list {
			if len(f.Places) == 0 {
				continue
			}
			if skip > 0 {
				skip--
				continue
			}
			if len(out.Files) == in.Limit {
				out.More = true
				return out, nil
			}
			out.Files = append(out.Files, f.File)
		}
		if !more {
			return out, nil
		}
	}
	out.More = true
	return out, nil
}

// row is a file as read, with all its places before the check.
type row struct {
	File
	all []rawPlace
}

type rawPlace struct {
	Kind  string  `json:"kind"`
	ID    int64   `json:"id"`
	Ref   *string `json:"ref"`
	Cat   int64   `json:"cat"`
	Title string  `json:"title"`
	Type  string  `json:"type"`
}

func scanFile(r pgx.CollectableRow) (row, error) {
	var f row
	var places []byte
	if err := r.Scan(&f.Hash, &f.Name, &f.Mime, &f.Size, &f.CreatedAt, &f.UpdatedAt, &places); err != nil {
		return f, err
	}
	if err := json.Unmarshal(places, &f.all); err != nil {
		return f, err
	}
	return f, nil
}

// visible keeps the places of the files the caller may see: the rights of
// media, drafts and places of plugins are checked here for the whole page
// at once (elements were filtered in the query).
func (s *Service) visible(ctx context.Context, list []row) error {
	var mediaIDs, draftIDs, templateIDs []int64
	refs := map[string][]Ref{}
	for _, f := range list {
		for _, p := range f.all {
			switch p.Kind {
			case KindMedia:
				mediaIDs = append(mediaIDs, p.ID)
			case KindDraft:
				draftIDs = append(draftIDs, p.ID)
			case KindTemplate:
				templateIDs = append(templateIDs, p.ID)
			case KindAttachment, KindPage:
			default:
				if p.Ref != nil {
					refs[p.Kind] = append(refs[p.Kind], Ref{*p.Ref, f.Hash})
				}
			}
		}
	}
	media, err := s.media.VisibleMedia(ctx, mediaIDs)
	if err != nil {
		return err
	}
	drafts, err := s.drafts.VisibleDrafts(ctx, draftIDs)
	if err != nil {
		return err
	}
	templates, err := s.drafts.ChangeableTemplates(ctx, templateIDs)
	if err != nil {
		return err
	}
	plugin := map[string]map[Ref]Place{}
	labels := map[string]Source{}
	for kind, rs := range refs {
		src, ok := s.source(kind)
		if !ok { // a plugin that is not running: its places are not shown
			continue
		}
		labels[kind] = src
		v, err := src.Visible(ctx, rs)
		if err != nil {
			return err
		}
		plugin[kind] = v
	}
	for i := range list {
		f := &list[i]
		f.Places = []Place{}
		for _, p := range f.all {
			pl := Place{Kind: p.Kind, ID: p.ID, Title: p.Title, CategoryID: p.Cat, Type: p.Type}
			switch p.Kind {
			case KindMedia:
				viewOnly, ok := media[p.ID]
				if !ok {
					continue
				}
				pl.ViewOnly = viewOnly
				pl.URL = fmt.Sprintf("/app/media?open=%d", p.ID)
				pl.File = fmt.Sprintf("/api/v1/media/%d/view", p.ID)
			case KindAttachment:
				pl.URL = fmt.Sprintf("/e/%d", p.ID)
				pl.File = fmt.Sprintf("/api/v1/x/core.attachment/elements/%d/file", p.ID)
			case KindPage:
				pl.URL = fmt.Sprintf("/e/%d", p.ID)
				pl.File = filePath(f.Hash, f.Mime)
			case KindDraft:
				if !drafts[p.ID] {
					continue
				}
				pl.URL = fmt.Sprintf("/app/d/%d/edit", p.ID)
				pl.File = filePath(f.Hash, f.Mime)
			case KindTemplate:
				// changed in the dialog of templates, which has no address
				if !templates[p.ID] {
					continue
				}
				pl.File = filePath(f.Hash, f.Mime)
			default:
				if p.Ref == nil {
					continue
				}
				v, ok := plugin[p.Kind][Ref{*p.Ref, f.Hash}]
				if !ok {
					continue
				}
				v.Kind, v.Ref, v.ID, v.Label, v.LabelNames = p.Kind, *p.Ref, 0, labels[p.Kind].Label, labels[p.Kind].Names
				pl = v
			}
			f.Places = append(f.Places, pl)
		}
	}
	return nil
}

// filePath is the address of a file shown in the text of a page or a
// draft: pictures are shown by /api/v1/files/{hash}, every file is
// downloaded by /api/v1/files/{hash}/download, both for whoever may see a
// place that shows it.
func filePath(hash, mime string) string {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif":
		return "/api/v1/files/" + hash
	}
	return "/api/v1/files/" + hash + "/download"
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}
