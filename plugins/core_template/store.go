package core_template

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

//go:embed examples/*.json
var examplesFS embed.FS

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// ID is the plugin id; templates are "core.template/<key>".
const ID = "core.template"

// Design permission: create, copy, import and change templates.
const permDesign = "core.template.design"

// Template is a stored template (or a shipped example, read only).
type Template struct {
	ID string `json:"id"`
	// Key: the part after "core.template/" (in addresses: /templates/{key})
	Key       string            `json:"key"`
	Names     map[string]string `json:"names"`
	Design    json.RawMessage   `json:"design,omitempty"`
	BasedOn   string            `json:"based_on"`
	Version   int               `json:"version"`
	ReadOnly  bool              `json:"read_only"`
	UpdatedAt *time.Time        `json:"updated_at,omitempty"`
	UpdatedBy *int64            `json:"updated_by,omitempty"`
	DeletedAt *time.Time        `json:"deleted_at,omitempty"`
	Rights
	// May: what the caller may do with this template (filled for the API)
	May *May `json:"may,omitempty"`
}

// Rights narrow down who may change a template (edit) and who may manage it
// (its rights, the trash, its own CSS). Empty lists: everybody with
// core.template.design; an empty manage list: those who may edit. On their
// own they never give anything: core.template.design is always needed.
type Rights struct {
	EditSubjects   []acl.Subject `json:"edit_subjects"`
	ManageSubjects []acl.Subject `json:"manage_subjects"`
}

// May is what the caller may do with a template.
type May struct {
	Edit   bool `json:"edit"`
	Manage bool `json:"manage"`
}

// may reports what p may do with a stored template with these rights
// (administrators always may: acl.MatchesAny).
func (r Rights) may(p *identity.Principal) May {
	if !perm.HasP(p, permDesign) {
		return May{}
	}
	edit := len(r.EditSubjects) == 0 && len(r.ManageSubjects) == 0 || acl.MatchesAny(append(slices.Clone(r.EditSubjects), r.ManageSubjects...), p)
	manage := edit
	if len(r.ManageSubjects) > 0 {
		manage = acl.MatchesAny(r.ManageSubjects, p)
	}
	return May{Edit: edit, Manage: manage}
}

// lockRights locks the row of a stored template (for the rest of tx) and
// checks that the caller may do what is needed: the rights are checked
// in the same transaction as the change, so a change of rights in between
// cannot be missed.
func lockRights(ctx context.Context, tx pgx.Tx, id int64, manage bool) (Rights, error) {
	var r Rights
	err := tx.QueryRow(ctx, `SELECT edit_subjects, manage_subjects FROM plugin_templates WHERE id=$1 FOR UPDATE`, id).Scan(&r.EditSubjects, &r.ManageSubjects)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, apperr.NotFound("template")
	}
	if err != nil {
		return r, err
	}
	m := r.may(identity.From(ctx))
	if manage && !m.Manage {
		return r, apperr.Forbidden("managing this template (its rights, the trash, its own CSS) is limited to certain people")
	}
	if !m.Edit {
		return r, apperr.Forbidden("changing this template is limited to certain people")
	}
	return r, nil
}

// checkSubjects checks a list of people, groups and roles for the rights of
// a template (guests and "everybody" make no sense: designers are signed in).
func checkSubjects(list []acl.Subject) ([]acl.Subject, error) {
	if len(list) > 100 {
		return nil, apperr.BadRequest("at most 100 people, groups and roles")
	}
	out := []acl.Subject{}
	for _, x := range list {
		if !x.Valid() || x.Type == "guest" {
			return nil, apperr.BadRequest("invalid subject %q (people, groups, roles or all signed-in people)", x.Type)
		}
		if !slices.ContainsFunc(out, func(y acl.Subject) bool {
			return y.Type == x.Type && (y.ID == nil) == (x.ID == nil) && (y.ID == nil || *y.ID == *x.ID)
		}) {
			out = append(out, x)
		}
	}
	return out, nil
}

