# REST API

The web interface only uses this API. Everything that works in the interface also works with scripts or through `ewiki api` (CLI).

- Base: `/api/v1`, JSON (UTF-8). Plugin routes are under `/api/v1/x/<plugin-id>/…`.
- Errors: HTTP status plus `{"error": {"code": "not_found", "message": "…"}}`. Codes: `bad_request`, `unauthorized`, `invalid_credentials`, `forbidden`, `csrf`, `not_found`, `conflict`, `rate_limited`, `internal`. The message is in the language of the header `Accept-Language` (first entry; German with `de`), otherwise English; the code is the same in every language. The texts are in `internal/apperr/locales/<lang>.json` (key: the English format); `go test ./internal/apperr` checks that every message of the code has a text.
- Multilingual fields are objects `{"de": "…", "en": "…"}`.
- Permissions as a bit mask: 1 = view, 2 = edit, 4 = create, 8 = delete/move, 16 = manage permissions.

## Authentication

| Method | Usage |
|---|---|
| session cookie | `POST /api/v1/auth/login {"username","password"}` sets `ewiki_session`. Writing requests – also the sign-in itself and requests of guests – need the header `X-Requested-With: ewiki` |
| API key | `Authorization: Bearer ewk_…` (create it under *My profile*) |
| SSH key | get a challenge, sign it with `ssh-keygen -Y sign -n ewiki-login`, send the token as `Authorization: Bearer …` (see `scripts/ewiki-ssh-login.sh`) |
| LDAP accounts | like local accounts through `POST /api/v1/auth/login` (also for scripts); further factors afterwards through `/api/v1/auth/mfa/…` |
| SSO (OIDC/SAML) | only in the browser: `/api/v1/auth/sso/<id>/start?next=/path`. For scripts then create an API key or SSH key |

```bash
KEY=ewk_...
curl -H "Authorization: Bearer $KEY" https://wiki.example.com/api/v1/categories?parent=0
curl -H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
     -d '{"category_id": 3, "type": "core.html", "lang": "en", "title": "New page",
          "body": {"format": "markdown", "source": "# Hello"}}' \
     https://wiki.example.com/api/v1/elements
```

### Sign-in from scripts

For scripts an API key is the simplest way. Whoever works with user name and password instead sends **the header `X-Requested-With: ewiki` with every writing request without an API key – also with the sign-in itself**. Without it the answer is `403` with `"code": "csrf"`. The header protects browsers from foreign pages making requests in the name of the visitors or signing them into a foreign account; scripts simply send it along.

```bash
WIKI=https://wiki.example.com
JAR=$(mktemp)            # file for the session cookie

# 1. sign in: the cookie ewiki_session ends up in $JAR
curl -sS -c "$JAR" -H 'X-Requested-With: ewiki' -H 'Content-Type: application/json' \
     -d '{"username": "anna", "password": "…"}' "$WIKI/api/v1/auth/login"

# 2. read: the cookie is enough
curl -sS -b "$JAR" "$WIKI/api/v1/auth/me"

# 3. write: cookie and header
curl -sS -b "$JAR" -H 'X-Requested-With: ewiki' -H 'Content-Type: application/json' \
     -d '{"category_id": 3, "type": "core.html", "title": "New page",
          "body": {"format": "markdown", "source": "# Hello"}}' "$WIKI/api/v1/elements"

# 4. sign out
curl -sS -b "$JAR" -H 'X-Requested-With: ewiki' -X POST "$WIKI/api/v1/auth/logout"; rm -f "$JAR"
```

The same in Python:

```python
import requests

s = requests.Session()
s.headers["X-Requested-With"] = "ewiki"      # applies to all requests of the session
r = s.post("https://wiki.example.com/api/v1/auth/login", json={"username": "anna", "password": "…"})
r.raise_for_status()
print(s.get("https://wiki.example.com/api/v1/auth/me").json())
```

If the account requires a second factor, the sign-in answers with `mfa_required` and a token for `/api/v1/auth/mfa/…`; for unattended scripts therefore use an API key or SSH key. Requests with `Authorization: Bearer …` do not need the header.

