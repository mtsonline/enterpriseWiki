-- Enterprise Wiki shared schema (public)
--
-- Data of the whole instance: the sites and the instance administrators.
-- The shared accounts (identity/0001_identity.sql) are created here too.
-- Sign-in (providers, sessions) is configured per site.
CREATE EXTENSION IF NOT EXISTS ltree;

-- ---------------------------------------------------------------- sites
-- Sites of the instance; each has its own schema (site_<name>) with all
-- content tables. The site "main" always exists.
CREATE TABLE sites (
    name       text PRIMARY KEY CHECK (name ~ '^[a-z][a-z0-9_]{0,30}$'),
    title      text NOT NULL DEFAULT '',
    hostnames  text[] NOT NULL DEFAULT '{}',
    disabled   boolean NOT NULL DEFAULT false,
    -- shared: accounts of the instance (schema public); separate: own
    -- accounts in the site schema. Fixed when the site is created.
    accounts   text NOT NULL DEFAULT 'shared' CHECK (accounts IN ('shared', 'separate')),
    created_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO sites(name, title) VALUES ('main', '');

-- The settings that can be changed in the interface (internal/config,
-- database.go): one document per scope ('instance' or 'site:<name>'),
-- only what differs from the layers below; config.yaml lies on top. The
-- version guards against two changes at the same time and lets the other
-- nodes notice a change.
CREATE TABLE config_documents (
    scope      text PRIMARY KEY CHECK (scope = 'instance' OR scope ~ '^site:[a-z][a-z0-9_]{0,30}$'),
    doc        jsonb NOT NULL DEFAULT '{}',
    version    bigint NOT NULL CHECK (version > 0),
    changed_at timestamptz NOT NULL DEFAULT now()
);

-- The nodes and the fingerprint of their fixed values (config.yaml and the
-- file of a site, secrets left out): nodes with different files are shown
-- as a warning. A node reports at its start, after a change of a file and
-- every minute; entries older than a day are removed.
CREATE TABLE config_nodes (
    node     text NOT NULL CHECK (length(node) BETWEEN 1 AND 200),
    scope    text NOT NULL CHECK (scope = 'instance' OR scope ~ '^site:[a-z][a-z0-9_]{0,30}$'),
    file_sum text NOT NULL CHECK (length(file_sum) = 64),
    seen_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, node)
);