// examples are the shipped templates of data (read only, to copy).
var examples = func() []Template {
	names := map[string]map[string]string{
		"wiki": {"en": "Wiki (data)", "de": "Wiki (Daten)"},
		"cms":  {"en": "Website modern (data)", "de": "Website modern (Daten)"},
		// an intranet of a university or school: a menu bar in the main
		// colour below the header, headings as bars, the pages of an area
		// beside the content (decision of the project owner, 10.12.2026)
		"university": {"en": "Wiki / University", "de": "Wiki / Hochschule"},
	}
	out := []Template{}
	for _, k := range []string{"wiki", "cms", "university"} {
		raw, err := examplesFS.ReadFile("examples/" + k + ".json")
		if err != nil {
			panic(err)
		}
		d, err := ParseDesign(raw)
		if err != nil {
			panic("core_template: example " + k + ": " + err.Error())
		}
		norm, _ := json.Marshal(d)
		out = append(out, Template{ID: ID + "/example-" + k, Key: "example-" + k, Names: names[k], Design: norm, Version: 1, ReadOnly: true})
	}
	return out
}()

var nameLangRe = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{2,8})?$`)

func cleanNames(in map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for l, v := range in {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !nameLangRe.MatchString(l) || utf8.RuneCountInString(v) > limits.NameMax || strings.ContainsAny(v, "<>") {
			return nil, apperr.BadRequest("a name is plain text of 1 to %d characters per language", limits.NameMax)
		}
		out[l] = v
	}
	if len(out) == 0 {
		return nil, apperr.BadRequest("the template needs a name")
	}
	return out, nil
}

// keyOf reads the key of a template id or path value: a number (stored) or
// example-… (shipped).
func keyOf(s string) (int64, string, error) {
	s = strings.TrimPrefix(s, ID+"/")
	if strings.HasPrefix(s, "example-") {
		for _, e := range examples {
			if e.ID == ID+"/"+s {
				return 0, s, nil
			}
		}
		return 0, "", apperr.NotFound("template")
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, "", apperr.NotFound("template")
	}
	return n, "", nil
}

func (p *Plugin) get(ctx context.Context, key string, withDeleted bool) (*Template, error) {
	n, ex, err := keyOf(key)
	if err != nil {
		return nil, err
	}
	if ex != "" {
		for _, e := range examples {
			if e.ID == ID+"/"+ex {
				c := e
				return &c, nil
			}
		}
	}
	var t Template
	var id int64
	err = p.host.DB.QueryRow(ctx, `SELECT id, names, design, based_on, version, updated_at, updated_by, deleted_at, edit_subjects, manage_subjects FROM plugin_templates WHERE id=$1`, n).
		Scan(&id, &t.Names, &t.Design, &t.BasedOn, &t.Version, &t.UpdatedAt, &t.UpdatedBy, &t.DeletedAt, &t.EditSubjects, &t.ManageSubjects)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && t.DeletedAt != nil && !withDeleted) {
		return nil, apperr.NotFound("template")
	}
	if err != nil {
		return nil, err
	}
	t.ID, t.Key = fmt.Sprintf("%s/%d", ID, id), strconv.FormatInt(id, 10)
	m := t.may(identity.From(ctx))
	t.May = &m
	return &t, nil
}

// list returns the shipped examples and the stored templates (without
// their design; the trash only with withDeleted).
func (p *Plugin) list(ctx context.Context, deleted bool) ([]Template, error) {
	out := []Template{}
	if !deleted {
		for _, e := range examples {
			c := e
			c.Design = nil
			out = append(out, c)
		}
	}
	rows, err := p.host.DB.Query(ctx, `SELECT id, names, based_on, version, updated_at, updated_by, deleted_at, edit_subjects, manage_subjects FROM plugin_templates
		WHERE (deleted_at IS NOT NULL) = $1 ORDER BY id`, deleted)
	if err != nil {
		return nil, err
	}
	stored, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Template, error) {
		var t Template
		var id int64
		err := r.Scan(&id, &t.Names, &t.BasedOn, &t.Version, &t.UpdatedAt, &t.UpdatedBy, &t.DeletedAt, &t.EditSubjects, &t.ManageSubjects)
		t.ID, t.Key = fmt.Sprintf("%s/%d", ID, id), strconv.FormatInt(id, 10)
		m := t.may(identity.From(ctx))
		t.May = &m
		return t, err
	})
	if err != nil {
		return nil, err
	}
	return append(out, stored...), nil
}

func (p *Plugin) cssAllowed() bool { return p.host.Config.Get().UI.CustomCSS }

// withoutCSS removes the own CSS from a stored design.
func withoutCSS(raw json.RawMessage) json.RawMessage {
	var m map[string]json.RawMessage
	if json.Unmarshal(raw, &m) != nil || m["css"] == nil {
		return raw
	}
	delete(m, "css")
	out, err := json.Marshal(m)
	if err != nil {
		return raw
	}
	return out
}

// designs are the templates that can be used, with their designs (for
// rendering pages: no names of people, nothing from the trash).
func (p *Plugin) designs(ctx context.Context) ([]Template, error) {
	out := slices.Clone(examples)
	rows, err := p.host.DB.Query(ctx, `SELECT id, names, design, version FROM plugin_templates WHERE deleted_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	stored, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Template, error) {
		var t Template
		var id int64
		err := r.Scan(&id, &t.Names, &t.Design, &t.Version)
		t.ID, t.Key = fmt.Sprintf("%s/%d", ID, id), strconv.FormatInt(id, 10)
		return t, err
	})
	if err != nil {
		return nil, err
	}
	out = append(out, stored...)
	// own CSS applies only while the administration allows it
	if !p.cssAllowed() {
		for i := range out {
			out[i].Design = withoutCSS(out[i].Design)
		}
	}
	return out, nil
}

