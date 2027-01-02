-- Enterprise Wiki accounts: users, groups, role definitions, SSH keys.
--
-- Created in the shared schema (public) for all sites with shared accounts,
-- and additionally in the schema of each site with separate accounts
-- (sites.accounts = 'separate'), before that site's own tables, so their
-- foreign keys point to the site's own accounts.
-- ---------------------------------------------------------------- identities
-- SCIM 2.0 clients (Entra ID, Okta, ...) that provision users and groups;
-- only the hash of the bearer token is stored
CREATE TABLE scim_clients (
    id           bigserial PRIMARY KEY,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 100),
    provider     text NOT NULL,                     -- sign-in the provisioned people use (oidc, oidc-entra, ...)
    subject_from text NOT NULL DEFAULT 'userName' CHECK (subject_from IN ('userName', 'externalId')),
    on_delete    text NOT NULL DEFAULT 'disable' CHECK (on_delete IN ('disable', 'delete')),
    token_hash   bytea NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);

CREATE TABLE users (
    id             bigserial PRIMARY KEY,
    username       text NOT NULL,                 -- login name inside its provider
    provider       text NOT NULL DEFAULT 'local', -- auth provider id (local, ldap, oidc, ...)
    subject        text NOT NULL,                 -- stable id inside the provider
    display_name   text NOT NULL DEFAULT '',
    email          text NOT NULL DEFAULT '',
    password_hash  text,                          -- only for provider 'local'
    language       text NOT NULL DEFAULT '',
    -- the time zone the person chose (IANA name, checked by the server);
    -- empty: the time zone of the wiki
    time_zone      text NOT NULL DEFAULT '' CHECK (length(time_zone) <= 64),
    disabled       boolean NOT NULL DEFAULT false,
    -- who disabled the account: '' (an administrator) or 'directory' (the
    -- directory sync; it enables the account again when it reappears)
    disabled_by    text NOT NULL DEFAULT '' CHECK (disabled_by IN ('', 'directory')),
    failed_logins  int NOT NULL DEFAULT 0,
    locked_until   timestamptz,
    -- wrong answers of a second factor, counted per account (a correct
    -- password does not reset them, a correct answer does)
    mfa_failures     int NOT NULL DEFAULT 0,
    mfa_locked_until timestamptz,
    attributes     jsonb NOT NULL DEFAULT '{}',
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now(),
    last_login_at  timestamptz,
    -- personal settings of the user interface (keys see auth.Prefs)
    prefs          jsonb NOT NULL DEFAULT '{}',
    -- e-mail preferences per kind, e.g. {"tasks": true, "comments": false}; missing keys mean "on"
    notify         jsonb NOT NULL DEFAULT '{}',
    -- the values of the user fields (user_fields; key -> text) and of the
    -- profile photo (photo, photo_visibility, email_hidden), maintained by
    -- the person or admins, or by a sign-in provider for the fields it
    -- maps (field_sources)
    profile        jsonb NOT NULL DEFAULT '{}',
    -- who set a field last when it was not the person or an admin: key ->
    -- the provider ("ldap", "oidc:corp", "scim"); such a field is locked
    -- in the profile (like alias_source)
    field_sources  jsonb NOT NULL DEFAULT '{}',
    -- optional wiki user name (unique, also for signing in); set by the
    -- person, an administrator or a sign-in provider (alias_source)
    alias          text CHECK (alias ~ '^[A-Za-z0-9][A-Za-z0-9._-]{1,63}$'),
    alias_source   text NOT NULL DEFAULT '',
    -- provisioned by a SCIM client (and its id for the person)
    scim_client    bigint REFERENCES scim_clients(id) ON DELETE SET NULL,
    external_id    text NOT NULL DEFAULT '',
    -- the visitor account of the demo (password "demo", known to all): it
    -- cannot change its password, profile, addresses, keys or sign-in
    -- methods, sees no sessions and is never locked by failed sign-ins
    demo_visitor   boolean NOT NULL DEFAULT false,
    -- upload quota of the account in MB (0: no limit); NULL: from its
    -- roles, else the default (core.accounts.upload_quota_mb)
    upload_quota_mb bigint CHECK (upload_quota_mb >= 0),
    -- 'person', or 'plugin': the technical account of an SDK plugin
    -- (provider 'plugin', user name and subject its plugin id; decision of
    -- the project owner, 09.12.2026). It acts only with the grants the
    -- administrator confirmed for the plugin, never with permissions of
    -- the wiki: it is always disabled (so every path that looks for people
    -- leaves it out), cannot sign in and never gets groups, roles, keys or
    -- rules (trigger refuse_plugin_account).
    kind           text NOT NULL DEFAULT 'person' CHECK (kind IN ('person', 'plugin')),
    CHECK ((kind = 'plugin') = (provider = 'plugin')),
    CHECK (kind <> 'plugin' OR (disabled AND password_hash IS NULL AND email = '' AND alias IS NULL
        AND NOT demo_visitor AND scim_client IS NULL AND username = subject)),
    UNIQUE (provider, subject),
    UNIQUE (provider, username),
    CHECK (username ~ '^[A-Za-z0-9._@+-]{1,128}$')
);

