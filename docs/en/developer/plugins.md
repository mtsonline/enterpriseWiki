# Developing plugins

This page describes **core plugins**: they are compiled with the wiki, run in the wiki process and use the internal interface `internal/coreplugin` (Go) and `@ewiki/coreplugin` (frontend). Both change together with the core. For plugins of other vendors there is a stable SDK, where every plugin runs as its own isolated process; it is still being built and runs in the development mode of a wiki for now, see [sdk-plugins.md](sdk-plugins.md).

A plugin is a directory under `plugins/` with:

```
plugins/acme_kanban/
  plugin.json          manifest (required)
  plugin.go            Go package, registers itself in init() (required)
  migrations/0001_*.sql  own tables (optional)
  locales/en.json, de.json  UI texts (optional, en is the reference)
  web/index.ts         frontend part (optional), web/style.css
  *_test.go            tests (recommended)
```

Complete examples in the repository:

| Example | shows |
|---|---|
| `plugins/example_notice` | element type that inherits from `core.html`, own API route, translations, frontend editor that reuses the base editor |
| `plugins/theme_cms_modern` | template that inherits from another template (`theme.cms`) with defaults of its own |
| `plugins/core_menu` | an element type with its own API (menus are elements, `element.go`), guard with a permission of the plugin, widgets at template positions, own admin page |
| `plugins/auth_local` | sign-in method |

## Manifest (`plugin.json`)

```json
{
  "id": "acme.kanban",
  "name": "Kanban board",
  "version": "1.0.0",
  "description": "Agile board as element type",
  "author": "ACME",
  "repo": "github.com/acme/ewiki-kanban",
  "kinds": ["element"],
  "extends": ["core.html"],
  "frontend": true
}
```

