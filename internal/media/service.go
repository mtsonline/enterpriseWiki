package media

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/storage"
)

// Perm are the rights on a medium.
type Perm int

// Rights on a medium.
const (
	View     Perm = 1 << iota // see / display it
	Download                  // download the file
	Edit                      // metadata, new versions, image editor
	Manage                    // rights, download switch, watermark; includes Delete
	Delete                    // delete it (core.files.delete; included in Manage)
	All      = View | Download | Edit | Manage | Delete
)

// Strings returns the names of the set bits.
func (p Perm) Strings() []string {
	out := []string{}
	for _, x := range []struct {
		b Perm
		n string
	}{{View, "view"}, {Download, "download"}, {Edit, "edit"}, {Delete, "delete"}, {Manage, "manage"}} {
		if p&x.b != 0 {
			out = append(out, x.n)
		}
	}
	return out
}

// Watermark modes (see docs/en/developer/media.md).
const (
	WMNone         = "none"
	WMUploaderOnly = "uploader_only" // the original is not stored
	WMUploaderView = "uploader_view" // shown with the uploader's mark, original for downloads
	WMViewerView   = "viewer_view"   // the viewer's name is burnt in when shown
	WMViewerAll    = "viewer_all"    // ... when shown and downloaded
)

// WatermarkSpec configures the watermark of a medium.
type WatermarkSpec struct {
	Mode    string `json:"mode"`
	User    bool   `json:"user"`    // name of the uploader / viewer
	Date    bool   `json:"date"`    // date (and time)
	Comment string `json:"comment"` // optional text
}

func (w *WatermarkSpec) normalize() error {
	switch w.Mode {
	case "":
		w.Mode = WMNone
	case WMNone, WMUploaderOnly, WMUploaderView, WMViewerView, WMViewerAll:
	default:
		return apperr.BadRequest("unknown watermark mode %q", w.Mode)
	}
	w.Comment = strings.TrimSpace(w.Comment)
	if len([]rune(w.Comment)) > 120 {
		return apperr.BadRequest("watermark comment: at most 120 characters")
	}
	if w.Mode != WMNone && !w.User && !w.Date && w.Comment == "" {
		return apperr.BadRequest("a watermark needs the name, the date or a comment")
	}
	return nil
}

// Rule is an entry of the own rights of a medium.
type Rule struct {
	SubjectType string   `json:"subject_type"`
	SubjectID   *int64   `json:"subject_id,omitempty"`
	Perms       []string `json:"perms"`
}

// Medium is a file of the media library.
type Medium struct {
	ID          int64         `json:"id"`
	CategoryID  int64         `json:"category_id"`
	Name        string        `json:"name"`
	Title       string        `json:"title"`
	Alt         string        `json:"alt"`
	Description string        `json:"description"`
	Version     int           `json:"version"`
	Mime        string        `json:"mime"`
	Size        int64         `json:"size"`
	Width       int           `json:"width"`
	Height      int           `json:"height"`
	Download    bool          `json:"download"`
	OwnACL      bool          `json:"own_acl"`
	Watermark   WatermarkSpec `json:"watermark"`
	CreatedBy   *int64        `json:"created_by,omitempty"`
	CreatedAt   time.Time     `json:"created_at"`
	UpdatedAt   time.Time     `json:"updated_at"`
	// ElementID is the page the file is attached to (nil: none).
	ElementID *int64 `json:"element_id,omitempty"`
	// Permissions of the caller; ViewOnly: the file cannot be downloaded.
	Permissions []string `json:"permissions"`
	ViewOnly    bool     `json:"view_only"`
	URL         string   `json:"url"`
	hash        string
}