**Limits.** The wiki answers too many requests with `429` and `Retry-After` (seconds), too large ones with `413`, short-term overload with `503` and `Retry-After`. In all three cases nothing was stored; the request can be repeated unchanged after the time given. An API key can have its own limit (`rate_per_second` when creating it, see [configuration](../admin/configuration.md#limits-expert-settings)).

## Important flows

- **Saving a page:** `PUT /api/v1/elements/{id}` with `{"lang", "title", "body", "comment", "base_rev"}`. `base_rev` is the version the editor started with (0 for a new translation). If another version was saved in the meantime, `409 conflict` comes back. Every save creates a new version.
- **Translation:** saving in a language other than `original_lang`. The status per language is in `translations` (`original`, `current`, `outdated`, `missing`), the progress in `translated_percent`. If a language is missing, `GET /elements/{id}?lang=xx` delivers the original language with `fallback: true`.
- **Content of an element** (`body`) depends on the element type; for `core.html` it is `{"format": "html"|"markdown", "source": "…"}`. Pages are stored as Markdown (HTML is cleaned and converted; what Markdown cannot express stays HTML in it); own anchors of headings are `## Title {#anchor}`, sizes of images `![alt](src){width=400 height=300}`. `GET /elements/{id}?edit=1` delivers `body` (only with edit permission), `html` is always the sanitised rendering.
- **New element with its first rules:** `POST /api/v1/elements` (and `POST /api/v1/drafts/{id}/publish` for a new element) takes `rules` (the first own rules of the page, in the form of `POST /api/v1/elements/{id}/acl`; only for whoever may give rights there, i.e. manages the category) and `instance_rules` (the first permissions of a new instance, in the form of `PUT /api/v1/elements/{id}/rights`; only what the creator may give). They are checked before anything is stored and stored with the element in one transaction; a scheduled publication keeps them. Without them the element takes the rules of its category, and the creator of an instance manages it. A rule in `instance_rules` for the creator replaces that default.
- **New category with its first rules:** `POST /api/v1/categories` takes `rules` (at most 100) in the form of the rules of a category: `{"subject_type", "subject_id" or "subject_name", "permissions", "actions", "preset"}`. They are checked like every rule (nobody gives more than they have; guests view only; no subject twice) and stored with the category in one transaction. Without them a top-level category belongs only to its creator, and a subcategory takes the rules from above. The dialog *New category* gives `{"subject_type": "authenticated", "permissions": 1}` on the top level unless changed on its tab *Permissions*.
- **Resetting:** `POST /api/v1/categories/{id}/rollback {"at": "2026-10-01T12:00:00Z", "recursive": true, "structure": true}`; `structure` (only with `recursive`) undoes moves and orders since then (newest first, with the checks of a normal move) and moves subcategories created since then to the trash; answer `{categories, revisions, trashed, moved, categories_trashed}`, a former place that no longer exists gives `409` and changes nothing. Most changes: limit `core.rollback.structure_changes`.
- **Files:** `POST /api/v1/files` (multipart, field `file`) delivers `{hash, name, mime, size}`. An element `core.attachment` refers to the file with `{"file": {"hash": "…"}, "description": "…"}`. Downloading with permission check through `GET /api/v1/x/core.attachment/elements/{id}/file[?hash=…][&inline=1]`. Images are also available under `GET /api/v1/files/{hash}` (for images in pages and drafts). Every file shown in a page or a draft (the block *File*, `::file{file=HASH name="…"}`) is downloaded through `GET /api/v1/files/{hash}/download`: only by people who may see such a page or draft or who uploaded the file, always as a download, from a strictly confidential place only with the right to manage there (else `403`). For file types the wiki does not show itself, an SDK plugin may have made a preview: `GET /api/v1/files/{hash}/preview-info` answers `{plugin, plugin_name, width, height, pages, src}` or `404`, `GET /api/v1/files/{hash}/preview` the picture (PNG), both only with the rights of the file; in confidential content the picture carries the viewer's name and the time.
- **List media:** `GET /api/v1/media?category=ID&recursive=1&q=&type=&sort=&used_by=&limit=&offset=` returns only files you may see. `type`: `image`, `video`, `audio`, `pdf`, `document`; `sort`: `updated` (default, newest first), `name`, `size` (largest first), `type`; `used_by=ID`: only the files this page shows or that are attached to it (only for a page you may see). The block *Attachments* uses the same list.
- **All files of every source:** `GET /api/v1/media/files?source=&category=ID&recursive=1&q=&type=&sort=&limit=&offset=` returns `{files, more}`: every stored file once, with `places` (`kind`: `media`, `attachment`, `page`, `draft`, `template` or the id of a plugin, e.g. `content.forms`, `workflow.process`; `id`, `title`, `url` of the place, `file` to view or download it there, `view_only`). Only places you may see count, a file without one is left out. `source` (repeatable) limits the kinds; `type` also knows `other`; `sort`: `updated` (default: the newest place first), `name`, `size`; each file also has `created_at` and `updated_at`. CLI: `ewiki media files`. A place of a plugin has `label` (a key of the translations) or `label_names` (its name by language, for SDK plugins). `GET /api/v1/media/sources` lists the sources of plugins for the filter (`sources`: `id`, `label` or `label_names`; signed in). Files SDK plugins published to the site are places with the plugin's id; `GET /api/v1/published-files/{id}` downloads one when the plugin lets you see it (else `404`). CLI: `ewiki media sources`, `ewiki media published ID`.
- **Attach a file to a page:** `element_id` in the field `meta` of `POST /api/v1/media`, or `PATCH /api/v1/media/{id}` with `{"element_id": ID}` (`0` detaches it). Only a page of the file's category (else `400`), and only with the right to edit the page (else `403`). The file is then one of the files of the page although the page does not show it, and the readers of the page see it. A file attached to a page is not moved to another category (`409`; detach it first). The file shows `element_id`.
- **Search:** `GET /api/v1/search?q=word&tags=a,b&lang=en` delivers `snippet` as HTML-escaped text with `<mark>`. With `category=ID` only this category and its sub-categories are searched (`recursive=0`: only the category).
- **Search engines** (`site.seo`): `GET /robots.txt` and `GET /sitemap.xml` at the root of the site (no API routes, no sign-in) show the wiki as a guest sees it: a wiki whose guests see nothing answers `Disallow: /` and has no sitemap (`404`). The sitemap lists categories and pages guests may read (the newest `site.seo.sitemap_max`), never hidden, deleted or archived ones; above `site.seo.sitemap_part` addresses (at most 50,000) `/sitemap.xml` is an index of the parts `/sitemap.xml?part=1` … (a part that does not exist: `404`); pages in several languages get `xhtml:link` alternates with `hreflang` (only languages the page is written in). Both files are kept for `site.seo.cache_seconds`; a change of the settings (`plugin_settings.site.seo`: `robots_disallow` one path per line, `sitemap_off`) builds them anew. `GET /api/v1/x/site.seo/status` (permission `site.seo.manage`) gives `guests`, `base_url`, `robots` (the text as now), `sitemap`, `sitemap_entries`, `ignored`, `api_closed` and `api_closed_core` (lines of `robots_disallow` that are no path and are left out). `GET /api/v1/x/site.seo/elements/{id}/meta` (who may edit the page) and `GET`/`PUT /api/v1/x/site.seo/categories/{id}/meta` (who may manage the category) read and change the settings of a page or category: `noindex`, `titles` and `descriptions` per language (plain text in one line, at most 120 and 320 characters; unknown languages: `400`). Pages save them with the page: `fields["site.seo"]` in `PUT /api/v1/elements/{id}`, drafts and publishing. They change the head of the page for guests (title, description, `<meta name="robots" content="noindex">` and the header `X-Robots-Tag: noindex`, `<link rel="alternate" hreflang>` for the languages the page is written in); pages not to be indexed are left out of the sitemap. Plugins change the head through `content.PageHeadHook` (`Host.Content.RegisterPageHeadHook`). **Own redirects** (permission `site.seo.manage`): `GET /api/v1/x/site.seo/redirects?q=&page=` (`items` with `id`, `from`, `to`, `target_type` = `element`, `category`, `path` or `url`, `status`, `hits`, `last_hit_at`; `total`; 100 a page), `POST …/redirects` with `{from, to, status}` (`201`; `status` 301 or 302, default 301), `POST …/redirects/import` with `{csv}` (lines `from,to[,status]`, a heading line `from,…` is skipped; answer `{added, errors: [{line, error}]}`, with any error nothing is added) and `DELETE …/redirects/{id}`. `from` is a path of the site (not `/`, not an address of the wiki itself, not the address of a page the caller sees: `409`); `to` is a page (`/e/ID`, `/c/ID` or its readable path: the redirect follows moves), another local path or an `http(s)` address of the site itself or of a host in `plugin_settings.site.seo.redirect_hosts`. Redirects to another redirect are refused (no chains, no loops). An address that is no page (also names with a dot, `/about.html`) answers with the redirect; a page target is named by its readable path only to visitors who may see it, else `/e/ID`. Plugins add redirects through `content.Redirector` (`Host.Content.RegisterRedirector`). **Structured data:** the head of pages for guests carries JSON-LD of schema.org: `WebSite` (name and address) on the start page, `BreadcrumbList` (the categories above a page as far as guests may see them, and the page) on other pages, `BlogPosting` (title, description, language, address, dates; no author) for posts created through a blog; plugins add their own objects through `PageHead.StructuredData`.
- **Statistics** (`site.stats`, off by default): `POST /api/v1/x/site.stats/hit` with `{"kind": "element"|"category", "id": N}` reports a page shown (also by guests; always `204`, the answer tells nothing); it is counted as the statistics of its area say: an element of the type `site.stats` in its category or the nearest category above (else the one in the category Website, `0`), created with `POST /api/v1/elements` and the permission `site.stats.manage` (one per category); its body: `guests`, `users`: `count`, `consent` or `off`; `readers`; `respect_gpc`; `count_bots`; `exclude_groups`; `count_downloads`, `count_referrer`, `count_device`, `count_lang`, `count_country`, `count_asn`, `count_search` (search terms and downloads from the media library only by the statistics of the whole site), `count_city`, `count_browser`, `count_os`; `device_props`: `off`, `consent` (default, only after the consent `site.stats.device`) or `always`; `visits` (keep single visits, default on), `visit_hours` (1, 6 or 24), `visit_days` (1–3650, at most the limit `site.stats.visits_days`), `min_count` (values seen fewer times are not shown, 0–1000, default 3). The report may carry `device` (`screen`, `viewport` as `WxH`, `dpr`, `scheme`, `touch`, `motion`, `tz`), sent by the application only after the consent and kept only as `device_props` allows. `GET /api/v1/x/site.stats/props?dim=&days=&scope=site|category|element&id=&filter=dim:value&format=json|csv` (with `site.stats.view`): how often each value of a property (`referrer`, `country`, `city`, `asn`, `device`, `browser`, `browser_version`, `os`, `lang`, `screen`, `viewport`, `dpr`, `scheme`, `touch`, `motion`, `tz`) was seen on the pages of the scope the caller may see; with up to 5 `filter` from the single visits (`source: visits`), otherwise from the sums per page and day (`source: sums`); values seen fewer than `min_count` times are left out (`hidden`). Where no statistics apply, nothing is counted by the plugin. The plugin's own settings `plugin_settings.site.stats` hold only `geo_country`, `geo_asn` and `geo_city`: the hashes of uploaded databases of IP ranges in the MaxMind DB format. `GET /api/v1/x/site.stats/instances?lang=` lists the statistics with their category (with `site.stats.view` or `site.stats.manage`, those the caller may see); the report may carry `ref` (the domain of another site the reader came from) and `lang` (the language of the interface). `POST /api/v1/x/site.stats/searched` with `{"query": "…", "results": N}` reports a search (always `204`; counted under the same rules, as a sum per day only) and only if the caller may see the page. With the permission `site.stats.view`: `GET /api/v1/x/site.stats/summary?days=` (`per_day` with `guests` and `users`, `top`: the pages read most that the caller may see; `downloads`: the file elements downloaded most, likewise; `media_downloads`: the files of the media library downloaded most, by their own rules; `dims`: the values counted most per kind, `referrer`, `device`, `lang`, `country`, `asn`, `search` and `search_none`; `geo`: which databases of IP ranges are in use, search terms only from 3 searches on) and `GET /api/v1/x/site.stats/elements/{id}?days=`; with `site.stats.readers`: `GET /api/v1/x/site.stats/elements/{id}/readers?days=` (people who agreed, as far as the caller may see them). `GET /api/v1/x/site.stats/export?days=&lang=` gives the sums per day and page or category as CSV (`day`, `kind`, `id`, `title`, `guests`, `signed_in`), only of those the caller may see, at most `site.stats.export_rows` lines. `PUT /api/v1/x/site.stats/elements/{id}/public` with `{"public": true}` shows the numbers of the statistics blocks (`::stats`) on the page to all its readers, `false` takes it back (needs `site.stats.view` and the right to change the page; audit `site.stats.public` / `site.stats.private`). `days` is 1 to 366 (default 30).
- **Options of placed blocks:** every placement may carry `options` (look and showing at its position). `GET /api/v1/block-options` (public) returns the schema: groups, options with type, values or range, and whether a value per view (`desktop`, `tablet`, `mobile`) is possible. The server checks the options in `PUT /api/v1/placements/{level}`: unknown options, form and range of each value, contrast of the text color on its background (also on gradients and pictures under their overlay), room for columns in each view, unique anchors; a hidden block has no options. CLI: `ewiki placement options`.
- **Templates of data:** `GET /api/v1/x/core.template/designs` (public) returns the templates that can be used with their designs; the wiki builds its pages from them. `GET …/limits` returns the limits (the same file the server checks with). With `core.template.design`: `GET …/templates` (`?deleted=1`: the trash), `GET …/templates/{key}` (with `used_by`), `POST …/check` (problems of a design, nothing stored), `POST …/templates` (`names` and `design` or `copy_of`), `PUT …/templates/{key}` (`version` must be the one loaded, else 409), `DELETE …/templates/{key}` (to the trash, not while in use; `?purge=1` from the trash for good), `POST …/templates/{key}/restore`, `GET …/templates/{key}/versions`, `GET …/templates/{key}/export`, `POST …/templates/import`, `PUT …/templates/{key}/rights` (`edit_subjects`, `manage_subjects`: people, groups, roles or all signed-in people who may change or manage this template; empty lists: all designers; an empty `edit_subjects` with people in `manage_subjects`: only those; managing covers the rights, the trash and own CSS; administrators always may; nobody can remove their own right to manage; the answer of `GET …/templates/{key}` has `may` and `subject_names`). Fonts: `GET …/fonts`, `POST …/fonts` (`name`, `license` one of `OFL-1.1`, `Apache-2.0`, `MIT`, `other` with `license_note`, `confirm: true`, `files`: 1 to 8 files, each `data` (WOFF2, WOFF, TTF or OTF as base64; one font, no collection), `weight` (`400` or a range `100 900`) and `style` (`normal`, `italic`)), `DELETE …/fonts/{id}` (409 while a template uses it, also in the trash), `GET …/fonts/{id}/css` (its `@font-face` rules) and `GET …/fonts/{id}/files/{n}` (public while a template outside the trash has it, like the designs; else only for designers). A design uses an uploaded font as `own-ID` in `tokens.font` or `tokens.heading_font`. Ids are `core.template/<key>`; they are used like other template ids (`ui.template`, the template of a category, the placement level `template`). CLI: `ewiki site-template …`.
- **Category pickers:** `GET /api/v1/categories/picker?around=&q=` returns `{nodes, complete}` (nodes like `GET /api/v1/categories/tree`, with `has_children`). Up to `core.ui.category_picker_all` (expert setting, 2000) categories it is the whole tree you may see (`complete: true`). Above, it is the upper two levels and, with `around`, the way to that category with the siblings on it; `q` (at least 2 characters) finds categories by a part of a title (at most 200, with the categories above them). Only categories you may see. CLI: `ewiki category picker`. The tree of the pickers reads level by level: `parent` (0 for the top level) returns the children of that category you may see, `path` the way to one category (it and the categories above it). A level and a search (`q`) come page by page: with `more: true` the next page continues with `after` set to `next`, until `more` is missing; a search names its matches in `matches` (the other nodes are the categories above them).
- **Category page:** `GET /api/v1/categories/{id}/overview?lang=&page=&view=` returns one page of the overview of a category in its display: `display` (`view`: `list`, `cards`, `tiles`, `tree`, `table`, `accordion`, `tabs`, `az`, `timeline`, `all`; `sort`: `manual`, `title`, `updated`, `created`; `page_size`, `subcategories`, `excerpt`; `columns`: up to 12 further keys of the table, e.g. properties; `date`: `updated` or `created` for the timeline), `items` (with `excerpt` from the text index), `total`, `page`, `pages` and `category_titles`. `az` always goes by title, `timeline` by its date (newest first); `accordion`, `tabs` and `all` show whole pages, at most `core.categories.full` per page (expert setting). Only pages you may view; hidden pages only for editors of the category; with `subcategories` also the pages of the subcategories that are neither hidden nor archived. The display is set with `PUT /api/v1/categories/{id}/settings` (`display`; without it: as above) and is inherited by the subcategories. CLI: `ewiki category overview ID`.
- **Templates:** `GET /api/v1/templates?kind=page|block&type=&category=` (default `page`); `POST /api/v1/templates` with `kind: "block"` saves a block template (always Markdown of a page, `type` becomes `core.html`). The kind of a template cannot be changed; the block *New page from a template* takes page templates only.
- **Scope of a placement for a category:** a placement of the level `category` applies by default only on the page of the category itself. `include_pages: true` adds the pages in it, `include_subcategories: true` the subcategories (their page; their pages too with `include_pages`). Other levels refuse both (`400`). `GET /api/v1/placements?category=&element=` leaves out what does not apply to that page.
- **Placements per template:** every placement belongs to one template. `GET` and `PUT /api/v1/placements/{level}` take `?template=` (an id the wiki knows, otherwise `400`); without it they use the template that applies there (a category its own or inherited one, an element that of its category, otherwise the site's). `PUT` replaces only the placements for this template; those for other templates stay. `GET /api/v1/placements?template=` resolves the placements of that template. The tiles of the own dashboard (`dashboard-…` on the level `user`) belong to no template. CLI: `ewiki placement show|set LEVEL --target … --template …`. **Taking over on a switch:** `POST /api/v1/placements/copy` with `{"from": …, "to": …}` takes over the placements of a template at every level (without the defaults of the template itself) for a template that has none yet; else `409`, nothing is overwritten. Placements at positions the new template lacks are left out; the answer names `copied` and `skipped`. Needs the permission to arrange the website (`core.settings.manage`). `GET /api/v1/admin/templates/usage` names the number of placements per template (`placements`). CLI: `ewiki placement copy`.
- **Content by type** (*Administration → Content → Elements*, permission `core.elements.admin`): `GET /api/v1/admin/content` names every type in use once (`kind`: `element` or `block`) with the number of uses you may see (`uses`) and of the others (`hidden`). Uses are the elements of a type, the instances of a plugin and every placement. A placed element (default element, block, menu, carousel) counts for its element type. `GET /api/v1/admin/content/{type}?template=&q=&sort=name|place|template|position&limit=&offset=&lang=` lists the uses with name and place (`category_path`, `level`, `target`, `target_path`, `template`, `position`), with `total` and `hidden`. `template` filters the placements; uses without a template (elements, instances) stay in the list. You see only what you may see in the wiki: elements and placements on categories and pages you may read, personal placements only your own. CLI: `ewiki content types`, `ewiki content uses TYPE`.
- **Default blocks of a template:** `GET /api/v1/admin/templates/wishes?template=ID` lists the wishes of a template (manifest `template_wishes`: blocks without content and empty instances at its positions) with `plugin` and `state` (`done`, `todo`, `plugin_missing`, `plugin_off`, `position_missing`; `needs_category` for a content block, `placed` for an instance created before). `POST /api/v1/admin/templates/wishes {"template": …, "category_id": …}` creates the empty instances that are missing (content blocks in `category_id`, else they are left out) and places what is not placed yet on the level site of the template; placements that exist stay, an instance is created once (noted per template and wish). The answer names `created`, `placed` and `skipped`. Needs `core.settings.manage`; each kind checks its own permission (`core.menu.edit`, `core.carousel.manage`, creating pages in the category). A block is never the page of its category (default element). CLI: `ewiki templates wishes`, `ewiki templates wishes-apply`.
- **Layout per element type:** the level `type` (target: the id of the element type, for example `content.blog`; needs `core.settings.manage`) arranges the positions of the pages of this type (`element-…`). It applies after the site and before the categories; `GET /api/v1/placements?element=ID` returns it only for a page you may see. CLI: `ewiki placement set type --query target=content.blog`. The parts of an element page (`GET /api/v1/site`, `element_parts`) go only to positions of a page; in the layout of a type only the parts of that type (else `400`).
- **Page from another category:** the view of an element (`GET /api/v1/elements/{id}`) of a type that implements `content.Reference` (`content.category.page`, body `{"element_id": ID}`) shows the original: `title` and `html` are those of the original, `source` names it (`id`, `category_id`, `type`, your `permissions` there, `url`). It is loaded with the permissions of the reader; without the permission to view it, `source`, title and content of the original are missing. When saving, the original must be a page you may view, no block and no other reference (`400`). References are not in the search index.
- **Start page of a category and default elements:** the start page of a category is placed with the level `category` (without `include_pages` and `include_subcategories` a placement applies only there), with the positions of a page (`element-header`, `element-toolbar`, `element-content`, `element-aside`, `element-footer` and the others the template brings). A default element is the block `core.category.element/<element id>` on this level: only at the positions of a page, never with `include_pages` or `include_subcategories`, only elements of this category you may view, at most `core.categories.featured` (expert setting). The first one in the content (`element-content`) gives the start page its title. Moved or put into the trash, an element leaves the start page (in the same transaction). `GET /api/v1/categories/{id}/start-page` names the default elements in the content (`elements`, in their order, only visible ones), the template (`template`) and whether you may change them (`manage`). `PUT /api/v1/categories/{id}/start-page/{element}` with `{"shown": true|false}` is the box *Show on the category start page*: it places the element in the content, for the category itself only and after the others, or removes exactly that placement; never twice; placements at other positions stay; needs *Manage*. CLI: `ewiki category start-page show ID`, `ewiki category start-page set ID ELEMENT`. `GET /api/v1/elements/batch?ids=1,2,3&lang=` (at most the larger of `core.categories.featured` and `core.categories.full`) loads several pages at once (as `GET /elements/{id}`); pages you may not view are left out. CLI: `ewiki element batch --query ids=1,2`.
- **Import from other systems** (permission `core.import.run`): an import file (`.ewikiimport`, written by the import helper) is uploaded in parts. `POST /api/v1/admin/imports` with `{"name", "bytes", "sha256"}` begins (`201`, `state: uploading`, `chunk_bytes`: the largest part, limit `core.import.chunk_mb`). Then `PUT /api/v1/admin/imports/{id}/data?offset=N` sends each part as the raw body, in order. A part that does not begin where the upload stands gets `409` with the position (`received` in `GET /api/v1/admin/imports/{id}`); go on from there. After the last part the wiki compares the SHA-256 of the whole file with the one given (`state: refused` if it differs) and queues the check (`queued`). Administrators of the instance can name a file on the server instead: `POST /api/v1/admin/imports/path` with `{"path", "sha256"}`, the path relative to `import.dir` of `config.yaml` (a path outside, also through a symbolic link: `400`; without `import.dir`: `403`). The wiki only reads that file. The check (job `core.import.check`) reads the whole file once and writes nothing: the zip and the manifest, every line against the schema of its kind, every reference, every body as the wiki would store it, every file against its checksum and the checks of uploads. `GET /api/v1/admin/imports/{id}` then has `state` `checked` or `refused`, `progress` (per mille), `manifest` and `report` (`counts`, `losses` the import helper counted, `problems` with `line`, `ref`, `code`, `detail`, at most 500, `more`, `questions`; a file not built as the format says has the one problem `structure` with the first fault). `POST …/{id}/check` checks again; `DELETE …/{id}` removes the run and its uploaded file (a file on the server stays; not during the check: `409`). Audit: `import.upload`, `import.path`, `import.check`, `import.recheck`, `import.delete`. CLI: `ewiki import upload FILE --sha256 SUM`, `ewiki import resume RUN-ID FILE`, `ewiki import list|get|check|delete|path`. Writing (steps 2 and 3 of the import): `PUT …/{id}/answers` keeps the answers to the questions: `target` (the category the import goes into, `0`: the top level; needed), `drafts`, `trash` (carry them over), `gaps` (write the rest although the wiki lacks something the file needs), `inline_resolved` (closed comments on a piece of text too), `skip_marks` (leave out the watches, favorites and likes of the people), `skip_calendars` (leave out calendars and events), `calendar_subscriptions` (carry over subscriptions of addresses outside; off by default), `show_fields` (names of fields the source did not show, to show to everybody; the others are kept for the editors of their page), `permissions` (`target`, the default: the rights of the target apply; `source`: the rights of the source, only as far as the importing person may give them, never more than in the source; a category gets the rules of the source, a page only when the source restricted it), `accept` (per `ref` of an element `{"change", "policy"}`: import it although the test run refused it), `accept_all` (the same for all), `override_reason`. A changed answer sets a tested run back to `checked`. `POST …/{id}/test` queues the test run (`test_queued`, `testing`, `tested`): it goes through every check of the writing with the rights of the person who started it and writes nothing. `POST …/{id}/write` writes after a test run (`write_queued`, `writing`, `written` or `write_failed`; before the test run: `409`); started again, it goes on and writes nothing twice. Both run in the job `core.import.write`. `result` then has `counts` (`group`: created, `group_existing`: matched by name, `category`, `element`, `draft`, `trash`, `revision`, `file`, `file_version`, `comment`, `watch`, `favorite`, `like`, `rules`, `link`, `property`, `property_hidden`, `template`, `redirect`, `calendar`, `calendar_subscription`, `event`, `event_occurrence`), `later` (kinds this wiki does not write yet), `left` (watches, favorites and likes not carried over, counted by `kind.reason`: `answer`, `no_account`, `no_view`, `no_target`, `refused`; `property.empty` for properties without a value), `property_types` (the type found for each key), `hidden_fields` (the fields the source did not show, with the number of their values), `people` (`matched`, `unmatched` names, `more`), `skipped` and `refused` (each with `line`, `ref`, `kind`, `title`, `code`, `detail`; codes: `answer_drafts`, `answer_trash`, `answer_permissions`, `subject`, `ambiguous`, `members`, `answer_inline`, `parent`, `personal`, `changed`, `policy`, `rights`, `invalid`, `no_target`), `review` (after the writing: what somebody should look at, each with `ref`, `kind`, `code`, `detail` and `target`, the element; codes `link_missing` with the address, `query_incomplete` with the question, `placeholder`, `scheduled` with the date a post was planned for in the source: it comes as a draft and is not published by itself), `more`. After all lines the writing puts the addresses of the wiki in place of those of the import file in every version, comment, description of an event (also of a changed occurrence) and parameter of a block the run wrote (`link` counts them); a list whose sources were all not imported becomes a placeholder. `changed` (the cleaning of the wiki would change the page) can be accepted: the page is written in its cleaned version. `policy` (a content policy refuses it) can be passed over by administrators with a reason, as when saving. The others cannot be passed over. A file whose structure is broken is never written. People of the file are matched by user name or by a confirmed e-mail address; a version of a person without an account shows the name from the source and stands with the person who created the target category (on the top level: who imports). Versions keep their author and time; imported versions are not thinned out or deleted by age for `core.import.keep_days` days. An import sends no notifications, webhooks or mails. Audit: `import.answers`, `import.test`, `import.write`, `import.written`, `element.import`, `category.import`, `draft.import`, `acl.import`, `element.acl.import`, `media.import`, `comment.import`, `element.properties_import`, `template.import`, `redirect.import`. CLI: `ewiki import answers|test|write RUN-ID`. **Old identifiers:** a `redirect` line without a path keeps the number, space key and title of the source (`old_id` in `counts` of `result`) for its source system (`system` in `source` of the manifest); the forms of old addresses in `addresses` of the manifest then lead to the imported page or category (`301`; the readable path only for those who may view it, else the lasting link `/e/ID` or `/c/ID`; a title of two pages leads nowhere). `GET /api/v1/admin/imports/old-ids` lists them by source system (`systems`: `system`, `elements`, `categories`, `addresses`, `first`, `last`); `DELETE /api/v1/admin/imports/old-ids/{system}` deletes those of a system and its forms (`{"deleted": N}`; none: `404`); the old addresses then lead nowhere, a later writing of a run keeps them again. Audit: `import.old_ids.delete`. CLI: `ewiki import old-ids`, `ewiki import old-ids-delete SYSTEM`. **Names without an account** (decision of 29.12.2026): `GET /api/v1/admin/imports/names?q=&after=` lists the names of authors of imports who matched no account (`names`: `name`, `counts` with `revisions` and the entries of plugins such as `comments`, `runs` they came from, `suggestions`: active accounts of the same name; 50 at a time, `after` the last name of the page, `more`). `POST /api/v1/admin/imports/names/assign` with `{"name", "user_id"}` gives the versions and comments of the name the account in one transaction; a page whose newest version is one of them shows the account as "changed by". The wiki never assigns on its own; nobody is notified (no entries left: `404`; an unknown or disabled account: `400`). `GET /api/v1/admin/imports/names/assigned?q=&before=` lists the assignments, the newest first. `DELETE /api/v1/admin/imports/names/assigned/{id}` takes one back: its entries that still exist show the name again and stand with whom they stood with before (`{"counts"}`; a plugin that took part is off: `409`). A deleted account takes its assignments with it. Audit: `import.author_assign`, `import.author_unassign`. CLI: `ewiki import names`, `ewiki import name-assign NAME --user_id ID`, `ewiki import names-assigned`, `ewiki import name-unassign ID`. **Undo** (decision of 22.12.2026): `GET …/{id}/undo` says what undoing a written run removes (`categories`: its top categories, `elements`, `drafts`, `files`, `comments` in them, `templates`, `redirects`, `groups`, `old_ids`) and what changed after its writing (`changed`, at most 50, each with `kind`, `id`, `title`, `what`: `version`, `draft`, `added`, `edited`, `deleted`, `settings`, `rules`, `used`, and `at`). `POST …/{id}/undo` undoes the run while `changed` is empty (else `409`; only `written`, `write_failed` and an interrupted `undoing`, else `409`): the top categories go to the trash with everything in them, the templates, redirects (needs the plugin `site.seo`), old identifiers and the groups the run created are deleted, each with what it was in the audit log; the run becomes `undone` and can be tested and written again. Reactions, watches and favorites do not count as edits. Audit: `import.undo`, `import.undone`, `import.undo.template`, `import.undo.group`, `import.undo.old_ids`, `redirect.import_undo`, `category.trash`. CLI: `ewiki import undo-preview RUN-ID`, `ewiki import undo RUN-ID`. **Report to download** (decision of 22.12.2026): `GET …/{id}/report?format=csv|pdf&lang=de` returns everything the result shows (what the file holds, problems of the check, written, not imported yet, not carried over, people, refused, left out, to look at, with links) as a file; texts of the file never become formulas in the CSV. CLI: `ewiki import report RUN-ID --format csv > report.csv`. When a writing ends (`written` or `write_failed`), the person who started it gets a notification (kind `import_done`) with the link to the report. **From a plugin** (decision of 29.12.2026): `GET /api/v1/admin/imports/importers` lists the importers of SDK plugins (`importers`: `plugin`, `name`, `label`, `description`). `GET …/importers/{plugin}/{name}` gives the form of one (`form`: the JSON schema, `params`: its fields, `covered` and `not_covered`: what it covers and what not). `POST …/importers/{plugin}/{name}` with `{"answers": {"field": "text", …}}` checks the answers against the form and starts the delivery (`201`, `state: delivering`, `delivery`: plugin, importer, warnings). The wiki builds the file from the lines, files and manifest the plugin sends, checks each part (a line of a known kind in order, no unknown field, the SHA-256 of each file, the limits of an import file) and queues the dry run (`queued`), or ends the run as `failed` with the reason. The answers are kept only while the plugin delivers, never stored and never in the audit log; a delivery stopped by a restart becomes `failed` (start it again). A delivery takes at most `core.import.deliver_hours`. Audit: `import.plugin`, `import.delivered`. CLI: `ewiki import importers`, `ewiki import importer PLUGIN NAME`, `ewiki import plugin PLUGIN NAME --answers JSON`.
- **State of the wiki:** `GET /api/v1/admin/status` (administrators only) returns `version`, `updates_available` and `updates_checked_at` from the last check (it does not ask GitHub), `mail_failed` and `mail_queued`, `queue_pending` and `queue_oldest` of the change queue, `login_failed_24h`, `audit_forward_errors`, `plugins_inactive` (switched on but not active), `placements_missing` (blocks at positions their template does not have; they are not shown), `restart_pending`, `build_failed`, `license_level` and `database_level` (`ok`, `info`, `warning`, `error`). Also the parts of the overview of the administration, each only with the permission of the matching page: `updates` (only with `core.plugins.manage` and for administrators of the whole instance: `core` from the last check with `security` and `security_notes`, `install` with `kind` `docker`/`systemd`/empty, `image`, `origin` `published`/`self-built`, `dir` and `commands`, each with `kind` and `lines`; in Docker `timer` with the checked state of the update helper `scripts/update-docker.sh` – `mode`, `next_run`, `window_minutes`, `last_run`, `last_result`, `last_version`, `updated_at`, `fresh` – or `null`, and `timer_error` `unreadable` when its file does not pass the checks), `plugins` (`total`, `enabled`, `active`, `in_process`; `core.plugins.manage`), `users` (`active`, `disabled`, `invited`, `directory` with the last run per directory; `core.users.manage`), `security` (`providers` with the number of required factors, `factors`; `core.settings.manage`) and `license` (as `GET /api/v1/admin/license`; `core.license.manage`). The wiki never runs the commands itself. CLI: `ewiki status`.
- **New submissions:** `GET /api/v1/x/content.forms/submissions/recent?limit=8` lists the forms with submissions of the last 90 days whose submissions you see (`element_id`, `titles`, `last`, `unseen`), newest first. CLI: `ewiki form recent`.
- **Notifications:** `GET /api/v1/me/inbox` lists your own notifications, newest first: `items`, `unread` (number of all unread ones) and `more` (there are older ones). Query parameters: `limit` (1–200, default 30), `before` (id of a notification: only older ones; an id that is not yours gives an empty list) and `unread=1` (only unread ones). Each item has `id`, `kind`, `title`, `body`, `link`, `actor` (display name), `actor_id` (only if you may open that person), `created_at`, `read_at` and `popup`. CLI: `ewiki inbox list [--limit N] [--before ID] [--unread] --as USER`.
- **Pop-up notifications:** `GET /api/v1/me/inbox/popups` lists your own unread notifications marked as pop-up, oldest first, at most `core.notify.popups` (expert setting); each has `id`, `title`, `body` (plain text, at most 200 and 2,000 characters), `link` and `popup`. The interface shows each once as a dialog and marks it read with `POST /api/v1/me/inbox/read`. Pop-ups are created by the core and plugins (`notify.Message` with `Popup`, for example the workflow step *Message* with `"popup": true`), never for other people through the API. CLI: `ewiki me inbox popups`.
- **Recently changed:** `GET /api/v1/recent?limit=10&category=ID` lists recently changed pages, `?by=me` the pages you edited last (newest own revision first); always only what you may see.
- **Link previews:** `GET /api/v1/link-previews?element=ID&url=…` (signed in) gives `{"preview": {title, description, status}}` for an address in a block `link-preview` that shows it only to those allowed, read by the plugin with your own connection; `null` without a connection, without a plugin for the address or when it does not answer. Only for pages you may see (else `404`); at most 60 a minute (`429`).
- **Editor commands:** `GET /api/v1/editor/commands` (signed in) lists the commands of SDK plugins for the "/" menu (`plugin`, `name`, `labels`, `params`). `POST /api/v1/editor/commands/{plugin}/{name}` with `{"element": ID or 0, "selection": "…", "params": {…}}` runs one and gives `{"markdown": "…"}` to insert; nothing is saved. The form is checked against the command's schema (`400`); only on a page you may edit; unknown commands `404`; at most 30 a minute (`429`).
- **Exports in formats of extensions:** `GET /api/v1/exports/formats` lists the formats (`plugin`, `exporter`, `label`, `description`, `options`). `POST /api/v1/exports` with `{"plugin", "exporter", "objects": [{"kind": "element"|"category", "id"}], "recursive", "options", "lang"}` asks for an export (`202` with `id`); every element must be visible to you (else `404`), the options must fit the schema (else `400`), at most 50 objects and `core.plugins.sdk_exports_per_day` exports a day (else `429`). `GET /api/v1/me/exports` lists your exports with `status` (`pending`, `running`, `done`, `failed`), `GET /api/v1/me/exports/{id}/file` downloads a finished one, only your own, for seven days. **Changes from chat** (decision of 29.12.2026): `GET /api/v1/me/confirmations` lists the open changes you asked for in chat through a plugin; `GET /api/v1/me/confirmations/{code}` shows one (plugin, `summary` of the plugin, `action_summary` of the wiki, `method`, `path`, `body`, `expires_at`; another person, a wrong code or an ended request: `404`). `POST …/{code}/confirm` carries it out through the API as your own request (`{"status", "ok", "answer"}`; `403` `reauth_required` when the action needs a fresh sign-in, the request stays open); `POST …/{code}/refuse` (`204`). Audit: `plugin.chat.request`, `plugin.chat.confirm`, `plugin.chat.refuse`, `plugin.chat.failed`, `plugin.chat.expire`. CLI: `ewiki me confirmations`, `ewiki me confirmation CODE`, `ewiki me confirm CODE`, `ewiki me refuse CODE`.
- **Channels of extensions for one's notifications:** `GET /api/v1/me/notify-channels` lists them with `enabled` and `off_reason` (why the extension switched it off). `PUT /api/v1/me/notify-channels/{plugin}/{channel}` with `{"enabled": true|false}` switches one (`204`); never with a key (`403`), because the texts of one's notifications go to the extension.
- **Publish options of extensions:** `GET /api/v1/publish-options` (signed in) lists them (`key`, `plugin`, `labels`, `description`, `params`). Choose one with `options["<plugin>.<name>"]` when publishing a draft (`POST /api/v1/drafts/{id}/publish`): an object of its fields (also as texts, as the dialog sends them; `null` or missing: not chosen). A value that does not fit its form is refused (`400`), also when scheduling.
- **Content policies:** saving a page (`POST /api/v1/elements`, `PUT /api/v1/elements/{id}`, publishing a draft, restoring a version) or a comment may be stopped by a content policy of an extension: `422` with code `policy_refused` or `409` with `policy_warning`; `detail` is JSON with `findings` (`plugin`, `policy`, `labels`, `refuse`, `failed`, `messages`). Send the same request again with `"accept_warnings": true` to save despite warnings, or (administrators) with `"override_policy": "reason"` (10 to 1000 characters) to override a refusal; both go into the audit log. Instance administrators read and set the choices per policy with `GET`/`PUT /api/v1/admin/plugins/sdk/{id}/policies` (`{"policies": {name: {off, allow_on_failure, with_person}}}`; setting needs a recent sign-in).
- **Lists from sources of extensions:** `GET /api/v1/elements/{id}/macro/{index}` renders a block *list from a source* for the caller (the page itself holds a placeholder); with `fresh=1` a list kept for the caller is read anew. Instance administrators read and set whether such lists are kept for their readers with `GET`/`PUT /api/v1/admin/plugins/sdk/{id}/source-keep` (`{"on": true, "seconds": 0}`; 0: until new data is there, at most 2592000; setting needs a recent sign-in).
- **Choosing an instance:** `GET /api/v1/instances?type=&permission=&q=&lang=&limit=` lists the pages of an element type on which you have an instance permission of that type (`items`, as `GET /api/v1/elements`, by title; `limit` default 50, at most 200; `q` searches the titles). The dialog of a block uses it for a setting that chooses an instance (`x-ewiki-instance`). A permission that is not one of instances of the type gives `400`. Saving a page checks the chosen page again: every new use of such a block needs the permission on it (`403`); a block of a plugin that is off now cannot be placed anew (`409`). CLI: `ewiki instance list --type … --permission …`.
- **Data for reports:** `GET /api/v1/data` lists the kinds of data that blocks and plugins keep (schema, `complete`). Kinds of SDK plugins (`opaque`, from `element_data`) show only the fields the plugin gives to reports; their entries belong to the whole element (`lang` empty, found with every `lang`), and `q` looks only at their label. `GET /api/v1/data/{kind}?category=ID&state=open,decided&from=2026-01-01&to=…&person=ID&ref=ID&element=ID&lang=en&q=word&sort=-day&limit=50&offset=0` gives the entries with `total` (each with `element_id`, `category_id`, `lang`, `rev`: the version it was written from, `data`); `person=me`: your own entries (signed in only); `no_day=true`: only entries without a day; `elements=4,9`: only of these elements (at most 1000); `prefer=de`: of every page only the entries of one language version (this language, else the original language of the page; the reports of tasks, dates and decisions and the calendars do this with the reader's language, so a page in two languages appears once); only of elements you may see, never from the trash, hidden ones with `hidden=true`; `direct=true` without sub-categories; `sort`: `day`, `-day`, `at`, `-at`, `when`, `-when` (by day, then the time), `num`, `-num`, `label`, `state`, `page`; at most 500 per answer. `people` gives the names of the people in fields of the type `person` (id → name), only of people you may find (yourself, all with `core.users.list_all`, the members of your groups with `core.users.list_own`; never for guests, never disabled users). `POST /api/v1/admin/data/rebuild` with `{"kind": "…"}` (or `{}` for all) builds the data again from the latest versions (`core.settings.manage`). **Tasks in pages:** task items (`- [ ] …`) with `@name` or a date (`:date{value=2026-11-30}`) are kept as the kind `core.html.task` (fields `title`, `day`, `state` `open`/`done`, `person`, `item` = the number of the task item on the page, counted from 1 in the order of the page, nested items included; one entry per person; not in blocks shown only to some readers). `POST /api/v1/x/core.html/tasks/{id}/{n}` with `{"rev": 4, "done": true, "lang": "en"}` ticks task item `n` (or opens it again with `false`): with the permission to edit the page every task, as a person of the task with `core.html.task_done_own`; `rev` must be the latest version (else `409`); `lang` defaults to the original language. It saves a new version that changes only this checkbox; the answer is `{rev, state}`. CLI: `ewiki tasks done ID N --json '{"rev": 4, "done": true}'`, own tasks with `ewiki data query core.html.task --query person=me --query state=open`.
- **Maintenance:** `GET /api/v1/admin/maintenance` and `PUT /api/v1/admin/maintenance` with `{"mode": "read_only", "message": {"en": "…"}, "until": "2026-11-23T18:00:00+01:00", "run_jobs": false}` (`mode` empty: off; administrators only). During maintenance the server answers changes of others with `503` and the code `maintenance` (and `Retry-After`); `GET /api/v1/site` carries `maintenance` (mode, message, until), `null` when off.
- **Consent:** `GET /api/v1/me/consent` (own acceptance of the privacy policy, and `purposes`: each voluntary consent asked for, with `granted` true, false or `null`), `POST /api/v1/me/consent` with `{"kind": "privacy", "version": 1}` (only the version in force, else `409`) or `{"kind": "purpose", "purpose": "site.stats.personal", "version": 1, "granted": true}` (agree or decline, at any time); `GET/PUT /api/v1/admin/consent` (settings, see configuration `consent`; a `PUT` without `purposes` keeps them); `GET /api/v1/admin/consent/purposes` (the purposes plugins announced, with their settings); `GET /api/v1/admin/consents?version=&purpose=&limit=&offset=` (proof, also of a purpose; `format=csv`). `GET /api/v1/site` carries `consent` (`cookies`, `privacy`, `purposes`), `null` when off. While the privacy policy is not accepted, sessions get `403` with code `consent_required`. Guests send the purposes they agreed to in the header `X-Ewiki-Consent`.
- **Settings:** `GET /api/v1/admin/settings` and `PUT /api/v1/admin/settings` answer `{config, path, locked, nodes, nodes_differ}`: `nodes` are the nodes that reported in the last 10 minutes with the fingerprint of their fixed values (`node`, `file_sum`, `seen_at`), `nodes_differ` is true when they differ; `locked` lists the settings `config.yaml` fixes (and those that live only there); a change to one of them gives `400`, secrets come masked (`********`, sent back unchanged they are kept while their destination stays). The settings are stored in the database; `409` means that another node saved at the same time more than three times in a row. `GET /api/v1/admin/settings/export` delivers `{file, name}` (a settings file, `kind: settings`). `POST /api/v1/admin/settings/import` with `{file, apply}` answers `{changes: [{key, old, new}], locked, skipped, applied}`; without `apply` nothing changes. Both need the permission `core.settings.manage`; details in [configuration.md](../admin/configuration.md).
- **Own account:** `PUT /api/v1/me` changes `display_name`, `email`, `language`, `time_zone` (an IANA name the server knows, such as `Europe/Vienna`; `""` for the time zone of the wiki; `Local` and unknown names give `400`) and `prefs` (audit `user.update_self`); `GET /api/v1/auth/me` returns them in `user`. CLI: `ewiki me update`.
- **Hint on long sentences:** `GET /api/v1/site` carries `readability` (`mode` `off`/`offered`/`on`, `sentence_words`, `word_letters`, `max_kb`); the site setting is `ui.readability` in `PUT /api/v1/admin/settings` (administrators only, checked: `400` outside the ranges). The own choice is the preference `readability` (`on`, `off`, `""` = as the site decides) in `PUT /api/v1/me`; `GET /api/v1/me/prefs` also returns `readability` with `site` (the mode) and `active` (whether the hint is on for the person). The counting runs in the browser; there is no route that receives text for it.
- **Listing elements:** `GET /api/v1/elements?q=&type=&category=&recursive=1&sort=title|updated|created|type&limit=&offset=` delivers `{items, total, more}` with `category_path` (only visible elements, all for administrators). `total` counts only up to `core.request.count_ahead` (expert setting, 1000) beyond `offset`; `more: true` means there are more. The query of properties (`POST /api/v1/x/core.properties/query`) counts its rows the same way.
- **Short URLs:** `short_url` with `POST /elements`, `PATCH /elements/{id}`, `POST/PUT /categories` (empty = remove). `GET /api/v1/resolve?path=calendar` delivers `{type, id}`.
- **Watching:** `PUT /api/v1/me/watches {"target_type": "category"|"element", "target_id": 12, "mode": "link"|"content", "recursive": true}`; status for a target: `GET /api/v1/me/watches?target_type=element&target_id=5`.
- **Feeds:** `GET /api/v1/feeds/categories/{id}?format=atom|rss&lang=en[&content=1]` (when switched on in the category), blog/FAQ under `/api/v1/x/content.blog|content.faq/elements/{id}/feed`. Feed readers without sign-in use a personal feed key as `&token=…`: `POST /api/v1/me/feed-keys {name}` makes one and returns it once (only its hash is stored). A person may have several (expert setting `core.feeds.keys_per_user`); `GET /api/v1/me/feed-keys` lists them without the keys, `DELETE /api/v1/me/feed-keys/{id}` deletes one, `DELETE /api/v1/me/feed-keys` all. A key only counts for feed and calendar routes, only with a session can keys be made, and never with more rights than its person has. Those who manage people (`core.users.manage`) list and delete the keys of an account: `GET`/`DELETE /api/v1/admin/users/{id}/feed-keys`.
- **Task lists** (`core.tasks`): `GET /api/v1/x/core.tasks/elements/{id}/tasks?status=open,in_progress&done=1&mine=1&lang=en` returns the tasks (pages of the list's category with a status) by due date as rows of the property query (`rows`, `columns`, `refs`, `total`; at most 500), with `info` (`can_create`) and `can_assign`. Without `status` finished tasks are left out unless `done=1`. `POST …/tasks` with `{"title", "due", "status", "priority", "assignees", "category_id", "lang"}` adds a task on behalf of the list (needs `core.tasks.write`; 201 with `id`). The status and the other values change through `PUT /api/v1/x/core.properties/elements/{id}`. Giving a task to other people, or taking it away from them, needs `core.tasks.assign` on every way (403 otherwise); adding or removing oneself does not. Changing properties counts the permissions of the instance a page was created through, as saving it does. `PUT /api/v1/x/core.tasks/tasks/{id}/status` with `{"status"}` changes only the status: for who may change the task, or for the people it is assigned to with `core.tasks.complete_assigned` of its list (the list answer has `can_complete_assigned`); 403 otherwise. CLI: `ewiki tasks list ID`, `ewiki tasks add ID`, `ewiki tasks status ID`.
- **CAMPUSonline** (`uni.campusonline`): `GET /api/v1/x/uni.campusonline/elements/{id}/courses?lang=` lists the courses of an element *Courses* (`courses` with `uid`, `code`, `title`, `type`, `semester_hours`, `credits`, `language`; `truncated`, `semester`); `GET …/courses/{uid}` gives the details (`sections` as sanitized HTML, `lecturers`) only for a course of that list (else 404). Readers of the element may use both. Not set up: 409. `GET …/status` and `POST …/test` need `uni.campusonline.manage`. CLI: `ewiki campusonline courses ID`, `ewiki campusonline course ID UID`.
- **Sources:** fields such as `more_sources` (blog, FAQ, calendar), `sources` (carousel) and the macro parameter `source` take sources as text: `category:12+sub; category:7; tag:hr; type:core.html; elements:4,9; search:holiday; props:status = open && due <= today+7d`, depending on the place additionally `feed:https://…` (macro `news`), `calendar:ID` and `ical:https://…` (calendar, macro `events`). **Forms** (`content.forms`): `GET …/elements/{id}/start` delivers the token (signed, at least 2 s old, at most 24 h), the state (`""`, `not_open`, `closed`, `sign_in`, `full`, `already`) and the pre-filled values; `POST …/elements/{id}/submit` as `multipart/form-data` with the part `data` = `{"values": {ID: value}, "token": "…", "website": "", "nonce": "…"}` (`nonce` only with `pow_bits` from `start`: the SHA-256 of `token:nonce` starts with this many zero bits; repeating groups as a list of objects, errors there as `GROUP.ROW.FIELD`; signature as text or file `file.ID` (PNG)) and files `file.FIELD` (comments `comment.FIELD.N`) or as JSON without files; answer `201 {id, message}`, on errors `422 {"error": {"code": "invalid", "fields": [{field, code, param}]}}`. `search:` (full-text search, at most 100 hits) and `props:` (property filter as in the report, filters separated by `&&`, at most 200 hits; only with the property plugin active) are resolved with the permissions of the readers. A `-` before a source excludes it (`-tag:internal`), a `+` requires it additionally (`+tag:top`); in JSON as `"mode": "exclude" | "require"`. `POST /api/v1/sources/preview` with `{sources, category_id, lang}` delivers `{total, items}` (the first 5 titles) with the permissions of the caller (signed in only). **Pages of macro lists:** parameters `limit`, `paginate` (`yes`/`no`), `per_page`; `GET /api/v1/elements/{id}/macro/{index}?page=N&lang=` delivers only this macro (`{html}`), `GET /api/v1/elements/{id}?mp=INDEX-PAGE` the whole page with this page of the list. Upper limit: setting `lists.max_items` (`PUT /api/v1/admin/settings` with `{"lists": {"max_items": 2000}}`). Invalid input gives `400`. `GET /api/v1/x/content.events/calendars/{id}/events` also delivers events of further calendars (`source`, read-only) and external events (`external: true`, negative `id`).
- **Website template per category:** `PUT /api/v1/categories/{id}` with `{"template": "theme.cms"}` (only active template plugins, `""` = inherit; permission *Manage*). Categories deliver `template` (own) and `effective_template` (the one that applies, `""` = site template); `GET /api/v1/site` lists the active templates under `templates`.
- **Permission rules:** rules of a category (`GET`/`POST /api/v1/categories/{id}/acl`) or of an element (`GET`/`POST /api/v1/elements/{id}/acl`) replace those from above; there is no `inherit` any more. Every rule delivers `granted_by` (who gave it, `null` = the system), `grantor_gone` (the person who gave it was deleted), `effective` and `effective_actions` (what it gives right now, at most what the grantor has) and `limited`. `POST …/acl/adopt` copies the rules that apply from above (keeping their grantors; `400` if there are rules already; on a category permission *Manage*, on an element *Give rights*). `DELETE /api/v1/admin/users/{id}` first fixes the rules the person gave at what they give now (`grantor_gone`).
- **Saving the rights of a page at once:** `PUT /api/v1/elements/{id}/acl` with `classification` and, optionally, `rules` saves both in one transaction (the dialog *Rights* of a page). The list works as for categories: own rules by `id`, rules of the category taken over by `from` (the `id` from `from_category` of `GET …/acl`, only while the page has no rules), new ones with neither; missing rules are removed. Every rule is checked as when added; nobody takes away their own permission to give rights (`400`); a list that changed meanwhile gives `409`. Without `rules` the rules stay as they are.
- **Retention per category and legal hold:** `GET /api/v1/categories/{id}/retention` shows `own` (the values set here or `null`), `rule_from` (the category whose rule applies, `0` = only the site's), `site`, `effective`, `legal_hold`, `legal_hold_note` and `held_by` (the category whose hold applies, itself or above; `0` = none). `PUT` takes `{"retention": {"all_days", "daily_days", "weekly_days", "keep_days"}}` (each optional, 0–36500; per value the one that keeps more applies), `{"inherit": true}` (remove the rule) and `{"legal_hold": true|false, "legal_hold_note": "…"}` (a reason is required to set and to lift; both in the audit log). Permission `core.settings.manage` and view of the category. `GET /api/v1/admin/retention/preview` counts what the next run would remove (`revisions`, `media_versions`, `trash`, `audit`, `categories` the caller may see, `others`, `held`). CLI: `ewiki category retention get|set ID`, `ewiki retention preview`.
- **Saving the rules of a category at once:** `PUT /api/v1/categories/{id}/acl` with `{"rules": [...]}` replaces the own rules in one transaction (tab *Permissions* of the settings). An own rule is in the list with `id`, one taken over from above with `from` (the `id` of the inherited rule; only while there are no own rules), a new one with neither (`subject_type`, `subject_id` or `subject_name`). Own rules that are missing are removed. Every rule is checked as when adding and changing; a rule left as it is keeps its grantor, a changed or new one is given by the caller. If one rule is refused, everything stays as it was (`400`). If the list changed meanwhile, the answer is `409`. At most 500 rules. The answer is the rules as saved; empty if the caller took away their own access with it. Permission *Manage*. CLI: `ewiki category acl set ID --json @rules.json`.
- **Spaces and the settings of every category:** spaces are the top-level categories; their address is their path or a short URL (no key any more). Settings of every category, inherited by the subcategories: `GET`/`PUT /api/v1/categories/{id}/settings` with `{"own_tree": true, "shortcuts": [{"label": {"en": "Forms"}, "url": "/hr/forms"}], "allowed_types": ["core.html"], "language": "en"}` (navigation, logo, colour and display: part `core.categories.look`; types, macros and language: part `core.categories.policy`; each part only for what changes). Offer as a template: `PUT /api/v1/categories/{id}/template` with `{"offered": true}` (*Manage*; not for the categories *Website* and *Personal*). `GET /api/v1/categories/{id}` also delivers `space` (the space of the category or `null`) and `parts`, the parts of managing it the caller may do (all of them with *Manage*). Templates: `GET /api/v1/categories/templates` (categories offered as templates, only visible ones); a new category from a template: `POST /api/v1/categories/from-template` with `{"template_id": 5, "parent_id": 0, "titles": {"en": "Project X"}, "with_pages": false}` (`View` on the template and the permission to create at the target). Templates of extensions (SDK plugins): `GET /api/v1/categories/{id}/extension-templates` (only where the caller may create), their questions as a form `GET …/extension-templates/{template}/questions`, and `POST …/extension-templates/{template}` with `{"answers": {…}}` (and `accept_warnings`/`override_policy` as for a save) creates what the template makes, all at once or nothing; answer `201` with `{"categories": [ids], "elements": [ids]}`. Archiving: `POST /api/v1/categories/{id}/archive` with `{"archived": true|false}` (part `core.categories.archive`); categories deliver `archived` (also inherited) and `archived_at`. Export: `GET /api/v1/categories/{id}/export` (JSON Lines, part `core.export.category`); import: `POST /api/v1/categories/import?parent=ID` with the file as body (`0` = a new top-level category), answer `{category_id, categories, elements, templates, skipped}`. Page templates of a category (for it and below): `space_id` when saving, `GET /api/v1/templates?category=ID`. Personal space: `POST /api/v1/spaces/personal` (permission `core.spaces.personal`; `201` when it is created, `200` with the existing one) delivers the category; it lies in the category *Personal* (`personal_root`). `space` delivers `member` (own permissions as person, group or role) and `personal`. Requesting access: `POST /api/v1/access-requests` with `{"type": "category"|"element", "id": 12, "message": "…"}` (always `202` with `{"sent": true}`, at most 10 per day, otherwise `429`); open requests `GET /api/v1/categories/{id}/access-requests` (part `core.categories.members`), answering `POST /api/v1/access-requests/{id}` with `{"grant": true, "preset": "reader"|"editor"}` or `{"grant": false}`. Classification: `PUT /api/v1/categories/{id}` with `{"classification": 0..3}` (`-1` = as above); categories deliver `classification` and `effective_classification`. Views: `POST /api/v1/elements/{id}/view` (only counting, per page and day); analytics: `GET /api/v1/categories/{id}/insights?days=30&lang=en` (part `core.insights.view`). Further settings: `allowed_macros` (empty = all), `accent` (`#rrggbb`, contrast ≥ 4.5:1 to white, otherwise `400`), `logo` (`/api/v1/files/…` or `/api/v1/media/…`).
- **Comments:** `GET /api/v1/x/core.comments/elements/{id}/comments` answers `{"comments": […], "can_read": true, "can_comment": true}`; without `core.comments.read` the list is empty and `can_read` is `false`. Writing needs `core.comments.write` (a reply also reading), changing the own comment `core.comments.edit_own`, deleting it `core.comments.delete_own`, deleting others `core.comments.moderate`; `body` is Markdown as on pages, with blocks (a block whose settings need a permission needs it here too), `html` the HTML as the reader sees it (ids with the prefix `c<id>-`, headings two levels down); every comment says `can_edit`, `can_delete`, `pending` (waiting for approval) and `guest`. The list also says `can_moderate` and `moderated`. Approval: `POST /api/v1/x/core.comments/comments/{id}/approve` (`core.comments.moderate`; `409` if it does not wait). Setting of a place: `GET /api/v1/x/core.comments/moderation?category=ID` or `?element=ID` answers `{moderated, own, from, can_change}` (`from`: `element`, `category` or `site`); `PUT` with `{"category_id": 3, "moderated": true}` or `{"element_id": 7, "moderated": null}` (null: as above; `core.comments.moderate`). Whole site: `GET`/`PUT /api/v1/x/core.comments/settings` with `{"moderation": true}` (`core.comments.settings`). Guests send `{"body": "…", "name": "…"}`; too many answer `429`.
- **Switches of features** (comments and reactions; decision of 22.12.2026): `GET /api/v1/elements/{id}/switches` and `GET /api/v1/categories/{id}/switches` list each feature with `own` (`true`, `false` or `null` for as above), `on` and `from` (`element`, `category`, `site` when the administration switched it off for the whole site, `default`). `PUT` with `{"core.comments": false, "core.reactions": null}` sets them (a page: *Edit*; a category: *Manage*; audit `feature.switch`); `400` for an unknown feature. Where a feature is off, `GET /api/v1/x/core.comments/elements/{id}/comments` answers `{"comments": [], "off": true}` and the summaries of reactions `{"reactions": [], "off": true}`; new comments, edits and reactions are `403`. The plugins switch them off for the whole site with `PUT /api/v1/x/core.comments/settings` or `/api/v1/x/core.reactions/settings` and `{"enabled": false}`; nothing below can switch them on then.
- **Groups of a category** (part `core.categories.members`): `GET /api/v1/categories/{id}/groups` (with members), `POST /api/v1/categories/{id}/groups` with `{"name": "Editors", "description": "…", "scope": "category"|"subtree"|"global"}` (`global` needs `core.groups.publish`; `409` for a name the category has already, `400` for a name with ` / `), `PUT /api/v1/category-groups/{id}` (the same fields; a narrower scope is `409` while rules outside it name the group), `DELETE /api/v1/category-groups/{id}` (with the rules that name it), members `PUT`/`DELETE /api/v1/category-groups/{id}/members/{user}` (`204`). Groups that rules in a category may name besides the groups of the site: `GET /api/v1/categories/{id}/usable-groups` (*View*). `GET /api/v1/groups` lists published groups of categories with `category_id` and `category` (titles, only if the caller may see the category); the routes under `/api/v1/admin/groups` answer `409` for groups of categories.
- **Property extensions:** `POST /api/v1/x/core.properties/query.csv|query.xlsx` with a query or the body of `/report` (Excel without formulas, never strictly confidential rows); `POST …/trend` with `{"report": {…}, "key": "status", "weeks": 12}` → `{weeks, series:[{value, values}]}`; saved views `GET|POST …/databases/{id}/views`, `DELETE …/views/{id}`; subscriptions `GET|POST …/subscriptions`, `DELETE …/subscriptions/{id}` (`frequency`: `daily`|`weekly`). With `"export_mode": "original"` (query) or the parameter `export_mode` (report, database) values with `=` become formulas and CSV cells are not protected. Categories: `"watermark": "auto"|"off"|""` and `"downloads": "auto"|"allow"|""` (`""` = as above).
- **Events:** `POST /api/v1/x/content.events/calendars/{id}/events {"title", "starts_at", "ends_at", "all_day", "tz": "Europe/Vienna", "rrule": "FREQ=WEEKLY;BYDAY=MO", "registration": true, "capacity": 20, "reminders": [1440]}`; events of a period with `GET …/calendars/{id}/events?from=…&to=…` (series are expanded, `occurrences[].date` is the key for registrations; `sources` lists the further calendars the reader may view and the subscriptions, each with `key` (`calendar:ID`, `ical:URL`), `name`, `color` and `hidden`, from `source_settings` of the calendar: `[{"source": "calendar:12", "name", "color": "#rrggbb", "hidden": true}]`, only for sources in `more_sources`, at most 30). Registering: `POST …/events/{id}/registrations {"occurrence": "2026-11-23"}` (`interested: true` only for reminders).
- **Signer of e-mail (admin):** `GET /api/v1/admin/mail/signer` (`plugin`: the chosen SDK plugin, empty for the S/MIME plugin of the wiki; `send_unsigned`; `plugins`: the SDK plugins that can sign, with `mail.sign` confirmed; `available`: the chosen plugin can sign now). `PUT` with `{"plugin", "send_unsigned"}` chooses (recent sign-in; a plugin that cannot sign: `400`; audit `mail.signer`).
- **E-mail queue (admin):** `GET /api/v1/admin/mail` (status with counters per recipient), `GET /api/v1/admin/mail/outbox?status=failed&q=…`, `GET /api/v1/admin/mail/outbox/{id}` (with recipients and the last server answer).
- **Limits of sending (admin, main site):** `GET /api/v1/admin/mail/limits` (the limits with the counts of the current period, at most 20 keys each), `POST` with `{"scope": "all|sender|source", "key", "max", "warn_at", "period_seconds", "enabled", "note"}` (`201`), `PUT /api/v1/admin/mail/limits/{id}`, `DELETE …/{id}` (`204`). Changes need a recent sign-in; audit `mail.limit.create|update|delete`. Other sites: `403`.

## Action register

Every route is an **action** with an entry in the action register, in the format `ewiki.plugin.v1.Action` (`sdk/proto/ewiki/plugin/v1/action.proto`). From it the wiki checks that every action is reachable by API, CLI and interface, and builds the CLI commands for actions without a hand-written command.

- **Where:** the core in `internal/actions/core/<area>.yaml`, core plugins in `plugins/<plugin>/actions.yaml` (paths relative to `/api/v1/x/<plugin-id>/`, added with `actions.Add` in `actions.go`).
- **Required per entry:** `id` after the namespace rule, `category` (`CATEGORY_ACTION`, or `CATEGORY_PROTOCOL` for calls of other systems), `method`, `path`, `summary` in German **and** English, exactly one of `permission`, `signed_in`, `public`, and for actions `cli` and `ui` or an exception approved by the project owner (`exceptions`).
- **Success status:** every action (`CATEGORY_ACTION`) names `success_status`, and the examples check it exactly: `201` when something new with its own address is created, `202` when work starts in the background (e.g. building plugins, a restart, an access request that notifies), `204` without content, otherwise `200`. `DELETE` answers `204`; another status needs a documented `response`.
- **Comment at the route:** `// action: <id>` directly above `s.handle(…)` or `host.Handle(…)`.
- **Checks:**
  - `TestActionRegister` (stage 1): register and routes agree, the comments match. Every route has an entry; a new route without one fails the CI. The tables under "Endpoints" must list exactly the routes of the register. A route only on the mux and not recorded (`h.RecordRoute`) is found as well. Routes a shared helper registers name their action where the helper is called: `// action: <id> for <METHOD> <path>`.
  - `TestNoServerErrors` (stage 2, "no crash"): every route of the register gets wrong input (invalid or too large ids, broken JSON, wrong types, nonsense parameters), as administrator, as signed-in person without permissions and as guest. No answer may be a 5xx. Exceptions are listed with a reason in `notProbed`.
  - `TestActionExamples` (stage 2): every example (`examples`) runs on the API and on the command line with the same result (status, `expect_json` as a subset of the answer). `given` first creates, freshly for each way and as administrator, what the example builds on; `${given.<action>#<example>.<field>}` fills in values from it, `${unique}` makes names unique, `${unique_lang}` gives an unused language code for local use (`qaa`–`qtz`). `as: self` runs the example as a fresh account of its own (actions on your own account); its given examples with `as: self` run as the same account, those with `as: other` as a second account (the one of `${other.…}`). Lists and objects from `${given…}` are filled in as JSON. `${self.id|name|password}` and `${other.id|name|password}` (another signed-in person) fill in such accounts, `${ssh_key}` a fresh public SSH key, `${totp:SECRET}` the current code of an authenticator app (e.g. with the secret of a given example). `${webauthn.create:REF}` and `${webauthn.get:REF.PATH}` answer the options of a given example with the software passkey of the own account (setting up, signing), `${pkcs12:ADDRESS}` is a certificate with its key from a test authority (password `s`). `${mail_link:ADDRESS:PARAM}` is PARAM of the link in the newest e-mail to ADDRESS (the examples send through a mail server of the tests), `${smtp_port}` its port. `requires` names real test systems an example needs (`actions.TestSystems`: `opensearch`, `elasticsearch`, `meilisearch`, `ldap`, `keycloak`, `collabora`, `onlyoffice`, `microsoft365`); `${system.<name>.<field>}` fills in their address or key. Such examples run only where the systems are started (environment variables `EWIKI_TEST_<NAME>_<FIELD>` from `tests/search/start.sh`, `tests/auth/start.sh` and `tests/office/start.sh`; `microsoft365` is the public discovery of Microsoft and runs in the CI only) and are skipped elsewhere; with `EWIKI_TEST_EXAMPLE_SYSTEMS=opensearch,…` only they run, and the systems must be running (CI jobs `search`, `auth` and `office`). `${local_plugin:ID}` creates a fresh local plugin with this id and fills in its folder, `${plugin_root}` is the folder of these plugins (for trusted sources). For critical actions (`safety.recent_sign_in`) the command line way runs as the command line on the server; before, `--as` (no sign-in) must be refused. `body_text` sends a body that is not JSON (e.g. an export), with the type `body_type` (`application/x-ndjson`, the default, or `application/octet-stream` for a part of a file); `${given.REF.$raw}` is the whole answer. Actions with an approved exception for the command line run on the API only. `<field>` can be a path such as `deliveries.0.id`; for an answer without content (204) the fields of the request are used. Uploads: `form` (text fields) and `files` (`field`, `name`, `content_type`, `text` or `base64`) instead of `body_json`. `as: member` gets exactly the permission of the register (global through a role, for categories through a rule on the category of the parameter); in addition a person without that permission must be refused on both ways. Actions without an example are listed in `internal/actions/examples-missing.txt`; the list may only get shorter. Every changing action (`safety.changes`) writes an audit entry (decision of 22.12.2026): `safety.audit_event` names it (several separated by commas, one of them must be written). After each successful example the test reads the entries the request wrote (by its User-Agent) and checks them. An action without an entry is listed in `internal/actions/audit-missing.txt` (the list may only get shorter) or named with its reason in `auditNotNeeded` (`internal/server/auditentries_test.go`). `EWIKI_AUDIT_REPORT=FILE` writes the entries seen per action.
  - Interface coverage (`tools/uicoverage`, CI job of the browser tests): the browser test records every API request the pages send (`EWIKI_E2E_UI_REQUESTS=FILE`). The tool maps them to actions with the same patterns as the server. Every action with a way in the interface (`ui`) must get a successful answer (status below 400) in the browser test at least once; a refusal does not count. A request that no action describes also fails the check. Requests the test sends itself from a page go through `__e2eFetch` and do not count; a test of its own forbids an unmarked `fetch` in the browser test. Actions not covered yet are listed in `internal/actions/ui-missing.txt`; the list may only get shorter (`go run ./tools/uicoverage -requests FILE -write` shortens it).
  - `go run ./tools/protocheck` in the folder `sdk`: compiles the contract and reads all register files and example manifests with the real messages (unknown fields, wrong values and invalid JSON in schemas are errors).
- **Texts with a comma** go in block form (`text:` with `en:` and `de:` below); in the short form `{en: a, b}` the comma would split the text. The check detects this.

```yaml
actions:
  - id: core.auth.password_reset
    category: CATEGORY_ACTION
    method: POST
    path: /api/v1/auth/password-reset
    summary:
      text:
        en: Ask for a link to set a new password (local accounts)
        de: Link für ein neues Passwort anfordern (lokale Konten)
    public: true
    body:
      json: '{"type": "object", "required": ["email"], "properties": {"email": {"type": "string"}}}'
    success_status: 202
    safety: {changes: true}
    cli: {command: [auth, password-reset, request]}
    ui: {entry: /password-reset}
```

## Endpoints

### System

| Method | Path |
|---|---|
| `GET` | `/readyz` |
| `GET` | `/api/v1/site` |
| `GET` | `/healthz` |

### Sign-in & single sign-on

| Method | Path |
|---|---|
| `GET` | `/api/v1/auth/providers` |
| `GET` | `/api/v1/auth/demo-visitor` |
| `POST` | `/api/v1/auth/login` |
| `POST` | `/api/v1/auth/logout` |
| `GET` | `/api/v1/auth/me` |
| `POST` | `/api/v1/auth/ssh/challenge` |
| `POST` | `/api/v1/auth/ssh/verify` |
| `POST` | `/api/v1/auth/verify-email` |
| `POST` | `/api/v1/auth/link/info` |
| `GET` | `/api/v1/auth/sso/{provider}/start` |
| `GET` | `/api/v1/auth/sso/{provider}/callback` |
| `POST` | `/api/v1/auth/sso/{provider}/callback` |
| `POST` | `/api/v1/auth/mfa/info` |
| `POST` | `/api/v1/auth/mfa/challenge` |
| `POST` | `/api/v1/auth/mfa/verify` |
| `POST` | `/api/v1/auth/mfa/enroll/begin` |
| `POST` | `/api/v1/auth/mfa/enroll/finish` |
| `POST` | `/api/v1/auth/passwordless/{method}/begin` |
| `POST` | `/api/v1/auth/passwordless/{method}/finish` |
| `POST` | `/api/v1/auth/register` |
| `POST` | `/api/v1/auth/register/confirm` |
| `POST` | `/api/v1/auth/password-reset` |
| `POST` | `/api/v1/auth/password-reset/confirm` |
| `GET` | `/api/v1/auth/sso/{provider}/logout` |
| `POST` | `/api/v1/auth/sso/{provider}/logout` |

### Own account (incl. 2FA, API keys, SSH)

| Method | Path |
|---|---|
| `PUT` | `/api/v1/me` |
| `GET` | `/api/v1/me/prefs` |
| `GET` | `/api/v1/me/quota` |
| `PUT` | `/api/v1/scheme` |
| `PUT` | `/api/v1/me/password` |
| `GET` | `/api/v1/me/api-keys` |
| `POST` | `/api/v1/me/api-keys` |
| `DELETE` | `/api/v1/me/api-keys/{id}` |
| `PUT` | `/api/v1/me/api-keys/{id}/rate` |
| `GET` | `/api/v1/admin/api-keys` |
| `PUT` | `/api/v1/admin/api-keys/{id}/rate` |
| `GET` | `/api/v1/me/ssh-keys` |
| `POST` | `/api/v1/me/ssh-keys` |
| `DELETE` | `/api/v1/me/ssh-keys/{id}` |
| `GET` | `/api/v1/me/inbox` |
| `GET` | `/api/v1/me/inbox/popups` |
| `POST` | `/api/v1/me/inbox/read` |
| `DELETE` | `/api/v1/me/inbox/{id}` |
| `GET` | `/api/v1/me/watch-assignments` |
| `PUT` | `/api/v1/me/watch-assignments/{id}` |
| `GET` | `/api/v1/me/emails` |
| `POST` | `/api/v1/me/emails` |
| `POST` | `/api/v1/me/emails/{id}/resend` |
| `POST` | `/api/v1/me/emails/{id}/primary` |
| `DELETE` | `/api/v1/me/emails/{id}` |
| `GET` | `/api/v1/me/identities` |
| `DELETE` | `/api/v1/me/identities` |
| `POST` | `/api/v1/me/identities/link` |
| `PUT` | `/api/v1/me/alias` |
| `GET` | `/api/v1/me/notifications` |
| `PUT` | `/api/v1/me/notifications` |
| `GET` | `/api/v1/me/watches` |
| `PUT` | `/api/v1/me/watches` |
| `DELETE` | `/api/v1/me/watches/{id}` |
| `GET` | `/api/v1/me/feed-keys` |
| `POST` | `/api/v1/me/feed-keys` |
| `DELETE` | `/api/v1/me/feed-keys` |
| `DELETE` | `/api/v1/me/feed-keys/{id}` |
| `GET` | `/api/v1/me/profile` |
| `PUT` | `/api/v1/me/profile` |
| `GET` | `/api/v1/media` |
| `GET` | `/api/v1/media/files` |
| `GET` | `/api/v1/media/sources` |
| `GET` | `/api/v1/published-files/{id}` |
| `POST` | `/api/v1/media` |
| `GET` | `/api/v1/media/{id}` |
| `PATCH` | `/api/v1/media/{id}` |
| `DELETE` | `/api/v1/media/{id}` |
| `POST` | `/api/v1/media/{id}/file` |
| `POST` | `/api/v1/media/{id}/edit` |
| `GET` | `/api/v1/media/{id}/versions` |
| `DELETE` | `/api/v1/media/{id}/versions` |
| `POST` | `/api/v1/media/{id}/versions/{v}/restore` |
| `GET` | `/api/v1/media/{id}/usage` |
| `GET` | `/api/v1/media/{id}/text` |
| `GET` | `/api/v1/media/{id}/acl` |
| `GET` | `/api/v1/media/{id}/view` |
| `GET` | `/api/v1/media/{id}/download` |
| `GET` | `/api/v1/me/mfa` |
| `POST` | `/api/v1/me/mfa/{method}/begin` |
| `POST` | `/api/v1/me/mfa/{method}/finish` |
| `GET` | `/api/v1/signature-methods` |
| `GET` | `/api/v1/signature-keys` |
| `GET` | `/api/v1/signatures/{id}` |
| `GET` | `/api/v1/signatures/{id}/verify` |
| `GET` | `/api/v1/signatures/{id}/export` |
| `POST` | `/api/v1/signatures/verify` |
| `GET` | `/api/v1/media/viewers` |
| `GET` | `/api/v1/media/{id}/open` |
| `POST` | `/api/v1/media/{id}/open` |
| `GET` | `/api/v1/me/privacy` |
| `POST` | `/api/v1/me/privacy/exports` |
| `GET` | `/api/v1/me/privacy/exports` |
| `GET` | `/api/v1/me/privacy/exports/{id}/file` |
| `POST` | `/api/v1/me/privacy/erase-requests` |
| `GET` | `/api/v1/me/privacy/erase-requests` |
| `DELETE` | `/api/v1/me/privacy/erase-requests/{id}` |
| `GET` | `/api/v1/me/connections` |
| `POST` | `/api/v1/me/connections/{plugin}/{name}/start` |
| `PUT` | `/api/v1/me/connections/{plugin}/{name}/key` |
| `DELETE` | `/api/v1/me/connections/{plugin}/{name}` |
| `GET` | `/api/v1/plugins/connections/consent/{state}` |
| `POST` | `/api/v1/plugins/connections/consent/{state}` |
| `GET` | `/api/v1/plugins/connections/callback` |
| `GET` | `/api/v1/me/sessions` |
| `DELETE` | `/api/v1/me/sessions` |
| `DELETE` | `/api/v1/me/sessions/{id}` |
| `GET` | `/api/v1/me/mandates` |
| `DELETE` | `/api/v1/me/mandates/{id}` |

`PUT /api/v1/scheme` with `{"scheme": "system"|"light"|"dark"|""}` chooses the colour scheme (`""`: the default of the template), for guests too. It sets the cookie `ewiki_scheme` and, signed in, also stores the personal setting `scheme` (in the CLI: `ewiki pref set scheme dark --as USER`).

### Users, groups, roles

| Method | Path |
|---|---|
| `GET` | `/api/v1/admin/users` |
| `POST` | `/api/v1/admin/users` |
| `GET` | `/api/v1/admin/users/{id}` |
| `PUT` | `/api/v1/admin/users/{id}` |
| `DELETE` | `/api/v1/admin/users/{id}` |
| `GET` | `/api/v1/groups` |
| `GET` | `/api/v1/roles` |
| `GET` | `/api/v1/users/lookup` |
| `POST` | `/api/v1/admin/groups` |
| `PUT` | `/api/v1/admin/groups/{id}` |
| `DELETE` | `/api/v1/admin/groups/{id}` |
| `GET` | `/api/v1/admin/groups/{id}/members` |
| `PUT` | `/api/v1/admin/groups/{id}/members/{user}` |
| `DELETE` | `/api/v1/admin/groups/{id}/members/{user}` |
| `POST` | `/api/v1/admin/roles` |
| `PUT` | `/api/v1/admin/roles/{id}` |
| `DELETE` | `/api/v1/admin/roles/{id}` |
| `GET` | `/api/v1/admin/users/{id}/feed-keys` |
| `DELETE` | `/api/v1/admin/users/{id}/feed-keys` |
| `GET` | `/api/v1/admin/users/{id}/emails` |
| `POST` | `/api/v1/admin/users/{id}/emails` |
| `POST` | `/api/v1/admin/users/{id}/emails/{eid}/primary` |
| `DELETE` | `/api/v1/admin/users/{id}/emails/{eid}` |
| `GET` | `/api/v1/admin/users/{id}/identities` |
| `DELETE` | `/api/v1/admin/users/{id}/identities` |
| `POST` | `/api/v1/admin/users/invite` |
| `PUT` | `/api/v1/admin/users/{id}/alias` |
| `GET` | `/api/v1/admin/users/{id}/profile` |
| `PUT` | `/api/v1/admin/users/{id}/profile` |
| `GET` | `/api/v1/admin/users/{id}/sessions` |
| `DELETE` | `/api/v1/admin/users/{id}/sessions` |
| `DELETE` | `/api/v1/admin/users/{id}/sessions/{sid}` |

#### People (person page, menu on names)

`GET /api/v1/people/{id}` returns what the caller may see of a person: `id`, `display_name`, `handle`, `card` (business card: the user fields the caller may see by their visibility, and `photo` – the photo only by the photo rule) and `self`. `email` (the primary confirmed address) is there only when the caller may see it (setting `people.email_visibility`, permission `core.people.email`, the person's own `email_hidden`). The caller needs `core.people.view` and may only open people they may find (themselves, everybody with `core.users.list_all`, members of shared groups with `core.users.list_own`). Guests get `401`, callers without the permission `403`, a person the caller may not find `404` – the same as a person that does not exist. Each call counts against the limit `core.people.views_per_hour` (`429` beyond it; administrators without limit). CLI: `ewiki person show ID`.

**User fields.** The administration defines the fields of every user account (decision of 30.12.2026). Each field is a placeholder `{{person.<key>}}` (in workflows `{{starter.<key>}}` and `{{actor.<key>}}`), can be mapped from sign-in providers and stands on the business card.

| Route | Who | What |
|---|---|---|
| `GET /api/v1/user-fields` | signed in | the fields that are not archived, in their order |
| `GET /api/v1/admin/user-fields` | `core.users.manage` | all fields, the archived ones too |
| `POST /api/v1/admin/user-fields` | `core.users.manage` | a new field: `key` (2 to 40 of `a-z`, `0-9`, `_`), `labels` and `help` per language, `type` (`text`, `textarea`, `email`, `url`, `phone`, `date`, `select` with `options`), `max_length`, `required`, `visibility` (`nobody`: only the person and who manages accounts, `users`, `public`), `editable_by` (`self`, `admins`), `sort`; `201` |
| `PUT /api/v1/admin/user-fields/{key}` | `core.users.manage` | changes a field (not its key) |
| `POST /api/v1/admin/user-fields/{key}/archive`, `…/restore` | `core.users.manage` | hides a field everywhere and keeps its values, or brings it back; `204` |
| `DELETE /api/v1/admin/user-fields/{key}` | `core.users.manage`, recent sign-in | deletes an archived field and its values in every account, for good; answers `accounts` |

The defaults are `title_before`, `first_name`, `last_name`, `title_after`, `job_title`, `department` (public), `phone`, `mobile`, `office`, `about`. `GET /api/v1/me/profile` and `GET /api/v1/admin/users/{id}/profile` answer the values (`profile`), the fields (`fields`) and which fields a sign-in provider set (`sources`); such a field is locked in `PUT`, as is a field `editable_by: admins` for the person. CLI: `ewiki user-fields list|add|archive|restore|purge`.

Next to names, answers carry the id of the person only for callers who may open them (the frontend shows the menu on the name only then): `updated_by_id` (element), `author_id` (revisions, comments), `deleted_by_id` (trash), `started_by_id` and `actor_id` (cases of `workflow.process`), `id` of the members of team pages and people blocks, `updated_by_id` (drafts), `author_id` (lists of pages and posts, events, form submissions), `user_id` (access requests), `subject_person` and `created_by_id` (assigned watches), `open` (per `user_ids` of reactions for managers, per row of the proof of consent). Guests never get these ids. Events no longer send `created_by`, form submissions no longer `user_id`. Names next to content are the display name only, never the handle (`user@provider`); the handle is on the person page and in the administration of users.

| Method | Path |
|---|---|
| `GET` | `/api/v1/people/{id}` |

### SCIM 2.0 (directories)

Called by directories such as Entra ID or Okta with the token of a SCIM client (see the admin documentation).

| Method | Path |
|---|---|
| `GET` | `/app/scim/v2/ServiceProviderConfig` |
| `GET` | `/app/scim/v2/ResourceTypes` |
| `GET` | `/app/scim/v2/Schemas` |
| `GET` | `/app/scim/v2/Users` |
| `POST` | `/app/scim/v2/Users` |
| `GET` | `/app/scim/v2/Users/{id}` |
| `PUT` | `/app/scim/v2/Users/{id}` |
| `PATCH` | `/app/scim/v2/Users/{id}` |
| `DELETE` | `/app/scim/v2/Users/{id}` |
| `GET` | `/app/scim/v2/Groups` |
| `POST` | `/app/scim/v2/Groups` |
| `GET` | `/app/scim/v2/Groups/{id}` |
| `PUT` | `/app/scim/v2/Groups/{id}` |
| `PATCH` | `/app/scim/v2/Groups/{id}` |
| `DELETE` | `/app/scim/v2/Groups/{id}` |

### Categories & permissions

**Names instead of ids:** wherever a rule, a transfer, an assigned watch or the permission overview names a person, group or role by `subject_id`, `subject_name` may be given instead: the user name (`lea`, or with its sign-in provider `lea@local`), the wiki user name, the confirmed main e-mail address where you may see it, or the name of a group or role (upper and lower case do not matter). Only people, groups and roles you may list are found; any other name gets the same answer as a name nobody has. A name that fits more than one is refused: give the id then.

| Method | Path |
|---|---|
| `GET` | `/api/v1/categories` |
| `GET` | `/api/v1/categories/tree` |
| `GET` | `/api/v1/categories/picker` |
| `POST` | `/api/v1/categories` |
| `GET` | `/api/v1/categories/{id}` |
| `GET` | `/api/v1/categories/{id}/overview` |
| `PUT` | `/api/v1/categories/{id}` |
| `PUT` | `/api/v1/categories/{id}/translations/{lang}` |
| `DELETE` | `/api/v1/categories/{id}` |
| `POST` | `/api/v1/categories/{id}/move` |
| `POST` | `/api/v1/categories/{id}/duplicate` |
| `POST` | `/api/v1/categories/{id}/reorder` |
| `GET` | `/api/v1/categories/{id}/acl` |
| `POST` | `/api/v1/categories/{id}/acl` |
| `PUT` | `/api/v1/categories/{id}/acl` |
| `GET` | `/api/v1/categories/{id}/retention` |
| `PUT` | `/api/v1/categories/{id}/retention` |
| `POST` | `/api/v1/categories/{id}/acl/adopt` |
| `GET` | `/api/v1/categories/{id}/access-requests` |
| `GET` | `/api/v1/categories/{id}/switches` |
| `PUT` | `/api/v1/categories/{id}/switches` |
| `GET` | `/api/v1/categories/{id}/groups` |
| `GET` | `/api/v1/categories/{id}/usable-groups` |
| `POST` | `/api/v1/categories/{id}/groups` |
| `PUT` | `/api/v1/category-groups/{id}` |
| `DELETE` | `/api/v1/category-groups/{id}` |
| `PUT` | `/api/v1/category-groups/{id}/members/{user}` |
| `DELETE` | `/api/v1/category-groups/{id}/members/{user}` |
| `POST` | `/api/v1/categories/{id}/archive` |
| `DELETE` | `/api/v1/acl/{id}` |
| `GET` | `/api/v1/categories/{id}/history` |
| `POST` | `/api/v1/categories/{id}/rollback` |
| `GET` | `/api/v1/categories/{id}/export` |
| `GET` | `/api/v1/categories/{id}/insights` |
| `POST` | `/api/v1/categories/import` |
| `PUT` | `/api/v1/acl/{id}` |
| `POST` | `/api/v1/acl/{id}/transfer` |
| `GET` | `/api/v1/categories/{id}/settings` |
| `PUT` | `/api/v1/categories/{id}/settings` |
| `PUT` | `/api/v1/categories/{id}/template` |
| `GET` | `/api/v1/categories/{id}/start-page` |
| `PUT` | `/api/v1/categories/{id}/start-page/{element}` |
| `GET` | `/api/v1/elements/{id}/rights` |
| `PUT` | `/api/v1/elements/{id}/rights` |
| `GET` | `/api/v1/elements/{id}/labels` |
| `PUT` | `/api/v1/elements/{id}/labels` |
| `GET` | `/api/v1/elements/{id}/acl` |
| `GET` | `/api/v1/elements/{id}/access-requests` |
| `PUT` | `/api/v1/elements/{id}/acl` |
| `POST` | `/api/v1/elements/{id}/acl` |
| `POST` | `/api/v1/elements/{id}/acl/adopt` |
| `PUT` | `/api/v1/element-acl/{id}` |
| `POST` | `/api/v1/element-acl/{id}/transfer` |
| `DELETE` | `/api/v1/element-acl/{id}` |
| `GET` | `/api/v1/placements` |
| `POST` | `/api/v1/placements/copy` |
| `GET` | `/api/v1/placements/{level}` |
| `PUT` | `/api/v1/placements/{level}` |
| `POST` | `/api/v1/access-requests` |
| `POST` | `/api/v1/access-requests/{id}` |
| `GET` | `/api/v1/categories/templates` |
| `POST` | `/api/v1/categories/from-template` |
| `GET` | `/api/v1/categories/{id}/extension-templates` |
| `GET` | `/api/v1/categories/{id}/extension-templates/{template}/questions` |
| `POST` | `/api/v1/categories/{id}/extension-templates/{template}` |
| `POST` | `/api/v1/spaces/personal` |

### Elements & versions

| Method | Path |
|---|---|
| `GET` | `/api/v1/element-types` |
| `POST` | `/api/v1/elements` |
| `POST` | `/api/v1/elements/preview` |
| `POST` | `/api/v1/sources/preview` |
| `GET` | `/api/v1/elements/batch` |
| `GET` | `/api/v1/block-options` |
| `GET` | `/api/v1/x/core.template/designs` |
| `GET` | `/api/v1/x/core.template/limits` |
| `GET` | `/api/v1/x/core.template/templates` |
| `POST` | `/api/v1/x/core.template/templates` |
| `POST` | `/api/v1/x/core.template/check` |
| `POST` | `/api/v1/x/core.template/templates/import` |
| `GET` | `/api/v1/x/core.template/templates/{key}` |
| `PUT` | `/api/v1/x/core.template/templates/{key}` |
| `DELETE` | `/api/v1/x/core.template/templates/{key}` |
| `POST` | `/api/v1/x/core.template/templates/{key}/restore` |
| `PUT` | `/api/v1/x/core.template/templates/{key}/rights` |
| `GET` | `/api/v1/x/core.template/templates/{key}/versions` |
| `GET` | `/api/v1/x/core.template/fonts` |
| `POST` | `/api/v1/x/core.template/fonts` |
| `DELETE` | `/api/v1/x/core.template/fonts/{id}` |
| `GET` | `/api/v1/x/core.template/fonts/{id}/css` |
| `GET` | `/api/v1/x/core.template/fonts/{id}/files/{n}` |
| `GET` | `/api/v1/x/core.template/templates/{key}/export` |
| `GET` | `/api/v1/elements/{id}` |
| `GET` | `/api/v1/elements/{id}/macro/{index}` |
| `PUT` | `/api/v1/elements/{id}` |
| `PATCH` | `/api/v1/elements/{id}` |
| `DELETE` | `/api/v1/elements/{id}` |
| `POST` | `/api/v1/elements/{id}/move` |
| `POST` | `/api/v1/elements/{id}/duplicate` |
| `GET` | `/api/v1/elements/{id}/revisions` |
| `GET` | `/api/v1/elements/{id}/revisions/{lang}/{rev}` |
| `GET` | `/api/v1/elements/{id}/types` |
| `PUT` | `/api/v1/elements/{id}/type` |
| `GET` | `/api/v1/elements/{id}/switches` |
| `PUT` | `/api/v1/elements/{id}/switches` |
| `GET` | `/api/v1/elements/{id}/lifecycle` |
| `PUT` | `/api/v1/elements/{id}/lifecycle` |
| `DELETE` | `/api/v1/elements/{id}/lifecycle` |
| `POST` | `/api/v1/elements/{id}/restore` |
| `POST` | `/api/v1/elements/{id}/view` |
| `GET` | `/api/v1/elements` |
| `GET` | `/api/v1/instances` |
| `GET` | `/api/v1/collab/elements/{id}/{lang}` |

### Macros

| Method | Path |
|---|---|
| `GET` | `/api/v1/macros` |

### Files

| Method | Path |
|---|---|
| `POST` | `/api/v1/files` |
| `GET` | `/api/v1/files/{hash}` |
| `GET` | `/api/v1/files/{hash}/download` |
| `GET` | `/api/v1/files/{hash}/preview` |
| `GET` | `/api/v1/files/{hash}/preview-info` |

### Trash, search, tags

| Method | Path |
|---|---|
| `GET` | `/api/v1/trash` |
| `POST` | `/api/v1/trash/{type}/{id}/restore` |
| `DELETE` | `/api/v1/trash/{type}/{id}` |
| `GET` | `/api/v1/recent` |
| `GET` | `/api/v1/search` |
| `GET` | `/api/v1/tags` |
| `GET` | `/api/v1/data` |
| `GET` | `/api/v1/data/{kind}` |
| `GET` | `/api/v1/link-previews` |
| `GET` | `/api/v1/editor/commands` |
| `GET` | `/api/v1/publish-options` |
| `GET` | `/api/v1/me/notify-channels` |
| `PUT` | `/api/v1/me/notify-channels/{plugin}/{channel}` |
| `GET` | `/api/v1/me/acting` |
| `PUT` | `/api/v1/me/acting/{plugin}/{way}` |
| `GET` | `/api/v1/me/calendar` |
| `PUT` | `/api/v1/me/calendar` |
| `DELETE` | `/api/v1/me/calendar` |
| `PUT` | `/api/v1/me/calendar/busy` |
| `POST` | `/api/v1/calendar/busy` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/inbound` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/mail` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/mail/{mail}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/mail/{mail}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/calendar` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/calendar/{entry}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/calendar/{entry}` |
| `GET` | `/api/v1/exports/formats` |
| `POST` | `/api/v1/exports` |
| `GET` | `/api/v1/me/confirmations` |
| `GET` | `/api/v1/me/confirmations/{code}` |
| `POST` | `/api/v1/me/confirmations/{code}/confirm` |
| `POST` | `/api/v1/me/confirmations/{code}/refuse` |
| `GET` | `/api/v1/me/exports` |
| `GET` | `/api/v1/me/exports/{id}/file` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/policies` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/policies` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/scanner` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/scanner` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/previews` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/source-keep` |
| `GET` | `/api/v1/plugins/views` |
| `GET` | `/api/v1/plugins/views/{id}/{view}` |
| `POST` | `/api/v1/plugins/views/{id}/{view}/check` |
| `GET` | `/api/v1/plugins/views/{id}/{view}/images/{name}` |
| `GET` | `/api/v1/plugins/views/{id}/{view}/media/{media}` |
| `GET` | `/api/v1/plugins/files/{id}/{token}` |
| `POST` | `/api/v1/plugins/macros/{id}/{macro}/settings` |
| `POST` | `/api/v1/plugins/forms/{plugin}/{form}` |
| `GET` | `/api/v1/plugins/confirm/{plugin}/{name}` |
| `POST` | `/api/v1/plugins/confirm/{plugin}/{name}` |
| `GET` | `/api/v1/media/{id}/views` |
| `GET` | `/api/v1/media/{id}/views/{plugin}/{handler}` |
| `GET` | `/api/v1/plugins/frames/{token}` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/source-keep` |
| `POST` | `/api/v1/editor/commands/{plugin}/{name}` |
| `POST` | `/api/v1/admin/data/rebuild` |
| `GET` | `/api/v1/admin/maintenance` |
| `PUT` | `/api/v1/admin/maintenance` |
| `GET` | `/api/v1/me/consent` |
| `POST` | `/api/v1/me/consent` |
| `GET` | `/api/v1/admin/consent` |
| `PUT` | `/api/v1/admin/consent` |
| `GET` | `/api/v1/admin/consent/purposes` |
| `GET` | `/api/v1/admin/consents` |

### Translations & languages

| Method | Path |
|---|---|
| `GET` | `/api/v1/i18n/status` |
| `GET` | `/api/v1/i18n/{lang}` |
| `GET` | `/api/v1/admin/i18n/{lang}` |
| `PUT` | `/api/v1/admin/i18n/{lang}` |
| `GET` | `/api/v1/admin/i18n/{lang}/export` |
| `POST` | `/api/v1/admin/i18n/{lang}/import` |
| `POST` | `/api/v1/admin/languages` |
| `DELETE` | `/api/v1/admin/languages/{code}` |

### Updates

| Method | Path |
|---|---|
| `GET` | `/api/v1/admin/updates` |
| `POST` | `/api/v1/admin/updates/{id}` |
| `GET` | `/api/v1/admin/status` |

### Administration

| Method | Path |
|---|---|
| `GET` | `/api/v1/admin/permissions` |
| `PUT` | `/api/v1/admin/permissions/authenticated` |
| `GET` | `/api/v1/admin/settings` |
| `PUT` | `/api/v1/admin/settings` |
| `GET` | `/api/v1/admin/settings/export` |
| `POST` | `/api/v1/admin/settings/import` |
| `GET` | `/api/v1/admin/retention/preview` |
| `POST` | `/api/v1/admin/retention/run` |
| `GET` | `/api/v1/admin/plugins` |
| `PUT` | `/api/v1/admin/plugins/options` |
| `POST` | `/api/v1/admin/plugins/{id}/enable` |
| `POST` | `/api/v1/admin/plugins/{id}/disable` |
| `POST` | `/api/v1/admin/plugins/install` |
| `DELETE` | `/api/v1/admin/plugins/{id}` |
| `POST` | `/api/v1/admin/plugins/build` |
| `POST` | `/api/v1/admin/plugins/origin` |
| `GET` | `/api/v1/admin/plugins/sdk` |
| `POST` | `/api/v1/admin/plugins/sdk/package/inspect` |
| `GET` | `/api/v1/admin/plugins/sdk/keys` |
| `GET` | `/api/v1/admin/plugins/sdk/revocations` |
| `POST` | `/api/v1/admin/plugins/sdk/revocations` |
| `GET` | `/api/v1/admin/plugins/sdk/packages` |
| `POST` | `/api/v1/admin/plugins/sdk/packages` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/refuse` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/install` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/verify` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/disable` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/enable` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/rollback` |
| `POST` | `/api/v1/admin/plugins/sdk/packages/{id}/remove` |
| `GET` | `/api/v1/admin/plugins/sdk/leftovers` |
| `POST` | `/api/v1/admin/plugins/sdk/{plugin}/data/delete` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/verify` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/outbox` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/outbox/{uid}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/outbox/{uid}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/events` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/events/{event}/retry` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/events/{event}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/files` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/jobs` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/jobs/{job}/run` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/mandates` |
| `DELETE` | `/api/v1/admin/mandates/{id}` |
| `GET` | `/api/v1/admin/connections` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/connections` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/client` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/key` |
| `POST` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}/start` |
| `DELETE` | `/api/v1/admin/plugins/sdk/{id}/connections/{name}` |
| `GET` | `/api/v1/admin/plugins/sdk/{id}/options` |
| `PUT` | `/api/v1/admin/plugins/sdk/{id}/options` |
| `GET` | `/api/v1/x/{plugin}/{path...}` |
| `POST` | `/api/v1/x/{plugin}/{path...}` |
| `PUT` | `/api/v1/x/{plugin}/{path...}` |
| `PATCH` | `/api/v1/x/{plugin}/{path...}` |
| `DELETE` | `/api/v1/x/{plugin}/{path...}` |
| `GET` | `/api/v1/admin/plugins/sources` |
| `POST` | `/api/v1/admin/plugins/sources` |
| `DELETE` | `/api/v1/admin/plugins/sources` |
| `PUT` | `/api/v1/admin/plugins/sources/external` |
| `GET` | `/api/v1/admin/plugins/credentials` |
| `PUT` | `/api/v1/admin/plugins/credentials` |
| `DELETE` | `/api/v1/admin/plugins/credentials` |
| `POST` | `/api/v1/admin/restart` |
| `GET` | `/api/v1/admin/audit/search` |
| `GET` | `/api/v1/admin/audit/export` |
| `GET` | `/api/v1/admin/audit/settings` |
| `PUT` | `/api/v1/admin/audit/settings` |
| `POST` | `/api/v1/admin/audit/forward/test` |
| `GET` | `/api/v1/admin/watch-assignments` |
| `POST` | `/api/v1/admin/watch-assignments` |
| `PUT` | `/api/v1/admin/watch-assignments/{id}` |
| `DELETE` | `/api/v1/admin/watch-assignments/{id}` |
| `GET` | `/api/v1/admin/imports` |
| `POST` | `/api/v1/admin/imports` |
| `PUT` | `/api/v1/admin/imports/{id}/data` |
| `POST` | `/api/v1/admin/imports/path` |
| `GET` | `/api/v1/admin/imports/{id}` |
| `POST` | `/api/v1/admin/imports/{id}/check` |
| `PUT` | `/api/v1/admin/imports/{id}/answers` |
| `POST` | `/api/v1/admin/imports/{id}/test` |
| `POST` | `/api/v1/admin/imports/{id}/write` |
| `GET` | `/api/v1/admin/imports/old-ids` |
| `GET` | `/api/v1/admin/imports/importers` |
| `GET` | `/api/v1/admin/imports/importers/{plugin}/{name}` |
| `POST` | `/api/v1/admin/imports/importers/{plugin}/{name}` |
| `DELETE` | `/api/v1/admin/imports/old-ids/{system}` |
| `GET` | `/api/v1/admin/imports/names` |
| `POST` | `/api/v1/admin/imports/names/assign` |
| `GET` | `/api/v1/admin/imports/names/assigned` |
| `DELETE` | `/api/v1/admin/imports/names/assigned/{id}` |
| `GET` | `/api/v1/admin/imports/{id}/undo` |
| `POST` | `/api/v1/admin/imports/{id}/undo` |
| `GET` | `/api/v1/admin/imports/{id}/report` |
| `DELETE` | `/api/v1/admin/imports/{id}` |
| `GET` | `/api/v1/admin/mail` |
| `POST` | `/api/v1/admin/mail/test` |
| `GET` | `/api/v1/admin/mail/signer` |
| `PUT` | `/api/v1/admin/mail/signer` |
| `GET` | `/api/v1/admin/mail/outbox` |
| `GET` | `/api/v1/admin/mail/outbox/{id}` |
| `POST` | `/api/v1/admin/mail/outbox/{id}/retry` |
| `DELETE` | `/api/v1/admin/mail/outbox/{id}` |
| `GET` | `/api/v1/admin/mail/limits` |
| `POST` | `/api/v1/admin/mail/limits` |
| `PUT` | `/api/v1/admin/mail/limits/{id}` |
| `DELETE` | `/api/v1/admin/mail/limits/{id}` |
| `GET` | `/api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}` |
| `POST` | `/api/v1/mail/unsubscribe/{plugin}/{sub}/{mark}` |
| `GET` | `/api/v1/admin/privacy` |
| `GET` | `/api/v1/admin/privacy/erase-requests` |
| `POST` | `/api/v1/admin/privacy/erase-requests/{id}/confirm` |
| `POST` | `/api/v1/admin/privacy/erase-requests/{id}/reject` |
| `GET` | `/api/v1/admin/privacy/erase/{user}/preview` |
| `POST` | `/api/v1/admin/privacy/erase/{user}` |
| `GET` | `/api/v1/admin/privacy/erase-plugins` |
| `GET` | `/api/v1/admin/jobs` |
| `POST` | `/api/v1/admin/jobs/{name}/run` |
| `GET` | `/api/v1/admin/cache` |
| `DELETE` | `/api/v1/admin/cache` |
| `GET` | `/api/v1/admin/webhooks` |
| `POST` | `/api/v1/admin/webhooks` |
| `PUT` | `/api/v1/admin/webhooks/options` |
| `GET` | `/api/v1/admin/webhooks/{id}` |
| `PUT` | `/api/v1/admin/webhooks/{id}` |
| `DELETE` | `/api/v1/admin/webhooks/{id}` |
| `POST` | `/api/v1/admin/webhooks/{id}/test` |
| `POST` | `/api/v1/admin/webhooks/{id}/deliveries/{did}/retry` |
| `GET` | `/api/v1/admin/database` |
| `GET` | `/api/v1/admin/license` |
| `PUT` | `/api/v1/admin/license` |
| `DELETE` | `/api/v1/admin/license` |
| `GET` | `/api/v1/admin/limits` |
| `GET` | `/api/v1/admin/secrets` |
| `POST` | `/api/v1/admin/secrets/rewrap` |
| `GET` | `/api/v1/admin/keys` |
| `GET` | `/api/v1/admin/keys/cbom` |
| `GET` | `/api/v1/admin/keys/policies` |
| `PUT` | `/api/v1/admin/keys/policies` |
| `GET` | `/api/v1/admin/keys/requests` |
| `POST` | `/api/v1/admin/keys/requests` |
| `POST` | `/api/v1/admin/keys/requests/{id}/sign` |
| `POST` | `/api/v1/admin/keys/requests/{id}/votes` |
| `POST` | `/api/v1/admin/keys/requests/{id}/cancel` |
| `POST` | `/api/v1/admin/keys/requests/{id}/emergency` |
| `GET` | `/api/v1/admin/keys/emergency` |
| `GET` | `/api/v1/admin/keys/backup` |
| `POST` | `/api/v1/admin/keys/requests/{id}/backup` |
| `POST` | `/api/v1/admin/keys/backup/test` |
| `GET` | `/api/v1/admin/keys/trust` |
| `GET` | `/api/v1/admin/keys/log` |
| `GET` | `/api/v1/admin/keys/log/verify` |
| `GET` | `/api/v1/admin/keys/log/anchor` |
| `PUT` | `/api/v1/admin/keys/log/anchor` |
| `PUT` | `/api/v1/admin/keys/log/anchor/ots` |
| `PUT` | `/api/v1/admin/keys/log/anchor/s3` |
| `POST` | `/api/v1/admin/keys/log/anchor/run` |
| `PUT` | `/api/v1/admin/limits` |
| `GET` | `/api/v1/admin/content` |
| `GET` | `/api/v1/admin/content/{type}` |
| `GET` | `/api/v1/admin/templates/usage` |
| `GET` | `/api/v1/admin/templates/wishes` |
| `POST` | `/api/v1/admin/templates/wishes` |
| `GET` | `/api/v1/admin/templates/{id}/settings` |
| `PUT` | `/api/v1/admin/templates/{id}/settings` |
| `DELETE` | `/api/v1/admin/templates/{id}/settings` |
| `POST` | `/api/v1/admin/templates/{id}/settings/preview` |
| `GET` | `/api/v1/templates/{id}/settings` |
| `GET` | `/api/v1/admin/mfa` |
| `PUT` | `/api/v1/admin/mfa` |
| `POST` | `/api/v1/admin/auth/providers/{id}/preview` |
| `GET` | `/api/v1/admin/auth/login` |
| `PUT` | `/api/v1/admin/auth/login` |
| `GET` | `/api/v1/admin/scim/clients` |
| `POST` | `/api/v1/admin/scim/clients` |
| `POST` | `/api/v1/admin/scim/clients/{id}/token` |
| `DELETE` | `/api/v1/admin/scim/clients/{id}` |
| `GET` | `/api/v1/user-fields` |
| `GET` | `/api/v1/admin/user-fields` |
| `POST` | `/api/v1/admin/user-fields` |
| `PUT` | `/api/v1/admin/user-fields/{key}` |
| `POST` | `/api/v1/admin/user-fields/{key}/archive` |
| `POST` | `/api/v1/admin/user-fields/{key}/restore` |
| `DELETE` | `/api/v1/admin/user-fields/{key}` |
| `GET` | `/api/v1/admin/demo` |
| `POST` | `/api/v1/admin/demo` |
| `DELETE` | `/api/v1/admin/demo` |
| `POST` | `/api/v1/admin/demo/rebuild` |
| `PUT` | `/api/v1/admin/demo/settings` |
| `POST` | `/api/v1/admin/reset` |

**Origin of core plugins** (instance administrators only, see [Managing plugins](../admin/plugins.md#origin-of-core-plugins)):

- `POST /api/v1/admin/plugins/origin` with `{"source": "…"}` checks a source before installing and answers `{"level": "official"|"organisation"|"external", "source": "…", "trusted": "…", "allowed": true}`.
- `POST /api/v1/admin/plugins/install` and `POST /api/v1/admin/updates/{id}` accept `"accept_external": true`. Without that confirmation for an external source the wiki answers 400 with the code `external_not_accepted`; when external sources are switched off, 403. The answer of an installation contains `origin` (level, source, commit, who installed). `GET /api/v1/admin/plugins` returns `origins` per plugin id.
- `GET /api/v1/admin/plugins/sources` returns `{"sources": [{"prefix", "note"}], "allow_external": true}`. `POST …/sources` with `{"prefix", "note"}` adds a source, `DELETE …/sources?prefix=…` removes it, `PUT …/sources/external` with `{"allow": false}` switches external sources off. Adding and allowing need a browser session signed in within the last 15 minutes (otherwise 403 with `reauth_required`) or the command line; API keys are refused.
- `GET /api/v1/admin/plugins/credentials` returns the access data of plugin sources without tokens: `{"credentials": [{"prefix", "username", "note", "token_set", "from_env"}]}`. `PUT …/credentials` with `{"prefix", "username", "token", "note"}` sets them for all sources below an https address (replaces an entry with the same prefix; user name `x-access-token` when not given), `DELETE …/credentials?prefix=…` removes them. The token is never shown again, not in the audit log either. Setting needs a fresh sign-in as above. References to environment variables (`${…}`) are refused (400); they exist in `config.yaml` only.

### Plugins

| Method | Path |
|---|---|
| `POST` | `/api/v1/x/auth.ldap/test` |
| `GET` | `/api/v1/x/auth.ldap/sync` |
| `POST` | `/api/v1/x/auth.ldap/sync` |
| `POST` | `/api/v1/x/auth.ldap/sync/adopt` |
| `GET` | `/api/v1/x/auth.oidc/check` |
| `GET` | `/api/v1/x/auth.shib/metadata` |
| `GET` | `/api/v1/x/auth.shib/sp-keys` |
| `POST` | `/api/v1/x/auth.shib/sp-keys/next` |
| `POST` | `/api/v1/x/auth.shib/sp-keys/switch` |
| `GET` | `/api/v1/x/content.blog/elements/{id}/posts` |
| `GET` | `/api/v1/x/content.category/elements/{id}/overview` |
| `GET` | `/api/v1/x/content.handbook/elements/{id}/chapters` |
| `GET` | `/api/v1/x/content.handbook/elements/{id}/chapters/{chapter}` |
| `GET` | `/api/v1/x/content.blog/elements/{id}/feed` |
| `GET` | `/api/v1/x/content.events/calendars/{id}/events` |
| `POST` | `/api/v1/x/content.events/calendars/{id}/events` |
| `GET` | `/api/v1/x/content.events/events/{id}` |
| `PUT` | `/api/v1/x/content.events/events/{id}` |
| `DELETE` | `/api/v1/x/content.events/events/{id}` |
| `POST` | `/api/v1/x/content.events/events/{id}/registrations` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/registrations` |
| `GET` | `/api/v1/x/content.events/events/{id}/registrations` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/registrations/{rid}` |
| `GET` | `/api/v1/x/content.events/me/registrations` |
| `GET` | `/api/v1/x/content.events/upcoming` |
| `PUT` | `/api/v1/x/content.events/events/{id}/occurrences/{date}` |
| `DELETE` | `/api/v1/x/content.events/events/{id}/occurrences/{date}` |
| `GET` | `/api/v1/x/content.events/calendars/{id}/ical` |
| `GET` | `/api/v1/x/content.events/events/{id}/ical` |
| `GET` | `/api/v1/x/content.faq/elements/{id}/questions` |
| `GET` | `/api/v1/x/content.faq/elements/{id}/feed` |
| `GET` | `/api/v1/x/content.team/groups` |
| `GET` | `/api/v1/x/content.team/fields` |
| `GET` | `/api/v1/x/content.team/elements/{id}/members` |
| `GET` | `/api/v1/x/core.attachment/elements/{id}/file` |
| `GET` | `/api/v1/x/core.blocks/blocks` |
| `GET` | `/api/v1/x/core.blocks/blocks/{id}/placements` |
| `GET` | `/api/v1/x/core.carousel/shown` |
| `GET` | `/api/v1/x/core.carousel/targets` |
| `GET` | `/api/v1/x/core.carousel/carousels` |
| `POST` | `/api/v1/x/core.carousel/carousels` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}` |
| `DELETE` | `/api/v1/x/core.carousel/carousels/{id}` |
| `GET` | `/api/v1/x/core.carousel/carousels/{id}/slides` |
| `POST` | `/api/v1/x/core.carousel/carousels/{id}/slides` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}/slides/{slide}` |
| `DELETE` | `/api/v1/x/core.carousel/carousels/{id}/slides/{slide}` |
| `PUT` | `/api/v1/x/core.carousel/carousels/{id}/order` |
| `POST` | `/api/v1/x/core.carousel/carousels/{id}/refresh` |
| `GET` | `/api/v1/x/core.comments/elements/{id}/comments` |
| `POST` | `/api/v1/x/core.comments/elements/{id}/comments` |
| `PUT` | `/api/v1/x/core.comments/comments/{id}` |
| `DELETE` | `/api/v1/x/core.comments/comments/{id}` |
| `POST` | `/api/v1/x/core.comments/comments/{id}/approve` |
| `GET` | `/api/v1/x/core.comments/moderation` |
| `PUT` | `/api/v1/x/core.comments/moderation` |
| `GET` | `/api/v1/x/core.comments/settings` |
| `PUT` | `/api/v1/x/core.comments/settings` |
| `DELETE` | `/api/v1/x/core.favorites/{type}/{id}` |
| `PUT` | `/api/v1/x/core.favorites/order` |
| `GET` | `/api/v1/x/core.favorites/` |
| `POST` | `/api/v1/x/core.favorites/` |
| `POST` | `/api/v1/x/core.html/edit-html` |
| `POST` | `/api/v1/x/core.html/tasks/{id}/{n}` |
| `POST` | `/api/v1/x/core.html/to-markdown` |
| `GET` | `/api/v1/x/core.menu/menus` |
| `GET` | `/api/v1/x/core.menu/menus/{id}` |
| `POST` | `/api/v1/x/core.menu/menus` |
| `PUT` | `/api/v1/x/core.menu/menus/{id}` |
| `DELETE` | `/api/v1/x/core.menu/menus/{id}` |
| `GET` | `/api/v1/x/core.properties/types` |
| `POST` | `/api/v1/x/core.properties/trend` |
| `GET` | `/api/v1/x/core.properties/defs` |
| `POST` | `/api/v1/x/core.properties/defs` |
| `GET` | `/api/v1/x/core.properties/elements/{id}/blocks` |
| `PUT` | `/api/v1/x/core.properties/elements/{id}/blocks/{block}` |
| `GET` | `/api/v1/x/core.properties/me/defs` |
| `POST` | `/api/v1/x/core.properties/me/defs` |
| `PUT` | `/api/v1/x/core.properties/me/defs/{id}` |
| `DELETE` | `/api/v1/x/core.properties/me/defs/{id}` |
| `PUT` | `/api/v1/x/core.properties/defs/{id}` |
| `DELETE` | `/api/v1/x/core.properties/defs/{id}` |
| `GET` | `/api/v1/x/core.properties/databases/{id}/views` |
| `POST` | `/api/v1/x/core.properties/databases/{id}/views` |
| `PUT` | `/api/v1/x/core.properties/settings/{id}` |
| `GET` | `/api/v1/x/core.properties/subscriptions` |
| `POST` | `/api/v1/x/core.properties/subscriptions` |
| `DELETE` | `/api/v1/x/core.properties/subscriptions/{id}` |
| `POST` | `/api/v1/x/core.properties/query` |
| `POST` | `/api/v1/x/core.properties/query.csv` |
| `POST` | `/api/v1/x/core.properties/query.xlsx` |
| `POST` | `/api/v1/x/core.properties/report` |
| `GET` | `/api/v1/x/core.properties/values` |
| `DELETE` | `/api/v1/x/core.properties/views/{id}` |
| `GET` | `/api/v1/x/core.properties/keys` |
| `GET` | `/api/v1/x/core.properties/elements/{id}` |
| `GET` | `/api/v1/x/core.properties/new` |
| `PUT` | `/api/v1/x/core.properties/elements/{id}` |
| `GET` | `/api/v1/x/core.properties/elements/{id}/hidden` |
| `POST` | `/api/v1/x/core.properties/elements/{id}/hidden/{key}/show` |
| `DELETE` | `/api/v1/x/core.properties/elements/{id}/hidden/{key}` |
| `GET` | `/api/v1/x/core.properties/refs` |
| `GET` | `/api/v1/x/core.properties/history/{id}` |
| `GET` | `/api/v1/x/core.reactions/{type}/{id}` |
| `GET` | `/api/v1/x/core.reactions/batch` |
| `POST` | `/api/v1/x/core.reactions/{type}/{id}` |
| `DELETE` | `/api/v1/x/core.reactions/{type}/{id}/users/{uid}` |
| `GET` | `/api/v1/x/core.reactions/settings` |
| `PUT` | `/api/v1/x/core.reactions/settings` |
| `POST` | `/api/v1/x/core.share/check` |
| `POST` | `/api/v1/x/core.share/share` |
| `GET` | `/api/v1/x/core.tasks/elements/{id}/tasks` |
| `POST` | `/api/v1/x/core.tasks/elements/{id}/tasks` |
| `PUT` | `/api/v1/x/core.tasks/tasks/{id}/status` |
| `GET` | `/api/v1/x/example.notice/tones` |
| `GET` | `/api/v1/x/macro.shell/commands` |
| `POST` | `/api/v1/x/macro.shell/commands` |
| `DELETE` | `/api/v1/x/macro.shell/commands/{hash}` |
| `POST` | `/api/v1/x/macro.shell/commands/{hash}/approve` |
| `POST` | `/api/v1/x/macro.shell/commands/{hash}/revoke` |
| `GET` | `/api/v1/x/mfa.email/me` |
| `DELETE` | `/api/v1/x/mfa.email/me` |
| `GET` | `/api/v1/x/mfa.network/me` |
| `PUT` | `/api/v1/x/mfa.network/me` |
| `GET` | `/api/v1/x/mfa.network/users/{id}` |
| `PUT` | `/api/v1/x/mfa.network/users/{id}` |
| `GET` | `/api/v1/x/mfa.totp/me` |
| `DELETE` | `/api/v1/x/mfa.totp/me` |
| `GET` | `/api/v1/x/mfa.webauthn/credentials` |
| `DELETE` | `/api/v1/x/mfa.webauthn/credentials/{id}` |
| `GET` | `/api/v1/x/signature.smime/settings` |
| `PUT` | `/api/v1/x/signature.smime/settings` |
| `GET` | `/api/v1/x/signature.smime/certs` |
| `POST` | `/api/v1/x/signature.smime/certs` |
| `GET` | `/api/v1/x/signature.smime/certs/{id}` |
| `PATCH` | `/api/v1/x/signature.smime/certs/{id}` |
| `DELETE` | `/api/v1/x/signature.smime/certs/{id}` |
| `POST` | `/api/v1/x/signature.smime/certs/{id}/revocation` |
| `GET` | `/api/v1/x/signature.smime/me` |
| `POST` | `/api/v1/x/office.collabora/test` |
| `POST` | `/api/v1/x/office.m365/test` |
| `GET` | `/api/v1/x/office.onlyoffice/file/{id}` |
| `POST` | `/api/v1/x/office.onlyoffice/callback/{id}` |
| `POST` | `/api/v1/x/office.onlyoffice/test` |
| `GET` | `/api/v1/x/search.external/status` |
| `POST` | `/api/v1/x/search.external/test` |
| `POST` | `/api/v1/x/search.external/reindex` |
| `GET` | `/api/v1/x/site.seo/status` |
| `POST` | `/api/v1/x/site.stats/hit` |
| `POST` | `/api/v1/x/site.stats/searched` |
| `GET` | `/api/v1/x/site.stats/summary` |
| `GET` | `/api/v1/x/site.stats/elements/{id}` |
| `GET` | `/api/v1/x/site.stats/elements/{id}/readers` |
| `GET` | `/api/v1/x/site.stats/export` |
| `PUT` | `/api/v1/x/site.stats/elements/{id}/public` |
| `GET` | `/api/v1/x/site.stats/instances` |
| `GET` | `/api/v1/x/site.stats/props` |
| `GET` | `/api/v1/x/site.stats/reports` |
| `GET` | `/api/v1/x/site.stats/reports/{plugin}/{report}` |
| `GET` | `/api/v1/x/site.seo/elements/{id}/meta` |
| `GET` | `/api/v1/x/site.seo/categories/{id}/meta` |
| `PUT` | `/api/v1/x/site.seo/categories/{id}/meta` |
| `GET` | `/api/v1/x/site.seo/redirects` |
| `POST` | `/api/v1/x/site.seo/redirects` |
| `POST` | `/api/v1/x/site.seo/redirects/import` |
| `DELETE` | `/api/v1/x/site.seo/redirects/{id}` |
| `GET` | `/api/v1/x/workflow.process/meta` |
| `GET` | `/api/v1/x/core.waf/status` |
| `GET` | `/api/v1/x/security.crowdsec/status` |
| `GET` | `/api/v1/x/security.crowdsec/alerts` |
| `GET` | `/api/v1/x/security.crowdsec/decisions` |
| `DELETE` | `/api/v1/x/security.crowdsec/decisions/{id}` |
| `GET` | `/api/v1/x/security.crowdsec/allowlist` |
| `PUT` | `/api/v1/x/security.crowdsec/allowlist` |
| `POST` | `/api/v1/x/chat.nextcloud/webhook` |
| `GET` | `/api/v1/x/chat.nextcloud/me` |
| `POST` | `/api/v1/x/chat.nextcloud/me/code` |
| `PUT` | `/api/v1/x/chat.nextcloud/me` |
| `DELETE` | `/api/v1/x/chat.nextcloud/me` |
| `GET` | `/api/v1/x/chat.nextcloud/status` |
| `POST` | `/api/v1/x/chat.nextcloud/test` |
| `POST` | `/api/v1/x/chat.teams/messages` |
| `GET` | `/api/v1/x/chat.teams/me` |
| `POST` | `/api/v1/x/chat.teams/me/code` |
| `PUT` | `/api/v1/x/chat.teams/me` |
| `DELETE` | `/api/v1/x/chat.teams/me` |
| `GET` | `/api/v1/x/chat.teams/status` |
| `POST` | `/api/v1/x/chat.teams/test` |
| `POST` | `/api/v1/x/call.bigbluebutton/calls` |
| `GET` | `/api/v1/x/call.bigbluebutton/calls` |
| `GET` | `/api/v1/x/call.bigbluebutton/calls/{id}/join` |
| `GET` | `/api/v1/x/call.bigbluebutton/status` |
| `POST` | `/api/v1/x/call.bigbluebutton/test` |
| `GET` | `/api/v1/x/storage.nextcloud/me` |
| `POST` | `/api/v1/x/storage.nextcloud/me/connect` |
| `POST` | `/api/v1/x/storage.nextcloud/me/connect/finish` |
| `DELETE` | `/api/v1/x/storage.nextcloud/me` |
| `GET` | `/api/v1/x/storage.nextcloud/files` |
| `POST` | `/api/v1/x/storage.nextcloud/import` |
| `POST` | `/api/v1/x/storage.nextcloud/export` |
| `POST` | `/api/v1/x/storage.nextcloud/test` |
| `GET` | `/api/v1/x/uni.campusonline/status` |
| `POST` | `/api/v1/x/uni.campusonline/test` |
| `GET` | `/api/v1/x/uni.campusonline/elements/{id}/courses` |
| `GET` | `/api/v1/x/uni.campusonline/elements/{id}/courses/{uid}` |
| `GET` | `/api/v1/x/storage.m365/me` |
| `POST` | `/api/v1/x/storage.m365/me/connect` |
| `GET` | `/api/v1/x/storage.m365/callback` |
| `DELETE` | `/api/v1/x/storage.m365/me` |
| `GET` | `/api/v1/x/storage.m365/files` |
| `POST` | `/api/v1/x/storage.m365/import` |
| `POST` | `/api/v1/x/storage.m365/export` |
| `GET` | `/api/v1/x/storage.m365/status` |
| `POST` | `/api/v1/x/storage.m365/test` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/instances` |
| `POST` | `/api/v1/x/workflow.process/elements/{id}/instances` |
| `GET` | `/api/v1/x/workflow.process/instances/{id}` |
| `GET` | `/api/v1/x/workflow.process/instances/{id}/files/{field}` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/actions` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/sign` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/cancel` |
| `POST` | `/api/v1/x/workflow.process/instances/{id}/deadline` |
| `GET` | `/api/v1/x/workflow.process/tasks` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/triggers` |
| `POST` | `/api/v1/x/workflow.process/elements/{id}/triggers/{trigger}/secret` |
| `POST` | `/api/v1/x/workflow.process/hooks/{id}/{trigger}` |
| `GET` | `/api/v1/x/workflow.process/me/deputy` |
| `PUT` | `/api/v1/x/workflow.process/me/deputy` |
| `DELETE` | `/api/v1/x/workflow.process/me/deputy` |
| `GET` | `/api/v1/x/workflow.process/links/info` |
| `POST` | `/api/v1/x/workflow.process/links/act` |
| `GET` | `/api/v1/x/workflow.process/elements/{id}/stats` |
| `GET` | `/api/v1/x/content.forms/meta` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/start` |
| `POST` | `/api/v1/x/content.forms/elements/{id}/submit` |
| `GET` | `/api/v1/x/content.forms/submissions/recent` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions.csv` |
| `GET` | `/api/v1/x/content.forms/elements/{id}/submissions.xlsx` |
| `GET` | `/api/v1/x/content.forms/submissions/{sid}` |
| `DELETE` | `/api/v1/x/content.forms/submissions/{sid}` |
| `GET` | `/api/v1/x/content.forms/submissions/{sid}/files/{n}` |

### Other
- **Cluster network** (instance administrators): `GET /api/v1/instance/cluster` answers `{mode, network, nodes}` (each node with `id`, `addr`, `seen_at`, `alive`, `cert_until`, `revoked_at`); `POST /api/v1/instance/cluster/tokens` makes a token to join (`{token, expires_at}`, 10 minutes, once, only with a recent sign-in); `POST /api/v1/instance/cluster/join` `{token}` lets this node join, only from its command line (`ewiki cluster join`); `DELETE /api/v1/instance/cluster/nodes/{id}` revokes a node (recent sign-in). `PUT /api/v1/instance/cluster/security` `{key_exchange, signature}` chooses the methods (only those of the lists `key_exchanges` and `signatures` in the answer of `GET`; recent sign-in); `POST /api/v1/instance/cluster/authority` renews the authority with the signature method of the settings (recent sign-in).

| Method | Path |
|---|---|
| `GET` | `/tls-allowed` |
| `GET` | `/api/v1/drafts` |
| `POST` | `/api/v1/drafts` |
| `GET` | `/api/v1/drafts/{id}` |
| `PUT` | `/api/v1/drafts/{id}` |
| `DELETE` | `/api/v1/drafts/{id}` |
| `POST` | `/api/v1/drafts/{id}/publish` |
| `DELETE` | `/api/v1/drafts/{id}/schedule` |
| `GET` | `/api/v1/templates` |
| `GET` | `/api/v1/templates/{id}` |
| `POST` | `/api/v1/templates` |
| `PUT` | `/api/v1/templates/{id}` |
| `POST` | `/api/v1/templates/{id}/fill` |
| `DELETE` | `/api/v1/templates/{id}` |
| `GET` | `/api/v1/permissions` |
| `GET` | `/api/v1/permissions/overview` |
| `GET` | `/api/v1/feeds/categories/{id}` |
| `GET` | `/api/v1/resolve` |
| `GET` | `/api/v1/not-found` |
| `GET` | `/api/v1/prerender` |
| `GET` | `/api/v1/wopi/files/{id}` |
| `POST` | `/api/v1/wopi/files/{id}` |
| `GET` | `/api/v1/wopi/files/{id}/contents` |
| `POST` | `/api/v1/wopi/files/{id}/contents` |
| `GET` | `/api/v1/instance/sites` |
| `POST` | `/api/v1/instance/sites` |
| `PATCH` | `/api/v1/instance/sites/{name}` |
| `DELETE` | `/api/v1/instance/sites/{name}` |
| `GET` | `/api/v1/instance/admins` |
| `POST` | `/api/v1/instance/admins` |
| `DELETE` | `/api/v1/instance/admins/{id}` |
| `GET` | `/api/v1/instance/cluster` |
| `POST` | `/api/v1/instance/cluster/tokens` |
| `POST` | `/api/v1/instance/cluster/join` |
| `DELETE` | `/api/v1/instance/cluster/nodes/{id}` |
| `PUT` | `/api/v1/instance/cluster/security` |
| `POST` | `/api/v1/instance/cluster/authority` |
