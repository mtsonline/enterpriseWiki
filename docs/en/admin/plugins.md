# Managing plugins

Almost everything in the wiki is a plugin: element types (e.g. pages), sign-in methods, menus, templates, admin pages. Plugins are **compiled together with the core**. That makes them fast and type-safe, and there are no runtime dependencies.

| Action | Effect | Rebuild needed? |
|---|---|---|
| enable / disable | at once (API routes, element types, parts of the interface) | no |
| install / update | the source code is copied to the plugin folder, the wiki rebuilds itself and then restarts automatically | yes (automatic) |
| remove | the source code is moved to `.backup/` in the plugin folder, the data stays in the database; rebuild and restart automatic | yes (automatic) |
| copy into the plugin folder | detected and built after about 20 seconds without further changes; active after **Restart** (or automatically with `plugins.auto_restart_on_drop: true`) | yes (automatic) |

Plugin folder: with the source installation `plugins/`, in the Docker Full image `./data/wiki/plugins` (in the container `/data/plugins`).

## In the interface

*Administration → Plugins*:

- list of all plugins with version, kind, dependencies (*Builds on*) and status (active / disabled / inactive because a base plugin is missing / required),
- **Enable/Disable**: a plugin that other active plugins build on must be disabled last. Required plugins (`auth.local`) cannot be disabled,
- **Install** from
  - GitHub: `github.com/owner/repo` (optional tag/branch),
  - any Git URL (`https://…`, `git@…`),
  - a catalogue ID (see below) or
  - a directory on the server,
- **Pending changes** shows what becomes active after the next rebuild,
- after installing, updating or removing, the wiki rebuilds in the background and then restarts automatically; the page reloads itself as soon as the wiki answers again. A failed build leaves the running version unchanged (log under *Build log*),
- **Rebuild now** starts a build by hand, **Restart** switches to the new build without cancelling running requests (in a cluster one node after another),
- **Restart automatically after dropped plugins** (`plugins.auto_restart_on_drop`): otherwise a build from the plugin folder waits for **Restart**, so the wiki does not restart in the middle of copying.

Building requires one of the following variants:

| Variant | Install plugins | Built … |
|---|---|---|
| source installation (`scripts/install.sh`) | yes | in the source tree, the program is replaced |
| Docker **Full image** (`ghcr.io/mtsonline/enterprisewiki:full`, `EWIKI_IMAGE_TAG=full`) | yes | in `./data/wiki/build`, result in `./data/wiki/bin/ewiki-<id>` |
| own image (`docker-compose.build.yml`, target `full`) | yes | as with the Full image; plugins in `plugins/` are already built in |
| Docker **Lite image** (`:latest`, default) | no (note in the interface) | – only enable and disable |

### Docker Full image in detail

- The image additionally contains the source code of the core, Go, Node.js and all Go modules and npm packages of the core. It has no npm and no TypeScript type checker: building does not need them, and both bring components of their own with known vulnerabilities. Plugins without further dependencies are therefore built **without internet** too; if a plugin needs further Go modules, they are downloaded during the build.
- Everything that changes is in the data folder and survives updates and newly created containers: `plugins/` (additional plugins), `build/cache/` (build cache), `bin/` (built programs, the last three are kept).
- **On start** the program of the image looks for a built program that fits the core version, architecture and plugin sources and hands over to it. If there is none (first start, new image), it builds first; the first time this takes a few minutes, afterwards much less thanks to the cache. Meanwhile the wiki shows a page "The wiki is being updated" (HTTP 503). If the build fails, the wiki starts without the additional plugins, and *Administration → Plugins* shows the log.
- A plugin with the same ID as a bundled one replaces it (newer version). Bundled plugins can only be disabled, not removed.
- Builds run as the user from `.env`, not as root.
- **Cluster**: all nodes share the data folder. Only one node builds at a time (file lock in `bin/`), the others wait and take over the result. Nodes restart one after another; the next one only when the previous one accepts requests again (coordinated through the database), so the wiki stays reachable.

## Origin of core plugins

The plugins on this page are **core plugins**: they are compiled with the wiki, run inside the wiki process and have the same rights as the wiki itself. That is why the wiki shows a warning before every installation and checks where the code comes from. The check looks only at the source, never at what the plugin says about itself.

| Origin | From | Installing |
|---|---|---|
| **Official** | shipped with the wiki (later also with a verified signature of the project) | with a warning |
| **Organisation** | from a source an instance administrator entered as trusted beforehand | with a warning |
| **External** | any other source, for example an unknown GitHub repository | with a warning **and** a checkbox that must be ticked; again on every update |
| **Unknown** | a folder copied into the plugin folder by hand | treated like *External* |

**SDK plugins are not affected.** They run as a separate, isolated process and reach the wiki only through the SDK.

### Trusted sources

*Administration → Plugins → Trusted sources* (instance administrators only):

- An entry is an address (`https://…` or `ssh://…`, also `git@host:path`) or a directory on the server. It covers the address and everything below it, only at path boundaries: `https://git.example.com/team` covers `https://git.example.com/team/kanban`, but not `https://git.example.com/team-other/kanban`.
- A whole server without a path is not accepted. Addresses with a password, a query (`?`), `..`, empty path segments (`//`), `%` encoding, `\`, control characters or `http://` are refused, so the wiki checks exactly the address git fetches. Upper and lower case of the server, `.git` at the end, the default port and a user name before the server do not matter.
- **Allow external sources** (`plugins.allow_external`, default: on): switched off, only official core plugins and those from trusted sources can be installed.
- Adding a source and allowing external sources again needs a **sign-in within the last 15 minutes** in the browser, or the command line on the server; API keys cannot do it. Removing and switching off is always possible.
- Core plugins already installed stay installed when their source is removed.

The plugin list shows the level, the source and the commit in the *Origin* column. For this the wiki writes the file `.ewiki-origin.json` into the folder of every plugin it installs. A file of that name in the sources of a plugin is removed when installing.

The settings are stored in the database; as fixed values in `config.yaml`:

```yaml
plugins:
  allow_external: true
  trusted_sources:
    - prefix: https://git.example.com/wiki-plugins
      note: Plugins of our team
    - prefix: /srv/ewiki-plugins
```

### Access data for private sources

