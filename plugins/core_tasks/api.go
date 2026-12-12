package core_tasks

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/catlist"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	props "github.com/mtsonline/enterprisewiki/plugins/core_properties"
)

// MaxTasks is the most tasks one list shows at once (the board and the
// list; more are reached through the category or a filter).
const MaxTasks = 500

// the host of each site (the guard of task_assignees runs for every site)
var hosts coreplugin.PerSite[*coreplugin.Host]

// ListFilter narrows the tasks of a list.
type ListFilter struct {
	Statuses []string // only these statuses (empty: all but done, unless ShowDone)
	ShowDone bool
	Mine     bool // only tasks assigned to the caller
}

// Query returns the tasks of list c (element listID) with the rights of the
// caller: pages of its category with a status, by due date. Only tasks
// and values the caller may see are returned.
func Query(ctx context.Context, c *Config, listID int64, lang string, f ListFilter, limit int) (*props.Result, error) {
	srcs := []props.Source{{Kind: "category", ID: c.CategoryID, Sub: c.Recursive}}
	if more, err := content.ParseSources(c.More); err == nil {
		srcs = append(srcs, more...)
	}
	// tasks are pages: other elements of the category are not listed
	srcs = append(srcs, props.Source{Kind: "type", Type: "core.html", Mode: "require"})
	filters := []props.Filter{{Key: KeyStatus, Op: "notempty"}}
	switch {
	case len(f.Statuses) > 0:
		v, _ := json.Marshal(f.Statuses)
		filters = append(filters, props.Filter{Key: KeyStatus, Op: "in", Value: v})
	case !f.ShowDone:
		filters = append(filters, props.Filter{Key: KeyStatus, Op: "ne", Value: json.RawMessage(`"` + StatusDone + `"`)})
	}
	if f.Mine {
		filters = append(filters, props.Filter{Key: KeyAssignees, Op: "me"})
	}
	if limit <= 0 || limit > MaxTasks {
		limit = MaxTasks
	}
	return props.RunQuery(ctx, &props.Query{
		Sources: srcs, Filters: filters, Lang: lang, Limit: limit, Exclude: listID,
		Columns: []string{KeyStatus, KeyPriority, KeyStart, KeyDue, KeyAssignees},
		Sort:    []props.SortKey{{Key: KeyDue}, {Key: "title"}},
	})
}

// NewTask is the quick entry of a task.
type NewTask struct {
	Title      string  `json:"title"`
	Lang       string  `json:"lang"`
	CategoryID int64   `json:"category_id"` // 0: the category of the list
	Status     string  `json:"status"`      // "": the default (open)
	Priority   string  `json:"priority"`
	Due        string  `json:"due"` // YYYY-MM-DD
	Assignees  []int64 `json:"assignees"`
}

func (p *Plugin) load(ctx context.Context, hs *coreplugin.Host, id int64, lang string) (*Config, string, error) {
	var raw json.RawMessage
	shown, err := catlist.Load(ctx, hs, id, TypeID, lang, &raw)
	if err != nil {
		return nil, "", err
	}
	c, err := decode(raw)
	return c, shown, err
}