// HasTemplate implements content.TemplateSource.
func (p *Plugin) HasTemplate(ctx context.Context, id string) bool {
	if !strings.HasPrefix(id, ID+"/") {
		return false
	}
	_, err := p.get(ctx, id, false)
	return err == nil
}

// Templates implements content.TemplateSource.
func (p *Plugin) Templates(ctx context.Context) []content.TemplateName {
	ts, err := p.designs(ctx)
	if err != nil {
		return nil
	}
	lang := p.host.Config.Get().I18n.DefaultLanguage
	out := []content.TemplateName{}
	for _, t := range ts {
		name := t.Names[lang]
		if name == "" {
			for _, v := range t.Names {
				name = v
				break
			}
		}
		out = append(out, content.TemplateName{ID: t.ID, Name: name, Names: t.Names, ColorScheme: schemeOf(t.Design)})
	}
	return out
}

// ColorScheme implements content.TemplateSource.
func (p *Plugin) ColorScheme(ctx context.Context, id string) string {
	if !strings.HasPrefix(id, ID+"/") {
		return ""
	}
	t, err := p.get(ctx, id, false)
	if err != nil {
		return ""
	}
	return schemeOf(t.Design)
}

// schemeOf is the default scheme of a stored design ("" = light only).
func schemeOf(raw json.RawMessage) string {
	var d Design
	if json.Unmarshal(raw, &d) != nil {
		return ""
	}
	return d.Scheme()
}

// usedBy names where a template is used (site or categories): a template
// in use cannot go to the trash.
func (p *Plugin) usedBy(ctx context.Context, id string) ([]string, error) {
	var out []string
	if p.host.Config.Get().UI.Template == id {
		out = append(out, "site")
	}
	// acl: only counts (the names of the categories are not shown)
	var n int
	if err := p.host.DB.QueryRow(ctx, `SELECT count(*) FROM categories WHERE template = $1 AND deleted_at IS NULL`, id).Scan(&n); err != nil {
		return nil, err
	}
	if n > 0 {
		out = append(out, fmt.Sprintf("%d categories", n))
	}
	return out, nil
}