// Version is one version of a medium.
type Version struct {
	Version   int       `json:"version"`
	Hash      string    `json:"-"`
	Mime      string    `json:"mime"`
	Size      int64     `json:"size"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Ops       []Op      `json:"ops"`
	Note      string    `json:"note"`
	CreatedBy *int64    `json:"created_by,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// Service manages the media library of a site.
type Service struct {
	pool  *pgxpool.Pool
	acl   *acl.Service
	files *storage.Store
	log   *slog.Logger
	// UserName returns the display name of a user (watermarks).
	UserName func(ctx context.Context, id int64) string
	// LoadPrincipal loads a user with groups and roles (access tokens).
	LoadPrincipal func(ctx context.Context, id int64) (*identity.Principal, error)
	// Enabled reports whether a plugin is active on this site (openers).
	Enabled func(pluginID string) bool
	op      openers
}

// New creates the media service.
func New(pool *pgxpool.Pool, a *acl.Service, files *storage.Store, log *slog.Logger) *Service {
	files.AddReference("media_versions", "hash")
	return &Service{pool: pool, acl: a, files: files, log: log}
}

const cols = `m.id, m.category_id, m.name, m.title, m.alt, m.description, m.current, v.mime, v.size, v.width, v.height,
	m.download, m.own_acl, m.watermark, m.created_by, m.created_at, m.updated_at, m.element_id, v.hash`

const from = ` FROM media m JOIN media_versions v ON v.media_id = m.id AND v.version = m.current`

// mediaUses are the pages that use a medium: those that embed it
// (media_usage) and the one it is attached to (media.element_id). Both give
// the readers of the page the right to see it and list it among the files
// of the page.
const mediaUses = `(SELECT media_id, element_id FROM media_usage UNION SELECT id, element_id FROM media WHERE element_id IS NOT NULL AND deleted_at IS NULL)`

func scan(row pgx.Row) (*Medium, error) {
	m := &Medium{}
	var wm []byte
	err := row.Scan(&m.ID, &m.CategoryID, &m.Name, &m.Title, &m.Alt, &m.Description, &m.Version, &m.Mime, &m.Size, &m.Width, &m.Height,
		&m.Download, &m.OwnACL, &wm, &m.CreatedBy, &m.CreatedAt, &m.UpdatedAt, &m.ElementID, &m.hash)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal(wm, &m.Watermark)
	m.URL = fmt.Sprintf("/api/v1/media/%d/view", m.ID)
	return m, nil
}

func (s *Service) load(ctx context.Context, id int64) (*Medium, error) {
	m, err := scan(s.pool.QueryRow(ctx, `SELECT `+cols+from+` WHERE m.id=$1 AND m.deleted_at IS NULL`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("medium")
	}
	return m, err
}

// catPerms maps the rights in a category to media rights: viewing the
// category shows its files; changing and deleting them are the single
// permissions core.files.edit and core.files.delete (not editing pages,
// decision of the project owner, 04.12.2026); Manage includes everything.
func catPerms(p acl.Perm, actions []string) Perm {
	var out Perm
	if p&acl.View != 0 {
		out |= View | Download
	}
	if slices.Contains(actions, perm.FilesEdit) {
		out |= Edit
	}
	if slices.Contains(actions, perm.FilesDelete) {
		out |= Delete
	}
	if p&acl.Manage != 0 {
		out |= Edit | Delete | Manage
	}
	return out
}

// inCategory returns the media rights the caller has from a category.
func (s *Service) inCategory(ctx context.Context, p *identity.Principal, categoryID int64) (Perm, acl.Perm, error) {
	cat, err := s.acl.Perms(ctx, p, categoryID)
	if err != nil {
		return 0, 0, err
	}
	var acts []string
	if cat&acl.View != 0 {
		if acts, err = s.acl.Actions(ctx, p, categoryID); err != nil {
			return 0, 0, err
		}
	}
	return catPerms(cat, acts), cat, nil
}

// mayAdd reports whether the caller may add files to a category:
// core.files.add or Manage there (administrators always).
func (s *Service) mayAdd(ctx context.Context, p *identity.Principal, categoryID int64) bool {
	if p != nil && (p.IsAdmin || p.InstanceAdmin) && p.Via != "apikey" {
		return true
	}
	return s.acl.Can(ctx, p, categoryID, acl.Manage) || s.acl.CanAction(ctx, p, categoryID, perm.FilesAdd)
}

func (s *Service) ownPerms(ctx context.Context, p *identity.Principal, id int64) (Perm, error) {
	rows, err := s.pool.Query(ctx, `SELECT media_id, subject_type, subject_id, perms FROM media_acl WHERE media_id=$1`, id)
	if err != nil {
		return 0, err
	}
	rules, err := collectRules(rows)
	if err != nil {
		return 0, err
	}
	return rulesFor(rules, p), nil
}

// mediumRule is one own rule of a medium.
type mediumRule struct {
	media   int64
	subject string
	id      *int64
	perms   Perm
}

func collectRules(rows pgx.Rows) ([]mediumRule, error) {
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (mediumRule, error) {
		var x mediumRule
		var bits int
		err := r.Scan(&x.media, &x.subject, &x.id, &bits)
		x.perms = Perm(bits)
		return x, err
	})
}

// rulesFor is what the rules give p.
func rulesFor(rules []mediumRule, p *identity.Principal) Perm {
	var out Perm
	for _, r := range rules {
		if matches(p, r.subject, r.id) {
			out |= r.perms
		}
	}
	return out
}

// loadedRules are the own rules and uses of many media, read at once.
type loadedRules struct {
	rules map[int64][]mediumRule
	used  map[int64][]mediumUse
}

func (l loadedRules) own(_ context.Context, p *identity.Principal, id int64) (Perm, error) {
	return rulesFor(l.rules[id], p), nil
}

func (l loadedRules) uses(_ context.Context, id int64) ([]mediumUse, error) {
	return l.used[id], nil
}

// VisibleNames returns the title (else the name) of each of the media ids
// the caller may see, by the same rules as Get, with a fixed number of
// queries however many ids there are (lists such as statistics).
func (s *Service) VisibleNames(ctx context.Context, ids []int64) (map[int64]string, error) {
	out := map[int64]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+cols+from+` WHERE m.id = ANY($1) AND m.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Medium, error) { return scan(r) })
	if err != nil {
		return nil, err
	}
	src := loadedRules{rules: map[int64][]mediumRule{}, used: map[int64][]mediumUse{}}
	var own, other []int64
	for _, m := range list {
		if m.OwnACL {
			own = append(own, m.ID)
		} else {
			other = append(other, m.ID)
		}
	}
	if len(own) > 0 {
		rows, err := s.pool.Query(ctx, `SELECT media_id, subject_type, subject_id, perms FROM media_acl WHERE media_id = ANY($1)`, own)
		if err != nil {
			return nil, err
		}
		rules, err := collectRules(rows)
		if err != nil {
			return nil, err
		}
		for _, r := range rules {
			src.rules[r.media] = append(src.rules[r.media], r)
		}
	}
	if len(other) > 0 {
		// acl: checked per element in permsFrom (CanElement)
		rows, err := s.pool.Query(ctx, `SELECT u.media_id, e.id, e.category_id FROM `+mediaUses+` u JOIN elements e ON e.id = u.element_id
			WHERE u.media_id = ANY($1) AND e.deleted_at IS NULL`, other)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var mid int64
			var x mediumUse
			if err := rows.Scan(&mid, &x.el, &x.cat); err != nil {
				rows.Close()
				return nil, err
			}
			src.used[mid] = append(src.used[mid], x)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	for _, m := range list {
		perms, err := s.permsFrom(ctx, m, src)
		if err != nil {
			return nil, err
		}
		if perms&View != 0 {
			out[m.ID] = cmp.Or(m.Title, m.Name)
		}
	}
	return out, nil
}

func matches(p *identity.Principal, st string, sid *int64) bool {
	signedIn := p != nil && p.UserID > 0
	switch st {
	case "guest":
		return true
	case "authenticated":
		return signedIn
	}
	if !signedIn || sid == nil {
		return false
	}
	switch st {
	case "user":
		return p.UserID == *sid
	case "group":
		return contains(p.Groups, *sid)
	case "role":
		return contains(p.Roles, *sid)
	}
	return false
}

func contains(l []int64, v int64) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

// Perms returns the rights of the caller on m (see docs/en/developer/media.md).
func (s *Service) Perms(ctx context.Context, m *Medium) (Perm, error) {
	return s.permsFrom(ctx, m, liveRules{s})
}

// ruleSource gives the rules a medium's permissions depend on beyond its
// category: its own rules and the elements that embed it. liveRules reads
// them for one medium; loadedRules holds them for many, read at once
// (VisibleNames).
type ruleSource interface {
	own(ctx context.Context, p *identity.Principal, id int64) (Perm, error)
	uses(ctx context.Context, id int64) ([]mediumUse, error)
}

// mediumUse is an element that embeds a medium, with its category.
type mediumUse struct{ el, cat int64 }

type liveRules struct{ s *Service }

func (l liveRules) own(ctx context.Context, p *identity.Principal, id int64) (Perm, error) {
	return l.s.ownPerms(ctx, p, id)
}

func (l liveRules) uses(ctx context.Context, id int64) ([]mediumUse, error) {
	// acl: checked per element by the caller (CanElement)
	rows, err := l.s.pool.Query(ctx, `SELECT e.id, e.category_id FROM `+mediaUses+` u JOIN elements e ON e.id = u.element_id
		WHERE u.media_id=$1 AND e.deleted_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (mediumUse, error) {
		var x mediumUse
		return x, r.Scan(&x.el, &x.cat)
	})
}