CREATE UNIQUE INDEX users_alias ON users(lower(alias)) WHERE alias IS NOT NULL;

CREATE TABLE groups (
    id          bigserial PRIMARY KEY,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    source      text NOT NULL DEFAULT 'local',
    created_at  timestamptz NOT NULL DEFAULT now(),
    scim_client bigint REFERENCES scim_clients(id) ON DELETE SET NULL,  -- managed by a SCIM client
    external_id text NOT NULL DEFAULT '',
    -- a group of a category (decision of the owner, 04.12.2026): managed by
    -- those with the part core.categories.members there, always local, never
    -- with roles; usable in that category (scope category), also below it
    -- (subtree) or everywhere (global, core.groups.publish). The category
    -- lies in the schema of a site: its site_categories row (see the site
    -- schema, category_groups) removes the group with the category.
    category_site text,
    category_id   bigint,
    scope         text,
    CHECK ((category_id IS NULL) = (category_site IS NULL) AND (category_id IS NULL) = (scope IS NULL)),
    CHECK (scope IS NULL OR scope IN ('category', 'subtree', 'global')),
    CHECK (category_id IS NULL OR (source = 'local' AND scim_client IS NULL))
);
-- names of the groups of the site are unique (sign-in providers and
-- directories find their groups by name, never a group of a category);
-- those of a category only within it
CREATE UNIQUE INDEX groups_name ON groups(name) WHERE category_id IS NULL;
CREATE UNIQUE INDEX groups_category_name ON groups(category_site, category_id, lower(name)) WHERE category_id IS NOT NULL;

-- The fields of every user account, defined by the administration
-- (decision of 30.12.2026): placeholders {{person.<key>}} everywhere, the
-- mapping of sign-in providers and the business card use them. A field
-- that is removed is archived: hidden everywhere, its values kept, until
-- it is restored or purged on purpose. The defaults are rows like any
-- other (builtin: their labels come from the translations).
CREATE TABLE user_fields (
    key         text PRIMARY KEY CHECK (key ~ '^[a-z][a-z0-9_]{1,39}$' AND key NOT IN ('display_name', 'email', 'username', 'id', 'photo', 'photo_visibility', 'email_hidden')),
    labels      jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(labels) = 'object' AND length(labels::text) <= 2000),
    help        jsonb NOT NULL DEFAULT '{}' CHECK (jsonb_typeof(help) = 'object' AND length(help::text) <= 4000),
    type        text NOT NULL DEFAULT 'text' CHECK (type IN ('text', 'textarea', 'email', 'url', 'phone', 'date', 'select')),
    options     jsonb NOT NULL DEFAULT '[]' CHECK (jsonb_typeof(options) = 'array' AND jsonb_array_length(options) <= 100),
    max_length  int NOT NULL DEFAULT 200 CHECK (max_length BETWEEN 1 AND 4000),
    required    boolean NOT NULL DEFAULT false,
    -- who sees the value: only the person and who manages accounts, the
    -- signed-in people who may open people, or everybody
    visibility  text NOT NULL DEFAULT 'users' CHECK (visibility IN ('nobody', 'users', 'public')),
    -- who may change it: the person, or only who manages accounts
    editable_by text NOT NULL DEFAULT 'self' CHECK (editable_by IN ('self', 'admins')),
    sort        int NOT NULL DEFAULT 0,
    builtin     boolean NOT NULL DEFAULT false,
    archived_at timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
-- job title and department are public, as team pages always showed
-- them to guests; the other fields are for signed-in people (team pages
-- made public show them to guests too, see plugins/content_team)
INSERT INTO user_fields (key, sort, builtin, max_length, type, visibility) VALUES
    ('title_before', 10, true, 100, 'text', 'users'), ('first_name', 20, true, 200, 'text', 'users'), ('last_name', 30, true, 200, 'text', 'users'),
    ('title_after', 40, true, 100, 'text', 'users'), ('job_title', 50, true, 200, 'text', 'public'), ('department', 60, true, 200, 'text', 'public'),
    ('phone', 70, true, 200, 'phone', 'users'), ('mobile', 80, true, 200, 'phone', 'users'), ('office', 90, true, 200, 'text', 'users'),
    ('about', 100, true, 2000, 'textarea', 'users');