// Setup registers the element type, the guard of task_assignees and the API.
func (p *Plugin) Setup(hs *coreplugin.Host) error {
	p.host = hs
	hosts.Set(hs, hs)
	hs.RegisterElementType(Type{})
	props.RegisterValueGuard(KeyAssignees, guardAssign)
	statusRoute(hs)

	// GET /elements/{id}/tasks?status=a,b&done=1&mine=1&lang= – the tasks of a list
	// action: core.tasks.list
	hs.Handle("GET", "/elements/{id}/tasks", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		q := r.URL.Query()
		c, shown, err := p.load(ctx, hs, id, q.Get("lang"))
		if err != nil {
			return nil, err
		}
		lang := q.Get("lang")
		if lang == "" {
			lang = shown
		}
		info, err := catlist.Describe(ctx, hs, &c.Source, id, TypeID)
		if err != nil {
			return nil, err
		}
		out := map[string]any{"config": c, "info": info, "rows": []props.Row{}, "columns": []props.Column{}, "refs": map[string]props.Ref{}, "total": 0,
			"can_assign": hs.CanInstance(ctx, id, TypeID+".assign"), "max": MaxTasks,
			// the person may change the status of the tasks assigned to them
			// (the rows say whom a task is assigned to)
			"can_complete_assigned": hs.CanInstance(ctx, id, TypeID+".complete_assigned")}
		if info.Missing {
			return out, nil
		}
		f := ListFilter{ShowDone: q.Get("done") == "1", Mine: q.Get("mine") == "1"}
		for _, s := range h.QueryList(r, "status") {
			if s = strings.TrimSpace(s); s != "" && !slices.Contains(f.Statuses, s) && len(f.Statuses) < 20 {
				f.Statuses = append(f.Statuses, s)
			}
		}
		res, err := Query(ctx, c, id, lang, f, MaxTasks)
		if err != nil {
			return nil, err
		}
		out["rows"], out["columns"], out["refs"], out["total"] = res.Rows, res.Columns, res.Refs, res.Total
		return out, nil
	})

	// POST /elements/{id}/tasks – quick entry of a task (a page of the list's
	// category, created on behalf of the list: needs core.tasks.write;
	// assigning others needs core.tasks.assign)
	// action: core.tasks.create
	hs.Handle("POST", "/elements/{id}/tasks", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		var in NewTask
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		c, shown, err := p.load(ctx, hs, id, in.Lang)
		if err != nil {
			return nil, err
		}
		if in.Lang == "" {
			in.Lang = shown
		}
		in.Title = strings.TrimSpace(in.Title)
		if in.Title == "" || utf8.RuneCountInString(in.Title) > 250 {
			return nil, apperr.BadRequest("a task needs a title (at most 250 characters)")
		}
		cat := in.CategoryID
		if cat <= 0 {
			cat = c.CategoryID
		}
		values := map[string]any{}
		if in.Status != "" {
			values[KeyStatus] = in.Status
		}
		if in.Priority != "" {
			values[KeyPriority] = in.Priority
		}
		if in.Due != "" {
			values[KeyDue] = in.Due
		}
		if len(in.Assignees) > 0 {
			values[KeyAssignees] = in.Assignees
		}
		fields, _ := json.Marshal(map[string]any{"values": values})
		// the core checks the instance (write, scope) and every value
		// (types, required, the assign guard) as for any new page
		v, err := hs.Content.CreateElement(ctx, content.ElementInput{CategoryID: cat, Type: "core.html", Lang: in.Lang, Title: in.Title, Via: id,
			Fields: map[string]json.RawMessage{"core.properties": fields}})
		if err != nil {
			return nil, err
		}
		return h.Created{V: map[string]any{"id": v.ID, "title": v.Title, "category_id": v.CategoryID}}, nil
	})
	return nil
}