// permsFrom is Perms with the rules from src.
func (s *Service) permsFrom(ctx context.Context, m *Medium, src ruleSource) (Perm, error) {
	p := identity.From(ctx)
	if p != nil && p.Ceiling != nil {
		// only what the ceiling may as well (identity.Capped)
		own := *p
		own.Ceiling = nil
		a, err := s.permsFrom(identity.With(ctx, &own), m, src)
		if err != nil {
			return 0, err
		}
		b, err := s.permsFrom(identity.With(ctx, p.Ceiling), m, src)
		return a & b, err
	}
	fromCat, _, err := s.inCategory(ctx, p, m.CategoryID)
	if err != nil {
		return 0, err
	}
	admin := p != nil && (p.IsAdmin || p.InstanceAdmin) && p.Via != "apikey"
	var out Perm
	switch {
	case admin:
		out = All
	case m.OwnACL:
		if out, err = src.own(ctx, p, m.ID); err != nil {
			return 0, err
		}
		if out&Manage != 0 {
			out |= Delete // own rules from before the single right: manage deletes
		}
		if p != nil && p.Via == "apikey" { // keys never exceed their category limits
			out &= fromCat
		}
	default:
		out = fromCat
		if out&View == 0 {
			// embedded in an element the caller may see
			uses, err := src.uses(ctx, m.ID)
			if err != nil {
				return 0, err
			}
			for _, x := range uses {
				if s.acl.CanElement(ctx, p, x.el, x.cat, acl.View) {
					out |= View | Download
					break
				}
			}
		}
	}
	if out&View == 0 {
		out = 0 // nothing without seeing it
	}
	if !m.Download && out&Manage == 0 {
		out &^= Download
	}
	// strictly confidential: shown only (with the viewer's name), no downloads
	if _, noDL := s.acl.FileProtection(ctx, m.CategoryID); out&Manage == 0 && noDL {
		out &^= Download
	}
	return out, nil
}

// Get returns a medium the caller may see (404 otherwise).
func (s *Service) Get(ctx context.Context, id int64) (*Medium, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	return s.withPerms(ctx, m)
}

func (s *Service) withPerms(ctx context.Context, m *Medium) (*Medium, error) {
	perms, err := s.Perms(ctx, m)
	if err != nil {
		return nil, err
	}
	if perms&View == 0 {
		return nil, apperr.NotFound("medium")
	}
	m.Permissions = perms.Strings()
	m.ViewOnly = perms&Download == 0
	return m, nil
}

func (s *Service) require(ctx context.Context, id int64, want Perm) (*Medium, Perm, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, 0, err
	}
	perms, err := s.Perms(ctx, m)
	if err != nil {
		return nil, 0, err
	}
	if perms&View == 0 {
		return nil, 0, apperr.NotFound("medium")
	}
	if perms&want != want {
		return nil, 0, apperr.ErrForbidden
	}
	m.Permissions = perms.Strings()
	m.ViewOnly = perms&Download == 0
	return m, perms, nil
}

// ListInput filters the media list.
type ListInput struct {
	CategoryID int64
	Recursive  bool
	// UsedBy: only media that this element embeds or that are attached to it
	UsedBy int64
	// Sort: "updated" (newest first, default), "name", "size", "type"
	Sort   string
	Query  string
	Type   string // image, video, audio, pdf, document, other
	Limit  int
	Offset int
}

// List returns the media the caller may see.
func (s *Service) List(ctx context.Context, in ListInput) ([]*Medium, error) {
	if in.Limit <= 0 || in.Limit > 200 {
		in.Limit = 50
	}
	where := []string{"m.deleted_at IS NULL"}
	args := []any{}
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, strings.ReplaceAll(cond, "$?", "$"+strconv.Itoa(len(args))))
	}
	if in.CategoryID > 0 {
		if in.Recursive {
			add(`m.category_id IN (SELECT id FROM categories WHERE path <@ (SELECT path FROM categories WHERE id=$?))`, in.CategoryID)
		} else {
			add(`m.category_id = $?`, in.CategoryID)
		}
	}
	if in.UsedBy > 0 {
		add(`m.id IN (SELECT media_id FROM `+mediaUses+` x WHERE x.element_id=$?)`, in.UsedBy)
	}
	if q := strings.TrimSpace(in.Query); q != "" {
		add(`(m.name ILIKE $? OR m.title ILIKE $? OR m.description ILIKE $?)`, "%"+escapeLike(q)+"%")
	}
	switch in.Type {
	case "":
	case "image", "video", "audio":
		add(`v.mime LIKE $?`, in.Type+"/%")
	case "pdf":
		add(`v.mime = $?`, "application/pdf")
	case "document":
		add(`(v.mime LIKE 'application/vnd.%' OR v.mime LIKE 'application/msword%' OR v.mime = $? OR v.mime LIKE 'text/%')`, "application/rtf")
	default:
		return nil, apperr.BadRequest("unknown type %q", in.Type)
	}
	order := "m.updated_at DESC, m.id DESC"
	switch in.Sort {
	case "", "updated":
	case "name":
		order = "lower(m.name), m.id"
	case "size":
		order = "v.size DESC, m.id"
	case "type":
		order = "v.mime, lower(m.name), m.id"
	default:
		return nil, apperr.BadRequest("unknown order %q", in.Sort)
	}
	// filter by rights in Go; read in pages until the page is full
	var out []*Medium
	skip := in.Offset
	for page := 0; len(out) < in.Limit && page < 50; page++ {
		rows, err := s.pool.Query(ctx, `SELECT `+cols+from+` WHERE `+strings.Join(where, " AND ")+
			fmt.Sprintf(` ORDER BY %s LIMIT 200 OFFSET %d`, order, page*200), args...)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Medium, error) { return scan(r) })
		if err != nil {
			return nil, err
		}
		for _, m := range list {
			if m, err := s.withPerms(ctx, m); err == nil {
				if skip > 0 {
					skip--
					continue
				}
				out = append(out, m)
				if len(out) == in.Limit {
					break
				}
			}
		}
		if len(list) < 200 {
			break
		}
	}
	if out == nil {
		out = []*Medium{}
	}
	return out, nil
}