CREATE TABLE roles (
    id          bigserial PRIMARY KEY,
    name        text NOT NULL UNIQUE,
    description text NOT NULL DEFAULT '',
    is_admin    boolean NOT NULL DEFAULT false,   -- superadmin: bypasses all ACL checks
    created_at  timestamptz NOT NULL DEFAULT now(),
    permissions text[] NOT NULL DEFAULT '{}',     -- global permissions (package perm)
    -- upload quota of the role's members in MB (0: no limit); NULL: the
    -- role sets none. The largest value of a person's roles counts.
    upload_quota_mb bigint CHECK (upload_quota_mb >= 0)
);

CREATE TABLE user_groups (
    user_id  bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    group_id bigint NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    source   text NOT NULL DEFAULT 'local',
    PRIMARY KEY (user_id, group_id)
);
CREATE INDEX user_groups_group ON user_groups(group_id);

-- runs of the directory sync (users and groups from LDAP/AD and other
-- directories without a sign-in); the newest 100 per provider are kept
CREATE TABLE directory_sync_runs (
    id           bigserial PRIMARY KEY,
    provider     text NOT NULL,
    dry_run      boolean NOT NULL,
    status       text NOT NULL CHECK (status IN ('ok', 'failed', 'refused')),
    triggered_by text NOT NULL DEFAULT '',          -- user name or 'schedule'
    started_at   timestamptz NOT NULL,
    finished_at  timestamptz NOT NULL DEFAULT now(),
    summary      jsonb NOT NULL DEFAULT '{}',
    error        text NOT NULL DEFAULT ''
);
CREATE INDEX directory_sync_runs_provider ON directory_sync_runs(provider, started_at DESC);

-- Personal feed keys: feed readers and calendar apps cannot sign in, so a
-- feed link carries a key with the rights of its person. Only the SHA-256 of
-- a key is stored; the link is shown once, when it is made. A person may have
-- several (one per feed reader), each with a name, and delete each one.
CREATE TABLE feed_keys (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    prefix       text NOT NULL,              -- the start of the key, to recognise a link
    token_hash   bytea NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);
CREATE INDEX feed_keys_user ON feed_keys(user_id, created_at DESC);

CREATE TABLE ssh_keys (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL,
    public_key   text NOT NULL,
    fingerprint  text NOT NULL UNIQUE,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz
);

-- ---------------------------------------------------------------- e-mail addresses and linked sign-ins
-- A user has one or more e-mail addresses; a confirmed address belongs to
-- exactly one user. users.email mirrors the primary address.
CREATE TABLE user_emails (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    email       text NOT NULL CHECK (email = lower(email) AND length(email) BETWEEN 3 AND 254 AND position('@' in email) > 1),
    verified    boolean NOT NULL DEFAULT false,
    is_primary  boolean NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    verified_at timestamptz,
    scim        boolean NOT NULL DEFAULT false,   -- delivered by a SCIM client (removed when it no longer sends it)
    UNIQUE (user_id, email)
);
CREATE UNIQUE INDEX user_emails_verified ON user_emails(email) WHERE verified;  -- one owner per confirmed address
CREATE UNIQUE INDEX user_emails_primary ON user_emails(user_id) WHERE is_primary;
CREATE INDEX user_emails_email ON user_emails(email);

-- local accounts people asked for themselves, waiting for the confirmation
-- link: the account is created only when the link is used (only the hash of
-- the token and of the password are stored)
CREATE TABLE registrations_pending (
    token_hash    bytea PRIMARY KEY,
    email         text NOT NULL,
    display_name  text NOT NULL,
    language      text NOT NULL DEFAULT '',
    password_hash text NOT NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    expires_at    timestamptz NOT NULL
);
CREATE INDEX registrations_pending_email ON registrations_pending(email);

-- links of "Forgot your password?" (only the hash of the token is stored;
-- valid for one hour, used once)
CREATE TABLE password_resets (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    created_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL
);
CREATE INDEX password_resets_user ON password_resets(user_id);