-- Instance administrators: manage sites, users, groups, roles and the license.
CREATE TABLE instance_admins (
    user_id    bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- never the account of an SDK plugin (refuse_plugin_account)
CREATE TRIGGER instance_admins_no_plugin BEFORE INSERT OR UPDATE ON instance_admins
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');


-- The own database of each SDK plugin (internal/plugindb): a PostgreSQL
-- database, a role and a schema in it, all three of the same name, made by
-- the wiki on the plugin's first start. A database of its own keeps the
-- plugin away from what PostgreSQL shares within one database without any
-- rights (LISTEN/NOTIFY, advisory locks). The password of the role is a
-- secret of the wiki (sealed like the other secrets, default plain); only
-- the wiki connects with it, the plugin reaches its database through the
-- wiki's socket. ready: database and schema exist (a database missing
-- after that is refused, never made anew empty). Kept when the plugin is
-- removed: nothing someone stored is lost.
CREATE TABLE sdk_plugin_db (
    plugin_id  text PRIMARY KEY CHECK (length(plugin_id) BETWEEN 1 AND 200),
    role_name  text NOT NULL UNIQUE CHECK (role_name ~ '^ewp_[0-9a-f]{24}$'),
    password   text NOT NULL,
    ready      boolean NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- The own file area of an SDK plugin (capability files@1,
-- internal/app/sdkfiles.go): one per plugin for the whole instance, like
-- its database. The content lies content-addressed below the storage of
-- the instance (sdk-files/ab/cd/<sha256>), apart from the files of the
-- sites; sdk_file_blobs knows every stored content, so the job
-- sdk.files.gc removes content no row points to without walking the
-- file system. No foreign key to the blobs: a key locks the blob row for
-- every write of the plugin (see file_refs). Kept when the plugin is
-- removed; deleting the plugin's data backs the area up first.
CREATE TABLE sdk_plugin_files (
    plugin_id    text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 200),
    path         text NOT NULL CHECK (octet_length(path) BETWEEN 1 AND 512 AND path !~ '(^/|/$|//|\\|(^|/)\.\.?(/|$)|[[:cntrl:]])'),
    hash         text NOT NULL CHECK (hash ~ '^[0-9a-f]{64}$'),
    size         bigint NOT NULL CHECK (size > 0),
    content_type text NOT NULL CHECK (length(content_type) BETWEEN 1 AND 255),
    created_at   timestamptz NOT NULL DEFAULT now(),
    modified_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, path)
);
CREATE INDEX sdk_plugin_files_hash ON sdk_plugin_files (hash);
CREATE TABLE sdk_file_blobs (
    hash       text PRIMARY KEY CHECK (hash ~ '^[0-9a-f]{64}$'),
    size       bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- Files of the area a plugin published to a site (Files.PublishFile,
-- manifest media_source; internal/app/sdkfilepublish.go). The site keeps
-- a copy among its files, checked there as an upload, and lists it in its
-- media library as the place "sdk:<id>" of the plugin (file_refs). hash is
-- the content the site has; pending says that the path has a content the
-- site does not have yet (set in the transaction that changes the path,
-- copied by the job sdk.files.publish); refused names why the site
-- refused the content. Deleting the path deletes its publications; the
-- list of the media library shows only places whose content is the
-- path's current one, so nothing deleted or replaced is shown meanwhile.
CREATE TABLE sdk_file_publications (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    plugin_id    text NOT NULL,
    path         text NOT NULL,
    site         text NOT NULL CHECK (length(site) BETWEEN 1 AND 100),
    hash         text CHECK (hash ~ '^[0-9a-f]{64}$'),
    pending      boolean NOT NULL DEFAULT true,
    refused      text NOT NULL DEFAULT '' CHECK (length(refused) <= 1000),
    published_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (plugin_id, path, site),
    FOREIGN KEY (plugin_id, path) REFERENCES sdk_plugin_files (plugin_id, path) ON DELETE CASCADE
);
CREATE INDEX sdk_file_publications_pending ON sdk_file_publications (id) WHERE pending;
CREATE INDEX sdk_file_publications_site ON sdk_file_publications (site, plugin_id);
CREATE INDEX sdk_file_publications_hash ON sdk_file_publications (hash) WHERE hash IS NOT NULL;

-- Short-lived addresses of files of the area for the browser of one person
-- (Files.FileLink): only the SHA-256 of the random token is kept; the link
-- serves exactly the content it was made for (hash), only to that person
-- on that site, until expires_at. The job sdk.files.gc removes old ones.
CREATE TABLE sdk_file_links (
    token_hash  text PRIMARY KEY CHECK (token_hash ~ '^[0-9a-f]{64}$'),
    plugin_id   text NOT NULL,
    path        text NOT NULL,
    hash        text NOT NULL,
    site        text NOT NULL,
    user_id     bigint NOT NULL,
    download    boolean NOT NULL,
    expires_at  timestamptz NOT NULL
);
CREATE INDEX sdk_file_links_expires ON sdk_file_links (expires_at);

-- Entries of the outboxes of SDK plugins the wiki has taken over
-- (internal/plugindb, outbox.go): written in the same transaction as the
-- entry's consequence. When the entry comes again (a crash between this
-- transaction and marking the entry done in the plugin's database), the
-- row shows that its consequence exists. Rows older than the plugin's
-- done entries are removed.
CREATE TABLE sdk_outbox_done (
    plugin_id text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 200),
    uid       uuid NOT NULL,
    done_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, uid)
);
CREATE INDEX sdk_outbox_done_at ON sdk_outbox_done (done_at);

