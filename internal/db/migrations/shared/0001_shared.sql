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