-- confirmation links (only the hash of the token is stored)
CREATE TABLE email_tokens (
    token_hash bytea PRIMARY KEY,
    email_id   bigint NOT NULL REFERENCES user_emails(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

-- further sign-ins of a user (the first one is users.provider/subject)
CREATE TABLE user_identities (
    provider      text NOT NULL,
    subject       text NOT NULL,
    user_id       bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    username      text NOT NULL DEFAULT '',
    created_at    timestamptz NOT NULL DEFAULT now(),
    last_login_at timestamptz,
    PRIMARY KEY (provider, subject)
);
CREATE INDEX user_identities_user ON user_identities(user_id);

-- sign-ins waiting for confirmation with the existing account (same e-mail
-- address, provider not trusted for automatic linking)
CREATE TABLE identity_links (
    token_hash bytea PRIMARY KEY,
    provider   text NOT NULL,
    subject    text NOT NULL,
    username   text NOT NULL,
    email      text NOT NULL,
    expires_at timestamptz NOT NULL
);

-- ---------------------------------------------------------------- changes
-- Change log of accounts: every way a person is created, disabled,
-- deleted or put into a group (administration, SCIM, sign-in providers,
-- LDAP) is recorded here by triggers; each site turns it into the events
-- user.* and group.* (webhooks, workflow triggers) within seconds. Personal
-- data is kept only for deleted people (name, no e-mail) and only for a
-- day: the details of everybody else are read when the event is sent.
CREATE TABLE identity_changes (
    seq          bigserial PRIMARY KEY,
    event        text NOT NULL,
    user_id      bigint NOT NULL,
    group_id     bigint,
    username     text NOT NULL DEFAULT '',  -- user.deleted only
    display_name text NOT NULL DEFAULT '',  -- user.deleted only
    at           timestamptz NOT NULL DEFAULT now()
);

CREATE FUNCTION identity_changes_users() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    -- the account of a plugin is no person: no user.* events
    IF (TG_OP = 'DELETE' AND OLD.kind = 'plugin') OR (TG_OP <> 'DELETE' AND NEW.kind = 'plugin') THEN
        RETURN NULL;
    END IF;
    IF TG_OP = 'INSERT' THEN
        EXECUTE format('INSERT INTO %I.identity_changes(event, user_id) VALUES ($1,$2)', TG_TABLE_SCHEMA) USING 'user.created', NEW.id;
    ELSIF TG_OP = 'DELETE' THEN
        EXECUTE format('INSERT INTO %I.identity_changes(event, user_id, username, display_name) VALUES ($1,$2,$3,$4)', TG_TABLE_SCHEMA)
            USING 'user.deleted', OLD.id, OLD.username, OLD.display_name;
    ELSIF NEW.disabled IS DISTINCT FROM OLD.disabled THEN
        EXECUTE format('INSERT INTO %I.identity_changes(event, user_id) VALUES ($1,$2)', TG_TABLE_SCHEMA)
            USING CASE WHEN NEW.disabled THEN 'user.disabled' ELSE 'user.enabled' END, NEW.id;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER users_identity_changed AFTER INSERT OR UPDATE OF disabled OR DELETE ON users
    FOR EACH ROW EXECUTE FUNCTION identity_changes_users();

CREATE FUNCTION identity_changes_groups() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE r record; ev text;
BEGIN
    IF TG_OP = 'INSERT' THEN r := NEW; ev := 'group.member_added'; ELSE r := OLD; ev := 'group.member_removed'; END IF;
    -- nothing when the person or the group itself is being deleted (user.deleted covers it)
    EXECUTE format('INSERT INTO %1$I.identity_changes(event, user_id, group_id)
        SELECT $1, u.id, g.id FROM %1$I.users u, %1$I.groups g WHERE u.id = $2 AND g.id = $3', TG_TABLE_SCHEMA)
        USING ev, r.user_id, r.group_id;
    RETURN NULL;
END $$;
CREATE TRIGGER user_groups_identity_changed AFTER INSERT OR DELETE ON user_groups
    FOR EACH ROW EXECUTE FUNCTION identity_changes_groups();

-- ---------------------------------------------------------------- plugin accounts
-- The account of an SDK plugin (users.kind = 'plugin') never gets what
-- gives an account abilities or a way in: groups, sign-ins, keys, e-mail
-- addresses (here) and sessions, roles, rules, instance administration
-- (in the schema of each site and the shared schema). Checked in the
-- database, so no path of the code can forget it. TG_ARGV[0] names the
-- column with the account; with TG_ARGV[1] = 'subject' only rows whose
-- subject_type is 'user' are checked.
CREATE FUNCTION refuse_plugin_account() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE uid bigint;
BEGIN
    IF TG_NARGS > 1 AND TG_ARGV[1] = 'subject' AND to_jsonb(NEW)->>'subject_type' IS DISTINCT FROM 'user' THEN
        RETURN NEW;
    END IF;
    uid := (to_jsonb(NEW)->>TG_ARGV[0])::bigint;
    IF uid IS NOT NULL AND EXISTS (SELECT 1 FROM users WHERE id = uid AND kind = 'plugin') THEN
        RAISE EXCEPTION 'the account of a plugin has only the grants of the plugin (%)', TG_TABLE_NAME
            USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER user_groups_no_plugin BEFORE INSERT OR UPDATE ON user_groups
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER feed_keys_no_plugin BEFORE INSERT OR UPDATE ON feed_keys
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER ssh_keys_no_plugin BEFORE INSERT OR UPDATE ON ssh_keys
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER user_emails_no_plugin BEFORE INSERT OR UPDATE ON user_emails
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER password_resets_no_plugin BEFORE INSERT OR UPDATE ON password_resets
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER user_identities_no_plugin BEFORE INSERT OR UPDATE ON user_identities
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
