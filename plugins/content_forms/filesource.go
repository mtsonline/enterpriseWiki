package content_forms

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/library"
)

// fileSource returns the files sent with submissions as places of the
// media library (internal/library). The rows of file_refs come from the
// trigger in migrations/0001_forms.sql. A place is visible to whoever may
// see the submissions of its form (the rules of mayHandle, subView),
// checked for all forms of a page of the list at once.
func (p *Plugin) fileSource() library.Source {
	return library.Source{ID: TypeID, Label: "forms.media_source", Visible: p.visibleFiles}
}

func (p *Plugin) visibleFiles(ctx context.Context, refs []library.Ref) (map[library.Ref]library.Place, error) {
	out := map[library.Ref]library.Place{}
	me := identity.From(ctx)
	if me.ID() <= 0 || len(refs) == 0 {
		return out, nil
	}
	ids := make([]int64, 0, len(refs))
	for _, r := range refs {
		if id, err := strconv.ParseInt(r.Ref, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	// acl: checked below (VisibleElements and the right to see submissions)
	rows, err := p.host.DB.Query(ctx, `SELECT s.id, s.element_id, s.created_at, s.files, e.category_id, e.created_by,
			COALESCE(e.titles->>e.original_lang, '')
		FROM plugin_form_submissions s JOIN elements e ON e.id = s.element_id
		WHERE s.id = ANY($1) AND e.type = $2 AND e.deleted_at IS NULL`, ids, TypeID)
	if err != nil {
		return nil, err
	}
	type sub struct {
		form, cat int64
		creator   *int64
		at        time.Time
		files     []StoredFile
		title     string
	}
	subs := map[string]sub{}
	var forms []int64
	for rows.Next() {
		var id int64
		var s sub
		if err := rows.Scan(&id, &s.form, &s.at, &s.files, &s.cat, &s.creator, &s.title); err != nil {
			rows.Close()
			return nil, err
		}
		subs[strconv.FormatInt(id, 10)] = s
		forms = append(forms, s.form)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	visible, err := p.host.Content.VisibleElements(ctx, forms)
	if err != nil {
		return nil, err
	}
	may := map[int64]bool{}
	for _, s := range subs {
		if _, done := may[s.form]; !done {
			may[s.form] = visible[s.form] && (s.creator != nil && *s.creator == me.ID() || can(ctx, p.host, s.form, s.cat, permSubmissions))
		}
	}
	for _, r := range refs {
		s, ok := subs[r.Ref]
		if !ok || !may[s.form] {
			continue
		}
		for n, f := range s.files {
			if f.Hash != r.Hash {
				continue
			}
			out[r] = library.Place{
				Title:      fmt.Sprintf("%s · %s", s.title, s.at.UTC().Format("2006-01-02 15:04")),
				CategoryID: s.cat,
				URL:        fmt.Sprintf("/e/%d", s.form),
				File:       fmt.Sprintf("/api/v1/x/%s/submissions/%s/files/%d", TypeID, r.Ref, n),
			}
			break
		}
	}
	return out, nil
}
