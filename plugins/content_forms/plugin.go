// Package content_forms provides the element type "Form" (content.forms):
// web forms with all usual fields, conditions, checks and uploads, laid out
// as an accessible grid or placed freely. Everyone who may see the form may
// submit it; the submissions are stored (property database, e-mail,
// workflow and webhook as further targets) and are seen by the creator of
// the form and by persons with "See submissions".
//
// Security: values are checked on the server (types, lengths, patterns,
// options, conditions), uploads by content (type, Office macros, active PDF
// content, optional virus scanner), a signed token with a minimum age and a
// hidden field keep bots out, and submissions are limited per address and
// account. What happens with a submission is done with the rights of the
// person who saved the form's current version (whose rights saving checked
// for every target), checked again at that moment.
package content_forms

import (
	"context"
	"embed"
	"encoding/json"
	"html"
	"io/fs"
	"slices"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

//go:embed plugin.json
var manifest []byte

//go:embed locales/*.json
var locales embed.FS

//go:embed migrations/*.sql
var migrations embed.FS

// TypeID is the element type.
const TypeID = "content.forms"

const (
	permCreate = "content.forms.create"
	// permManage: change and delete the form (instance permission; the
	// creator gets it as a rule of the form, managers of the category have it)
	permManage      = "content.forms.manage"
	permSubmissions = "content.forms.submissions"
	// permSubmissionsExport exports submissions as CSV and Excel.
	permSubmissionsExport = "content.forms.submissions_export"
	// permSubmissionsDelete deletes submissions.
	permSubmissionsDelete = "content.forms.submissions_delete"
	permExternal          = "content.forms.external"
)

// Plugin is the forms plugin (one instance per site).
type Plugin struct {
	host    *coreplugin.Host
	limiter *limiter
}

func init() { coreplugin.Register(&Plugin{}) }

// NewInstance implements coreplugin.Factory (one plugin per site).
func (p *Plugin) NewInstance() coreplugin.Plugin { return &Plugin{} }

// Manifest implements coreplugin.Plugin.
func (p *Plugin) Manifest() coreplugin.Manifest { return coreplugin.ParseManifest(manifest) }

// Migrations implements coreplugin.MigrationsPlugin.
func (p *Plugin) Migrations() fs.FS { s, _ := fs.Sub(migrations, "migrations"); return s }

// Locales implements coreplugin.LocalesPlugin.
func (p *Plugin) Locales() fs.FS { s, _ := fs.Sub(locales, "locales"); return s }

// hosts of the apps (the element type is registered once per process)
var hosts coreplugin.PerSite[*coreplugin.Host]

func hostOf(ctx context.Context) *coreplugin.Host { return hosts.Get(ctx) }

// Setup implements coreplugin.SetupPlugin.
func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterPersonalData("submissions", "plugin_form_submissions.user_id:own", "plugin_form_submissions.author:name")
	p.host = host
	p.limiter = newLimiter()
	hosts.Set(host, host)
	host.RegisterElementType(Type{})
	host.RegisterMacro(resultsMacro{p})
	host.Files.AddReference("plugin_form_submissions", "files")
	if host.Library != nil {
		host.Library.RegisterSource(p.fileSource())
	}
	host.RegisterWorker("deliver", 30*time.Second, p.deliver)
	host.RegisterWorker("retention", time.Hour, p.retention)
	p.routes()
	return nil
}

// ---------------------------------------------------------------- element type

// Type is the element type "Form".
type Type struct{}

// TypeID implements content.ElementType.
func (Type) TypeID() string { return TypeID }

// Labels implements content.ElementType.
func (Type) Labels() map[string]string { return map[string]string{"en": "Form", "de": "Formular"} }

// EmptyBody implements content.ElementType.
func (Type) EmptyBody() json.RawMessage {
	return json.RawMessage(`{"intro":"","layout":"grid","fields":[{"id":"name","type":"text","label":"Name","required":true,"autocomplete":"name","width":6},{"id":"email","type":"email","label":"E-mail","required":true,"autocomplete":"email","width":6},{"id":"message","type":"textarea","label":"Message","rows":5}],"targets":{"store":true}}`)
}

// Prepare implements content.Preparer: fields of extension types must be
// offered by a usable extension, and the secret of the webhook is moved
// out of the body into the secret store before the body is saved.
func (Type) Prepare(ctx context.Context, svc *content.Service, _ int64, _, _ string, body json.RawMessage) (json.RawMessage, error) {
	f, err := Decode(body)
	if err != nil {
		return nil, err
	}
	if err := checkExtTypes(svc, f); err != nil {
		return nil, err
	}
	w := f.Targets.Webhook
	if w == nil || w.Secret == "" {
		return body, nil
	}
	if len(w.Secret) > 200 {
		return nil, apperr.BadRequest("webhook: secret too long")
	}
	gh := hostOf(ctx)
	if gh == nil {
		return nil, apperr.BadRequest("secrets cannot be stored here")
	}
	ref, err := secrets.PutRef(ctx, gh.DB, gh.Secrets, identity.From(ctx).ID(), w.Secret)
	if err != nil {
		return nil, err
	}
	w.Secret, w.SecretRef = "", ref
	return json.Marshal(f)
}

