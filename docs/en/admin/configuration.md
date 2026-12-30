# Configuration (`config.yaml` and the database)

The settings live in two places:

- **In the database** are all settings that can be changed in the interface (*Administration → Settings*, *Languages*, *Plugins*, the settings of the plugins …). They apply at once on every node of a cluster, and are part of the database backup. A save notifies every server process with its commit (PostgreSQL `NOTIFY`); the table stays the one truth: after a break of the connection, and besides in the interval of the expert setting `core.settings.check_seconds` (default 30 seconds), every process compares the versions, so no change is missed. Secrets among them (passwords, client secrets) are sealed by the vault ([security.md](security.md#secrets-in-the-database)) and bound to their place.
- **`config.yaml`** holds the start of the wiki – `mode`, `database`, `server.listen`, `server.trusted_proxies`, `server.client_ip_header`, `storage.path`, `secrets` – and the switches that an administrator account alone must not turn on: `plugins.macros`, `plugins.sdk_dev`, `plugins.sdk_unsigned`, `plugins.sandbox`, `feeds.allow_private`, `webhooks.allow_private`. Besides these, it may hold any other setting as a **fixed value**. A fixed value always counts: the interface shows it as *set in config.yaml* and the server refuses to change it. Remove it from the file, and the value of the database counts again.

The file is read at every start and whenever it changes (also when edited by hand), or at once with `systemctl reload enterprisewiki` (SIGHUP). An invalid file is rejected, the previous configuration then stays active; the error is in the log. `ewiki config set` writes into the file (a fixed value); the interface, the API and plugins never write it. It is written atomically (temporary file, then rename).

- Values in the file can refer to environment variables: `${NAME}` or `${NAME:-default}`. Variables from `.env` in the same directory are loaded automatically. Environment variables that are already set take precedence. References are written by the operator only, in the file itself or with `ewiki config set`. Through the interface, the API and plugins they are refused (400), so nobody can read variables of the server such as the database password with them or send them to other servers. A reference in the database never counts, whoever wrote it there.
- Changes to `server`, `database` and `mode` need a restart.
- `ewiki setup` writes a new `config.yaml` with the start and everything that references the environment; the other first settings go to the database.
- Every node reports a fingerprint of its fixed values (`config.yaml`, for a site its own file; secrets count only by their key) at its start, after a change of a file and every minute. When the nodes of a cluster have different files, *Administration → Settings* shows a warning with the nodes and their fingerprints.

Complete example: [config.example.yaml](../../../config.example.yaml)

## Reference

### `server`
| Key | Meaning | Default |
|---|---|---|
| `listen` | address/port | `:8080` |
| `base_url` | public URL | `http://localhost:8080` |
| `secure_cookies` | send cookies only over HTTPS, plus the HSTS header | `false` |
| `trusted_proxies` | IPs/CIDRs of the reverse proxies: only from them is the passed-on address of the visitors accepted (for rate limits, sign-in protection, audit log, allowed networks); `EWIKI_TRUSTED_PROXIES` overrides the value | `[]` |
| `client_ip_header` | header in which the proxies give the address of the visitors: `x-forwarded-for`, `forwarded` (RFC 7239) or the name of a header with exactly one address (`x-real-ip`, `cf-connecting-ip` …). See [address of the visitors](installation.md#trusted-proxies-ewiki_trusted_proxies) | `x-forwarded-for` |
| `max_body_mb` | older setting for the size of imports; replaced by the limit `core.request.import_mb` (see [expert settings](#limits-expert-settings)) | `64` |
| `rate_limit.disabled` | `true` switches the request limits off (only for load tests or with limits in the reverse proxy) | `false` |

Behind a reverse proxy always set `trusted_proxies`, otherwise all users share the limits of the proxy address.

### `mode`
`single` (one instance) or `cluster` (several instances, see [installation.md](installation.md#several-instances-cluster-mode)).

### `database`
| Key | Meaning | Default |
|---|---|---|
| `url` | PostgreSQL URL, normally `${EWIKI_DATABASE_URL}` | `${EWIKI_DATABASE_URL}` |
| `max_conns` | maximum connections of this instance | `50` |

PostgreSQL ends a transaction that waits for the application for longer than 60 seconds (`idle_in_transaction_session_timeout`); so the connection pool can never block permanently. An own value in the database URL (`?idle_in_transaction_session_timeout=…`) takes precedence.

### `storage`
| Key | Meaning | Default |
|---|---|---|
| `path` | directory for uploaded files (`<path>/files/ab/cd/<sha256>`). In cluster mode a shared volume | `./data` |
| `max_upload_mb` | maximum size of an uploaded file | `100` |

For the best PDF text extraction install `pdftotext` (package `poppler-utils`, included in the Docker image). Without the tool a built-in extractor for simple PDFs is used. Both read untrusted files and therefore have fixed limits, so that a crafted PDF cannot overload the server: the poppler tools (`pdftotext`, `pdfinfo`, `pdftoppm`) run with limited memory, CPU time and file size and without core dumps (the wiki's program sets the kernel's limits before it starts the tool), with a time limit and limited output. The built-in extractor inflates at most 64 MB and collects at most twice the text the search index keeps. For protected copies every page is rendered with at most 1300 pixels on its longer side. Files no version refers to any more are deleted automatically after one day.

**Upload quota:** Each account may upload at most a certain amount on a site. The default is 5 GB (*Administration → Limits → Accounts*, `core.accounts.upload_quota_mb`, 0 = no limit). A role can set its own value for its members (*Administration → Roles*, field *Upload quota of the members*); the largest value of a person's roles counts, and 0 means no limit. A single account can have its own value (*Administration → Users*, field *Upload quota*); it overrides the roles. Only administrators set these values. Counted are the files an account uploaded first on this site; a file stored already costs nothing. Files nothing uses any more no longer count once the wiki deletes them (after one day). An upload beyond the quota is refused with `413`. Guests who upload through forms have no quota; the forms limit their files. API: `upload_quota_mb` in `PUT /api/v1/admin/users/{id}` (`-1`: back to the roles and the default) and in the roles (`-1`: none; left out when changing: unchanged); `GET /api/v1/admin/users/{id}` returns the use in `upload`; command line `ewiki user update ID --json '{"upload_quota_mb": 10240}'`.

### `import`
| Key | Meaning | Default |
|---|---|---|
| `dir` | folder on the server from which administrators of the instance may check import files (`.ewikiimport`) by path instead of uploading them. Only in `config.yaml`. The wiki only reads there; a path cannot leave the folder, not even through a symbolic link. Empty: only uploads | empty |

See [Import from other systems](operations.md#import-from-other-systems).

### `media`
| Key | Meaning | Default |
|---|---|---|
| `viewer` | default viewer for files: `internal` (browser) or an active office plugin (`office.collabora`, `office.onlyoffice`, `office.m365`) | `internal` |
| `open_external` | open files the default program can handle there at once (only with an office plugin as `viewer`) | `false` |
| `token_ttl` | validity of the access key of an office program for a file (1m–24h) | `10h` |
| `embed_allow` | services whose videos and pages may be embedded in content (block *External video or embed*), as origins (`https://player.vimeo.com`; https, lower case, no path, at most 30); the same list opens the CSP `frame-src` for them. Also in *Administration → Settings → Media* | empty (nothing from outside) |
| `form_allow` | services that the block *Newsletter sign-up (external)* may send the reader's e-mail address to, as origins (`https://news.example.com`; https, lower case, no path, at most 30); the same list opens the CSP `form-action` for them. Also in *Administration → Settings → Media* | empty (no form sends anything outside the wiki) |
| `image_allow` | servers whose images content may show, as origins (`https://images.example.com`; https, lower case, no path, at most 30); the same list opens the CSP `img-src` for them. An image of another server shows a note with a link instead: a browser that loads it tells that server who reads the page and when. Also in *Administration → Settings → Media* | empty (images only from the wiki) |
| `image_allow_all` | allow images of all servers (`img-src https:`); not recommended | `false` |
| `image_widths` | widths in pixels in which images of the media library in pages are offered (`srcset`): the browser loads the smallest that fills its place, the page keeps the room of the image before it loads (width and height from the media library). Up to 6 rising widths from 160 to 4000; `[0]` switches it off. Each width is a size kept in the cache per image. Also in *Administration → Settings → Media* | `[480, 960, 1600]` |

Details: [office programs](office.md).

### `i18n`
| Key | Meaning |
|---|---|
| `languages` | active languages (codes such as `de`, `en`, `pt-BR`). Applies to interface and content |
| `default_language` | default language, must be in `languages` |

Languages are added or removed in the interface under *Administration → Languages* (permission *Manage languages and translate the interface*) or with `ewiki i18n add|remove CODE`. For every configured language there is automatically the permission *Translate the interface: <language>* (`core.i18n.translate.<code>`, e.g. `core.i18n.translate.pt_br`), which you assign to roles, see [translations of the interface](security.md#translations-of-the-interface).

### `ui`
| Key | Meaning | Default |
|---|---|---|
| `site_name` | name of the website | `Enterprise Wiki` |
| `template` | active template (plugin ID): `theme.wiki` (documentation) or `theme.cms` (website), also under *Administration → Settings* | `theme.wiki` |
| `prerender` | deliver pages for guests (search engines, link previews, visitors without JavaScript) with title, description, canonical address, Open Graph data and the content as HTML. Always from the view of a guest; with `cache` switched on without database access. Check: *Administration → Settings → Show guest view* or `ewiki api GET "/api/v1/prerender?path=/calendar"`. | `true` |
| `crawler_api_closed` | `robots.txt` of the plugin *Visibility for search engines* (`site.seo`) also closes `/api/` (default: open). Search engines then see the HTML of a page for guests, but cannot load its content and pictures to render it. Closed here, the plugin cannot open it; open, the plugin can close it on its own. | `false` |
| `plain_emails` | deliver e-mail addresses in content as they are. By default they are hidden from robots that collect them: the HTML of a page carries a mailto link and an address in the text only encoded, the browser puts them together when it shows the page (readers and screen readers get them as written); without JavaScript, in the page for guests and in feeds an address reads `name (at) example.com`. Also in *Administration → Settings* (*Hide e-mail addresses in content from robots*) | `false` |
| `readable_urls` | readable addresses `/<categories>/<page>`, one per language (pages of the category Website: `/<page>`); former addresses redirect (301). `false`: only `/e/12`, `/c/7` and short URLs | `true` |
| `editor` | default editor for pages: `visual` (ProseMirror, with live editing) or `simple` (simple input field). Users can choose differently in their profile (`ewiki pref set editor simple --as NAME`). Both store Markdown. | `visual` |
| `collaboration` | live editing: several people edit a page at the same time in the visual editor (WebSocket `/api/v1/collab/…`, only with edit permission, session and permission are checked every 30 s during the connection). In cluster operation with the cluster network (`cluster.listen`, see *Operations → Cluster network*) people at different nodes see each other; without it only people at the same node do – then use a reverse proxy with session affinity for `/api/v1/collab/`. | `true` |
| `preview_image` | preview image for link previews (`og:image`) of pages without an own image: path like `/api/v1/files/<hash>` or an http(s) address, can also be uploaded under *Administration → Settings*. Pages first use their own preview image (*Properties*), then their first image. | empty |
| `editor_tools` | buttons of the formatting toolbar when editing (`block`, `strong`, `em`, `underline`, `strike`, `code`, `link`, `bullet`, `ordered`, `task`, `quote`, `table`, `table_edit`, `image`, `hr`, `macro`, `undo`, `redo`; empty or `*` = all). Categories choose their own in the *Category settings*, inherited downwards. Hidden formatting stays possible with shortcuts and Markdown. | all |
| `dashboard_tiles` | tiles everybody may put on the own dashboard (block ids, e.g. `core.dash.recent`; empty = all). The default arrangement and required tiles are placements of the site at the positions `dashboard-wide`, `dashboard-1` to `dashboard-3`, the same for every template (stored without a template). All three under *Administration → Appearance → Dashboard*. | all |
| `dashboard_home` | the own dashboard is the start page of signed-in people: after signing in and at `/` they see `/app/dashboard`; the start page of the site stays at `/app/start`. Guests see the start page as before. Also under *Administration → Appearance → Dashboard*. | `false` |
| `not_found_element`, `forbidden_element` | the id of a page whose content appears on “Page not found” and “No permission” instead of the standard text (suggestions, *Ask for access* and the link to the start page stay). Readers see it with their own rights: choose a page everybody may see. Also under *Administration → Settings*. | `0` (standard text) |
| `personal_placement` | every signed-in person may arrange the building blocks (search, notifications, category tree …) for themselves (*My profile → My arrangement*). Blocks marked as required stay where they are. The placement for everybody is set under *Administration → Placement*, for a category and its subcategories under *Category settings → Placement*. | `false` |
| `custom_css` | allow own CSS in templates of data (default off). It is checked on saving: at most 32 KB, no `@import`, `url()` only to files of the wiki (`/api/v1/files/…`, `/api/v1/media/ID/view`), no `image-set()`, `expression()`, `-moz-binding`, no escapes with a backslash, no `<`; what is refused names its line. Switched off, existing own CSS is no longer delivered. Own CSS can make the wiki less accessible. |
| `choice_checkboxes` | lists of groups, roles and similar with up to this many entries appear as checkboxes (sharing, rights, properties); longer lists as a list with a filter field and several choices. People are always searched by name (at least 2 letters). `0` = 5, allowed 0–50. Also under *Administration → Settings → People* and `ewiki config set ui.choice_checkboxes 8`. | `0` (5) |
| `readability` | hint on long sentences and long words while writing, in the visual and the simple editor (*Administration → Settings → Hint on long sentences*). `mode`: `off` (default), `offered` (each person may switch it on in the profile) or `on` (on for everybody; each person may switch it off). `sentence_words`: the most words of a sentence (`0` = 20, allowed 5–100); `word_letters`: the most letters of a word (`0` = 22, allowed 8–60; a hyphen splits a word). Code, addresses and paths do not count. The hint never blocks saving and never changes the text; it runs in the browser, no text is sent for it. Also `ewiki config set ui.readability.mode offered`. | `off` |

### `auth`
| Key | Meaning | Default |
|---|---|---|
| `order` | order of the sign-in methods (provider IDs). `local` is **always checked first** | `[local]` |
| `session_ttl` | validity of a browser session (absolute) | `168h` |
| `session_idle` | a browser session ends after this much inactivity. Automatic requests (e.g. notifications) do not count as activity. The last activity is stored at most once per minute (no write per request): a session can therefore end up to one minute earlier, never later. `0` = only `session_ttl` | `12h` |
| `photo_visibility` | who sees profile photos as long as the person chooses nothing: `nobody` (only the person), `users` (signed-in people), `public` (everyone, guests too). Whoever has the global permission *See all profile photos* (`core.photos.view`) sees every photo (administrators always) | `users` |
| `photo_visibility_max` | the furthest a person may share their photo. Narrower is always possible | `public` |
| `photo_visibility_fixed` | `true`: no choice, `photo_visibility` always applies | `false` |
| `api_key_max_ttl` | maximum validity of an API key | `8760h` |
| `ssh_token_ttl` | validity of a token after SSH sign-in | `1h` |
| `max_login_failures` | failed attempts until a local account is locked | `10` |
| `lockout_duration` | duration of the lock | `15m` |
| `min_password_length` | minimum length of local passwords (≥ 8) | `12` |

### `retention`
| Key | Meaning | Default |
|---|---|---|
| `revisions_keep_days` | delete older versions after this many days (`0` = never) | `0` |
| `revisions_keep_min` | always keep at least this many versions per page and language (≥ 1) | `50` |
| `revisions_all_days` | keep all versions up to this many days | `30` |
| `revisions_daily_days` | keep the last version per day up to this many days | `90` |
| `revisions_weekly_days` | keep the last version per week up to this many days, after that the last one per month | `365` |
| `trash_days` | delete trash entries finally after this many days (`0` = never) | `30` |
| `audit_days` | delete log entries after this many days (`0` = never) | `0` |
| `mail_days` | delete sent e-mails from the outbox after this many days (`0` = never) | `90` |

Older versions are thinned out, for pages and for media: up to `revisions_all_days` all stay, up to `revisions_daily_days` the last one per day, up to `revisions_weekly_days` the last one per week, after that the last one per month. It must hold that `1 ≤ revisions_all_days ≤ revisions_daily_days ≤ revisions_weekly_days`; all three `0` turn thinning off. Here too the newest `revisions_keep_min` versions, the current version, versions a translation is based on and versions that were restored from are kept.

The current version is never deleted. Only items in the trash are deleted. The rules run every hour or at once with *Settings → Apply retention now* or `ewiki retention run`.

**Per category** (tab *Retention* of the category settings, `PUT /api/v1/categories/{id}/retention`, `ewiki category retention set`): a category may keep versions longer than these rules: all versions, one per day and one per week up to a larger age, or a larger maximum age (`0` = never deleted for age). It applies to the category and below; the nearest category with a rule counts. Per value the rule that keeps more applies, so a category never keeps less than the site. Without thinning on the site, a category does not start it.

**Legal hold** (same tab): while a category or one above it has a legal hold, nothing there is deleted for good. The retention run deletes no versions of pages or media and nothing from the trash (also not a category in the trash that holds such a category). By hand it is the same (decision of the project owner, 04.12.2026): deleting for good from the trash, deleting the older versions of a medium, resetting the site (while any hold is set) and removing the demo (when a hold lies in it) are refused with `409` and the code `legal_hold`. Moving to the trash still works, because nothing is lost there. Setting and lifting it needs a reason; both go into the audit log (`category.legal_hold.set`, `category.legal_hold.lift`). Rule and hold are part of the setup of the site: only who has `core.settings.manage` sees and changes them; the category itself does not show them.

**Preview** (*Settings → Retention → Preview of the next run*, `GET /api/v1/admin/retention/preview`, `ewiki retention preview`): what the next run would remove with the saved settings, per category, with the same queries as the run; nothing is changed. Categories you may not see are only counted in the total; categories with a legal hold are named.

### `plugins`
| Key | Meaning |
|---|---|
| `disabled` | disabled plugin IDs (required plugins such as `auth.local` cannot be disabled) |
| `dir` | plugin directory in the source tree |
| `catalog` | plugins that can be installed with one click under *Plugins* (`id`, `name`, `repo`, optional `ref`, `description`) |
| `macros.*` | security switches for the shell and HTTP macro, see below. **Can only be changed in this file**, not through the interface or the API |
| `trusted_sources` | trusted sources for core plugins (`prefix`, optional `note`), see [plugins.md](plugins.md#origin-of-core-plugins); changes in the interface need a fresh sign-in |
| `allow_external` | allow core plugins from external sources, with warning and confirmation (default `true`) |
| `credentials` | access data for plugin sources in private repositories (`prefix` as https address, `token`, optional `username`, `note`), see [plugins.md](plugins.md#access-data-for-private-sources); references to environment variables only here |
| `auto_restart_on_drop` | restart at once after the automatic build of plugins copied into the plugin folder (default `false`: *Administration → Plugins* offers **Restart**); also settable under *Administration → Plugins* |
| `updates.check` | automatic update check: daily in the background and when opening *Administration → Updates* (default `true`) |
| `updates.core_repo` | repository of the core (default `github.com/mtsonline/enterpriseWiki`) |
| `updates.api_url` | GitHub API (default `https://api.github.com`, for GitHub Enterprise e.g. `https://github.example.com/api/v3`) |
| `updates.token` | optional GitHub token for higher request limits of the update check, e.g. `${EWIKI_GITHUB_TOKEN}`; use `credentials` for private repositories |

#### `plugins.macros`

```yaml
plugins:
  macros:
    shell_enabled: false          # switch the shell macro on
    shell_approvers:              # superadmins who may approve commands
      - admin@local
    shell_timeout: 10s            # at most 5m
    shell_user: nobody            # only relevant when the wiki runs as root
    http_allow:                   # URL prefixes for the HTTP macro
      - https://status.example.com/api/
    http_allow_private: false     # allow internal addresses (10.x, 192.168.x, localhost, …)
```

- **Shell macro:** a command only runs once a superadmin has approved exactly this command text (bound to its SHA-256 hash). Every change needs a new approval. Only signed-in administrators listed in `shell_approvers` (not with an API key) and the local command line may approve: `ewiki api POST /api/v1/x/macro.shell/commands '{"command":"uptime","approve":true}'`. Open and approved commands are under *Administration → Shell commands*.
- **HTTP macro and workflow webhooks:** only URLs under a prefix from `http_allow` (same scheme, same host, path prefix). Where an entry restricts the path, paths that the server could resolve differently are refused: `.` and `..` (also encoded like `%2e%2e` or with `;`), encoded slashes (`%2f`, `%5c`), backslashes and `%25`. Connections to internal addresses are blocked after DNS resolution (also reserved ranges and NAT64 and 6to4 addresses that lead to internal IPv4 addresses), as long as `http_allow_private` is not set. With `http_allow_private: true` only the allow list applies. A proxy from `HTTPS_PROXY` is only used when internal addresses are allowed (otherwise the block could be bypassed through the proxy).

### `mail`
Outgoing e-mails (notifications, workflow e-mails). Also settable under *Administration → E-mail*, where there is a test message, the outbox and "send now".

```yaml
mail:
  enabled: true              # false: e-mail switched off completely (tests, installations without mail delivery)
  transport: auto            # auto | smtp | sendmail | log | none
  from: wiki@example.com     # sender address (must be allowed to send through the mail server: SPF/DKIM)
  from_name: Enterprise Wiki
  reply_to: ""               # optional reply address
  subject_prefix: "[Wiki]"   # optional
  allowed_from:              # further senders for workflow e-mails
    - "*@hr.example.com"
  concurrency: 4             # parallel SMTP connections (1–64)
  rate_per_minute: 0         # upper limit of recipients per minute (0 = unlimited), if the provider throttles
  smtp:
    host: smtp.example.com
    port: 587                # empty: 587 (starttls), 465 (tls), 25 (none)
    security: starttls       # starttls | tls | none
    username: wiki@example.com
    password: ${EWIKI_SMTP_PASSWORD}   # value in .env
    skip_verify: false       # only for internal relays with a self-signed certificate
  sendmail: /usr/sbin/sendmail
  bounce:                    # optional: bounce mailbox (see below)
    address: bounces@example.com
    verp: true               # bounces+m12r34@example.com: assigns bounces unambiguously
    imap_host: imap.example.com
    imap_port: 993
    imap_security: tls       # tls | starttls | none
    imap_username: bounces@example.com
    imap_password: ${EWIKI_BOUNCE_PASSWORD}
    imap_folder: INBOX
    delete_processed: false  # delete processed bounces instead of only marking them as read
  inbound:                   # optional: mailbox of e-mail to plugins (see below)
    address: wiki@example.com
    authserv_id: mx.example.com   # the name of your mail server in Authentication-Results
    imap_host: imap.example.com
    imap_username: wiki@example.com
    imap_password: ${EWIKI_INBOUND_PASSWORD}
```

**Reliable delivery (queue).** Every message first goes to the outbox, in the same transaction as the change that triggers it. So nothing gets lost, not even in a crash. Every recipient has its own row (`mail_recipients`) with status, attempts and the last answer of the mail server:

- A recipient only counts as *sent* when the mail server has accepted it with `250`.
- **Temporary errors** (4xx, connection lost, timeout, server not reachable) are retried **without limit**: after 1, 2, 5, 15 and 30 minutes, then every hour. The message stays in the outbox that long.
- **Permanent errors** (5xx, e.g. "mailbox does not exist") and bounces from the bounce mailbox only mark this recipient as *failed*. The sender or the triggering person (e.g. whoever changed a page or carried out a workflow step) gets a message with the addresses concerned and the reason.
- Several server instances can send at the same time: messages are reserved with `FOR UPDATE SKIP LOCKED` and a lease. If a process aborts, another one takes over after the lease expires.
- Delivery uses one SMTP connection for many messages and `concurrency` parallel connections. New messages are triggered at once; a background job also checks every 10 seconds.

**Limits of sending.** Under *Administration → E-mail → Limits of sending* you set how many recipients may be sent to per period (1 minute to 30 days), for example to stay within the quota of your mail provider. A limit applies to all e-mail, to each sender address (the `From` address) or to each source (a plugin or a part of the wiki, as the outbox shows it). It can also name one sender address or one source. Every recipient counts once. Over a limit, e-mail is held in the outbox and goes out when the period allows it again; nothing is dropped. The wiki checks held e-mail again every minute, so a limit that you raise, switch off or remove lets it go at once. A message with more recipients than a limit ever allows waits until you change the limit; the outbox names the reason. At the warning level and when a limit is reached, the administration and everyone who manages e-mail get a notification, once per period, and the audit log notes it (`mail.limit.warning`, `mail.limit.reached`). Limits belong to the whole instance and are managed on the main site; the expert setting `core.mail.limits_max` bounds their number (default 100). Changes need a recent sign-in and are logged. Test messages (*Send test*) are not counted. `rate_per_minute` stays a separate brake for the connection to the mail server. API `/api/v1/admin/mail/limits`, CLI `ewiki mail limits list|add|set|remove`.

With `transport: auto`:

1. If `smtp.host` is set, mail is sent through this SMTP server (recommended: the mail server or relay of your organisation, Microsoft 365, Google Workspace, Mailjet …).
2. Otherwise the `sendmail` program of the server is used, if present (e.g. Postfix or msmtp, which forwards the mails itself).
3. Otherwise **nothing is sent**: the messages stay in the outbox as "held". As soon as a delivery route is set up, held messages of the last 3 days are sent automatically, older ones only after confirmation under *Administration → E-mail*. Direct delivery to the mail servers of the recipients (without a relay) is deliberately not built in: it almost always ends up as spam or is blocked (port 25, missing SPF/DKIM).

`log` only writes messages to the server log (test), `none` keeps everything in the outbox. With `enabled: false` **no** messages are created (not even in the outbox). Notifications, watches and workflow e-mails are then left out, and the interface points this out.

**E-mail to plugins (`inbound`).** SDK plugins can receive e-mail, for example a reply that becomes a comment. The wiki opens no SMTP port of its own for that. It reads the mailbox `inbound` through IMAP every minute (job `plugin.mail.fetch`). The mailbox must accept plus addresses: an e-mail to `wiki+example.hello+42@example.com` goes to the plugin `example.hello` when it declares that address and the administration approved it in the plugin's allowances. Otherwise it is refused. The wiki marks an e-mail read only after it stored its decision, so none is lost. It names the sender to the plugin as a person only when the topmost header `Authentication-Results` of your mail server (`authserv_id`) says `dmarc=pass` and exactly one active person confirmed the address. Your mail server must add this header and remove foreign ones with its name (RFC 8601). Answers of the plugin go only to such a checked sender, never to automatic e-mail, and at most `core.plugins.sdk_mail_in_replies_per_hour` per hour. The limits `core.plugins.sdk_mail_in_*` set size, attempts and how long the list is kept. An upload scanner checks attachments like any other file.

**Bounces.** Many mail servers first accept a message and only report later by e-mail that it could not be delivered. With `bounce` the bounce address is used as the envelope sender (Return-Path), with `verp: true` unambiguously per recipient (`bounces+m<message>r<recipient>t<mark>@…`). The wiki reads the mailbox every 5 minutes through IMAP, recognises delivery reports (DSN, RFC 3464) and marks the recipient as failed. It matches only by a mark the wiki signs with a key of its own (in the VERP address and the header `X-Ewiki-Message`); a bounce without a valid mark or with only an address changes nothing, so forged bounces cannot mark a delivery as failed; the sender is informed as with 5xx. The bounce address must be allowed as a sender at the mail server (with VERP: plus addresses or a catch-all for `bounces+*`).

**S/MIME (plugin `signature.smime`).** Outgoing e-mails are signed when a valid certificate fits the sender address: first a personal certificate of the person the address belongs to (confirmed address), otherwise one of the organisation. Certificates are uploaded under *Administration → S/MIME* or *My profile → S/MIME certificate* (PKCS#12 with a password or PEM; the password is not stored, the private key is stored in the database like all secrets with `secrets.mode`). Several certificates per address are possible: the newest valid one always applies, so a renewed certificate takes over from the start of its validity. *Details* shows subject, issuer, serial number and SHA-256 fingerprint of a certificate, for example to compare it with the one of the issuer. 60, 30, 14, 7 and 1 day before it expires and once afterwards, administrators (or the person) get a notification in the wiki and by e-mail. Settings:

```yaml
plugin_settings:
  signature.smime:
    mail_signing: true      # sign e-mails (default)
    on_expired: unsigned    # or hold: hold e-mails of a sender without a valid certificate in the outbox (retried every 15 minutes)
    personal: true          # allow personal certificates
    seal_evidence: false    # also seal signature evidence with the certificate of the organisation
    revocation_private: false  # revocation lists and OCSP servers may be at internal addresses (an authority of your network)
```

**Revocation.** A background job (`signature.smime.revocation`, hourly) asks the authority whether a certificate was revoked: its revocation list (CRL) first, else its OCSP server, again when the last answer runs out, at least daily. Only answers the issuer signed count, only while they are current; anything else is *unknown* (never *good*). A revoked certificate signs no more (e-mails and the seal; with `on_expired: hold` e-mails of its sender wait), is red in the key inventory, and its owners hear about it once. A later failure to check never makes it valid again. *Details → Check now* asks at once (API `POST /api/v1/x/signature.smime/certs/{id}/revocation`, CLI `ewiki smime revocation ID`). The addresses come from the certificates, so internal addresses are refused unless `revocation_private` allows them; redirects are limited and a list may be at most `signature.smime.revocation_mb` (expert setting, default 10 MB).

Signing follows RFC 8551 (`multipart/signed`, CMS with SHA-256, certificate chain without the root). Certificates of the organisation must contain an address the wiki uses as a sender (`from` or `allowed_from`); personal certificates a confirmed address of the person. Accepted are RSA from 2048 bits and ECDSA P-256/P-384/P-521 with the key usage "e-mail protection".

Senders: workflow e-mails may only use `from` or addresses from `allowed_from` as the sender; other requested senders are set as the reply address (Reply-To), so no foreign senders are forged and SPF/DMARC do not fail.

**Summaries of watches.** Watches with `frequency: daily` or `weekly` are sent once a day at `digest_hour` o'clock or weekly on `digest_weekday` (0 = Sunday, 1 = Monday …), in the time zone `digest_timezone` (IANA name, empty = time zone of the server). It is also the **time zone of the wiki** for times of appointments in pages (date blocks with a time). Default: 7 o'clock, Monday. The database counts days in it too ("today" for deputies, due dates and periods), whatever time zone the database server itself runs in; a change reaches all connections within an hour. A `timezone` parameter in `database.url` takes precedence.

```yaml
mail:
  digest_hour: 7
  digest_weekday: 1
  digest_timezone: Europe/Vienna
```

In the Docker container `EWIKI_MAIL_FROM`, `EWIKI_SMTP_HOST`, `EWIKI_SMTP_PORT`, `EWIKI_SMTP_SECURITY`, `EWIKI_SMTP_USER` and `EWIKI_SMTP_PASSWORD` are taken over on the first start (see `.env.example`).

### `cache`
Optional cache for guests (visitors who are not signed in). Also settable under *Administration → Cache*.

```yaml
cache:
  enabled: false     # switch on for public wikis/websites with many guests
  ttl_seconds: 300   # maximum age of an entry (0 = until the next change)
  max_entries: 5000  # 0 = unlimited
  max_mb: 128        # memory limit (0 = unlimited)
```

For guests the API answers are kept in memory. When a page is requested, the server embeds the data this page needed last time. The page then appears with **one** request and without database access. Signed-in people always see the current data.

**Every change clears the cache**: pages, categories, menus, blocks, permissions, users and groups, settings, plugins, translations, events. The reason is macros: a page can show lists of other pages, events or team members, so clearing only part of it would be unsafe. In a cluster and for changes through the command line a counter in the database (`cache_state`) makes sure that all servers clear their cache within 3 seconds. This counter is queried independently of the number of visitors. `ttl_seconds` limits time-dependent content such as "next events".

Command line: `ewiki cache status`, `ewiki cache clear`. API: `GET/DELETE /api/v1/admin/cache`.

### `secrets`

How secrets are stored in the database (details: [security](security.md#secrets-in-the-database)).

```yaml
secrets:
  mode: pq                     # plain (default) | aes | pq
  key_file: secrets.key        # relative to config.yaml or absolute
  password_env: EWIKI_SECRETS_PASSWORD   # optional: password of the key file
  tpm: /dev/tpmrm0             # optional: bind the key file to the TPM (ewiki secrets tpm-wrap)
  key_store: openbao           # where new keys of the key store are made: db-sealed (default) | openbao | pkcs11
  pkcs11:                      # an HSM through the helper ewiki-pkcs11 (see Security, keys in an HSM)
    socket: /run/ewiki-pkcs11/helper.sock
    helper_uid: 10002          # the user of the helper; the wiki talks only to it
  openbao:                     # the Transit engine of OpenBao or Vault (see Security, key store)
    address: https://openbao.example.com:8200   # https; http only to the machine itself
    mount: transit             # default transit
    key_prefix: ewiki          # names of the keys start with it (a random part follows)
    role_id: 1b2c…             # AppRole; the secret id from secret_id_env
    secret_id_env: EWIKI_OPENBAO_SECRET_ID
    # token_file: /run/openbao/token   # instead of AppRole: a file with a token (read again when refused)
    # namespace: wiki          # optional
    # ca_cert: /etc/ewiki/openbao-ca.pem   # trusted while the trust list is empty (to start)
```

### `license`
License key of the organisation (see [LICENSING.md](../../../LICENSING.md)). Easiest to install under *Administration → License*
or with `ewiki license install KEY`; the check is done offline. With a valid license (signature ok, not expired) the wiki shows the seal in the footer of the templates and in the administration; for this `GET /api/v1/site` reports only `licensed: true`, nothing else of the license. The name and the logos are governed by [TRADEMARKS.md](../../../TRADEMARKS.md).

```yaml
license:
  key: EWL1.eyJpZCI6…   # or ${EWIKI_LICENSE} with the value in .env
```

### `feeds`
External RSS/Atom feeds (macro "news from several sources") and iCal subscriptions (further sources of a calendar, macro "next events") are fetched in the background every 10 minutes and cached in the database; pages never wait for a foreign address. At most 2 MB per fetch, only `http(s)`, redirects only to public addresses; fetches nobody has needed for 30 days are forgotten.

```yaml
feeds:
  allow_private: false  # true allows feeds and calendars in the internal network (10.x, 192.168.x, localhost …)
```

The carousel checks in two stages: `feeds.allow_private` in `config.yaml` decides whether internal addresses may be allowed at all; the setting *Allow feeds on internal addresses* of each carousel (*Administration → Content → Elements → By type → Carousel*, dialog of the carousel) decides whether it uses that permission. Only when both are on does it fetch internal addresses, so nobody can open the internal network through the interface alone. While `config.yaml` blocks internal addresses, the setting is greyed out and the server refuses to switch it on, also through the element API; a setting that is on already stays and can be switched off. When an address is blocked, the error names the setting that would allow it (also for webhooks, the HTTP macro, workflows and forms).

### `lists`
Upper limit for lists from sources (macros news, blog, FAQ, property report …) and for search and filter sources. Below it, editors choose the maximum number and whether to page from a certain number in the macro itself. Also under *Administration → Settings → Lists*.

```yaml
lists:
  max_items: 0  # 0 = 1000; 50 to 10000
```

### `demo`
| Key | Meaning | Default |
|---|---|---|
| `rebuild_at` | build the demo anew every day at this time of the server (`HH:MM`, 24 hours); everything changed in it is gone afterwards, the visitor account stays | `""` (never) |

### `people`
Person pages and the menu on names (*Administration → Settings → People*). Who may open people at all is the permission *Open people* (`core.people.view`; by default every signed-in person, together with the rules for finding people: `core.users.list_all` or the own groups with `core.users.list_own`). Guests never see people.

```yaml
people:
  email_visibility: users    # users | permission | nobody
  email_hide_allowed: true   # people may hide their own address in their profile
  mention_display: masked    # masked | name
```

| Key | Meaning | Default |
|---|---|---|
| `email_visibility` | who sees the e-mail address on person pages, in the menu on names and in the people blocks: `users` (everybody signed in who may open the person), `permission` (only with *See e-mail addresses of people*, `core.people.email`), `nobody`. The person always sees their own address. Only the primary confirmed address is shown | `users` |
| `email_hide_allowed` | each person may hide their own address in their profile (*Hide my e-mail address*). A hidden address stays hidden for everybody else, administrators too. Switched off, earlier choices no longer count | `true` |
| `mention_display` | what readers see of `@name` in pages and comments if they may not find the person (guests, people outside the person's groups): `masked` (`@na****`, the first two characters) or `name` (the display name, without the menu on names). Who may find the person always sees the display name with the menu. A name that is no person is masked too | `masked` |

Team pages are not affected: whoever builds a team page chooses the fields there (e.g. a public contact page). The participant lists of events show the addresses to the organisers as before.

### `webhooks`
Webhooks themselves are created under *Administration → Webhooks* (API `/api/v1/admin/webhooks`). `config.yaml` only contains:

```yaml
webhooks:
  allow_private: false  # true allows targets in the internal network (10.x, 192.168.x, localhost …)
  keep_days: 30         # keep delivered and failed deliveries this long
```

Formats: **Teams** (Adaptive Card; in Teams create a workflow "Post to a channel when a Teams webhook request is received"), **Slack** (incoming webhook) and **JSON** for own systems:

```json
{"event": "element.update", "occurred_at": "2026-11-02T16:30:00Z", "site": "Intranet", "actor": "Anna Example",
 "object": {"type": "element", "id": 12, "title": "Travel expenses", "url": "https://wiki.example.com/travel-expenses"}, "data": {}}
```

Headers: `X-Ewiki-Event`, `X-Ewiki-Delivery` and with a signing key `X-Ewiki-Signature: sha256=<HMAC-SHA256 of the content>`. Events: `element.create|update|delete|move|restore|rollback`, `category.create|update|delete|move|restore`, `event.registration`, `event.registration_cancelled`, `event.occurrence_changed` (data: `occurrence`, `start`, `when`, `calendar`, `location`, `status`, `participant`), `comment.create` (data: `author`, `excerpt`, `reply`, `element_id`), `workflow.started`, `workflow.completed`, `workflow.cancelled` (data: `workflow`, `status`, `outcome`, `step`). Deliveries run through a queue; on errors they are retried after 1, 5, 30 minutes, 2 and 12 hours. Targets in the internal network are blocked without `allow_private` (protection against SSRF), redirects only within the webhook address.

### `consent`
Asking for consent to cookies and to the privacy policy (default: off). *Administration → Consent*, `ewiki consent set` or `PUT /api/v1/admin/consent` (permission `core.settings.manage`, in the audit log).

| Key | Meaning | Default |
|---|---|---|
| `cookies.enabled` | a banner asks which storage may be used beyond the necessary one (*Accept all*, *Only necessary*, a choice of categories) | `false` |
| `cookies.required` | the banner covers the page until a choice is made (“only necessary” is a choice too) | `false` |
| `cookies.version` | a higher version asks everybody again | `1` |
| `cookies.text`, `cookies.page` | text per language; page with the cookie policy | standard text, none |
| `privacy.enabled` | signed-in people accept the privacy policy before they use the wiki | `false` |
| `privacy.page` | the page with the privacy policy (required; readers need to be allowed to see it) | – |
| `privacy.version` | a higher version asks everybody again; versions never go down | `1` |
| `privacy.guests` | for guests: empty (nothing), `notice` (a notice with a link) or `required` | empty |
| `privacy.text` | text per language | standard text |
| `purposes.<id>.enabled` | ask for the voluntary consent to a purpose a plugin announced (e.g. statistics with names) | `false` |
| `purposes.<id>.version` | a higher version asks everybody again; versions never go down | `1` |
| `purposes.<id>.title`, `purposes.<id>.text` | title and text per language | the plugin's own |

The wiki itself uses only necessary storage. With the cookie banner, the category *External media* loads allowed embeds without a second click; plugins can add categories. Cookie choices are kept in the browser. Each acceptance of the privacy policy is stored with person, version and time (proof: *Administration → Consent*, `GET /api/v1/admin/consents`, CSV, permission `core.audit.view`). The server enforces it for sessions in the browser: until then only the site, texts, the policy page, signing out and the consent itself work (`403`, code `consent_required`). API keys are not stopped (a person creates one only after accepting); administrators are asked as well but never locked out. For guests, *required* is kept in the browser and not enforced by the server, so the plain HTML for search engines stays.

**Consents to purposes:** plugins announce purposes for which they need a person's consent; *Administration → Consent* lists them (`GET /api/v1/admin/consent/purposes`). A purpose switched on is always voluntary: signed-in people are asked once in a dialog with *Agree* and *Decline*, equally visible, and change their choice at any time in their profile; declining locks nothing. Guests are asked in the cookie banner (switch it on, else guests are never asked and count as not agreeing); their choice stays in the browser, which sends the purposes agreed to in the header `X-Ewiki-Consent` (no cookie, no id). A plugin uses data for a purpose only after consent in the version in force; a new version asks again. Every choice of a signed-in person is stored with version and time and goes into the audit log (proof per purpose: `GET /api/v1/admin/consents?purpose=ID`, CSV). Your own title and text replace the plugin's; say what happens with the data, for how long and who sees it. While a plugin is switched off, nobody is asked for its purposes, and the page does not list them; their settings stay stored. Saving keeps the settings of purposes a request does not send.

### `maintenance`
The maintenance mode: everybody but administrators can only read the wiki (`read_only`) or not use it at all (`closed`). Switched under *Administration → Maintenance*, with `ewiki maintenance set` or `PUT /api/v1/admin/maintenance` (administrators only, in the audit log).

| Key | Meaning | Default |
|---|---|---|
| `mode` | empty (off), `read_only` or `closed` | empty |
| `message` | the text per language (plain text, at most 2,000 characters) | standard text |
| `until` | the expected end (RFC 3339); only shown, the mode does not end by itself | empty |
| `run_jobs` | background jobs go on during maintenance; by default they wait, so the database does not change | `false` |

Read-only suits moving the server: the wiki stays available while the data is copied, and nothing changes any more. The server refuses every change by others with status 503 (code `maintenance`, with `Retry-After`): pages, files, comments, settings, live editing, SCIM, documents of office programs. Signing in and out always works, so administrators can come in; sessions are still recorded. While the wiki is closed, others only get what the page needs to say so and to sign in; guests get no content, not even in the plain HTML for search engines.

### `plugin_settings`
Freely structured settings per plugin, e.g.

```yaml
plugin_settings:
  acme.kanban:
    columns: [todo, doing, done]
```

Plugins read them through `Host.Settings()`. Set them with the CLI: `ewiki config set plugin_settings.acme.kanban.columns "[todo, done]"`.

Further plugin settings:

| Plugin | Keys | Meaning |
|---|---|---|
| `search.external` | `engine`, `url`, `index`, `api_key`, `username`, `password` | external search engine, see [plugins.md](plugins.md#external-search-engine) |

The settings of the sign-in methods (`auth.ldap`, `auth.oidc`, `auth.shib`) are described in [authentication.md](authentication.md).

## Command line

```bash
ewiki config show                         # show the file
ewiki config get auth.session_ttl         # the value in force (file over database; secrets masked)
ewiki config set retention.trash_days 60  # writes a fixed value into the file
ewiki config set i18n.languages "[en, de, fr]"
ewiki config validate
ewiki config export settings.yaml         # settings file, see below
ewiki config import settings.yaml         # shows what would change
ewiki config import settings.yaml --apply # changes it
```

Without a reachable database `config get` shows the value of the file and says so.

## Settings file (export and import)

The settings of the settings page can be saved as a file or taken to another wiki: *Administration → Settings → Export and import settings*, `ewiki config export` / `ewiki config import`, or `GET /api/v1/admin/settings/export` and `POST /api/v1/admin/settings/import`.

- The settings file is a file of its own (`kind: settings`), never `config.yaml`. It is never read on its own; only an import changes the settings, once.
- It holds the settings that differ from the defaults in the sections `ui`, `i18n`, `auth`, `retention`, `media`, `lists`, `people`, `mail`, `plugin_settings` and `plugins.catalog`, the sign-in page (`login`), the expert settings (`limits`; imported only by administrators of the instance, as they apply to the whole instance) and the settings of the website templates (`template_settings`). Each part is checked as its own page checks it; when one part would be refused, the import changes nothing. Images of a template are files of the wiki: a file that the other wiki does not have is refused.
- Secrets stand in it only as placeholders (`********`). On import the wiki keeps its own secret – but only while the destination of the secret (server, port, address …) stays the same; otherwise the import is refused and the secret has to be entered again. A real secret in the file is taken over and shown in the preview only as *(new secret)*.
- Values fixed by `config.yaml` are neither exported nor imported; the import names them, as well as everything else it leaves out.
- The import first shows every change (setting, now, from the file) and changes nothing. Only *Apply the changes* (or `--apply`) changes the settings, with the same checks as the settings page, and records `settings.import` with the changed keys in the audit log. Settings missing in the file stay as they are.

Further sites of an instance have their own settings files (`sites/<name>.yaml`), see [sites.md](sites.md).

### `limits` (expert settings)

Technical limits of the core and all plugins. Each has a default and an allowed range; `config.yaml` only contains what differs from the default. Change them under **Administration → Expert settings** (all values in one place, with explanation, default and range; changes are in the audit log as `settings.limits`), with `PUT /api/v1/admin/limits` or directly:

```yaml
limits:
  core.request.guest_kb: 128
  core.rate.user_per_second: 100
```

The limits apply to the whole instance; in further sites only administrators of the instance change them. Plugins register their own limits (the key starts with the plugin ID); they appear in the same list.

| Key | Meaning | Default |
|---|---|---|
| `core.request.guest_kb` | largest request without a session and without an API key (sign-in, requests of guests; form submissions have their own limit) | 64 kB |
| `core.request.body_kb` | largest request of signed-in users; routes that need more register their own limit | 1024 kB |
| `core.request.content_kb` | saving pages, drafts, templates and previews | 4096 kB |
| `core.request.sso_kb` | messages from identity providers (SAML, OIDC) | 1024 kB |
| `core.request.import_mb` | import of categories and translations | 64 MB |
| `core.import.file_mb` | largest import file (`.ewikiimport`) of the full import | 4096 MB |
| `core.import.open_uploads` | uploads of import files unfinished at once | 20 |
| `core.import.chunk_mb` | largest part when an import file is uploaded in parts | 16 MB |
| `core.import.line_kb` | largest object (line) in an import file | 8192 kB |
| `core.import.entries` | most entries in an import file | 1000000 |
| `core.import.deliver_hours` | how long an importer of a plugin may take to deliver an import file | 12 hours |
| `core.request.large_parallel` | requests above 1 MB processed at the same time (uploads are streamed through and do not count) | 4 |
| `core.request.count_ahead` | how many entries beyond the current page lists and reports count (the list of elements, the query of properties); with more they show "more than" this number | 1000 |
| `core.ui.category_picker_all` | up to how many categories `GET /api/v1/categories/picker` without `parent` lists them all (for example for the menu editor); with more it lists the upper levels and finds the others by a search. The tree of the category pickers reads level by level and is not limited by it. | 2000 |
| `core.request.large_wait_s` | a large request waits this long for a free slot, then `503` (nothing stored, can be repeated) | 30 s |
| `core.rate.user_per_second`, `core.rate.user_burst` | requests per account: sustained rate and reserve for short peaks | 50 / 500 |
| `core.rate.guest_per_second`, `core.rate.guest_burst` | requests per address without sign-in (IPv6 per /64 network) | 20 / 200 |
| `core.rate.expensive_per_second`, `core.rate.expensive_burst` | additionally for search, preview, export and upload | 5 / 50 |
| `core.office.wopi_rate`, `core.office.wopi_burst` | requests of an office server per access key (one person and one document) instead of per address; see [Office](office.md) | 20 / 200 |
| `core.auth.passkey_autofill_per_5min` | passkey requests of the user name field per address in 5 minutes (sign-in page) | 600 |
| `core.auth.register_per_hour`, `core.auth.registrations_pending` | registrations per address in one hour; registrations waiting at the same time | 10 / 10,000 |
| `core.auth.password_reset_per_hour` | “Forgot your password?” per sender address in one hour | 10 |
| `core.people.views_per_hour` | person pages and menus on names one account may open in one hour (administrators without limit); protects business cards and e-mail addresses from being collected in bulk | 600 |
| `core.live.persons` | people who edit a page together at the same time | 50 |
| `core.live.connections_per_person` | windows or devices of one person on the same page | 5 |
| `core.audit.search_days` | how far back the text search in the before/after values of the audit log reaches when no start date is given (with a start date: any period) | 90 days |
| `core.rollback.structure_changes` | most moves and orders since the chosen point in time that one rollback of a category with its structure undoes; more are refused | 10,000 |
| `core.mail.limits_max` | how many limits of sending the administration may set (each is checked before every e-mail) | 100 |
| `core.watch.quiet_seconds` | how long an immediate watch notification waits after the last change of an object, so several saves become one e-mail | 120 seconds |
| `core.reactions.per_person` | plugin *Reactions*: different emojis of one person per target | 10 |
| `core.comments.guest_per_hour` | plugin *Comments*: comments of guests per network (IPv4 /24, IPv6 /48) and hour, where their rules allow commenting; they always wait for approval. 0: guests never comment | 5 |
| `content.forms.submit_mb` | plugin *Forms*: largest submission with all files, guests included. Each form only accepts the files its fields allow (number × size); this limit caps all forms | 200 MB |
| `workflow.process.trigger_per_hour` | plugin *Workflow*: starts of a trigger per hour (schedule, change, event, incoming webhook); further starts are left out and shown in the editor | 60 |
| `workflow.process.assignees` | plugin *Workflow*: entries among the assignees of a step (people, groups, roles and the person who started the case together; 1–200) | 20 |
| `core.audit.value_guest_bytes` | longest value in the audit log for events without a signed-in user | 1024 bytes |
| `core.audit.value_bytes` | longest before/after value for events of signed-in users | 65536 bytes |
| `core.ui.wait_notice_s` | after this time without an answer to a change, the interface asks "keep waiting or cancel"; the input is kept in both cases. Work that runs to its end anyway (creating, building anew or removing the demo) only shows a note with *OK* that closes itself when the work is done | 5 s |
| `core.ui.readability_kb` | how much of a text the hint on long sentences checks while writing; the rest is not checked, and the hint says so | 512 KB |

Too large requests get `413`, too many `429` with `Retry-After`.

**Limit per API key.** Every API key can have its own limit in requests per second:

- Whoever owns a key can limit it **below** the limit of the account when creating it (*My profile*) or with `PUT /api/v1/me/api-keys/{id}/rate {"rate_per_second": 5}`. The key still counts for the account too: several keys do not multiply the quota.
- Administrators grant an **own quota** under **Administration → Expert settings → API keys** (or `PUT /api/v1/admin/api-keys/{id}/rate`), which may also be above the limit of the account, e.g. for integrations. Such a key no longer counts for the account; the person cannot change the value.
- `{"rate_per_second": null}` removes the own limit. The reserve for short peaks follows the ratio of the accounts (default: ten times the rate). Changes are in the audit log (`apikey.rate`).