- `id`: unique, lower case, dots (`vendor.name`), at most 64 characters. The directory is usually named like the ID with `_` instead of `.`.
- `kinds` (**required**, one or more): `element` (element type), `macro`, `auth` (sign-in), `mfa` (sign-in factor), `signature` (signature method), `storage` (storage & cloud), `office`, `search`, `notification`, `workflow`, `menu`, `template`, `integration` (other systems), `general`. The administration groups the plugins by the first entry. A manifest without a kind or with an unknown one is neither installed nor loaded.
- `extends`: plugins this one builds on. A plugin is only active as long as all base plugins are active.
- `required`: cannot be disabled (only for core plugins).
- `default_off`: shipped but off until an administrator switches it on (`plugins.enabled`), e.g. the web application firewall `core.waf`.
- `frontend`: `true` if `web/index.ts` exists.
- `element_parts` {#element-parts}: the parts of element pages the plugin brings as blocks, each with `id` (the plugin ID, or the plugin ID with a name after it), `position` (the default position on the page, one of the positions `element-…`; empty: only where placed) and, optionally, `type` (only on pages of this element type of the plugin). Example: `{"id": "content.faq.search", "position": "element-header", "type": "content.faq"}`. Every block of the kind `element` (`registerSlot({ kind: 'element' })`, `registerWidgetControl`, `registerElementExtension`, `registerPageAction`) must be named here; otherwise the interface reports an error in the console. The interface takes the default position from the manifest. The server knows the parts (`GET /api/v1/site`, `element_parts`), places them only at positions of a page and, in the layout of an element type, only those of that type (else `400`). The parts of the core are in `internal/content/elementparts.go`.
- `template_wishes` {#template-wishes} (templates only, at most 30): the default blocks a template wishes for at its positions, never content (decision of the project owner, 29.11.2026). Each wish is either `{"block": "core.search", "position": "header-tools"}` (a block without content) or `{"id": "footer-links", "instance": "core.menu", "names": {"en": "Footer links"}, "position": "footer-2"}` (an empty instance: `core.menu`, `core.carousel` or `core.blocks`, a content block that lives in a category; `names` are plain text). The position must be one of the template. Under *Administration → Templates → Placements* the button *Create default blocks* creates what is missing and places it on the level site of this template; placements that exist stay, an instance is created once. A plugin offers a kind of empty instances with `host.Content.RegisterInstanceKind` (`Create` checks the permissions of the caller, `Exists` whether an instance is still there). Example: [`plugins/theme_cms/plugin.json`](../../../plugins/theme_cms/plugin.json). A template of data names the same wishes in its design (`wishes`, set in the designer under *Default blocks*); a plugin that offers templates implements `content.TemplateWishesSource`.
- `color_scheme` (templates only): `system`, `light` or `dark`, the colour scheme when the person has not chosen one. With it the template says that its colours come from the colour variables of the core (light and dark); the core then sets the class `ewc-dark`. Without the field the template has light colours only, and the choice of the person does not apply to it. With it, the core adds the setting *Colour scheme by default* (`color_scheme`, see template settings) to the template, with this value as its default; a template does not declare that setting itself.

## Permissions (required)

Every plugin that allows or forbids something **declares its permissions in the manifest**. The core rejects undeclared keys (`HasPerm` returns `false` and writes an error to the log), so administrators can see and grant all permissions centrally (*Administration → Roles* and *→ Permissions*, category settings).

```json
"permissions": [
  { "key": "acme.kanban.create", "scope": "category", "label": "Create boards",
    "description": "Create boards and change or delete your own ones.", "presets": ["editor"] },
  { "key": "acme.kanban.admin", "scope": "category", "label": "Board administrator",
    "description": "Change and delete all boards of the category.", "presets": ["manager"],
    "implies": ["acme.kanban.create"] },
  { "key": "acme.kanban.export", "scope": "global", "label": "Export all boards", "presets": ["authenticated"] }
]
```

- `key`: starts with the plugin ID (`acme.kanban.…`), lower case, dots. A renamed key is a new permission – existing assignments are lost.
- `scope`: `category` – granted and inherited in category rules; `global` – assigned to roles (Administration → Roles).
- `label`, `description`: **English only** in the manifest. You deliver translations in the locale files as `perm.<key>` and `perm.<key>_help` (see *UI texts*). `en.json` must contain all keys other languages translate (the test `plugins/all` checks this).
- `presets`: which templates contain the permission. Category: `reader` ⊂ `editor` ⊂ `manager` (a permission in the editor preset is also in the manager preset). Global: `authenticated` = all signed-in users have it by default (changeable in the administration).
- `guests` (category permissions only): the permission may also be given to guests, because it works without an account (reading, never writing or anything about one's own things); with `"presets": [..., "guest"]` it is in the template *Guest*. Without it, the server refuses it in rules for guests and leaves it out for guests in every check.
- `implies`: whoever has this permission also has the ones named (e.g. *admin* → *create*).
- `group` (optional): heading in the permission selection; the default is the plugin name.
- `instance` (optional): the element type of the plugin whose instances (one blog, one form …) this category permission can also be granted on, one instance at a time (*Permissions* on the page of the instance, `GET`/`PUT /api/v1/elements/{id}/rights`). Plugins with instances declare `<plugin>.manage` (settings and permissions of the instance) and, for an instance with content, the single permissions `.write` (new content), `.edit_own`, `.delete_own`, `.edit` (change all, implies `.edit_own`) and `.delete` (delete all, implies `.delete_own`); check them with `host.CanInstance` (the core adds permissions from the category: its managers have all of them). Model: `plugins/content_blog/plugin.json`. If an instance holds content (posts, questions …), its element type implements `content.InstanceScoper` (categories and element types of its content); the interface then creates content with `via` (`POST /api/v1/elements`, `/drafts`, `/categories` with `"via": <instance id>`, in the editor `/c/<category>/new?type=…&via=<instance id>`), never with routes of its own.

The five basic permissions of a category stay in the core: `view`, `edit`, `create`, `delete` (for **elements**) and `manage` (the **category itself**: texts, settings, sub-categories, permissions). Category administrators (`core.categories.admin`) have `manage` everywhere, but only see content with `view`.

**Own or all:** a proven pattern is a permission to create, with which you only change and delete *your own* objects, and an admin permission for all objects. If an admin changes other people's objects, log the change in detail (`audit.Log(ctx, host.DB, action, entityType, id, before, after)`) and notify the creator (`host.Notify`). Model: `plugins/workflow_process` (`guard.go`).

Checking in the Go part:

```go
// global
if err := host.RequirePerm(r, "acme.kanban.export"); err != nil { return nil, err } // 403
if host.HasPerm(ctx, "acme.kanban.export") { … }
// in a category (named permission or basic permission "edit")
if !host.Can(ctx, categoryID, "acme.kanban.create") { return nil, apperr.Forbidden() }
// for another user (e.g. before a notification)
host.UserCan(ctx, uid, categoryID, acl.View)
// resolve users from users, groups and roles
ids, _ := host.Members(ctx, users, groups, roles)
```

Element types can additionally implement `content.Guard`: `CheckCreate(ctx, svc, categoryID)` is called before creating, `CheckChange(ctx, svc, el, oldBody, newBody)` before saving, moving and deleting (`newBody == nil` for delete/move), and also when an old revision is restored or a category is rolled back (there a refused element is skipped). **A new element** is checked the same way: when it is created (also from a draft or an import) and when it is duplicated, with `oldBody == nil`, `el.ID == 0` and `el.CreatedByID` = the person creating it, for every language. A body that a change may not have can therefore not be created or copied either. When a whole category is copied, the check uses the category of the original, and a refused element is not copied. `el.CreatedByID` is the creator.

In the frontend: `hasPerm('acme.kanban.export')` for global permissions; `el.permissions` / `category.permissions` contains the basic permissions and named permissions of the current category. The interface only hides – what counts is always the check in the backend.

Admin pages (`registerAdminPage`) state with `permission: 'acme.kanban.export'` who sees them; without it only administrators. With `area` they choose where the menu of the administration lists them: `auth` (sign-in), `people` (people and permissions), `appearance`, `content`, `integrations` (connections), `security` (security and privacy) or `operations`; without it they are listed under *Extensions*.

Element types whose elements are managed in one place (menus, carousels) register that management with `registerTypeAdmin({ type, permission, render })`: it appears in *Administration → Content → By type* above the uses of the type, also before the first element exists. A block with instances can offer creating a new one while placing (`registerSlot({ …, create: { label, permission, run } })`; `run` returns the new instance, which is placed at once).

### Extension points in the frontend

| Function | What for |
|---|---|
| `registerElementExtension({ id, order, label, placement: 'top' \| 'bottom', render(el) })` | section of a page, e.g. comments, properties; an element block (see below) with the default `element-footer` (with `top`: `element-header`) |
| `registerCategoryExtension({ id, order, render(category) })` | area below the content of a category |
| `registerOverviewColumns({ id, options(categoryId), values(ids, keys, lang) })` | further columns of the table of a category overview (the properties plugin offers the properties); values only with the rights of the reader |
| `registerPageAction({ id, order, label, render(target) })` | button in the actions of a page or category (share, favourite); on pages an element block with the default `element-toolbar`, on category pages the block `core.category.action/<id>` (dots become `_`) with the default `category-toolbar` |
| `registerSlot({ id, position, label, render(position) })` | building block at a position of the template; `position` is only the default – the administration, categories and (if allowed) every person can place it elsewhere or hide it (*Placement*), so `id` follows the namespace rule (`<plugin id>.<name>`) and `label` names it there. `position: '*'` for all positions (the block places its own instances, e.g. menus). `render` may return a promise – `null` leaves the position empty (important so empty positions stay hidden). With `kind: 'element'` it is an **element block**: it fits only the positions of a page (`element-header`, `element-toolbar`, `element-content` with the content itself (`core.element.body`), `element-aside`, `element-footer`; every template has them) and receives the page as third argument (`render(position, key, { target, view })`). The page of a category uses the same positions; its parts (e.g. `core.category.title`) are element blocks that show only there and receive `{ category }`. `single: true`: the block exists once per page (only its first placement applies). `always: true` keeps a block reachable: placed nowhere, it appears at the first position of its kind. An element page is read and edited in one layout; the parts of the editing (`kind: 'element'`, `editing: 'only'`, e.g. `core.editor.tags`) go to the areas of the editing (`element-info`, `element-format`, `element-properties`, `element-fields`, `element-controls`) or any other position of the page, exist once per page and keep what was typed. **Tiles of the dashboard** are blocks with `kind: 'dashboard'` (positions `dashboard-wide`, `dashboard-1` to `dashboard-3`); `tile(title, content, more)` delivers the frame with a heading. A tile loads its data with the person's rights and returns `null` without sign-in (example: `plugins/core_favorites`) |
| `registerWidgetControl({ id, type, key, label, position, order })` | control of a widget (search, "New post" …) as an element block on the pages of the element type `type`. On its own page the widget calls `claimWidgetControls(id, root)` at its start; if that is `true`, it hands its controls over with `provideWidgetControls(id, root, { key: (page) => Node })` instead of showing them. Every call creates a new element, since a block can be placed several times. Embedded in other pages, the widget shows them itself (example: `plugins/content_blog`) |
| `registerProfileSection({ id, order, render() })` | section in "My profile" |
| `registerPublishOption({ id, render(ctx) })` | field in the dialog "Publish with options"; in the backend `host.Content.RegisterPublishOption(id, option)` with `Apply(ctx, svc, el, value)` |
| `registerReactions(provider)` / `reactionBar(type, id, title)` / `prefetchReactions(type, ids)` | show the reaction bar of a plugin (e.g. `core.reactions`) on own objects; without the plugin `reactionBar` returns `null` |
| `registerEditField({ id, order, render(ctx) })` | part in editing **every** element type (e.g. properties); the value goes along as `fields[id]` with saving, publishing and in drafts. In the backend `host.RegisterElementField(f)` with `content.ElementField` (`Check` with the permissions of the caller, `Store` in the transaction of the element); `content.ElementFieldAlways` is also checked without a value sent (defaults, computed values) |
| `registerCategorySettingsTab({ id, order, label, visible(c), render(panel, c) })` | own tab in the category settings |
| `sourcesEditor(label, value, { categoryId, kinds, extra, help })` → `{ el, get }` | list of any number of sources; without `kinds` all kinds resolved to elements (category ± sub-categories, tag, element type, single elements, search, property filter) plus `extra` (e.g. `['feed']`), with `kinds` exactly these (e.g. `['calendar','ical']`); value in text format `category:12+sub; tag:hr`. Macro parameters of type `custom:sources` or `custom:sources.feeds` use it automatically. `registerSourceKind({ kind, label, element, render })` adds own kinds. An own kind resolved to elements: in Go `init` `content.RegisterElementSourceKind(kind)`, in setup `host.Content.RegisterSourceResolver(kind, func(ctx, value, lang, limit) ([]int64, error))` (at most `limit` IDs = setting `lists.max_items`; the core checks the permissions), in the frontend `element: true`. Sources have a `Mode` (`""` = include, `content.ModeExclude` = `-`, `content.ModeRequire` = `+`); `content.WithDefault(list, catID)` adds the own category if nothing is included. In the backend `content.ParseSources` / `ParseSourcesKinds`, `svc.ResolveSources(ctx, list)` → `*SourceSet` and `ListOptions{Sources: set}` (permissions of the readers; own SQL through `content.SourceSQL(set, arg)`, only narrowing `svc.ResolveNarrowing` + `content.MatchSQL`). **Lists with pages:** append `content.ListParams(def)` to the macro parameters (`limit`, `paginate`, `per_page`), in render `pg := mc.Paging(def)`, load with `Limit: pg.Size(), Offset: pg.Offset()` and output `mc.Pager(pg, total)` – the core handles page changes without reloading; external feeds and calendars through `host.Feeds.Items(ctx, url, n)` or `host.Feeds.Calendar(ctx, url)` (cached, SSRF-protected) |
| `registerMacroParamControl(name, (value, ctx) => ({ el, get }))` | own input field for macro parameters of type `custom:<name>` (Go: `content.MacroParam{Type: "custom:<name>"}`); `ctx.params()` delivers the other parameters, `ctx.categoryId` the category. `getMacroParamControl(name)` uses a registered field in editors of element types too; `option_labels` labels choice values per language |
| `userPicker`, `groupPicker`, `subjectsEditor` | choose people/groups, list of those allowed (users, groups, roles, signed-in people, everyone) like `acl.Subject`; in the backend `acl.MatchesAny(subjects, principal)` |
| `registerMenuStyle({ id, label, itemFields, render(menu, helpers) })` | own view of horizontal menus (example `core.megamenu`); `itemFields: ['description']` shows description fields in the menu management |
| `registerPersonAction({ id, label(person), visible?(person), run(person) })` | entry in the **menu on names of people** and a button on the person page (e.g. a chat or video plugin: "Call"). `id` carries the plugin id (`<plugin id>.<name>`, never `core.`); `person` is what the viewer may see (`GET /api/v1/people/{id}`: `id`, `display_name`, `handle`, `card`, `email` only if allowed, `self`). `visible` decides per person (only what the viewer may do; an error hides the entry). The core offers *Open profile* and *Send e-mail*. Show own names with `personName(name, id)` (the id only as the server sends it, see the API reference "People"); server HTML with `<span data-person="ID">Name</span>` becomes the same menu with `enhancePeople(root)`. If an entry needs data from the server, the plugin checks it in its own route with the rights of the caller |

In the backend `host.Content.Path(ctx, "element"|"category", id)` delivers the readable address (`/…`), `host.Content.Resolve(ctx, path)` resolves addresses, short URLs and former addresses.

### Notifications, publish options, page actions

- `notify.RegisterKind("acme.kanban.assigned", "acme.kanban.kind")` declares a kind of notification (users switch off its e-mail in the profile); `notify.RegisterKindOff(…)` for kinds whose e-mails must be switched on first (e.g. reactions). Sending: `host.Notify.Send(ctx, userIDs, notify.Message{Kind: …, EntityType: "element", EntityID: id, Link: "/e/12", Text: func(lang string) (string, string) { … }})`. The sender is never notified; check beforehand with `UserCan` whether the receiver may see the target.
- **Notifications must never get lost.** Two ways, depending on where the change is stored:
  - *The plugin stores itself* (comment, reaction, task …): notify in the same transaction – `host.Notify.SendQ(ctx, tx, userIDs, msg)` or `host.Mail.Enqueue(ctx, tx, …)`. Return errors, do not only log them: then either both are stored or nothing, and the caller learns about it. Load receivers in the transaction with `host.Auth.LoadPrincipalQ(ctx, tx, id)` (never take a second connection while holding one). Mentions in own text: `core_mentions.NotifyTx(ctx, tx, …)`.
  - *The plugin reacts to stored pages or categories:* `host.Content.OnChangeDurable("acme.kanban", func(ctx, event, entityType string, id int64) error { … })` instead of `OnChange`. The core writes every change into the queue `change_events` in the same transaction as the content, calls the hook after the commit and repeats it after an error or crash until it returns `nil` (after 1, 2, 4 … minutes, at most hourly; with the permissions of the account that made the change). The hook can therefore run **several times** for the same change and must cope with that – e.g. store "already notified" and the notification in one transaction. `OnChange` remains for everything that may get lost (caches, statistics). If a plugin stores data of an element outside the revisions (e.g. events of a calendar), it reports the change in its own transaction with `after, err := host.Content.TouchTx(ctx, tx, elementID)` and calls `after()` after the commit; `Touch` without a transaction is only meant for changes whose notification may get lost.
- `@mentions` in own texts: `core_mentions.Notify(ctx, "acme.card", id, categoryID, title, link, text)` (does nothing if the plugin is disabled).
- `registerPublishOption({ id, render })` adds a field to the dialog *Publish with options*; the value arrives in the backend through `content.RegisterPublishOption` (example: `plugins/core_carousel`).
- `registerPageAction({ id, order, render(target) })` adds a button to the actions of a page or category (example: `plugins/core_share`).

## Go part

```go
package acme_kanban

import (
	"embed"
	"io/fs"
	"net/http"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

//go:embed plugin.json
var manifest []byte

//go:embed migrations/*.sql
var migrations embed.FS

//go:embed locales/*.json
var locales embed.FS

type Plugin struct{}

func init() { coreplugin.Register(&Plugin{}) }

func (p *Plugin) Manifest() coreplugin.Manifest   { return coreplugin.ParseManifest(manifest) }
func (p *Plugin) Migrations() fs.FS        { s, _ := fs.Sub(migrations, "migrations"); return s }
func (p *Plugin) Locales() fs.FS           { s, _ := fs.Sub(locales, "locales"); return s }

func (p *Plugin) Setup(host *coreplugin.Host) error {
	host.RegisterElementType(&BoardType{})
	// -> GET /api/v1/x/acme.kanban/boards/{id}
	host.Handle("GET", "/boards/{id}", func(w http.ResponseWriter, r *http.Request) (any, error) {
		id, err := h.PathID(r, "id")
		if err != nil {
			return nil, err
		}
		var cat int64
		if err := host.DB.QueryRow(r.Context(), `SELECT category_id FROM elements WHERE id=$1`, id).Scan(&cat); err != nil {
			return nil, apperr.NotFound("board")
		}
		if !host.ACL.Can(r.Context(), identity.From(r.Context()), cat, acl.View) {
			return nil, apperr.ErrForbidden
		}
		return map[string]any{"id": id}, nil
	})
	return nil
}
```

Important:

- `Setup` is called on start for **every** compiled plugin. Everything registered through the `Host` (routes, element types, sign-in methods) is automatically inactive as long as the plugin is disabled. Routes then answer with 404.
- **Always check permissions yourself**: `identity.From(ctx)` delivers the caller (nil = guest), `host.ACL.Can(...)` the category permissions, `coreplugin.RequireAdmin(r)` checks administrators. The services in `host.Content` already check permissions themselves.
- Handlers return `(value, error)`. The value is sent as JSON, `apperr` errors are sent with the matching status. With `h.NoContent{}` and `h.Created{V: x}` you control the status 204 and 201.
- Migrations are named `NNNN_name.sql` and run once per database in a transaction. Until the first release of the wiki, changes are written directly into the existing files (there are no old states); from then on a published migration is never changed, changes go into a new file (rules in `CLAUDE.md`). Prefix table names (`plugin_acme_…`).
- Settings: `host.Settings()` delivers the section `plugin_settings.<id>` (stored in the database, fixed values from `config.yaml`). Rules for the settings of a single instance are checked by the guard of the element type (`content.Guard`), for example the carousel with its switch for internal addresses.
- For changes to content write to the log with `audit.Log(...)`.

### Instances and state

Every app (every site in a process) gets its own instance of your plugin: the object registered with `coreplugin.Register` is only the template. If the zero value of your type lacks something it needs, return a ready instance from `NewInstance()` (`coreplugin.Factory`). Keep state in the plugin object (`p.host` from `Setup`), not in package variables. If code without access to the instance (renderers, hooks) needs it anyway, use `coreplugin.PerSite[T]`: `Set(host, v)` in `Setup`, `Get(ctx)` when called. It finds the instance of the app of the context (`identity.Scope`); it is removed when the app closes. So two apps of the same site in one process do not disturb each other (tests, a command line in the server process).

### Element types

```go
type ElementType interface {
	TypeID() string                                           // "acme.kanban"
	Labels() map[string]string                                // {"en": "Board", "de": "Board"}
	Normalize(body json.RawMessage) (json.RawMessage, error)  // check + sanitise before saving
	Render(ctx context.Context, rc content.RenderContext, body json.RawMessage) (string, error) // safe HTML
	Text(body json.RawMessage) string                         // plain text for the full-text search
	EmptyBody() json.RawMessage                               // content of a new element
}
```

The core takes care of versioning, translations, trash, permissions and search for every element type. `Render` must deliver safe HTML. Use `core_html.Policy()` or `core_html.ToHTML()` for user texts.

### Inheritance

A plugin builds on another one by **embedding** its type and only overriding what differs (`plugins/example_notice/plugin.go`):

```go
type Type struct{ core_html.Type }      // inherits Normalize, Text, ...

func (t *Type) TypeID() string { return "example.notice" }
func (t *Type) Render(ctx context.Context, rc content.RenderContext, raw json.RawMessage) (string, error) {
	// own rendering, uses core_html.ToHTML
}
```

Enter the base in `extends`.

### Macros

Macros are in the page content as `<div data-macro="name" data-params='{"key":"value"}'>content</div>` and are rendered on every display with the permissions of the viewer (inner macros first).

```go
type Macro interface {
	Name() string                      // "acme.weather"
	Labels() map[string]string         // name in the macro dialog
	Description() map[string]string
	Params() []content.MacroParam      // fields in the dialog: text, textarea, number, select, bool, url
	HasBody() bool                     // wraps content (boxes, sections, ...)
	Render(ctx context.Context, mc content.MacroContext) (string, error)
}
host.RegisterMacro(&Weather{})
```

Optional interfaces:

```go
func (Weather) Inline() bool    { return true } // in the text: :acme.weather[Vienna]{days=3}; the text is the parameter "text"
func (Weather) Toolbar() string { return "☀" }  // own button in the toolbar of the editor (symbol)
// a macro with content split into parts at horizontal rules (tabs, columns …): the editor starts
// it with two parts and offers "+ Day" to add one; Titled: the first heading of a part is its title
func (Forecast) Parts() content.MacroParts { return content.MacroParts{Labels: map[string]string{"en": "Day", "de": "Tag"}, Titled: true} }
```

Select options without own `OptionLabels` get common names (sizes, alignments, colours …) when they are among them; name all others yourself, the macro dialog never shows a bare value.

`host.RegisterPictureMacro(m)` instead of `host.RegisterMacro(m)`: the visual editor shows the result of a macro without content while editing and draws it again when its parameters change (`POST /api/v1/elements/preview` with the rights of the editor). Only for macros that are cheap and have no side effects – no requests to other servers, no commands, nothing written.

`content.Memo(ctx, key, fn)` computes a value once per rendering of a page instead of once per macro (keys start with the plugin id and name the element), for example everything a macro needs that appears in every row of a table. `host.RegisterStatusProvider(p)` makes a plugin the source of the values the macro "status" shows with the parameter `property` (the plugin `core.properties` does this).

In Markdown a macro is written as a directive: `::name{a=b}` (without content), `:::name{a=b}` … `:::` (with content) or `:name[text]{a=b}` (in the text); it is rendered into the placeholder above.

`MacroContext` contains the `RenderContext` (element, category, language, viewer, `Service` for queries with their permissions), the parameters, the **already sanitised** content (`Body`) and the headings of the page (`Headings`). Everything else the macro outputs it must escape itself (`html.EscapeString`). Check links with `core_layout.SafeURL`. Errors appear as a notice on the page, not as an error page. The macro dialog in the editor appears automatically (`GET /api/v1/macros`).

### Consent categories {#consent}

When the administration asks for consent to cookies, the banner lists categories. A plugin that stores or loads something in the browser beyond what is necessary (for example statistics) registers its own category and asks before it does so:

```ts
import { consentGiven, onConsentChange, registerConsentCategory, t } from '@ewiki/coreplugin';

registerConsentCategory({ id: 'acme.stats', label: () => t('acme.stats'), description: () => t('acme.stats_help') });
if (consentGiven('acme.stats')) startStats();
onConsentChange(() => { if (!consentGiven('acme.stats')) stopStats(); });
```

The id starts with the plugin id. Without the banner (switched off) `consentGiven` is `false`: the plugin then asks in its own way (like the two clicks of embeds) or does nothing.

### Personal data {#personal-data}

A plugin with a table that names a person (a reference to `users(id)`, a column such as `user_id`, `created_by`, `email`) declares it in `Setup`, once per kind of personal data:

```go
host.RegisterPersonalData("comments", "plugin_comments.author_id:own", "plugin_comments.deleted_by:handle", "plugin_comments.author:name")
```

A column holds the id of the account; `:handle` marks one with the handle (`username@provider`), `:email` one with an e-mail address, `:name` one with a name as written (shown, not counted). The texts are the translations `<plugin-id>.privacy.<name>.name`, `.what`, `.purpose`, `.basis`, `.retention` and `.recipients` in English and German. They appear in the profile of every person and in the record of processing activities. `TestPersonalDataComplete` fails while a table with a person belongs to no kind.

A last `:own` marks the column through which a row is the person's own (a comment they wrote, their settings). A copy of a person's data holds these rows whole. Rows found through other columns are shared with others (a page they edited, an entry they approved); the copy holds only a reference to them: ids, times, the kind of entry and the column with the person, never the content. Columns that hold other people are emptied. Secrets never go into a copy: columns whose name says hash, secret, token, password, key, code and the like, and a short list of others (`privacy.Withheld` in `internal/privacy/withheld.go`). Name a column with a secret accordingly.

### Data for reports {#data}

Blocks and plugins can keep data for reports in a table of the core (`element_data`): one entry per use of a block (or per entry of a plugin) on an element and language. Reports read it with the permissions of the reader – only entries of elements the reader may see, never from the trash, hidden elements only on request.

A plugin first registers a **kind of data** with a schema (in `Setup`). The kind starts with the plugin id; a new `Version` builds the data again from the latest versions of all pages (background job `data.rebuild`, also `POST /api/v1/admin/data/rebuild`).

```go
host.RegisterDataKind(content.DataKind{
	Kind: "acme.risk", Version: 1, Labels: map[string]string{"en": "Risks", "de": "Risiken"},
	Fields: []content.DataField{
		{Key: "level", Type: content.DataChoice, Options: []string{"low", "high"}, Column: content.ColState, Required: true},
		{Key: "due", Type: content.DataDay, Column: content.ColDay},
		{Key: "owner", Type: content.DataPerson, Column: content.ColPerson},
		{Key: "title", Type: content.DataText, Max: 200, Column: content.ColLabel},
	},
	MaxPerElement: 100,
})
```

Field types: `text`, `long`, `choice`, `day`, `time`, `number`, `bool`, `person`, `page`, `list`. A field can also be kept in one indexed column for filters and sorting (`state`, `day`, `at`, `person`, `num`, `ref`, `label`; one field per column). Every entry is checked against the schema (unknown fields, wrong types, more than 32 KB are refused).

**Blocks with data** implement `content.DataMacro`. When a version is saved, restored or copied, the core finds the uses of the block in the text and stores what `Data` returns – in the same transaction as the version, so a report never shows a state that was not saved.

```go
func (Risk) DataKind() string { return "acme.risk" }
func (Risk) Data(ctx context.Context, u content.DataUse) (map[string]any, error) {
	return map[string]any{"level": u.Params["level"], "title": u.Params["title"]}, nil // nil: nothing kept
}
```

`DataUse` has the parameters, the plain text and the HTML inside the block, the language and the number of the block on the page. Blocks inside a block that shows its content only to some readers keep no data (that block implements `content.ConditionalMacro`); neither do blocks inside blocks of a switched-off plugin.

**Plugins** write their own entries with `host.PutData(ctx, tx, elementID, lang, kind, idx, data)` – best in the transaction of the change they follow from – and remove them with `host.DeleteData`. Saving a page does not touch them.

**Reading:** `Service.QueryData(ctx, content.DataQuery{Kind: …, Category: …, States: …, From: …, To: …, Person: …, Sort: "-day", Limit: 50})` (at most 500 per answer); `Complete` is false while a kind is being built. API: `GET /api/v1/data` and `GET /api/v1/data/{kind}`; CLI: `ewiki data kinds`, `ewiki data query KIND`. Element types with blocks in HTML implement `content.MacroHTMLer` (like `core.html`).

### Files in own tables

If a plugin stores file hashes outside of element content, it registers the column so the clean-up does not delete the files: `host.Files.AddReference("plugin_acme_items", "data")`. Delivering with permission check: `host.Files.Get` and `host.Files.Serve` (see `plugins/workflow_process`).

### E-mail, background jobs, translations in the backend

- `host.Mail.Enqueue(ctx, tx, mail.Message{To, Cc, From, ReplyTo, Subject, Text, HTML, Source, Ref, Owner})` writes an e-mail into the outbox, best in the same transaction as the triggering change. Delivery per recipient, unlimited retries on temporary errors, bounces and the case "no mail server" are the business of the core. `Owner` decides who is informed on permanent errors: 0 = the signed-in person who triggers the message, -1 = nobody (e.g. for reminders). If e-mail is switched off (`host.Mail.Enabled()` = false), nothing is created. `host.Mail.Users(ctx, tx, ids)` delivers address, language and notification wishes (`u.Wants("tasks")`).
- `host.T(ctx, lang, "acme.mail.subject", map[string]string{"name": …})` translates texts from the locale files of the plugin (e.g. for e-mails in the language of the receiver).
- `host.RegisterWorker("sync", 30*time.Second, func(ctx) error)` registers a background job `<plugin-id>.sync`; it only runs as long as the plugin is active, in a cluster on one instance at a time. Still use `FOR UPDATE SKIP LOCKED`.
- `host.Webhooks.Emit(ctx, webhook.Event{Name: "acme.ticket_closed", CategoryID: cat, Object: webhook.Object{Type: "ticket", ID: id, Title: t, URL: "/e/12#ticket-5"}, Data: map[string]any{…}})` reports an event to the configured webhooks (the core handles queue, retries and the formats Teams/Slack/JSON). Own event names must be in `webhook.Events` so administrators can choose them; texts for Teams/Slack come from `webhook.text.<name>` (placeholders: `title`, `actor`, `site` and the keys from `Data`).
- `host.RegisterSearchBackend(b)` connects an external search engine (`content.SearchBackend`, see `plugins/search_external`). The table `search_changes` logs every change to the search index.

### Limits {#limits}

Technical limits of a plugin (sizes, counts, waiting times) are not fixed in the code but in the manifest. Administrators see and change them together with those of the core under **Administration → Expert settings**.

```go
func (p *Plugin) Manifest() coreplugin.Manifest {
	return coreplugin.Manifest{ID: "acme.forms", /* … */
		Limits: []limits.Def{{Key: "acme.forms.answer_kb", Group: "requests", Unit: "kb", Default: 256, Min: 16, Max: 16384,
			Label: "Size of a form answer", Help: "Largest answer a form accepts."}}}
}

func (p *Plugin) Setup(h *coreplugin.Host) error {
	// the route accepts bodies up to this limit (otherwise the general limit applies: 64 kB without sign-in, 1 MB with)
	h.BodyLimit("POST", "/forms/{id}/answers", "acme.forms.answer_kb")
	h.Handle("POST", "/forms/{id}/answers", p.answer)
	return nil
}

max := h.Limit("acme.forms.answer_kb") // current value, at any time
```

- The key starts with the plugin ID. Units: `kb`, `mb`, `bytes`, `count`, `seconds`, `per_second`, `days`.
- `Label` and `Help` are English; translations as UI texts `limit.<key>` and `limit.<key>.help`.
- For page content use the limit of the core: `h.BodyLimit("POST", "/…", limits.RequestContentKB)`.
- Stream uploads (`multipart`) and register them with `limits.RequestUpload`; then `storage.max_upload_mb` applies.

### Incoming messages from other systems and events

- `h.Signed("POST", "/hooks/{id}")` registers a route that other systems call (incoming webhooks): the caller there is **always anonymous** – sessions and API keys never count, a CSRF header is not needed. The handler checks the signature itself (`hmac.Equal`, timestamp against replays) and answers the same on every error (`403`). The size and rate limits for guests apply.
- `host.Webhooks.Listen(func(ctx, q, ev) error)` receives every event (`element.*`, `category.*`, `comment.create`, `form.submitted`, `workflow.*`, `user.*`, `group.*` …) **in the transaction of the change** (`q`), before webhooks are queued. Whoever writes into `q` should take a savepoint (`q.(pgx.Tx).Begin`), so an own error does not prevent the change. Expensive work belongs in a queue and a worker.

### Secrets

Store secrets in own tables with `host.Secrets.Seal(value, secrets.AAD("table", key))`, read them with `Open` (unchanged with `secrets.mode: plain`) and register the column with `secrets.Register(secrets.Column{…})`, so "rewrap" finds it. Never store secrets in the content of an element type in the body: `Prepare` stores them with `secrets.PutRef` and only writes the reference into the body, `SecretRefs(body)` names the references (they are bound to the element when saving), reading is done with `secrets.GetRef(ctx, db, host.Secrets, elementID, ref)`.

### Permissions in plugin routes

`host.Content.ElementCategory(ctx, elementID, acl.View)` delivers the category of an element and checks the permission (404 instead of 403 if the element is not visible). `host.Content.Require(ctx, categoryID, perm)` checks a permission on a category.

### Listing content, feeds, own data of an element

- `host.Content.ElementBody(ctx, id, lang)` delivers type, stored content and category of an element for everyone who may see it. This is how element types read their settings in own API routes.
- `host.Content.Scope(ctx, categoryID, recursive)` delivers the category and (with `recursive`) the visible sub-categories. `host.Content.ListIn(ctx, content.ListOptions{Categories, Lang, Order, Tag, Limit, Offset, WithContent, Exclude})` lists their elements with title, teaser, author and optionally rendered content. `host.Content.SearchIn(ctx, q, tags, lang, limit, scope)` only searches in these categories.
- The package `internal/feed` writes Atom and RSS (`feed.Write` with ETag and 304) and builds entries from lists (`feed.FromListing`). Personal feed links: `host.Auth.FeedContext(r)` evaluates `?token=` (only use it for feed and calendar routes).
- `internal/catlist` bundles what category-based element types need (configuration with category and introduction, permissions in the area, routes for creating entries and sub-categories, feed). Examples are `plugins/content_blog` and `plugins/content_faq`.
- An element type can implement `content.Preparer` (`Prepare(ctx, svc, categoryID, lang, title, body)`) to complete content before the check with the permissions of the caller. Blog and FAQ create the source category this way if none was chosen (`catlist.PrepareSource`).
- An element type can implement `content.Reference` (`Source(body) int64`): it then shows another page. The core loads it with the permissions of the reader and gives title and content of the original, with `source` in the view of the element; the buttons of the page act on the original. References are not in the search index and never show another reference (example: `content.category.page`).
- If an element type stores data outside of its versions (e.g. events of a calendar), it reports changes with `host.Content.Touch(ctx, elementID)`. Then watchers are informed and the guest cache is cleared. Changes through the API (POST/PUT/DELETE) clear the cache anyway.

### Sign-in methods

```go
type PasswordProvider interface {
	ID() string    // e.g. "ldap" -> identities are called name@ldap
	Name() string
	Authenticate(ctx context.Context, username, password string) (*auth.ExternalIdentity, error)
}
host.RegisterAuthProvider(&MyProvider{})
```

For browser methods (OAuth, SAML, …) implement `auth.RedirectProvider` (`Start`, `Callback`) and register it with `host.RegisterRedirectProvider`. The core takes care of state, nonce and PKCE verifier (stored on the server), single use, the session and the return. With `Configured() bool` you hide an unconfigured method on the sign-in page. You map groups and roles with `auth.MappingFromSettings(settings).Apply(identity)` (see `plugins/auth_oidc`).

**Several instances:** if a method should be settable several times, build a set of providers with `auth.NewInstanceSet(base, host.Settings, mk)`, one per entry in `instances` plus the base provider, and register it with `coreplugin.RegisterAuthInstances(host, set)` or `coreplugin.RegisterRedirectInstances(host, set)`. `mk(id, settings)` gets the provider ID (`base` or `base-<id>`) and a function that always delivers the current settings of this instance. `ID()` must return this ID and set `ExternalIdentity.Provider` to it. With `Settings()` (interface `auth.SettingsProvider`) the instance is available in the preview. The admin page builds `renderAuthProviderPage(el, {pluginId, base, title, help, fields, extra})` from the frontend SDK: choosing, creating and removing instances, settings form and preview.

**Sign-in factors (MFA plugins, kind `mfa`):** implement `auth.MFAMethod` (`ID`, `DefaultFactor`, `Enrolled`, `Challenge`, `Verify`) and register it with `host.RegisterMFAMethod`. The administration sets the factor number (plugin setting `factor`, suggestion `DefaultFactor`); the core asks the chain and keeps the state from `Challenge` to `Verify` on the server. Optional interfaces: `auth.MFAEnroller` (`BeginEnroll`/`FinishEnroll`: setting up in the profile and during a sign-in that needs more factors), `auth.MFASilent` (`Passes`: without a prompt, e.g. network), `auth.MFAResetter` (reset by administrators), `auth.MFABulk` (`EnrolledAmong` for lists), `auth.PasswordlessMethod` (may be factor 1 and identifies the person itself) and `auth.AccessGuard` (`host.RegisterAccessGuard`: checks every sign-in and request). A plugin that looks at every request before the wiki handles it (core plugins only, e.g. `core.waf`) implements `coreplugin.RequestFilter` (`FilterRequest(r, clientIP)`, registered with `host.RegisterRequestFilter`): it runs after authentication and the request limits, may read the body but must leave `r.Body` readable with the same bytes, and refuses a request by returning an `apperr` error. Own endpoints for changing factors call `auth.RequireRecentSignIn`. In the frontend `registerMFAMethodUI({id, label, render, enroll, profile})` adds the step of the sign-in, the setup and the part in *My profile → Sign-in factors*; `mfaCodeForm` and `enrollFactor` help with this, `registerUserAdminField` completes the dialog "Edit user" (examples: `plugins/mfa_totp`, `mfa_email`, `mfa_network`, `mfa_webauthn`). `webauthnCreate`/`webauthnGet` take care of converting the WebAuthn options.

**Signature methods (plugins, kind `signature`):** implement `signature.Method` (`ID` = plugin ID, `Level` `advanced`/`qualified`, `Label`, `Available`, `Begin` → challenge `webauthn` or `redirect`, `Finish` → evidence as JSON) and register it with `host.RegisterSignatureMethod`; `signature.RegisterVerifier` (from `init`) checks the evidence offline, also in `ewiki signature verify`. Whoever has something signed calls `host.Signatures.Begin` with purpose, reference, requirement and the record (the core makes canonical JSON and SHA-256 of it) and finishes in its own transaction with `Complete` – its check function builds the record again and compares the hash. `RegisterViewer(purpose, …)` decides who sees evidence. Factors with keys (`mfa.webauthn`) offer `auth.KeySigner` for this. In the frontend: `signatureMethods`, `signChallenge`, `openSignature` (example: `plugins/signature_passkey`, use: `workflow.process`).

**Signing e-mails and second seal:** `host.Mail.SetSigner(x)` sets a `mail.Signer` (`SignDetached(ctx, from, msgID, content)` → detached CMS in DER or `nil` for unsigned; an error keeps the e-mail in the outbox, `mail.ErrHold` for holding on purpose). The core builds the MIME frame (`multipart/signed`). `host.Signatures.SetCMSSealer(f)` additionally seals signature evidence; `signature.RegisterCMSVerifier` (in `init`) checks the seal offline too. Example: `plugins/signature_smime`.

**Single logout:** a browser method can implement `auth.LogoutProvider` (`LogoutURL`: sign out at the provider) and `auth.LogoutHandler` (`HandleLogout`: messages of the provider to `/api/v1/auth/sso/<id>/logout`). The session stores `ExternalIdentity.SessionID` and `LogoutHint` for this. Message IDs that may only count once are checked by `host.Auth.ReplayCache(prefix).Consume` across all instances of the server.

Return `auth.ErrUnknownUser` if the user is unknown (then the next method is checked), and `auth.ErrBadCredentials` for a wrong password. `ExternalIdentity.Groups` is synchronised as group membership on every sign-in.

## Frontend part (`web/index.ts`)

```ts
import { api, h, registerEditor, registerSlot, registerAdminPage, registerTemplate, getEditor, t } from '@ewiki/coreplugin';
import './style.css';

export function register(): void {
  // editor for the own element type
  registerEditor('acme.kanban', (container, body, ctx) => {
    const ta = h('textarea', { class: 'ew-input', 'aria-labelledby': ctx.labelId });
    ta.value = JSON.stringify(body);
    container.append(ta);
    return { getBody: () => JSON.parse(ta.value) };
  });

  // widget at a template position
  registerSlot({ id: 'acme.kanban.widget', position: 'sidebar', order: 30,
    render: async () => h('p', null, t('acme.kanban.hello')) });

  // page in the admin area (/app/admin/kanban)
  registerAdminPage({ id: 'kanban', area: 'content', label: () => t('acme.kanban.admin'),
    render: async (el) => { el.append(h('h1', null, t('acme.kanban.admin'))); } });
}
```

- Settings pages: `pluginSettingsForm('acme.kanban', [{ key: 'url', label: t('…') }, …])` creates an accessible form that stores the settings (values fixed by `config.yaml` are shown read-only) (types `text`, `secret`, `bool`, `number`, `list`, `map`, `select`, `textarea`, `image` – upload, the SHA-256 hash is stored, delivered under `/api/v1/files/{hash}` –, `color` – `#rrggbb`, `groups` – ids of groups, chosen with the group picker, `file` – an uploaded file of any kind, stored as its SHA-256; `accept` narrows the choice). A `bool` field with `disabled: true` cannot be switched on (greyed out; one that is on stays usable to switch it off). `MAPPING_FIELDS()` adds the group and role mapping.
- **Discard outdated answers:** if you start a request on every input (search, person search), protect the display with `newest()`: create `const fresh = newest();` once, call `const current = fresh();` in the load function and `if (!current()) return;` after the `await`. Otherwise an older, slower answer can overwrite the result of a newer one.
- Uploading files: `uploadFile(file)` delivers `{hash, name, mime, size}`.
- Choosing categories and elements with "Create new": `categorySelect({ selected, perm, noneLabel, allowCreate, onChange })` (`.field(label)` delivers the labelled field), `elementSelect({ selected, allowCreate, type, onChange })` (search across all categories), `newCategory(parent, done)`, `newElement(category, done)`.
- `watchButton(type, id, title)` (watch), `feedButton(apiPath, title)` (feed dialog with personal link) and `feedURL(path, format)` for own feeds or subscriptions.
- The SDK (`web/src/coreplugin.ts`) provides DOM helpers (`h`), API client (`api` with CSRF header), translations (`t`, `pick`), accessible building blocks (`field`, `textInput`, `select`, `checkbox`, `button`, `formDialog`, `confirmDialog`, `openDialog`), `toast`/`announce` and `navigate`.
- Create DOM with `h()`. Never use `innerHTML` for user data; use `trustedHTML()` only for HTML the server has rendered and sanitised.
- **Accessibility:** every input field needs a label (`field()`), icon buttons an `ariaLabel`, dialogs go through `formDialog`/`openDialog`. The CI checks all pages with axe-core for WCAG 2.2 AA and checks that no control is covered by another element; images need a reserved size ([accessibility checks](security-testing.md#accessibility-checks)).
- Editors of other types can be reused and extended with `getEditor('core.html')` (see `example_notice/web/index.ts`).
- **Nothing moves while a page loads:** the router shows a view once the blocks of its positions are rendered, so a block's `render` should return its final layout (load data before returning). An editor or block that finishes its layout later, while the view is being built, registers the promise with `holdView(promise)` (at most 1.5 s). Text that changes later keeps the room of its longest version. The browser tests measure the layout shift (limit 0.05 per page).
- **Formatting toolbar of an editor:** if the editor has a toolbar, it puts it into `ctx.toolbarHost` when that is given (`ctx.toolbarHost.replaceChildren(toolbar)`), not above its surface. The editing page places it as the block `core.editor.format` (above the content, in the side column, below the content or hidden). Hand the toolbar of another mode over again, or empty the host when a mode has none. `EditorContext.tools` names the buttons the site or category shows (names like `strong`, `link`, `table_edit`; missing or containing `*`: all); `toolShown(ctx.tools, name)` checks one button.
- **Widgets:** an element type can output a placeholder `<div data-ew-widget="acme.board" data-element="42"></div>` in the HTML rendered on the server. `registerWidget('acme.board', async (el) => { … })` makes it interactive (see `workflow_process/web`).
- **Areas below pages:** `registerElementExtension({ id, order, render: async (element) => node })`, e.g. comments.
- **Own pages:** `route('/app/my-plugin', ({ main }) => …)` registers a route in the frontend. Pages of the interface always lie under `/app/`: the rest of the top level belongs to content (a test refuses other routes).
- The frontend does not depend on a framework and has no runtime dependencies. Keep plugins just as lean.

### Templates

```ts
registerTemplate({
  id: 'acme.theme',
  extends: 'theme.wiki',      // inherit the layout ...
  className: 'acme-theme',          // ... and only adapt it with CSS
});
```

An own layout delivers `layout: (ctx) => ({ root, main })` and places positions with `ctx.position('sidebar')`. A layout is replaced when the page changes template (another category, new settings): listeners on `window`, `document` or a media query pass `{ signal: ctx.signal }`, and what it sets outside its own elements (a class on `<html>`) it undoes in `ctx.signal.addEventListener('abort', …)`. If possible use the usual names (`top-bar`, `header-nav`, `header-tools`, `sidebar`, `sidebar-bottom`, `content-top`, `content-bottom`, `footer`, `footer-1` … `footer-4`, `hero`), so menus and blocks stay in a fitting place when the template changes; readable names come from the translations `position.<name>`, the template name from `template.<id>`.

**Positions a template brings:** a template names every position it offers in its manifest, `template_positions`: those of its areas (`header-tools`, `sidebar` …) and those of an element page (`element-…`), which is read and edited in one layout. A template that `extends` another has that one's positions too. Every template brings `element-content`, `element-toolbar` (with "Edit") and the areas of the editing: `element-info` (info bar: notes on the page, problems before saving), `element-format` (formatting bar), `element-properties` (properties), `element-fields` (required fields) and `element-controls` (control panel: saving); the kernel refuses a manifest without them, so nothing typed can get lost. While a page is read, the areas of the editing are empty and take no room. The positions of a category page (`category-…`) and of the own dashboard (`dashboard-…`) are the core's, not a template's. The core shows a page only with the positions its template has, the placement offers only those, and the server refuses a block at another position (`400`). `GET /api/v1/site` lists them per template of code (`templates[].positions`). **Layout of an element page:** the core builds a page of rows of areas, each with positions of the page ([`web/src/core/pageLayout.ts`](../../../web/src/core/pageLayout.ts)). A template sets it with `registerTemplate({ pageLayout })`; a template that extends another inherits it; without one the layout of the core applies (`DEFAULT_PAGE_LAYOUT`). The page uses only the positions its template brings; a required position missing in it is added at the end. The areas of a row stand side by side; what has no room goes to the next line. An area with a width of its own keeps it; the area with the content is at least 24 rem wide. A template of data brings the positions of its areas and, under `page`, the layout of its element page (without `page`: the layout of the core with all positions). The template of the page applies while it is built, also when a category has its own (`activeTemplate()`). A block of an element page shows while the page is read; `registerSlot({ editing: 'only' })` shows it only while the page is edited (the parts of the editing), `editing: 'also'` in both cases (the info bar); the option `on_edit` of a placement ("Show while editing", in the row of the placement) shows any other block while editing too.

Widgets can appear at a fixed position (`registerSlot({ position: 'sidebar', … })`) or at all positions (`position: '*'`, `render(position)` gets the name, see `core_menu` and `core_blocks`). For selection lists `positionOptions()` delivers the positions of the active template, `activeTemplate()` the template of the current page (categories can have their own; on a change the shell rebuilds the frame and moves the content, positions are filled again – so always scope template CSS with the own `className` on `body`). Required: skip link to the content, landmarks (`header`, `nav`/`aside` with `aria-label`, `main#main[tabindex=-1]`, `footer`). Set colours with the CSS variables `--ew-*` (contrast ≥ 4.5:1).

**Colours in plugins:** blocks and plugins always take their colours from the variables `--ew-*` in `web/src/styles/base.css`, never as fixed values. Only then do they fit every template and the dark colour scheme (class `ewc-dark`), which sets the same variables with dark values. For states there are ready pairs (e.g. `--ew-status-green-bg` and `--ew-status-green-text`, `--ew-danger-bg` and `--ew-danger-text`), for parts that stay dark in both schemes `--ew-inverse-*`. `web/tests/unit/themecolors.test.ts` checks the contrasts of both schemes. `web/tests/unit/csscolors.test.ts` counts fixed colours; their number per file may only become smaller (`csscolors-baseline.json`). Shadows and `transparent`, `currentColor` and `inherit` stay allowed.


### Settings of a template {#template-settings}

A template declares the settings it offers in the manifest of its plugin, under `"template_settings"`: colours, fonts, logos, texts, links and options. Administrators change them under *Administration → Templates → Edit → Settings*, with the defaults shown, a way back to each default and a live preview. Each listed template has its own values, also a variant that `extends` another. A variant without its own list uses the list of the template it extends, but keeps its own values.

```json
"template_settings": [
  { "key": "primary_color", "kind": "color", "group": "colors", "default": "#0a3760", "contrast_on": ["#ffffff"],
    "css_vars": ["--ew-primary", "--ew-link"], "scheme": "light",
    "label": { "en": "Accent colour", "de": "Akzentfarbe" } },
  { "key": "logo", "kind": "image", "group": "logos", "role": "logo",
    "label": { "en": "Logo", "de": "Logo" }, "help": { "en": "PNG, WebP or JPEG.", "de": "PNG, WebP oder JPEG." } },
  { "key": "logo_height", "kind": "number", "group": "logos", "default": 56, "min": 24, "max": 120, "step": 1,
    "label": { "en": "Logo height (pixels)", "de": "Logo-Höhe (Pixel)" } },
  { "key": "header", "kind": "select", "group": "header", "default": "overlay", "options": ["overlay", "solid"],
    "label": { "en": "Header", "de": "Kopfbereich" },
    "option_labels": { "overlay": { "en": "Over the image", "de": "Über dem Bild" }, "solid": { "en": "Always white", "de": "Immer weiß" } } }
]
```

- **Kinds:** `color` (`#rrggbb`), `font` (one of its `options`: `system`, `inter`, `poppins`, `source-sans`, `serif`, `mono`; administrators may also choose an own font of the template designer), `image`, `number` (with `min` and `max`), `select` (with `options`), `bool`, `text` (up to `max_len` characters, default 200), `link` (a path in the wiki `/…` or an `https://` address).
- **Groups**, in the order of the form: `colors`, `fonts`, `logos`, `header`, `content`, `footer`, `layout`.
- **Roles of logos:** `logo` (the wide logo), `logo_on_dark`, `mark` (the mark alone, for narrow screens and small places), `mark_on_dark`. Declare every logo your template shows. Other images (a start image, a banner) have no role.
- **Defaults:** every setting except an image needs a `default`. An image has none: without an uploaded image the template shows its own.
- **Images:** only uploaded PNG, WebP and JPEG files (no SVG: it can contain scripts). The server reads their size when they are saved.
- **Default from another setting:** `default_from` names a setting of the same kind and scheme whose value this one takes while none is stored (the headings of the wiki template follow the colour of the text). A value chosen for it always counts, also one equal to `default`.
- **Contrast:** `contrast_on` lists the colours a colour is shown on (other colour settings by key, or `#rrggbb`). The form warns while the contrast is below 4.5:1, and saving refuses a changed colour below it, naming the nearest colour that passes (the same check as for templates of data). The defaults of a template must pass.
- **CSS variables:** `css_vars` lists the CSS variables a colour, font or number is written to (a number with its `unit`: `px`, `rem`, `em` or `%`); `scheme` limits them to the `light` or `dark` colour scheme. The core sets them while the value differs from the default, so the template keeps its own look by default and needs no code for them. Without `template_look_root` they go on `<body>` (the variables `--ew-*` of the core); with it (one class, such as `".ewcms-app"`) on the element where the template defines its own variables. When `--ew-primary` changes, the core derives `--ew-primary-hover`.
- **Default images:** `default_src` names the image the template ships (shown in the form as the default); a template of data names its uploaded logo (`/api/v1/files/HASH`).
- **Checked on the server:** every value is checked against the description before it is stored (`internal/tplsettings`). A list with an error stops the plugin from starting. Stored values the template no longer declares, or that no longer fit, are left out.

The layout gets the effective values in the field settings of its context (images as `{ src, width, height }`; `imageSetting(v)` returns such an image or `null`). Blocks of a template that are drawn later (such as a start image at a position) read them with `shownTemplateSettings()`. Give every image its `width` and `height`, so it reserves its room before it loads:

```ts
layout: (ctx) => {
  const logo = imageSetting(ctx.settings.logo);
  const brand = logo ? h('img', { src: logo.src, width: logo.width, height: logo.height, alt: state.site.name }) : brandHeader('acme-logo', 44);
  // …
}
```

**Templates of a plugin that are not plugins** (like the templates of data of `core.template`, ids `plugin-id/…`) declare their settings in code: the `content.TemplateSource` of the plugin also implements `content.TemplateSettingsSource`. `TemplateSettings(ctx, id)` returns the description and a check of the effective values that runs before each change is stored (400 with its text) and in the preview (the answer then names it in `problem`). The templates of data describe their design values with the design as the defaults and check the design with the values like a saved design (`plugins/core_template/settings.go`); in the browser the engine turns the values into the tokens (`plugins/core_template/web/settings.ts`). In the address, the `/` of such an id is written as `%2F`.

The live preview asks `POST /api/v1/admin/templates/{id}/settings/preview` for the values and CSS variables of a draft (checked, not stored). The values come from `GET /api/v1/templates/{id}/settings` (those of the template of the site come with `/api/v1/site`). Administrators change them with `PUT` and `DELETE /api/v1/admin/templates/{id}/settings` or `ewiki templates settings set|reset`.

## UI texts

`locales/en.json` (reference) and further languages contain flat keys. Prefix them with the plugin ID:

```json
{ "acme.kanban.hello": "Hello {name}" }
```

In the code: `t('acme.kanban.hello', { name })`.

**Plural forms:** texts with a number get one key per CLDR plural form with the ending `_zero`, `_one`, `_two`, `_few`, `_many` or `_other` (`_other` is required). English and German need `_one` and `_other`, other languages add their forms (Polish `_few`, `_many`). The parameter `count` (or `n`) chooses the form – in the frontend through `Intl.PluralRules`, in the backend through the CLDR rules of `golang.org/x/text`:

```json
{ "acme.kanban.cards_one": "{n} card", "acme.kanban.cards_other": "{n} cards" }
```

```ts
t('acme.kanban.cards', { n: list.length })          // "1 card", "3 cards"
```

```go
host.T(ctx, lang, "acme.kanban.cards", map[string]string{"n": strconv.Itoa(n)})
```

Do not use these endings for other purposes (`…_other` would be read as a plural form). For ordinal numbers such as "step {n}" a simple key is enough.

**`en.json` is required** as soon as a plugin brings locale files (otherwise it does not start); further languages may only contain keys that exist in `en.json`. The core and the bundled plugins deliver English and German. Missing translations appear in the admin area with a progress display (also per plugin) and can be completed there or exported as JSON, XLIFF 2.0 or PO and imported again. If you change an English text in an update, the translations of this text made in the administration are marked as *outdated*.

**Plain language:** short, clear sentences; German addresses the reader with „Sie“ (`TestGermanFormal`). `TestReadability` (`internal/i18n`) checks all UI texts and server messages in both languages: at most 20 words per sentence (a sentence ends with `.` `!` `?` `;` or `:`; placeholders, code, addresses and paths count as one word) and at most 22 letters per word (a longer German compound reads better split: „Stand der Übersetzung“, not „Übersetzungsfortschritt“). Older long sentences are listed in `internal/i18n/testdata/readability-baseline.json`; the list only gets shorter.

### Labels per instance {#instance-labels}

Element types with instance permissions (a blog, a FAQ …) can let each instance change the texts of its controls: list the keys in `plugin.json` under `"instance_labels"` (they must exist in `en.json`; no plural texts). The texts of one instance are stored as UI texts with the key `<key>@<plugin>/<instance>` in every active language – never in the instance itself – and fall back to the plugin's text. Those who manage the instance change them under *Labels* on the page (`GET`/`PUT /api/v1/elements/{id}/labels`); administrators of all translations also see and change them in the translation list, export and import – but only for instances they may view. In the frontend, `instanceLabels(id)` returns the lookup:

```ts
const tl = await instanceLabels(id);
button(tl('acme.board.new_card'), add);
```

They are not part of the texts everybody loads (`/api/v1/i18n/{lang}`), so the labels of an instance in a protected category stay protected.

## Building, testing, publishing

```bash
go run ./tools/genplugins     # add the plugin to plugins/all/zz_generated.go
./scripts/build.sh
go test ./plugins/acme_kanban/
EWIKI_TEST_DATABASE_URL=… go test ./internal/server/   # checks among other things that every API route is used in the frontend
```

Publishing: a Git repository whose root is the plugin directory (`plugin.json` in the root), with version tags (`v1.0.0`). Installation: `ewiki plugin install github.com/acme/ewiki-kanban --ref v1.0.0` or through the catalogue.

The Go package of the plugin belongs to the module `github.com/mtsonline/enterprisewiki` and is therefore a core plugin: imports from `internal/…` are allowed, including `internal/coreplugin`. This interface changes together with the core and has **no stability promise**. Plugins that should keep working across versions of the wiki will be built as their own process on the stable SDK (directory `sdk/`, own module under Apache-2.0, under construction).

### Properties in own plugins

`core_properties` provides `Query`/`Run` (filter, sorting, groups with the permissions of the caller), `ParseSources`, `ParseFilters`, `QueryOf(params)` and `RenderTable(ctx, query)` (example: `plugins/content_propdb`). Through the API: `POST /api/v1/x/core.properties/query` (rows or groups), `…/report` (parameters of the macro), `…/query.csv`, `GET/PUT …/elements/{id}` (values: `{"values": {…}, "free": {key: {type, label}}}`), `…/defs` (definitions), `…/history/{id}`.