-- Events for SDK plugins (concept 5.4a, "in"): one row per subscribing
-- plugin and change, written in the transaction of the change; removed
-- when the plugin acknowledged it, kept as failed after too many attempts.
-- Only ids, never content: the plugin asks with its own rights. One
-- table for all sites: an event id is unique for the plugin.
CREATE TABLE sdk_events (
    id          bigserial PRIMARY KEY,
    plugin_id   text NOT NULL,
    site        text NOT NULL,                  -- the site of the change
    type        text NOT NULL,                  -- core.element.updated ... or an event of a plugin
    object_kind text NOT NULL,                  -- element | category | person | a kind of the emitting plugin
    object_id   bigint NOT NULL,
    actor_id    bigint,                         -- no reference: the account may be gone
    payload     jsonb,                          -- events of plugins: checked against the schema of the emitter (manifest: emits)
    occurred_at timestamptz NOT NULL DEFAULT now(),
    state       text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'failed')),
    attempts    int NOT NULL DEFAULT 0,
    next_at     timestamptz NOT NULL DEFAULT now(), -- due again (after a retry or a missed acknowledgement)
    last_error  text NOT NULL DEFAULT ''
);
CREATE INDEX sdk_events_due ON sdk_events(plugin_id, next_at, id) WHERE state = 'open';
CREATE INDEX sdk_events_object ON sdk_events(plugin_id, site, object_kind, object_id, id);
-- Runs of the jobs of SDK plugins (manifest: jobs): the history the
-- administration shows, and the claim of a run. A run without finished_at
-- is running; the unique index lets only one node of a cluster start a
-- job for a site at a time (without holding a connection for the whole
-- run). A run older than its time limit is marked interrupted before the
-- next claim. The newest runs of each job are kept (sdkJobsKeep).
CREATE TABLE sdk_job_runs (
    id           bigserial PRIMARY KEY,
    plugin_id    text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 200),
    job          text NOT NULL CHECK (length(job) BETWEEN 1 AND 64),
    site         text NOT NULL,
    started_at   timestamptz NOT NULL DEFAULT now(),
    deadline     timestamptz NOT NULL,
    finished_at  timestamptz,
    manual       boolean NOT NULL DEFAULT false,
    dry_run      boolean NOT NULL DEFAULT false,
    started_by   bigint,                                -- the person of a run by hand; no reference: the account may be gone
    ok           boolean,
    summary      text NOT NULL DEFAULT '' CHECK (length(summary) <= 2000),
    error        text NOT NULL DEFAULT '' CHECK (length(error) <= 2000)
);
CREATE UNIQUE INDEX sdk_job_runs_running ON sdk_job_runs(plugin_id, job, site) WHERE finished_at IS NULL;
CREATE INDEX sdk_job_runs_latest ON sdk_job_runs(plugin_id, job, site, started_at DESC);
-- What SDK plugins still have to erase after a person was erased (the
-- guided erasure, privacy step 3 B): written in the transaction of the
-- erasure, asked again until each plugin confirms; then handle and e-mail
-- are emptied, the row stays as the record. No reference to users: the
-- account is gone.
CREATE TABLE privacy_erase_plugins (
    plugin_id   text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 200),
    user_id     bigint NOT NULL,
    handle      text NOT NULL DEFAULT '',          -- for the plugin; emptied once it confirmed
    email       text NOT NULL DEFAULT '',          -- likewise
    state       text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'done')),
    attempts    int NOT NULL DEFAULT 0,
    next_at     timestamptz NOT NULL DEFAULT now(),
    last_error  text NOT NULL DEFAULT '' CHECK (length(last_error) <= 2000),
    erased      bigint,                             -- what the plugin reported
    created_at  timestamptz NOT NULL DEFAULT now(),
    done_at     timestamptz,
    PRIMARY KEY (plugin_id, user_id)
);
CREATE INDEX privacy_erase_plugins_due ON privacy_erase_plugins(next_at) WHERE state = 'open';
-- Event types of a plugin whose events were removed unread after the
-- retention period (core.plugins.event_retention_days): the plugin is told
-- to sync them again fully, on every new stream until it says it did.
CREATE TABLE sdk_event_resync (
    plugin_id text PRIMARY KEY,
    types     text[] NOT NULL,
    since     timestamptz NOT NULL DEFAULT now()
);

-- Keys of the organization for packages of SDK plugins (plan P5b): a
-- package signed with one has the level "organization". Changed only
-- through an approved request of the main site (core.plugins.sdk.keys).
CREATE TABLE sdk_package_keys (
    key_id      text PRIMARY KEY CHECK (key_id ~ '^[0-9a-f]{64}$'),  -- SHA-256 of the key
    public_key  text NOT NULL,                                        -- base64: Ed25519 and ML-DSA-65
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    added_at    timestamptz NOT NULL DEFAULT now(),
    added_by    bigint,
    request_id  bigint                                                -- the request of the main site
);

-- Packages of SDK plugins handed in for installation (plan P5c). The file
-- lies in the file storage (<storage.path>/sdk-packages/files, by its
-- SHA-256); view is what the wiki read from it (manifest, files, level).
-- A package waits for an instance administrator; it never becomes active
-- by itself. Installing unpacks it below dir, with the grants and network
-- targets the administrator confirmed; at most one package of a plugin is
-- installing, active or disabled. A newer version of an installed plugin
-- is updating while it is installed over it (plan P5d); the version before
-- is then kept as previous (one per plugin, for going back), the one
-- before that is retired. A removed plugin keeps its data; its record is
-- removed. Refused, failed, retired and removed ones are deleted
-- after core.plugins.sdk_package_keep_days.
-- The newest revocation list of the project the wiki took (plan P5b,
-- part 3): one row; a list with a serial number not above this one is
-- refused, so the wiki never goes back to an older list. The signature is
-- checked again whenever the list is read.
CREATE TABLE sdk_revocations (
    id        int PRIMARY KEY CHECK (id = 1),
    serial    bigint NOT NULL CHECK (serial >= 1),
    issued    timestamptz NOT NULL,
    list      bytea NOT NULL,
    taken_at  timestamptz NOT NULL DEFAULT now(),
    taken_by  bigint
);

