# Developer guide: where is what

This guide says for every area of the wiki in which folder and file it is and what happens there. It is meant for new developers and for everybody who looks for the cause of a bug. Whoever adds, moves or renames code updates this guide in the same pull request; `go run ./tools/docscheck` checks that every linked file exists and that every package and every plugin is listed. How the parts work together is described in [architecture.md](architecture.md), plugins in [plugins.md](plugins.md) and [sdk-plugins.md](sdk-plugins.md), the API in [api.md](api.md) and the security tests in [security-testing.md](security-testing.md).

## Conventions

- **One area, one file.** A file is named after what it does: the routes of the API for webhooks are in `internal/server/api_webhooks.go`, the service behind them in `internal/webhook/`. Tests are named after their topic too (`webhooks_test.go`).
- **Handlers are thin, services check.** A route in `internal/server` reads the request and calls a service. The service (`content`, `auth`, `media` …) checks the permission itself, so API, command line and plugins take the same way.
- **Every route has an action.** Above each route stands `// action: <id>`; the entry of the action register (`internal/actions/core/*.yaml`, `plugins/*/actions.yaml`) describes it: permission, command line, interface, examples. Search for the action id to find route, command and tests at once.
- **Comments say why.** Every package starts with a package comment; read it first. Comments name the rule that applies (security, limit, transaction), not what the next line does.

## Finding the cause of a bug

Start where the symptom points:

| Symptom | Where to look first |
|---|---|
| `403` with code `forbidden` | the check in the service ([`internal/acl/`](../../../internal/acl/), [`internal/perm/`](../../../internal/perm/)); the route in `internal/server/api_*.go`; with `--as`: [`internal/identity/`](../../../internal/identity/) |
| `403` with code `waf_blocked` | the firewall of the wiki: the server log (`waf:` names the rules), [`plugins/core_waf/exclusions.conf`](../../../plugins/core_waf/exclusions.conf) |
| `500` or `request failed` in the log | the log line names method and path; search the path in `internal/server/` (or `plugins/*/` for `/api/v1/x/…`); errors are typed in [`internal/apperr/`](../../../internal/apperr/) |
| The wiki does not start | configuration [`internal/config/`](../../../internal/config/), database and migrations [`internal/db/db.go`](../../../internal/db/db.go) (an outdated development database is refused there), wiring [`internal/app/app.go`](../../../internal/app/app.go) |
| A text is missing or in English | `internal/i18n/locales/` and `plugins/*/locales/` (interface), `internal/apperr/locales/` (error messages); collected by [`internal/i18n/i18n.go`](../../../internal/i18n/i18n.go) |
| A page looks wrong | the view in `web/src/views/`, styles in `web/src/styles/`, the template in [`plugins/core_template/`](../../../plugins/core_template/); the content of a page is cleaned and rendered in [`internal/content/macros.go`](../../../internal/content/macros.go) |
| A block (macro) shows nothing or the wrong thing | the block's plugin ([`plugins/core_macros/`](../../../plugins/core_macros/), [`plugins/core_layout/`](../../../plugins/core_layout/) or the plugin named in the block list), rendering in [`internal/content/macros.go`](../../../internal/content/macros.go) |
| An e-mail or notification does not arrive | *Administration → E-mail* (outbox), [`internal/mail/`](../../../internal/mail/), [`internal/notify/`](../../../internal/notify/); follow-up work of changes: [`internal/content/changes.go`](../../../internal/content/changes.go) and the worker in [`internal/worker/`](../../../internal/worker/) |
| Sign-in fails | [`internal/auth/service.go`](../../../internal/auth/service.go) (chain of methods), the plugin of the method (`plugins/auth_*`, `plugins/mfa_*`), routes in [`internal/server/api_auth.go`](../../../internal/server/api_auth.go) and [`internal/server/api_sso.go`](../../../internal/server/api_sso.go) |
| Search finds too much or too little | [`internal/content/search.go`](../../../internal/content/search.go) (PostgreSQL), [`plugins/search_external/`](../../../plugins/search_external/) (external engines); permissions are applied in the search itself |
| A workflow step does not run | [`plugins/workflow_process/engine.go`](../../../plugins/workflow_process/engine.go) and the step's file in [`plugins/workflow_process/`](../../../plugins/workflow_process/); timers in `timers.go`; the server log (`workflow step failed`) |
| The wrong people may act on a workflow step, or the right ones get no task | `assignees` and `assigned` in [`plugins/workflow_process/plugin.go`](../../../plugins/workflow_process/plugin.go) (who may act), `membersOf` in [`plugins/workflow_process/engine.go`](../../../plugins/workflow_process/engine.go) (who gets the task and how many votes an approval needs), the field in the editor [`plugins/workflow_process/web/assignees.ts`](../../../plugins/workflow_process/web/assignees.ts) |
| A command of `ewiki` behaves differently from the interface | commands go through the API in process ([`internal/cli/commands.go`](../../../internal/cli/commands.go), `serveInProcess`); generated commands come from the action register ([`internal/cli/register.go`](../../../internal/cli/register.go)) |

## The way of a request

1. [`cmd/ewiki/main.go`](../../../cmd/ewiki/main.go) starts the command line ([`internal/cli/cli.go`](../../../internal/cli/cli.go)); `ewiki serve` builds the app.
2. [`internal/app/app.go`](../../../internal/app/app.go) wires configuration, database, services and plugins; [`internal/app/instance.go`](../../../internal/app/instance.go) holds what all sites of an instance share.
3. [`internal/server/instance.go`](../../../internal/server/instance.go) picks the site by host name; [`internal/server/middleware.go`](../../../internal/server/middleware.go) (`wrap`, `authenticate`) sets the security headers, limits the request, finds the client address and the signed-in person.
4. [`internal/server/api.go`](../../../internal/server/api.go) registers all routes (`routes`) and wraps each handler (`handle`): permission of the route, JSON answer, error format. The routes themselves are in the `api_*.go` files below.
5. The handler calls a service ([`internal/content/`](../../../internal/content/), [`internal/auth/`](../../../internal/auth/), [`internal/media/`](../../../internal/media/) …), which checks the permission and writes to PostgreSQL; changes are recorded by [`internal/audit/`](../../../internal/audit/).
6. Plugin routes (`/api/v1/x/<plugin>/…`) are registered by the plugin in its `Setup` through [`internal/coreplugin/coreplugin.go`](../../../internal/coreplugin/coreplugin.go).