// SameDefinition (content.Definer): the targets run as the person who last
// changed anything but the introduction.
func (Type) SameDefinition(a, b json.RawMessage) bool {
	return content.SameBodyExcept(a, b, "intro")
}

// SecretRefs implements content.SecretHolder.
func (Type) SecretRefs(body json.RawMessage) []string {
	f, err := Decode(body)
	if err != nil || f.Targets.Webhook == nil || f.Targets.Webhook.SecretRef == "" {
		return nil
	}
	return []string{f.Targets.Webhook.SecretRef}
}

// Normalize implements content.ElementType.
func (Type) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	f, err := Decode(raw)
	if err != nil {
		return nil, err
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(f)
}

// Text implements content.ElementType (labels, help and intro for the search).
func (Type) Text(raw json.RawMessage) string {
	f, err := Decode(raw)
	if err != nil {
		return ""
	}
	parts := []string{f.Intro}
	for _, x := range f.Fields {
		parts = append(parts, x.Label, x.Help)
	}
	return strings.Join(parts, "\n")
}

// CheckCreate implements content.Guard: "Create forms" in the category (or
// the permission to manage the forms there).
func (Type) CheckCreate(ctx context.Context, _ *content.Service, categoryID int64) error {
	gh := hostOf(ctx)
	if gh == nil || gh.Can(ctx, categoryID, permCreate) || gh.Can(ctx, categoryID, permManage) {
		return nil
	}
	return apperr.Forbidden("creating forms needs the permission %q in this category", "Create forms")
}

// CheckChange implements content.Guard: changing or deleting a form needs
// the permission to manage it (its creator has it as a rule of the form);
// targets need the rights for them.
func (Type) CheckChange(ctx context.Context, _ *content.Service, el *content.Element, _, newBody json.RawMessage) error {
	gh := hostOf(ctx)
	if gh == nil {
		return nil
	}
	// el.ID 0: a new form (or a copy) – CheckCreate decided
	if el.ID != 0 && !can(ctx, gh, el.ID, el.CategoryID, permManage) {
		return apperr.Forbidden("changing this form needs the permission %q", "Manage the form")
	}
	if newBody == nil {
		return nil
	}
	f, err := Decode(newBody)
	if err != nil {
		return err
	}
	return checkTargets(ctx, gh, el.ID, el.CategoryID, f)
}

// can reports whether the caller has the instance permission key on the
// form id in category cat (given on the form or, for all forms there, on
// the category). id 0 (a form being created): the permission on the
// category decides.
func can(ctx context.Context, gh *coreplugin.Host, id, cat int64, key string) bool {
	if id == 0 {
		return gh.Can(ctx, cat, key)
	}
	return gh.ACL.CanInstance(ctx, identity.From(ctx), acl.Instance{ID: id, Type: TypeID, CategoryID: cat}, key)
}

// checkTargets: e-mail to addresses outside the wiki and webhooks need
// "Send submissions outside"; the property database and the workflow must
// be usable by the editor; media categories need the right to upload.
func checkTargets(ctx context.Context, gh *coreplugin.Host, el, cat int64, f *Form) error {
	external := can(ctx, gh, el, cat, permExternal)
	for _, e := range f.Targets.Email {
		for _, r := range Recipients(e.To) {
			if !strings.HasPrefix(r, "user:") && !strings.HasPrefix(r, "group:") && !external {
				return apperr.Forbidden("e-mail to %s needs the permission %q", r, "Send submissions outside")
			}
		}
	}
	if f.Targets.Webhook != nil && !external {
		return apperr.Forbidden("a webhook needs the permission %q", "Send submissions outside")
	}
	if t := f.Targets.PropDB; t != nil {
		if err := propDBUsable(ctx, gh, t.Element); err != nil {
			return err
		}
	}
	if t := f.Targets.Workflow; t != nil {
		if err := workflowUsable(ctx, gh, t.Element); err != nil {
			return err
		}
	}
	if t := f.Targets.Files; t != nil && !gh.ACL.Can(ctx, identity.From(ctx), t.Category, acl.Edit) {
		return apperr.Forbidden("files: no right to upload into category %d", t.Category)
	}
	for _, x := range f.Fields {
		if x.MediaCategory > 0 && !gh.ACL.Can(ctx, identity.From(ctx), x.MediaCategory, acl.Edit) {
			return apperr.Forbidden("field %q: no right to upload into category %d", x.ID, x.MediaCategory)
		}
	}
	return nil
}

var esc = html.EscapeString

// checkExtTypes: every field of an extension type is a type a usable
// extension offers, and there are at most MaxExtFields of them.
func checkExtTypes(svc *content.Service, f *Form) error {
	n := 0
	for _, x := range f.Fields {
		if !x.Ext() {
			continue
		}
		n++
		if n > MaxExtFields {
			return apperr.BadRequest("at most %d fields of extension types", MaxExtFields)
		}
		var src content.FormFieldTypeSource
		if svc != nil {
			src = svc.FormFieldTypeSource()
		}
		if src == nil || !slices.ContainsFunc(src.FormFieldTypes(), func(t content.FormFieldType) bool { return t.ID == x.Type }) {
			return apperr.BadRequest("field %q: no usable extension offers the type %q", x.ID, x.Type)
		}
	}
	return nil
}