func escapeLike(s string) string {
	return strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(s)
}

// UploadInput creates a medium.
type UploadInput struct {
	CategoryID  int64
	Name        string
	Title       string
	Alt         string
	Description string
	Download    *bool
	Watermark   WatermarkSpec
	// ACL: own rights (nil: rights of the category and embedding elements)
	ACL []Rule
	// ElementID attaches the file to a page of the same category (editing
	// the page needed).
	ElementID *int64
}

// Upload stores a new medium (right "create" or "edit" in the category).
func (s *Service) Upload(ctx context.Context, in UploadInput, r io.Reader) (*Medium, error) {
	p := identity.From(ctx)
	cat, err := s.acl.Perms(ctx, p, in.CategoryID)
	if err != nil {
		return nil, err
	}
	if !s.mayAdd(ctx, p, in.CategoryID) {
		if cat&acl.View == 0 {
			return nil, apperr.NotFound("category")
		}
		return nil, apperr.Forbidden("adding files needs the permission %q", perm.FilesAdd)
	}
	if err := in.Watermark.normalize(); err != nil {
		return nil, err
	}
	rules, err := s.checkRules(ctx, in.CategoryID, in.ACL)
	if err != nil {
		return nil, err
	}
	if in.ElementID != nil {
		if err := s.checkAttach(ctx, in.CategoryID, *in.ElementID); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(r, s.files.MaxBytes()+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.files.MaxBytes() {
		return nil, apperr.New(413, "too_large", "file too large")
	}
	if err := CheckPixels(data); err != nil {
		return nil, err
	}
	name := cleanName(in.Name)
	// "original not stored": only the version with the uploader's mark
	if in.Watermark.Mode == WMUploaderOnly {
		marked, err := s.mark(ctx, data, in.Watermark, s.principalName(ctx), time.Now())
		if err != nil {
			return nil, err
		}
		data = marked
	}
	f, err := s.files.Put(ctx, bytes.NewReader(data), name)
	if err != nil {
		return nil, err
	}
	w, h := dims(data, f.Mime)
	download := true
	if in.Download != nil {
		download = *in.Download
	}
	wm, _ := json.Marshal(in.Watermark)
	var uid *int64
	if p != nil && p.UserID > 0 {
		uid = &p.UserID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO media(category_id, name, title, alt, description, download, own_acl, watermark, created_by, element_id)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`, in.CategoryID, name, strings.TrimSpace(in.Title), strings.TrimSpace(in.Alt),
		strings.TrimSpace(in.Description), download, rules != nil, wm, uid, in.ElementID).Scan(&id); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO media_versions(media_id, version, hash, mime, size, width, height, created_by) VALUES ($1,1,$2,$3,$4,$5,$6,$7)`,
		id, f.Hash, f.Mime, f.Size, w, h, uid); err != nil {
		return nil, err
	}
	if err := writeRules(ctx, tx, id, rules); err != nil {
		return nil, err
	}
	if err := audit.Log(ctx, tx, "media.upload", "media", id, nil, map[string]any{"name": name, "category": in.CategoryID, "own_acl": rules != nil, "watermark": in.Watermark.Mode, "download": download, "element": in.ElementID}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

type rule struct {
	st  string
	sid *int64
	p   Perm
}

func permOf(names []string) (Perm, error) {
	var p Perm
	for _, n := range names {
		switch n {
		case "view":
			p |= View
		case "download":
			p |= View | Download
		case "edit":
			p |= View | Edit
		case "delete":
			p |= View | Delete
		case "manage":
			p |= View | Download | Edit | Manage // Delete comes with Manage (Perms)
		default:
			return 0, apperr.BadRequest("unknown right %q", n)
		}
	}
	return p, nil
}

// checkRules validates own rights: only rights the caller has in the
// category can be given (administrators: all). nil: no own rights.
func (s *Service) checkRules(ctx context.Context, categoryID int64, in []Rule) ([]rule, error) {
	if in == nil {
		return nil, nil
	}
	p := identity.From(ctx)
	allowed, _, err := s.inCategory(ctx, p, categoryID)
	if err != nil {
		return nil, err
	}
	if p != nil && (p.IsAdmin || p.InstanceAdmin) && p.Via != "apikey" {
		allowed = All
	}
	if len(in) > 100 {
		return nil, apperr.BadRequest("at most 100 rules")
	}
	out := []rule{}
	for _, r := range in {
		perm, err := permOf(r.Perms)
		if err != nil {
			return nil, err
		}
		if perm == 0 {
			continue
		}
		if perm&^allowed != 0 {
			return nil, apperr.Forbidden("you can only give rights you have yourself (%s)", strings.Join(allowed.Strings(), ", "))
		}
		switch r.SubjectType {
		case "guest", "authenticated":
			if r.SubjectID != nil {
				return nil, apperr.BadRequest("%s has no subject_id", r.SubjectType)
			}
		case "user", "group", "role":
			if r.SubjectID == nil {
				return nil, apperr.BadRequest("%s needs subject_id", r.SubjectType)
			}
		default:
			return nil, apperr.BadRequest("unknown subject type %q", r.SubjectType)
		}
		out = append(out, rule{r.SubjectType, r.SubjectID, perm})
	}
	return out, nil
}

func writeRules(ctx context.Context, tx pgx.Tx, id int64, rules []rule) error {
	if _, err := tx.Exec(ctx, `DELETE FROM media_acl WHERE media_id=$1`, id); err != nil {
		return err
	}
	for _, r := range rules {
		if _, err := tx.Exec(ctx, `INSERT INTO media_acl(media_id, subject_type, subject_id, perms) VALUES ($1,$2,$3,$4)`, id, r.st, r.sid, int(r.p)); err != nil {
			if strings.Contains(err.Error(), "violates foreign key") {
				return apperr.BadRequest("unknown subject")
			}
			return err
		}
	}
	return nil
}

// Rules returns the own rights of a medium (right "manage").
func (s *Service) Rules(ctx context.Context, id int64) ([]Rule, error) {
	if _, _, err := s.require(ctx, id, Manage); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT subject_type, subject_id, perms FROM media_acl WHERE media_id=$1 ORDER BY id`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Rule, error) {
		var x Rule
		var bits int
		err := r.Scan(&x.SubjectType, &x.SubjectID, &bits)
		x.Perms = Perm(bits).Strings()
		return x, err
	})
}

// UpdateInput changes a medium; nil fields stay.
type UpdateInput struct {
	Name        *string        `json:"name"`
	Title       *string        `json:"title"`
	Alt         *string        `json:"alt"`
	Description *string        `json:"description"`
	CategoryID  *int64         `json:"category_id"`
	Download    *bool          `json:"download"`
	Watermark   *WatermarkSpec `json:"watermark"`
	// ACL replaces the own rights; an empty list with OwnACL false removes them.
	ACL    *[]Rule `json:"acl"`
	OwnACL *bool   `json:"own_acl"`
	// ElementID attaches the file to a page of its category (0: detaches it).
	ElementID *int64 `json:"element_id"`
}

// Update changes texts (edit), category, download, watermark and rights (manage).
func (s *Service) Update(ctx context.Context, id int64, in UpdateInput) (*Medium, error) {
	want := Edit
	if in.CategoryID != nil || in.Download != nil || in.Watermark != nil || in.ACL != nil || in.OwnACL != nil {
		want |= Manage
	}
	m, _, err := s.require(ctx, id, want)
	if err != nil {
		return nil, err
	}
	if in.CategoryID != nil && *in.CategoryID != m.CategoryID {
		if !s.mayAdd(ctx, identity.From(ctx), *in.CategoryID) {
			return nil, apperr.Forbidden("no right to add media to the target category")
		}
		if m.ElementID != nil && (in.ElementID == nil || *in.ElementID != 0) {
			return nil, apperr.Conflict("the file is attached to a page of its category: detach it first")
		}
		m.CategoryID = *in.CategoryID
	}
	if in.ElementID != nil {
		switch {
		case *in.ElementID == 0:
			// detaching changes the files of the page: editing the page needed
			if m.ElementID != nil {
				if err := s.checkAttach(ctx, m.CategoryID, *m.ElementID); err != nil {
					return nil, err
				}
			}
			m.ElementID = nil
		default:
			if err := s.checkAttach(ctx, m.CategoryID, *in.ElementID); err != nil {
				return nil, err
			}
			el := *in.ElementID
			m.ElementID = &el
		}
	}
	set := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	set(&m.Title, in.Title)
	set(&m.Alt, in.Alt)
	set(&m.Description, in.Description)
	if in.Name != nil {
		m.Name = cleanName(*in.Name)
	}
	if in.Download != nil {
		m.Download = *in.Download
	}
	if in.Watermark != nil {
		if err := in.Watermark.normalize(); err != nil {
			return nil, err
		}
		if in.Watermark.Mode == WMUploaderOnly && m.Watermark.Mode != WMUploaderOnly {
			return nil, apperr.BadRequest("\"original not stored\" can only be chosen when uploading")
		}
		if m.Watermark.Mode == WMUploaderOnly && in.Watermark.Mode != WMUploaderOnly {
			return nil, apperr.BadRequest("the original of this medium was not stored")
		}
		m.Watermark = *in.Watermark
	}
	var rules []rule
	replaceRules := false
	if in.OwnACL != nil {
		m.OwnACL = *in.OwnACL
		replaceRules = true
	}
	if in.ACL != nil {
		if rules, err = s.checkRules(ctx, m.CategoryID, *in.ACL); err != nil {
			return nil, err
		}
		replaceRules = true
		if in.OwnACL == nil {
			m.OwnACL = true
		}
	}
	wm, _ := json.Marshal(m.Watermark)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE media SET name=$2, title=$3, alt=$4, description=$5, category_id=$6, download=$7, watermark=$8, own_acl=$9,
		element_id=$10, updated_at=now() WHERE id=$1`, id, m.Name, m.Title, m.Alt, m.Description, m.CategoryID, m.Download, wm, m.OwnACL, m.ElementID); err != nil {
		return nil, err
	}
	if replaceRules {
		if !m.OwnACL {
			rules = nil
		}
		if err := writeRules(ctx, tx, id, rules); err != nil {
			return nil, err
		}
	}
	if err := audit.Log(ctx, tx, "media.update", "media", id, nil, in); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// Delete moves a medium to the trash (right "manage").
func (s *Service) Delete(ctx context.Context, id int64) error {
	if _, _, err := s.require(ctx, id, Delete); err != nil {
		return err
	}
	p := identity.From(ctx)
	var uid *int64
	if p != nil && p.UserID > 0 {
		uid = &p.UserID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE media SET deleted_at=now(), deleted_by=$2 WHERE id=$1`, id, uid); err != nil {
		return err
	}
	if err := audit.Log(ctx, tx, "media.delete", "media", id, nil, nil); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Versions lists the versions (right "edit").
func (s *Service) Versions(ctx context.Context, id int64) ([]Version, error) {
	if _, _, err := s.require(ctx, id, Edit); err != nil {
		return nil, err
	}
	rows, err := s.pool.Query(ctx, `SELECT version, hash, mime, size, width, height, ops, note, created_by, created_at
		FROM media_versions WHERE media_id=$1 ORDER BY version DESC`, id)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (Version, error) {
		var v Version
		var ops []byte
		err := r.Scan(&v.Version, &v.Hash, &v.Mime, &v.Size, &v.Width, &v.Height, &ops, &v.Note, &v.CreatedBy, &v.CreatedAt)
		_ = json.Unmarshal(ops, &v.Ops)
		if v.Ops == nil {
			v.Ops = []Op{}
		}
		return v, err
	})
}

func (s *Service) addVersion(ctx context.Context, m *Medium, data []byte, ops []Op, note, action string) (*Medium, error) {
	f, err := s.files.Put(ctx, bytes.NewReader(data), m.Name)
	if err != nil {
		return nil, err
	}
	w, h := dims(data, f.Mime)
	p := identity.From(ctx)
	var uid *int64
	if p != nil && p.UserID > 0 {
		uid = &p.UserID
	}
	if ops == nil {
		ops = []Op{}
	}
	opsJSON, _ := json.Marshal(ops)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var v int
	if err := tx.QueryRow(ctx, `SELECT max(version)+1 FROM media_versions WHERE media_id=$1`, m.ID).Scan(&v); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO media_versions(media_id, version, hash, mime, size, width, height, ops, note, created_by) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		m.ID, v, f.Hash, f.Mime, f.Size, w, h, opsJSON, strings.TrimSpace(note), uid); err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `UPDATE media SET current=$2, updated_at=now() WHERE id=$1`, m.ID, v); err != nil {
		return nil, err
	}
	if err := audit.Log(ctx, tx, action, "media", m.ID, nil, map[string]any{"version": v, "ops": ops}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	return s.Get(ctx, m.ID)
}

// Replace uploads a new version of the file (right "edit").
func (s *Service) Replace(ctx context.Context, id int64, r io.Reader, note string) (*Medium, error) {
	m, _, err := s.require(ctx, id, Edit)
	if err != nil {
		return nil, err
	}
	data, err := io.ReadAll(io.LimitReader(r, s.files.MaxBytes()+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.files.MaxBytes() {
		return nil, apperr.New(413, "too_large", "file too large")
	}
	if m.Watermark.Mode == WMUploaderOnly {
		if data, err = s.mark(ctx, data, m.Watermark, s.principalName(ctx), time.Now()); err != nil {
			return nil, err
		}
	}
	return s.addVersion(ctx, m, data, nil, note, "media.replace")
}

// EditImage applies image editor steps to the current version and stores
// the result as a new version (right "edit").
func (s *Service) EditImage(ctx context.Context, id int64, ops []Op, note string) (*Medium, error) {
	m, _, err := s.require(ctx, id, Edit)
	if err != nil {
		return nil, err
	}
	if !editable(m.Mime) {
		return nil, apperr.BadRequest("only PNG, JPEG, GIF and WebP images can be edited")
	}
	if len(ops) == 0 {
		return nil, apperr.BadRequest("no editing steps")
	}
	data, err := s.read(m.hash)
	if err != nil {
		return nil, err
	}
	img, format, err := Decode(data)
	if err != nil {
		return nil, apperr.BadRequest("cannot read the image: %v", err)
	}
	if img, err = Apply(img, ops); err != nil {
		return nil, apperr.BadRequest("%v", err)
	}
	if format == "webp" {
		format = "png" // no WebP encoder
	}
	out, _, err := Encode(img, format)
	if err != nil {
		return nil, err
	}
	return s.addVersion(ctx, m, out, ops, note, "media.edit")
}

// PurgeResult reports what PurgeVersions removed.
type PurgeResult struct {
	// Versions: older versions removed (the current one stays).
	Versions int `json:"versions"`
	// Files: their files deleted from the storage at once.
	Files int `json:"files"`
	// Kept: files of removed versions that stay because something else
	// uses the same content (another medium, a page); never shown through
	// this medium again.
	Kept int `json:"kept"`
}

// PurgeVersions deletes all versions but the current one, with their files
// (right "manage"). After making something unreadable this is what
// removes the original: older versions would still show it. It cannot be
// undone; the audit log records it.
func (s *Service) PurgeVersions(ctx context.Context, id int64) (*PurgeResult, error) {
	if _, _, err := s.require(ctx, id, Manage); err != nil {
		return nil, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// the medium is locked: no new version can come in between
	var current int
	var currentHash string
	if err := tx.QueryRow(ctx, `SELECT m.current, v.hash FROM media m JOIN media_versions v ON v.media_id = m.id AND v.version = m.current
		WHERE m.id=$1 AND m.deleted_at IS NULL FOR UPDATE OF m`, id).Scan(&current, &currentHash); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("medium")
		}
		return nil, err
	}
	// never under a legal hold of its category (decision of the project
	// owner, 04.12.2026): the hold keeps every version
	var held bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM media m JOIN categories c ON c.id = m.category_id
		JOIN categories h ON h.legal_hold AND h.path @> c.path WHERE m.id = $1)`, id).Scan(&held); err != nil {
		return nil, err
	}
	if held {
		return nil, apperr.New(http.StatusConflict, "legal_hold", "under a legal hold: nothing here may be deleted for good until the hold is lifted")
	}
	rows, err := tx.Query(ctx, `DELETE FROM media_versions WHERE media_id=$1 AND version<>$2 RETURNING version, hash`, id, current)
	if err != nil {
		return nil, err
	}
	type gone struct {
		v    int
		hash string
	}
	removed, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (gone, error) {
		var g gone
		return g, r.Scan(&g.v, &g.hash)
	})
	if err != nil {
		return nil, err
	}
	versions := make([]int, 0, len(removed))
	seen := map[string]bool{currentHash: true} // (a restored version has the same content)
	hashes := []string{}
	for _, g := range removed {
		versions = append(versions, g.v)
		if !seen[g.hash] {
			seen[g.hash] = true
			hashes = append(hashes, g.hash)
		}
	}
	if err := audit.Log(ctx, tx, "media.versions_purge", "media", id, nil, map[string]any{"versions": versions, "current": current}); err != nil {
		return nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, err
	}
	// the files go at once (no grace period), unless something else uses them
	n, err := s.files.RemoveUnreferenced(ctx, hashes)
	if err != nil {
		return nil, err
	}
	return &PurgeResult{Versions: len(removed), Files: n, Kept: len(hashes) - n}, nil
}

// Restore makes an older version the current one (as a new version).
func (s *Service) Restore(ctx context.Context, id int64, version int) (*Medium, error) {
	m, _, err := s.require(ctx, id, Edit)
	if err != nil {
		return nil, err
	}
	var hash string
	if err := s.pool.QueryRow(ctx, `SELECT hash FROM media_versions WHERE media_id=$1 AND version=$2`, id, version).Scan(&hash); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, apperr.NotFound("version")
		}
		return nil, err
	}
	data, err := s.read(hash)
	if err != nil {
		return nil, err
	}
	return s.addVersion(ctx, m, data, nil, fmt.Sprintf("restored version %d", version), "media.restore")
}

func (s *Service) read(hash string) ([]byte, error) {
	f, err := s.files.Open(hash)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, s.files.MaxBytes()+1))
}