Plugins from private repositories (for example Pro plugins or the organisation's own plugins) need access data. *Administration → Plugins → Access data for plugin sources* (instance administrators only):

- An entry covers all repositories below an **https address**, e.g. `https://github.com/acme` or `https://git.example.com/team`, at path boundaries as for trusted sources. When several entries match, the longest wins. Nothing is sent without `https://`.
- **Token:** preferably a read-only token for the repositories needed only (on GitHub a "fine-grained token" with *Contents: Read-only*). The user name is `x-access-token` when not given, as GitHub expects for tokens.
- The wiki uses the access data when **installing**, **updating** and **checking for updates**. Git gets them through the environment only, never in the command line or the address; redirects are not followed, so the token does not go to another server. Error messages show it blanked out.
- The token is **never shown again** after saving, neither in the API nor in the audit log (which records the address only). To change it, save a new entry with the same address.
- Saving needs a **sign-in within the last 15 minutes** or the command line on the server. Removing is always possible.
- On the command line, without the token in the shell history: `printf '{"prefix":"https://github.com/acme","token":"%s"}' "$TOKEN" | ewiki plugin credentials set --json -`; `ewiki plugin credentials list`, `ewiki plugin credentials remove --prefix …`.

The access data are stored in the database, the token sealed by the vault like other secrets. As fixed values in `config.yaml` (a reference to an environment variable is possible here only, not through the interface or the API):

```yaml
plugins:
  credentials:
    - prefix: https://github.com/acme
      token: ${ACME_PLUGIN_TOKEN}
      note: Pro plugins
```

## SDK plugins in the development mode

SDK plugins run as their own process next to the wiki and use only the stable SDK (`sdk/`). Installing signed packages comes later. Until then the development mode lets you run an SDK plugin you build yourself. It is set only in `config.yaml`, never in the interface:

```yaml
plugins:
  sdk_dev:
    - program: /opt/ewiki-dev/hello            # the plugin's program (absolute path)
      manifest: /opt/ewiki-dev/plugin.yaml     # its manifest (absolute path)
      net: [api.example.com]                   # confirmed targets; only those the manifest asks for (net:…)
      allow_internal: false                    # true: the plugin may also reach internal addresses
```

What the wiki does:

- **Checks the manifest** when it starts. It refuses unknown fields, names outside the plugin's namespace, paths that leave the plugin's part of the API, and targets in `net` that the manifest does not ask for. A plugin that does not pass is not started; the administration shows the reason.
- **Starts the plugin as its own process**, confined by Linux Landlock and a seccomp filter. Landlock lets the plugin read and write only in its own directory (`sdk-plugins/<plugin-id>` below `storage.path`). The plugin's sockets lie there too. Linux allows at most 107 characters for the path of a socket; with a long `storage.path` and a long plugin ID the wiki therefore does not start the plugin and names the reason. Choose a shorter path then. The seccomp filter works on every kernel: the plugin can open only Unix sockets (no TCP, no UDP), send signals only to itself, and use neither ptrace nor io_uring. Newer kernels add the same locks in Landlock (TCP from Linux 6.7, signals from Linux 6.12); the administration shows the Landlock version. Every plugin starts with fixed limits it cannot raise: memory (`core.plugins.sdk_memory_mb`), the size of one file (`core.plugins.sdk_file_mb`) and open files (`core.plugins.sdk_open_files`; expert settings, applied from the next start of the plugin); it never writes core dumps. **Limits without the runner:** the plugin runs as the same Linux user as the wiki. Landlock locks Unix sockets with a path outside its directory only from ABI 9; on an older kernel it can connect to sockets that this user may use. So do not let the wiki's user reach the PostgreSQL socket with `peer` sign-in or the Docker socket; in the shipped Docker Compose, PostgreSQL runs in a container of its own and neither socket is there. CPU share and the number of processes per plugin are not limited yet. The runner (below) starts plugins as a user of their own. Without Landlock in the kernel, the wiki does not start the plugin. Only on a server whose kernel has no Landlock, `plugins.sandbox: off` in `config.yaml` lets plugins run unconfined; the administration then shows the sandbox as off. The default is `landlock`.
- **Lets it reach other servers only through its proxy**, at the confirmed targets. Internal addresses are refused unless `allow_internal` is set.
- **Own database:** a plugin whose manifest says `database: true` gets a PostgreSQL database of its own on the wiki's server. On the plugin's first start the wiki makes three things of the same name (`ewp_` and a random number): a database, a role and in it a schema that belongs to the role. The table `sdk_plugin_db` records them, the role's password is kept like all secrets. A database of its own is needed because PostgreSQL shares some things within a database without any check of rights: notifications (LISTEN/NOTIFY) and advisory locks. In the wiki's database, a plugin could send false events to all nodes or hold locks of the wiki. The role may log in, connect only to its own database and owns its schema there, nothing else: no superuser, no new roles or databases, no replication, member of no other role. The wiki checks this at every start; a role with more rights keeps the plugin from starting. Before every start the wiki runs the plugin's new migrations (in the development mode the files `migrations/NNNN_name.sql` next to `plugin.yaml`), with the plugin's role, each in a transaction of its own, forward only. A migration that fails, that was changed after it was applied, or that the plugin no longer has (an older version of the plugin) switches the plugin off; the administration shows the reason. The plugin reaches its database only through a socket in its directory. Behind it, the wiki signs in with the role itself; the plugin sees no password of the database, and whatever user or database it names does not matter. Limits the plugin cannot change, not even with `SET` (expert settings, applied from the next start): connections at the same time (`core.plugins.sdk_db_connections`), the time of a query (`core.plugins.sdk_db_query_seconds`; the wiki cancels a longer one) and of an open transaction without a query (`core.plugins.sdk_db_idle_tx_seconds`; then the wiki ends the connection and the database rolls back), and the size of the temporary files of one session (`core.plugins.sdk_db_temp_mb`, as the role's `temp_file_limit`; the wiki sets it only if its database user is superuser or has `SET` on that parameter: `GRANT SET ON PARAMETER temp_file_limit TO ewiki`; otherwise the log says so). **Requirement:** the wiki's database user may create roles and databases (`CREATEROLE` and `CREATEDB`, or it is the superuser of the database server, as in the shipped Docker Compose). For your own installation: `sudo -u postgres psql -c 'ALTER ROLE ewiki CREATEROLE CREATEDB'`. From PostgreSQL 16, with `CREATEROLE` it manages only roles it made itself. Without a right the plugin does not start and says why. This holds for every way a plugin is added; the database is made at its first start. **Backup and moving:** the backup before updates (`scripts/update.sh`, `scripts/update-docker.sh`) also backs up the plugins' databases, each into a file of its own (`…<time>.ewp_….dump`). Roles, however, belong to the whole database server and are not part of a database's backup. To move to another server, back them up with `pg_dumpall --roles-only` and restore them before the databases. If a role is missing all the same, the wiki makes it again with the stored password. If the schema then belongs to another user (restored with `--no-owner`), the plugin does not start until you give it back to the role. If the database of a plugin that ran before is missing, the wiki does **not** make it anew empty; the plugin does not start until the backup is restored. When the plugin is removed, its database, role and data stay. **Limits today:** PostgreSQL does not limit the space of a database. A backup before a plugin's migrations comes with the backup before the core's migrations.
- **Outbox:** what a change of the plugin should bring about in the wiki, the plugin writes into its outbox in the same transaction (schema `ewiki_outbox` of its database, made by the wiki with an owner role `ewo_…` of its own that cannot sign in). The plugin writes only through functions that check kind, size, namespace and amount; it can neither read nor change the tables. The wiki takes over every entry exactly once, also after a crash (table `sdk_outbox_done` in the wiki's database), and checks it again itself. There are three kinds: entries in the audit log (grant `audit.write`), notifications (grant `notify.send`) and e-mails (grant `mail.send`). All show the account `plugin:<plugin-id>`, never a person. Notifications exist only in the kinds the manifest declares; people switch their e-mails on and off in their profile. They reach only active accounts, about an object of the wiki only people who may see it, and at most `core.plugins.sdk_notify_recipients` people per entry. E-mails go through the wiki's queue, one message per recipient, to at most `core.plugins.sdk_mail_recipients` recipients, to people and groups of the wiki. Three switches in the plugin's settings allow more, each on its own and off by default: *Also to addresses of no person of the wiki*, *HTML in e-mails* (the wiki cleans it) and *Attachments in e-mails*. Saving needs a sign-in in the last 15 minutes and goes into the audit log; a running plugin gets the change at once. Command line: `ewiki plugin sdk options PLUGIN [--mail-external on|off] [--mail-html on|off] [--mail-attachments on|off]`. In the development mode you confirm grants with `grants` (`plugins.sdk_dev: [{program: …, manifest: …, grants: [audit.write]}]`). A grant the plugin asks for but that is not confirmed, it does not have: the function refuses the entry. A confirmed grant the manifest does not ask for is an error of the configuration; the plugin does not start. Limits (expert settings, from the next start): size of an entry (`core.plugins.sdk_outbox_kb`), waiting entries (`core.plugins.sdk_outbox_open`), new entries per minute (`core.plugins.sdk_outbox_per_minute`) and attempts (`core.plugins.sdk_outbox_attempts`). After the attempts, or when the grant is no longer confirmed, an entry is **failed**. It is not lost: the panel shows waiting and failed entries under *Outbox*, with their content and last error; *Try again* makes a failed entry wait again, *Discard* deletes it (only after a sign-in in the last 15 minutes). Both go into the audit log, a discard with the entry's content. Command line: `ewiki plugin sdk outbox list PLUGIN [--state open|failed]`, `ewiki plugin sdk outbox retry|discard PLUGIN UID`. The wiki deletes entries it took over from the outbox after 7 days.
- **Events:** a plugin that subscribes to events in its manifest (`events`, so far changes of pages and categories) gets them over a stream of the host. This needs the confirmed grant `content.read`. An event holds only ids, no content. It is written in the same transaction as the change (table `sdk_events`) and stays until the plugin acknowledges it. Limits (expert settings): events a plugin may hold unacknowledged (`core.plugins.event_credit`), time to acknowledge (`core.plugins.event_ack_seconds`), deliveries until it fails (`core.plugins.event_max_attempts`) and how long events wait (`core.plugins.event_retention_days`). After that the wiki removes them and asks the plugin for a full sync until it confirms it; failed events stay. The panel shows waiting and failed events under *Events*, the age of the oldest and a full sync asked for. *Try again* delivers a failed event again, *Discard* deletes it (only after a sign-in in the last 15 minutes); both go into the audit log. Command line: `ewiki plugin sdk events list PLUGIN [--state open|failed]`, `ewiki plugin sdk events retry|discard PLUGIN EVENT`.
- **Shows it under Administration → Plugins** as a plugin of the development mode, with its state and its sandbox. `ewiki plugin sdk list` and `GET /api/v1/admin/plugins/sdk` list the configuration and its errors.
- **Forwards requests to the plugin's actions** at `/api/v1/x/<plugin-id>/<path>`, but only to actions its manifest declares. Before the plugin sees a request, the wiki checks the caller (signed in, public, or the action's permission, for exactly the identity of the request, so the limits of an API key hold) and the path, query and body against the action's schemas. Refused requests never reach the plugin. Size limits: expert settings `core.plugins.sdk_body_kb` and `core.plugins.sdk_answer_kb`.
- **Enforces the safety of the actions:** a critical action (`safety.recent_sign_in`) runs only after a browser sign-in in the last 15 minutes or from the command line on the server, never with an API key. Every call that can change something is in the audit log (`plugin.call`): every call the manifest declares as changing (`safety.changes`), and every call with a method other than GET or HEAD. An action with GET or HEAD may not change anything, because these methods have no CSRF protection. What the wiki does not enforce yet, it refuses instead of ignoring: inbound endpoints for other systems (`inbound`, category `CATEGORY_PROTOCOL`) and size limits of their own (`safety.body_limit`).
- **Lets you try the actions:** the panel has a form for each running plugin, and `ewiki plugin sdk call PLUGIN METHOD PATH [--json BODY] [--as USER]` calls an action from the command line. The command starts its own instance of the plugin for the call, with the same data.
- **Keeps the plugin's settings** like those of core plugins (`plugin_settings.<plugin-id>`, in the database). The panel offers a form built from the schema in the manifest. Before saving, the wiki checks the values against the schema and asks the plugin; secrets (names with password, secret, token, `_key`) are masked like everywhere and leave the wiki only to the plugin itself. The plugin reads its settings and is told when they change, on every node.
- **Registers the plugin's own permissions** like those of core plugins: global permissions for roles, permissions on categories for the rules of a category (with presets such as *Read*). An action with a permission on categories names the parameter that holds the category (`category_param`, a path or query parameter), or with `element:<name>` the element in it. The wiki checks the permission on exactly that category or element (the element's own rules apply there). What the person may not see is answered with 404, as everywhere; if only the permission is missing, with 403. When the plugin asks the host about a permission on a category or an element, the same check applies. A field of the body cannot name the category for SDK plugins yet; such a manifest is refused. Permissions for instance administrators exist only in the core.

**Security:** the development mode does not check a signature. Use it only for plugins you build or review yourself. Instance administrators see the plugins; nobody can add one through the interface or the API.

### The runner: plugins in a service of their own

Without further setup, the wiki starts SDK plugins from its own process, so they run as the wiki's Linux user. That is meant for development. On a server, let the **runner** start them: `ewiki plugin-runner` is a service of its own under another Linux user, without any network. It starts, ends and watches the plugins' processes, with the same sandbox (Landlock, seccomp, limits). The wiki keeps everything that concerns rights and data: the checks of every call, the start secret, the proxy, restarts.

- **Separation:** a plugin cannot read the wiki's files, its configuration or its secrets, and it cannot use the sockets of the wiki's user (such as the database's). It reaches the wiki only through the sockets of its own directory.
- **Who may talk to the runner:** only the wiki's user (the kernel reports the user at the other end of the socket), and every request carries a signature with a secret that both know from a file of their own. It must be fresh and is never accepted twice. The runner starts only programs from its programs directory, each in its own directory below its data directory, with limits within the ranges of the expert settings.
- **A plugin the wiki no longer waits for** (the wiki stopped) is ended after three minutes.
- **systemd:** `sudo ./scripts/install-plugin-runner.sh` sets it up next to an installation made with `scripts/install.sh`. It creates the user and group `ewiki-plugins` (the wiki's user joins the group), `/var/lib/ewiki-plugins/programs` and `/var/lib/ewiki-plugins/data`, the secret in `/etc/ewiki` and the service `enterprisewiki-plugins.service` (no network, `ProtectSystem=strict`, memory and task limits for all plugins together). It also enters `plugins.runner` in `config.yaml`:

```yaml
plugins:
  runner:
    socket: /run/ewiki-plugins/runner.sock
    secret_file: /etc/ewiki/plugin-runner.wiki.secret   # at least 32 bytes; never the secret itself
    data: /var/lib/ewiki-plugins/data                    # the same path for the wiki and the runner
```

  Programs of the development mode then belong in `/var/lib/ewiki-plugins/programs`.
- *Administration → Plugins* shows for each plugin whether it runs in the runner or in the wiki's process. `plugins.sandbox` of the wiki and `--sandbox` of the runner must agree; otherwise no plugin starts.
- **Docker Compose:** answer *yes* when `./docker-setup.sh` asks whether to start SDK plugins with the runner, or set `EWIKI_PLUGINS=runner` in `.env` and run it again. It adds the profile `plugins`, chooses a user id for the runner that is never the wiki's (`EWIKI_PLUGIN_RUNNER_UID`, default 10003), and creates `./data/plugins` (`programs`, `data`, `run` and the secret file). The service `plugins` uses the same image, runs as that user in the wiki's group, with `network_mode: none`, read only, without capabilities, and with limits for all plugins together (`EWIKI_PLUGINS_MEMORY`, `EWIKI_PLUGINS_PIDS`, `EWIKI_PLUGINS_CPUS`). The wiki finds it through `EWIKI_PLUGIN_RUNNER_*` in `.env`; a `plugins.runner` in `config.yaml` wins. Programs of the development mode belong in `./data/plugins/programs` (in the containers: `/plugins/programs`). The secret is readable by the group, so also by plugins where Landlock is missing; the runner still obeys only the wiki's user.
- **gVisor is deferred** (decision of 08.12.2026). Across the gVisor boundary the kernel reports no user at the other end of a socket. The check of the other side, on which the runner and the wiki rely, would be lost. gVisor comes back once there is a check of equal strength.

**Checking a package:** *Check the package of an SDK plugin* on *Administration → Plugins* reads a package (`.ewp`) as the wiki will when installing it and shows its programs, files with their SHA-256, the grants it asks for with their reasons, and its events. Nothing is stored, installed or started. Command line: `ewiki plugin sdk inspect FILE.ewp`. A package larger than `core.plugins.sdk_package_mb`, with a file larger than `core.plugins.sdk_package_file_mb` or with more than `core.plugins.sdk_package_files` files is refused. It also shows the **level**: *official* (signed by the project), *verified* (signed by a partner whose key the project confirmed, with the partner's name and until when), *organization* or *unsigned* (runs only in the development mode). A signature that does not verify, a partner's confirmation that has ended or does not cover the plugin, or a key this wiki does not trust: the package is refused with the reason.

**Packages for installation:** *Packages for installation* on *Administration → Plugins* hands in a package (`ewiki plugin sdk install FILE.ewp`, instance administrators only, main site). The wiki checks it as when checking a package: format and limits, manifest, program names, signature and level, and the licences of its bill of materials (`sbom.cdx.json`, CycloneDX). A package without a bill of materials is refused, as is one whose program contains a Go module that the bill of materials does not list (the wiki reads the modules from the program itself). Every component must be under a permitted licence (MIT, BSD, Apache-2.0, ISC, Zlib, Unlicense, CC0, 0BSD, Unicode-3.0, OFL-1.1); the plugin's own licence is named in its manifest. An unsigned package is refused unless `config.yaml` allows it with `plugins.sdk_unsigned: true`, a switch an administrator account cannot turn on. A plugin that runs in the development mode cannot be handed in at the same time. A package that passes is kept in the file storage (`<storage.path>/sdk-packages`, shared in a cluster) and **waits**: it never becomes active by itself. The list shows waiting and refused packages (`ewiki plugin sdk packages`). *Refuse* takes a reason (`ewiki plugin sdk refuse ID REASON`). A refused package stays visible for `core.plugins.sdk_package_keep_days` days (expert setting, 30 by default); then it and its file are deleted. Handing in and refusing go into the audit log.

**The folder inbox:** with access to the server you can also put a package into `<storage.path>/sdk-packages/inbox` (a file ending in `.ewp`). Every minute the wiki hands it in as if it was uploaded, with the same checks; it then waits for an instance administrator and never becomes active by itself. The list marks it *From the folder inbox*. A package taken in moves to `inbox/taken`. One that is refused moves to `inbox/refused`, with a text file next to it that gives the reason. Links are never followed, and a file that changed in the last 10 seconds waits for the next run, so a package still being copied is not taken half. Other files stay where they are.

**Installing a package:** *Install* on a waiting package shows its level and the grants and network targets it asks for, each with its reason. Grants that see all data of an area (such as `content.index` or `auth.provide`) are set apart and possible only for signed packages. Confirm each grant and target on its own: what you leave out, the plugin does not get. Installing needs a sign-in in the last 15 minutes (`ewiki plugin sdk approve ID [--grant GRANT]... [--net TARGET]... [--allow-internal]`). The wiki checks the package again (a key may have been removed or revoked while it waited), unpacks it read-only below `<storage.path>/sdk-packages/installed`, runs the migrations of its own database, starts it and waits until it runs, at most a minute. Only then is it **active**. If a step fails, the package is **failed** with the reason, and nothing stays half installed; an installation cut off by the end of the process is marked failed after ten minutes. Before every start, the wiki compares the program with its SHA-256 from the package: a program changed on disk never runs. *Switch off* stops an installed plugin and keeps its data (`ewiki plugin sdk disable ID`). *Switch on* starts it again, after the same checks and a sign-in in the last 15 minutes (`ewiki plugin sdk enable ID`). All of this goes into the audit log, and every process of the wiki follows a change at once (and checks every 30 seconds). A plugin of the development mode cannot be installed at the same time. A new version is installed as an update (below). In a cluster, every running node checks the unpacked package (the program for its architecture against its SHA-256, the manifest) and reports the result through the database. The package is switched on only when every node that reported in the last two minutes reports it ready. If a node reports an error or does not answer within `core.plugins.sdk_cluster_wait_seconds` seconds (expert setting, 120 by default), the installation fails, with the name of the node and the reason.

**Updating to a new version:** Hand in a new version of an installed plugin like any package (the interface, `ewiki plugin sdk install FILE.ewp` or the folder inbox). The list marks it as an *update of the installed version*. The wiki refuses a version older than the installed one, and the same version with another content: a changed plugin needs a new version number. *Update* shows the installed version. Grants and targets it had that the new version still asks for are checked already; new ones are marked "(new)" and need your check; what is no longer asked for is listed below and goes. If the new version brings migrations of its database, it changes stored data. Afterwards going back to the version before is possible only through the backup; you confirm this explicitly (`--data-change` on the command line). The wiki unpacks the new version, stops the version before, starts the new one and waits until it runs. Only then is it **active**; the version before is kept as the **previous version**, the one before that is **replaced** and its files deleted. If the update fails, the version before runs again. If the update had migrations, it stays switched off instead and names the reason, because the migrations may have run already: *Switch on* checks this (a version that does not know an applied migration does not start); otherwise restore the backup or install a fixed version. In a cluster, the wiki refuses an update that changes stored data for now; without migrations, every node checks the new version as when installing. If another key signed the new version than the installed one, the dialog warns clearly. Updating needs the same permissions and a sign-in in the last 15 minutes and goes into the audit log.

**Going back to the previous version:** *Go back* on an installed plugin with a previous version stops the installed version and starts the previous one again, with the grants and targets confirmed for it back then (`ewiki plugin sdk rollback ID`). The wiki checks the package of the previous version again first (keys, revocation list, the program's sum). If the previous version does not start, the installed one keeps running as before. Otherwise the previous version is **active** again and the one before is **replaced**; its files stay until `core.plugins.sdk_package_keep_days` have passed, because other nodes may still use them for a moment. Going back takes one step only. If the installed version changed stored data (migrations the previous one does not have), going back is possible only through the backup; the list says so instead of showing a button. Going back needs a sign-in in the last 15 minutes and goes into the audit log.

**Removing:** *Remove* on an installed plugin stops it and deletes its program files, also those of its previous version (`ewiki plugin sdk remove ID`). **Its data stays:** its own database and role, the files in `sdk-plugins/<plugin-id>`, the settings, outbox and inbox. Installing the plugin again takes them up. The list shows it as *Removed (data kept)* until `core.plugins.sdk_package_keep_days` have passed. Removing needs a sign-in in the last 15 minutes and goes into the audit log. Deleting the data follows as a step of its own.

**Keys for plugin packages:** a package signed with a key of your organization has the level *organization*. The section *Keys for plugin packages* on *Administration → Plugins* lists these keys (instance administrators only; `ewiki plugin sdk keys`). To trust a key, enter a name and the content of the `.pub` file made with `ewiki-plugin keygen`. That is a request of the action *Trust or remove a key for plugin packages* (`core.plugins.sdk.keys`), like a change of a trust list: you confirm it with a signature, and it holds once the approvals of its policy are in (*Administration → Security → Keys and certificates*). Removing a key works the same way. Only instance administrators on the main site can ask; the keys hold for all sites. Every change goes into the key log, and the keys appear in the inventory. Command line: `ewiki keys request --json '{"action": "core.plugins.sdk.keys", "params": {"add": "<key>", "name": "Build team"}}'`, removing with `"params": {"remove": "<key id>"}`; the request is then confirmed and approved like every request.

**Revocation list of the project:** With a signed list the project withdraws trust from single versions of a plugin, whole plugins or keys (of a partner or an organization). The section *Revocation list of the project* under *Administration → Plugins* shows the list the wiki has and takes a newer one as a file (`ewiki plugin sdk revocations import FILE`, shown with `ewiki plugin sdk revocations`). The wiki checks the signature with the key of the project and takes only a list with a higher number; it never goes back to an older one. It switches installed plugins on the list off at once, on every node; their data stays. It refuses switching on, handing in, installing, updating and going back for what is revoked, with the reason. Only instance administrators on the main site; every list taken goes into the audit log (`plugin.sdk.revocations`). Fetching the list automatically comes with the release process; until then you take it as a file. As long as the program contains no key of the project yet (before the first release), the wiki takes no list.

### Protection of SDK plugins: what is covered and what is not

An SDK plugin is foreign code. The wiki treats it as if it could be malicious. The layers work independently of each other; if one fails, the others hold.

**Layers (with the runner, as in the shipped Docker Compose):**

| Layer | What it does |
|---|---|
| A process of its own | The plugin shares no memory with the wiki. If it crashes or hangs, the wiki restarts it; after too many crashes it switches the plugin off. |
| A Linux user of its own (runner) | The plugin cannot read any file of the wiki: no configuration, no secrets, no key files, no uploaded files. |
| Landlock | Reading and writing only in its own directory. On top come the system's programs and libraries (`/usr`, `/bin`, `/lib`, read and execute only), certificates and time zone in `/etc` (read only) and `/dev/null`, `/dev/zero`, `/dev/random`, `/dev/urandom`. No `/proc` of other processes, no `/home`, no `/var`. From Landlock ABI 4 also no TCP, from ABI 6 no signals and no abstract Unix sockets outside the sandbox, from ABI 9 Unix sockets with a path only in its own directory. |
| seccomp filter (every kernel) | Sockets only as Unix sockets: no TCP, no UDP, no raw sockets, no netlink. Signals only to itself. Also blocked: `ptrace`, `process_vm_readv`/`writev`, `pidfd_getfd`, `pidfd_send_signal` and `io_uring`. amd64 and arm64 only; on other architectures no plugin starts. A call through the 32-bit x32 interface ends the process. |
| Limits (expert settings) | Memory, size of one file and open files per plugin, no core dumps. The plugin cannot raise them. |
| Network only through the wiki | The plugin reaches other servers only through the wiki's proxy, only at targets the manifest asks for and the administrator confirmed. The wiki resolves names itself; internal addresses are blocked, also through DNS tricks, unless `allow_internal` is set. The proxy adds the credentials of connections; the plugin never sees them. |
| Database only through the wiki | If the plugin has its own database, that is a PostgreSQL database of its own, separate from the wiki's and from other plugins', with a role without further rights. The plugin reaches it only through a socket of the wiki and sees no password of the database. The wiki limits query time, open transactions, connections and temporary files. |
| Consequences only through the outbox | What follows in the wiki from a change of the plugin (audit entries, notifications, e-mails), the plugin writes only into the outbox of its database, through checked functions and only with a confirmed grant. The wiki checks every entry again when taking it over and takes it over exactly once, under the plugin's account. |
| Every call checked | Requests reach the plugin only for actions from the manifest, after sign-in, permission and input are checked. When the plugin calls the wiki back, the rights of the request's person apply, never more; the plugin account has no administrator rights. Every change is audited. |
| Sockets with a check of the other side | The kernel reports which process or user is at the other end (SO_PEERCRED). On top come the start secret, the session and tokens per run. Only the wiki's user controls the runner, with a fresh signature valid once. |
| The runner's container | `network_mode: none` (no network in the container), read-only file system, no capabilities, `no-new-privileges`, limits for memory, processes and CPU of all plugins together (`EWIKI_PLUGINS_MEMORY`, `EWIKI_PLUGINS_PIDS`, `EWIKI_PLUGINS_CPUS`). With systemd likewise `PrivateNetwork`, `RestrictAddressFamilies=AF_UNIX`, `ProtectSystem=strict`, `NoNewPrivileges`, `MemoryMax`, `TasksMax`. |

The CI checks this with a test plugin that tries each of these escapes (`tests/plugins/probe`, `scripts/test-docker-runner.sh`): reading the wiki's files and secret, TCP to the database and the internet, UDP, controlling the runner, sending it signals. All of it must fail.

**Not covered, on purpose:**

- **Holes in the Linux kernel.** The seccomp filter blocks dangerous calls specifically but allows the others. A hole in an allowed system call can bypass the sandbox. A kernel in user space such as gVisor (deferred, see above) or a virtual machine would help against that. Keep the kernel up to date; plugins you do not trust at all belong on a server of their own.
- **Plugins of the same runner among each other.** They run as the same user. Landlock separates their files, and signals are limited to their own process. On kernels before Landlock ABI 9, however, a plugin can connect to another plugin's sockets. There only the start secret, the session and the tokens protect, which the other plugin never gives away. Plugins you do not trust equally belong in runners of their own.
- **Use by single plugins.** CPU share, number of processes and disk space are limited only for all plugins of a runner together, not per plugin. The size of one file is limited, not their number. So a plugin can slow the others down or fill the space of its directory. The database does not limit a plugin's space.
- **Side channels** such as measuring times or cache effects between processes on the same CPU.
- **What the plugin rightfully gets.** What the wiki gives it, it can pass on: to the confirmed targets, and in its answers to the person it works for. That covers settings including secrets, data from calls back with the person's rights, and its own data. So confirm network targets and grants only if you trust the plugin with them.
- **Without the runner** the plugin runs as the wiki's user. Landlock and seccomp still apply, but on kernels before Landlock ABI 9 it can connect to Unix sockets of that user (see above). The runner is meant for operation; without it, only for development.
- **The development mode** checks no signature. Signed packages with trust levels follow.

## Catalogue (1-click installation)

Plugins listed in the catalogue (`plugins.catalog`, in the database or as fixed values in `config.yaml`) appear under *Catalogue* with an install button:

```yaml
plugins:
  catalog:
    - id: acme.kanban
      name: Kanban board
      repo: github.com/acme/ewiki-kanban
      ref: v1.2.0
      description: Agile board as an element type
```

## Command line

```bash
ewiki plugin list
ewiki plugin install github.com/acme/ewiki-kanban --ref v1.2.0 --build
ewiki plugin install ./my-plugin
ewiki plugin enable acme.kanban
ewiki plugin disable acme.kanban
ewiki plugin remove acme.kanban --build
ewiki plugin build              # rebuild, then: systemctl restart enterprisewiki

# origin
ewiki plugin install github.com/other/plugin --accept-external   # external source: confirm the warning
ewiki plugin sources list
ewiki plugin sources add https://git.example.com/wiki-plugins --note "our team"
ewiki plugin sources remove https://git.example.com/wiki-plugins
ewiki plugin sources check github.com/acme/ewiki-kanban
ewiki plugin sources external forbid   # or: allow
```

Without `--accept-external` an installation from an external source stops with the warning.

## Updates

*Administration → Updates* compares the installed versions with the newest GitHub release (or, without releases, the highest version tag) of the core and of all plugins that name a `repo` in `plugin.json` or are in the catalogue. The result is cached for one hour; *Check for updates* checks at once.

- **Plugins:** *Update* downloads the release, keeps the old version under `plugins/.backup` and rebuilds the wiki. Then restart under *Plugins*. With the CLI: `ewiki plugin updates`, `ewiki plugin update ID --build`.
- **Core:** is updated on the server with `scripts/update.sh` (or the update timer), with backup and automatic rollback; the interface only shows that an update is available.

Private repositories: see [Access data for private sources](#access-data-for-private-sources). For GitHub Enterprise see `plugins.updates` in [configuration.md](configuration.md).

## Templates and positions

All template plugins are "active", that is available. **Exactly one is used**: the one chosen under *Administration → Settings → Template* (`ui.template`). On the plugin page it is marked as *Template in use*; for the others *Use as template* switches directly.

Every template offers positions where menus (`core.menu`), blocks (`core.blocks`, elements of the type *Block*) and widgets of other plugins appear:

| Position | Wiki (`theme.wiki`) | Website (`theme.cms`) |
|---|---|---|
| `top-bar` | bar above the header (e.g. notices) | left in the dark bar at the very top |
| `header-tools` | search, language, edit, user | right in the bar at the very top |
| `header-nav` | navigation in the header | next to the main navigation |
| `cms-nav` | – | main navigation (automatic: top categories) |
| `hero` | – | full width below the header (banner) |
| `sidebar` | sidebar with page tree | area below the content |
| `sidebar-bottom` | sidebar below the page tree | – |
| `content-top`, `content-bottom` | above or below the content of every page | above or below the content of every page |
| `footer-1` … `footer-4` | – | columns in the footer |
| `footer` | footer | bottom line of the footer |

With the wiki template (`theme.wiki`) the sidebar can be hidden on all screen sizes with the button in the header; the state is remembered in the browser.

### Settings of the templates

Every template offers its settings under *Administration → Templates → Edit → Settings*, each template with its own values: the wiki template (`theme.wiki`) its colours in the light and the dark scheme (also the colour of the headings in the content; without a choice of its own they have the colour of the text), the fonts of text and headings, the logo, the logo on a dark background, the mark and the mark on a dark background (narrow screens), the height of the logo and the width of the sidebar. Each field shows the default the template brings; *Reset* returns to it. Logos and images are uploaded PNG, WebP or JPEG files (no SVG). Templates with dark colours also offer the **colour scheme by default** (as the device is set, light or dark); a choice of a person always wins.

Templates of data (see below) offer the values of their design: every colour of the light and, if they have them, the dark scheme (also the colour of headings), the fonts, the size of the headings (normal like the wiki or large like the website), the size of the text, the corners, the content width and the logo, with the values of the design as the defaults. They also offer the mark for narrow screens and, with dark colours, the logo and the mark on dark colours. The server checks the design with these values like a saved design: every pair of colours needs its contrast and every row its room. A value that breaks this is refused, and the form says why at once. A copy of a template of data takes the values of its original as the values of its design, and keeps the mark and the logos on dark colours as its own settings. A template deleted for good loses its settings.

### Setting up the website templates

*Administration → Templates → Edit → Settings*, for each of the two website templates on its own (`theme.cms` and `theme.cms.modern`; stored in `template_settings` in the database, API `PUT /api/v1/admin/templates/{id}/settings`, CLI `ewiki templates settings set`). The server checks every value against the list the template declares. Without a change each setting has the default the template brings; *Reset* returns to it.

| Setting | Meaning |
|---|---|
| `logo`, `logo_light`, `logo_height` | logo (uploaded image) and light variant for the transparent header above the start image; height in pixels; in the dark scheme the header always shows the light variant (without one, the normal logo) |
| `primary_color`, `primary_color_dark` | main colour (links, buttons, active navigation) in the light and the dark scheme, `#rrggbb` |
| `page_bg`, `surface`, `text`, `heading`, `muted`, `line`, … (each also `_dark`) | the colours of the page in both schemes; the form warns when text has less than 4.5 : 1 |
| `font`, `heading_font` | font of the text and of the headings |
| `mark`, `mark_on_dark` | the mark shown on narrow screens instead of the logo |
| `header` | `overlay`: the header lies transparently above the start image and turns white when scrolling; `solid`: always white |
| `hero_image`, `hero_title`, `hero_subtitle`, `hero_button_label`, `hero_button_link`, `hero_size` | start image only on the home page; size `large` or `medium` |
| `banner`, `banner_image` | page title on sub-pages in an image banner (without an own image a gradient is used) |
| `copyright` | text in the bottom line, `{year}` is replaced by the current year |
| `back_to_top` | "Back to top" button when scrolling |

Logos and images are uploaded PNG, WebP or JPEG files (no SVG); they are not deleted by the storage clean-up as long as a setting refers to them. `GET /api/v1/templates/{id}/settings` delivers the effective values. You create menus under *Administration → Content → Elements → By type → Menu*: main navigation at `header-nav` (it then replaces the automatic navigation), quick links at `top-bar`, footer columns with blocks or menus at `footer-1` … `footer-4`, legal links at `footer`.

With `?positions=1` on any address (or *Show positions on the page* under *Menus* or *Blocks*) administrators see all positions framed with their names. Menus and blocks at a position the active template does not have are marked in the management and not shown.

Multi-level menus: in horizontal positions (`header-nav`, `top-bar`, `cms-nav`, `header-tools`) sub-menus open as drop-down menus with side flyouts. In the sidebar they are shown as an expandable tree, in the footer completely. On narrow screens and in the off-canvas menu of the CMS template they expand below each other. Templates adapt the look with CSS variables: `--ewm-link`, `--ewm-link-hover-bg`, `--ewm-panel-bg`, `--ewm-panel-border`, `--ewm-accent`.

### Templates of data (template designer)

Besides templates of code (plugins, as references), the wiki has **templates of data**. Such a template is only a description: rows of areas with positions, design values and the views for tablet and phone. The wiki builds the page from it with the same code in the designer and on every page, so what is designed is what is shown.

- **Where:** *Administration → Templates* has two views with tabs. The overview holds what applies to all templates: *Overview*, *Own fonts*, *Import* and *Trash*. The *Overview* shows each template as a card with a schematic: where its positions are on a desktop, a tablet and a phone held upright or sideways (choose the device above the cards). On a tablet or phone, the schematic shows which positions are behind the menu button or the tools button, and what is hidden there. The card says which template is active for the website and how many categories choose it (`GET /api/v1/admin/templates/usage`, CLI `ewiki templates usage`). When blocks stand at positions the template does not have (any more), for example because a template of data lost a position, the card warns and names these blocks and where they are placed (`missing`); they are not shown. The same warning is in the tab *Placements* of the template, the number under *Administration → Overview*. When *Use for the website* picks a template that has no placements yet, the wiki offers to take over those of the template before (every level; blocks at positions the new template lacks are left out; the template before keeps its own). *Edit* on a card opens the view of that template (`/app/admin/templates?edit=ID`; *All templates* or the back button of the browser returns) with the tabs *Settings*, *Positions*, *Placements* and, for templates of data, *Designer*. *Positions* shows how the template is built: its areas and positions on each device. *Placements* arranges the blocks at these positions for the whole website, for this template only: every template keeps its own placements, and switching the template leaves those of the other unchanged (see the user guide). Below are a link to the arrangement of each element type (in the view of the type under *Administration → Content → Elements*) and the tiles for dashboards (the same for all templates). The tab replaces the former page *Placement* (`/app/admin/placement` leads to the placements of the website's template). The view of a template is one unit: the tabs only switch what is shown and keep their changes, and *Save* and *Cancel* below every tab save or discard the changes of all tabs together (*Settings*, *Placements*, *Designer*); a tab with changes says so in its name (*(changed)*). If a tab cannot be saved (the designer finds problems, the server refuses), its tab opens and the message says why; the other changes stay. Leaving the view with changes that are not saved (*All templates*, another page) asks first. Actions that take effect at once (*Reset all*, *Create default blocks*) first ask you to save or cancel your changes. Copying and importing open the designer of the new template. Templates of code cannot be changed or copied. The two shipped templates of data (*Wiki (data)*, *Website modern (data)*) are read only; copy one to change it. They are the counterparts of the templates of code *Wiki* and *Website (CMS) modern*: the same colours in the light and the dark scheme, the same fonts, the same areas in the same places; a browser test compares them on desktop, tablet and phone. Like the templates of code they show the logo of Enterprise Wiki while neither the design nor the settings have a logo of their own (with the name of the site next to it when it is not "Enterprise Wiki"); an own logo carries the name of the site. Under *Positions of the pages* the designer chooses which positions of a page, a category page, the editing page and the dashboard the template brings; the page shows only those, and blocks are placed only there (the content, the management of a page, saving and a column of the dashboard are always there). What the designer cannot express, and where they therefore differ: a background or a line for a single area (the grey side column and the lines of the wiki) and the button in the header that hides the side column (the designer can offer a button of its own beside the column, which takes room there). Headings in a block with colours of its own (block options) take the text colour of the block, in every template. An area with nothing placed in it takes no room on the page (an empty menu does not push the tools onto a second line); the preview of the positions still shows it. The designer has two views of the same design, and a change in one is in the other at once:
  - **visual:** the structure (rows from top to bottom, areas side by side; choose, move with the arrow buttons, add, delete), the properties of a row or area, the views of tablet and phone (automatic, or adjusted by hand and *Automatic again*), colours with the contrast of every pair and the nearest colour that passes (*Take*), font, size, corners, logo and behaviour. Everything works with the keyboard; undo and redo also with Ctrl+Z and Ctrl+Y;
  - the **content area of a page** in the same view, built like the frame: add, move and delete rows and areas; order the positions in an area, move them to another area, remove or add them; the width by dragging the edge or with the arrow keys, the least height by dragging the lower edge or with the arrow keys (both also as a number). Required positions can only be moved, and an area holding one cannot be deleted. While a page is read, the areas of the editing are empty and take no room. Without a layout of its own the template uses that of the core; *Use the layout of the core* goes back to it;
  - **as text (JSON)**, checked while typing.

  Every change is checked by the server at once. At each row the designer says how much room the areas need and how much there is in each view.
- **Preview:** the wiki itself with the design, as a desktop (1280 px), tablet (768 px) or phone (375 px), on any page of the wiki, also in a window of its own. The switch *Read/Edit* shows the page of the preview read or edited (for a category: a new page in it; nothing is saved). It is shown only to you, with your permissions; nothing is saved until you save. The preview measures what really has room, for example how many entries of a menu fit on one line and how high a sticky header is, and says it under *Hints*. A sticky header sticks only up to a quarter of the window height (`sticky_max_vh`); if it is higher, the hint says so, in the phone view also for a phone held sideways (about 360 px window height). That is why the shipped templates of data put the tools (search, language, edit, notifications, user menu) behind a button *Tools* on tablet and phone too. The engine writes CSS only from values of a safe form, so a draft that is not checked yet cannot change anything else.
- **Who:** the permission `core.template.design` (create, copy, import, change, trash). Which template applies is still chosen with the settings of the site (`core.settings.manage`) and of a category (*Manage*).
- **Default blocks:** a template can wish for blocks at its positions: blocks without content (such as the search) and empty menus, carousels or content blocks, never content. In the tab *Placements* of a template, *Default blocks* lists them with their state; a block whose plugin is not installed or switched off is named with a warning (with the way to *Plugins* for those who may manage them). *Create default blocks* shows what will be created, then creates what is missing and places it for the whole website while this template is shown; placements that exist stay as they are, and nothing is created twice. A content block needs a category to live in (one where you may create pages). Needs the permission to arrange the website (`core.settings.manage`). A template of data names its default blocks in the designer under *Default blocks* (kind, name per language, position of the design); they are saved and checked with the design.
- **Checks on the server**, the same as in the designer (`plugins/core_template/limits.json`):
  - exactly one area is the content of the page, and at least one more area (for the user menu);
  - wherever parts stand side by side there must be room: the areas of every row (not only beside the content) and the positions inside an area (layout `row`). On the desktop this is always checked; on tablet and phone when a view keeps them side by side, otherwise they go one below the other. The text says how much room is needed and how much there is;
  - a sticky header takes at most a quarter of the height of the window (`sticky_max_vh`); when it is higher, for example on a phone held sideways or with an open drawer, it scrolls with the page, so it never hides the content or the focus;
  - every color pair has enough contrast (text 4.5:1, controls and focus 3:1), in the dark colors too;
  - header and footer are rows with the role `banner` or `contentinfo`; adjacent rows form one landmark;
  - several navigations or side columns need different labels; positions of the pages themselves (`element-…`, `category-…`) cannot be used in the frame;
  - the **content area of a page** (`page`): 1 to 10 rows, each with up to 8 areas of at least one position; every position of a page at most once; the required positions (content, toolbar, info bar, formatting bar, properties, required fields, control panel) always; a width of 8 to 40 rem or the rest of the row;
  - the **least height** of an area (frame and page) 2 to 40 rem or as high as its content; an area always grows with its content, nothing is cut off;
  - only fonts of the wiki itself and pictures of the wiki (`/api/v1/files/…`, PNG, WebP or JPEG; no SVG); unknown fields are refused.
- **Light and dark:** under *Design → Dark colours*, *Offer dark colours* gives a template a second palette (in the tokens under `dark`, the same 13 colours). The first suggestion takes the dark colours of the wiki for surfaces and text and lightens the main colour, link and focus of the design as far as the contrast needs; every colour can be changed, with its own contrast list and *take*. With dark colours the template follows the choice of every person (profile, block *Light and dark*); without a choice *Colour scheme without a choice of the person* applies (`options.color_scheme`: `system`, `light`, `dark`; default `system`). Without dark colours the template stays light. The preview shows both schemes (*Colour scheme of the preview*).
- **Views:** tablet and phone follow from the desktop by rules: side columns beside the content and the menus of the header go into drawers (a button opens them, Escape closes them), areas that do not fit go to the next line or one below the other. A row can set its view by hand (`tablet`, `mobile`: `stack`, `hidden`, `drawer`, `widths`). **Own CSS:** when the settings allow it (`ui.custom_css`), the designer has a field *Own CSS* under *Design*; it checks while typing by the same rules as the server (`limits.json`, section `css`). **On the desktop too** an area can be in a drawer (`desktop`: only `drawer`), for example the menu as a "burger menu"; it is then in a drawer in every view and needs no room in the row.
- **Behaviour** (designer: *Behaviour* and the properties of a row or area):
  - the sticky header can get **lower** once the page is scrolled (`header_shrink`) and **go away while scrolling down** (`header_hide`); it comes back when scrolling up and whenever the keyboard focus is in it, so it never hides what has the focus. Both need `sticky_header`;
  - the header can **lie on a hero banner** (`header_overlay`): on pages that begin with a hero banner right below the header, the header has no background of its own and takes the color of the banner's text (whose contrast the banner checked); the banner reaches under it over the whole width. It gets its background back while a menu or drawer of it is open and, when sticky, once the banner is scrolled away. With a side column beside the content, or with something above the banner (a title, a path), the header stays as it is;
  - the **path** (breadcrumbs) on or off for a template: the path is the building block *Path of the page* (`core.element.path`) and, on category pages, *Category: path* (`core.category.path`); in *Administration → Placement* on the level *Template* both are set to no position for this template (or placed elsewhere), and categories, element types or single pages can still show it again;
  - a side column (role `complementary`) can **stay in view** beside the content while scrolling (`sticky`; when it is higher than the window it scrolls in itself) and can be **hidden with a button** (`collapsible`; the browser keeps the choice). Both work on the desktop only; on tablet and phone the column follows the view as designed. Not together with a drawer on the desktop;
  - a footer row (role `contentinfo`) can **open and close on the phone** (`collapse_mobile`): each area shows only its name, a tap opens it. Every area then needs a name (`label`);
  - **print only the content** (`print_plain`): header, footer, side columns and buttons are left out when printing.
  - **boxed layout** (`boxed`): the whole page – header, content and footer – is a box of the content width in the middle of the window, with the subtle background around it; without it the rows span the window. Every row then has at most the content width, and the check of the room counts with it.
- **Widths with the mouse:** the properties of a row show the widths on the desktop as a bar; drag the edge of an area or use the arrow keys on it (Page up/down: 4 rem). **Standard positions:** when a position where building blocks stand by default leaves the template, the designer names those blocks and asks first. **Empty positions** are marked with their name in the preview, not in the wiki.
- **Rights per template:** *Rights* in the list of templates names who may change a template and who may manage it (its rights, the trash, its own CSS): people, groups, roles or all signed-in people. Nobody named: every designer may. Only managers named: only they may change it too. These rights only narrow down: without `core.template.design` they give nothing; administrators always may; nobody can take away their own right to manage. Others can still see and copy the template (its design is public anyway). Changes of rights are in the audit.
- **Own fonts:** the tab *Own fonts* uploads a font as one or more files in the usual formats (WOFF2, WOFF, TTF, OTF), for example regular, bold and italic, or one variable font with all weights; weight and style are taken from the file names and can be changed. Name its license (SIL OFL 1.1, Apache 2.0, MIT or another one with a note on where the right comes from) and confirm that it may be used on this website; both are kept in the audit. The wiki serves the file unchanged from itself (`/api/v1/x/core.template/fonts/ID/files/N`), never from elsewhere; it is public only while a template outside the trash uses it. As the file is not changed (no conversion, no subset), the rule of the OFL on reserved font names for modified versions does not apply. A font used by a template (also in the trash) or chosen in the settings of a template cannot be removed. A template exported with an own font needs the same font in the other wiki. Limits: `core.template.fonts`, `core.template.font_kb`, `core.template.font_upload_kb`.
- **Any font works:** the wiki ships Inter (text) and Poppins Bold (headings of the wiki template), served by the wiki itself, so the layout is the same on every computer. A template or design may choose any other font, wider or narrower: rows of buttons wrap, long words break inside narrow boxes, boxes with text grow with it instead of cutting it off. The browser tests check this on every change with a wide and a narrow font, text at 200 % and the text spacing of WCAG 1.4.12 (see the developer documentation, accessibility checks). A design with its own heading font keeps it.
- **Try a template first:** *Only for me* shows the wiki with a template only to you, in this browser; a bar at the top of every page says so and ends it, or with the permission for the settings uses it for everybody. Categories with a template of their own keep it. A category can also get a template first (category settings).
- **Versions and trash:** every save is a version (at most `core.template.versions`); a template in use cannot go to the trash. At most `core.template.count` templates.
- **Export and import** as a file (`format: ewiki-template`).

## External search engine

For very large amounts of data the full-text search can use **OpenSearch/Elasticsearch** (from 7.10 or OpenSearch 1.x) or **Meilisearch** (from 1.3): better relevance, tolerance of typos, relief for the database. Set it up under *Administration → Search engine*: choose the search engine, enter URL, index name and credentials, *Test connection*.

- PostgreSQL stays the reference. Every change (save, move, tags, trash, restore, delete) ends up in a change log through database triggers; a background job transfers it every 10 seconds. After a change of search engine, URL or index and with *Rebuild index* the index is created completely anew.
- The external engine is only used once the index is completely built. Until then, on errors of the search engine and with the plugin disabled, the built-in search answers automatically. The answer of the search API contains `engine` for this.
- For each document the search engine stores who may see it (users, groups, roles, signed-in people, guests; administrators see everything). Every search filters by it. So everyone finds their pages, even if far more pages they may not see match the search term. The wiki transfers a change of permissions to the index within seconds.
- Afterwards the wiki checks every hit once more itself with the current permissions, as well as trash and tags. An outdated or faulty index therefore never shows more than someone may see.
- The search engine holds page contents and the IDs of the people allowed. It does not need to be publicly reachable and should not be; protect it with credentials.
- The built-in search (PostgreSQL) also filters by the areas someone may see right in the query.
- The automatic tests run against the newest version of OpenSearch, Elasticsearch and Meilisearch (building the index, changes, permissions, tags, typos, engine failure). Older versions from the ones named above are not tested automatically; before production use please check with your version (*Test connection*, *Rebuild index*, compare the number of documents).
- For Elasticsearch choose the search engine *OpenSearch / Elasticsearch*.

## Manual installation

Copy the plugin directory (with `plugin.json`, Go files and optionally `web/`, `locales/`, `migrations/`) into the plugin folder – the running server builds it automatically (see above). Without a running server:

- Source installation: `go run ./tools/genplugins` and `./scripts/build.sh`, then restart the service.
- Full image: `docker compose exec wiki ewiki plugin build` (or simply `docker compose restart wiki`, then it is built on start).

## Security

Core plugins are full code with access to the database and the server. Only install core plugins from trusted sources and with a fixed version (`ref`), see [Origin of core plugins](#origin-of-core-plugins). Installing, updating and trusted sources are for instance administrators. Every installation (with origin, source, commit and confirmation), removal, enabling or disabling and every change of the trusted sources is logged.

## Bundled plugins

| ID | Kind | Description |
|---|---|---|
| `auth.local` | authentication | local accounts, always first, required |
| `auth.ldap` | authentication | LDAP / Active Directory |
| `auth.oidc` | authentication | OpenID Connect (Keycloak, Entra ID, …) |
| `auth.shib` | authentication | Shibboleth / SAML 2.0 |
| `mfa.totp` | sign-in factor | code of an authenticator app (RFC 6238) |
| `mfa.email` | sign-in factor | one-time code by e-mail to the primary address |
| `mfa.network` | sign-in factor | allowed networks per person (silent factor, optionally enforced for all sessions, API keys and feed links) |
| `mfa.webauthn` | sign-in factor | passkeys and security keys (FIDO2), sign-in without password too |
| `signature.passkey` | signature | sign decisions (e.g. approvals in workflows) with a passkey or security key, advanced electronic signature |
| `signature.smime` | signature | sign outgoing e-mails with S/MIME (certificates of the organisation and personal ones), expiry warnings, second seal for evidence |
| `office.collabora` | office | open and edit office files in Collabora Online (WOPI) |
| `office.onlyoffice` | office | open and edit office files in OnlyOffice Docs (OnlyOffice API or WOPI) |
| `office.m365` | office | Word, Excel and PowerPoint files in Microsoft 365 for the web (WOPI, only with CSPP) |
| `core.attachment` | element type | files (PDF, office, images, video) with preview and full text |
| `core.html` | element type | pages with WYSIWYG or Markdown |
| `core.menu` | menu | any number of menus, also multi-level, at every position of the template. Targets are categories, elements, links or other menus (*Administration → Content → Elements → By type → Menu*). **A menu is an element** of the type *Menu*: a new menu lies in the category *Website* with the rule that everybody may view it (it can also lie in another category, with its permissions). It has versions, is restorable from the trash with its placements, and is never in the search or in lists. A menu is shown only to who may view it; its items only to who may view their targets. Creating, changing or deleting a menu needs the permission *Edit menus* (`core.menu.edit`) **and** the permissions of the element. A menu has one language: the labels of its items carry the languages. |
| `core.blocks` | general | **Blocks as elements:** an element of the type *Block* lives in a category (its permissions, versions, drafts, translations), is written like a page (editor with all blocks) and is shown at positions of the template: in the category (optionally only on its page, with or without subcategories), on one page or on the whole site. It is never in the search or in lists of pages. On the page of the block, *Where this block is shown* lists all placements; *Place the block* adds one. **A block shown on the whole site** (level template, site or element type) can only be changed, moved or deleted with the permission *Edit blocks of the whole site* (`core.blocks.edit`), so nobody with permissions in one category silently changes content on every page. **A page as the footer:** a block with `::include{page=ID title=false}` at the position `footer`; columns with `:::grid`. Includes count towards the limit `core.content.includes_per_page` here too |
| `core.macros` | macros | table of contents, child pages, recently changed (with sources), news from several sources and RSS/Atom feeds, notice boxes, expandable section, status label, columns, gallery, include page, excerpt, anchor, page tree, search box, new page from a template, attachments. Code blocks are highlighted in the browser with highlight.js (BSD-3-Clause), loaded only for pages with code. **Formulas** (`:math{tex="…"}` or a code block ```` ```math ````) are set as MathML by the browser with Temml (MIT), loaded only for pages with formulas. The server writes only the TeX text; the page gets a newly built MathML tree from a fixed list of elements and attributes (no links, no styles, no HTML). No math font is shipped; the browser uses the math font of the system. *Include page* shows only what the reader may see and never content classified stricter than the including page; the limit `core.content.includes_per_page` counts includes over all levels |
| `core.layout` | macros | layout building blocks: section, hero, cards, button, spacing, grid, heading, divider, buttons, call to action, tabs, accordion, icon, icon box, icon list (inherits from `core.macros`). The icons are a free set (MIT) shipped with the program and served by the wiki itself, one file per icon |
| `macro.shell` | macro | output of a shell command, only after exact approval by a superadmin, off by default |
| `macro.http` | macro | result of an HTTP request, only addresses from the allow list |
| `core.comments` | general | comments and replies below pages |
| `core.share` | general | share pages and categories with people, groups and roles (does not change permissions) |
| `core.mentions` | general | @mentions in pages and comments with suggestions while typing |
| `core.reactions` | general | emoji reactions to pages, categories and comments; any emoji, block list under *Administration → Reactions*; notification of the author (e-mail off by default) |
| `core.favorites` | general | personal favourites (star on pages and categories), list as a block of the placement (default: sidebar; hidden there, only in the profile) and in the profile |
| `core.properties` | general, macro | properties for elements of any type: definitions global and per category (inherited) with more than 30 types, required, default, element types, permissions (who sees, who changes); free properties (allowed or forbidden per category, plugin setting `free`); running numbers and formulas; history; macro "property report" with 13 views. Permissions: `core.properties.admin` (global), `core.properties.define` and `core.properties.free` (category) |
| `content.propdb` | element | property database: elements from sources interactively as table, cards, board, calendar, timeline or chart, with filters, editing and new entries (needs `core.properties`) |
| `core.carousel` | general | carousels at positions of the template: news (option "As news" when publishing), own slides, external RSS/Atom feeds, elements of any sources (*Administration → Content → Elements → By type → Carousel*). **A carousel is an element** of the type *Carousel*: a new one lies in the category *Website* with the rule that everybody may view it (or in another category, with its permissions); its settings are versioned, it goes to the trash with its slides and placements, and it is never in the search. A carousel is shown only to who may view it; news can be published only to carousels one may view. Changing a carousel or its slides needs *Manage carousels* (`core.carousel.manage`) **and** the permissions of the element |
| `core.megamenu` | menu (optional) | "mega menu" view for horizontal menus: wide panels with columns, headings and descriptions (chosen in the menu under *View*) |
| `workflow.process` | element type | processes such as applications or approvals: form, tasks, approvals (four eyes), conditions, e-mails, webhooks, waiting times, reminders; workflow 2: triggers (schedule, page changes, events, accounts and groups, signed incoming webhook), steps message, values/formulas, HTTP request, create page, properties, permissions (also time-limited), group membership, move page, create file, calendar entry, further workflow, parallel branches; decision links in e-mails, test run, analysis, retention; deadlines with working days (holidays under *Administration → Workflow*), warnings and escalation |
| `content.blog` | element type, macro | blog from the pages of a category and further sources: teasers, layouts, search in the blog, tags, Atom/RSS; macro "blog posts from several sources" |
| `content.forms` | element type | web forms: all usual fields, conditions, validation rules, uploads with checks (file type by content, office macros, active PDF content, optionally ClamAV and/or ICAP), grid or freely placed, steps, computed values, repeating groups, signature, arithmetic task against bots; store submissions, export them, send them by e-mail, webhook, into a property database or to a workflow; settings `clamd` and `icap` under *Administration → Forms*; macro "form results" |
| `content.faq` | element type, macro | FAQ from categories and pages (plus further sources): expandable sections and questions, instant filter, Atom/RSS; macro "FAQ from several sources" |
| `content.events` | element type | event calendar: month/week/list, series, registration with waiting list, e-mail reminders, iCal subscription, further calendars and iCal subscriptions as sources, macro "next events" |
| `content.category` | element type (required) | category overview (description and tags, pages in one of the ten displays, subcategories) list of the pages of a category (the pages only) and subcategories list (the subcategories of a category or of the top level as cards or list, 1–5 levels, optionally with descriptions and pages; formerly a plugin of its own) and page from another category (always shows the original). The display belongs to the element; it shows the category of the page or a chosen one, only with what the reader may see. API: `GET /api/v1/x/content.category/elements/{id}/overview` |
| `content.handbook` | element type | Handbook: pages of sources (categories with or without subcategories, single pages) as chapters, read in the handbook with a navigation and *Previous*/*Next*, optionally with a title page. Always shows the originals, only what the reader may read. Expert setting `content.handbook.chapters`. API: `GET /api/v1/x/content.handbook/elements/{id}/chapters`, `…/chapters/{chapter}` |
| `content.team` | element type | team page from groups with selectable details from the business card or the identity provider. Only someone who may list a group and its members adds it (the own groups with `core.groups.list_own` and `core.users.list_own`, every group with `core.groups.list_all` and `core.users.list_all`); groups that are there stay for everybody who edits the page. **Guests** see only name, job title, department and photo (by the photo rule of the person); contact details (e-mail, phone, mobile, office, about, groups, attributes) only if the page has *Show the contact details to guests too*. Only someone with the permission *Show contact details publicly* (`content.team.public`) sets it; without it a public page stays public as long as groups and fields stay the same. Attributes of the identity provider (`attr:…`) are chosen only by who manages users (`core.users.manage`). Also the blocks *Profile card* and *People of a group* for any page. They show only people the reader may list; guests see none. |
| `content.notes` | element type | shared notes: write together live directly in the page view, saved automatically (meetings, brainstorming, task lists) |
| `search.external` | general | OpenSearch/Elasticsearch or Meilisearch for the full-text search |
| `theme.wiki` | template | documentation layout with page tree; text in Inter, headings in Poppins Bold (the font of the logo) |
| `theme.cms` | template | website, classic (university, organisation): main navigation, transparent header above the start image, title banner, footer columns |
| `theme.cms.modern` | template | website, modern and neutral: inherits structure, positions and settings from `theme.cms`, own design (font Inter, glass header, left-aligned start image, rounded cards) |
| `example.notice` | element type (example) | notice box, inherits from `core.html` |

Developing own plugins: [Developing plugins](../developer/plugins.md)