CREATE TABLE sdk_packages (
    id           bigserial PRIMARY KEY,
    plugin_id    text NOT NULL,
    version      text NOT NULL,
    sha256       text NOT NULL CHECK (sha256 ~ '^[0-9a-f]{64}$'),
    size         bigint NOT NULL CHECK (size > 0),
    level        text NOT NULL CHECK (level IN ('official', 'verified', 'organization', 'unsigned')),
    state        text NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'refused', 'installing', 'updating', 'active', 'disabled', 'previous', 'retired', 'removed', 'failed')),
    reason       text NOT NULL DEFAULT '',
    source       text NOT NULL CHECK (source IN ('upload', 'inbox')),
    view         jsonb NOT NULL,
    submitted_at timestamptz NOT NULL DEFAULT now(),
    submitted_by bigint,
    decided_at   timestamptz,
    decided_by   bigint,
    grants       text[] NOT NULL DEFAULT '{}',   -- confirmed grants other than net:
    net          text[] NOT NULL DEFAULT '{}',   -- confirmed network targets
    allow_internal boolean NOT NULL DEFAULT false,
    dir          text NOT NULL DEFAULT '',       -- where the package is unpacked
    stop_before  boolean NOT NULL DEFAULT false, -- updating in a cluster with migrations: every node stops the version before first
    error        text NOT NULL DEFAULT '',       -- why the installation failed
    verify       jsonb,                          -- the latest check with its examples (plan P5e): result, grants, version of the wiki, time; NULL: never checked
    tolerate_migrations jsonb NOT NULL DEFAULT '[]' -- migrations of the plugin's database this version lacks but runs with: set only by going back after a check proved it (plan P5e)
);
-- the same package waits at most once
CREATE UNIQUE INDEX sdk_packages_pending ON sdk_packages(sha256) WHERE state = 'pending';
CREATE INDEX sdk_packages_refused ON sdk_packages(decided_at) WHERE state IN ('refused', 'failed', 'retired', 'removed');
-- one installed package per plugin
CREATE UNIQUE INDEX sdk_packages_installed ON sdk_packages(plugin_id) WHERE state IN ('installing', 'active', 'disabled');
-- at most one update of a plugin at a time, one previous version kept
CREATE UNIQUE INDEX sdk_packages_updating ON sdk_packages(plugin_id) WHERE state = 'updating';
CREATE UNIQUE INDEX sdk_packages_previous ON sdk_packages(plugin_id) WHERE state = 'previous';

-- Cluster (plan P5c, part 4): every node of the cluster checks a package
-- being installed (the unpacked program against its sum, the manifest)
-- and reports here; the package is switched on only once every node that
-- runs reports it ready.
CREATE TABLE sdk_package_nodes (
    package_id bigint NOT NULL REFERENCES sdk_packages(id) ON DELETE CASCADE,
    node       text NOT NULL CHECK (length(node) BETWEEN 1 AND 200),
    ok         boolean NOT NULL,
    stopped    boolean NOT NULL DEFAULT false,  -- the node stopped the version before (stop_before)
    error      text NOT NULL DEFAULT '',
    at         timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (package_id, node)
);