## Core packages (`internal/`)

Each package begins with a package comment that explains it in more detail.

| Package | What it does |
|---|---|
| [`acl`](../../../internal/acl/) | permissions of categories and elements, checked from a snapshot in memory; which rules apply and how far their grantor covers them: [`grant.go`](../../../internal/acl/grant.go); checking a permission on categories by its key (access bits `core.category.*`, parts of managing, named permissions of plugins): [`keys.go`](../../../internal/acl/keys.go) |
| [`actions`](../../../internal/actions/) | the action register: one entry per action of the API (core in `core/*.yaml`) |
| [`app`](../../../internal/app/) | wiring of configuration, database, services and plugins; sites of an instance |
| [`apperr`](../../../internal/apperr/) | typed errors and their messages in German and English |
| [`audit`](../../../internal/audit/) | the unchangeable audit log (before and after of every change) |
| [`auth`](../../../internal/auth/) | sign-in methods, sessions, API keys, SSH keys, users, groups, roles, SCIM, multi-factor sign-in |
| [`catlist`](../../../internal/catlist/) | shared parts of types that present a category (blog, FAQ) |
| [`cli`](../../../internal/cli/) | the command line `ewiki`; every command goes through the API in process |
| [`collab`](../../../internal/collab/) | relay of live editing between editors |
| [`config`](../../../internal/config/) | settings: layers (defaults, database documents, `config.yaml` and site files as fixed values, `database.go`), `.env`, atomic writes, settings files for export and import (`transfer.go`); the database side in `internal/app/configdb.go` (documents, sealing, fingerprints) and `internal/app/configwatch.go` (notifications to the processes) |
| [`content`](../../../internal/content/) | categories, elements, versions, translations, trash, search, tags, blocks, placements, paths, spaces |
| [`coreplugin`](../../../internal/coreplugin/) | the interface of compiled-in plugins (`Host`, `Register`); `Host.TrustTransport` for connections checked against the plugin's trust list |
| [`csvsafe`](../../../internal/csvsafe/) | CSV values that spreadsheets never take as formulas |
| [`db`](../../../internal/db/) | connection pool, transactions (`TxRetry` runs again after a deadlock), migrations, check against outdated development databases |
| [`events`](../../../internal/events/) | events for clearing caches (in process or PostgreSQL NOTIFY) |
| [`feed`](../../../internal/feed/) | writing Atom and RSS feeds |
| [`feedfetch`](../../../internal/feedfetch/) | reading external feeds with protection against internal addresses |
| [`httpx`](../../../internal/httpx/) | small HTTP helpers: JSON answers, query parameters |
| [`i18n`](../../../internal/i18n/) | texts of core and plugins, completeness, import and export of translations |
| [`identity`](../../../internal/identity/) | the person behind a request (`Principal`) |
| [`kernel`](../../../internal/kernel/) | which plugins are active, their order and dependencies |
| [`license`](../../../internal/license/) | offline check of license keys |
| [`limits`](../../../internal/limits/) | register of technical limits (expert settings) |
| [`tplsettings`](../../../internal/tplsettings/) | the settings a template declares (colours, fonts, logos …): description, checks of the values, effective values |
| [`mail`](../../../internal/mail/) | outbox in the database, worker with retries, SMTP, sendmail |
| [`markdown`](../../../internal/markdown/) | Markdown of pages with block directives, HTML to Markdown |
| [`media`](../../../internal/media/) | media library: files in categories, versions, rights, watermarks, image editor |
| [`netguard`](../../../internal/netguard/) | HTTP clients that refuse internal addresses (SSRF protection) |
| [`netlist`](../../../internal/netlist/) | lists of allowed addresses, networks and host names |
| [`notify`](../../../internal/notify/) | notifications in the wiki (bell) and by e-mail |
| [`ooxml`](../../../internal/ooxml/) | simple Word and Excel files without dependencies |
| [`pagecache`](../../../internal/pagecache/) | cache of pages for guests |
| [`pdfdoc`](../../../internal/pdfdoc/) | simple PDF documents (records) |
| [`perm`](../../../internal/perm/) | register of permissions (global and per category); the parts of managing a category in [`core.go`](../../../internal/perm/core.go) (`manageParts`), checked with `acl.Service.CanPart` and `content.Service.requirePart`; groups of a category: [`categorygroups.go`](../../../internal/content/categorygroups.go) (scope check `categoryGroupUsable`), routes in [`api_categorygroups.go`](../../../internal/server/api_categorygroups.go), tab in [`categoryGroups.ts`](../../../web/src/views/categoryGroups.ts); deleting own pages (`core.elements.delete_own`): `deletesOwn` in [`elements.go`](../../../internal/content/elements.go), also for the trash; rights of single pages (`core.elements.restrict`): `elemPerms` in [`element.go`](../../../internal/acl/element.go); single permissions of files (`core.files.add`, `.edit`, `.delete`): `catPerms` and `mayAdd` in [`internal/media/service.go`](../../../internal/media/service.go), for pages of the type file the guard in [`plugins/core_attachment/plugin.go`](../../../plugins/core_attachment/plugin.go); test that every right of a template exists alone: `TestPresetsAreSingleRights` in [`own_rights_test.go`](../../../internal/server/own_rights_test.go) |
| [`pgversion`](../../../internal/pgversion/) | checks of the PostgreSQL version |
| [`pluginmgr`](../../../internal/pluginmgr/) | installing, updating and removing plugins, rebuilding the program |
| [`readability`](../../../internal/readability/) | long sentences and words (plain language) |
| [`keys`](../../../internal/keys/) | inventory of keys, certificates and secrets with the quantum traffic light (`keys.go`), exported as a CBOM in CycloneDX 1.7 (`cbom.go`, checked against the schema in `testdata/cyclonedx`); core entries in `internal/app/keys.go`, plugins through `Host.RegisterKeys`. Key store (`store.go`): table `keys`, signing only by the owner of the name; the secret parts are kept by a driver named in each row ([`driver.go`](../../../internal/keys/driver.go): sealed by the vault in the database; [`openbao.go`](../../../internal/keys/openbao.go): the Transit engine of OpenBao, set up in [`internal/app/keystores.go`](../../../internal/app/keystores.go) with its trust list, tested against a real OpenBao from [`tests/keystores/start.sh`](../../../tests/keystores/start.sh); [`pkcs11.go`](../../../internal/keys/pkcs11.go): an HSM through the helper program [`cmd/ewiki-pkcs11`](../../../cmd/ewiki-pkcs11/main.go) (cgo layer on the p11-kit header in [`token.go`](../../../cmd/ewiki-pkcs11/token.go)), their protocol and the checks of socket and peer user in [`internal/keys/p11proto`](../../../internal/keys/p11proto/p11proto.go), tested against a real SoftHSM with ML-DSA from [`tests/keystores/pkcs11.sh`](../../../tests/keystores/pkcs11.sh)); the hybrid signatures `hybrid-sig-v1` and `-v2` in [`hybrid.go`](../../../internal/keys/hybrid.go); keys of certificates (`x509.go`: RSA/ECDSA with certificate, a crypto.Signer instead of the key, the view of one owner `Owned`); renewing: `Registry.RegisterRenewal`/`Renew` in `keys.go`, `Store.RotateHybrid` in [`store.go`](../../../internal/keys/store.go), the seal registered in [`internal/app/keys.go`](../../../internal/app/keys.go), renewing runs through an approved request (below); warnings before keys end: [`internal/app/keyexpiry.go`](../../../internal/app/keyexpiry.go); revocation checks (CRL, OCSP): [`revocation.go`](../../../internal/keys/revocation.go); key log: [`log.go`](../../../internal/keys/log.go), checkpoints and their time stamps in [`internal/app/keylog.go`](../../../internal/app/keylog.go), time stamps after RFC 3161 in [`tsa.go`](../../../internal/keys/tsa.go) and [`anchor.go`](../../../internal/keys/anchor.go) (view [`adminKeyAnchor.ts`](../../../web/src/views/adminKeyAnchor.ts), real authority from [`tests/keystores/tsa.sh`](../../../tests/keystores/tsa.sh)); anchoring in the Bitcoin block chain through OpenTimestamps in [`anchor_ots.go`](../../../internal/keys/anchor_ots.go) (submit, upgrade, check against the own Bitcoin node); checking through block explorers with the headers checked by the wiki (proof of work, following blocks, block 0) and several sources compared in [`bitcoin_explorer.go`](../../../internal/keys/bitcoin_explorer.go), real test from [`tests/keystores/explorer.sh`](../../../tests/keystores/explorer.sh), the proof format in [`internal/keys/ots`](../../../internal/keys/ots/ots.go) (reading with limits, writing, merging), real node and calendar from [`tests/keystores/ots.sh`](../../../tests/keystores/ots.sh); laying down in storage with object lock in [`anchor_s3.go`](../../../internal/keys/anchor_s3.go) (writing with a lock, confirming, checking against the database) with the small S3 client [`internal/s3client`](../../../internal/s3client/s3client.go) (signature SigV4, standard library only), real storage from [`tests/keystores/s3lock.sh`](../../../tests/keystores/s3lock.sh); approvals of critical key actions (policies, requests, signed votes, k of n): [`approvals.go`](../../../internal/keys/approvals.go), the actions and notifications in [`internal/app/keyrequests.go`](../../../internal/app/keyrequests.go), routes and signatures in [`api_keyrequests.go`](../../../internal/server/api_keyrequests.go), the view in [`adminKeyApprovals.ts`](../../../web/src/views/adminKeyApprovals.ts); the emergency code: [`emergency.go`](../../../internal/keys/emergency.go), the view in [`adminKeyEmergency.ts`](../../../web/src/views/adminKeyEmergency.ts); the key backup: [`backup.go`](../../../internal/keys/backup.go) (request, made once, test run), the sealed file and restoring in [`internal/secrets/backup.go`](../../../internal/secrets/backup.go), the commands in [`internal/cli/keybackup.go`](../../../internal/cli/keybackup.go), the view in [`adminKeyBackup.ts`](../../../web/src/views/adminKeyBackup.ts); trust lists: [`trust.go`](../../../internal/keys/trust.go) (`TrustPool`, used by the mail transport, the LDAP plugin and S/MIME, `Host.TrustPool` for plugins), the view in [`adminKeyTrust.ts`](../../../web/src/views/adminKeyTrust.ts) |
| [`shamir`](../../../internal/shamir/) | Shamir's secret sharing over GF(2^8): split a secret into n shares, any k give it back; the text form of a share with a check (`EWK1-…`). The browser has the same in [`web/src/core/shamir.ts`](../../../web/src/core/shamir.ts), checked by a shared test vector. Used by the emergency code and the key backup |
| [`sdkplugins`](../../../internal/sdkplugins/) | the SDK plugins of an instance: reads `plugins.sdk_dev` and checks each manifest (every process, `Load`), starts the plugins through `sdkhost` (the server all at once, `Start`; other processes one when a request needs it, `Find`), lists them with their state for the administration (`sdkplugins.go`; the start per system in `start_linux.go`, `start_other.go`); matches a request to a declared action, names the category or element of a permission on categories (`Match.Scope`) and checks it against the action's schemas (`route.go`); checks the plugins' settings against their schemas and by the plugin, and tells them about changes (`settings.go`); the route `/api/v1/x/{plugin}/{path...}` with the checks of the caller in [`internal/server/api_sdkplugins.go`](../../../internal/server/api_sdkplugins.go), the wiki's answers to the plugins' Host calls in [`internal/app/sdkbackend.go`](../../../internal/app/sdkbackend.go); in the browser the panel in [`web/src/views/adminSdkPlugins.ts`](../../../web/src/views/adminSdkPlugins.ts); reading a package (`.ewp`) before installing it and handing it in for installation: the routes in [`internal/server/api_sdkpackages.go`](../../../internal/server/api_sdkpackages.go), the checks (licences of the bill of materials included), keeping and pruning in [`internal/app/sdkpackages.go`](../../../internal/app/sdkpackages.go), installing with consent, switching off and on, following the records on every process and, in a cluster, the check by every node (`waitSDKNodes`, `checkSDKInstalling`, table `sdk_package_nodes`) in [`internal/app/sdkinstall.go`](../../../internal/app/sdkinstall.go), the update to a new version (comparing versions, new migrations, switching over, the previous version) in [`internal/app/sdkupdate.go`](../../../internal/app/sdkupdate.go), going back to the previous version in [`internal/app/sdkrollback.go`](../../../internal/app/sdkrollback.go), the folder inbox in [`internal/app/sdkinbox.go`](../../../internal/app/sdkinbox.go), the installed plugins in the manager (loading, adding and removing while the wiki runs, the program's sum before every start) in [`internal/sdkplugins/installed.go`](../../../internal/sdkplugins/installed.go), the keys the wiki trusts in [`internal/sdkplugins/trust.go`](../../../internal/sdkplugins/trust.go) (the organization's changed through the request in [`internal/app/sdkpackagekeys.go`](../../../internal/app/sdkpackagekeys.go)), the panel in [`web/src/views/adminSdkPackage.ts`](../../../web/src/views/adminSdkPackage.ts) |
| [`plugindb`](../../../internal/plugindb/) | the own database of an SDK plugin: makes the database, the role and the schema of the same name and checks them at every start (log in, its own database and its own schema only; a database of its own because LISTEN/NOTIFY and advisory locks are shared within a database without any check of rights), the password sealed in `sdk_plugin_db`, only the SCRAM verifier sent to PostgreSQL (`provision.go`, `plugindb.go`); the proxy on the run's socket that takes the token and the peer, signs in with the role itself, passes the messages through and limits query time, open transactions and connections (`proxy.go`); the package's migrations, forward only, with the plugin's role (`migrate.go`); the outbox: schema `ewiki_outbox` with the owner role `ewo_…`, functions `put` and `audit` with their checks, the worker that takes entries over with `FOR UPDATE SKIP LOCKED`, `TakeOnce` for exactly once (`outbox.go`), list, retry and discard for the administration (`outboxadmin.go`); in the wiki the takeover into the audit log, checked again, and the administration (`internal/app/sdkoutbox.go`, routes in `internal/server/api_plugins.go`); the events for SDK plugins: written in the transaction of the change (`Content.OnChangeTx`, `internal/app/sdkevents.go`, table `sdk_events`), handed out with a deadline, order per object and failure, removed after the retention with a full sync asked for (same file), the stream `Events.Subscribe` with credit and heartbeats ([`internal/sdkhost/events.go`](../../../internal/sdkhost/events.go)), in the SDK `Host.Subscribe` and `ExactlyOnce` with `ewiki_inbox` ([`sdk/plugin/events.go`](../../../sdk/plugin/events.go)); the side for the host, an `sdkhost.Database` (`host.go`), wired in [`internal/app/instance.go`](../../../internal/app/instance.go) (`pluginDatabase`); in the host, the socket and the URL for the plugin in [`internal/sdkhost/database.go`](../../../internal/sdkhost/database.go) |
| [`pluginrunner`](../../../internal/pluginrunner/) | the runner of SDK plugins (`ewiki plugin-runner`, command in [`internal/cli/runner_linux.go`](../../../internal/cli/runner_linux.go)): a service under another Linux user without network that starts, ends and watches plugin processes through the sandbox launcher; it accepts only the wiki's user (SO_PEERCRED) with a fresh, unrepeated HMAC, only programs below its programs directory and each plugin's own data directory (`runner.go`); the wiki's side is `Client`, an `sdkhost.Spawner` (`client.go`), used when `plugins.runner` is set (`internal/sdkplugins/start_linux.go`); setup with systemd: [`scripts/install-plugin-runner.sh`](../../../scripts/install-plugin-runner.sh) |
| [`sdkhost`](../../../internal/sdkhost/) | host of SDK plugins (phase P3a): starts the program of a plugin as its own process (through a `Spawner`: from the wiki's process or the runner, `spawn.go`; the other end of each socket checked by process or user, `peer.go`), start secret on its standard input, handshake, sockets checked with SO_PEERCRED, session on every call, signs of life, restarts with growing waits and switching off after too many crashes (`host.go`, `peer.go`); calls from the browser forwarded as a stream with filtered headers, limits and call tokens (`http.go`); the basic Host service the plugin calls (permissions for the person of the call token or the plugin account, settings, license, status, translations), checked by the host for namespace, limits and token before the wiki's `Backend` answers (`backend.go`); the sandbox with Linux Landlock (own directory, no TCP, no signals to the wiki), started through the wiki's own program as the launcher (`sandbox.go`, called from `cmd/ewiki/main.go`), and a seccomp filter on every kernel (only Unix sockets, signals only to itself, no ptrace or io_uring; `seccomp.go`, the architecture in `seccomp_amd64.go`, `seccomp_arm64.go`); the plugin's way out, a proxy on a Unix socket that lets through only confirmed targets and no internal addresses (`netproxy.go`); tested with real processes: the example plugin of the SDK and a misbehaving test plugin (`testdata/badplugin`) |
| [`secrets`](../../../internal/secrets/) | protection of secrets stored in the database; backup of the key file with a recovery password (`backup.go`); binding the key file to the TPM of the server (`tpm.go`, real TPM from [`tests/keystores/tpm.sh`](../../../tests/keystores/tpm.sh); commands `secrets tpm-wrap`/`tpm-unwrap` in `internal/cli/keybackup.go`, start check in `internal/app/instance.go`) |
| [`server`](../../../internal/server/) | the REST API (`/api/v1`) and delivery of the frontend; routes by area, see below |
| [`shellcmd`](../../../internal/shellcmd/) | shell commands of the macro and of workflow steps: approval by exact text, safe running |
| [`signature`](../../../internal/signature/) | signing records with methods of plugins, verifiable evidence |
| [`storage`](../../../internal/storage/) | files stored by their SHA-256, safe delivery |
| [`tlsutil`](../../../internal/tlsutil/) | TLS for mail and directory servers, with an own certificate authority |
| [`version`](../../../internal/version/) | build information |
| [`watch`](../../../internal/watch/) | watching categories and elements, e-mails about changes |
| [`webhook`](../../../internal/webhook/) | HTTP notifications to Teams, Slack or any JSON endpoint |
| [`wopi`](../../../internal/wopi/) | helpers for office servers (discovery, proof keys) |
| [`worker`](../../../internal/worker/) | periodic background jobs, one node at a time in a cluster |
| [`xlsx`](../../../internal/xlsx/) | simple spreadsheets |

### Content and sign-in in detail

- [`content`](../../../internal/content/): The largest package. Its files by topic: [`categories.go`](../../../internal/content/categories.go) (categories), [`elements.go`](../../../internal/content/elements.go) (elements), [`drafts.go`](../../../internal/content/drafts.go) (drafts and templates), [`trash.go`](../../../internal/content/trash.go) (trash and the retention run), [`retentionquery.go`](../../../internal/content/retentionquery.go) (what the retention run removes, shared by the run and its preview), [`retentioncat.go`](../../../internal/content/retentioncat.go) (retention per category and legal hold), [`search.go`](../../../internal/content/search.go) (search), [`macros.go`](../../../internal/content/macros.go) (rendering of blocks in pages), [`categoryview.go`](../../../internal/content/categoryview.go) (the overview of a category in its display, with the title page of a handbook), [`placements.go`](../../../internal/content/placements.go) (placement of blocks; a placement for a category applies only to the category itself unless it includes its pages or subcategories), [`startpage.go`](../../../internal/content/startpage.go) (the start page of a category: its default elements in the content and the box *Show on the category start page*), [`elementparts.go`](../../../internal/content/elementparts.go) (the parts of element pages: those of the core, the check of manifests, the positions of a page), [`missingpositions.go`](../../../internal/content/missingpositions.go) (blocks at positions their template does not have, for the warnings), [`placementcopy.go`](../../../internal/content/placementcopy.go) (taking placements over on a switch of the template), [`inventory.go`](../../../internal/content/inventory.go) (*Administration → Content*: every type in use once, its uses with name and place, only what the person may see), [`templatewishes.go`](../../../internal/content/templatewishes.go) (the default blocks templates wish for, the kinds of empty instances, *Create default blocks*), [`paths.go`](../../../internal/content/paths.go) (readable paths), [`spaces.go`](../../../internal/content/spaces.go) (spaces = top-level categories, a category from a template, the personal space, the list of spaces), [`categorysettings.go`](../../../internal/content/categorysettings.go) (the settings of every category with inheritance, offered as template), [`personal.go`](../../../internal/content/personal.go) (the category Personal with the personal spaces and its protection), [`changes.go`](../../../internal/content/changes.go) (durable follow-up work), [`resolve.go`](../../../internal/auth/resolve.go) (names of people, groups and roles to ids for the API and the CLI, only within the caller's view), [`people.go`](../../../internal/content/people.go) (names of people for readers), [`sources.go`](../../../internal/content/sources.go) (sources of lists), [`elementrights.go`](../../../internal/content/elementrights.go) (rights of single elements), [`ruletransfer.go`](../../../internal/content/ruletransfer.go) (transfer management: a rule goes to another person, group or role), [`sitecategory.go`](../../../internal/content/sitecategory.go) (the category Website, category 0, and its protection).
- [`auth`](../../../internal/auth/): Its files: [`service.go`](../../../internal/auth/service.go) (chain of sign-in methods), [`manage.go`](../../../internal/auth/manage.go) (users, groups, roles), [`sessions.go`](../../../internal/auth/sessions.go) (sessions), [`mfaflow.go`](../../../internal/auth/mfaflow.go) (factors of a sign-in), [`sso.go`](../../../internal/auth/sso.go) (single sign-on), [`scim.go`](../../../internal/auth/scim.go) (SCIM), [`directory.go`](../../../internal/auth/directory.go) (directory sync), [`emails.go`](../../../internal/auth/emails.go) (e-mail addresses), [`people.go`](../../../internal/auth/people.go) (who may open whom), [`feedkeys.go`](../../../internal/auth/feedkeys.go) (personal feed keys: only hashes stored, several per person, accepted by feed routes only).

## The API by area (`internal/server/`)

Each file registers the routes of one area in a function `routes…`, which `routes` in `api.go` calls.

| File | Area |
|---|---|
| [`api.go`](../../../internal/server/api.go) | registration of all routes, the wrapper `handle`, common checks |
| [`api_system.go`](../../../internal/server/api_system.go) | health, readiness, TLS check of the proxy, site information (`GET /api/v1/site`) |
| [`api_auth.go`](../../../internal/server/api_auth.go) | sign-in, sign-out, sign-in methods |
| [`api_sso.go`](../../../internal/server/api_sso.go) | single sign-on: start and answer of the identity provider |
| [`api_login.go`](../../../internal/server/api_login.go) | settings of the sign-in page |
| [`api_mfa.go`](../../../internal/server/api_mfa.go) | further factors of a sign-in, sign-in without password |
| [`api_sessions.go`](../../../internal/server/api_sessions.go) | own sessions, single logout |
| [`api_identity.go`](../../../internal/server/api_identity.go) | e-mail addresses, linked sign-ins, invitations |
| [`api_me.go`](../../../internal/server/api_me.go) | the signed-in person: account, API keys, SSH keys, preferences |
| [`api_profile.go`](../../../internal/server/api_profile.go) | profile (business card), person page |
| [`api_users.go`](../../../internal/server/api_users.go) | administration of users, groups and roles |
| [`api_categories.go`](../../../internal/server/api_categories.go) | categories: tree, settings, translations, export, import |
| [`api_permissions.go`](../../../internal/server/api_permissions.go) | permission rules of categories, central overview |
| [`api_elementrights.go`](../../../internal/server/api_elementrights.go) | rules of a single element |
| [`api_access.go`](../../../internal/server/api_access.go) | access requests |
| [`api_elements.go`](../../../internal/server/api_elements.go) | elements (pages and other types): content, versions, translations; the list of blocks |
| [`api_lookup.go`](../../../internal/server/api_lookup.go) | finding elements, readable paths, the page for unknown addresses |
| [`api_drafts.go`](../../../internal/server/api_drafts.go) | drafts, scheduled publication, templates |
| [`api_trash_search.go`](../../../internal/server/api_trash_search.go) | trash, full text search, tags |
| [`api_files.go`](../../../internal/server/api_files.go) | uploading and delivering files |
| [`api_media.go`](../../../internal/server/api_media.go) | media library |
| [`api_office.go`](../../../internal/server/api_office.go) | office programs, WOPI host |
| [`api_notifications.go`](../../../internal/server/api_notifications.go) | notifications (bell) and the own choice of e-mails |
| [`api_watches.go`](../../../internal/server/api_watches.go) | own watches |
| [`api_feeds.go`](../../../internal/server/api_feeds.go) | feeds of categories, personal feed keys (list, create, delete; per account for administrators); in the browser [`web/src/components/feeds.ts`](../../../web/src/components/feeds.ts) (subscription dialog, personal links, list of keys) |
| [`api_placements.go`](../../../internal/server/api_placements.go) | placement of blocks of the interface |
| [`api_inventory.go`](../../../internal/server/api_inventory.go) | the types in use and their uses (*Administration → Content*) |
| [`api_instances.go`](../../../internal/server/api_instances.go) | instances of plugins (a blog, a form …) |
| [`api_data.go`](../../../internal/server/api_data.go) | data of blocks and plugins for reports |
| [`api_signatures.go`](../../../internal/server/api_signatures.go) | signatures and their verification |
| [`api_i18n.go`](../../../internal/server/api_i18n.go) | texts of the interface and their translations |
| [`api_settings.go`](../../../internal/server/api_settings.go) | settings of the site |
| [`settings_secrets.go`](../../../internal/server/settings_secrets.go) | masking secrets in settings before they leave the server |
| [`api_secrets.go`](../../../internal/server/api_secrets.go) | mode of stored secrets (plain or sealed) |
| [`api_limits.go`](../../../internal/server/api_limits.go) | technical limits (expert settings) |
| [`api_templates.go`](../../../internal/server/api_templates.go) | which template the site uses and how many categories choose each one; the settings of each template (checked, stored, given to visitors) |
| [`api_plugins.go`](../../../internal/server/api_plugins.go) | plugins: list, switch on and off, install, update, remove |
| [`api_overview.go`](../../../internal/server/api_overview.go) | overview of the administration, update check, cache, state of the database |
| [`api_mail.go`](../../../internal/server/api_mail.go) | administration of e-mail and the outbox |
| [`api_jobs.go`](../../../internal/server/api_jobs.go) | background jobs |
| [`api_webhooks.go`](../../../internal/server/api_webhooks.go) | webhooks |
| [`api_audit.go`](../../../internal/server/api_audit.go) | audit log and its export |
| [`api_license.go`](../../../internal/server/api_license.go) | license key |
| [`api_sites.go`](../../../internal/server/api_sites.go) | several sites of one instance |
| [`scim.go`](../../../internal/server/scim.go) | SCIM service for directories that create accounts |
| [`consent.go`](../../../internal/server/consent.go) | consent to cookies and the privacy policy |
| [`maintenance.go`](../../../internal/server/maintenance.go) | maintenance mode |
| [`scheme.go`](../../../internal/server/scheme.go) | light and dark display |
| [`ratelimit.go`](../../../internal/server/ratelimit.go) | limits of requests per client |
| [`bodylimit.go`](../../../internal/server/bodylimit.go) | limits of request sizes and parallel uploads |
| [`prerender.go`](../../../internal/server/prerender.go) | pages for guests and search engines without JavaScript |
| [`collab.go`](../../../internal/server/collab.go) | live editing (WebSocket) |
| [`demo.go`](../../../internal/server/demo.go) | demo content: create, remove; the content in `demo_*.go` |
| [`demovisitor.go`](../../../internal/server/demovisitor.go) | visitor account of the demo (`demo`/`demo`): what it may not change (`demoVisitorRefuses`, called in the middleware), creating and removing it, the hint of the sign-in page; building the demo anew by hand and every day (job `demo.rebuild`) |
| [`server.go`](../../../internal/server/server.go) | the server, delivery of the frontend |

## Plugins (`plugins/`)

Everything outside the core is a plugin. The description of each plugin is in its `plugin.json`.

| Folder | Id | Name |
|---|---|---|
| [`auth_ldap`](../../../plugins/auth_ldap/) | `auth.ldap` | LDAP / Active Directory |
| [`auth_local`](../../../plugins/auth_local/) | `auth.local` | Local authentication |
| [`auth_oidc`](../../../plugins/auth_oidc/) | `auth.oidc` | OpenID Connect (Keycloak, Entra ID, ...) |
| [`auth_shib`](../../../plugins/auth_shib/) | `auth.shib` | Shibboleth / SAML 2.0 |
| [`content_blog`](../../../plugins/content_blog/) | `content.blog` | Blog |
| [`content_category`](../../../plugins/content_category/) | `content.category` | category overview, list of pages, subcategories list (`subcategories.go`) and page from another category ([`reference.go`](../../../plugins/content_category/reference.go): always shows the original, which the core loads with the permissions of the reader, `content.Reference`): elements that show a category (required plugin; the displays of the core from `web/src/views/category.ts`, the fields of the display in `web/src/components/categoryDisplay.ts`) |
| [`content_handbook`](../../../plugins/content_handbook/) | `content.handbook` | Handbook: pages of sources (categories with or without subcategories, single pages) as chapters, read in the handbook (`?chapter=`); table of contents with the permissions of the reader, navigation and previous/next as parts of the page, the chapter shown in the place of the handbook through `registerShownPage` |
| [`content_events`](../../../plugins/content_events/) | `content.events` | Event calendar |
| [`content_faq`](../../../plugins/content_faq/) | `content.faq` | FAQ |
| [`content_forms`](../../../plugins/content_forms/) | `content.forms` | Forms |
| [`content_notes`](../../../plugins/content_notes/) | `content.notes` | Shared notes |
| [`content_propdb`](../../../plugins/content_propdb/) | `content.propdb` | Property database |
| [`content_team`](../../../plugins/content_team/) | `content.team` | Team |
| [`core_attachment`](../../../plugins/core_attachment/) | `core.attachment` | File / attachment |
| [`core_blocks`](../../../plugins/core_blocks/) | `core.blocks` | Blocks at positions |
| [`core_carousel`](../../../plugins/core_carousel/) | `core.carousel` | Carousel: the element type and its storage in [`element.go`](../../../plugins/core_carousel/element.go), the API, slides and news in [`plugin.go`](../../../plugins/core_carousel/plugin.go), feeds in [`feeds.go`](../../../plugins/core_carousel/feeds.go) |
| [`core_comments`](../../../plugins/core_comments/) | `core.comments` | Comments; approval of comments and guest comments in [`moderation.go`](../../../plugins/core_comments/moderation.go), its interface in [`web/moderation.ts`](../../../plugins/core_comments/web/moderation.ts) |
| [`core_favorites`](../../../plugins/core_favorites/) | `core.favorites` | Favorites |
| [`core_html`](../../../plugins/core_html/) | `core.html` | Rich text page (HTML / Markdown) |
| [`core_layout`](../../../plugins/core_layout/) | `core.layout` | Layout builder macros |
| [`core_macros`](../../../plugins/core_macros/) | `core.macros` | Standard macros |
| [`core_megamenu`](../../../plugins/core_megamenu/) | `core.megamenu` | Mega menu |
| [`core_mentions`](../../../plugins/core_mentions/) | `core.mentions` | Mentions |
| [`core_menu`](../../../plugins/core_menu/) | `core.menu` | Menus: the element type and its storage in [`element.go`](../../../plugins/core_menu/element.go), the API, resolving for the viewer and submenus in [`plugin.go`](../../../plugins/core_menu/plugin.go) |
| [`core_properties`](../../../plugins/core_properties/) | `core.properties` | Properties |
| [`core_reactions`](../../../plugins/core_reactions/) | `core.reactions` | Reactions |
| [`core_share`](../../../plugins/core_share/) | `core.share` | Share |
| [`core_template`](../../../plugins/core_template/) | `core.template` | Template designer |
| [`core_waf`](../../../plugins/core_waf/) | `core.waf` | Web application firewall |
| [`example_notice`](../../../plugins/example_notice/) | `example.notice` | Notice box (example plugin) |
| [`macro_http`](../../../plugins/macro_http/) | `macro.http` | HTTP macro |
| [`macro_shell`](../../../plugins/macro_shell/) | `macro.shell` | Shell command macro |
| [`mfa_email`](../../../plugins/mfa_email/) | `mfa.email` | Code by e-mail |
| [`mfa_network`](../../../plugins/mfa_network/) | `mfa.network` | Allowed networks |
| [`mfa_totp`](../../../plugins/mfa_totp/) | `mfa.totp` | Authenticator app (TOTP) |
| [`mfa_webauthn`](../../../plugins/mfa_webauthn/) | `mfa.webauthn` | Security keys and passkeys (WebAuthn) |
| [`office_collabora`](../../../plugins/office_collabora/) | `office.collabora` | Collabora Online |
| [`office_m365`](../../../plugins/office_m365/) | `office.m365` | Microsoft 365 for the web |
| [`office_onlyoffice`](../../../plugins/office_onlyoffice/) | `office.onlyoffice` | OnlyOffice Docs |
| [`search_external`](../../../plugins/search_external/) | `search.external` | External search engine |
| [`security_crowdsec`](../../../plugins/security_crowdsec/) | `security.crowdsec` | CrowdSec |
| [`signature_passkey`](../../../plugins/signature_passkey/) | `signature.passkey` | Signature with passkey |
| [`signature_smime`](../../../plugins/signature_smime/) | `signature.smime` | S/MIME; revocation of the certificates in [`revocation.go`](../../../plugins/signature_smime/revocation.go) |
| [`theme_cms`](../../../plugins/theme_cms/) | `theme.cms` | CMS / website template |
| [`theme_cms_modern`](../../../plugins/theme_cms_modern/) | `theme.cms.modern` | Website template – modern |
| [`theme_wiki`](../../../plugins/theme_wiki/) | `theme.wiki` | Wiki template |
| [`workflow_process`](../../../plugins/workflow_process/) | `workflow.process` | Workflow |

### Parts of a plugin

- `plugin.go`: the Go side; `Setup` registers routes, element types, blocks, jobs and hooks with the `Host`.
- `plugin.json`: the manifest (id, name, permissions, settings, limits, dependencies).
- `actions.yaml` (with `actions.go`, which embeds it): the plugin's entries of the action register.
- `locales/`: texts in German and English; `migrations/`: the plugin's own tables; `web/index.ts`: its part of the interface.
- [`plugins/all/zz_generated.go`](../../../plugins/all/zz_generated.go) imports all plugins; it is generated by `go run ./tools/genplugins`.

## Frontend (`web/`)

- [`web/src/main.ts`](../../../web/src/main.ts): start of the interface and the list of all pages (`route('/…', view)`). Search here for an address to find its view.
- `web/src/views/`: one file per page or group of pages (for example [`web/src/views/admin.ts`](../../../web/src/views/admin.ts); [`web/src/views/adminWebsite.ts`](../../../web/src/views/adminWebsite.ts) is *Administration → Content → Website*; [`web/src/views/categoryRetention.ts`](../../../web/src/views/categoryRetention.ts) is the tab *Retention* of the category settings; [`web/src/views/categoryPanels.ts`](../../../web/src/views/categoryPanels.ts) holds the tabs *Appearance and content*, *Export and import* and *Insights* of every category; [`web/src/views/adminDashboard.ts`](../../../web/src/views/adminDashboard.ts) is *Administration → Appearance → Dashboard*: default and required tiles, offered tiles, the dashboard as the start page; [`web/src/views/adminContent.ts`](../../../web/src/views/adminContent.ts) is *Administration → Content → Elements* with the tabs *By type* and *All elements* and the arrangement of each element type). [`web/src/views/content.ts`](../../../web/src/views/content.ts) shows an element page and the page of a category (`categoryView`: the parts of the category at the positions of a page, its title from the first default element in the content); [`web/src/views/category.ts`](../../../web/src/views/category.ts) holds the views of the pages of a category (also used by the elements of `content.category`), the default elements of a category and the parts of its page (title, path, management, watching, feed, page actions).
- `web/src/core/`: the basis: [`web/src/core/api.ts`](../../../web/src/core/api.ts) (all calls of the API), [`web/src/core/dom.ts`](../../../web/src/core/dom.ts) (building elements safely), [`web/src/core/router.ts`](../../../web/src/core/router.ts), [`web/src/core/carryover.ts`](../../../web/src/core/carryover.ts) (typed input stays when the page is drawn anew), [`web/src/core/i18n.ts`](../../../web/src/core/i18n.ts), [`web/src/core/state.ts`](../../../web/src/core/state.ts).
- `web/src/components/`: reusable parts, for example [`web/src/components/ui.ts`](../../../web/src/components/ui.ts) (fields, buttons, dialogs), [`web/src/components/person.ts`](../../../web/src/components/person.ts) (the menu on names), [`web/src/components/bell.ts`](../../../web/src/components/bell.ts) (notifications), [`web/src/components/datepicker.ts`](../../../web/src/components/datepicker.ts) (the date picker beside every date field; its arithmetic in [`web/src/core/calendarmath.ts`](../../../web/src/core/calendarmath.ts)), [`web/src/components/choicelist.ts`](../../../web/src/components/choicelist.ts) (choosing several entries: checkboxes or a list with a filter and keys; people searched after 2 letters), [`web/src/components/subjects.ts`](../../../web/src/components/subjects.ts) (the pickers for people, groups and roles built on it), [`web/src/components/templateSchema.ts`](../../../web/src/components/templateSchema.ts) (the schematic of a template for a device; the devices, the description of the rows, the rows of the pages inside the content and the reading of media queries in [`web/src/core/templateSchema.ts`](../../../web/src/core/templateSchema.ts); the layout of an element page of rows and areas, the layout of the core and the values for its CSS in [`web/src/core/pageLayout.ts`](../../../web/src/core/pageLayout.ts), built by `elementLayout` in [`web/src/views/content.ts`](../../../web/src/views/content.ts)); the placement editor shows the positions as buttons in it ([`web/src/components/placement.ts`](../../../web/src/components/placement.ts)). The page *Administration → Templates* with its two views (the overview for all templates, the edit view of one template with `?edit=ID`; plugins add tabs to one of them with `scope`) is [`web/src/views/adminTemplates.ts`](../../../web/src/views/adminTemplates.ts), its tab of settings with the live preview [`web/src/views/templateSettings.ts`](../../../web/src/views/templateSettings.ts) (the CSS variables of the settings: [`web/src/core/templateLook.ts`](../../../web/src/core/templateLook.ts), images: [`web/src/core/templateImages.ts`](../../../web/src/core/templateImages.ts), the settings of templates of data: their description and check in [`plugins/core_template/settings.go`](../../../plugins/core_template/settings.go), the values as tokens in the browser in [`plugins/core_template/web/settings.ts`](../../../plugins/core_template/web/settings.ts)); the template designer adds its tabs and the schematic of templates of data ([`plugins/core_template/web/schema.ts`](../../../plugins/core_template/web/schema.ts)).
- `web/src/editor/`: the text editor ([`web/src/editor/editor.ts`](../../../web/src/editor/editor.ts)), blocks in the editor, live editing; `web/src/styles/`: CSS.
- [`web/src/coreplugin.ts`](../../../web/src/coreplugin.ts): what plugins may use (`@ewiki/coreplugin`); [`web/build.mjs`](../../../web/build.mjs) bundles the core and every `plugins/*/web/index.ts`.

## Database

- The schema of the core: [`internal/db/migrations/0001_schema.sql`](../../../internal/db/migrations/0001_schema.sql); accounts shared by several sites in `internal/db/migrations/identity/` and `shared/`. Tables of a plugin: `plugins/<dir>/migrations/`.
- [`internal/db/db.go`](../../../internal/db/db.go) applies migrations at the start and refuses to start on a database of an older development version (CLAUDE.md, section 4).

## Texts, translations and the action register

- Texts of the interface: `internal/i18n/locales/de.json` and `en.json`, of each plugin in `plugins/<dir>/locales/`; error messages of the server in `internal/apperr/locales/`. `TestLocaleParity` finds missing ones.
- The action register: [`internal/actions/actions.go`](../../../internal/actions/actions.go) reads `internal/actions/core/*.yaml` (one file per area) and the `actions.yaml` of every plugin. The examples there run as tests ([`internal/server/examples_test.go`](../../../internal/server/examples_test.go)).

## Tests

- Go tests stand next to the code. The tests of the API run against a real PostgreSQL: [`internal/server/integration_test.go`](../../../internal/server/integration_test.go) (`setup`, the client), one file per topic (`internal/server/<topic>_test.go`, for example `workflow_test.go`, `mail_test.go`). Shared helpers: [`internal/server/helpers_test.go`](../../../internal/server/helpers_test.go).
- Browser tests: [`web/tests/e2e.test.mjs`](../../../web/tests/e2e.test.mjs) (whole flows with axe), [`web/tests/a11y-quick.mjs`](../../../web/tests/a11y-quick.mjs) (quick accessibility check); unit tests of the frontend in `web/tests/unit/`.
- Traps: [`tools/traps/traps.go`](../../../tools/traps/traps.go) lists faults built in on purpose; each one must make the named test fail. Tests against real systems (sign-in, search, office, CrowdSec) are in `tests/`; the overall check from outside in `tests/qa/`.

## Tools, scripts and installation

- `tools/`: [`tools/docscheck/`](../../../tools/docscheck/) (documentation), [`tools/traps/`](../../../tools/traps/) (traps), [`tools/genplugins/`](../../../tools/genplugins/) (plugin list), [`tools/notices/`](../../../tools/notices/) (licenses), [`tools/uicoverage/`](../../../tools/uicoverage/) (every action used by the interface), [`tools/testshard/`](../../../tools/testshard/) (splitting the tests in the CI).
- `scripts/`: [`scripts/build.sh`](../../../scripts/build.sh) (build), [`scripts/precheck.sh`](../../../scripts/precheck.sh) (all checks before a pull request), [`scripts/update-docker.sh`](../../../scripts/update-docker.sh) (updates of a Docker installation), [`scripts/image-scan.sh`](../../../scripts/image-scan.sh) (vulnerabilities with a fix in Docker images, used by `.github/workflows/image-watch.yml`) and the Docker tests `scripts/test-docker-*.sh`.
- Installation with Docker: [`docker-setup.sh`](../../../docker-setup.sh), [`docker-compose.yml`](../../../docker-compose.yml), files for the containers in `docker/`; the stable SDK for plugins as their own process: [`sdk/`](../../../sdk/) – the contract in `sdk/proto/ewiki/plugin/v1` with its generated Go code (written by [`sdk/tools/protogen`](../../../sdk/tools/protogen/main.go) without protoc, checked by `-check` in CI), the Go side of a plugin in [`sdk/plugin`](../../../sdk/plugin/plugin.go) (`plugin.Serve`: start message, handshake, session), the reading and checking of a plugin's manifest in [`sdk/manifest`](../../../sdk/manifest/manifest.go) (namespace, paths of actions, grants, schemas), the package format `.ewp` in [`sdk/pkg`](../../../sdk/pkg/pkg.go) (reading with limits and sums; packing reproducibly in `write.go`; signatures, endorsements of partners and levels of trust in `sign.go`; the revocation list in `revoke.go`) with the tool [`sdk/cmd/ewiki-plugin`](../../../sdk/cmd/ewiki-plugin/main.go) (`pack`, `check`, `keygen`, `sign`, `endorse`, `revoke`), the smallest example plugin in [`sdk/examples/hello`](../../../sdk/examples/hello/main.go) one with its own database and migrations in [`sdk/examples/notes`](../../../sdk/examples/notes/main.go) and one that is installed from a package in [`sdk/examples/package`](../../../sdk/examples/package/main.go).