type input struct {
	Names   map[string]string `json:"names"`
	Design  json.RawMessage   `json:"design"`
	CopyOf  string            `json:"copy_of"`
	Version int               `json:"version"`
}

// checked parses and checks a design and returns it in its normal form.
func (p *Plugin) checked(ctx context.Context, raw json.RawMessage) (json.RawMessage, error) {
	d, err := ParseDesign(raw)
	if err != nil {
		return nil, err
	}
	if err := requireCSSAllowed(d, p.cssAllowed()); err != nil {
		return nil, err
	}
	if err := p.checkLogo(ctx, d); err != nil {
		return nil, err
	}
	if ps, err := p.fontProblems(ctx, d); err != nil {
		return nil, err
	} else if len(ps) > 0 {
		return nil, apperr.BadRequest("%s: %s", ps[0].Where, ps[0].Text)
	}
	return json.Marshal(d)
}

func (p *Plugin) create(ctx context.Context, in input) (*Template, error) {
	names, err := cleanNames(in.Names)
	if err != nil {
		return nil, err
	}
	design, based := in.Design, ""
	// a copy takes the effective values of the settings of its original as
	// its defaults, and keeps the logos that are no token as its settings
	var keep map[string]any
	if in.CopyOf != "" {
		src, err := p.get(ctx, in.CopyOf, false)
		if err != nil {
			return nil, err
		}
		design, based = src.Design, src.ID
		if design, keep, err = p.copySettings(src.ID, design); err != nil {
			return nil, err
		}
	}
	if len(design) == 0 {
		return nil, apperr.BadRequest("a template needs a design or a template to copy (copy_of)")
	}
	norm, err := p.checked(ctx, design)
	if err != nil {
		return nil, err
	}
	me := identity.From(ctx).ID()
	var id int64
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var n int64
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM plugin_templates`).Scan(&n); err != nil {
			return err
		}
		if max := p.host.Limit("core.template.count"); n >= max {
			return apperr.BadRequest("at most %d templates (expert setting core.template.count); empty the trash or raise it", max)
		}
		if err := tx.QueryRow(ctx, `INSERT INTO plugin_templates(names, design, based_on, created_by, updated_by) VALUES ($1, $2, $3, $4, $4) RETURNING id`,
			names, norm, based, me).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_template_versions(template_id, version, names, design, author) VALUES ($1, 1, $2, $3, $4)`, id, names, norm, me); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "core.template.create", "template", id, nil, map[string]any{"names": names, "based_on": based})
	})
	if err != nil {
		return nil, err
	}
	if len(keep) > 0 {
		if err := p.setStoredSettings(fmt.Sprintf("%s/%d", ID, id), keep); err != nil {
			return nil, err
		}
	}
	return p.get(ctx, strconv.FormatInt(id, 10), false)
}

