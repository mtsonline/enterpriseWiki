// Package core_tasks provides the element type "Tasks" (core.tasks): a task
// list over a category (optionally with its subcategories). Each task is a
// normal page of the category with the properties task_status,
// task_priority, task_start, task_due and task_assignees; the list brings
// their definitions when it is created. The list shows the tasks as a list
// (by due date, filtered by status or "only mine") or as a board by status;
// people with the instance permissions add tasks quickly, mark them done
// and move them between statuses without dragging.
package core_tasks

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"html"
	"io/fs"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/catlist"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	props "github.com/mtsonline/enterprisewiki/plugins/core_properties"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

// TypeID is the element type.
const TypeID = "core.tasks"

// Keys of the task properties.
const (
	KeyStatus    = "task_status"
	KeyPriority  = "task_priority"
	KeyStart     = "task_start"
	KeyDue       = "task_due"
	KeyAssignees = "task_assignees"
)

// StatusDone is the status of a finished task ("done with one click").
const StatusDone = "done"

// Plugin is the task list plugin.
type Plugin struct{ host *coreplugin.Host }

func init() { coreplugin.Register(&Plugin{}) }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// Config is the body of a task list.
type Config struct {
	catlist.Source
	View     string `json:"view"`      // list | board
	ShowDone bool   `json:"show_done"` // the list also shows finished tasks
}

func decode(raw []byte) (*Config, error) {
	c := &Config{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid task list settings: %v", err)
	}
	if err := c.Check(); err != nil {
		return nil, err
	}
	if c.View != "board" {
		c.View = "list"
	}
	c.Feed = false // a task list has no feed
	return c, nil
}

// Type implements content.ElementType.
type Type struct{}

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// ListsElements implements content.Listing (left out of lists of several sources).
func (Type) ListsElements() bool { return true }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string { return map[string]string{"en": "Tasks", "de": "Aufgaben"} }