// statusRoute registers PUT /tasks/{id}/status: the status of one task,
// for who may change the task or – with core.tasks.complete_assigned of
// its list – for the people it is assigned to, who change nothing else.
func statusRoute(hs *coreplugin.Host) {
	// action: core.tasks.status
	hs.Handle("PUT", "/tasks/{id}/status", func(w http.ResponseWriter, r *http.Request) (any, error) {
		tid, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var in struct {
			Status string `json:"status"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Status == "" {
			return nil, apperr.BadRequest("a status is needed")
		}
		ctx := r.Context()
		pr := identity.From(ctx)
		if pr == nil {
			return nil, apperr.ErrUnauthorized
		}
		// the task must be readable; then: changing it at all, or being
		// one of the people it is assigned to with the permission of its list
		if _, err := hs.Content.ElementAccess(ctx, tid, acl.View); err != nil {
			return nil, err
		}
		if _, err := hs.Content.ElementAccess(ctx, tid, acl.Edit); err != nil {
			var inst int64
			var typ string
			var raw json.RawMessage
			// acl: checked above (ElementAccess); the list and the assignees of the task
			err := hs.DB.QueryRow(ctx, `SELECT o.id, o.type, v.raw FROM elements e JOIN elements o ON o.id = e.owner_instance
				LEFT JOIN plugin_prop_values v ON v.element_id = e.id AND v.key = $2 WHERE e.id = $1`, tid, KeyAssignees).Scan(&inst, &typ, &raw)
			if err != nil && err != pgx.ErrNoRows {
				return nil, err
			}
			if inst == 0 || typ != TypeID || !hs.CanInstance(ctx, inst, TypeID+".complete_assigned") || !isAssigned(raw, pr.UserID) {
				return nil, apperr.Forbidden("changing the status of this task needs the permission to change it or %q as one of the people it is assigned to", TypeID+".complete_assigned")
			}
		}
		status, _ := json.Marshal(in.Status)
		if err := props.SetValues(ctx, tid, map[string]json.RawMessage{KeyStatus: status}); err != nil {
			return nil, err
		}
		return map[string]any{"id": tid, "status": in.Status}, nil
	})
}

// isAssigned reports whether user me is among the assignees raw (a list of
// user ids or one id).
func isAssigned(raw json.RawMessage, me int64) bool {
	if me <= 0 || len(raw) == 0 {
		return false
	}
	var ids []int64
	if json.Unmarshal(raw, &ids) != nil {
		var one int64
		if json.Unmarshal(raw, &one) != nil {
			return false
		}
		ids = []int64{one}
	}
	return slices.Contains(ids, me)
}

// guardAssign enforces core.tasks.assign: a task of a list (created on its
// behalf) is given to other people, or taken from them, only by those with
// the permission "assign" of the list. Adding or removing oneself is always
// allowed to those who may change the task. Pages not belonging to a task
// list follow the permissions of their category only.
func guardAssign(ctx context.Context, elementID, categoryID int64, old, new json.RawMessage) error {
	hs := hosts.Get(ctx)
	if hs == nil {
		return nil // the plugin is off on this site: there are no task lists
	}
	pr := identity.From(ctx)
	if pr == nil {
		return apperr.ErrUnauthorized
	}
	if len(othersChanged(old, new, pr.UserID)) == 0 {
		return nil
	}
	var inst int64
	var typ string
	if elementID == 0 {
		inst = content.ViaFrom(ctx)
		if inst != 0 {
			// acl: internal – the instance was checked by requireVia
			if err := hs.DB.QueryRow(ctx, `SELECT type FROM elements WHERE id=$1`, inst).Scan(&typ); err != nil && err != pgx.ErrNoRows {
				return err
			}
		}
	} else {
		// acl: internal – the caller's rights on the element were checked before the values
		err := hs.DB.QueryRow(ctx, `SELECT o.id, o.type FROM elements e JOIN elements o ON o.id = e.owner_instance WHERE e.id=$1`, elementID).Scan(&inst, &typ)
		if err != nil && err != pgx.ErrNoRows {
			return err
		}
	}
	if inst == 0 || typ != TypeID {
		return nil
	}
	if hs.CanInstance(ctx, inst, TypeID+".assign") {
		return nil
	}
	return apperr.Forbidden("assigning tasks to other people needs the permission %q", TypeID+".assign")
}

// othersChanged returns the people other than me who are added or removed
// between the stored values old and new (lists of user ids; nil: none).
func othersChanged(old, new json.RawMessage, me int64) []int64 {
	ids := func(raw json.RawMessage) []int64 {
		var out []int64
		if len(raw) > 0 && json.Unmarshal(raw, &out) != nil {
			var one int64
			if json.Unmarshal(raw, &one) == nil {
				out = []int64{one}
			}
		}
		return out
	}
	a, b := ids(old), ids(new)
	var out []int64
	for _, x := range a {
		if x != me && !slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	for _, x := range b {
		if x != me && !slices.Contains(a, x) {
			out = append(out, x)
		}
	}
	return out
}