// Usage returns the elements the caller may see that embed the medium.
func (s *Service) Usage(ctx context.Context, id int64) ([]int64, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	// acl: checked per element below (CanElement)
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.category_id FROM `+mediaUses+` u JOIN elements e ON e.id = u.element_id
		WHERE u.media_id=$1 AND e.deleted_at IS NULL ORDER BY e.id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	p := identity.From(ctx)
	for rows.Next() {
		var eid, cid int64
		if err := rows.Scan(&eid, &cid); err != nil {
			return nil, err
		}
		if s.acl.CanElement(ctx, p, eid, cid, acl.View) {
			out = append(out, eid)
		}
	}
	return out, rows.Err()
}

var (
	refRe  = regexp.MustCompile(`/api/v1/media/(\d+)`)
	listRe = regexp.MustCompile(`\\?"media\\?"\s*:\s*\\?"([\d,\s]+)\\?"`) // macro parameter media="1,2,3" (also JSON-escaped)
	numRe  = regexp.MustCompile(`\d+`)
)

// RefreshUsage recomputes which media an element embeds (all languages,
// latest revisions). Called on every change of an element.
func (s *Service) RefreshUsage(ctx context.Context, elementID int64) error {
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT ON (lang) body::text FROM element_revisions WHERE element_id=$1 ORDER BY lang, rev DESC`, elementID)
	if err != nil {
		return err
	}
	ids := map[int64]bool{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			rows.Close()
			return err
		}
		for _, m := range refRe.FindAllStringSubmatch(body, -1) {
			if id, err := strconv.ParseInt(m[1], 10, 64); err == nil {
				ids[id] = true
			}
		}
		for _, m := range listRe.FindAllStringSubmatch(body, -1) {
			for _, v := range numRe.FindAllString(m[1], 100) {
				if id, err := strconv.ParseInt(v, 10, 64); err == nil {
					ids[id] = true
				}
			}
		}
	}
	rows.Close()
	list := make([]int64, 0, len(ids))
	for id := range ids {
		list = append(list, id)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `DELETE FROM media_usage WHERE element_id=$1`, elementID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `INSERT INTO media_usage(media_id, element_id) SELECT id, $1 FROM media WHERE id = ANY($2) ON CONFLICT DO NOTHING`, elementID, list); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// HashVisible reports whether hash belongs to a medium whose current
// version (or, with the right "edit", any version) the caller may see.
func (s *Service) HashVisible(ctx context.Context, hash string) bool {
	rows, err := s.pool.Query(ctx, `SELECT m.id, v.version = m.current FROM media_versions v JOIN media m ON m.id = v.media_id
		WHERE v.hash=$1 AND m.deleted_at IS NULL LIMIT 20`, hash)
	if err != nil {
		return false
	}
	type hit struct {
		id      int64
		current bool
	}
	var hits []hit
	for rows.Next() {
		var h hit
		if rows.Scan(&h.id, &h.current) == nil {
			hits = append(hits, h)
		}
	}
	rows.Close()
	for _, h := range hits {
		m, err := s.load(ctx, h.id)
		if err != nil {
			continue
		}
		perms, err := s.Perms(ctx, m)
		if err != nil {
			continue
		}
		// a file with a watermark for viewers or no download is never served raw
		if m.Watermark.Mode == WMViewerView || m.Watermark.Mode == WMViewerAll || m.Watermark.Mode == WMUploaderView ||
			s.marked(ctx, m.CategoryID) { // confidential: watermarked by Deliver
			if perms&Manage == 0 {
				continue
			}
		}
		if (h.current && perms&Download != 0) || perms&Edit != 0 {
			return true
		}
	}
	return false
}

// HashRestricted reports whether a file belongs to a medium with its own
// restrictions (own permissions, view only or a watermark).
func (s *Service) HashRestricted(ctx context.Context, hash string) bool {
	var restricted bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM media_versions v JOIN media m ON m.id = v.media_id
		WHERE v.hash=$1 AND m.deleted_at IS NULL AND (m.own_acl OR NOT m.download OR COALESCE(m.watermark->>'mode', 'none') <> 'none'))`, hash).Scan(&restricted)
	return err != nil || restricted // fail closed
}