func (p *Plugin) update(ctx context.Context, key string, in input) (*Template, error) {
	cur, err := p.get(ctx, key, false)
	if err != nil {
		return nil, err
	}
	if cur.ReadOnly {
		return nil, apperr.Forbidden("the shipped templates cannot be changed; copy one")
	}
	if in.Version != cur.Version {
		return nil, apperr.Conflict("the template was changed meanwhile (version %d, you edited %d); load it again", cur.Version, in.Version)
	}
	names := cur.Names
	if in.Names != nil {
		if names, err = cleanNames(in.Names); err != nil {
			return nil, err
		}
	}
	design := cur.Design
	if len(in.Design) > 0 {
		if design, err = p.checked(ctx, in.Design); err != nil {
			return nil, err
		}
	}
	n, _, _ := keyOf(key)
	me := identity.From(ctx).ID()
	keep := p.host.Limit("core.template.versions")
	// own CSS is managed: changing it needs manage on the template
	cssChanged := cssOf(design) != cssOf(cur.Design)
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		if _, err := lockRights(ctx, tx, n, cssChanged); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE plugin_templates SET names=$2, design=$3, version=version+1, updated_by=$4, updated_at=now() WHERE id=$1 AND version=$5 AND deleted_at IS NULL`,
			n, names, design, me, cur.Version)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("the template was changed meanwhile; load it again")
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_template_versions(template_id, version, names, design, author) VALUES ($1, $2, $3, $4, $5)`,
			n, cur.Version+1, names, design, me); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM plugin_template_versions WHERE template_id=$1 AND version <= $2`, n, int64(cur.Version+1)-keep); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "core.template.update", "template", n, map[string]any{"version": cur.Version}, map[string]any{"version": cur.Version + 1, "names": names})
	})
	if err != nil {
		return nil, err
	}
	return p.get(ctx, key, false)
}

// subjectNames returns the names of the people in the rights of a template
// ("user:ID" → name), for the form of the rights.
func (p *Plugin) subjectNames(ctx context.Context, r Rights) (map[string]string, error) {
	ids := []int64{}
	for _, x := range append(slices.Clone(r.EditSubjects), r.ManageSubjects...) {
		if x.Type == "user" && x.ID != nil {
			ids = append(ids, *x.ID)
		}
	}
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := p.host.DB.Query(ctx, `SELECT id, COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[fmt.Sprintf("user:%d", id)] = n
	}
	return out, rows.Err()
}

// cssOf returns the own CSS of a design in normal form ("" if none).
func cssOf(raw json.RawMessage) string {
	var d struct {
		CSS string `json:"css"`
	}
	_ = json.Unmarshal(raw, &d) // a stored or checked design always parses
	return d.CSS
}

