# Operation: updates, backup, CLI, maintenance

## Updates

### systemd installation

```bash
sudo /opt/enterprisewiki/scripts/update.sh            # to the newest release tag (v*)
sudo /opt/enterprisewiki/scripts/update.sh --ref v7.1.0
sudo /opt/enterprisewiki/scripts/update.sh --plugins-off   # switch off SDK plugins that do not pass the probe, instead of stopping
sudo /opt/enterprisewiki/scripts/update.sh --enable-timer   # weekly, automatically (Sun 03:30 ± 1h)
```

Procedure and safety net:

1. get the new state (`git fetch --tags`), check out the target,
2. build frontend and backend into `bin/ewiki.new`. On an error everything stays unchanged,
3. self-test of the new binary,
4. **probe of the installed SDK plugins** with the new binary: each one is checked like before installing (its examples on the API and the command line, in a database of its own; the wiki's database is only read). If one does not pass, the update stops and the running version stays (the result in `backups/probe-*.json` and `.log`). With `--plugins-off` the update goes on, and these plugins are switched off after the restart; their data stays. The new wiki keeps the result with each package (*Probe before the update to version …* in the list of packages),
5. database backup with `pg_dump` into `backups/`, also of the own databases of SDK plugins (one file each),
6. swap the binary (the old one stays as `bin/ewiki.prev`), restart the service,
7. health check `/readyz`. If it fails, the old binary and the old source state are **restored automatically** and the service is restarted.

Database migrations run automatically on start, once and in transactions. With several instances a database lock prevents parallel migrations. Migrations only add structures, so the previous version can keep running after a rollback. For a complete way back there is the backup.

### Docker

```bash
docker compose up -d          # pulls the newest image and restarts (migrations run automatically)
```

With a self-built image (own plugins): `git pull && docker compose -f docker-compose.build.yml up -d --build`.

### Database of an older development version

Until the first release, new tables and columns go straight into the first schema files; there are no migrations for older development states. A database from such an older state lacks them. The wiki then refuses to start, with a log line like "the database was created by an older development version of the wiki and lacks: table …, column …". This avoids running on an incomplete schema, where some actions would fail with an error 500 (for example creating the demo or resetting the site).

The wiki compares the schema only when the schema files have changed since the last start. The comparison runs in a temporary schema and leaves nothing behind.

What to do: create a new, empty database. Back up anything you still need first (*Backup and restore*). With Docker:

```bash
docker compose down
mv data/postgres data/postgres.old      # keep it until the new start works
docker compose up -d                    # creates the database and the administrator (EWIKI_ADMIN_PASSWORD in .env) again
```

With systemd: create the database anew (`dropdb`/`createdb` as in the installation) and run `ewiki setup`.

### The menu of the administration

The administration has a bar at the top. *Overview* comes first and is the start page (`/app/admin`). Then each area has a button: sign-in, people and permissions, appearance, content, connections, security and privacy, operation, and extensions for plugins without an area. A button opens the pages of its area as a menu over the page; the page itself shows only what you chose. Escape closes the menu, the arrow keys move along the bar. On a phone the bar is one button that names the current page; it opens the areas one below the other.

### Notice of new versions in the overview

The start page of the administration (*Administration → Overview*, `/app/admin`) shows whether a new version of the core has been released, with its changes. Security updates are highlighted: their sections `## Security` or `## Sicherheit` from the release notes of all versions since the installed one come first (rule for release notes: [CONTRIBUTING.md](../../../CONTRIBUTING.md)).

There is deliberately no button to install it: the wiki would need access to Docker, that is root on the server. Instead the overview shows the matching command:

| Installation | Command | Recognised by |
|---|---|---|
| Docker with the published image | `docker compose pull` and `docker compose up -d` | `EWIKI_IMAGE_ORIGIN=published`, set only in the published image |
| Docker with a self-built image | `git pull && docker compose -f docker-compose.build.yml up -d --build` | `EWIKI_IMAGE_ORIGIN=self-built`, default of the `Dockerfile` |
| systemd | `sudo <directory>/scripts/update.sh` | `EWIKI_INSTALL=systemd`, set by `scripts/install.sh` |

Without the marker (for example an older image or an older systemd installation) the overview shows all commands with their labels. The update timer: with systemd, if switched on, it installs on Sundays between 03:30 and 04:30; the wiki cannot see whether it is switched on. Under Docker the overview shows the next run of the update helper (below) when it has reported recently, otherwise the commands. `ewiki status` (`GET /api/v1/admin/status`) gives the same information.

### Docker: automatic updates with the update helper

The wiki never gets access to Docker (that would be root on the server). Instead a helper on the server installs new releases: `scripts/update-docker.sh`. `./docker-setup.sh` asks whether to set it up (default yes, daily at 03:30).

```bash
scripts/update-docker.sh --enable-timer 03:30   # daily; systemd with root/sudo, else crontab
scripts/update-docker.sh --enable-timer 03:30 --cron   # always the crontab of the user
scripts/update-docker.sh --disable-timer
scripts/update-docker.sh --status               # timer, last run, what the wiki reported
scripts/update-docker.sh --dry-run              # what a run would do, without changes
scripts/update-docker.sh                        # one run now
```

How it works:

1. Once a day the wiki checks for updates (job `updates.check`, switched off with `plugins.updates.check: false`). If a newer **published release** of the core exists, it writes `./data/wiki/update-available` (version, link, security update yes/no); otherwise it removes the file. Pre-releases are never reported.
2. The helper runs daily as the user who runs the wiki (`EWIKI_UID`). Without `update-available` it does nothing. It treats the file as untrusted: it only takes a version of the form `1.2.3` and executes nothing from it.
3. With a self-built image (`docker-compose.build.yml`) it changes nothing and only reports it: update it with `git pull && docker compose -f docker-compose.build.yml up -d --build`.
4. It backs up the database first (`pg_dump` into `./data/backups/before-update-*.dump`, the own databases of SDK plugins each into a file next to it; the newest 10 backups are kept). If the backup fails, nothing is updated.
5. It probes the installed SDK plugins with the new release before anything changes. It pulls the release's image by its version tag (for example `7.6.0` or `7.6.0-full`), so the configured tag does not move yet, and runs its probe in a container of its own (`docker compose run --rm --no-deps wiki __ewiki-sdk-probe`). If a plugin does not pass, nothing is updated; the overview shows *an SDK plugin did not pass the probe*, the details are in `./data/backups/probe-*.log`. Update or remove that plugin, then the next run tries again.
6. Then `docker compose pull wiki` and `docker compose up -d`; it waits until the wiki is ready and compares the version. A fixed version in `EWIKI_IMAGE_TAG` (for example `7.5`) can keep the new release out; the helper reports that.
7. It writes `./data/wiki/update-timer.json` (next run, last run and its result) and logs to `./data/update-docker.log`. The overview of the administration shows the next run from it; the wiki checks the file strictly and ignores it when it is old.

Runs never overlap, and a run installs at most one update.

**Why systemd or cron:** `./docker-setup.sh` usually runs as the normal user. A systemd timer (like `update.sh --enable-timer`) needs root to install; with root rights or `sudo` the helper sets one up (`enterprisewiki-docker-update.timer`, a random delay of up to one hour, runs missed while the server was off are made up). The service runs as the user of the wiki, not as root. Without root rights the helper uses the crontab of the user instead: it needs no rights beyond the access to Docker, which the user has anyway. Cron has no random delay, so a random minute within the hour after the chosen time is fixed once.

## Automatic updates of the components

Enterprise Wiki stays on the newest state of all components (Go, Go modules, Node.js,
npm packages, Docker base images, GitHub Actions) without manual intervention:

1. **Renovate** (`renovate.json`) checks daily before 6 a.m. and opens pull requests: smaller updates collected in one,
   big version jumps one by one. Excalidraw (drawings) always gets its own pull request: the build adapts its font list and one event and stops when a new version changed that code; then only this pull request waits, all others are still merged. New versions are only taken after **3 days** (withdrawn or
   compromised packages do not reach the product this way), **security updates at once**. **Docker images** (base images and test systems) are taken at once and at any time, as their own pull request: new images carry the security fixes of their packages, and Renovate cannot tell them apart from other updates. Versions and Docker images
   are pinned exactly (images and GitHub Actions with their digest); every update changes them by pull request.
   The lock file is refreshed daily. npm itself then picks only versions at least 3 days old,
   also for indirect dependencies (`web/.npmrc` with `min-release-age=3`, npm 11.10 or newer). For security updates
   npm gets its own settings without this delay. A CI step (`go run ./tools/releaseage`) checks every change of the
   lock file again and refuses every version younger than 3 days. The only exception is a version that the GitHub
   Advisory Database names as the fix of a known vulnerability of this package.
2. The **CI** checks every pull request completely: build, Go tests with PostgreSQL, browser tests with
   accessibility checks, Docker build and license check of the dependencies. Only if everything is green does
   GitHub merge the pull request **automatically** (auto-merge, turned on by Renovate; the repository setting
   "Allow auto-merge" must be on) – also for big version jumps. Red pull requests stay
   open; the check *Renovate watch* (item 6) reports them. The overview of all open updates is in the issue "Dependency Dashboard".
3. After every change on `main`, **docker-publish** rebuilds the image `ghcr.io/mtsonline/enterprisewiki:latest` (amd64,
   arm64); version tags `v7.5.0` additionally give `:7.5.0`, `:7.5` and `:7`.
4. The nightly **canary** run builds and tests with the very newest versions (without waiting time, without taking
   anything over) as an early warning.
5. The daily check **Outdated components** (`.github/workflows/outdated.yml`, locally `go run ./tools/outdated`)
   compares the Go toolchain, direct Go modules, npm packages and the Node.js LTS with the newest stable
   version of each. If an update is open for longer than 7 days (e.g. a Renovate PR with red CI), it fails – so
   nothing becomes outdated unnoticed.
6. The daily check **Renovate watch** (`.github/workflows/renovate-watch.yml`) opens an issue
   "Renovate: stuck pull requests" (label `renovate-stuck`) as soon as a Renovate pull request is stuck: red CI for
   another reason than the 3-day rule for new npm versions, or green CI but open for more than 2 days. The issue is
   updated daily and closed when nothing is stuck any more. Unlike a red check in a bot's pull request, an issue
   reaches everybody who watches the repository.
7. The check **Image watch** (`.github/workflows/image-watch.yml`, every 3 hours; locally
   `scripts/image-scan.sh IMAGE…`) scans the published images `:latest` and `:full` with Trivy for known
   vulnerabilities **of every severity that already have a fix**. On a finding it at once opens the issue
   "Image vulnerabilities" (label `image-vulnerability`) with the list, then rebuilds both images from `main` with
   the newest Alpine packages and scans them again. If nothing is left, it closes the issue with a comment; otherwise
   the issue stays open with the remaining findings and the likely reason (fix only in a newer Alpine release or base
   image, or in a component that needs an update in the repository). The same findings are rebuilt for again after
   24 hours at the earliest; new findings at once. The scan checks the amd64 images. Every published build gets the
   newest Alpine packages (`apk upgrade`, build argument `PACKAGES_REFRESH`, never from the build cache).
   Installations get the fixed images with `docker compose pull` and `docker compose up -d`.

**PostgreSQL major versions:** Renovate raises the *recommended* version (`docker-compose*.yml`, `.env.example`,
notice in the administration), the CI tests it and the upgrade from the older versions. Existing installations
only switch with `./docker-postgres-upgrade.sh` (next section). The `go` line in `go.mod` stays the
minimum version for building; the Go version from the `toolchain` line is always used.

## PostgreSQL upgrades (Docker)

Docker Compose uses the **official** image `postgres:<version>`. The version is in `.env`
(`POSTGRES_VERSION`), the data of every major version is in its own folder: `./data/postgres/19/docker`,
later `./data/postgres/19/docker` and so on. So a `docker compose up -d` **never** changes the major version by itself.

**When?** If a newer version is recommended or the support of the version in use by the
PostgreSQL project ends (five years after its release), the administration shows it (notice on all admin pages and
under *Settings → Database*), the server log on start and an e-mail to all administrators – once when
a new version is recommended, and 180 and 30 days before and after the end of support. API:
`GET /api/v1/admin/database`.

**How?** In the folder of the installation:

```bash
./docker-postgres-upgrade.sh             # to the recommended version (asks first)
./docker-postgres-upgrade.sh --check     # only check (exit 0: current, 10: upgrade recommended)
./docker-postgres-upgrade.sh --yes       # without asking, e.g. from cron/systemd timer
./docker-postgres-upgrade.sh --to 19     # to a particular version
./docker-postgres-upgrade.sh --link      # pg_upgrade --link: fast, hardly any extra space, the old data cannot be used afterwards
```

Procedure:

1. Checks the free space (copy: about the size of the database) and stops the containers.
2. Starts a container from the **official image of the new version** once and installs the programs
   of the old version in it from the official PostgreSQL package archive (already set up in the image; needs internet access).
3. Reads encoding, collation and checksum setting of the old data, creates the new data set to match,
   runs `pg_upgrade --check` and then `pg_upgrade`.
4. Compares the row count of **every table of all databases** before and after, updates the statistics.
5. Enters `POSTGRES_VERSION` in `.env` and starts everything again.

If a step fails, nothing is switched: the incomplete new folder is removed and the previous
version starts again. The old data stays in `./data/postgres/<old>` (way back: reset `POSTGRES_VERSION` in
`.env`); delete it after checking with `rm -rf data/postgres/<old>`. The CI tests the upgrade from 16 and
17 to the recommended version (test data, `ltree`, several databases, roles and passwords, copy and `--link`,
the wiki itself, own user instead of root).

With installations without Docker (systemd) the organisation runs PostgreSQL itself; there the upgrade procedure of the
distribution applies (e.g. `pg_upgradecluster`). The notices in the administration appear there as well.

## Backup and restore

To back up:

| What | Where |
|---|---|
| database | `pg_dump --format=custom -f ewiki.dump "$EWIKI_DATABASE_URL"` |
| databases of SDK plugins | a `pg_dump` of each database from `SELECT role_name FROM sdk_plugin_db` (same URL, other database name); to move to another server, also the roles: `pg_dumpall --roles-only` ([plugins.md](plugins.md#sdk-plugins-in-the-development-mode)) |
| configuration | the settings of the interface are in the database (in its backup, secrets sealed by the vault); `config.yaml` and `.env` hold the start and the fixed values (may contain secrets, store them encrypted); the key file of the vault separately ([security.md](security.md#secrets-in-the-database)) |
| uploaded files | directory from `storage.path` (content-addressed, files never change: an incremental backup is enough); it also holds the own file areas of SDK plugins (`sdk-files`, their paths in the database) |
| own plugins | `plugins/` in the source tree (or the Git repository of the plugin) |

Restore:

```bash
systemctl stop enterprisewiki
pg_restore --clean --if-exists -d "$EWIKI_DATABASE_URL" ewiki.dump
systemctl start enterprisewiki
```

## Command line (`ewiki`)

The CLI is the same binary. It runs with superadmin rights; whoever can run it as the service user has full control. With `--config` or `EWIKI_CONFIG` you choose the installation.

**All commands go through the API** (in the same process, through the normal server handler): the same checks, limits and audit entries apply as in the interface; the audit log shows them with "cli". With `--as USER` exactly that user's rights apply. Exceptions, approved by the project owner because they work with files instead of the wiki:

- `serve`, `setup`, `migrate` (start or set up the wiki);
- `config show|path|validate|get|set` (edits `config.yaml` directly and also works when the database cannot be reached; `get` shows the value in force through the API when the database can be reached; `export` and `import` go through the API). `config set` writes an entry to the audit log (`settings.config_set`, only the key) when the database can be reached. When a running wiki picks up a file changed from outside, it logs the changed keys (`settings.file_changed`), never the values;
- `plugin generate|build` (source tree and building the program);
- `signature verify FILE --offline` (checks an exported file without the wiki).

```text
ewiki serve | setup [--non-interactive] | migrate | version
ewiki api METHOD PATH [BODY|@file.json|-] [--as USER]
ewiki user list|create|passwd|disable|enable|unlock ...
ewiki directory sync|runs|adopt PROVIDER ...   # LDAP/AD directory sync, see authentication.md
ewiki plugin list|enable|disable|install|remove|generate|build ...
ewiki config show|path|validate|get|set ...
ewiki retention run
ewiki signature verify FILE [--offline] | ewiki signature keys
ewiki smime list [--all | --mine --as USER]
ewiki smime add FILE [--label TEXT] [--password-file PATH | --password-stdin] [--seal] [--no-sign] [--mine --as USER]
ewiki smime set ID [--label TEXT] [--sign | --no-sign] [--seal | --no-seal] | ewiki smime remove ID
ewiki smime revocation ID
ewiki smime settings [mail_signing=true|false] [on_expired=unsigned|hold] [personal=true|false] [seal_evidence=true|false] [revocation_private=true|false]
ewiki mail status|list|show|retry|delete|test|send|bounces ...
ewiki jobs list | ewiki jobs run NAME
ewiki cache status|clear
ewiki watch list|add|remove ... --as USER
ewiki watch assign list|add|remove ...
ewiki perm list | overview TYPE [ID] | defaults set PERMISSION...
ewiki audit search|export [filter] | settings [set @file] | forward-test @target.json
ewiki draft list|show|publish|delete ... --as USER
ewiki inbox [list] | read [ID...] --as USER
```

**Every API function** is available through `ewiki api`, those of plugins too:

```bash
ewiki api GET /api/v1/categories
ewiki api POST /api/v1/categories '{"titles":{"en":"Staff"},"parent_id":1}'
ewiki api GET /api/v1/x/core.menu/menus
ewiki api GET /api/v1/categories/1 --as anna        # with the permissions of anna@local
```

`--as USER` works with **exactly** the permissions of this user, never with
more: the special rights of the command line (e.g. approving shell commands)
do not apply then, not even with `--as admin`. The option only exists in
the local command line, which has access to configuration and
database anyway; through HTTP, API keys or SSH tokens nobody can pretend to be
another user. In the audit log such calls appear with
`via = cli-as`.

Typical tasks:

```bash
ewiki user create anna --display-name "Anna Example" --email anna@example.com   # asks for the password
echo 'New-Password-42' | ewiki user passwd admin --password-stdin
ewiki user create emergency --admin --password-stdin < pw.txt   # local emergency admin
ewiki user unlock anna
ewiki plugin disable example.notice
ewiki mail status                       # queue: waiting, sent, failed, oldest waiting message
ewiki mail list --status failed         # failed messages (with recipients)
ewiki mail retry 123                    # try failed recipients again
ewiki mail bounces                      # fetch the bounce mailbox now
ewiki plugin sdk mail list ID          # e-mail to an SDK plugin (without content)
ewiki cache clear                       # clear the guest cache on all servers
ewiki license install @license.txt      # install a license key (checked offline)
ewiki license show                      # licensee, users, term
ewiki license notices                   # licenses of the included components
ewiki watch add category 12 --mode content --as anna   # anna watches category 12 (with content)
ewiki watch add category 12 --frequency daily --as anna    # daily summary instead of immediate e-mails
ewiki watch assign add group 4 category 12 --mandatory --frequency weekly --note "Required for the team"
ewiki perm overview group 4             # direct and effective permissions of group 4 per category
ewiki perm overview user lea@example.com   # names instead of ids: user name, wiki user name, confirmed e-mail, group or role name
ewiki watch assign add group "Team North" category 12
ewiki perm defaults set core.share.use core.mentions.use   # default permissions of all signed-in people
ewiki audit search --actor anna --from 2026-11-01 --area acl   # permission changes by anna since 1 Nov
ewiki audit export --format csv --area auth > signins.csv
ewiki draft publish 7 --at 2026-12-01T08:00:00+01:00 --as anna   # publish a draft at a planned time
ewiki api GET /api/v1/admin/webhooks                      # webhooks and events
ewiki api POST /api/v1/admin/webhooks/3/test              # send a test message
ewiki api GET /api/v1/x/content.events/upcoming        # next events of all calendars
ewiki api GET '/api/v1/elements?q=calendar&type=core.html'   # search elements (like Administration → Elements)
ewiki api PATCH /api/v1/elements/12 '{"short_url":"calendar"}' # set a short URL
ewiki api PUT /api/v1/categories/0/start-page/12 '{"shown":true}'   # show element 12 on the start page /
```

### Commands from the action register

Every action of the action register (see [API: action register](../developer/api.md#action-register)) has its own command, also where no hand-written one exists. Like all commands it goes through the API, with the same permissions, checks and audit entries.

```bash
ewiki help                                  # all commands, those from the register at the end
ewiki smime show --help                     # usage, route and permission of a command
ewiki smime show 7 --as anna                # path parameter as an argument, with the permissions of anna
ewiki auth password-reset request --email anna@example.com
ewiki ldap test --json @test.json           # body as JSON (file, inline or - for stdin)
ewiki file upload --file file=@notes.txt    # upload (multipart): --form NAME=VALUE, --file FIELD=@FILE
```

- Path parameters are arguments or options (`--id 7`), fields of query and body are options (`--email …`) where the register describes them; otherwise `--json` or `--query NAME=VALUE`.
- Uploads: `--form NAME=VALUE` for text fields (in the given order) and `--file FIELD=@FILE` for files; not together with `--json`.
- Pass passwords and other secrets with `--json -` on standard input rather than as an option (they would end up in the shell history).
- Hand-written commands (`ewiki smime list` etc.) take precedence and stay as they are.

## Import from other systems

The import helper turns the export of another system into an import file (`.ewikiimport`) and prints its SHA-256 checksum at the end. *Administration → Content → Import* (permission `core.import.run`, by default only administrators) takes the file:

- **Upload:** choose the file and enter the checksum. The file is sent in parts (limit `core.import.chunk_mb`). If the upload stops, *Go on with the upload* sends the rest of the same file. The wiki compares the checksum of the whole file; a file that changed on the way is refused.
- **File on the server:** for large files, administrators of the instance can put the file into the folder `import.dir` of `config.yaml` and enter its path there. The wiki only reads the file and never removes it.
- **From a plugin:** an importer of an SDK plugin reads another system itself. *Import from …* shows what it covers and what not and asks where from (for example the address of the source and an access key). The plugin then delivers the import file; the wiki builds it, checks every part and goes on as with an uploaded file. The answers are kept only while the plugin delivers, never stored. The report names the warnings of the plugin. A delivery stopped by a restart is marked failed; start it again (limit `core.import.deliver_hours`).

Then the wiki checks the whole file in the background (job `core.import.check`, one file at a time in the cluster) and **writes nothing**. It checks the zip and the manifest, everything the file needs (types, blocks, rights), every line, every reference and every file (checksum and the checks of uploads, also the virus scanners). It also checks every page content as the wiki would store it: pages are stored as Markdown, so the content is cleaned and converted. If either step would remove or change something, the report names the place; the page is imported only when you accept its cleaned version (see below). The report lists what the file holds and every problem (at most 500 with the line). *Check again* repeats the check, for example after a plugin was switched on.

Uploaded import files lie below `storage.path` in `imports/`, with the rights `0600`; they hold content and personal data. *Delete* removes the file with its report. The audit log notes upload, check and deletion.

**Importing.** On the report page, choose the category the import goes into (you need the right to create categories there; the top level needs the right for top-level categories) and whether drafts and the trash are carried over. *Start test run* goes through every check of the import with your rights and writes nothing (job `core.import.write`). The result shows what would be imported, how many people of the file have an account and which entries are refused or left out, with the reason:

- *The cleaning of the wiki would change it:* tick *Import cleaned* (or the box for all of them) to import the page in its cleaned version.
- *A content policy refuses it:* administrators can pass over the policy with a reason; the reason is kept in the log of the content policies.
- *Missing rights* and *Not allowed in this wiki* (a type, a language or a block the wiki does not allow): cannot be passed over.


**Names without an account:** the section *Names without an account* on the import page lists every name of the source that matched no account, with its versions and comments and the import it came from. *Assign an account* gives them an account you choose. Accounts of the same name are offered as suggestions; the wiki never assigns on its own. Nobody is notified, and the audit log records the assignment (`import.author_assign`). Under *Assigned names*, *Undo the assignment* shows the name again on its entries that still exist (`import.author_unassign`). A plugin whose entries took part (comments) must be on for that. Deleting an account also deletes its assignments; its versions then have no author, as for every deleted account.
Changed answers or choices need a new test run. *Import* then writes as the test run showed: categories, pages with all their versions (author and time from the source) and, if chosen, drafts and the trash. People are matched by user name or by a confirmed e-mail address. Versions of a person without an account show the name from the source and stand with the person who created the target category. An import sends no notifications, webhooks or e-mails. If the import stops (for example when a node restarts), it goes on by itself or with *Import* again; nothing is written twice. Imported versions are not thinned out or deleted by age for `core.import.keep_days` days (expert setting, default 365). **Rights:** by default the rights of the category the import goes into apply, as for every new category. With *Carry over the rights of the source* a category gets the rules of the source, and a page gets rules only when the source restricted it: restricted for viewing, only the people named see it; restricted for editing, everybody keeps reading it and only the people named edit it. Named permissions of the source (reading or writing comments …) come with the rules; a restricted page keeps for the people named the named permissions they have on the category. Nobody gets more than in the source, and you can only give rights you have yourself; people without an account get no rights. What cannot be given is named in the result. **Groups:** a group of the file is matched by its name to exactly one group of the site or of the target category; such a group is used and not changed. Otherwise it is created with the members that have an account: as a group of the target category (valid below it too, managed by those who manage the members there), or on the top level as a group of the site (needs the permission to manage groups). Its description names the import file. **Files and comments:** files come with all their versions (author and time from the source) and are attached to their page; they pass the checks of an upload and count against the upload quota of the person they belong to in the source (with an account), not against yours. Comments keep their thread, author and time; people without an account show their name. A comment on a piece of text becomes a comment of the page with the text as a quote; closed ones only with *Carry over closed comments on a piece of text too*, then marked as resolved. Comments on files are not carried over (the wiki has none). The import sends no notifications. **Watches, favourites and likes** are carried over unless you untick *Carry over watches, favorites and likes*: only for people with an account and only on what that person may see here after the import (with the rights the import gives), as if they had set them themselves; a like becomes the reaction 👍, nobody is notified. Watches of a category include its subcategories, at once and as a link, as every new watch. The result counts those not carried over with the reason (no account, not visible, not imported, refused by a limit or a blocked emoji). Marks on files and watches or favourites of comments are named as not imported yet (the wiki has none). **Links:** after all entries, links to pages, categories, files and people, and the pages and sources named in blocks, get the addresses of this wiki, in every imported version and comment; a person with an account becomes a mention, without one the name stays as text. A link to something the file did not import keeps its old address and is listed under *To look at after the import*, with lists whose question the wiki could not ask in full and placeholders of the source. A list none of whose sources was imported becomes a placeholder. **Properties:** the properties of a page come with the keys of the file; the test run shows the type found for each (a date, a person, a page, a status, else formatted text). A status gets a definition in its category with all its values and colours. Fields the source did not show its readers are listed after the test run: unticked, they are kept only for the people who may edit the page, who can show or remove them in its properties; ticked, everybody who may see the page sees them. **Templates** of a space become templates of its category, templates of the whole source templates for everybody (with the permission for that); their links lead to the imported pages. Their variables are kept as blocks *Template variable*; creating a page from the template asks for their values. **Old addresses** with a path become redirects of the plugin *search engines* to the imported page or category (you need the permission to manage redirects); a path that is an address of the wiki or of a page is refused. **Old identifiers** (numbers, titles and space keys of pages and spaces) are kept, so that old links of the source system lead to the imported page; whoever may not see the page is led to its lasting link, never to its title. *Old identifiers* on the import page lists them by source system with the forms of old addresses; *Delete old identifiers* removes those of a system when nobody uses the old links any more (the imported pages stay; the audit log notes it). **Undo:** *Undo the import …* on the report page of a written import shows what would be removed and removes the import as a whole, as long as nothing it wrote was edited since (a new version or draft, something added in its categories, changed settings, files, comments, properties, templates or rights, one of its groups used elsewhere; reactions, watches and favorites do not count). Otherwise the dialog lists what changed and nothing is removed. The categories go to the trash with everything in them and can be restored from there; templates, redirects (needs the plugin *search engines*), old identifiers and the groups the import created are deleted, each with what it was in the audit log. The import file can then be imported again. You need the rights to delete the categories, templates and groups. **Report:** *Report as PDF* and *Report as CSV* on the report page download everything the page shows, with links; when an import is written or stops, you get a notification with the link. **Calendars** become calendars in their categories (a collection of calendars a calendar with them as sources, a restricted calendar one only the people named see) with their events, series and changed occurrences, unless you untick *Carry over calendars and events*. Nobody is notified, invited or reminded; invited people with an account are entered as interested. Subscriptions of addresses outside come only with *Carry over subscriptions of addresses outside*, because the address can hold a secret and the wiki calls it. The rest of the file follows in the next steps; the result names it as not imported yet.

## Demo content and reset

Under *Administration → Demo* (administrators only) **Create demo** creates a space "Demo: Enterprise Wiki"
(key `DEMO`, short URL `/demo`) with three ways into the wiki (while it is built, the page says "The demo is being created …";
after a few seconds a note says that it takes a while, with *OK* to close it – the demo is created in any case):

- **Example company** ("Enterprise IT Services", a fictional IT service company): an intranet the way a company uses it – start
  page with quick links, news (blog with a comment, @mention and reaction), events with registration and a series,
  teams (team page, decision log, tasks in the text, calendar of the teams, shared notes), handbook (element type
  *Handbook*), knowledge base (FAQ with instant search), forms and workflows (holiday request decided by the team
  lead and entered in the calendar, internal job application with a CV, pre-check by HR, decision of the team
  lead and the answer as a pop-up in the wiki, device request, onboarding, idea box with public results, contact form, further
  workflows with triggers), projects (properties, project database, reports), documents (classified confidential,
  PDF view-only with watermark, Word file for the office program, a page with rights of its own) and categories as
  cards, a table and "all on one page". A short hint "How this works" explains each feature where it is used and
  links to the matching station of the tour. The demo accounts of the team leads decide requests; so that you can
  play the holiday request and the job application through yourself, the administrator account that creates the
  demo belongs to the groups "Demo: Verwaltung" and "Demo: Teamleitung" as long as the demo exists.
- **Tour of the features**: one station per feature, each a page that is always built the same way – what it is,
  *How it is done* (the steps), *What it looks like* (the result live on the page), *What it is good for* and, if
  needed, *Good to know*. A *Handbook* on the start page of the category shows the stations as chapters: all are in
  its navigation, and *Previous* and *Next* at the end of every station lead to the station before and after. The station *Menus,
  placement and carousel* says for every part outside the pages (menu, block "Reception", light and dark, carousel,
  handbook) what it shows, where it is placed and where to change it.
- **University (example)**: the staff portal of a fictional university in the shipped template of data "Wiki /
  University" (a menu bar in the main colour, headings as bars, the pages of the area beside the content): a start
  page with announcements, quick access, events and the latest changes, an organisation handbook with a search and
  its topics as cards, and a guide with a table of contents. For the template the area gets the blocks of the frame of
  the website (menu, search, user menu, page tree, footer) as placements of the category; **Remove demo** deletes them
  with the area.

What a disabled plugin needs is left out (also its station); the message after creating names the parts left out
(in the API the field `skipped` of the answer to `POST /api/v1/admin/demo`). A test checks the minimum rules of the
demo: every page in German and English, no block errors, no dead links, only addresses of the demo company (`enterpriseit.local`, never valid on the internet), no English text in the German version,
every station with the same structure and no gap in the order; the browser tests check every page with axe, light
and dark.

- **Start page:** The demo makes its page *Enterprise Wiki at a glance* the start page of the site (short URL
  `/welcome`, in a wiki with German as default language `/willkommen`, template "CMS modern"): what makes visitors
  curious, uses (intranet, handbook, knowledge base, forms and workflows, university, website) as ways into the
  matching place of the demo, the highlights and the three ways into the demo – without path, page details and
  comments. **Remove demo** restores the previous start page, unless it was changed meanwhile under
  *Administration → Settings*.
- The **demo accounts** (`demo-anna`, `demo-ben`, …) have no sign-in (provider `demo`), no e-mail address
  and do not count for the license.
- **Visitor account** (option when creating, off by default; decision of the project owner, 03.12.2026): guests only
  ever get *View*. For a public demo, the account `demo` with the password `demo` lets visitors try more: it is in
  the group "Demo: Besucher", which may create and edit pages in the demo area (template *Editor*). The sign-in page
  shows the access with a button that fills it in (`GET /api/v1/auth/demo-visitor`, public). The password is known
  to all, so the server protects the account itself: password, profile, alias, e-mail addresses, API, SSH and feed
  keys, sign-in methods and notifications cannot be changed, and its sessions are not listed (they are the devices of
  other visitors). Only the inbox, watches and the consent to the privacy policy can be changed. Failed sign-ins never
  lock it. The account does not count for the license and goes with the demo. If a person with this user name
  exists already, the demo is created without it.
- **Build anew** removes the demo and creates it again, with the visitor account if it had one
  (`POST /api/v1/admin/demo/rebuild`). It runs with the rights of the administrator who created the demo; if that
  person is no administrator any more, it is refused. **Every day:** with `demo.rebuild_at: "03:00"`
  (*Administration → Demo → Build anew every day*, `PUT /api/v1/admin/demo/settings`) the job `demo.rebuild` does
  this once a day at that time of the server (a missed time follows the same day; in a cluster only once). Off by
  default. Creating, removing and building anew never overlap: a second request waits until the first is done
  (also by hand while the daily rebuild runs, and across the nodes of a cluster). While one runs, the status says so
  (`busy` in `GET /api/v1/admin/demo`; the page shows "The demo is being built right now …" and shows the result when it is done).
- Everything the demo creates is noted in `demo_objects`. **Remove demo** deletes exactly that, completely:
  content with versions, translations, addresses, comments, reactions, favourites, notifications,
  media and stored files, accounts and groups of the demo and their entries in the audit log. Own content
  stays untouched – but own pages you created in demo categories disappear with them.

**Reset the site to the first start** (on the same page) deletes all content, media, files, versions, the
trash, the audit log and the settings of the site. What remains is your administrator account, the roles and the
welcome page – as after `ewiki setup`. Instance settings, address, languages, e-mail delivery, name of the site and
license remain. With several sites with shared accounts, the accounts remain (they belong to all sites).
Confirmation: type the name of the site and (with a local account) your own password; with API keys this is not
possible. Afterwards you sign in again. Make a backup first!

```bash
ewiki demo status
ewiki demo create --as admin --visitor
ewiki demo rebuild --as admin
ewiki demo settings --as admin --rebuild-at 03:00
ewiki demo remove
ewiki demo reset-site --as admin --confirm "Enterprise Wiki"
```

## Maintenance mode

For work on the server – for example moving it – administrators set the wiki to **read-only** or **closed** under *Administration → Maintenance* (or `ewiki maintenance set`, see [configuration.md](configuration.md#maintenance)). Read-only: everybody reads, only administrators change, a bar on every page says so with your message and the expected end. Closed: others see only that message and the way to sign in. Background jobs wait by default, so a copy of the database taken now is complete and sends no e-mail twice after the move. The mode does not end by itself: switch it off when done.

Moving the server: switch on read-only, copy database and data directory, start the new server (still read-only, the setting moves with the configuration), check it, point the address to it, switch maintenance off.

## Maintenance tasks

Every hour the following runs automatically (in a cluster only on one instance):

- delete expired sessions, SSH challenges and SSO requests,
- remove files that nothing refers to any more: no version, draft or template of an element and no setting (older than one day),
- apply retention rules (old versions, trash, log, see [configuration.md](configuration.md#retention)).

Background jobs also run (list and "run now" under *Administration → E-mail*, through the API `GET /api/v1/admin/jobs`, `POST /api/v1/admin/jobs/{name}/run`):

| Job | Interval | Task |
|---|---|---|
| `mail` | 10 s (and at once for new messages) | send e-mails from the outbox: per recipient, temporary errors retried without limit |
| `mail.bounces` | 5 min | read the bounce mailbox through IMAP and assign bounces (only when `mail.bounce` is set up) |
| `plugin.mail.fetch` | 1 min | read the mailbox `mail.inbound` through IMAP and store each e-mail to plugins with its decision (only when set up) |
| `plugin.mail.deliver` | 1 min | hand stored e-mails to the plugins, retried with a growing wait; remove old entries of the list |
| `plugin.calendar.deliver` | 1 min | write events into the calendars people chose, retried with a growing wait |
| `watch` | 30 s | send collected changes to watched categories and pages as one e-mail per person (after 2 minutes of quiet) |
| `content.events.reminders` | 1 min | event reminders to registered and interested people |
| `mail.cleanup` | 6 h | delete sent e-mails after `retention.mail_days` |
| `search.changes.cleanup` | daily | shorten the change log for external search engines (30 days) |
| `data.rebuild` | 1 min | build the data for reports (for example decisions) of kinds that are new or have a new version, from the latest versions of the pages, 200 pages per step; *Administration → Data for reports* shows the state and starts it again |
| `workflow.process.timers` | 30 s | continue waiting times and webhooks of workflows, reminders for overdue tasks |
| `search.external.sync` | 10 s | synchronise the external search index (only when configured) |
| `updates.check` | daily (and 3 s after the start) | check for updates of the core and the plugins (`plugins.updates.check`); in Docker the notice for the update helper |

In cluster mode each job only runs on one instance at a time (advisory lock).

## Cluster network

In mode `cluster` the nodes share the database. With the cluster network they also connect to each other, so people editing the same page at different nodes see each other.

- **Settings** (only in `config.yaml`): `cluster.listen` (the port for the other nodes, e.g. `:7443`), `cluster.advertise` (how the others reach this node, `host:port`) and `cluster.dir` (the folder of the node's key and certificate, readable only by the wiki).
- **Security:** TLS 1.3 only, with the hybrid post-quantum key exchange X25519MLKEM768, and certificates of the cluster's own authority (ML-DSA-65, NIST FIPS 204) on both sides. Every node accepts only nodes listed and not revoked. No rights of people travel: every node checks its own visitors.
- **Firewall:** open `cluster.listen` only between the nodes.
- **A new node joins:** in *Administration → Cluster* (instance administrators) or with `ewiki cluster token`, make a token (10 minutes, once). On the new node, with its `config.yaml`, run `ewiki cluster join TOKEN`: the node makes its key in `cluster.dir`, the key never leaves it. Certificates last 30 days and renew themselves after 20.
- **Revoke:** *Administration → Cluster* or `ewiki cluster revoke ID`; the other nodes no longer accept it within seconds.
- **A node fails:** its editors vanish from the list of the others within 6 seconds; their browsers connect to another node and nothing is lost.
- `ewiki cluster nodes` lists the nodes with their last sign of life and the validity of their certificate.
- **Methods** (*Administration → Cluster* or `ewiki cluster security KEX[,KEX] SIGNATURE`, stored as `cluster_security`): the key exchanges in order of preference (X25519MLKEM768 by default, SecP256r1MLKEM768, SecP384r1MLKEM1024, MLKEM1024) and the signature method (ML-DSA-65 by default, ML-DSA-44, ML-DSA-87). Only post-quantum methods of the Go standard library. A new key exchange holds for the next connections. A new signature method takes effect with **Renew the authority** (`ewiki cluster authority`): the nodes get new keys and certificates within seconds, the old authority stays trusted for 30 days.

## Logs and monitoring

- Logs go to stderr, so with systemd into the journal (`journalctl -u enterprisewiki -f`). JSON format with `EWIKI_LOG_FORMAT=json`, more details with `EWIKI_LOG_LEVEL=debug`.
- `GET /healthz` reports that the process runs. `GET /readyz` also checks the database (for load balancers and Kubernetes).
- The audit log of all changes (users, permissions, content, settings, plugins) is under *Administration → Log* or `GET /api/v1/admin/audit/search` (`ewiki audit search`).

## Performance and scaling

- Permission checks need no database access (snapshot in memory, invalidated on changes).
- Sessions and API keys are kept in memory for 30 seconds. Sign-out and permission changes clear the cache at once, on all cluster instances too.
- Static files have content hashes in their names and are cached for one year. They can be delivered through a CDN.
- Scale horizontally: more instances in mode `cluster`, PostgreSQL with PgBouncer or read replicas.
- Public wikis/websites: switch on the guest cache (`cache.enabled`, see [configuration.md](configuration.md#cache)). Pages then come from memory for guests, without database access.
- E-mail in large amounts: several hundred notifications to thousands of recipients each per day are no problem. About 1,000 recipients per second were measured against a local SMTP server with 4 connections. In practice the mail server or provider limits this, so adjust `mail.concurrency` and possibly `mail.rate_per_minute` to its limits. Watch: `ewiki mail status` (field `oldest_pending`) or the warning under *Administration → E-mail*.
