package workflow_process

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/library"
)

// pluginID is the id of this plugin: the kind of its places in the media
// library.
const pluginID = "workflow.process"

// fileSource returns the files of the forms of cases as places of the media
// library (decision of the project owner of 26.12.2026; internal/library).
// The rows of file_refs come from the trigger in migrations/0001_workflow.sql.
// A file is seen by whoever may see the case and its field (the rules of
// load: visible and hideFields), checked for all cases of a page at once.
func (pl *Plugin) fileSource() library.Source {
	return library.Source{ID: pluginID, Label: "workflow.media_source", Visible: pl.visibleFiles}
}

func (pl *Plugin) visibleFiles(ctx context.Context, refs []library.Ref) (map[library.Ref]library.Place, error) {
	out := map[library.Ref]library.Place{}
	ids := make([]int64, 0, len(refs))
	for _, r := range refs {
		if id, err := strconv.ParseInt(r.Ref, 10, 64); err == nil && id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}
	w, err := pl.caller(ctx)
	if err != nil || w.p == nil {
		return out, err
	}
	// acl: checked below (VisibleElements, visible and hideFields)
	rows, err := pl.host.DB.Query(ctx, `SELECT `+instCols+` FROM plugin_workflow_instances i JOIN elements e ON e.id=i.element_id
		WHERE i.id = ANY($1) AND e.deleted_at IS NULL`, ids)
	if err != nil {
		return nil, err
	}
	cases, err := pgx.CollectRows(rows, scanInstance)
	if err != nil {
		return nil, err
	}
	els := make([]int64, 0, len(cases))
	for _, x := range cases {
		els = append(els, x.ElementID)
	}
	seen, err := pl.host.Content.VisibleElements(ctx, els)
	if err != nil {
		return nil, err
	}
	byID := map[string]*Instance{}
	for _, x := range cases {
		m := pl.manage(ctx, x.ElementID, x.CategoryID)
		if !seen[x.ElementID] || !w.visible(x, m) {
			continue
		}
		hideFields(w, x, m)
		byID[strconv.FormatInt(x.ID, 10)] = x
	}
	for _, r := range refs {
		x := byID[r.Ref]
		if x == nil {
			continue
		}
		for field, v := range x.Data {
			if f, ok := v.(map[string]any); ok && f["hash"] == r.Hash {
				out[r] = library.Place{Title: x.Title, CategoryID: x.CategoryID,
					URL:  fmt.Sprintf("/e/%d?case=%d", x.ElementID, x.ID),
					File: fmt.Sprintf("/api/v1/x/%s/instances/%d/files/%s", pluginID, x.ID, field)}
				break
			}
		}
	}
	return out, nil
}
