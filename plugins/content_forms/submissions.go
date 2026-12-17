package content_forms

import (
	"bytes"
	"context"
	"encoding/csv"
	"mime"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/csvsafe"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/xlsx"
)

// Submission is a stored submission.
type Submission struct {
	ID        int64          `json:"id"`
	ElementID int64          `json:"element_id"`
	Lang      string         `json:"lang"`
	Data      map[string]any `json:"data"`
	Files     []StoredFile   `json:"files"`
	Author    string         `json:"author"`
	// UserID is never sent (an id of a person); AuthorID only to who may
	// open the person (menu on the name).
	UserID    *int64    `json:"-"`
	AuthorID  *int64    `json:"author_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	Seen      bool      `json:"seen"`
	Pending   []string  `json:"pending"`
	LastError string    `json:"last_error,omitempty"`
}

const subCols = `id, element_id, lang, data, files, author, user_id, created_at, seen, pending, last_error`

func scanSubmission(r pgx.CollectableRow) (*Submission, error) {
	s := &Submission{}
	err := r.Scan(&s.ID, &s.ElementID, &s.Lang, &s.Data, &s.Files, &s.Author, &s.UserID, &s.CreatedAt, &s.Seen, &s.Pending, &s.LastError)
	for i := range s.Files {
		s.Files[i].Hash = "" // downloads only through the submission (rights)
	}
	return s, err
}

// What the caller wants to do with the submissions of a form.
const (
	subView   = "view"   // list, open, download files
	subExport = "export" // CSV and Excel
	subDelete = "delete"
)

// subRights maps what the caller wants to the permission it needs
// (content.forms.submissions_manage and content.forms.manage imply them).
var subRights = map[string]string{subView: permSubmissions, subExport: permSubmissionsExport, subDelete: permSubmissionsDelete}

// canSee reports whether the caller sees the submissions of form element id
// and returns its category.
func (p *Plugin) canSee(ctx context.Context, id int64) (int64, error) {
	return p.mayHandle(ctx, id, subView)
}

// mayHandle reports whether the caller may do what with the submissions of
// form element id and returns its category. The creator of a form sees and
// exports its submissions; deleting always needs the permission.
func (p *Plugin) mayHandle(ctx context.Context, id int64, what string) (int64, error) {
	cat, err := p.host.Content.ElementCategory(ctx, id, acl.View)
	if err != nil {
		return 0, err
	}
	me := identity.From(ctx)
	if me.ID() <= 0 {
		return 0, apperr.ErrUnauthorized
	}
	var creator *int64
	var typ string
	// acl: checked above (ElementCategory)
	if err := p.host.DB.QueryRow(ctx, `SELECT created_by, type FROM elements WHERE id=$1`, id).Scan(&creator, &typ); err != nil || typ != TypeID {
		return 0, apperr.NotFound("form")
	}
	key := subRights[what]
	if key == "" {
		return 0, apperr.ErrForbidden
	}
	if what != subDelete && creator != nil && *creator == me.ID() || can(ctx, p.host, id, cat, key) {
		return cat, nil
	}
	return 0, apperr.Forbidden("this needs the permission %q", key)
}

// RecentForm is a form with new submissions (tile of the dashboard).
type RecentForm struct {
	ElementID int64             `json:"element_id"`
	Titles    map[string]string `json:"titles"`
	Last      time.Time         `json:"last"`
	Unseen    int               `json:"unseen"`
}

// recentForms returns the forms with the latest submissions (last 90 days)
// whose submissions the caller sees, newest first. The rights are checked
// as in mayHandle, for all candidates at once.
func (p *Plugin) recentForms(ctx context.Context, limit int) ([]RecentForm, error) {
	me := identity.From(ctx)
	if me.ID() <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	limit = min(max(limit, 1), 50)
	// acl: checked below (ElementPerms, creator or permission)
	rows, err := p.host.DB.Query(ctx, `SELECT s.element_id, e.category_id, e.created_by, e.titles, s.last FROM
		(SELECT element_id, max(created_at) AS last FROM plugin_form_submissions WHERE created_at > now() - interval '90 days'
		 GROUP BY element_id ORDER BY last DESC LIMIT 200) s
		JOIN elements e ON e.id = s.element_id JOIN categories c ON c.id = e.category_id
		WHERE e.type = $1 AND e.deleted_at IS NULL AND c.deleted_at IS NULL ORDER BY s.last DESC`, TypeID)
	if err != nil {
		return nil, err
	}
	type cand struct {
		RecentForm
		cat     int64
		creator *int64
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (cand, error) {
		var c cand
		return c, r.Scan(&c.ElementID, &c.cat, &c.creator, &c.Titles, &c.Last)
	})
	if err != nil {
		return nil, err
	}
	out := []RecentForm{}
	ids := []int64{}
	for _, c := range all {
		if len(out) == limit {
			break
		}
		if p.host.Content.ElementPerms(ctx, c.ElementID, c.cat)&acl.View == 0 {
			continue
		}
		if (c.creator == nil || *c.creator != me.ID()) && !can(ctx, p.host, c.ElementID, c.cat, permSubmissions) {
			continue
		}
		if c.Titles == nil {
			c.Titles = map[string]string{}
		}
		out = append(out, c.RecentForm)
		ids = append(ids, c.ElementID)
	}
	if len(ids) == 0 {
		return out, nil
	}
	// acl: the ids were checked above
	rows, err = p.host.DB.Query(ctx, `SELECT element_id, count(*) FROM plugin_form_submissions WHERE element_id = ANY($1) AND NOT seen GROUP BY element_id`, ids)
	if err != nil {
		return nil, err
	}
	unseen := map[int64]int{}
	for rows.Next() {
		var id int64
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return nil, err
		}
		unseen[id] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Unseen = unseen[out[i].ElementID]
	}
	return out, nil
}

func (p *Plugin) routes() {
	host := p.host
	// action: content.forms.meta
	host.Handle("GET", "/meta", func(w http.ResponseWriter, r *http.Request) (any, error) {
		ext := []content.FormFieldType{}
		if src := host.Content.FormFieldTypeSource(); src != nil {
			ext = src.FormFieldTypes()
		}
		return map[string]any{"input_types": InputTypes, "static_types": StaticTypes, "cond_ops": CondOps, "file_kinds": FileKinds,
			"autocomplete": AutocompleteValues, "http_allow": len(host.Config.Get().Plugins.Macros.HTTPAllow) > 0,
			"virus_scan": p.clamd() != "" || p.icap() != "", "ext_types": ext}, nil
	})
	// action: content.forms.start
	host.Handle("GET", "/elements/{id}/start", p.start)
	// action: content.forms.submit
	host.Handle("POST", "/elements/{id}/submit", p.submit)
	// guests upload files too: the route has its own limit instead of the
	// small one for guests; the handler narrows it to the files of the form
	host.BodyLimit("POST", "/elements/{id}/submit", LimitSubmitMB)

	// GET /submissions/recent?limit= → forms with the latest submissions
	// that the caller sees (tile of the dashboard)
	// action: content.forms.submissions.recent
	host.Handle("GET", "/submissions/recent", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return p.recentForms(r.Context(), h.QueryInt(r, "limit", 8))
	})

	// GET /elements/{id}/submissions?limit=&offset=&q=
	// action: content.forms.submissions.list
	host.Handle("GET", "/elements/{id}/submissions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		if _, err := p.canSee(ctx, id); err != nil {
			return nil, err
		}
		limit := min(max(h.QueryInt(r, "limit", 50), 1), 500)
		offset := max(h.QueryInt(r, "offset", 0), 0)
		q := strings.TrimSpace(r.URL.Query().Get("q"))
		like := "%" + strings.NewReplacer(`\`, `\\`, "%", `\%`, "_", `\_`).Replace(q) + "%"
		var total int
		if err := host.DB.QueryRow(ctx, `SELECT count(*) FROM plugin_form_submissions WHERE element_id=$1 AND ($2='' OR data::text ILIKE $3 OR author ILIKE $3)`,
			id, q, like).Scan(&total); err != nil {
			return nil, err
		}
		rows, err := host.DB.Query(ctx, `SELECT `+subCols+` FROM plugin_form_submissions WHERE element_id=$1 AND ($2='' OR data::text ILIKE $3 OR author ILIKE $3)
			ORDER BY created_at DESC, id DESC LIMIT $4 OFFSET $5`, id, q, like, limit, offset)
		if err != nil {
			return nil, err
		}
		list, err := pgx.CollectRows(rows, scanSubmission)
		if err != nil {
			return nil, err
		}
		if err := p.authors(ctx, list); err != nil {
			return nil, err
		}
		f, _, _, _, err := p.load(ctx, id, r.URL.Query().Get("lang"))
		if err != nil {
			return nil, err
		}
		_, noExport := p.mayHandle(ctx, id, subExport)
		_, noDelete := p.mayHandle(ctx, id, subDelete)
		return map[string]any{"total": total, "items": list, "fields": f.Fields,
			"can": map[string]bool{"export": noExport == nil, "delete": noDelete == nil}}, nil
	})

	// GET /submissions/{sid} (marks it as seen)
	// action: content.forms.submissions.get
	host.Handle("GET", "/submissions/{sid}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		s, err := p.submission(r)
		if err != nil {
			return nil, err
		}
		if !s.Seen {
			_, _ = host.DB.Exec(r.Context(), `UPDATE plugin_form_submissions SET seen=true WHERE id=$1`, s.ID)
		}
		return s, nil
	})

	// DELETE /submissions/{sid}
	// action: content.forms.submissions.delete
	host.Handle("DELETE", "/submissions/{sid}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		s, err := p.submission(r)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		if _, err := p.mayHandle(ctx, s.ElementID, subDelete); err != nil {
			return nil, err
		}
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `DELETE FROM plugin_form_submissions WHERE id=$1`, s.ID); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "form.submission_delete", "form_submission", s.ID, map[string]any{"element_id": s.ElementID}, nil)
		})
		return h.NoContent{}, err
	})

	// GET /submissions/{sid}/files/{n}: an uploaded file (always as download)
	// action: content.forms.submissions.file
	host.Handle("GET", "/submissions/{sid}/files/{n}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		s, err := p.submission(r)
		if err != nil {
			return nil, err
		}
		n, err := strconv.Atoi(r.PathValue("n"))
		var files []StoredFile
		if err == nil {
			err = host.DB.QueryRow(r.Context(), `SELECT files FROM plugin_form_submissions WHERE id=$1`, s.ID).Scan(&files)
		}
		if err != nil || n < 0 || n >= len(files) {
			return nil, apperr.NotFound("file")
		}
		fl := files[n]
		f, err := host.Files.Get(r.Context(), fl.Hash)
		if err != nil {
			return nil, apperr.NotFound("file")
		}
		host.Files.Serve(w, r, f, fl.Name, false)
		return h.Handled{}, nil
	})

	// GET /elements/{id}/submissions.csv|.xlsx (values starting with = stay text)
	export := func(format string) func(w http.ResponseWriter, r *http.Request) (any, error) {
		return func(w http.ResponseWriter, r *http.Request) (any, error) {
			id, err := h.PathID(r, "id")
			if err != nil {
				return nil, err
			}
			ctx := r.Context()
			if _, err := p.mayHandle(ctx, id, subExport); err != nil {
				return nil, err
			}
			f, _, _, title, err := p.load(ctx, id, r.URL.Query().Get("lang"))
			if err != nil {
				return nil, err
			}
			rows, err := host.DB.Query(ctx, `SELECT `+subCols+` FROM plugin_form_submissions WHERE element_id=$1 ORDER BY created_at, id LIMIT 100000`, id)
			if err != nil {
				return nil, err
			}
			list, err := pgx.CollectRows(rows, scanSubmission)
			if err != nil {
				return nil, err
			}
			header := []string{"#", host.T(ctx, "", "forms.submitted_at", nil), host.T(ctx, "", "forms.submitted_by", nil)}
			var cols []*Field
			for i := range f.Fields {
				if f.Fields[i].Input() {
					cols = append(cols, &f.Fields[i])
					header = append(header, f.Fields[i].Label)
				}
			}
			var out [][]string
			for _, s := range list {
				row := []string{strconv.FormatInt(s.ID, 10), s.CreatedAt.Format(time.RFC3339), s.Author}
				for _, c := range cols {
					if c.Type == "file" || c.Type == "signature" {
						var names []string
						if typed, _ := s.Data[c.ID].(string); typed != "" {
							names = append(names, typed)
						}
						for _, fl := range s.Files {
							if fl.Field == c.ID {
								names = append(names, fl.Name)
							}
						}
						row = append(row, strings.Join(names, ", "))
						continue
					}
					row = append(row, f.Text(c.ID, s.Data[c.ID]))
				}
				out = append(out, row)
			}
			name := safeName(title)
			var buf bytes.Buffer
			if format == "csv" {
				cw := csv.NewWriter(&buf)
				_ = cw.Write(header)
				for _, row := range out {
					for i := range row {
						row[i] = csvsafe.Cell(row[i])
					}
					_ = cw.Write(row)
				}
				cw.Flush()
				w.Header().Set("Content-Type", "text/csv; charset=utf-8")
				w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".csv"}))
				_, _ = w.Write(append([]byte("\xef\xbb\xbf"), buf.Bytes()...)) // #nosec G705 -- download, not rendered
				return h.Handled{}, nil
			}
			cells := make([][]xlsx.Cell, len(out))
			for i, row := range out {
				for _, v := range row {
					cells[i] = append(cells[i], xlsx.Text(v)) // text cells: never formulas
				}
			}
			if err := xlsx.Write(&buf, title, header, cells); err != nil {
				return nil, err
			}
			w.Header().Set("Content-Type", "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name + ".xlsx"}))
			_, _ = w.Write(buf.Bytes())
			return h.Handled{}, nil
		}
	}
	// action: content.forms.submissions.csv
	host.Handle("GET", "/elements/{id}/submissions.csv", export("csv"))
	// action: content.forms.submissions.xlsx
	host.Handle("GET", "/elements/{id}/submissions.xlsx", export("xlsx"))

}

// submission loads a submission the caller may see.
func (p *Plugin) submission(r *http.Request) (*Submission, error) {
	sid, err := h.PathID(r, "sid")
	if err != nil {
		return nil, err
	}
	ctx := r.Context()
	rows, err := p.host.DB.Query(ctx, `SELECT `+subCols+` FROM plugin_form_submissions WHERE id=$1`, sid)
	if err != nil {
		return nil, err
	}
	s, err := pgx.CollectExactlyOneRow(rows, scanSubmission)
	if err != nil {
		return nil, apperr.NotFound("submission")
	}
	if _, err := p.canSee(ctx, s.ElementID); err != nil {
		return nil, apperr.NotFound("submission")
	}
	return s, p.authors(ctx, []*Submission{s})
}

// authors sets the ids of the submitters the caller may open (one query).
func (p *Plugin) authors(ctx context.Context, list []*Submission) error {
	var ids []int64
	for _, s := range list {
		if s.UserID != nil {
			ids = append(ids, *s.UserID)
		}
	}
	refs, err := p.host.Content.PeopleRefs(ctx, ids)
	if err != nil {
		return err
	}
	for _, s := range list {
		if s.UserID != nil {
			s.AuthorID = refs[*s.UserID].ID
		}
	}
	return nil
}

// retention deletes submissions older than the retention of their form.
func (p *Plugin) retention(ctx context.Context) error {
	rows, err := p.host.DB.Query(ctx, `SELECT DISTINCT s.element_id FROM plugin_form_submissions s`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		var body []byte
		// acl: internal – retention job
		if err := p.host.DB.QueryRow(ctx, `SELECT r.body FROM elements e JOIN element_revisions r ON r.element_id=e.id AND r.lang=e.original_lang
			WHERE e.id=$1 ORDER BY r.rev DESC LIMIT 1`, id).Scan(&body); err != nil {
			continue
		}
		f, err := Decode(body)
		if err != nil || f.RetentionDays <= 0 {
			continue
		}
		if _, err := p.host.DB.Exec(ctx, `DELETE FROM plugin_form_submissions WHERE element_id=$1 AND created_at < now() - make_interval(days => $2)`,
			id, f.RetentionDays); err != nil {
			return err
		}
	}
	return nil
}

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < 32 || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, s)
	if s = strings.TrimSpace(s); s == "" {
		s = "form"
	}
	return clean(s, 100)
}