// EmptyBody implements content.ElementType. category_id 0 is completed when
// saving (an existing or a new category).
func (Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"category_id":0,"recursive":true,"intro":{"format":"markdown","source":""},"view":"list","show_done":false}`)
}

// InstanceScope implements content.InstanceScoper: tasks are pages in the
// category of the list.
func (Type) InstanceScope(ctx context.Context, s *content.Service, id int64) (*content.InstanceScope, error) {
	return catlist.InstanceScope(ctx, s, id, TypeID)
}

// Normalize implements content.ElementType.
func (Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decode(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Text implements content.ElementType (the intro is searchable).
func (Type) Text(raw json.RawMessage) string {
	var c Config
	_ = json.Unmarshal(raw, &c)
	return c.Intro.Source
}

// Prepare implements content.Preparer: without a chosen category a new one
// (named like the list) is created; the category gets the definitions of
// the task properties unless they already apply there. Defining them needs
// the same rights as defining properties by hand
// (core.properties.define in the category, or core.properties.admin).
func (Type) Prepare(ctx context.Context, svc *content.Service, categoryID int64, lang, title string, body json.RawMessage) (json.RawMessage, error) {
	out, err := catlist.PrepareSource(ctx, svc, categoryID, lang, title, body)
	if err != nil {
		return nil, err
	}
	var src struct {
		CategoryID int64 `json:"category_id"`
	}
	if json.Unmarshal(out, &src) != nil || src.CategoryID <= 0 {
		return out, nil // Normalize reports the error
	}
	if err := svc.Require(ctx, src.CategoryID, acl.View); err != nil {
		return nil, err
	}
	if err := props.EnsureDefs(ctx, src.CategoryID, Defs()); err != nil {
		return nil, err
	}
	return out, nil
}

func lm(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

// Statuses are the default choices of task_status (the order of the board).
var Statuses = []props.Choice{
	{Value: "open", Labels: lm("Open", "Offen"), Color: "grey"},
	{Value: "in_progress", Labels: lm("In progress", "In Arbeit"), Color: "blue"},
	{Value: "waiting", Labels: lm("Waiting", "Wartet"), Color: "yellow"},
	{Value: StatusDone, Labels: lm("Done", "Erledigt"), Color: "green"},
}

// Defs are the definitions a task list brings into its category.
func Defs() []props.Def {
	pages := []string{"core.html"}
	group := "task"
	return []props.Def{
		{Key: KeyStatus, Labels: lm("Status", "Status"), Type: "status", Options: props.Options{Choices: Statuses},
			Default: json.RawMessage(`"open"`), ElementTypes: pages, Group: group, Position: 1, ShowOnPage: true},
		{Key: KeyPriority, Labels: lm("Priority", "Priorität"), Type: "select", Options: props.Options{Choices: []props.Choice{
			{Value: "low", Labels: lm("Low", "Niedrig")}, {Value: "normal", Labels: lm("Normal", "Normal")},
			{Value: "high", Labels: lm("High", "Hoch")}, {Value: "urgent", Labels: lm("Urgent", "Dringend")}}},
			ElementTypes: pages, Group: group, Position: 2, ShowOnPage: true},
		{Key: KeyStart, Labels: lm("Start", "Beginn"), Type: "date", ElementTypes: pages, Group: group, Position: 3, ShowOnPage: true},
		{Key: KeyDue, Labels: lm("Due", "Fällig"), Type: "date", ElementTypes: pages, Group: group, Position: 4, ShowOnPage: true},
		{Key: KeyAssignees, Labels: lm("Assigned to", "Zuständig"), Type: "user", Options: props.Options{Multiple: true},
			ElementTypes: pages, Group: group, Position: 5, ShowOnPage: true},
	}
}

var msgs = map[string]map[string]string{
	"en": {"empty": "No open tasks.", "missing": "The category of this task list no longer exists or you may not see it.",
		"task": "Task", "status": "Status", "due": "Due", "assignees": "Assigned to", "more": "More tasks"},
	"de": {"empty": "Keine offenen Aufgaben.", "missing": "Die Kategorie dieser Aufgabenliste existiert nicht mehr oder ist für Sie nicht sichtbar.",
		"task": "Aufgabe", "status": "Status", "due": "Fällig", "assignees": "Zuständig", "more": "Weitere Aufgaben"},
}

func msg(lang, key string) string {
	if m, ok := msgs[lang]; ok {
		return m[key]
	}
	return msgs["en"][key]
}

// Render implements content.ElementType: the intro and a table of the
// open tasks (with the rights of the reader; works without JavaScript);
// the widget adds the views, filters and quick entry.
func (Type) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	c, err := decode(raw)
	if err != nil {
		return "", err
	}
	esc := html.EscapeString
	var b strings.Builder
	fmt.Fprintf(&b, `<div class="ewt" data-ew-widget="core.tasks" data-element="%d">`, rc.ElementID)
	if intro := c.IntroHTML(); intro != "" {
		b.WriteString(`<div class="ewt-intro">` + intro + `</div>`)
	}
	if _, err := rc.Service.Scope(ctx, c.CategoryID, c.Recursive); err != nil {
		b.WriteString(`<p class="ewt-missing" role="note">` + esc(msg(rc.Lang, "missing")) + `</p></div>`)
		return b.String(), nil
	}
	res, err := Query(ctx, c, rc.ElementID, rc.Lang, ListFilter{}, 50)
	if err != nil {
		return "", err
	}
	b.WriteString(`<div class="ewt-fallback">`)
	if len(res.Rows) == 0 {
		b.WriteString(`<p class="ewt-empty">` + esc(msg(rc.Lang, "empty")) + `</p>`)
	} else {
		fmt.Fprintf(&b, `<table class="ew-table ewt-table"><thead><tr><th scope="col">%s</th><th scope="col">%s</th><th scope="col">%s</th></tr></thead><tbody>`,
			esc(msg(rc.Lang, "task")), esc(msg(rc.Lang, "status")), esc(msg(rc.Lang, "due")))
		labels := statusLabels(res, rc.Lang)
		for _, r := range res.Rows {
			var st, due string
			_ = json.Unmarshal(r.Values[KeyStatus], &st)
			_ = json.Unmarshal(r.Values[KeyDue], &due)
			if l, ok := labels[st]; ok {
				st = l
			}
			fmt.Fprintf(&b, `<tr><td><a href="/e/%d">%s</a></td><td>%s</td><td>%s</td></tr>`, r.ID, esc(r.Title), esc(st), esc(fmtDate(due, rc.Lang)))
		}
		b.WriteString(`</tbody></table>`)
		if res.Total > len(res.Rows) {
			fmt.Fprintf(&b, `<p><a href="/c/%d">%s</a></p>`, c.CategoryID, esc(msg(rc.Lang, "more")))
		}
	}
	b.WriteString(`</div></div>`)
	return b.String(), nil
}

// statusLabels maps the values of task_status to their labels in lang.
func statusLabels(res *props.Result, lang string) map[string]string {
	out := map[string]string{}
	for _, col := range res.Columns {
		if col.Key != KeyStatus || col.Options == nil {
			continue
		}
		for _, ch := range col.Options.Choices {
			l := ch.Labels[lang]
			if l == "" {
				l = ch.Labels["en"]
			}
			if l == "" {
				l = ch.Value
			}
			out[ch.Value] = l
		}
	}
	return out
}

func fmtDate(s, lang string) string {
	d, err := time.Parse("2006-01-02", s)
	if err != nil {
		return s
	}
	if lang == "de" {
		return d.Format("02.01.2006")
	}
	return d.Format("Jan 2, 2006")
}