// RestrictedHashes are the files of hashes that belong to a medium with
// settings of its own (own permissions, view only, watermark): such files
// are delivered only through the media library. One query for all; on an
// error every hash counts as restricted (fail closed).
func (s *Service) RestrictedHashes(ctx context.Context, hashes []string) map[string]bool {
	out := make(map[string]bool, len(hashes))
	if len(hashes) == 0 {
		return out
	}
	rows, err := s.pool.Query(ctx, `SELECT DISTINCT v.hash FROM media_versions v JOIN media m ON m.id = v.media_id
		WHERE v.hash = ANY($1) AND m.deleted_at IS NULL AND (m.own_acl OR NOT m.download OR COALESCE(m.watermark->>'mode', 'none') <> 'none')`, hashes)
	if err != nil {
		for _, h := range hashes {
			out[h] = true
		}
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var h string
		if rows.Scan(&h) == nil {
			out[h] = true
		}
	}
	if rows.Err() != nil {
		for _, h := range hashes {
			out[h] = true
		}
	}
	return out
}

func cleanName(n string) string {
	n = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(n, "/", "_"), `\`, "_"))
	n = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, n)
	if n == "" {
		n = "file"
	}
	if len(n) > 200 {
		n = strings.ToValidUTF8(n[:200], "")
	}
	return n
}

func editable(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp":
		return true
	}
	return false
}

func dims(data []byte, mime string) (int, int) {
	if !editable(mime) {
		return 0, 0
	}
	cfg, _, err := imageConfig(data)
	if err != nil {
		return 0, 0
	}
	return cfg.Width, cfg.Height
}

func (s *Service) principalName(ctx context.Context) string {
	p := identity.From(ctx)
	if p == nil || p.UserID == 0 {
		return ""
	}
	if p.DisplayName != "" {
		return p.DisplayName
	}
	return p.Username
}

// ExceedsOwn reports a medium with own rights (own_acl) where target has
// more than caller from those rights, for a rule that names target (its
// account, one of its groups or roles); "" when there is none. Part of the
// rule that changing an account, or giving it a group or role, never gives
// anyone more than they have (acl.Service.Exceeds, package auth). One
// query, whatever the number of media.
//
// within (not 0) leaves out the media in that category and below (see
// acl.Service.Exceeds).
func (s *Service) ExceedsOwn(ctx context.Context, caller, target *identity.Principal, within int64) (string, error) {
	if target == nil {
		return "", nil
	}
	var cid int64
	var cgroups, croles []int64
	// an API key is narrowed by its category limits on media (Perms): its
	// own rights are not counted here, so a key never takes over more
	if caller != nil && caller.Via != "apikey" {
		cid, cgroups, croles = caller.UserID, caller.Groups, caller.Roles
	}
	const match = `(a.subject_type = 'guest' OR (a.subject_type = 'authenticated' AND %[1]s > 0)
		OR (a.subject_type = 'user' AND a.subject_id = %[1]s) OR (a.subject_type = 'group' AND a.subject_id = ANY(%[2]s))
		OR (a.subject_type = 'role' AND a.subject_id = ANY(%[3]s)))`
	q := `WITH named AS (
			SELECT DISTINCT a.media_id FROM media_acl a JOIN media m ON m.id = a.media_id
			WHERE m.own_acl AND ($7::bigint = 0 OR NOT EXISTS (SELECT 1 FROM categories c, categories w
				WHERE c.id = m.category_id AND w.id = $7 AND c.path <@ w.path))
				AND ((a.subject_type = 'user' AND a.subject_id = $1) OR (a.subject_type = 'group' AND a.subject_id = ANY($2))
				OR (a.subject_type = 'role' AND a.subject_id = ANY($3))))
		SELECT n.media_id FROM named n JOIN media_acl a ON a.media_id = n.media_id
		GROUP BY n.media_id
		HAVING (COALESCE(bit_or(a.perms) FILTER (WHERE ` + fmt.Sprintf(match, "$1", "$2", "$3") + `), 0)
			& ~COALESCE(bit_or(a.perms) FILTER (WHERE ` + fmt.Sprintf(match, "$4", "$5", "$6") + `), 0)) <> 0
		LIMIT 1`
	var id int64
	// acl: internal – compares the own rights of two people, returns an id only
	err := s.pool.QueryRow(ctx, q, target.UserID, nonNil(target.Groups), nonNil(target.Roles), cid, nonNil(cgroups), nonNil(croles), within).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("medium %d", id), nil
}

// nonNil gives an empty list for nil (NULL in ANY gives no match either,
// but an empty array is clearer).
func nonNil(l []int64) []int64 {
	if l == nil {
		return []int64{}
	}
	return l
}

// checkAttach: a file is attached only to a page in its own category (the
// readers of the page then see it, decision of the project owner of
// 21.12.2026) that the caller may edit, because it changes the files of the
// page.
func (s *Service) checkAttach(ctx context.Context, categoryID, elementID int64) error {
	var cat int64
	// acl: checked below (CanElement)
	err := s.pool.QueryRow(ctx, `SELECT category_id FROM elements WHERE id=$1 AND deleted_at IS NULL`, elementID).Scan(&cat)
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !s.acl.CanElement(ctx, identity.From(ctx), elementID, cat, acl.View) {
		return apperr.NotFound("page")
	}
	if err != nil {
		return err
	}
	if cat != categoryID {
		return apperr.BadRequest("a file is attached only to a page of its own category")
	}
	if !s.acl.CanElement(ctx, identity.From(ctx), elementID, cat, acl.Edit) {
		return apperr.Forbidden("attaching a file to a page needs the right to edit the page")
	}
	return nil
}

// VisibleMedia reports which of the (not deleted) media ids the caller may
// view, with the same rules as List (for the list of all files,
// internal/library); the value is true when the caller may only view the
// medium, not download it.
func (s *Service) VisibleMedia(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	// acl: checked below (withPerms)
	rows, err := s.pool.Query(ctx, `SELECT `+cols+from+` WHERE m.id = ANY($1) AND m.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	list, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (*Medium, error) { return scan(r) })
	if err != nil {
		return nil, err
	}
	for _, m := range list {
		if m, err := s.withPerms(ctx, m); err == nil {
			out[m.ID] = m.ViewOnly
		}
	}
	return out, nil
}
