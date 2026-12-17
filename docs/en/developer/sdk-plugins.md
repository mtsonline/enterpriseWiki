# Developing SDK plugins

An **SDK plugin** runs as a process of its own, confined by the wiki, and talks to the wiki only through the stable contract `ewiki.plugin.v1` (gRPC over Unix sockets). It uses only the SDK in `sdk/` (its own Go module under Apache-2.0), never the wiki's internal packages. Core plugins, which are compiled into the wiki, are described in [plugins.md](plugins.md).

**State:** SDK plugins run in the **development mode** of a wiki (program and manifest in `config.yaml`) or are installed as signed packages (see *Packaging*). The host offers the capabilities `host@1` (permission checks and settings), `actions@1` (requests to the plugin's actions), `events@1` (events of the wiki; consequences go through the outbox of the own database), `people@1` (people and groups, see below) and `content@1` (pages and categories, see below). `GetLicense`, `Status`, `Translate` and `Events.Enqueue` answer *unimplemented* for now. Files and the other extension points of the contract are not available yet. The roadmap lists the next steps.

## What you need

- Go (the version of `sdk/go.mod`) and a checkout of the repository. The SDK is not published as a module yet: build your plugin inside the `sdk` module (as `sdk/examples/hello` does) or point a `replace` directive in your `go.mod` to `sdk/` of the checkout.
- A Linux server with Landlock in the kernel. The wiki starts no plugin without it, unless the operator sets `plugins.sandbox: off` (see the administrator's guide on plugins). A seccomp filter locks network and signals on every kernel (see below).
- A wiki you may configure (`config.yaml`), for example one started with `./scripts/build.sh` and `./bin/ewiki serve`.

## Making a new plugin

`ewiki-plugin new` makes a plugin that builds at once and passes `lint` and its own tests:

```bash
(cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin)
ewiki-plugin new --sdk "$PWD/sdk" --author "Acme" acme.timesheet ../acme.timesheet
cd ../acme.timesheet && go mod tidy && go test ./...
ewiki-plugin lint .           # with --strict the rules of the project are errors
ewiki-plugin test .           # starts the plugin as the wiki does
```

- **`new`** writes `plugin.yaml` (a permission, an action `GET hello`, every text in English and German), `main.go`, `main_test.go` (also a test that builds the plugin and starts it as the wiki does, with `plugintest`), `go.mod` (with a `replace` to the SDK while it is not published) and a `README.md` with the next steps. It never writes into a directory that is not empty; the id must follow the namespace rule, `core.` is the core's.
- **`lint`** reads `plugin.yaml` exactly as the wiki does (`manifest.Load`) and names every finding with its file and what to do. It also checks:
  - every text in English and German, also the titles of the settings (`x-ewiki-i18n`);
  - a permissive licence;
  - migrations numbered without a gap and only with a database of their own (`database: true`);
  - no private key, no `.key` file and no token in the directory;
  - `gofmt` and `go vet`.

  Texts and licence are warnings for plugins of other vendors; `--strict` makes them errors (as they are for the project's own plugins).
- **`test`** builds the plugin (or takes the program from `--program`) and starts it as a real process, as the wiki does. It checks:
  - the handshake: start secret, plugin id and the SHA-256 of `plugin.yaml` (a program built with another `plugin.yaml` is refused);
  - `Start` and `Ping` (the state must be OK);
  - every `GET` action without path or required parameters, called as a signed-in person: the status must be `success_status`, the answer must match the response schema;
  - `Stop` and the end of the process when its standard input closes.

  Actions that change data or need parameters are checked by the plugin's own tests; package [`plugintest`](../../../sdk/plugintest/plugintest.go) (`Start`, `Do`, `Close`) is made for that. Permissions, the proxy and the host's services are checked only by a wiki. A plugin with its own database gets a schema with `--database URL` in which the migrations have already run.
- `pack` builds the package from the program, not from the sources (see [Packaging](#packaging)); the `README.md` of the new plugin names the commands.

## The example plugin

[`sdk/examples/hello`](../../../sdk/examples/hello) is the smallest complete plugin and the one the wiki's tests start as a real process. Start from a copy of it. It has two files:

```
main.go       the program: handshake, life cycle, actions
plugin.yaml   the manifest, also embedded in the program (go:embed)
```

The program calls `plugin.Serve` with its id, version and manifest. The host checks that the manifest the program was built with is the one it loaded.

```go
//go:embed plugin.yaml
var manifest []byte

func main() {
	err := plugin.Serve(plugin.Info{ID: "acme.board", Version: "1.0.0", Manifest: manifest},
		func(h *plugin.Host) pluginv1.PluginServer { return &board{host: h} })
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
```

`board` embeds `pluginv1.UnimplementedPluginServer` and answers what it needs: `Start`, `Stop` and `Ping` for the life cycle, `HandleHTTP` for its actions, and `ValidateSettings` and `SettingsChanged` if it has settings.

## The manifest

`plugin.yaml` describes everything the host checks before the plugin sees a request. The host refuses a manifest with unknown fields, names outside the plugin's namespace, or paths that leave the plugin's part of the API. `manifest.Load` in the SDK runs the same checks, so a unit test of your plugin can load its own manifest.

**Fields this wiki offers:** the contract describes more than the host offers yet. This wiki acts on `manifest_version`, `id`, `version`, `name`, `description`, `author`, `homepage`, `license`, `sdk`, `requires`, `optional`, `serves`, `grants`, `permissions`, `limits`, `settings`, `actions`, `notification_kinds`, `database`, `events`, `element_types`, `macros`, `jobs`, `kinds` (the kinds of the core plugins; the administration orders by the first), `keys`, `personal_data`, `person_data`, `element_data`, `link_previews`, `property_types`, `editor_commands`, `content_policies`, `publish_options`, `notification_channels`, `form_field_types`, `workflow_steps`, `workflow_conditions`, `workflow_triggers`, `templates`, `content_kinds`, `upload_scanner`, `thumbnails`, `source_kinds`, `audit_sink`, `analytics_reports`, `ui` (ways 1, 2 and 3 on the places `settings`, `admin.page`, `global.page`, `dashboard.tile`, `admin.dashboard.tile`, `element.panel`, `element.action`, `space.sidebar` and `macro.island`), `emits`, `settings_per_site`, `resources`, `connections` and `languages` (without language packs). A manifest that sets any other field (for example `languages`) is refused with the name of the field, never accepted and left without effect. The list grows as the host learns more; `checkManifestFields` in `internal/sdkplugins/manifestfields.go` holds it, and a test makes every new field of the contract a decision.

- **`id`, `version`, `name`, `sdk`:** the id has at least two parts (such as acme.board) and never starts with `core.`. Every permission, action and setting carries it as a prefix.
- **`permissions`:** the plugin's own permissions. `SCOPE_GLOBAL` permissions are given to roles. `SCOPE_CATEGORY` permissions are given in the rules of a category; `presets` adds them to presets such as `reader`. Permissions for instance administrators belong to the core.
- **`grants`:** what the plugin asks the administrator for, each with a `reason`: network targets such as `net:api.example.com` (port 443) or `net:api.example.com:8443`, and the grants of the outbox and of events (`audit.write`, `notify.send`, `mail.send`, `content.read`, `users.read`), of content (`content.read`, `content.write`), and those of people and groups (`users.read`, `groups.read`, `emails.read`).
- **`requires`, `optional`:** the capabilities the plugin needs, such as `host@1`, and those it uses if present. A plugin whose `requires` names a capability the wiki does not offer does not start; the administration shows the reason, and a package with it is refused when it is submitted. The plugin learns the offered capabilities in the handshake (`Host.Capabilities`).
- **`serves`, `macros`, `element_types`:** extension services of the plugin. Of these the host calls only `Macros`, `ElementTypes`, `Privacy`, `LinkPreviews`, `PropertyTypes`, `EditorCommands`, `ContentPolicy`, `NotificationChannel`, `FormFields`, `WorkflowSteps`, `WorkflowConditions`, `WorkflowTriggers`, `Templates`, `UploadScanner`, `Thumbnails`, `SourceResolvers`, `AuditSink`, `Views`, `Analytics` and `Exporter` yet; a manifest with another one is refused for now. With `serves: [Macros]` the plugin lists its blocks for pages under `macros` (`name`, `label`, `description`, `group`, `params` as a JSON schema, `rendering: RENDERING_STATIC`) and answers `RenderMacro` (in Go: embed `pluginv1.UnimplementedMacrosServer` and implement `RenderMacro`; `plugin.Serve` then registers it). In a page a block is written with the plugin id: `::acme.board.card{title="Plan"}`. The host checks the settings against the schema before the plugin sees them and builds the dialog of the editor from it. It asks without a person: the result is the same for every reader, so make nothing depend on who reads (that belongs in your actions, which check the person). It cleans the HTML (no scripts, styles, forms or pictures from other sites), limits its size (`core.plugins.sdk_macro_kb`) and the time (`core.plugins.sdk_macro_seconds`), and keeps it for `max_age_seconds`, at most `core.plugins.sdk_macro_cache_seconds`. If the plugin fails or is too slow, readers see a note instead of the block. **Live blocks** (`rendering: RENDERING_LIVE`, `island: <view>`) name a view under `ui` at the place `macro.island` (see views below). Their HTML stays for everyone (print, search, without JavaScript); with the grant `ui.slot:macro.island` the wiki wraps it, and the browser of a signed-in reader draws the view there when it comes into view (at most `core.plugins.sdk_islands_per_page` a page, 20). The view gets `{"element": <id>, "macro": {settings}}`: the browser names only the page and the number of the block, and the wiki reads the settings from the page as the reader may see it and checks them against the schema. A live block is not inline. Blocks with a body are not supported yet.
- **`element_types`:** element types of the plugin. Each builds on `core.html` (`extends: core.html`; others are refused for now): the editor, the search, versions and export of pages are reused. `body` is the JSON schema of the plugin's own fields (types text, number, yes/no, choice, date, link); the host builds the form below the editor from it, so no code of the plugin runs in the browser. The body of such an element is `{"format", "source", "fields"}`; the host types the values of the form and checks them against the schema. With `validate: true` it then asks `ValidateElement` (problems with `field` and `message` refuse the save), with `render: true` it asks `RenderElement` and keeps the answer, cleaned like blocks and limited like them, with the version (in Go: embed `pluginv1.UnimplementedElementTypesServer`; `plugin.Serve` registers it; `serves: [ElementTypes]`). Both are asked without a person: the result is the same for every reader. Reading never asks the plugin: the page shows the text and what was rendered when it was saved, also while the plugin is stopped. Saving needs the plugin running when it checks or renders, and is refused with a clear message otherwise. A type is named `<plugin-id>.<name>` (or the plugin id). Instance labels are not supported yet.
- **`settings`:** a JSON schema of the plugin's settings. The administration builds its form from it.
- **`actions`:** the plugin's API, see below.

## Actions

Every action is reached at `/api/v1/x/<plugin-id>/<path>` and has an id, a method, a path and exactly one rule for the caller:

```yaml
actions:
  - id: acme.board.cards.move
    category: CATEGORY_ACTION
    method: POST
    path: boards/{board}/cards/{card}/move
    summary: {text: {en: Move a card, de: Eine Karte verschieben}}
    permission: {key: acme.board.edit, scope: SCOPE_CATEGORY, category_param: board}
    path_params:
      json: '{"type": "object", "properties": {"board": {"type": "string", "pattern": "^[1-9][0-9]{0,17}$"}, "card": {"type": "string"}}}'
    body:
      json: '{"type": "object", "additionalProperties": false, "required": ["to"], "properties": {"to": {"type": "string"}}}'
    safety: {changes: true}
    success_status: 200
```

- **Who may call:** `permission` (a key of the core or of the plugin), `signed_in: true` or `public: true`. The host checks it for exactly the identity of the request, so the limits of an API key and of `--as` hold.
- **Permissions on a category:** with `scope: SCOPE_CATEGORY`, `category_param` names the path or query parameter that holds the category id, or `element:<name>` for an element id. The host answers 404 for what the person cannot see and 403 if only the permission is missing. A field of the body cannot name the category yet.
- **Input:** `path_params`, `query` and `body` are JSON schemas. Path and query values are strings. Invalid input gets 400 from the host and never reaches the plugin. A schema cannot load other documents.
- **Safety:** `safety.changes` marks an action that changes something; GET and HEAD actions may not change anything, because they have no CSRF protection. The host writes every changing call to the audit log, and every call by another method than GET or HEAD in any case. `safety.recent_sign_in` makes an action critical: it runs only after a sign-in in the last 15 minutes or from the command line on the server, never with an API key.
- **Inbound endpoints** (`category: CATEGORY_PROTOCOL` with `inbound`): another system calls them, for example a chat service; only `POST` or `PUT`, without `permission`, `signed_in` and `public`. Sessions, API keys and the CSRF header do not count there, only the signature. The host checks every request before the plugin sees it:
  - `verification`: `VERIFICATION_HMAC_SHA256` (hex), `VERIFICATION_ED25519` (public key and signature in hex) or `VERIFICATION_TOKEN`. JWT and the check by the plugin itself are still refused.
  - `signature_header`, optionally `timestamp_header` (Unix seconds, at most `tolerance_seconds` old, default 300, at most 900). `signed_payload` from `{timestamp}`, `{body}` and fixed text, default `{body}`.
  - `key_setting` names a field of the settings whose name marks a secret (`…secret`, `…_key`, `…token`, `…password`); it is masked and sealed by the vault. Without a value the endpoint takes nothing.
  - A signature that came before is refused: with a timestamp for twice the tolerance, otherwise for `core.plugins.sdk_inbound_replay_hours` (24). A token cannot offer this.
  - At most `core.plugins.sdk_inbound_per_minute` (600) requests per endpoint and minute, on each server.
  - `pass_headers` (at most 10) hands further headers on, never `Cookie`, `Authorization`, `Host` or what a proxy adds.
  - Refused requests get 401 and are in the audit log with the reason (`plugin.inbound.refused`), accepted ones as `plugin.inbound`. The administration of plugins shows each endpoint with its address, the last accepted and the refused requests (`GET /api/v1/admin/plugins/sdk/{id}/inbound`).
  - The plugin gets `KIND_SYSTEM` with the action as `system`; the call token carries no person, calls back have only the rights of the plugin's account. If the plugin refuses or does not answer, the signature does not count as seen: the other system may try again.
  - The example plugin `hello` has the endpoint `hook` (HMAC over `{timestamp}.{body}`, secret `hook_secret`).
- **Not yet supported** (the host refuses the manifest instead of skipping the check): size limits of their own (`safety.body_limit`; the expert settings `core.plugins.sdk_body_kb` and `core.plugins.sdk_answer_kb` apply).

## Answering requests

`plugin.ServeHTTP` turns the forwarded request into an ordinary `http.Handler` call. The path has the plugin's part of the API removed:

```go
func (b *board) HandleHTTP(s grpc.BidiStreamingServer[pluginv1.HttpRequestPart, pluginv1.HttpResponsePart]) error {
	return plugin.ServeHTTP(s, b.mux())
}

func (b *board) mux() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /boards/{board}/cards/{card}/move", b.move)
	return mux
}
```

- `plugin.Call(r.Context())` gives the person of the request (id, user name, display name; never the e-mail address) and the call token.
- The request carries no cookies, no `Authorization` header and not the caller's address. The answer may set only a fixed list of headers.

## Calling the host

`plugin.Host` is the client of the host. With `plugin.ForCall(r.Context())` a call acts for the person of the request; without it, for the plugin's own account, which has no permissions yet.

```go
res, err := b.host.CheckPermission(plugin.ForCall(r.Context()), &pluginv1.CheckPermissionRequest{
	Key: "core.category.edit", Object: &pluginv1.ObjectRef{Kind: "category", Id: board}})
```

- **Permissions:** `CheckPermission(s)` for keys of the core and of the plugin, globally or on a category or element of the request's site.
- **Settings:** `GetSettings` gives the plugin's own settings, secrets included, and its limits. The host has checked them against the schema; `ValidateSettings` adds the plugin's own rules, and `SettingsChanged` reports a change on every node.
- **Settings per site:** with `settings_per_site: true` (and settings) each site of the wiki has settings of its own. `GetSettings` with the site of the call (`plugin.Call(ctx).GetSite()`) gives that site's; what a site does not set, it has from the main site. `SettingsChanged` names the site (empty for the main site). Without it, the main site's settings apply on every site, and another site refuses to change them. The example plugin `hello` greets per site.
- **License, status:** `GetLicense` and `Status` are part of the contract, but the wiki answers them with *unimplemented* for now.
- **Texts:** a plugin brings its own texts in `locales/<language>.json`, named in the manifest under `languages` (`- {language: de, file: locales/de.json}`); English is required, as the fallback. The keys begin with the plugin's id; texts may hold `{name}` and plural forms (`…_one`, `…_other`). At most 50 languages, 2000 texts of at most 2000 characters per file, 256 KB per file. `Translate` gives texts in a language for a message of the plugin (an e-mail, a chat message): its own keys from these files (a language with a region falls back to its language, then to English), every other key from the wiki's interface texts as the site of the call translated them (with `plugin.ForCall`; without, the main site's), never another SDK plugin's. A key without a text comes back as itself; `count` selects the plural form. Language packs (`pack: true`, texts of the core and of other plugins) are refused: a plugin never changes other texts; language packs go into the folder `locales` of the wiki's data folder (admin documentation). The example plugin `hello` greets in German and English.
- **Other servers:** `Host.HTTPClient(timeout)` goes through the host's proxy and reaches only the confirmed `net:` targets. A plugin cannot open TCP connections of its own.

## Own database

With `database: true` in the manifest, the plugin gets a PostgreSQL database of its own, with a role of its own and a schema that belongs to it; database, role and schema have the same name. [`sdk/examples/notes`](../../../sdk/examples/notes) shows it: it keeps notes in a table of its own.

- **Migrations** need `database: true` in the manifest (a package with migrations but without it is refused: they would never run). They lie as `migrations/NNNN_name.sql` next to `plugin.yaml` (four digits from `0001`, lower case letters, digits and `_`). The host runs the new ones before every start, with the plugin's role, each in a transaction of its own, and records them in the table `ewiki_migrations` of the schema. Never change an applied migration; write a new one: a changed or missing applied migration switches the plugin off.
- **Connecting:** `Host.DatabaseURL()` returns the connection for any PostgreSQL driver, such as pgx with `database/sql`. It leads to a socket of the host in the plugin's directory, with a password for this process only. The search path is the plugin's schema; tables need no schema name.

```go
db, err := sql.Open("pgx", host.DatabaseURL()) // import _ "github.com/jackc/pgx/v5/stdlib"
```

- **Limits** are set by the host; the plugin cannot lift them, not even with `SET`: connections at the same time (default 10; keep your own pool below), the time of a query (default 60 s) and of an open transaction without a query (default 60 s). Cancel requests of the driver do not reach the server; the host cancels on its own.
- Protocol 3.0 only, without TLS (the socket is local). There is no replication.

## Outbox: consequences in the wiki

What a change of the plugin should bring about in the wiki, the plugin writes into its outbox, in the same transaction as the change. So both count or neither: if the transaction fails, there is no entry; if it succeeds, the wiki takes the entry over exactly once, also after a crash. The outbox is the schema `ewiki_outbox` of the plugin's database; the plugin writes only through its functions and can neither read nor change its tables.

There are four kinds: entries in the audit log of the wiki (grant `audit.write`), notifications (grant `notify.send`), e-mails and list mail (grant `mail.send`). The grant is in the manifest (`grants`), confirmed by the administrator.

```go
tx, _ := db.BeginTx(ctx, nil)
tx.ExecContext(ctx, `INSERT INTO notes (text) VALUES ($1)`, text)
tx.ExecContext(ctx, `SELECT ewiki_outbox.audit($1, 'example.notes.note.add', 'note', $2, '{"author": "a"}')`, site, id)
tx.Commit()
```

- **`ewiki_outbox.audit(site, action, entity_type, entity_id, detail [, idempotency_key [, ordering_key]])`:** `site` is the name of the site (from the call: `plugin.Call(ctx).GetSite()`). `action` begins with the plugin's id and a dot. `detail` is a JSON object; the function refuses fields whose name looks like a secret (`password`, `secret`, `token`, ending in `_key`) and the field `plugin`. The audit log shows the entry under the plugin's account `<plugin-id>@plugin`, never under a person, and `detail` gets the field `plugin`.
- **`ewiki_outbox.notify(site, kind, people, groups, title, body [, link [, object_kind, object_id [, idempotency_key [, ordering_key]]]])`:** a notification in the bell and, depending on the person's settings, by e-mail. `kind` is in the manifest under `notification_kinds` (`<plugin-id>.<kind>`, with a label per language); people switch the e-mails of each kind on and off in their profile, `email_default` sets the default. `people` and `groups` are ids (`bigint[]`, at least one together, at most 1000 people and 100 groups); the wiki resolves groups when taking the entry over, only active accounts get something, at most as many as the expert setting `core.plugins.sdk_notify_recipients` allows (default 10,000; beyond it the entry fails). `title` and `body` are plain text per language (`{"de": …, "en": …}`; a title of 1 to 200 characters, a text of at most 2000); everyone gets their language, else English. `link` is a path in the wiki (`/c/5`, never another address). If the entry names an object (`element` or `category` with its id), only people who may see it get it; if the element was deleted, nobody. The sender is the plugin.
- **`ewiki_outbox.mail(site, people, groups, subject, body [, idempotency_key [, ordering_key [, addresses [, html [, attachments]]]]])`:** an e-mail through the wiki's queue, with its sender and signature. Recipients are people and groups of the wiki (ids as with `notify`); every active person with an address gets a message of their own in their language. At most as many recipients as `core.plugins.sdk_mail_recipients` allows (default 10,000). `subject` (1 to 200 characters, one line) and `body` (1 to 20,000 characters) are plain text per language. Anything beyond that an administrator must allow for the plugin, each on its own (the plugin's settings in the administration), else the function refuses the entry: `addresses` (up to 100 addresses that belong to no person of the wiki; each gets a message of its own in the wiki's default language), `html` (per language; the wiki cleans it: formatting, lists, tables and links only, no images) and `attachments` (1 to 10 objects `{"name", "content_type", "data"}`, `data` in Base64, within the size of an entry). Named arguments help: `ewiki_outbox.mail(…, addresses => '{guest@example.org}')`.
- **`ewiki_outbox.bulk_mail(site, recipients, subject, body [, html [, idempotency_key [, ordering_key]]])`:** list mail to the plugin's subscribers, one portion per entry. An administrator must allow it for the plugin (*List mail to subscribers*); HTML also needs *HTML in e-mails*. `recipients` is a JSON array of up to `core.plugins.sdk_bulk_portion` objects (default 200, at most 1000) `{"address", "subscription", "lang", "vars"}`: the address, the plugin's number of the subscription (a positive integer that stays with it), optionally a language and up to 10 values (`{"name": "Ana"}`, each at most 200 characters). Every text must contain `{{unsubscribe_url}}`; the wiki fills in, per recipient, `{{email}}`, `{{unsubscribe_url}}` and `{{var.name}}` (escaped in HTML). Each recipient gets a message of their own; with an `https` address of the wiki it also carries `List-Unsubscribe` and `List-Unsubscribe-Post` (one click, RFC 8058). The page behind the address belongs to the wiki: whoever leaves there, the wiki records it and never again sends list mail of the plugin to that subscription. The plugin learns it as the event `core.mail.unsubscribed` (object `mail.subscription` with the number; subscribe in the manifest under `events`, grant `mail.send`). Someone who subscribes again needs a new number. The example plugin `notes` shows it all (`circular`).
- **`ewiki_outbox.event(site, type, object_kind, object_id, payload [, idempotency_key [, ordering_key]])`:** an event of the plugin (see *Events of the plugin*). `type` is in the manifest under `emits`. The object is an element, a category, a person (`element`, `category`, `person`) or a kind of the plugin (`<plugin-id>.<kind>`), with a positive id. `payload` is a JSON object; the wiki checks it against the schema in the manifest when taking it over.
- **Written twice:** a second entry with the same `idempotency_key` is skipped; the function then returns `false`.
- **Order:** the wiki takes over entries with the same `ordering_key` one after the other. A failed entry does not hold back the later ones.
- **Limits** (expert settings): size of an entry (default 64 KiB), waiting entries (10,000), new entries per minute (6,000). Beyond them the call fails, and so does the plugin's transaction.
- **Failures:** the wiki tries an entry up to ten times, with a growing wait. Then it is failed and not lost: an administrator tries it again or discards it. An entry whose grant is no longer confirmed, or that breaks the rules, fails at once. The wiki checks every entry again itself when taking it over.
- In the development mode, `grants` in `plugins.sdk_dev` confirms the grants: `[{program: …, manifest: …, grants: [audit.write, notify.send, mail.send, content.read, content.write, users.read, emails.read]}]`.

## People and groups

With the confirmed grant `users.read` (and `groups.read` for groups) a plugin reads people through `Host.People` (capability `people@1`). Pass `plugin.ForCall(ctx)`: the host answers with exactly what the person of the request may see. Without it the plugin's own account finds nobody.

```go
p, err := b.host.People.Resolve(plugin.ForCall(r.Context()), &pluginv1.ResolveRequest{Identifier: "ana@example.com"})
```

- **`Resolve`:** by e-mail address (only with `emails.read` and only an address the person may see), handle (`name@provider`), a user name that only one account has, or reference (`ewiki:user:42`). Who the person may not open answers `NotFound`, like nobody.
- **`GetPerson`, `Resolve`:** the card as on the person page (`profile_json`, without the photo), the e-mail address only with `emails.read`. Each card counts against `core.people.views_per_hour` of the person (`ResourceExhausted` when used up).
- **`ListPeople`:** only the references (id, handle, name) of active people the person may find, with a search of at least two characters (`InvalidArgument` otherwise; people with `core.users.manage` need none). Pages of at most 100, continued with `next_cursor`. `include_disabled` is refused.
- **`ListGroups`, `GetGroup`:** the groups the person may list; the member count only with `core.groups.manage`. **`ListMembers`** (also `ListPeople` with `group`) needs both grants and `core.groups.manage`.
- **`GetPersonData`, `PutPersonData`:** the plugin's own data about the person of the call (manifest `person_data`; see *Personal data* below). Another person, a guest or a call without a person (a job, an event) is refused.
- **Not yet:** `Person.groups`, `language`, `time_zone` and `last_seen_at` stay empty; `federated` finds only this wiki's people, because there are no partner wikis yet.

## Content

With the confirmed grant `content.read` a plugin reads pages and categories through `Host.Content`, and with `content.write` it creates, changes and trashes them (capability `content@1`). Pass `plugin.ForCall(ctx)`: the host answers with exactly what the person of the request may see, by the same rules as the API. Without it the plugin's own account finds nothing.

```go
e, err := b.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{
	Ref: &pluginv1.ObjectRef{Kind: "element", Id: "17"}})
```

- **`GetElement`:** an element the person may view, as `GET /api/v1/elements/{id}` shows it: title, type, category, tags, revision, times, address and the HTML for this person. `body_json` only with `with_body` and the right to edit. `updated_by` only where the person may open that person. A view is logged when the administrator logs views.
- **`ListElements`:** the elements of a category the person may view, in the order of the category, without hidden elements; with `recursive` also those of the subcategories, with `types` only those types (at most 20). Without the HTML and the body. Pages of at most 100, continued with `next_cursor`.
- **`GetCategory`, `ListCategories`:** a category, or the categories below a parent (none: the top level), as the navigation shows them. Top-level categories are spaces (`space`, `key`). `ListCategories` gives no address (`path`).
- **`CreateElement`** (grant `content.write`): as `POST /api/v1/elements`, with the right to create in the category, the checks of the element type and the wiki's limits. The title has exactly one language, which is the language of the page. With `idempotency_key` (up to 128 characters without spaces), a repetition within 24 hours returns the element created first instead of a second one. `draft` and `properties_json` are refused (*unimplemented*).
- **`UpdateElement`** (grant `content.write`): a new revision as `PUT /api/v1/elements/{id}`, with the right to edit. `base_revision` is required: if someone saved meanwhile, the answer is `Aborted` ("conflict"), and nothing is overwritten. What the request leaves out keeps its value; tags change only with `set_tags`. The language is that of the title, otherwise the original language.
- **`TrashElement`** (grant `content.write`): to the trash as `DELETE /api/v1/elements/{id}`; nothing is deleted for good.
- **Audit log:** changes keep the person as the actor and name the plugin as the way (`via` `plugin:<id>`).
- **Not found:** what the person may not view answers `NotFound`, like what does not exist.
- **`GetElementData`, `PutElementData`, `DeleteElementData`:** the plugin's own value on an element, kept by the wiki (manifest `element_data`, see below). Reading needs `content.read` and the right to view the element, writing and removing need `content.write` and the right to edit it.
- **Not yet:** past revisions (`revision`), `updated_since` and `properties_json` (stays empty). `QueryElements`, `ListRevisions`, `Search`, comments and `ResolveSource` answer *unimplemented*.

**Values on elements kept by the wiki (`element_data`):** a plugin keeps one value per element and key, for the element as a whole (not per language). Each key has the JSON schema of a flat object with `"additionalProperties": false` and is translated into fields when the plugin loads:

| Schema of a property | Field |
|---|---|
| `string` with `maxLength` (at most 10000) | text; above 500 characters a long text |
| `string` with `enum` | choice |
| `string` with `format: date` / `date-time` | day / time |
| `number`, `integer` | number |
| `boolean` | yes or no |
| `array` of strings | list |
| `integer` with `x-ewiki-type: person` / `page` | a person / a page by its number |

Whatever does not translate (objects, several types, a text without `maxLength`) is refused with the name of the property. `x-ewiki-column` (`state`, `day`, `at`, `person`, `num`, `ref`, `label`, each once and of a fitting type) gives a field to reports: the reports of the wiki (`GET /api/v1/data/<plugin>.<key>`) show only these fields, for elements the reader may view, and a search there looks only at the label. The other fields stay the plugin's. `title` (English) and `x-ewiki-i18n` (`{"de": {"title": …}}`, as for macros) name a field and the key; the fields keep the order of the schema. `PutElementData` writes a value: checked against the schema, at most 32 KB; `base_version` 0 creates it, otherwise it must be the version read (a conflict answers *aborted*). Every change is in the audit log (`plugin.element_data.put`, `.delete`) with the person and the plugin. Saving the element keeps the value; it goes when the element is deleted. With `portable: true` a copy of the element takes it, and so does an export of its space, without the fields of a person or a page (their numbers mean something else in another wiki); an import takes a value only where the key is known and the value still matches. Persons in these fields are erased with the person (see *Guided erasure* in the admin documentation). At most 20 keys, 50 fields each. The example plugin `notes` keeps a review mark on a page (`pages/{page}/review`). **Values per version:** an element type of the plugin may give values of its `element_data` with each version it renders (`RenderElementResponse.data`, at most 20). The wiki checks them like `PutElementData` (a value that does not match refuses the save) and keeps them with that version, in its language and in the same transaction; the next save of that language replaces them. Reports show them like the other values. The greeting card of the example plugin `hello` gives to whom, the mood and the stars.

**Link previews (`link_previews`, `serves: [LinkPreviews]`):** for addresses of another system the plugin says what is behind them: `Preview` answers a title (by language), a description and a status. Each entry has a `name`, the `connection` it reads with and up to 20 `patterns` such as `https://tracker.example.com/browse/*`: `*` stands for one part of the path, the host must be a host of the connection, plain http only to this computer. The wiki calls `Preview` with the call token of one person in `context` (in Go: `plugin.WithCall(ctx, req.GetContext())`, then `Host.ConnectionClient`), so the connection acts for that person only. In pages the block `link-preview` of the core shows it, in one of two ways the author chooses: *only for those allowed* (each signed-in reader with their own connection; only for connections of each person) or *stored for all* (read with the connection of the person who saves, kept with the page and shown to every reader with its date). Only the text is shown, cut to 200, 500 and 40 characters; `icon` and `macro_name` are not used yet. `max_age_seconds` limits how long a reader's preview is kept (at most 5 minutes). The example plugin `hello` shows the account of the sign-in service for its account pages.

**Property types (`property_types`, `serves: [PropertyTypes]`):** types of properties of pages, with the id `<plugin>.<name>` (`name`, `label` with English, `description`; at most 20). When a value is saved, before the transaction and without a person, the wiki calls `ValidateValue` (problems refuse the value with up to three of their messages; `value_json` is the normalised value) and `FormatValue` in each language of the wiki (`text`, at most 500 characters, and `sort_key`, at most 200). It keeps `{"value", "text": {language: …}, "sort"}`, with the sort key as the text lists sort and filter by, so it never asks the plugin to show a value; values stay readable when the plugin is gone. A plugin that is off or does not answer within 5 seconds refuses the value: nothing unchecked is kept. Not yet: options per property (`config`), the types in property blocks and as default values. The example plugin `hello` offers an ISBN with its check digit.

**Editor commands (`editor_commands`, `serves: [EditorCommands]`):** commands in the "/" menu of the editor (`kind: KIND_SLASH`; `name`, `label` with English, `params` as the JSON schema of an object; at most 20). The editor builds the form from `params` like the dialog of a block. The wiki checks the answers against the schema, then calls `RunCommand` with the call token of the person in `context` (in Go: `plugin.WithCall(ctx, req.GetContext())`), the selected text and the element. Only a signed-in person may run a command, on a page they may edit (or a new one); at most 30 a minute per person, 5 seconds each. The answer is Markdown (at most 64 KB), a block (`macro`: one of the plugin by its own name, or one of the core, with its parameters checked) or `none`. The editor inserts it like typed text; nothing is saved until the person saves the page, with all the checks of saving. Not yet: `KIND_TOOLBAR`, `KIND_PASTE`, `KIND_MENTION`, `icon` and `shortcut`. The example plugin `hello` has `/greeting` (Markdown) and `/greeting-block` (its block).

**Content policies (`content_policies`, `serves: [ContentPolicy]`):** checks before the title and body of a page or a comment are saved (`name`, `label` with English, `types` of elements, empty for all; `timeout_ms`; `refuse_on_timeout` as a suggestion; `needs_person`; at most 10). A policy sees all content that is saved, so the manifest must ask for the provider grant `content.inspect`; only when it is confirmed at the installation (or in `plugins.sdk_dev`) are the policies of the plugin listed and asked. The wiki calls `CheckContent` before the transaction with `policy`, `kind` (`element` or `comment`; for a comment `body_json` is `{"text": …}` and `element` the page), `type`, `title` and `body_json`, for every save: creating, saving, publishing a draft, restoring a version and comments, also through the API, the command line and the SDK. Drafts are checked when they are published. The plugin answers `VERDICT_ALLOW`, `VERDICT_WARN` or `VERDICT_REFUSE` with up to three `problems` (their `message` is shown to the person as text). A refusal saves nothing; a warning saves only when the person sends the change again accepting it; only an administrator overrides a refusal, with a reason. Both are in the audit log. The time is `timeout_ms`, at most the expert setting `core.plugins.sdk_policy_seconds` (default 3 s). A plugin that is off, too slow or answers without a verdict counts as refusing unless the administration chose *allow* for the policy (*Administration → Plugins*). The plugin sees the site and the language, but not who writes; only a policy with `needs_person` gets the person and a call token, and only after the administration confirmed it. **Setting properties (`sets_properties`):** a policy names the keys of the properties it may set (at most 20); the installation shows them. It sees the values of only these properties of the page (`properties_json`) and answers the values it sets in `set_properties_json`. For each property the administration chooses under *Administration → Plugins* whether the value is taken (default: not set), set where the property is defined for the page, or set and, where it is missing, defined in the category of the page (as text with the key as its name, in the name of the plugin, audit `via: plugin:<id>`; the administration can change it afterwards). A value set wins over what the person entered, without the person's rights on the property; the person is told (property, before and after, policy and plugin), and the audit log notes it (`content.policy_properties`). A property not defined for the page, computed, or with a value that does not fit its type is skipped and noted; the save goes on. Comments set no properties; a policy that refuses sets none. When only the properties of a page change (the properties panel, a report, a status), the policies that may set properties are asked with the stored title and body; their values win as in a save (nothing is refused or warned about, since the content does not change). Not yet either: `reads_files` (refused). The example plugin `hello` refuses "top secret" and warns about an IBAN.

**Publish options (`publish_options`):** choices in the dialog *Publish with options* (`name`, `label` with English, `description`, `config` as the JSON schema of an object; at most 10). The option is `<plugin>.<name>`; ticking it shows the fields of its `config`, built like the dialog of a block. The wiki checks the value against the schema when the person publishes or schedules, and in the transaction of the publication writes the event `core.element.published` for the plugin, with `object` the element, `actor` the person and the payload `{"option": name, "value": {…}}`; the plugin needs no subscription for it, and gets it only when the option was chosen. A scheduled publication keeps the choice until it is published. The options are listed with `GET /api/v1/publish-options`. The example plugin `hello` counts the greetings of its option `greet-readers`.

**Notification channels (`notification_channels`, `serves: [NotificationChannel]`):** the wiki's notifications delivered through another service, for example a chat (`name`, `label` with English, `description`; at most 5). Each person switches a channel on in the profile (off by default, because the texts leave the wiki); the switches per kind of notification apply as for e-mails. The wiki queues a notification in its transaction and calls `Deliver` from a job with the person (`id`, `username`, `display_name`; no e-mail address), title and text in the person's language, the address, the kind, a `delivery_id` and a call token of the person in `context` (to use the person's connection). Answer `RESULT_DELIVERED`, `RESULT_RETRY` (the wiki waits 1, 2, 4 … minutes, at most 8 tries, then drops it; the notification in the wiki stays) or `RESULT_NOT_REACHABLE` (the wiki switches the channel off for the person, with your `message` as the reason, and tells them in the wiki). 10 seconds per delivery. The example plugin `hello` has the channel `log`.

**Form field types (`form_field_types`, `serves: [FormFields]`):** field types for forms with the id `<plugin>.<name>` (`name`, `label` with English; at most 20; no options per field yet). The form editor offers them; in the form they are a line of text. When a form is submitted, the wiki calls `ValidateField` for every non-empty value, without the person, with the language of the form in `context` (5 seconds): `problems` refuse the value as a problem of the field (their messages are shown there), `value_json` is the value kept. A plugin that is off or does not answer refuses the submission as a whole (`503`), so nothing unchecked is kept. A form may use only types a usable plugin offers, at most 20 such fields. The example plugin `hello` offers an ISBN.

**Workflow steps and conditions (`workflow_steps`, `serves: [WorkflowSteps]`; `workflow_conditions`, `serves: [WorkflowConditions]`):** building blocks for workflows (`name`, `label` with English, `config` as the JSON schema of an object, `output` for documentation; at most 20 of each). In the workflow editor they are the step type *Step of an extension*; its settings come from `config`. The worker runs them with the rights of the step (definer or starter, a call token in `context`), with the data of the case and, for a step, an `idempotency_key` that stays the same for every try of the same entry into the step, and `attempt`. The settings are typed and checked against the schema first; settings that do not fit fail the step. `RunStep` answers `RESULT_DONE` (its `output_json`, a JSON object of at most 64 KB, goes into the case data as `<step>.<key>`), `RESULT_FAILED` (the step takes its way for errors if it has one), `RESULT_RETRY` (tried again later, like an error or no answer within 10 seconds; after the tries the case waits for a decision of its managers). `RESULT_WAITING` is not offered yet and counts as failed. `Evaluate` answers true or false; a condition needs both ways. A workflow may use only blocks of usable plugins. The example plugin `hello` has the step `stamp` and the condition `isbn_valid`.

The policies also check the answers to forms before they are stored (`kind` `form_answers`, `type` `content.forms`, the answers as "label: value" lines) and the notes of registrations for events (`kind` `event_registration`, `type` `content.events`), for guests too; warnings and refusals are answered in the same dialog.

**Content kinds (`content_kinds`):** content people write that the plugin keeps itself (`name`, `label` with English; at most 20), for example its own comments or answers. Before it stores such content, the plugin calls `Content.CheckPolicies` with the call token of the person: the kind, the title, the text (at most 1 MB), its object, and the decision the person sent (`accept_warnings`, or `override_reason` of an administrator). The wiki asks the content policies as for a page (`kind` `plugin_content`, `type` `<plugin-id>.<name>`; a policy with `types` checks it only if it names it) and answers `RESULT_ALLOW` (store it), `RESULT_WARN` or `RESULT_REFUSE` with the findings to show; accepted warnings and overrides go into the audit log. The wiki cannot see into the plugin's database: the administration shows for each plugin which of its own content is checked, or that none is declared. The example plugin `hello` has its note checked.

**Upload scanner (`upload_scanner: true`, `serves: [UploadScanner]`):** a check of every file before the wiki stores it, for example a virus scanner or rules of the organisation. It needs the provider grant `files.inspect`, which the administration confirms when it installs the plugin; without it the plugin sees no file. The wiki streams each file to `Scan`: first `head` (reference, name, type, size, who uploads), then the content in parts of 64 KB. A file is stored only if every scanner answers `VERDICT_CLEAN`. `VERDICT_INFECTED` and `VERDICT_POLICY` refuse it (`422`, code `file_refused`, with the `finding`) and go into the audit log (`files.scan_refused`). `VERDICT_UNKNOWN` refuses it too, unless the administration allows such files for the plugin. If the plugin is off, fails or takes longer than `core.plugins.sdk_scan_seconds` (30 by default), uploads are refused (`503`) unless the administration allows them; files stored that way are noted (`files.scan_skipped`). The example plugin `hello` checks for test markers instead of signatures.

**Previews (`thumbnails`, `serves: [Thumbnails]`):** preview pictures and search text of file types the wiki does not show itself (drawings, models, archives). Each entry names up to 20 file types in `patterns` (`type/subtype` or `type/*`); `*/*`, `image/*` and `application/pdf` are refused, the wiki shows those itself. It needs the provider grant `files.inspect`, which the administration confirms at the installation; without it the plugin sees no file. When a file of such a type is stored, the wiki queues it in the same transaction; the job `files.previews` streams it to `Thumbnail` like an upload scanner (files up to `core.plugins.sdk_preview_mb`, at most `core.plugins.sdk_preview_seconds` each) and tries again later on a failure, at most 5 times. The answer: `picture` as PNG or WebP, as stated in `content_type`, at most 2 MB and within the pixel limit; the wiki decodes it, scales it to at most 1024 pixels and encodes it anew as PNG. `text` is plain text for the search, cut to 1 MB. The picture appears on the page of the file with the rights of the file; in confidential content with the viewer's name. The example plugin `hello` previews gzip files.

**Audit sink (`audit_sink: true`, `serves: [AuditSink]`):** a copy of the audit log for another system, for example a SIEM or an archive. It needs the provider grant `audit.export`, which the administration confirms when it installs the plugin; without it the plugin receives nothing. The plugin then receives every entry of every site, of all areas, also those the forwarding of the administration leaves out. The job `audit.plugins` sends the new entries every 15 seconds, at most 500 per batch, in the order they became final (an entry is sent once every older transaction has ended, so none is ever skipped; ids are not always rising) (`AuditBatch` with `site`; each entry with id, time, who as a person or a system, action, object, address and a `detail_json` with before, after, browser and channel). The plugin answers the id of the last entry of the batch it stored for good, with all before it (`stored_up_to`); the wiki sends the rest again and shows an error until then (*Administration → Audit log → Settings*). A plugin starts with the entries written after it was first asked. `chain_hash` stays empty: the audit log has no hash chain yet. The example plugin `hello` counts the entries.

**Reading media (`Media`, grant `media.read`):** `Host.Media.GetMedium` and `ReadMedium` read a file of the media library for the person of a call (`plugin.ForCall`), only what that person may download; without a person the plugin finds nothing. Protected files (view only, with a watermark, in a category with marked files) only when the administration allows it in the plugin's options (`media_protected` in `PUT /api/v1/admin/plugins/sdk/{id}/options`, a recent sign-in, audit). The current version is read, at most `core.plugins.sdk_media_read_mb` (100); every read is in the audit log (`plugin.media.read`). Uploading and new versions are not offered yet. The example plugin `hello` counts the lines of a text file this way (`media/{medium}/lines`).

**File views (`file_handlers`, `serves: [FileHandlers]`):** the plugin shows files of the media library of a type (`patterns` as for `thumbnails`) on their details. It needs the grants `media.read` and `ui.slot:file.view`. The wiki checks the file for the person who looks: visible, and not protected unless the administration allowed `media_protected` (else 403). Then it calls `FileHandlers.View` with the person's call token and `download`, whether the person may download it. The plugin reads the file through `Media` with exactly these rights. It answers with a tree (way 1), which the wiki checks, or names a view of its own at `file.view`; that gets `{"medium": <id>}`, checked the same way. Routes: `GET /api/v1/media/{id}/views` and `…/views/{plugin}/{handler}`. The example plugin `hello` shows the lines of text files this way (`lines`).

**E-mail to the plugin (`inbound_mail`, `serves: [InboundMail]`):** the plugin declares addresses in the wiki's mailbox. Each starts with the plugin id, followed after `+` by fixed parts or placeholders, e.g. `example.hello+{page}` for `wiki+example.hello+42@example.com`. Two addresses of a plugin may never match the same e-mail. It needs the grant `mail.inbound`, and the administration approves each address. `Receive` gets `to`, the sender's address, `authentication_results`, subject, text, cleaned HTML and attachments. `from` is set only when the wiki checked the sender (DMARC) and exactly one person confirmed the address. The plugin acts with its own rights. It may get the same e-mail more than once and recognises it by `message_id`. The wiki sends an answer (`reply`) only to checked senders and never to automatic e-mail. The whole request fits into one message of the protocol (at most `core.plugins.sdk_mail_in_kb`, `max_kb` per address). The example plugin `hello` says thank you for each e-mail.

**Analytics (`serves: [Analytics]`, `analytics_reports`):** the plugin receives the page views, searches and downloads the statistics (`site.stats`) counted, and only what it may count. A reader is named only with the consent to named readers and the setting for it, checked again when the hit is delivered; a guest never; search terms only where the statistics counts them; no device, place or network. It is data of the whole wiki, so it needs the provider grant `analytics.read`, confirmed at the installation. The wiki keeps the hits in the transaction of the counts (`analytics_outbox`) and hands them over with `Analytics.Record` in batches (`core.plugins.sdk_analytics_batch`, 500), at least once; a batch the plugin refuses comes again (after 1 minute, doubling, at most an hour), and what waits longer than `core.plugins.sdk_analytics_keep_days` (7) is removed with an entry in the audit log. Reports are listed under `analytics_reports` (`name`, `label`, `description`); the statistics page shows them as a table for who may see the statistics (`GET /api/v1/x/site.stats/reports`, `…/reports/{plugin}/{report}?days=`). The wiki asks `Analytics.Report` and shows only a list of flat rows with the same keys, values text or numbers, at most 1000 rows, 20 columns and 256 KB. The example plugin `hello` has the reports `most-seen` and `summary`.

**Exports (`serves: [Exporter]`, `exporters`):** the plugin offers formats a person exports pages and categories into (`name`, `label`, `description`, `config` as the JSON schema of the options). It reads the content with the rights of that person, so it needs the grant `content.read`. The person chooses *Export* in the menu of the page or category, the format and its options (`GET /api/v1/exports/formats`, `POST /api/v1/exports`). The wiki checks the options against the schema and every element against the rights of the person (at most 50, `core.plugins.sdk_exports_per_day` a day, 10) and makes the export in the background. It calls `Exporter.Export` with a call token of the person, valid at most `core.plugins.sdk_export_minutes` (30). With it the plugin reads through `Content` only what the person may see, and sends the file in chunks with a name and a type. The wiki limits the size (`core.plugins.sdk_export_mb`, 200), keeps the file for seven days and notifies the person. Only that person can download it, in the profile under *Exports* (`GET /api/v1/me/exports`, `…/{id}/file`), always as an attachment. The example plugin `hello` has the format `text` (titles and text as a text file, option `titles_only`).

**Templates (`templates`, `serves: [Templates]`):** templates a person uses for a category (`name`, `label` with English, `description`; at most 20). The questions come from `Questions` (a JSON schema of an object, at most 64 KB), asked with a call token of the person; the wiki shows them as a form and checks the answers against them. `Instantiate` gets the answers and answers new categories (`title`, `parent_index`: an earlier category or -1 for the chosen one) and elements (`type`, `title`, `body_json`, `properties_json`, `tags`, `category_index`); categories are the parents of elements. At most 20 categories and 100 elements. The wiki checks every part with the rights of the person as if they created it (element types, blocks of plugins that must be on and fit their form, properties, content policies) and creates all of it in one transaction or nothing; notifications go out only afterwards. A title is taken in the language of the person, else English. The audit log notes the template (`content.tree`). The example plugin `hello` has the template `project`.

**Source kinds (`source_kinds`, `serves: [SourceResolvers]`):** sources of lists from another system, for example the tickets of a project (each a `kind` with `name` like a block, not the name of one of the plugin's blocks, `label` with English, `description`, `config` as the JSON schema of an object; at most 20). `cache_suggest_seconds` suggests how long a list may be kept for its reader (at most 30 days; the administration decides); `shared_connection_ok` lets the kind run with the connection of the wiki: the plugin needs a connection of the instance (`per_person: false`), and the block then asks who uses which connection (the setting `connection`, `own` or `wiki`, which the kind's own configuration must not use). Through the connection of the wiki every reader sees the list, guests too; the wiki asks the plugin with no person and no call token, so it learns nothing of the reader and reaches its connection of the instance as in its jobs. Elements of the wiki in the answer are still filtered by the reader's rights. Only who has `core.plugins.connections.shared.use` may put such a block on a page, also by restoring a version or copying a page; editing around an existing one stays possible. Guests get the session cookie `ewiki_guest` only for such a list and count against `core.plugins.sdk_source_guest_day` and `core.plugins.sdk_source_guests_day`. The example plugin `hello` answers "Asked for the wiki." then. Each kind is a block of its own, `<plugin>.<name>` in the group *Lists*; the dialog of the editor is built from `config`. The page keeps only a placeholder. When a signed-in reader opens it, the browser asks for the block alone (`GET /api/v1/elements/{id}/macro/{index}`), and only then the wiki calls `Resolve` with a call token of that reader: the plugin's connection acts for that person only. The request carries the kind, the settings checked against `config` (`source_json`) and the first page (`size` 50). The wiki waits `core.plugins.sdk_source_seconds` (3 seconds by default). It refuses an answer of more than 200 entries and shows at most 50, with a note when there are more. An entry is an element of the wiki (`ref` with `kind` `element`) or an object of the other system (`title`, `url`, `excerpt`, `properties_json`). The wiki shows an element only to readers who may view it, with its own title and summary. Other objects appear only as text: the address only if it is http or https, of the properties (an object of at most 16 KB) the first 10 texts, numbers and yes/no values by name. A late or failed answer shows the note that the source is not reachable. Guests see a note and the plugin is not asked; a person asks at most 60 lists a minute. If the administration keeps the lists of the plugin, the wiki keeps your answer for the one reader who asked, and shows it again with its date (`GET …/macro/{index}?fresh=1` reads it anew). The example plugin `hello` has the source *Greeted pages*.

**Views (`ui`, `serves: [Views]`), way 1:** the plugin describes a view as a tree of building blocks in the format `ewiki.ui.v1` and the wiki draws it with its own components, so it is accessible, translated and in the wiki's design without the plugin doing anything for it. Each entry under `ui` has an `id`, a `slot` (so far `settings`, `admin.page` or `global.page`), a `title` in English at least, `way: WAY_BLOCKS` and optionally a `permission` of the plugin's own. Who may open it: pages of the administration and the settings page who manages plugins, the plugin's own pages every signed-in person, in both cases who has the view's permission if one is named. The wiki asks `Views.DescribeView` with a call token of the person (at most `core.plugins.sdk_view_seconds`) and checks the tree before a browser sees it (`internal/uitree`): only the kinds `stack`, `columns`, `section`, `heading`, `text`, `notice`, `link`, `list`, `table`, `button`, `form`, `tabs` and `progress`, each with its own fields; texts as plain text in one or more languages; links only `https`, `http` or a path of the wiki; at most `core.plugins.sdk_view_nodes` blocks and `core.plugins.sdk_view_kb`. A button or a form names an action of the plugin without path parameters; the browser calls it through `/api/v1/x/<plugin>/<path>` with the values as the body and then asks for the view again. Anything unknown is refused, never left out. The routes: `GET /api/v1/plugins/views` and `GET /api/v1/plugins/views/{id}/{view}`; a view opens at `/app/p/<plugin>/<view>`, listed on the dashboard (own pages) and on the plugins page of the administration. The example plugin `hello` has the views `greetings` and `status`. **Tiles:** `dashboard.tile` is a tile of the dashboard of every signed-in person, placed like every tile (the person and the administration move or hide it; block `core.dash.plugin/<key>`); `admin.dashboard.tile` is a tile of the overview of the administration, only for who manages plugins. Both are places outside the plugin's own pages: the manifest asks for the grant `ui.slot:<place>` (for example `ui.slot:dashboard.tile`), and the tile is shown only once it is confirmed at the installation. The example plugin `hello` has the tiles `tile` and `admin-tile`.

**Beside content:** `element.panel` is a panel of every page (part `core.element.plugin/<key>`, by default in `element-aside`, placed or hidden like every part of a page, only while the page is read); `element.action` is an entry in the menu of every page that opens the view in a dialog; `space.sidebar` is a panel on the pages and category pages of a space (a top-level category). Each needs its grant `ui.slot:<place>`. The wiki hands the view exactly one parameter, `{"element": <id>}` or `{"space": <id>}`, and only for a page or space the person may see; anything else is refused before the plugin is asked (404 for what the person may not see, 400 for other parameters). Panels are asked only when they come into view. The example plugin `hello` has `page-panel`, `page-action` and `space-panel`. The other places follow (plan in the project).

**Views, way 2 (`way: WAY_REMOTE`):** the plugin brings a script (`asset: ui/<name>.js`, in the package under `ui/`) that builds the trees itself in the reader's browser, for views that change without asking the server each time (a counter, a board, a live filter). The script runs in a Web Worker inside a hidden, sandboxed frame: no DOM, no cookies, no network (`fetch` fails), no other scripts. It uses the global `ewiki`: `ewiki.render(tree)` draws a tree of the same format as way 1; `ewiki.call(action, body)` calls an action of the own plugin through the wiki with the person's rights and returns a promise of the answer; `ewiki.on(handler)` gets the events `start` (once, with `context`: the language `lang` and the parameters `params` of the view), `click` and `submit` (with `values`). A button or form names an action of the plugin (the wiki calls it first, then sends the event with its id as `name`) or `ewiki.event:<name>` (only the event, for the script; `name` lowercase, up to 40 characters). Every tree is checked by the server (`POST /api/v1/plugins/views/{id}/{view}/check`) before it is drawn, with the same rules and limits as way 1. The frame opens at `GET /api/v1/plugins/frames/{token}` with a token that holds the person and opens once within 60 seconds. Limits: `core.plugins.sdk_remote_kb` (size of the script, 512 KB) and `core.plugins.sdk_remote_start_seconds` (how long the page waits for the first tree, 2 seconds). The example plugin `hello` has the view `counter` (`sdk/examples/hello/ui/counter.js`).

**Views, way 3 (`way: WAY_FRAME`):** for what the building blocks cannot show (drawings, diagrams, boards), the same script also draws on a canvas. The frame is shown; the script still runs only in the worker (no DOM, no network, it cannot navigate) and gets an `OffscreenCanvas` as `canvas` of the global `ewiki`, sized by the wiki to the frame (at most `core.plugins.sdk_canvas_px` pixels a side, 4096), with its `size` (`width`, `height`, `dpr`). Events: `resize` and `pointer` (`kind` `down`, `up`, `move` or `leave`, `x`, `y` in CSS pixels, `buttons`); `ewiki.setHeight(px)` asks for another height (80 to 1200 CSS pixels). Accessibility: the canvas is hidden from assistive technology; the tree the script draws with `ewiki.render(tree)` is the view for everyone, and everything one can do on the canvas must be a button or a form there. The example plugin `hello` has the view `drawing` (`sdk/examples/hello/ui/drawing.js`).

**Workflow triggers (`workflow_triggers`, `serves: [WorkflowTriggers]`):** triggers from other systems (`trigger` with `name`, `label` with English and `config` as the JSON schema of an object; `poll_seconds` from 60 to 86400; at most 20). In the workflow editor they are the trigger *Trigger of an extension*. The worker of the workflows asks `Poll` at that interval, on one node, without a person, with the typed and checked settings and the `cursor` the plugin answered last time (empty at first, and again when the trigger or its settings change). The answer has at most 100 matches, each with an `id` (1 to 200 characters, no control characters) and `data_json` (a JSON object of at most 64 KB), and a `cursor` of at most 4 KB; an answer that breaks a rule is refused as a whole. Each new match starts one case with the rights of the person who saved the workflow, its data as `trigger.data.*`; a match id starts a case only once, even when a later poll repeats it. The cursor moves on only when every match of the answer started a case (or had started one); otherwise, for example over the limit of starts per hour, the next poll asks again from the old cursor. Each match starts a case, so the manifest must ask for the grant `workflow.run`; only when it is confirmed at the installation (or in `plugins.sdk_dev`) are the triggers of the plugin offered and asked. A trigger without `poll_seconds` (the plugin starts cases itself) is refused: the plugin account has no rights to start cases yet. The example plugin `hello` has the trigger `greetings`: each greeting chosen when a page is published is a match.

## Events of the wiki

A plugin subscribes to events of the core in its manifest (`events`), such as `core.element.*`. It gets them over a long-lived stream of the host and acknowledges each one. An event is written in the same transaction as the change and stays until the plugin acknowledges it: it is not lost, not even in a crash or a restart.

- **Types:** `core.element.created`, `.updated`, `.deleted`, `.moved`, `.restored` and the same for categories (`core.category.created` …); for people `core.person.created`, `.disabled`, `.enabled`, `.deleted` (object kind `person`, the id of the account; with shared accounts once, from the main site; accounts of plugins never); also as `core.element.*`, `core.category.*` and `core.person.*`. Filters (`filter_json`) are not there yet; the host refuses a manifest with a filter or another type.
- **Grant:** events about content need the confirmed grant `content.read`, events about people `users.read`.
- **Content:** type, site, object (kind and id), acting person (id), time. No titles, no texts: what the plugin wants to know, it asks for with its own rights.
- **Order:** events of the same object come only after the previous one was acknowledged.
- **Receiving:** `host.Subscribe(ctx, credit, handler)` opens the stream and opens it again after a break. `credit` is how many events the host may send ahead (at most `core.plugins.event_credit`). A handler returning `nil` acknowledges the event. An error asks for a later delivery, after the wait of `plugin.RetryAfter` or after 30 seconds.
- **Exactly once:** `plugin.ExactlyOnce(db, handler)` first writes the event's id into the table `ewiki_inbox`, in a transaction of the plugin's own database, then calls the handler. If an event comes again (its acknowledgement was lost), it is skipped and only acknowledged. The SDK makes the table itself.

```go
go host.Subscribe(ctx, 10, plugin.ExactlyOnce(db, func(ctx context.Context, tx *sql.Tx, ev *pluginv1.Event) error {
	_, err := tx.ExecContext(ctx, `UPDATE page_changes SET changes = changes + 1 WHERE element_id = $1`, ev.GetObject().GetId())
	return err
}))
```

- **Deadline and failure:** an event the plugin does not acknowledge within `core.plugins.event_ack_seconds` (default 60) comes again. After `core.plugins.event_max_attempts` deliveries (default 10) it is failed. It is not lost: an administrator delivers it again or discards it.
- **Too old:** events a plugin does not fetch within `core.plugins.event_retention_days` (default 14) are removed. `Subscribe` then returns `*plugin.ResyncError` with the types concerned. The plugin syncs again fully through the API, calls `host.ResyncDone()` and subscribes again. Until then every subscription ends with the same error, so a crash during the sync loses nothing.
- [`sdk/examples/notes`](../../../sdk/examples/notes) counts this way how often each page changes (`GET changes/{element}`). With `PUT changes/paused` it pauses counting; the events then come again later or fail.

## Events of the plugin

A plugin with its own database emits events of its own: other plugins subscribe to them, administrators choose them for webhooks, and their listeners (workflow triggers) get them too.

- **Declaring:** in the manifest under `emits`, each with its name `<plugin-id>.<name>` (lower-case letters, digits, `_`, `-`, dots), a label in English (more languages as you like) and the schema of its payload (`output`, a JSON schema). At most 50. The schema is required: the administrator sees before installing what an event passes on, and the wiki passes on nothing else.
- **Emitting:** `ewiki_outbox.event(…)` in the plugin's transaction (see *Outbox*), so the event counts exactly when the change counts.
- **Checking:** when taking it over, the wiki checks the event against the manifest as it is now: declared, payload matching the schema, object allowed. Otherwise the entry fails and stays visible in the outbox.
- **Receiving in another plugin:** in its manifest under `events`, by the exact name (`- type: example.notes.note.added`); no `*`, never its own events. The event brings the payload (`ev.GetPayloadJson()`) and the object; everything else works as with the events of the wiki.
- **Webhooks:** the events of usable plugins are offered with their label. A webhook gets them only when it chose them, never with "all events", because the plugin decides what such an event passes on.
- The example plugin `notes` emits `example.notes.note.added` (the id of the note and for how many people it is, never its text); `hello` receives it and shows the count in `GET greeting`.

## Personal data

A plugin that keeps personal data in its own database (or anywhere else) declares each kind in `personal_data` and serves `Privacy` (`serves: [Privacy]`); one without the other is refused. Each kind has a key (`name`), and `label`, `what`, `purpose` and `retention` in English (more languages as you like), `basis` (the legal basis) and `recipients` if the data leave the wiki. The wiki lists the kinds in the record of processing activities and in the overview of every person (without a number of entries: the plugin keeps them). For a copy of a person's data the wiki calls `ExportPersonalData` with the person and writes the files the plugin streams to `plugins/<plugin-id>/` in the ZIP: plain file names, at most 100 files, within the size limit of the copy and `core.privacy.export_plugin_seconds`. A plugin that fails or takes too long is named in the copy as not answered. Give only what is about this person. After the guided erasure of a person, the wiki calls `ErasePersonalData` (mode delete) with the account, the user name and the e-mail addresses, and tries again until it succeeds; it must be idempotent. Delete what is about this person, and report how many entries. The example plugin shows both with its note.

**Data about a person kept by the wiki (`person_data`):** a plugin without a database of its own, or for small things such as a person's settings, lets the wiki keep them. Each key under `person_data` has a JSON schema of an object (`schema`), and is described as personal data of the same name under `personal_data` (what, purpose, basis). `PutPersonData` writes the value of a key for the person of the call: a JSON object, checked against the schema, at most 32 KB; `base_version` 0 creates it, otherwise it must be the version read (a conflict answers *aborted*). `GetPersonData` reads it (*not found* while there is none). The plugin reaches only the data of the person of the call, on the site of the call; never another person's, and nothing for guests, the demo visitor (no writing) or calls without a person. Because the wiki keeps the values, it counts them in the overview of the person, puts them into the copy (`core.plugin_data.json`) and erases them with the person; the plugin does nothing for that. They stay when the plugin is removed, like its other data. At most 20 keys. The example plugin keeps the name a person wants to be greeted with (`PUT greeting/name`).

## Connections to other services

A plugin that works with another service for a person or for the whole wiki (a calendar, a chat service, a CRM) declares the connection under `connections` and never holds its credentials: the wiki signs in at the service, keeps the access sealed and adds it to the plugin's requests in its proxy.

- **Manifest:** `name` (like keys of personal data), `label` in English, `kind` (`KIND_OAUTH2` or `KIND_API_KEY`), `per_person` (each person connects their own account; otherwise an administrator connects the wiki's), `hosts` (where the access may go; each also a `net:` target of the manifest), `apply_as` (`bearer`, or a header for a key; not `Host`, `Cookie`, `Proxy-…` or `Ewiki-…`). OAuth 2.0 adds `authorize_url`, `token_url`, `revoke_url` (RFC 7009, optional) and `scopes`; the addresses are https on the hosts of the connection (http only to this computer, used only where the administrator allowed internal addresses). A connection of each person is described as personal data of the same name. At most 10.
- **The OAuth 2.0 client** (its id and secret at the service) is entered by an administrator under the plugin in the administration, never in the manifest; the service needs the return address `<wiki>/api/v1/plugins/connections/callback`.
- **Connecting:** `Connections.StartConnect` (in the call of the person) returns the wiki's page where the person sees the plugin, the service, the hosts and the scopes and agrees; then the wiki signs the person in at the service (code with PKCE S256, the state used once by that person) and the person returns to `return_path` (a path of this site). A key is entered in the profile (or, for the wiki's connection, by an administrator) and never shown again. `GetConnection` gives the state (connected, expired, not connected), the account and the scopes, never the access.
- **Using it:** `Host.ConnectionClient(ctx, name, instance, timeout)` sends a request to a host of the connection. The request goes in absolute form to the wiki's proxy; the wiki speaks TLS with the service itself (system certificates and the trust list *Services plugins connect to*), adds the access (replacing what the plugin sent), removes its own headers and follows no redirects. A connection of a person works only during that person's call (pass the call's context); a job or an event uses only the wiki's connections. An access about to end is renewed first; when the service refuses, the connection is expired. An answer 401 with `Ewiki-Connection-Status` (`not_connected`, `expired`) says the connection must be made first.
- **Removing:** `Disconnect` (a person's own), the profile or the administration. The wiki forgets the access in the same transaction and asks the service to end it (job `plugin.connections.revoke`, with retries); also when the account is deleted or erased.

The example plugin connects to a sign-in service on the same computer (Keycloak in the tests): `GET account` reads the person's account there with the person's connection.

## Jobs

Timed tasks are listed in the manifest under `jobs`; the host starts each with `RunJob` (in Go: the method `RunJob` of the plugin's server).

- **`name`, `interval_seconds`, `timeout_seconds`:** a name of lower-case letters, digits, `-` and `_`, at most 20 jobs. The wiki runs a job at most as often as the limit `core.plugins.job_min_seconds` allows and ends a run after `timeout_seconds`, at the latest after `core.plugins.sdk_job_seconds` (expert settings).
- **One run at a time:** a run is claimed in the database before it starts, so in a cluster only one node runs a job, and never twice at once. A run that did not end because its node stopped is marked interrupted once its time limit has long passed; the job runs again at its next turn.
- **`per_site`:** the job runs once for every site (`RunJobRequest.site`); otherwise once for the site `main`.
- **Who:** the schedule runs a job with the plugin's own account (`triggered_by` of kind `KIND_PLUGIN`); a run by hand names the person.
- **`manual`:** instance administrators may start the job by hand in *Administration → Plugins*, also as a trial run (`dry_run`), with `POST /api/v1/admin/plugins/sdk/{id}/jobs/{job}/run` or `ewiki plugin sdk run-job PLUGIN JOB [--dry-run]`. A run by hand does not move the schedule. A job without `manual` runs only by its schedule.
- **History:** the answer's `summary` (at most 2,000 characters) and any error are kept for the newest 50 runs of each job and site; the administration shows them, as do `GET /api/v1/admin/plugins/sdk/{id}/jobs` and `ewiki plugin sdk jobs PLUGIN`. Nothing runs while the wiki is in maintenance mode, unless jobs are allowed there.

## Resources

A plugin may ask for tighter limits than the wiki's in its manifest (`resources`):

- **`memory_mb`:** the memory of the process (the limit of its data segment). More than the expert setting `core.plugins.sdk_memory_mb` allows refuses the plugin, naming the setting: it would not get what it says it needs.
- **`call_timeout_ms`:** the time of one call of the host to the plugin, at most the host's 30 seconds; more refuses the plugin.
- **`max_concurrent_calls`:** calls of the host at the same time; the smaller of this and the host's 32 applies.
- **`max_request_kb`:** the largest request body the wiki passes on; the smaller of this and `core.plugins.sdk_body_kb` applies. A larger request gets `413` from the wiki and never reaches the plugin.
- `cpu_percent`, `files_quota_mb` and `kv_quota_kb` are not enforced yet; a manifest that sets them is refused rather than promised something.
- The example plugin `hello` asks for 512 MB and requests of up to 4 KB.

## The sandbox

The plugin may read and write only its own directory (its working directory, `HOME` and `TMPDIR`: `sdk-plugins/<plugin-id>` below `storage.path`). It may read and run programs in the system's program directories, read the certificates and time zone data in `/etc`, and use `/dev/null` and the random devices. A seccomp filter adds, on every kernel: only Unix sockets (no TCP, no UDP, no raw sockets, no netlink; a refused socket fails with EAFNOSUPPORT), signals only to the plugin itself, and no ptrace, `process_vm_readv`/`writev` or io_uring. On Linux 6.12 or newer, Landlock also locks TCP, signals and abstract Unix sockets outside the sandbox. The filter exists for amd64 and arm64; on other processor architectures no plugin starts. From Landlock ABI 9 the plugin can connect only to Unix sockets in its own directory. Limits it cannot raise: memory (data segment), the size of one file, open files (expert settings, by default 1 GiB, 1 GiB and 1024), and no core dumps. The host sets `GOMEMLIMIT` to 90 % of the memory limit, so the garbage collector of a Go plugin keeps it below the limit. Build the program static (`CGO_ENABLED=0`) to need nothing else.

## Running it in a wiki

Build the program and enter it with its manifest in `config.yaml` (absolute paths):

```bash
(cd sdk && CGO_ENABLED=0 go build -o /opt/ewiki-dev/board ./examples/board)
cp sdk/examples/board/plugin.yaml /opt/ewiki-dev/plugin.yaml
./bin/ewiki config set plugins.sdk_dev "[{program: /opt/ewiki-dev/board, manifest: /opt/ewiki-dev/plugin.yaml, net: [api.example.com]}]"
```

`sdk/examples/board` stands for your copy of the example. `tests/plugins/sdk-dev.sh DIR` does the same for the example plugin. Start the wiki afterwards; it starts the plugin and restarts it after a crash.

- **Administration → Plugins** lists the plugin with its state, its sandbox and the reason when it does not run. A form calls any of its actions with the checks of the host, and its settings have a form of their own.
- `ewiki plugin sdk list` shows the same on the command line. `ewiki plugin sdk call PLUGIN METHOD PATH [--json BODY] [--as USER]` calls an action through the API.
- The development mode checks no signature: use it only for plugins you build or have reviewed.

## Packaging

A plugin is shipped as a package (`.ewp`): an uncompressed tar archive. `sdk/cmd/ewiki-plugin` makes it from a directory and checks it as the wiki will:

```bash
(cd sdk && go build -o /usr/local/bin/ewiki-plugin ./cmd/ewiki-plugin)
ewiki-plugin pack ./board ./acme.board-1.0.0.ewp
ewiki-plugin check ./acme.board-1.0.0.ewp
```

The directory may hold only these files; anything else is refused, not left out:

| Path | What |
| --- | --- |
| `MANIFEST.sig` | the signature (written by `ewiki-plugin sign`, see below) |
| `plugin.yaml` | the manifest |
| `bin/linux-<arch>/<plugin-id>` | the program per processor architecture (`amd64`, `arm64`), e.g. `bin/linux-amd64/acme.board`; it must be named after the plugin |
| `migrations/NNNN_name.sql` | the migrations of its own database |
| `locales/<lang>.json` | translations |
| `ui/<name>.js` | the scripts of views that draw themselves (ways 2 and 3), each named in the manifest |
| `docs/<lang>/…` | documentation |
| `LICENSES/…` | license texts |
| `sbom.cdx.json` | the bill of materials (CycloneDX, JSON); needed for installing: every component with a licence of the permitted list (MIT, BSD, 0BSD, Apache-2.0, ISC, Zlib, Unlicense, CC0, Unicode-3.0, OFL-1.1). For a Go plugin, for example: `cyclonedx-gomod app -json -licenses -output sbom.cdx.json`. It must list every Go module compiled into the program (by name or `pkg:golang/` purl); the wiki reads them from the program |

`MANIFEST.sha256` comes first in the archive and holds the SHA-256 of every other file; then comes `MANIFEST.sig` in a signed package, then `plugin.yaml`. Packing is reproducible: the same directory always gives the same bytes (sorted, fixed times, owner and modes). The reader refuses links, devices, absolute paths, `..`, duplicate paths, files missing from or added to `MANIFEST.sha256` and any sum that does not match. Limits (expert settings of the wiki): the whole package (`core.plugins.sdk_package_mb`, 256 MB), one file (`core.plugins.sdk_package_file_mb`, 128 MB) and the number of files (`core.plugins.sdk_package_files`, 1000). An administrator hands a package in and installs it with consent (see the admin documentation); `sdk/examples/package` is a small plugin made for that. **Administration → Plugins → Check the package of an SDK plugin**, `ewiki plugin sdk inspect FILE.ewp` and `POST /api/v1/admin/plugins/sdk/package/inspect` show what the wiki reads from a package, without installing it.

### Signing

```bash
ewiki-plugin keygen ./acme                    # acme.key (secret, mode 0600) and acme.pub
ewiki-plugin sign ./acme.board-1.0.0.ewp ./acme.key
ewiki-plugin check ./acme.board-1.0.0.ewp     # names the signing key
```

The signature is hybrid: Ed25519 together with ML-DSA-65; both parts must verify. It covers `MANIFEST.sha256` (and so every file) together with the plugin's id and version, so it never counts for another plugin or version. `sign` writes it as `MANIFEST.sig`, the second entry of the archive, and replaces a former one; the files stay the same. Keep the `.key` file secret: whoever has it signs in your name.

The wiki decides the **level** by the key:

| Level | Signed with |
| --- | --- |
| Official | a key of the project, built into the wiki |
| Verified | a partner's key that the project confirmed (an endorsement for the partner's namespaces until a date, carried in `MANIFEST.sig`) |
| Organization | a key the administrators of the wiki trust (*Keys for plugin packages*, see the admin documentation) |
| Unsigned | no signature: runs only in the development mode |

A signature that does not verify, an endorsement that has ended or does not cover the plugin, or a key the wiki does not trust: the wiki refuses the package. It never takes it for unsigned. A partner receives the endorsement from the project as a file and signs with it: `ewiki-plugin sign FILE.ewp partner.key endorsement.json`. The project makes it with `ewiki-plugin endorse PROJECT.key PARTNER.pub "Partner name" YYYY-MM-DD NAMESPACE…`; a partner can only sign plugins in its namespaces, never one in `core`.

**Revocation list:** the project can withdraw trust from versions of a plugin, whole plugins and keys: `ewiki-plugin revoke PROJECT.key SERIAL ENTRIES.json` writes a list signed with the project's key, numbered so that an older list never replaces a newer one. The SDK refuses a package on the list, signed or not (`pkg.ParseRevocations`, `Trust.Revoked`). The wiki takes in the list together with the key of the project and the installation of packages (plan P5c).

## Testing

- Unit tests of the plugin: load the manifest with `manifest.Load` and test the handler with `net/http/httptest`; `plugin.WithCall` gives a request the person who asks (as `main_test.go` of a new plugin shows).
- In the repository, the wiki's tests start `sdk/examples/hello` as a real process: `internal/sdkhost` (handshake, sandbox, proxy), `internal/sdkplugins` (development mode) and `TestSDKPluginCalls` in `internal/server` (the whole way through the API). The browser test calls its actions from the administration.
- `TestSDKPluginDatabase` in `internal/server` starts `sdk/examples/notes` with its database; `internal/plugindb` checks the role, the proxy, the limits and the migrations against a real PostgreSQL.