-- ---------------------------------------------------------------- connections of SDK plugins of the instance
-- A connection of an SDK plugin for the whole instance (manifest:
-- connections, per_person false), made by an administrator. The
-- credentials are sealed with the place as AAD; the plugin never sees them.
CREATE TABLE plugin_connections_instance (
    plugin_id    text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    name         text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,39}$'),
    account      text NOT NULL DEFAULT '' CHECK (length(account) <= 320),
    scopes       text[] NOT NULL DEFAULT '{}',
    access       bytea NOT NULL,
    refresh      bytea,
    expires_at   timestamptz,
    status       text NOT NULL DEFAULT 'connected' CHECK (status IN ('connected', 'expired')),
    connected_by text NOT NULL DEFAULT '',
    connected_at timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, name)
);
-- Connections of the instance that went: revoked at the service by the
-- job plugin.connections.revoke (of the main site), then the row goes.
CREATE TABLE plugin_connection_revocations_instance (
    id         bigserial PRIMARY KEY,
    plugin_id  text NOT NULL,
    name       text NOT NULL,
    access     bytea NOT NULL,
    refresh    bytea,
    attempts   int NOT NULL DEFAULT 0,
    next_at    timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE FUNCTION plugin_connections_instance_revoke() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO plugin_connection_revocations_instance (plugin_id, name, access, refresh)
        VALUES (OLD.plugin_id, OLD.name, OLD.access, OLD.refresh);
    RETURN OLD;
END $$;
CREATE TRIGGER plugin_connections_instance_revoke AFTER DELETE ON plugin_connections_instance
    FOR EACH ROW EXECUTE FUNCTION plugin_connections_instance_revoke();

-- The OAuth 2.0 client of a connection at its service (its id and
-- secret), entered by an administrator; the secret is sealed and never
-- leaves the wiki (not to the plugin, not in an answer).
CREATE TABLE plugin_connection_clients (
    plugin_id     text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    name          text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,39}$'),
    client_id     text NOT NULL CHECK (length(client_id) BETWEEN 1 AND 512),
    client_secret bytea,
    updated_by    text NOT NULL DEFAULT '',
    updated_at    timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, name)
);

-- Limits of sending (decision of 08.12.2026): at most max recipients per
-- period, for all e-mail, per sender address or per source (the plugin or
-- part of the wiki that sent it); key '' with sender or source: each one
-- on its own. Over the limit, e-mail waits in the queue until the period
-- allows it again (nothing is dropped). For the whole instance: every site
-- sends through the same way of sending.
CREATE TABLE mail_limits (
    id             bigserial PRIMARY KEY,
    scope          text NOT NULL CHECK (scope IN ('all', 'sender', 'source')),
    key            text NOT NULL DEFAULT '' CHECK (length(key) <= 320 AND (scope <> 'all' OR key = '')),
    max            int NOT NULL CHECK (max BETWEEN 1 AND 100000000),
    warn_at        int NOT NULL DEFAULT 0 CHECK (warn_at >= 0 AND warn_at < max),
    period_seconds int NOT NULL CHECK (period_seconds BETWEEN 60 AND 2592000),
    enabled        boolean NOT NULL DEFAULT true,
    note           text NOT NULL DEFAULT '' CHECK (length(note) <= 500),
    created_by     bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- What a limit counted in one period (fixed windows from the epoch); warned
-- and reached: the administrators were told once in this window.
CREATE TABLE mail_limit_usage (
    limit_id     bigint NOT NULL REFERENCES mail_limits(id) ON DELETE CASCADE,
    key          text NOT NULL,
    window_start timestamptz NOT NULL,
    count        int NOT NULL DEFAULT 0 CHECK (count >= 0),
    warned       boolean NOT NULL DEFAULT false,
    reached      boolean NOT NULL DEFAULT false,
    PRIMARY KEY (limit_id, key, window_start)
);
CREATE INDEX mail_limit_usage_window ON mail_limit_usage(window_start);

-- ---------------------------------------------------------------- cluster network
-- (plan-cluster-relay-technik.md), shared by all sites of the instance
-- (one network per process): the authority that signs the certificates
-- of the nodes (its key sealed with the vault, place cluster_authorities:<id>;
-- a retired one is still trusted for a node lifetime while it is renewed),
-- the nodes with the fingerprint of their certificate, and the tokens to
-- join (only their hash, once, for minutes)
CREATE TABLE cluster_authorities (
    id         bigserial PRIMARY KEY,
    cert       bytea NOT NULL,
    key        bytea NOT NULL,
    algorithm  text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    retired_at timestamptz
);
CREATE TABLE cluster_nodes (
    id               bigserial PRIMARY KEY,
    addr             text NOT NULL,
    fingerprint      text NOT NULL,
    prev_fingerprint text,
    cert             bytea NOT NULL,
    authority_id     bigint NOT NULL REFERENCES cluster_authorities(id),
    seen_at          timestamptz,
    created_at       timestamptz NOT NULL DEFAULT now(),
    revoked_at       timestamptz
);
CREATE TABLE cluster_tokens (
    hash       bytea PRIMARY KEY,
    expires_at timestamptz NOT NULL,
    created_by bigint REFERENCES users(id) ON DELETE SET NULL,
    used_at    timestamptz
);