// setRights changes who may change and manage a stored template.
func (p *Plugin) setRights(ctx context.Context, key string, in Rights) (*Template, error) {
	cur, err := p.get(ctx, key, true)
	if err != nil {
		return nil, err
	}
	if cur.ReadOnly {
		return nil, apperr.Forbidden("the shipped templates have no rights of their own; copy one")
	}
	edit, err := checkSubjects(in.EditSubjects)
	if err != nil {
		return nil, err
	}
	manage, err := checkSubjects(in.ManageSubjects)
	if err != nil {
		return nil, err
	}
	next := Rights{EditSubjects: edit, ManageSubjects: manage}
	// nobody locks themselves out (administrators always manage)
	if !next.may(identity.From(ctx)).Manage {
		return nil, apperr.BadRequest("with these rights you could no longer manage the template; add yourself (or a group of yours) to those who manage it")
	}
	n, _, _ := keyOf(key)
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		before, err := lockRights(ctx, tx, n, true)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_templates SET edit_subjects=$2, manage_subjects=$3, updated_by=$4, updated_at=now() WHERE id=$1`,
			n, edit, manage, identity.From(ctx).ID()); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "core.template.rights", "template", n, before, next)
	})
	if err != nil {
		return nil, err
	}
	return p.get(ctx, key, true)
}

// Setup registers the template source and the API.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("authors", "plugin_templates.created_by", "plugin_templates.updated_by", "plugin_template_fonts.created_by", "plugin_template_versions.author")
	p.host = host
	host.Content.AddTemplateSource(ID, p)
	// the logo of a design is an uploaded file: the storage clean-up keeps
	// it while a template or one of its versions refers to it
	if host.Files != nil {
		host.Files.AddReference("plugin_templates", "design")
		host.Files.AddReference("plugin_template_versions", "design")
	}
	p.setupFonts(host)
	design := func(r *http.Request) error { return perm.Require(r.Context(), permDesign) }

	// GET /designs → the templates that can be used, with their designs (the
	// wiki builds its pages from them; public like the CSS of a template)
	// action: core.template.designs
	host.Handle("GET", "/designs", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return p.designs(r.Context())
	})
	// GET /limits → the limits of templates (the same file the server checks with)
	// action: core.template.limits
	host.Handle("GET", "/limits", func(w http.ResponseWriter, r *http.Request) (any, error) {
		return json.RawMessage(limitsJSON), nil
	})
	// GET /templates?deleted=1 → the templates (shipped and stored; the trash)
	// action: core.template.list
	host.Handle("GET", "/templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		return p.list(r.Context(), r.URL.Query().Get("deleted") == "1")
	})
	// GET /templates/{key} → one template with its design and where it is used
	// action: core.template.get
	host.Handle("GET", "/templates/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		t, err := p.get(r.Context(), r.PathValue("key"), true)
		if err != nil {
			return nil, err
		}
		used, err := p.usedBy(r.Context(), t.ID)
		if err != nil {
			return nil, err
		}
		names, err := p.subjectNames(r.Context(), t.Rights)
		if err != nil {
			return nil, err
		}
		return map[string]any{"template": t, "used_by": nonNil(used), "subject_names": names}, nil
	})
	// POST /check {design} → the problems of a design (empty: it can be saved)
	// action: core.template.check
	host.Handle("POST", "/check", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		var in struct {
			Design json.RawMessage `json:"design"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if len(in.Design) > limits.MaxBytes {
			return nil, apperr.BadRequest("a template has at most %d bytes", limits.MaxBytes)
		}
		dec := json.NewDecoder(strings.NewReader(string(in.Design)))
		dec.DisallowUnknownFields()
		var d Design
		if err := dec.Decode(&d); err != nil {
			return map[string]any{"problems": []Problem{{Where: "design", Text: err.Error()}}}, nil
		}
		d.normalize()
		ps := d.Problems()
		if d.CSS != "" && !p.cssAllowed() {
			ps = append(ps, Problem{Where: "css", Text: "own CSS is switched off (setting ui.custom_css)"})
		}
		fps, err := p.fontProblems(r.Context(), &d)
		if err != nil {
			return nil, err
		}
		ps = append(ps, fps...)
		if ps == nil {
			ps = []Problem{}
		}
		return map[string]any{"problems": ps}, nil
	})
	// POST /templates {names, design | copy_of} → a new template
	// action: core.template.create
	host.Handle("POST", "/templates", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		var in input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		t, err := p.create(r.Context(), in)
		if err != nil {
			return nil, err
		}
		return h.Created{V: t}, nil
	})
	// PUT /templates/{key} {names, design, version} → a new version
	// action: core.template.update
	host.Handle("PUT", "/templates/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		var in input
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return p.update(r.Context(), r.PathValue("key"), in)
	})
	// DELETE /templates/{key} → to the trash (not while in use);
	// ?purge=1 removes a template in the trash for good
	// action: core.template.delete
	host.Handle("DELETE", "/templates/{key}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		ctx := r.Context()
		t, err := p.get(ctx, r.PathValue("key"), true)
		if err != nil {
			return nil, err
		}
		if t.ReadOnly {
			return nil, apperr.Forbidden("the shipped templates cannot be deleted")
		}
		n, _, _ := keyOf(t.ID)
		if r.URL.Query().Get("purge") == "1" {
			if t.DeletedAt == nil {
				return nil, apperr.BadRequest("only a template in the trash can be removed for good")
			}
			err := pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
				if _, err := lockRights(ctx, tx, n, true); err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, `DELETE FROM plugin_templates WHERE id=$1`, n); err != nil {
					return err
				}
				// its default placements and all placements made for it go with it
				if _, err := tx.Exec(ctx, `DELETE FROM placements WHERE (level='template' AND target=$1) OR template=$1`, t.ID); err != nil {
					return err
				}
				return audit.Log(ctx, tx, "core.template.purge", "template", n, map[string]any{"names": t.Names}, nil)
			})
			if err != nil {
				return nil, err
			}
			// its settings go too (they would only keep their files)
			if err := p.setStoredSettings(t.ID, nil); err != nil {
				return nil, err
			}
			w.WriteHeader(http.StatusNoContent)
			return nil, nil
		}
		if t.DeletedAt != nil {
			return nil, apperr.NotFound("template")
		}
		used, err := p.usedBy(ctx, t.ID)
		if err != nil {
			return nil, err
		}
		if len(used) > 0 {
			return nil, apperr.Conflict("the template is in use (%s); choose another one there first", strings.Join(used, ", "))
		}
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := lockRights(ctx, tx, n, true); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE plugin_templates SET deleted_at=now() WHERE id=$1`, n); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "core.template.delete", "template", n, map[string]any{"names": t.Names}, nil)
		})
		if err != nil {
			return nil, err
		}
		w.WriteHeader(http.StatusNoContent)
		return nil, nil
	})
	// POST /templates/{key}/restore → back from the trash
	// action: core.template.restore
	host.Handle("POST", "/templates/{key}/restore", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		ctx := r.Context()
		t, err := p.get(ctx, r.PathValue("key"), true)
		if err != nil {
			return nil, err
		}
		if t.DeletedAt == nil {
			return nil, apperr.BadRequest("the template is not in the trash")
		}
		n, _, _ := keyOf(t.ID)
		err = pgx.BeginFunc(ctx, host.DB, func(tx pgx.Tx) error {
			if _, err := lockRights(ctx, tx, n, true); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE plugin_templates SET deleted_at=NULL WHERE id=$1`, n); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "core.template.restore", "template", n, nil, map[string]any{"names": t.Names})
		})
		if err != nil {
			return nil, err
		}
		return p.get(ctx, t.ID, false)
	})
	// PUT /templates/{key}/rights {edit_subjects, manage_subjects} → who may
	// change and manage this template (empty lists: all designers)
	// action: core.template.rights
	host.Handle("PUT", "/templates/{key}/rights", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		var in Rights
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		return p.setRights(r.Context(), r.PathValue("key"), in)
	})
	// GET /templates/{key}/versions → the saved versions (newest first)
	// action: core.template.versions
	host.Handle("GET", "/templates/{key}/versions", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		ctx := r.Context()
		t, err := p.get(ctx, r.PathValue("key"), true)
		if err != nil {
			return nil, err
		}
		type ver struct {
			Version   int               `json:"version"`
			Names     map[string]string `json:"names"`
			Design    json.RawMessage   `json:"design"`
			Author    *int64            `json:"author"`
			CreatedAt time.Time         `json:"created_at"`
		}
		if t.ReadOnly {
			return []ver{{Version: 1, Names: t.Names, Design: t.Design}}, nil
		}
		n, _, _ := keyOf(t.ID)
		rows, err := host.DB.Query(ctx, `SELECT version, names, design, author, created_at FROM plugin_template_versions WHERE template_id=$1 ORDER BY version DESC LIMIT 500`, n)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, pgx.RowToStructByPos[ver])
	})
	// GET /templates/{key}/export → the template as a file (names and design)
	// action: core.template.export
	host.Handle("GET", "/templates/{key}/export", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		t, err := p.get(r.Context(), r.PathValue("key"), false)
		if err != nil {
			return nil, err
		}
		w.Header().Set("Content-Disposition", `attachment; filename="template.json"`)
		return map[string]any{"format": "ewiki-template", "version": 1, "names": t.Names, "design": t.Design}, nil
	})
	// POST /templates/import {format, version, names, design} → a new template
	// action: core.template.import
	host.Handle("POST", "/templates/import", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := design(r); err != nil {
			return nil, err
		}
		var in struct {
			Format  string            `json:"format"`
			Version int               `json:"version"`
			Names   map[string]string `json:"names"`
			Design  json.RawMessage   `json:"design"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Format != "ewiki-template" || in.Version != 1 {
			return nil, apperr.BadRequest("not a template file of Enterprise Wiki (format ewiki-template, version 1)")
		}
		t, err := p.create(r.Context(), input{Names: in.Names, Design: in.Design})
		if err != nil {
			return nil, err
		}
		return h.Created{V: t}, nil
	})
	return nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}
