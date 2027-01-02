-- Enterprise Wiki site schema (site_<name>)
--
-- All tables of one site. Created in the site schema; shared tables
-- (users, groups, roles, sessions) are found through the search path.
-- Later changes are added as further migrations (NNNN_name.sql) once
-- installations are in use.

-- ---------------------------------------------------------------- sign-in (per site)
CREATE TABLE sessions (
    token_hash   bytea PRIMARY KEY,
    id           bigserial UNIQUE,                 -- shown to the user ("my sessions"); the token never is
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind         text NOT NULL DEFAULT 'web',      -- web | ssh
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    last_seen_at timestamptz NOT NULL DEFAULT now(),
    ip           text NOT NULL DEFAULT '',
    user_agent   text NOT NULL DEFAULT '',
    -- single sign-on: provider, its session (OIDC sid, SAML SessionIndex)
    -- and what it needs to end it (OIDC id token, SAML NameID)
    sso_provider text NOT NULL DEFAULT '',
    sso_subject  text NOT NULL DEFAULT '',
    sso_session  text NOT NULL DEFAULT '',
    sso_hint     text NOT NULL DEFAULT ''
);
CREATE INDEX sessions_sso ON sessions(sso_provider, sso_session) WHERE sso_provider <> '';
CREATE INDEX sessions_user ON sessions(user_id);
CREATE INDEX sessions_expires ON sessions(expires_at);

-- Factors being set up in the profile (state of the MFA plugin, 10 minutes)
CREATE TABLE mfa_enroll (
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    method     text NOT NULL,
    state      text NOT NULL,
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (user_id, method)
);

CREATE TABLE auth_challenges (
    nonce      text PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    expires_at timestamptz NOT NULL
);

-- Sign-ins waiting for the second factor (only the hash of the token is
-- stored); sso keeps what the session needs for single logout, data the
-- challenge state of the factors (e.g. WebAuthn session data)
CREATE TABLE mfa_pending (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    chain      text NOT NULL,                     -- sign-in provider whose factors apply
    passed     int NOT NULL DEFAULT 1,            -- factors passed (factor 1 included)
    last_factor int NOT NULL DEFAULT 1,           -- number of the last factor passed
    covered    int NOT NULL DEFAULT 0,            -- factor numbers up to this one covered (a factor counting two)
    sso        jsonb NOT NULL DEFAULT '{}',
    next       text NOT NULL DEFAULT '/',
    data       jsonb NOT NULL DEFAULT '{}',
    attempts   int NOT NULL DEFAULT 0,
    expires_at timestamptz NOT NULL
);

-- Password-less sign-ins in progress (passkeys): state of the method
CREATE TABLE passwordless_pending (
    token_hash bytea PRIMARY KEY,
    method     text NOT NULL,
    state      text NOT NULL,
    expires_at timestamptz NOT NULL
);

-- IDs of single-use messages of identity providers (OIDC logout token jti,
-- SAML LogoutRequest IDs): each is accepted once, on every instance
CREATE TABLE sso_replay (
    id         text PRIMARY KEY,
    expires_at timestamptz NOT NULL
);

-- Pending single sign-on logins (OIDC, SAML): state, nonce, PKCE verifier.
-- browser_hash binds the login to the browser that started it (the hash
-- of a token in a cookie of that browser): a callback URL taken from one
-- browser does not sign in another one (login CSRF).
CREATE TABLE sso_states (
    state      text PRIMARY KEY,
    provider   text NOT NULL,
    browser_hash bytea NOT NULL,
    nonce      text NOT NULL,
    verifier   text NOT NULL,
    next       text NOT NULL DEFAULT '/',
    data       jsonb NOT NULL DEFAULT '{}',
    expires_at timestamptz NOT NULL
);

-- ---------------------------------------------------------------- role assignments (per site)
CREATE TABLE user_roles (
    user_id bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    role_id bigint NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    source  text NOT NULL DEFAULT 'local',       -- synchronized from an identity provider
    PRIMARY KEY (user_id, role_id)
);

CREATE TABLE group_roles (
    group_id bigint NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    role_id  bigint NOT NULL REFERENCES roles(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, role_id)
);

-- global permissions of every signed-in user (no row = the declared defaults)
CREATE TABLE permission_defaults (
    subject     text PRIMARY KEY CHECK (subject IN ('authenticated')),
    permissions text[] NOT NULL,
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- ---------------------------------------------------------------- content
CREATE TABLE categories (
    id                 bigserial PRIMARY KEY,
    parent_id          bigint REFERENCES categories(id) ON DELETE RESTRICT,
    path               ltree NOT NULL,              -- ancestor ids incl. self, e.g. 1.7.42
    position           int NOT NULL DEFAULT 0,
    slug               text NOT NULL DEFAULT '',
    titles             jsonb NOT NULL DEFAULT '{}', -- {"en": "...", "de": "..."}
    descriptions       jsonb NOT NULL DEFAULT '{}',
    tags               text[] NOT NULL DEFAULT '{}',
    created_by         bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at         timestamptz NOT NULL DEFAULT now(),
    updated_at         timestamptz NOT NULL DEFAULT now(),
    deleted_at         timestamptz,
    deleted_by         bigint REFERENCES users(id) ON DELETE SET NULL,
    trash_root         boolean NOT NULL DEFAULT false, -- the object the user deleted
    feed               text NOT NULL DEFAULT 'off' CHECK (feed IN ('off', 'on', 'recursive')), -- Atom/RSS feed
    short_url          text,                          -- e.g. /kalender; unique with elements.short_url (checked by the application)
    short_only         boolean NOT NULL DEFAULT false, -- only the short URL (no readable path /… for this category)
    hidden             boolean NOT NULL DEFAULT false, -- not in navigation, menus, listings and search (e.g. folders for media)
    template           text NOT NULL DEFAULT '',       -- website template of this category and below ('' = inherited / site template)
    editor_tools       text[],                         -- buttons of the formatting toolbar here and below (NULL = inherited, {*} = all)
    space              jsonb NOT NULL DEFAULT '{}',    -- settings (content.Space): general ones (inherited), offered as template, owner of a personal space
    archived_at        timestamptz,                    -- archived: read-only for everybody, out of navigation and search
    classification     smallint CHECK (classification BETWEEN 0 AND 3), -- 0 public, 1 internal, 2 confidential, 3 strictly confidential; NULL = as above (the strictest above applies)
    watermark          text CHECK (watermark IN ('auto', 'off')),     -- files of confidential content: 'auto' viewer watermark, 'off' original; NULL = as above
    downloads          text CHECK (downloads IN ('auto', 'allow')),   -- strictly confidential files: 'auto' no download, 'allow' original download; NULL = as above
    -- translations of title and description (like elements): the original
    -- language, its revision (incremented when its texts change) and the
    -- revision of the original each translation is based on
    original_lang      text NOT NULL DEFAULT '',
    text_rev           int NOT NULL DEFAULT 1,
    translation_revs   jsonb NOT NULL DEFAULT '{}',   -- {"de": 3, "fr": 2}
    -- the category "Website" (category 0): beside the tree, its rules apply
    -- to every category without rules on its path (content.EnsureSiteCategory);
    -- it is never deleted, moved, archived, shown in the tree or a space
    site               boolean NOT NULL DEFAULT false,
    -- the category "Personal" (content.EnsurePersonalCategory): a top-level
    -- category that holds the personal spaces, one per person; it is never
    -- deleted, moved, copied or archived (decision of the project owner,
    -- 02.12.2026)
    personal_root      boolean NOT NULL DEFAULT false,
    -- retention of versions here and below (content.CategoryRetention;
    -- NULL = as above): only ever keeps more than the site's rules
    retention          jsonb,
    -- legal hold here and below: the retention run deletes nothing (no
    -- versions, nothing from the trash) while it is on; set and lifted
    -- with a note, both in the audit log
    legal_hold         boolean NOT NULL DEFAULT false,
    legal_hold_note    text NOT NULL DEFAULT '',
    CHECK (NOT site OR (id = 0 AND parent_id IS NULL AND hidden AND deleted_at IS NULL AND archived_at IS NULL)),
    CHECK (NOT personal_root OR (NOT site AND parent_id IS NULL AND deleted_at IS NULL AND archived_at IS NULL))
);
CREATE UNIQUE INDEX categories_site ON categories(site) WHERE site;
CREATE UNIQUE INDEX categories_personal_root ON categories(personal_root) WHERE personal_root;
CREATE INDEX categories_rules_of_retention ON categories USING gist (path) WHERE retention IS NOT NULL OR legal_hold;
CREATE INDEX categories_path ON categories USING gist(path);
CREATE UNIQUE INDEX categories_personal ON categories((space->>'personal')) WHERE deleted_at IS NULL AND space ? 'personal';
CREATE INDEX categories_parent ON categories(parent_id, position);
CREATE INDEX categories_tags ON categories USING gin(tags);
CREATE UNIQUE INDEX categories_short_url ON categories(short_url) WHERE short_url IS NOT NULL;

CREATE TABLE elements (
    id            bigserial PRIMARY KEY,
    category_id   bigint NOT NULL REFERENCES categories(id) ON DELETE RESTRICT,
    type          text NOT NULL,
    position      int NOT NULL DEFAULT 0,
    original_lang text NOT NULL,
    titles        jsonb NOT NULL DEFAULT '{}',      -- cache of the latest title per language
    tags          text[] NOT NULL DEFAULT '{}',
    created_by    bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at    timestamptz NOT NULL DEFAULT now(),
    updated_by    bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at    timestamptz NOT NULL DEFAULT now(),
    deleted_at    timestamptz,
    deleted_by    bigint REFERENCES users(id) ON DELETE SET NULL,
    trash_root    boolean NOT NULL DEFAULT false,
    short_url     text,
    preview_image text NOT NULL DEFAULT '',          -- og:image for link previews (file hash or URL; empty = automatic)
    short_only    boolean NOT NULL DEFAULT false,    -- only the short URL (no readable paths /…)
    -- the instance (a blog, a FAQ …) this element was created through; its
    -- instance permissions apply to it (see content.Service.mayChange)
    owner_instance bigint REFERENCES elements(id) ON DELETE SET NULL,
    -- hidden: not in listings, sources, feeds and the search; reachable by
    -- its link with view permission (not a protection – permissions are)
    hidden        boolean NOT NULL DEFAULT false,
    -- only the element's rules (element_rules) apply, not those of its
    -- category; administrators and managers of the category by a rule keep
    -- access (see acl.Service.ElementPerms)
    -- classification of the element (0–3); the strictest of the element and
    -- its categories applies
    classification smallint NOT NULL DEFAULT 0 CHECK (classification BETWEEN 0 AND 3)
);
CREATE INDEX elements_category ON elements(category_id, position);
CREATE INDEX elements_owner_instance ON elements(owner_instance) WHERE owner_instance IS NOT NULL;
-- the instance a category (e.g. a section of a FAQ) was created through
ALTER TABLE categories ADD COLUMN owner_instance bigint REFERENCES elements(id) ON DELETE SET NULL;
CREATE INDEX elements_tags ON elements USING gin(tags);
CREATE UNIQUE INDEX elements_short_url ON elements(short_url) WHERE short_url IS NOT NULL;

-- Segments of readable paths /wiki/<categories>/<page>, one per language
-- (from the title in that language; the original language is always
-- there). A segment belongs to one target among the children of a parent
-- category (0 = top level); a target may use the same segment in several
-- languages.
CREATE TABLE path_slugs (
    target_type text NOT NULL CHECK (target_type IN ('element', 'category')),
    target_id   bigint NOT NULL,
    lang        text NOT NULL,
    parent_id   bigint NOT NULL DEFAULT 0,
    slug        text NOT NULL,
    PRIMARY KEY (target_type, target_id, lang)
);
CREATE INDEX path_slugs_lookup ON path_slugs(parent_id, slug);

-- Former addresses: readable path segments (scope "path": slug below a
-- parent category, 0 = top level) and short URLs (scope "short"). Old links
-- are redirected to the current address of the target.
CREATE TABLE url_aliases (
    scope       text NOT NULL CHECK (scope IN ('path', 'short')),
    parent_id   bigint NOT NULL DEFAULT 0,
    slug        text NOT NULL,
    target_type text NOT NULL CHECK (target_type IN ('element', 'category')),
    target_id   bigint NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, parent_id, slug)
);
CREATE INDEX url_aliases_target ON url_aliases(target_type, target_id);

-- Keys of creations that may be repeated (an SDK plugin's idempotency_key):
-- a repetition with the same key within 24 hours returns the element
-- created first instead of a second one. Old keys are deleted on the next
-- creation of their scope; a key goes with its element.
CREATE TABLE element_create_keys (
    scope       text NOT NULL,          -- whose keys: "plugin:<id>"
    key         text NOT NULL,
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    created_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (scope, key)
);
CREATE INDEX element_create_keys_age ON element_create_keys (scope, created_at);
CREATE INDEX element_create_keys_element ON element_create_keys (element_id);

-- Every save creates a new immutable revision per language.
CREATE TABLE element_revisions (
    id          bigserial PRIMARY KEY,
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    lang        text NOT NULL,
    rev         int NOT NULL,
    source_rev  int,          -- translations: revision of the original language this is based on
    title       text NOT NULL,
    body        jsonb NOT NULL,
    comment     text NOT NULL DEFAULT '',
    restored_from int,
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    -- whose rights the definition in the body runs with (workflow steps,
    -- form targets): who last changed it, not who last saved (content.Definer)
    definer_id  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    -- imported by this run of the full import (author and time are those of
    -- the source; thinned out no sooner than core.import.keep_days after)
    import_run  bigint,
    imported_at timestamptz,
    -- the name of the author in the source when no account of the wiki
    -- matched (created_by is then who owns the category above it)
    imported_author text,
    UNIQUE (element_id, lang, rev)
);
CREATE INDEX element_revisions_time ON element_revisions(element_id, created_at);
CREATE INDEX element_revisions_author ON element_revisions(created_by, created_at DESC); -- pages edited by a person (dashboard)
CREATE INDEX element_revisions_definer ON element_revisions(definer_id) WHERE definer_id IS NOT NULL; -- deleting a person (ON DELETE SET NULL)

-- Secrets of element bodies (signing keys of webhooks of workflows and
-- forms), kept outside of the body; sealed as secrets.mode says. A secret
-- belongs to the element it was saved with (element_id NULL: not saved yet).
CREATE TABLE element_secrets (
    ref         text PRIMARY KEY,
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    value       bytea NOT NULL,
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX element_secrets_element ON element_secrets(element_id);

-- Full text index, one row per element and language (latest revision).
CREATE TABLE search_docs (
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    lang        text NOT NULL,
    category_id bigint NOT NULL,
    title       text NOT NULL,
    body_text   text NOT NULL,
    tags        text[] NOT NULL DEFAULT '{}',
    tsv         tsvector NOT NULL, -- title (A), tags (B), body (C); maintained by the application
    PRIMARY KEY (element_id, lang)
);
CREATE INDEX search_docs_tsv ON search_docs USING gin(tsv);

-- Change log of the search index. External search engines (plugins) follow
-- it to stay in sync with search_docs; PostgreSQL stays the source of truth.
-- Key store (internal/keys, concept "key management" K1c): the keys of the
-- core and the plugins by name (owner/name, e.g. core/seal) and version.
-- The secret part is sealed by the vault, bound to its row (AAD keys:<id>),
-- and never leaves package keys; public part and certificate are open.
CREATE TABLE keys (
    id          bigserial PRIMARY KEY,
    name        text NOT NULL CHECK (name ~ '^[a-z0-9._-]+/[a-z0-9._-]+$'),
    version     int NOT NULL CHECK (version > 0),
    algorithm   text NOT NULL,
    store       text NOT NULL DEFAULT 'db-sealed' CHECK (store ~ '^[a-z0-9-]+$'), -- the driver that keeps the secret part (internal/keys/driver.go)
    public      bytea NOT NULL,
    private     bytea NOT NULL,
    handle      text,           -- where an external store keeps the key (driver.go); never secret
    certificate text,
    purpose     text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    not_after   timestamptz,
    retired_at  timestamptz,
    UNIQUE (name, version)
);

-- The key log (internal/keys/log.go, K3a): every event about keys, each
-- entry with the hash of the one before; it only grows (rows cannot be
-- changed or deleted; resetting the whole site starts it anew).
CREATE TABLE key_log (
    seq    bigint PRIMARY KEY CHECK (seq > 0),
    at     timestamptz NOT NULL,
    event  text NOT NULL,
    key    text NOT NULL,
    actor  text NOT NULL,
    data   json NOT NULL,   -- json (not jsonb): kept as written, it is hashed
    prev   bytea,
    hash   bytea NOT NULL UNIQUE
);
-- checkpoints: the hash of an entry sealed with the seal key (hybrid)
CREATE TABLE key_log_checkpoints (
    seq         bigint PRIMARY KEY REFERENCES key_log(seq),
    hash        bytea NOT NULL,
    key_id      bigint NOT NULL REFERENCES keys(id),
    sig_ed25519 bytea NOT NULL,
    sig_mldsa   bytea NOT NULL,
    at          timestamptz NOT NULL DEFAULT now()
);
-- anchors outside the wiki (concept 4.7, decision K5): a time stamp after
-- RFC 3161 of a checkpoint (internal/keys/tsa.go), a proof in the Bitcoin
-- block chain (anchor_ots.go), a copy in storage with object lock
-- (anchor_s3.go); only ever added
CREATE TABLE key_log_anchors (
    seq        bigint NOT NULL REFERENCES key_log_checkpoints(seq),
    kind       text NOT NULL CHECK (kind IN ('rfc3161', 'ots', 's3lock')),
    token      bytea NOT NULL CHECK (length(token) BETWEEN 1 AND 65536),
    gen_time   timestamptz NOT NULL,
    authority  text NOT NULL,
    url        text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (seq, kind)
);
-- the last attempt to anchor (one row per kind), shown with the key log
CREATE TABLE key_log_anchor_state (
    kind       text PRIMARY KEY CHECK (kind IN ('rfc3161', 'ots', 's3lock')),
    last_try   timestamptz NOT NULL,
    last_error text NOT NULL DEFAULT ''
);
-- OpenTimestamps proofs still waiting for the Bitcoin block chain, one per
-- checkpoint and calendar (internal/keys/anchor_ots.go). A finished and
-- checked proof moves to key_log_anchors (kind 'ots'); then the rows of
-- the checkpoint are removed.
CREATE TABLE key_log_ots_pending (
    seq          bigint NOT NULL REFERENCES key_log_checkpoints(seq),
    calendar     text NOT NULL,
    proof        bytea NOT NULL CHECK (length(proof) BETWEEN 1 AND 32768),
    submitted_at timestamptz NOT NULL DEFAULT now(),
    last_try     timestamptz,
    last_error   text NOT NULL DEFAULT '',
    PRIMARY KEY (seq, calendar)
);
CREATE FUNCTION key_log_append_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    RAISE EXCEPTION 'the key log only grows: % is not allowed', TG_OP;
END $$;
CREATE TRIGGER key_log_append_only BEFORE UPDATE OR DELETE ON key_log
    FOR EACH ROW EXECUTE FUNCTION key_log_append_only();
CREATE TRIGGER key_log_checkpoints_append_only BEFORE UPDATE OR DELETE ON key_log_checkpoints
    FOR EACH ROW EXECUTE FUNCTION key_log_append_only();
CREATE TRIGGER key_log_anchors_append_only BEFORE UPDATE OR DELETE ON key_log_anchors
    FOR EACH ROW EXECUTE FUNCTION key_log_append_only();

-- Warnings before an entry of the key inventory ends (internal/app,
-- K2b): one row per entry, end date and threshold (days, 0: ended), claimed
-- in the transaction that sends the notifications. A new end date (a
-- renewed certificate) warns again.
CREATE TABLE key_warnings (
    item      text NOT NULL,
    expires   timestamptz NOT NULL,
    threshold int NOT NULL CHECK (threshold >= 0),
    sent_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (item, expires, threshold)
);

-- Signatures (internal/signature): started signatures and the evidence,
-- sealed with the key core/seal of the key store. Record and proof are kept
-- as the exact text that was signed.
CREATE TABLE signature_pending (
    token_hash bytea PRIMARY KEY,
    user_id    bigint NOT NULL,
    method     text NOT NULL,
    purpose    text NOT NULL,
    ref        text NOT NULL,
    require    text NOT NULL DEFAULT '',
    digest     bytea NOT NULL,
    record     text NOT NULL,
    payload    text NOT NULL,
    state      text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE TABLE signatures (
    id         bigserial PRIMARY KEY,
    purpose    text NOT NULL,
    ref        text NOT NULL,
    user_id    bigint,             -- the account (gone when it is deleted; signer keeps the name)
    signer     jsonb NOT NULL,
    method     text NOT NULL,
    level      text NOT NULL,
    digest     text NOT NULL,      -- hex SHA-256 of the record
    record     text NOT NULL,
    proof      text NOT NULL,
    key_id     bigint NOT NULL REFERENCES keys(id),  -- the seal key (core/seal)
    seal_ed    bytea NOT NULL,
    seal_ml    bytea NOT NULL,
    seal_cms   bytea,              -- optional seal with the certificate of the organisation (CMS, plugin signature.smime)
    signed_at  timestamptz NOT NULL
);
CREATE INDEX signatures_ref ON signatures(ref);

-- Approvals of critical key actions (internal/keys/approvals.go, K3b).
-- A policy per action says how many other people approve, how long the
-- request waits for a veto, how long it is valid and how every vote is
-- signed; without a row the action needs only the signed confirmation of
-- the person who asks.
CREATE TABLE key_policies (
    action      text PRIMARY KEY,
    approvals   int NOT NULL DEFAULT 0 CHECK (approvals >= 0),   -- bounds: limits core.keys.*
    wait_hours  int NOT NULL DEFAULT 0 CHECK (wait_hours >= 0),
    valid_hours int NOT NULL DEFAULT 72 CHECK (valid_hours >= 1),
    require     text NOT NULL DEFAULT 'advanced',
    -- who may approve: {"users": [ids], "groups": [{"id", "min"}], "roles":
    -- [ids]}; empty: everybody with core.keys.approve
    approvers   jsonb NOT NULL DEFAULT '{}',
    -- k_of_n: any approvals of the approvers; chain: the steps of chain
    -- (each like approvers) one after the other
    mode        text NOT NULL DEFAULT 'k_of_n' CHECK (mode IN ('k_of_n', 'chain')),
    chain       jsonb NOT NULL DEFAULT '[]',
    changed_at  timestamptz NOT NULL DEFAULT now(),
    changed_by  bigint
);
-- A request: the action with its parameters and the policy that applies,
-- both fixed when it is made (every vote signs exactly this).
CREATE TABLE key_requests (
    id           bigserial PRIMARY KEY,
    action       text NOT NULL,
    params       jsonb NOT NULL DEFAULT '{}',
    policy       jsonb NOT NULL,
    requested_by bigint NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    state        text NOT NULL DEFAULT 'open' CHECK (state IN ('open', 'waiting', 'done', 'vetoed', 'expired', 'cancelled', 'failed')),
    ready_at     timestamptz,     -- waiting: runs from then on unless vetoed
    finished_at  timestamptz,
    error        text NOT NULL DEFAULT ''
);
CREATE INDEX key_requests_due ON key_requests(state, ready_at) WHERE state IN ('open', 'waiting');
-- Votes: the confirmation of the person who asks, approvals and vetoes of
-- others; each one signed (signatures.id), one per person and request.
CREATE TABLE key_votes (
    request_id   bigint NOT NULL REFERENCES key_requests(id) ON DELETE CASCADE,
    user_id      bigint NOT NULL,
    vote         text NOT NULL CHECK (vote IN ('confirm', 'approve', 'veto')),
    signature_id bigint NOT NULL REFERENCES signatures(id),
    groups       bigint[] NOT NULL DEFAULT '{}',  -- groups of the voter at the vote (minimums per group)
    at           timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (request_id, user_id)
);
-- The emergency code (internal/keys/emergency.go, K3c): only the SHA-256
-- of the code, which the browser made and split into printed shares; one
-- is in force, each is used once.
-- Backups of the key file of the vault (key management K4b): when, by
-- whom, in which form and of which keys (fingerprint). Never the backup.
-- One per approved request (core.keys.backup).
CREATE TABLE key_backups (
    id          bigserial PRIMARY KEY,
    request_id  bigint NOT NULL UNIQUE REFERENCES key_requests(id),
    form        text NOT NULL CHECK (form IN ('password', 'shares')),
    shares      int,
    threshold   int,
    fingerprint text NOT NULL CHECK (length(fingerprint) = 32),
    created_at  timestamptz NOT NULL DEFAULT now(),
    created_by  bigint NOT NULL,
    tested_at   timestamptz,
    CHECK ((form = 'password' AND shares IS NULL AND threshold IS NULL)
        OR (form = 'shares' AND threshold >= 2 AND threshold <= shares))
);
CREATE TABLE key_emergency (
    id         bigserial PRIMARY KEY,
    hash       bytea NOT NULL CHECK (length(hash) = 32),
    shares     int NOT NULL CHECK (shares >= 2),
    threshold  int NOT NULL CHECK (threshold >= 2 AND threshold <= shares),
    created_at timestamptz NOT NULL DEFAULT now(),
    created_by bigint NOT NULL,
    request_id bigint REFERENCES key_requests(id),
    state      text NOT NULL DEFAULT 'active' CHECK (state IN ('active', 'used', 'replaced')),
    ended_at   timestamptz,
    used_by    bigint,
    used_for   bigint REFERENCES key_requests(id)
);
CREATE UNIQUE INDEX key_emergency_active ON key_emergency((true)) WHERE state = 'active';
-- Trust lists (internal/keys/trust.go, K2d): per purpose the certificate
-- authorities trusted in addition to those of the system; added and
-- removed only through approved requests.
CREATE TABLE key_trust_anchors (
    id          bigserial PRIMARY KEY,
    purpose     text NOT NULL,
    fingerprint text NOT NULL,            -- hex SHA-256 of the certificate
    subject     text NOT NULL,
    not_after   timestamptz NOT NULL,
    pem         text NOT NULL,
    added_at    timestamptz NOT NULL DEFAULT now(),
    added_by    bigint,
    request_id  bigint REFERENCES key_requests(id),
    UNIQUE (purpose, fingerprint)
);

-- How far this site has turned the account changes (identity_changes) into events.
CREATE TABLE identity_cursor (
    id  int PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    seq bigint NOT NULL
);

CREATE TABLE search_changes (
    seq        bigserial PRIMARY KEY,
    element_id bigint NOT NULL,
    at         timestamptz NOT NULL DEFAULT now()
);

CREATE FUNCTION search_changes_docs() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        INSERT INTO search_changes(element_id) VALUES (OLD.element_id);
    ELSE
        INSERT INTO search_changes(element_id) VALUES (NEW.element_id);
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER search_docs_changed AFTER INSERT OR UPDATE OR DELETE ON search_docs
    FOR EACH ROW EXECUTE FUNCTION search_changes_docs();

CREATE FUNCTION search_changes_elements() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'DELETE' THEN
        INSERT INTO search_changes(element_id) VALUES (OLD.id);
    ELSIF NEW.deleted_at IS DISTINCT FROM OLD.deleted_at OR NEW.tags IS DISTINCT FROM OLD.tags
          OR NEW.type IS DISTINCT FROM OLD.type OR NEW.category_id IS DISTINCT FROM OLD.category_id THEN
        INSERT INTO search_changes(element_id) VALUES (NEW.id);
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER elements_search_changed AFTER UPDATE OR DELETE ON elements
    FOR EACH ROW EXECUTE FUNCTION search_changes_elements();

-- lifecycle of an element (decision of the project owner, 11.12.2026: the
-- expiry date is the first part of the lifecycle rules of milestone 16):
-- at due_at the action runs with the rights of the person who set it, and
-- notify_days before that the people responsible are told. Rules of
-- categories (not updated for X months …) come later as more kinds;
-- settings of later kinds go to extra.
CREATE TABLE element_lifecycle (
    element_id      bigint PRIMARY KEY REFERENCES elements(id) ON DELETE CASCADE,
    kind            text NOT NULL DEFAULT 'expiry' CHECK (kind IN ('expiry')),
    due_at          timestamptz NOT NULL,
    action          text NOT NULL CHECK (action IN ('hide', 'move', 'tag', 'trash')),
    target_category bigint REFERENCES categories(id) ON DELETE SET NULL, -- action move
    tag             text NOT NULL DEFAULT '',                            -- action tag
    notify_days     int NOT NULL DEFAULT 7 CHECK (notify_days BETWEEN 0 AND 365),
    notified_at     timestamptz,
    set_by          bigint REFERENCES users(id) ON DELETE SET NULL,     -- runs with these rights
    set_at          timestamptz NOT NULL DEFAULT now(),
    extra           jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX element_lifecycle_due ON element_lifecycle(due_at);

-- drafts: changes of an element (one per language, shared by all who may
-- edit it) or a new element (element_id NULL) that is not published yet
CREATE TABLE element_drafts (
    id              bigserial PRIMARY KEY,
    element_id      bigint REFERENCES elements(id) ON DELETE CASCADE,
    category_id     bigint NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
    type            text NOT NULL,
    lang            text NOT NULL,
    title           text NOT NULL,
    body            jsonb NOT NULL,
    tags            text[],                       -- NULL: keep the tags of the element
    comment         text NOT NULL DEFAULT '',
    base_rev        int NOT NULL DEFAULT 0,
    created_by      bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_by      bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    updated_at      timestamptz NOT NULL DEFAULT now(),
    publish_at      timestamptz,                   -- scheduled publication
    publish_by      bigint REFERENCES users(id) ON DELETE SET NULL,
    publish_options jsonb NOT NULL DEFAULT '{}',
    fields          jsonb NOT NULL DEFAULT '{}',   -- fields of plugins (e.g. properties) to store on publishing
    via             bigint REFERENCES elements(id) ON DELETE CASCADE -- new element on behalf of this instance
);
CREATE UNIQUE INDEX element_drafts_element ON element_drafts(element_id, lang) WHERE element_id IS NOT NULL;
CREATE INDEX element_drafts_category ON element_drafts(category_id);
CREATE INDEX element_drafts_due ON element_drafts(publish_at) WHERE publish_at IS NOT NULL;

-- templates for new elements: personal (owner_id) or for everybody (NULL)
CREATE TABLE element_templates (
    id          bigserial PRIMARY KEY,
    name        text NOT NULL,
    description text NOT NULL DEFAULT '',
    -- page: a template for a new page; block: blocks to insert into a page (block template)
    kind        text NOT NULL DEFAULT 'page' CHECK (kind IN ('page','block')),
    type        text NOT NULL,
    lang        text NOT NULL,
    title       text NOT NULL DEFAULT '',
    body        jsonb NOT NULL,
    tags        text[] NOT NULL DEFAULT '{}',
    owner_id    bigint REFERENCES users(id) ON DELETE CASCADE,
    space_id    bigint REFERENCES categories(id) ON DELETE CASCADE, -- template of a space (top-level category; owner_id NULL)
    -- variables of a page template (name, type text|textarea|list, options, required);
    -- their places in the body are blocks variable
    variables   jsonb NOT NULL DEFAULT '[]',
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX element_templates_owner ON element_templates(owner_id);
CREATE INDEX element_templates_space ON element_templates(space_id);

-- Uploaded files (content addressed: the SHA-256 is the key and the storage name).
CREATE TABLE files (
    hash       text PRIMARY KEY,
    size       bigint NOT NULL,
    mime       text NOT NULL,
    name       text NOT NULL,
    created_by bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
-- the upload quota sums the files an account uploaded first
CREATE INDEX files_created_by ON files (created_by) WHERE created_by IS NOT NULL;

-- Preview pictures and search text of files the wiki cannot show itself,
-- made by an SDK plugin (manifest: thumbnails, grant files.inspect;
-- internal/app/sdkthumbs.go). A row is queued in the transaction that
-- stores the file and worked off by the job files.previews; it goes with
-- the file. The picture is the plugin's answer decoded and encoded anew
-- by the wiki (PNG); the text is plain text for the search.
CREATE TABLE file_previews (
    hash           text NOT NULL REFERENCES files(hash) ON DELETE CASCADE,
    plugin_id      text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    plugin_version text NOT NULL DEFAULT '' CHECK (length(plugin_version) <= 64),
    status         text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'done', 'failed', 'skipped')),
    attempts       int NOT NULL DEFAULT 0,
    next_at        timestamptz NOT NULL DEFAULT now(),
    error          text NOT NULL DEFAULT '' CHECK (length(error) <= 500),
    picture        bytea,
    width          int NOT NULL DEFAULT 0,
    height         int NOT NULL DEFAULT 0,
    text           text NOT NULL DEFAULT '',
    pages          int NOT NULL DEFAULT 0,
    made_at        timestamptz,
    PRIMARY KEY (hash, plugin_id)
);
CREATE INDEX file_previews_due ON file_previews (next_at) WHERE status = 'pending';

-- ---------------------------------------------------------------- media library
-- A medium is a file in a category with versions (image editor, new uploads),
-- its own rights (optional), a download switch and a watermark mode.
-- See docs/en/developer/media.md.
CREATE TABLE media (
    id          bigserial PRIMARY KEY,
    category_id bigint NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
    name        text NOT NULL,                       -- file name
    title       text NOT NULL DEFAULT '',
    alt         text NOT NULL DEFAULT '',            -- alternative text for images
    description text NOT NULL DEFAULT '',
    current     int NOT NULL DEFAULT 1,              -- current version
    download    boolean NOT NULL DEFAULT true,       -- false: view only (also for users with the right)
    own_acl     boolean NOT NULL DEFAULT false,      -- only media_acl counts (not category / embedding elements)
    watermark   jsonb NOT NULL DEFAULT '{"mode":"none"}',
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    deleted_at  timestamptz,
    deleted_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    -- the page the file is attached to (decision of the project owner of
    -- 21.12.2026): one of the "files of this page" also when the page does
    -- not show it; in the category of the file
    element_id  bigint REFERENCES elements(id) ON DELETE SET NULL
);
CREATE INDEX media_element ON media(element_id) WHERE element_id IS NOT NULL;
CREATE INDEX media_category ON media(category_id) WHERE deleted_at IS NULL;

CREATE TABLE media_versions (
    media_id   bigint NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    version    int NOT NULL,
    hash       text NOT NULL REFERENCES files(hash),
    mime       text NOT NULL,
    size       bigint NOT NULL,
    width      int NOT NULL DEFAULT 0,
    height     int NOT NULL DEFAULT 0,
    ops        jsonb NOT NULL DEFAULT '[]',          -- image editor steps that produced this version
    note       text NOT NULL DEFAULT '',
    created_by bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (media_id, version)
);
CREATE INDEX media_versions_hash ON media_versions(hash);

-- own rights of a medium (media.own_acl): bits view 1, download 2, edit 4, manage 8
CREATE TABLE media_acl (
    id           bigserial PRIMARY KEY,
    media_id     bigint NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('user','group','role','guest','authenticated')),
    subject_id   bigint,
    perms        int NOT NULL CHECK (perms > 0 AND perms < 32),
    CHECK ((subject_type IN ('guest','authenticated')) = (subject_id IS NULL))
);
CREATE INDEX media_acl_media ON media_acl(media_id);

-- elements that embed a medium (derived from their content on every change)
CREATE TABLE media_usage (
    media_id   bigint NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    PRIMARY KEY (media_id, element_id)
);
CREATE INDEX media_usage_element ON media_usage(element_id);

-- Every place outside the media library that shows a stored file: the
-- versions and drafts of elements (attachments, pictures and files in the
-- text, the picture for link previews), templates of pages and blocks, and
-- the places plugins announce (e.g. files sent with a form or in the form
-- of a workflow case). The media library lists the files of all these
-- places together with its own (decision of the project owner of
-- 26.12.2026), each with the places the caller may see. Triggers keep the
-- rows up to date in the transaction that changes a place, so no way of
-- writing can miss them; plugins keep theirs the same way with triggers in
-- their migrations. A row goes with its file and its place.
CREATE TABLE file_refs (
    id         bigserial PRIMARY KEY,
    -- no foreign key to files: the check of one would lock the file's row
    -- (KEY SHARE) for the whole transaction of a place, and a second
    -- upload of the same content (INSERT … ON CONFLICT DO UPDATE locks the
    -- row FOR UPDATE) would wait for it, also when the same request waits
    -- for that upload (a workflow case storing its file in the media
    -- library). The rows of a deleted file go with it (file_refs_gone).
    hash       text NOT NULL,
    element_id bigint REFERENCES elements(id) ON DELETE CASCADE,
    draft_id   bigint REFERENCES element_drafts(id) ON DELETE CASCADE,
    template_id bigint REFERENCES element_templates(id) ON DELETE CASCADE,
    plugin     text CHECK (length(plugin) BETWEEN 1 AND 64),
    plugin_ref text CHECK (length(plugin_ref) BETWEEN 1 AND 200),
    created_at timestamptz NOT NULL DEFAULT now(),
    CHECK (num_nonnulls(element_id, draft_id, template_id, plugin) = 1 AND (plugin IS NULL) = (plugin_ref IS NULL))
);
CREATE UNIQUE INDEX file_refs_element ON file_refs(element_id, hash) WHERE element_id IS NOT NULL;
CREATE UNIQUE INDEX file_refs_draft ON file_refs(draft_id, hash) WHERE draft_id IS NOT NULL;
CREATE UNIQUE INDEX file_refs_template ON file_refs(template_id, hash) WHERE template_id IS NOT NULL;
CREATE UNIQUE INDEX file_refs_plugin ON file_refs(plugin, plugin_ref, hash) WHERE plugin IS NOT NULL;
CREATE INDEX file_refs_hash ON file_refs(hash);

CREATE FUNCTION file_refs_gone() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM file_refs WHERE hash = OLD.hash;
    RETURN NULL;
END $$;
CREATE TRIGGER files_file_refs AFTER DELETE ON files
    FOR EACH ROW EXECUTE FUNCTION file_refs_gone();

-- file_hashes are the stored files a text names (a file is named by its
-- SHA-256 in hexadecimal, as storage.ValidHash checks it)
CREATE FUNCTION file_hashes(body text) RETURNS SETOF text LANGUAGE sql STABLE AS $$
    SELECT DISTINCT f.hash FROM regexp_matches(body, '[0-9a-f]{64}', 'g') m JOIN files f ON f.hash = m[1]
$$;

-- an element refers to the files of all its versions (older versions stay
-- viewable in its history) and to its picture for link previews
CREATE FUNCTION file_refs_element(el bigint) RETURNS void LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM file_refs WHERE element_id = el;
    IF EXISTS (SELECT 1 FROM elements WHERE id = el) THEN
        INSERT INTO file_refs(hash, element_id)
            SELECT h, el FROM (
                SELECT file_hashes(v.body::text) AS h FROM element_revisions v WHERE v.element_id = el
                UNION SELECT file_hashes(e.preview_image) FROM elements e WHERE e.id = el) x
            ON CONFLICT DO NOTHING;
    END IF;
END $$;

CREATE FUNCTION file_refs_revisions() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF TG_OP = 'INSERT' THEN
        INSERT INTO file_refs(hash, element_id) SELECT h, NEW.element_id FROM file_hashes(NEW.body::text) h ON CONFLICT DO NOTHING;
    ELSE
        PERFORM file_refs_element(OLD.element_id);
        IF TG_OP = 'UPDATE' AND NEW.element_id <> OLD.element_id THEN
            PERFORM file_refs_element(NEW.element_id);
        END IF;
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER element_revisions_file_refs AFTER INSERT OR UPDATE OF body, element_id OR DELETE ON element_revisions
    FOR EACH ROW EXECUTE FUNCTION file_refs_revisions();

CREATE FUNCTION file_refs_preview() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    PERFORM file_refs_element(NEW.id);
    RETURN NULL;
END $$;
CREATE TRIGGER elements_file_refs AFTER UPDATE OF preview_image ON elements
    FOR EACH ROW WHEN (NEW.preview_image IS DISTINCT FROM OLD.preview_image) EXECUTE FUNCTION file_refs_preview();
CREATE TRIGGER elements_file_refs_new AFTER INSERT ON elements
    FOR EACH ROW WHEN (NEW.preview_image <> '') EXECUTE FUNCTION file_refs_preview();

CREATE FUNCTION file_refs_drafts() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM file_refs WHERE draft_id = NEW.id;
    INSERT INTO file_refs(hash, draft_id) SELECT h, NEW.id FROM file_hashes(NEW.body::text) h ON CONFLICT DO NOTHING;
    RETURN NULL;
END $$;
CREATE TRIGGER element_drafts_file_refs AFTER INSERT OR UPDATE OF body ON element_drafts
    FOR EACH ROW EXECUTE FUNCTION file_refs_drafts();

-- templates of pages and blocks (decision of the project owner of
-- 26.12.2026: their files are listed for whoever may change the template)
CREATE FUNCTION file_refs_templates() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM file_refs WHERE template_id = NEW.id;
    INSERT INTO file_refs(hash, template_id) SELECT h, NEW.id FROM file_hashes(NEW.body::text) h ON CONFLICT DO NOTHING;
    RETURN NULL;
END $$;
CREATE TRIGGER element_templates_file_refs AFTER INSERT OR UPDATE OF body ON element_templates
    FOR EACH ROW EXECUTE FUNCTION file_refs_templates();

-- access tokens for office programs (WOPI / OnlyOffice): one file, one
-- user, one mode; only the SHA-256 of the token is stored
CREATE TABLE media_access_tokens (
    token_hash bytea PRIMARY KEY,
    media_id   bigint NOT NULL REFERENCES media(id) ON DELETE CASCADE,
    user_id    bigint REFERENCES users(id) ON DELETE CASCADE,  -- NULL: guest
    viewer     text NOT NULL,                                  -- plugin id
    mode       text NOT NULL CHECK (mode IN ('edit','view')),
    restricted boolean NOT NULL DEFAULT false,                 -- no download, print or copy
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX media_access_tokens_expiry ON media_access_tokens(expires_at);

-- WOPI locks (one per medium)
CREATE TABLE media_locks (
    media_id   bigint PRIMARY KEY REFERENCES media(id) ON DELETE CASCADE,
    lock_id    text NOT NULL CHECK (length(lock_id) <= 1024),
    expires_at timestamptz NOT NULL
);

-- ---------------------------------------------------------------- permissions
-- rules of a category: a category with own rules uses only them (they
-- replace the inherited ones); without, the rules of the nearest category
-- above with rules apply. Who manages a category manages everything below
-- (package acl).
CREATE TABLE acl_rules (
    id           bigserial PRIMARY KEY,
    category_id  bigint NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('user','group','role','guest','authenticated')),
    subject_id   bigint,
    -- 0 only for a rule of a deleted grantor that gave nothing at that
    -- moment: it still replaces the inherited rules (see grantor_gone)
    permissions  int NOT NULL CHECK (permissions > 0 OR grantor_gone),
    -- who granted the rule: it never gives more than they have at this
    -- place, now (package acl). NULL: given by the system (setup, demo).
    -- Deleting a user first fixes the rules they gave at what they give at
    -- that moment (acl.FreezeGrants; RESTRICT: no path forgets it)
    created_by   bigint REFERENCES users(id) ON DELETE RESTRICT,
    grantor_gone boolean NOT NULL DEFAULT false,    -- the grantor was deleted: the rule applies as it was fixed then
    created_at   timestamptz NOT NULL DEFAULT now(),
    actions      text[] NOT NULL DEFAULT '{}',      -- named category permissions of plugins (in addition to the bits)
    CHECK ((subject_type IN ('guest','authenticated')) = (subject_id IS NULL)),
    CHECK (NOT grantor_gone OR created_by IS NULL)
);
CREATE INDEX acl_rules_category ON acl_rules(category_id);

-- permissions on one instance of a plugin (a blog, a FAQ, a form …): named
-- permissions declared with "instance" for the element type; in addition to
-- the same permissions granted on categories (acl_rules.actions)
CREATE TABLE instance_rules (
    id           bigserial PRIMARY KEY,
    element_id   bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('user','group','role','authenticated')),
    subject_id   bigint,
    actions      text[] NOT NULL CHECK (cardinality(actions) > 0),
    created_by   bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((subject_type = 'authenticated') = (subject_id IS NULL))
);
CREATE INDEX instance_rules_element ON instance_rules(element_id);

-- permissions on one element: instead of those of its category as soon as
-- the element has rules (managers of the category keep theirs). Bits as acl_rules plus
-- grant (32: give permissions on this element); named category permissions
-- of plugins in actions.
CREATE TABLE element_rules (
    id           bigserial PRIMARY KEY,
    element_id   bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('user','group','role','guest','authenticated')),
    subject_id   bigint,
    permissions  int NOT NULL CHECK ((permissions > 0 OR grantor_gone) AND (permissions & ~(1|2|8|32)) = 0),
    actions      text[] NOT NULL DEFAULT '{}',
    created_by   bigint REFERENCES users(id) ON DELETE RESTRICT, -- the grantor, as in acl_rules
    grantor_gone boolean NOT NULL DEFAULT false,
    created_at   timestamptz NOT NULL DEFAULT now(),
    CHECK ((subject_type IN ('guest','authenticated')) = (subject_id IS NULL)),
    CHECK (NOT grantor_gone OR created_by IS NULL)
);
CREATE INDEX element_rules_element ON element_rules(element_id);

-- where the building blocks of the interface (search, notifications,
-- category tree, buttons of plugins …) appear: one row places a block at a
-- position of the template (empty position: not shown at this level). The
-- rows of a level replace those of the levels above for the same block:
-- template, site, category (and its subcategories), category page (one
-- category), instance, user. Every row belongs to one template: switching
-- the template shows its placements, those of the other stay.
-- Switches of features such as comments and reactions (decision of the
-- project owner of 22.12.2026): off on a category (and below) or on one
-- page; the nearest one counts, unless the feature is off for the whole
-- site. No row: as above.
CREATE TABLE feature_switches (
    id          bigserial PRIMARY KEY,
    feature     text NOT NULL,
    category_id bigint REFERENCES categories(id) ON DELETE CASCADE,
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    enabled     boolean NOT NULL,
    updated_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((category_id IS NULL) <> (element_id IS NULL))
);
CREATE UNIQUE INDEX feature_switches_category ON feature_switches(feature, category_id) WHERE category_id IS NOT NULL;
CREATE UNIQUE INDEX feature_switches_element ON feature_switches(feature, element_id) WHERE element_id IS NOT NULL;

CREATE TABLE placements (
    id         bigserial PRIMARY KEY,
    level      text NOT NULL CHECK (level IN ('template','site','type','category','instance','user')),
    target     text NOT NULL DEFAULT '',   -- template id, '' (site), category, element or user id
    -- the template these placements are for (level template: its target;
    -- '' only for the tiles of the own dashboard, which have no template)
    template   text NOT NULL DEFAULT '',
    block      text NOT NULL,
    position   text NOT NULL DEFAULT '',
    sort       int NOT NULL DEFAULT 0,
    required   boolean NOT NULL DEFAULT false, -- lower levels cannot move or remove it (template and site)
    options    jsonb NOT NULL DEFAULT '{}', -- look and showing of the placed block (blockoptions.json, checked)
    -- scope of a placement for a category (level category only): by default
    -- only the category itself (its page); also the pages in it and the
    -- subcategories when included
    include_pages         boolean NOT NULL DEFAULT false,
    include_subcategories boolean NOT NULL DEFAULT false,
    updated_by bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX placements_target ON placements(level, target, template);
CREATE INDEX placements_block ON placements(block);

-- the empty instances created for the wishes of templates ("Create default
-- blocks"): one per wish of a template, so a second run creates none twice
CREATE TABLE template_wish_instances (
    template   text NOT NULL,
    wish       text NOT NULL,
    block      text NOT NULL,   -- the block of the instance (core.menu/12)
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (template, wish)
);

-- who may view a page is part of external search indexes (viewers): a
-- changed rule sends the pages of the category and everything below again;
-- the rules of the category Website (category 0) apply above the whole tree,
-- so a change there sends every page
CREATE FUNCTION search_changes_acl() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    cat_path ltree;
    cat_site boolean;
BEGIN
    SELECT path, site INTO cat_path, cat_site FROM categories WHERE id = CASE WHEN TG_OP = 'DELETE' THEN OLD.category_id ELSE NEW.category_id END;
    INSERT INTO search_changes(element_id)
        SELECT e.id FROM elements e JOIN categories c ON c.id = e.category_id
        WHERE cat_site OR c.path <@ cat_path;
    IF TG_OP = 'UPDATE' AND NEW.category_id <> OLD.category_id THEN
        INSERT INTO search_changes(element_id)
            SELECT e.id FROM elements e JOIN categories c ON c.id = e.category_id
            WHERE c.path <@ (SELECT path FROM categories WHERE id = OLD.category_id);
    END IF;
    RETURN NULL;
END $$;
CREATE TRIGGER acl_rules_search_changed AFTER INSERT OR UPDATE OR DELETE ON acl_rules
    FOR EACH ROW EXECUTE FUNCTION search_changes_acl();

-- groups of a category (account tables, see identity/0001_identity.sql) go
-- with their category when it is deleted for good, together with every rule
-- that names them; their category is a category of this schema
-- (category_site = current_schema())
CREATE FUNCTION category_groups_drop() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM acl_rules WHERE subject_type = 'group' AND subject_id IN
        (SELECT id FROM groups WHERE category_site = current_schema() AND category_id = OLD.id);
    DELETE FROM element_rules WHERE subject_type = 'group' AND subject_id IN
        (SELECT id FROM groups WHERE category_site = current_schema() AND category_id = OLD.id);
    DELETE FROM instance_rules WHERE subject_type = 'group' AND subject_id IN
        (SELECT id FROM groups WHERE category_site = current_schema() AND category_id = OLD.id);
    DELETE FROM groups WHERE category_site = current_schema() AND category_id = OLD.id;
    RETURN NULL;
END $$;
CREATE TRIGGER categories_drop_groups AFTER DELETE ON categories
    FOR EACH ROW EXECUTE FUNCTION category_groups_drop();

-- a group of a category never has roles: roles give permissions for the
-- whole site, which those who manage a category must not hand out
CREATE FUNCTION group_roles_site_groups_only() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF EXISTS (SELECT 1 FROM groups WHERE id = NEW.group_id AND category_id IS NOT NULL) THEN
        RAISE EXCEPTION 'a group of a category has no roles' USING ERRCODE = 'check_violation';
    END IF;
    RETURN NEW;
END $$;
CREATE TRIGGER group_roles_site_groups_only BEFORE INSERT OR UPDATE ON group_roles
    FOR EACH ROW EXECUTE FUNCTION group_roles_site_groups_only();

CREATE TABLE api_keys (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    name         text NOT NULL,
    prefix       text NOT NULL,
    token_hash   bytea NOT NULL UNIQUE,
    permissions  int NOT NULL,                     -- upper bound of category permissions
    category_id  bigint REFERENCES categories(id) ON DELETE CASCADE, -- optional subtree restriction
    allow_admin  boolean NOT NULL DEFAULT false,
    expires_at   timestamptz NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at   timestamptz,
    rate_per_second int CHECK (rate_per_second > 0), -- own limit of requests; NULL = that of the account
    rate_own     boolean NOT NULL DEFAULT false     -- granted by an administrator: a budget of its own, not counted for the account
);
CREATE INDEX api_keys_user ON api_keys(user_id);

-- ---------------------------------------------------------------- history / i18n
CREATE TABLE audit_log (
    id          bigserial PRIMARY KEY,
    at          timestamptz NOT NULL DEFAULT now(),
    user_id     bigint REFERENCES users(id) ON DELETE SET NULL,
    actor       text NOT NULL DEFAULT '',
    action      text NOT NULL,
    entity_type text NOT NULL,
    entity_id   bigint,
    before      jsonb,
    after       jsonb,
    -- who: IP address, browser, channel (session, api, cli, worker, ...)
    ip          text,
    user_agent  text,
    via         text,
    -- the transaction that wrote the entry: readers for other systems take
    -- only entries of finished transactions, in the order (xid, id), so an
    -- entry committed late is never skipped (internal/audit/cursor.go)
    xid         xid8 NOT NULL DEFAULT pg_current_xact_id()
);
CREATE INDEX audit_forward_order ON audit_log(xid, id);
CREATE INDEX audit_entity ON audit_log(entity_type, entity_id, at);
CREATE INDEX audit_at ON audit_log(at);
CREATE INDEX audit_action ON audit_log(action, at);
CREATE INDEX audit_user ON audit_log(user_id, at);

-- position of each forwarding destination (Administration → Audit log → Forwarding)
CREATE TABLE audit_forward_state (
    id         text PRIMARY KEY,
    -- the place: the last entry sent, by transaction and id (cursor.go)
    last_xid   bigint NOT NULL DEFAULT 0,
    last_id    bigint NOT NULL DEFAULT 0,
    last_at    timestamptz,
    last_error text NOT NULL DEFAULT '',
    error_at   timestamptz,
    errors     int NOT NULL DEFAULT 0
);

-- UI texts translated in the administration (override the shipped files)
CREATE TABLE ui_translations (
    lang        text NOT NULL,
    key         text NOT NULL,
    value       text NOT NULL,
    source_hash text NOT NULL DEFAULT '',  -- hash of the English text it translates (changed = outdated)
    updated_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (lang, key)
);

-- ---------------------------------------------------------------- e-mail
-- Outgoing e-mail. Messages are written in the same transaction as the change
-- that causes them and sent by a background worker with retries.
CREATE TABLE mail_outbox (
    id              bigserial PRIMARY KEY,
    status          text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'sent', 'failed', 'partial', 'held')),
    from_addr       text NOT NULL,
    from_name       text NOT NULL DEFAULT '',
    reply_to        text NOT NULL DEFAULT '',
    to_addrs        text[] NOT NULL,
    cc_addrs        text[] NOT NULL DEFAULT '{}',
    subject         text NOT NULL,
    body_text       text NOT NULL,
    body_html       text NOT NULL DEFAULT '',      -- optional HTML part
    body_calendar   text NOT NULL DEFAULT '',      -- calendar invitation (iTIP) as text/calendar part
    attachments     jsonb NOT NULL DEFAULT '[]',   -- files sent with it: [{name, content_type, content_id?, hash}] (data in mail_blobs)
    source          text NOT NULL DEFAULT '',      -- e.g. workflow.process, core.comments, test
    ref             text NOT NULL DEFAULT '',      -- e.g. case:42
    attempts        int NOT NULL DEFAULT 0,
    last_error      text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    created_at      timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz,
    owner_id        bigint REFERENCES users(id) ON DELETE SET NULL, -- who caused it (gets failure reports)
    report          boolean NOT NULL DEFAULT true,  -- send failure reports
    lease_until     timestamptz,                    -- claimed by a worker until
    priority        int NOT NULL DEFAULT 0,
    list_unsubscribe text NOT NULL DEFAULT ''       -- https address to leave the list (List-Unsubscribe, RFC 8058); one recipient only
        CHECK (list_unsubscribe = '' OR (list_unsubscribe LIKE 'https://%' AND cardinality(to_addrs) = 1 AND cardinality(cc_addrs) = 0)),
    in_reply_to     text NOT NULL DEFAULT '' CHECK (in_reply_to = '' OR in_reply_to ~ '^<[!-;=?-~]{1,248}>$'), -- the message answered (In-Reply-To, References)
    auto_reply      boolean NOT NULL DEFAULT false  -- an automatic answer (Auto-Submitted: auto-replied, RFC 3834)
);
CREATE INDEX mail_outbox_due ON mail_outbox(next_attempt_at) WHERE status = 'queued';
CREATE INDEX mail_outbox_created ON mail_outbox(created_at DESC);
CREATE INDEX mail_outbox_attachments ON mail_outbox USING gin (attachments jsonb_path_ops);

-- The files of queued messages, once per content (SHA-256, hex): a
-- picture of list mail to thousands of people is stored once. A file stays
-- while a message names it; used_at (touched by every message that names
-- it) keeps a file a message is just being written with.
CREATE TABLE mail_blobs (
    hash         text PRIMARY KEY CHECK (hash ~ '^[0-9a-f]{64}$'),
    content_type text NOT NULL,
    data         bytea NOT NULL,
    used_at      timestamptz NOT NULL DEFAULT now()
);

-- Mandates of SDK plugins (sdkhost/mandates.go): a plugin may later act
-- for the person, for exactly what the person started in it (purpose),
-- until not_after and as often as uses_left allows. The person and the
-- administration see and revoke them; every step is audited.
CREATE TABLE sdk_mandates (
    id          uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    plugin_id   text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 100),
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    purpose     text NOT NULL CHECK (length(purpose) BETWEEN 1 AND 200),
    label       jsonb NOT NULL CHECK (jsonb_typeof(label) = 'object'),
    not_after   timestamptz NOT NULL,
    uses_left   int NOT NULL CHECK (uses_left BETWEEN 0 AND 100),
    created_at  timestamptz NOT NULL DEFAULT now(),
    last_used_at timestamptz,
    revoked_at  timestamptz,
    revoked_by  text NOT NULL DEFAULT '' CHECK (revoked_by IN ('', 'plugin', 'person', 'admin'))
);
CREATE INDEX sdk_mandates_person ON sdk_mandates(user_id, plugin_id) WHERE revoked_at IS NULL;

-- One row per recipient: delivered, still pending (temporary errors are
-- retried without limit) or failed permanently (5xx or bounce).
-- Key of the marks of bounces (VERP address and X-Ewiki-Message carry an
-- HMAC; mail/bouncekey.go). One row, sealed, shared by all nodes.
CREATE TABLE mail_secret (
    id      int PRIMARY KEY CHECK (id = 1),
    secret  bytea NOT NULL
);

-- Subscriptions of list mail of SDK plugins that left (one click,
-- mail/unsubscribe.go): the outbox never sends list mail of the plugin to
-- them again. Only the plugin's number of the subscription, no address.
CREATE TABLE mail_unsubscribes (
    plugin_id    text NOT NULL,
    subscription bigint NOT NULL CHECK (subscription > 0),
    created_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, subscription)
);

CREATE TABLE mail_recipients (
    id              bigserial PRIMARY KEY,
    message_id      bigint NOT NULL REFERENCES mail_outbox(id) ON DELETE CASCADE,
    addr            text NOT NULL,
    kind            text NOT NULL DEFAULT 'to' CHECK (kind IN ('to', 'cc')),
    status          text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'sent', 'failed')),
    attempts        int NOT NULL DEFAULT 0,
    last_code       int NOT NULL DEFAULT 0,
    last_error      text NOT NULL DEFAULT '',
    next_attempt_at timestamptz NOT NULL DEFAULT now(),
    sent_at         timestamptz,
    failed_at       timestamptz,
    bounced         boolean NOT NULL DEFAULT false
);
CREATE INDEX mail_recipients_message ON mail_recipients(message_id);
CREATE INDEX mail_recipients_pending ON mail_recipients(next_attempt_at) WHERE status = 'pending';
CREATE INDEX mail_recipients_addr ON mail_recipients(lower(addr));

-- ---------------------------------------------------------------- watches and notifications
-- Watches: users follow categories (optionally with subcategories) or elements.
CREATE TABLE watches (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    target_type text NOT NULL CHECK (target_type IN ('category', 'element')),
    target_id   bigint NOT NULL,
    mode        text NOT NULL DEFAULT 'link' CHECK (mode IN ('link', 'content')),
    recursive   boolean NOT NULL DEFAULT true,
    created_at  timestamptz NOT NULL DEFAULT now(),
    frequency   text NOT NULL DEFAULT 'instant' CHECK (frequency IN ('instant', 'daily', 'weekly')), -- e-mail or digest
    UNIQUE (user_id, target_type, target_id)
);
CREATE INDEX watches_target ON watches(target_type, target_id);

-- Changes whose follow-up work (notifications of watchers and of mentioned
-- people ...) is not finished yet: written with the change, removed when
-- all hooks succeeded, repeated by a worker otherwise (content/changes.go).
CREATE TABLE change_events (
    id          bigserial PRIMARY KEY,
    event       text NOT NULL,                  -- create | update | delete ...
    entity_type text NOT NULL,
    entity_id   bigint NOT NULL,
    actor_id    bigint,                         -- who made the change (no reference: the account may be gone)
    silent      boolean NOT NULL DEFAULT false, -- saved without notifying watchers
    hooks       text[] NOT NULL,                -- hooks that are still open
    attempts    int NOT NULL DEFAULT 0,
    created_at  timestamptz NOT NULL DEFAULT now(),
    next_at     timestamptz NOT NULL DEFAULT now() + interval '1 minute' -- the worker leaves fresh entries to the request
);
CREATE INDEX change_events_next ON change_events(next_at);

-- Changes waiting to be sent to watchers (coalesced per user and object;
-- sent as one e-mail per user after a quiet period).
CREATE TABLE watch_events (
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    entity_type text NOT NULL CHECK (entity_type IN ('category', 'element')),
    entity_id   bigint NOT NULL,
    event       text NOT NULL,
    actor_id    bigint,
    mode        text NOT NULL,
    first_at    timestamptz NOT NULL DEFAULT now(),
    last_at     timestamptz NOT NULL DEFAULT now(),
    freq        smallint NOT NULL DEFAULT 0,       -- 0 = instant, 1 = daily, 2 = weekly (the most urgent watch of a user wins)
    PRIMARY KEY (user_id, entity_type, entity_id)
);
CREATE INDEX watch_events_due ON watch_events(last_at);

-- watches assigned centrally to users, groups or roles (dynamic: later
-- members watch too); optional ones can be unsubscribed per user
CREATE TABLE watch_assignments (
    id           bigserial PRIMARY KEY,
    subject_type text NOT NULL CHECK (subject_type IN ('user', 'group', 'role')),
    subject_id   bigint NOT NULL,
    target_type  text NOT NULL CHECK (target_type IN ('category', 'element')),
    target_id    bigint NOT NULL,
    mode         text NOT NULL DEFAULT 'link' CHECK (mode IN ('link', 'content')),
    recursive    boolean NOT NULL DEFAULT true,
    frequency    text NOT NULL DEFAULT 'instant' CHECK (frequency IN ('instant', 'daily', 'weekly')),
    mandatory    boolean NOT NULL DEFAULT false,
    note         text NOT NULL DEFAULT '',
    created_by   bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at   timestamptz NOT NULL DEFAULT now(),
    UNIQUE (subject_type, subject_id, target_type, target_id)
);
CREATE TABLE watch_optouts (
    assignment_id bigint NOT NULL REFERENCES watch_assignments(id) ON DELETE CASCADE,
    user_id       bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (assignment_id, user_id)
);
-- own watches plus assigned ones (without unsubscribed optional ones)
CREATE VIEW watch_effective AS
    SELECT w.user_id, w.target_type, w.target_id, w.mode, w.recursive, w.frequency, NULL::bigint AS assignment_id FROM watches w
    UNION ALL
    SELECT m.user_id, a.target_type, a.target_id, a.mode, a.recursive, a.frequency, a.id FROM watch_assignments a
    JOIN LATERAL (
        SELECT a.subject_id AS user_id WHERE a.subject_type = 'user'
        UNION SELECT ug.user_id FROM user_groups ug WHERE a.subject_type = 'group' AND ug.group_id = a.subject_id
        UNION SELECT ur.user_id FROM user_roles ur WHERE a.subject_type = 'role' AND ur.role_id = a.subject_id
        UNION SELECT ug.user_id FROM group_roles gr JOIN user_groups ug ON ug.group_id = gr.group_id WHERE a.subject_type = 'role' AND gr.role_id = a.subject_id
    ) m ON true
    WHERE a.mandatory OR NOT EXISTS (SELECT 1 FROM watch_optouts o WHERE o.assignment_id = a.id AND o.user_id = m.user_id);

-- page views per element and day (aggregated: no people, no addresses)
CREATE TABLE element_views (
    element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    day        date NOT NULL,
    views      integer NOT NULL DEFAULT 0,
    PRIMARY KEY (element_id, day)
);
CREATE INDEX element_views_day ON element_views(day);

-- requests for access to a category (sent to the people who may manage it)
CREATE TABLE access_requests (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    category_id bigint NOT NULL REFERENCES categories(id) ON DELETE CASCADE,
    -- a request for one page with "own rights only" (answered with a rule on
    -- the page by people who may give rights on it); NULL: for the category
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    message     text NOT NULL DEFAULT '',
    status      text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'granted', 'declined')),
    handled_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    handled_at  timestamptz,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX access_requests_category ON access_requests(category_id, status);
CREATE INDEX access_requests_user ON access_requests(user_id, created_at);
CREATE INDEX access_requests_element ON access_requests(element_id, status) WHERE element_id IS NOT NULL;

-- notifications in the wiki (bell); e-mails per kind as set in the profile (users.notify)
CREATE TABLE notifications (
    id          bigserial PRIMARY KEY,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    kind        text NOT NULL,
    title       text NOT NULL,
    body        text NOT NULL DEFAULT '',
    link        text NOT NULL DEFAULT '',
    actor_id    bigint REFERENCES users(id) ON DELETE SET NULL,
    entity_type text NOT NULL DEFAULT '',
    entity_id   bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    read_at     timestamptz,
    -- shown once as a dialog on the next page load of the recipient
    popup       boolean NOT NULL DEFAULT false
);
CREATE INDEX notifications_user ON notifications(user_id, created_at DESC);
CREATE INDEX notifications_unread ON notifications(user_id) WHERE read_at IS NULL;

-- notification channels of SDK plugins (plan-sdk-benachrichtigungskanaele.md):
-- each person switches a channel on (off by default: the text leaves the
-- wiki); a plugin that cannot reach the person switches it off with a reason
CREATE TABLE sdk_notify_choices (
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plugin_id   text NOT NULL,
    channel     text NOT NULL,
    enabled     boolean NOT NULL DEFAULT false,
    off_reason  text NOT NULL DEFAULT '',          -- set when the plugin could not reach the person
    updated_at  timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, plugin_id, channel)
);
-- deliveries waiting for the plugin, written in the transaction of the
-- notification; sent by the job sdk.notify.deliver with retries
CREATE TABLE sdk_notify_outbox (
    id          bigserial PRIMARY KEY,
    plugin_id   text NOT NULL,
    channel     text NOT NULL,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    lang        text NOT NULL DEFAULT '',
    kind        text NOT NULL,
    title       text NOT NULL,
    body        text NOT NULL DEFAULT '',
    url         text NOT NULL DEFAULT '',
    delivery_id text NOT NULL,
    attempts    int NOT NULL DEFAULT 0,
    next_at     timestamptz NOT NULL DEFAULT now(),
    last_error  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX sdk_notify_outbox_due ON sdk_notify_outbox(next_at, id);

-- ---------------------------------------------------------------- webhooks
-- HTTP notifications about events (Teams, Slack, generic JSON).
CREATE TABLE webhooks (
    id           bigserial PRIMARY KEY,
    name         text NOT NULL,
    url          text NOT NULL,
    format       text NOT NULL DEFAULT 'json' CHECK (format IN ('json', 'slack', 'teams')),
    secret       text NOT NULL DEFAULT '',          -- HMAC-SHA256 signing key (json format)
    events       text[] NOT NULL DEFAULT '{}',      -- e.g. element.update, event.registration; empty = all
    category_id  bigint REFERENCES categories(id) ON DELETE CASCADE, -- only changes below this category
    enabled      boolean NOT NULL DEFAULT true,
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    last_status  int NOT NULL DEFAULT 0,
    last_error   text NOT NULL DEFAULT '',
    last_at      timestamptz
);

-- Deliveries waiting or retried (oldest first).
CREATE TABLE webhook_deliveries (
    id           bigserial PRIMARY KEY,
    webhook_id   bigint NOT NULL REFERENCES webhooks(id) ON DELETE CASCADE,
    event        text NOT NULL,
    payload      jsonb NOT NULL,
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'delivered', 'failed')),
    attempts     int NOT NULL DEFAULT 0,
    next_at      timestamptz NOT NULL DEFAULT now(),
    last_status  int NOT NULL DEFAULT 0,
    last_error   text NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    delivered_at timestamptz
);
CREATE INDEX webhook_deliveries_due ON webhook_deliveries(next_at) WHERE status = 'pending';
CREATE INDEX webhook_deliveries_hook ON webhook_deliveries(webhook_id, created_at DESC);

-- ---------------------------------------------------------------- system
-- Generation of the guest cache: incremented on every change so all nodes
-- (and changes made by CLI processes) invalidate their in-memory caches.
CREATE TABLE cache_state (
    id          int PRIMARY KEY DEFAULT 1 CHECK (id = 1),
    generation  bigint NOT NULL DEFAULT 0
);
INSERT INTO cache_state DEFAULT VALUES;

-- One-time notifications already sent (e.g. "PostgreSQL 19 recommended",
-- "PostgreSQL 18 support ends in 30 days").
CREATE TABLE system_notices (
    key      text PRIMARY KEY,
    sent_at  timestamptz NOT NULL DEFAULT now()
);

-- one node of a cluster restarts at a time (rolling restart after plugin builds)
CREATE TABLE cluster_lease (
    name   text PRIMARY KEY,
    holder text NOT NULL,
    until  timestamptz NOT NULL
);

-- ---------------------------------------------------------------- demo content
-- everything the demo created (Administration -> Demo), removed without a
-- trace by "remove demo"; kind: category, element, medium, user, group,
-- menu, block, carousel, event, comment, file (ref = hash) ...
CREATE TABLE demo_objects (
    seq        bigserial PRIMARY KEY,
    kind       text NOT NULL,
    ref        text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    UNIQUE (kind, ref)
);

-- The days the demo was built anew by the setting demo.rebuild_at: one
-- row per day, so that the rebuild runs once a day, also in a cluster.
CREATE TABLE demo_rebuilds (
    day        date PRIMARY KEY,
    at         timestamptz NOT NULL DEFAULT now()
);


-- External feeds (RSS/Atom) of reading plugins and macros: the items as
-- last fetched; a worker refreshes feeds in use every 10 minutes.
CREATE TABLE feed_cache (
    url        text NOT NULL,
    kind       text NOT NULL DEFAULT 'rss' CHECK (kind IN ('rss', 'ical')),
    items      jsonb NOT NULL DEFAULT '[]',        -- rss: the parsed items
    body       text NOT NULL DEFAULT '',          -- ical: the calendar as fetched
    fetched_at timestamptz,
    used_at    timestamptz NOT NULL DEFAULT now(),
    error      text NOT NULL DEFAULT '',
    PRIMARY KEY (kind, url)                        -- one address may serve as feed and as calendar
);

-- Images of feeds, loaded by the wiki when it fetches the feed and kept in
-- the file storage (hash): pages show them from the wiki
-- (/api/v1/files/HASH), a reader's browser never asks the feed's server
-- (feedfetch/images.go). Forgotten after a week unused; the file storage
-- then deletes the file.
CREATE TABLE feed_images (
    url     text PRIMARY KEY,
    hash    text NOT NULL,
    used_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX feed_images_hash ON feed_images(hash);
CREATE INDEX feed_images_used ON feed_images(used_at);

-- Link previews stored for all readers of a page (block "link-preview",
-- mode "stored"): what a plugin said about an address, fetched with the
-- connection of the person who saved the version in lang. Readers see it
-- without the plugin; guests only with guests.
CREATE TABLE element_link_previews (
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    lang        text NOT NULL,
    url         text NOT NULL CHECK (length(url) <= 2048),
    plugin_id   text NOT NULL,
    title       text NOT NULL DEFAULT '' CHECK (length(title) <= 1000),
    description text NOT NULL DEFAULT '' CHECK (length(description) <= 3000),
    status      text NOT NULL DEFAULT '' CHECK (length(status) <= 200),
    fetched_at  timestamptz NOT NULL,
    fetched_by  bigint REFERENCES users(id) ON DELETE SET NULL, -- who fetched it
    guests      boolean NOT NULL DEFAULT false,
    PRIMARY KEY (element_id, lang, url)
);

-- Data of blocks and plugins for reports (content/data.go): one entry per
-- use of a block with data (source "macro") or written by a plugin (source:
-- its id), per element and language; indexed columns for filtering, the
-- rest as JSON. Gone with the element.
CREATE TABLE element_data (
    element_id bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    lang       text NOT NULL,
    kind       text NOT NULL,
    source     text NOT NULL,
    idx        int NOT NULL CHECK (idx >= 1),
    rev        int NOT NULL DEFAULT 0,
    data       jsonb NOT NULL DEFAULT '{}',
    state      text,
    day        date,
    at         timestamptz,
    person     bigint,
    num        numeric,
    ref        bigint,
    label      text,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (element_id, lang, kind, source, idx)
);
CREATE INDEX element_data_kind ON element_data(kind, state, day);
CREATE INDEX element_data_person ON element_data(kind, person) WHERE person IS NOT NULL;
CREATE INDEX element_data_ref ON element_data(kind, ref) WHERE ref IS NOT NULL;
CREATE INDEX element_data_at ON element_data(kind, at) WHERE at IS NOT NULL;
CREATE INDEX element_data_data ON element_data USING gin (data jsonb_path_ops);

-- The registered kinds of data and how far their entries are built (a new
-- kind or version is built again from the latest revisions).
CREATE TABLE data_kinds (
    kind       text PRIMARY KEY,
    version    int NOT NULL,
    cursor     bigint NOT NULL DEFAULT 0,
    done       boolean NOT NULL DEFAULT false,
    started_at timestamptz NOT NULL DEFAULT now(),
    built_at   timestamptz
);

-- ---------------------------------------------------------------- consent
-- who accepted which version of the privacy policy, and when (proof;
-- config consent.privacy). Cookie choices stay in the browser.
CREATE TABLE consents (
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- privacy: the privacy policy (only ever accepted); purpose:<id>: a
    -- voluntary consent to a purpose of a plugin (internal/consent),
    -- granted or declined, changed by the person at any time
    kind        text NOT NULL CHECK (kind = 'privacy' OR kind ~ '^purpose:[a-z][a-z0-9-]*(\.[a-z][a-z0-9_-]*)+$'),
    version     integer NOT NULL CHECK (version >= 1),
    granted     boolean NOT NULL DEFAULT true CHECK (granted OR kind <> 'privacy'),
    accepted_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, kind, version)
);
CREATE INDEX consents_version ON consents (kind, version, accepted_at);

-- Copies of their own data people asked for (Art. 15/20 GDPR; plan
-- "Datenschutz-Übersicht", step 2): built in the background as a ZIP in the
-- file store, downloadable by the person only, until expires_at (7 days),
-- then removed. One copy is built at a time per person.
CREATE TABLE privacy_exports (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
    requested_at timestamptz NOT NULL DEFAULT now(),
    started_at   timestamptz,
    finished_at  timestamptz,
    expires_at   timestamptz,
    file         text,                 -- hash in the file store
    size         bigint,
    error        text NOT NULL DEFAULT '' CHECK (length(error) <= 2000)
);
CREATE UNIQUE INDEX privacy_exports_open ON privacy_exports (user_id) WHERE status IN ('pending', 'running');
CREATE INDEX privacy_exports_due ON privacy_exports (status, requested_at);

-- Changes a person asked for in chat through an SDK plugin
-- (Connections.RequestConfirmation, manifest chat_actions; decision of
-- the project owner of 29.12.2026, proposal A2). The person confirms or
-- refuses each in the wiki, signed in as always; only then the wiki runs
-- the action with the person's full rights. Only the SHA-256 of the code
-- of the address is kept. status: pending, running (being carried out),
-- confirmed, refused, failed, expired.
CREATE TABLE chat_confirmations (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    code_hash    text NOT NULL UNIQUE CHECK (code_hash ~ '^[0-9a-f]{64}$'),
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plugin_id    text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 200),
    action_id    text NOT NULL CHECK (length(action_id) BETWEEN 1 AND 200),
    method       text NOT NULL CHECK (method IN ('POST', 'PUT', 'PATCH', 'DELETE')),
    path         text NOT NULL CHECK (path LIKE '/api/v1/%' AND length(path) <= 2000),
    body         jsonb,
    summary      text NOT NULL CHECK (length(summary) <= 2000),
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'confirmed', 'refused', 'failed', 'expired')),
    result       int,
    created_at   timestamptz NOT NULL DEFAULT now(),
    expires_at   timestamptz NOT NULL,
    decided_at   timestamptz
);
CREATE INDEX chat_confirmations_user ON chat_confirmations (user_id, created_at DESC);
CREATE INDEX chat_confirmations_open ON chat_confirmations (expires_at) WHERE status IN ('pending', 'running');

-- Exports of pages and categories by SDK plugins for a person
-- (internal/app/sdkexports.go): built in the background with the person's
-- rights, fetched only by the person until expires_at, then removed.
CREATE TABLE plugin_exports (
    id           bigserial PRIMARY KEY,
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plugin       text NOT NULL,
    exporter     text NOT NULL,
    objects      jsonb NOT NULL,
    recursive    boolean NOT NULL DEFAULT false,
    options      jsonb NOT NULL DEFAULT '{}',
    lang         text NOT NULL DEFAULT 'en',
    status       text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending', 'running', 'done', 'failed')),
    requested_at timestamptz NOT NULL DEFAULT now(),
    started_at   timestamptz,
    finished_at  timestamptz,
    expires_at   timestamptz,
    file         text,                 -- hash in the file store
    name         text NOT NULL DEFAULT '',
    content_type text NOT NULL DEFAULT '',
    size         bigint,
    error        text NOT NULL DEFAULT '' CHECK (length(error) <= 2000)
);
CREATE INDEX plugin_exports_due ON plugin_exports (status, requested_at);
CREATE INDEX plugin_exports_user ON plugin_exports (user_id, requested_at);

-- Requests of people to delete their data (Art. 17 GDPR; plan
-- "Datenschutz-Löschen", part A): an administrator confirms or rejects
-- (with a reason); confirmed requests are carried out by the guided
-- deletion. The request goes with the account (the audit log keeps the
-- proof, without the reason).
CREATE TABLE privacy_erase_requests (
    id            bigserial PRIMARY KEY,
    user_id       bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    status        text NOT NULL DEFAULT 'open' CHECK (status IN ('open', 'confirmed', 'rejected', 'withdrawn')),
    reason        text NOT NULL CHECK (length(reason) BETWEEN 1 AND 2000),
    requested_at  timestamptz NOT NULL DEFAULT now(),
    decided_by    bigint REFERENCES users(id) ON DELETE SET NULL,
    decided_at    timestamptz,
    decision_note text NOT NULL DEFAULT '' CHECK (length(decision_note) <= 2000)
);
CREATE UNIQUE INDEX privacy_erase_requests_open ON privacy_erase_requests (user_id) WHERE status IN ('open', 'confirmed');
CREATE INDEX privacy_erase_requests_status ON privacy_erase_requests (status, requested_at);

-- ---------------------------------------------------------------- data of SDK plugins about people
-- An SDK plugin's own data about a person (manifest: person_data): one
-- value per plugin, person and key, checked against the plugin's schema.
-- Personal data of the kind core.plugin_data: counted, copied and erased
-- with the person by the wiki itself. It stays when the plugin is removed
-- (as the plugin's other data) until the person is erased.
CREATE TABLE plugin_person_data (
    plugin_id  text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- the key of person_data (named so: a column "key" is withheld from
    -- copies of one's data as if it held a secret)
    name       text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,39}$'),
    value      jsonb NOT NULL CHECK (octet_length(value::text) <= 32768),
    version    bigint NOT NULL DEFAULT 1 CHECK (version >= 1),
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, user_id, name)
);
CREATE INDEX plugin_person_data_user ON plugin_person_data (user_id);

-- Content policies of SDK plugins that did not answer (off, too slow, no
-- valid verdict): shown to the administration until the policy answers
-- again; the administrators are told at the first failure and then at most
-- once an hour (internal/app/sdkpolicyfailures.go).
CREATE TABLE sdk_policy_failures (
    plugin_id   text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    policy      text NOT NULL CHECK (length(policy) BETWEEN 1 AND 64),
    failures    bigint NOT NULL DEFAULT 1,
    first_at    timestamptz NOT NULL DEFAULT now(),
    last_at     timestamptz NOT NULL DEFAULT now(),
    last_error  text NOT NULL DEFAULT '' CHECK (length(last_error) <= 500),
    notified_at timestamptz,
    PRIMARY KEY (plugin_id, policy)
);

-- ---------------------------------------------------------------- connections of SDK plugins
-- A person's connection of an SDK plugin to another service (manifest:
-- connections, per_person). The wiki keeps the credentials, sealed with
-- the place as AAD; the plugin never sees them (the outgoing proxy adds
-- them). Personal data of the kind core.plugin_connections (the copy holds
-- plugin, name, account, scopes and times, never the credentials).
CREATE TABLE plugin_connections (
    plugin_id    text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    name         text NOT NULL CHECK (name ~ '^[a-z][a-z0-9_-]{0,39}$'),
    user_id      bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    account      text NOT NULL DEFAULT '' CHECK (length(account) <= 320),
    scopes       text[] NOT NULL DEFAULT '{}',
    access       bytea NOT NULL,
    refresh      bytea,
    expires_at   timestamptz,
    status       text NOT NULL DEFAULT 'connected' CHECK (status IN ('connected', 'expired')),
    connected_at timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (plugin_id, name, user_id)
);
CREATE INDEX plugin_connections_user ON plugin_connections (user_id);

-- Connections that went (disconnected, their account deleted or erased):
-- the service is asked to end them (RFC 7009) by the job
-- plugin.connections.revoke, then the row goes. Written by the trigger in
-- the transaction that removed the connection, so no removal is missed.
CREATE TABLE plugin_connection_revocations (
    id         bigserial PRIMARY KEY,
    plugin_id  text NOT NULL,
    name       text NOT NULL,
    user_id    bigint NOT NULL,
    access     bytea NOT NULL,
    refresh    bytea,
    attempts   int NOT NULL DEFAULT 0,
    next_at    timestamptz NOT NULL DEFAULT now(),
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plugin_connection_revocations_next ON plugin_connection_revocations (next_at);
CREATE FUNCTION plugin_connections_revoke() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    INSERT INTO plugin_connection_revocations (plugin_id, name, user_id, access, refresh)
        VALUES (OLD.plugin_id, OLD.name, OLD.user_id, OLD.access, OLD.refresh);
    RETURN OLD;
END $$;
CREATE TRIGGER plugin_connections_revoke AFTER DELETE ON plugin_connections
    FOR EACH ROW EXECUTE FUNCTION plugin_connections_revoke();

-- Lists from sources of SDK plugins kept for the one person who read them
-- (config plugins.sdk_source_keep; never shared between people). The
-- answer is the plugin's, as it came (protobuf, sealed like secrets with
-- its place as AAD); the elements of the wiki in it are filtered by the
-- rights of the reader each time it is shown. Personal data of the kind
-- core.plugin_connections. Gone when the person's last session ends
-- (signing out, disabling the account), with the person's connection of
-- the plugin, with the account, when the plugin is removed or keeping is
-- switched off, and after expires_at (job plugin.sources.cleanup).
CREATE TABLE sdk_source_kept (
    -- whose list: a person ("u:<id>") or the session of a guest ("g:<hash
    -- of the cookie>", lists read through the connection of the wiki)
    visitor    text NOT NULL CHECK (visitor ~ '^(u:[0-9]+|g:[0-9a-f]{64})$'),
    user_id    bigint REFERENCES users(id) ON DELETE CASCADE,
    plugin_id  text NOT NULL CHECK (length(plugin_id) BETWEEN 1 AND 64),
    kind       text NOT NULL CHECK (length(kind) BETWEEN 1 AND 31),
    key        bytea NOT NULL CHECK (length(key) = 32),   -- SHA-256 of the settings of the block and the page
    answer     bytea NOT NULL,
    bytes      int NOT NULL CHECK (bytes >= 0),
    stored_at  timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (visitor, plugin_id, kind, key),
    CHECK ((user_id IS NOT NULL) = (visitor LIKE 'u:%'))
);
CREATE INDEX sdk_source_kept_user ON sdk_source_kept (user_id) WHERE user_id IS NOT NULL;
CREATE INDEX sdk_source_kept_expires ON sdk_source_kept (expires_at);
-- Tokens of the frames of views of way 2 (internal/app/sdkremoteui.go):
-- only the SHA-256 of the random token, what it opens, until when; taken
-- (removed) once when the frame is opened, else removed when expired.
-- Hits of the statistics waiting for the analytics of SDK plugins
-- (internal/app/sdkanalytics.go): one row per plugin and hit, kept with
-- the counts in one transaction, removed when delivered or too old; a
-- person only where the reader consented (site.stats), removed with them.
CREATE TABLE analytics_outbox (
    id          bigserial PRIMARY KEY,
    plugin      text NOT NULL,
    at          timestamptz NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('view', 'search', 'download')),
    object_kind text NOT NULL DEFAULT '',
    object_id   bigint NOT NULL DEFAULT 0,
    user_id     bigint REFERENCES users(id) ON DELETE CASCADE,
    -- the consent naming the reader rests on, checked again on delivery
    consent_kind    text NOT NULL DEFAULT '',
    consent_version int NOT NULL DEFAULT 0,
    query       text NOT NULL DEFAULT '',
    attempts    int NOT NULL DEFAULT 0,
    next_at     timestamptz NOT NULL DEFAULT now(),
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX analytics_outbox_due ON analytics_outbox (plugin, next_at, id);
CREATE INDEX analytics_outbox_user ON analytics_outbox (user_id) WHERE user_id IS NOT NULL;
CREATE TABLE ui_frame_tokens (
    token_hash bytea PRIMARY KEY CHECK (length(token_hash) = 32),
    plugin     text NOT NULL,
    view       text NOT NULL,
    lang       text NOT NULL,
    expires_at timestamptz NOT NULL
);
CREATE INDEX ui_frame_tokens_expires ON ui_frame_tokens (expires_at);
-- Signatures of requests to inbound endpoints of SDK plugins, remembered
-- against replays until expires_at (SHA-256 of the signature);
-- internal/server/api_sdkinbound.go.
CREATE TABLE sdk_inbound_seen (
    plugin     text NOT NULL,
    action     text NOT NULL,
    digest     bytea NOT NULL CHECK (length(digest) = 32),
    expires_at timestamptz NOT NULL,
    PRIMARY KEY (plugin, action, digest)
);
CREATE INDEX sdk_inbound_seen_expires ON sdk_inbound_seen (expires_at);
-- The state of each inbound endpoint for the administration: the last
-- request taken, the last refused one with its reason, and how many were
-- refused (internal/server/api_sdkinbound.go).
CREATE TABLE sdk_inbound_stats (
    plugin     text NOT NULL,
    action     text NOT NULL,
    ok_at      timestamptz,
    refused_at timestamptz,
    refused    bigint NOT NULL DEFAULT 0,
    reason     text NOT NULL DEFAULT '',
    PRIMARY KEY (plugin, action)
);
-- E-mail to SDK plugins (inbound_mail): one row per mail and address of a
-- plugin, written in the same transaction as the decision about it and
-- before the mail is marked read in the mailbox, so nothing is lost. The
-- content (payload, the request to the plugin) is kept only until the
-- plugin took it; the rows go after sdk_mail_in_keep_days
-- (internal/app/sdkinboundmail.go).
CREATE TABLE sdk_inbound_mail (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    plugin       text NOT NULL,
    address      text NOT NULL,                  -- the address of the manifest
    recipient    text NOT NULL,                  -- the sub-address the mail was sent to
    message_id   text NOT NULL,
    from_address text NOT NULL DEFAULT '',
    checked      boolean NOT NULL DEFAULT false, -- DMARC of the sender passed (own Authentication-Results)
    user_id      bigint,                         -- the person of a checked sender, if exactly one has the address
    auto         boolean NOT NULL DEFAULT false, -- an automatic mail: never answered
    status       text NOT NULL CHECK (status IN ('queued', 'delivered', 'refused', 'failed')),
    reason       text NOT NULL DEFAULT '',
    attempts     int NOT NULL DEFAULT 0,
    next_at      timestamptz NOT NULL DEFAULT now(),
    payload      bytea CHECK (payload IS NULL OR status = 'queued' OR status = 'failed'),
    created_at   timestamptz NOT NULL DEFAULT now(),
    done_at      timestamptz,
    replied_at   timestamptz,
    UNIQUE (plugin, recipient, message_id)
);
CREATE INDEX sdk_inbound_mail_due ON sdk_inbound_mail (next_at) WHERE status = 'queued';
CREATE INDEX sdk_inbound_mail_plugin ON sdk_inbound_mail (plugin, created_at DESC);
CREATE INDEX sdk_inbound_mail_replied ON sdk_inbound_mail (from_address, replied_at) WHERE replied_at IS NOT NULL;
CREATE INDEX sdk_inbound_mail_created ON sdk_inbound_mail (created_at);
-- The calendar a person chose at another service (calendar_providers of
-- SDK plugins, one per person): the wiki writes the events the person is
-- registered for into it (internal/app/sdkcalendar.go).
CREATE TABLE calendar_choices (
    user_id   bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    plugin    text NOT NULL,
    provider  text NOT NULL,
    chosen_at timestamptz NOT NULL DEFAULT now(),
    -- others may see when the person is busy, without anything about the
    -- events (decision of the project owner of 21.12.2026; off by default)
    share_busy boolean NOT NULL DEFAULT false
);
-- Events waiting for the calendar of a person, written in the transaction
-- of the change; a later entry for the same event replaces a waiting one.
-- Delivered entries go; failed ones stay until an administrator acts.
CREATE TABLE calendar_outbox (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plugin     text NOT NULL,
    provider   text NOT NULL,
    event_uid  text NOT NULL CHECK (length(event_uid) BETWEEN 1 AND 255),
    op         text NOT NULL CHECK (op IN ('put', 'delete')),
    payload    bytea NOT NULL,
    status     text NOT NULL DEFAULT 'queued' CHECK (status IN ('queued', 'failed')),
    attempts   int NOT NULL DEFAULT 0,
    next_at    timestamptz NOT NULL DEFAULT now(),
    reason     text NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX calendar_outbox_due ON calendar_outbox (next_at) WHERE status = 'queued';
CREATE INDEX calendar_outbox_user ON calendar_outbox (user_id, event_uid);
CREATE INDEX calendar_outbox_plugin ON calendar_outbox (plugin, status);
-- Whether an SDK plugin may act for a person who writes to it from
-- outside (by e-mail or in a chat), as the person chose; without a row the
-- administration's trust of the plugin decides (internal/app/sdkacting.go).
CREATE TABLE sdk_act_choices (
    user_id    bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plugin     text NOT NULL,
    way        text NOT NULL CHECK (way IN ('mail', 'chat')),
    act        boolean NOT NULL,
    updated_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, plugin, way)
);
-- Lists from sources read through the connection of the wiki for guests,
-- counted per day: per session of a guest (hash of the cookie) and for all
-- guests ("*"); internal/app/sdksourceguests.go.
CREATE TABLE sdk_source_guest_calls (
    day   date NOT NULL,
    guest text NOT NULL CHECK (guest = '*' OR guest ~ '^[0-9a-f]{64}$'),
    calls int NOT NULL DEFAULT 0,
    PRIMARY KEY (day, guest)
);
CREATE INDEX sdk_source_kept_plugin ON sdk_source_kept (plugin_id);
CREATE FUNCTION sdk_source_kept_session_end() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM sessions WHERE user_id = OLD.user_id AND kind = 'web') THEN
        DELETE FROM sdk_source_kept WHERE user_id = OLD.user_id;
    END IF;
    RETURN OLD;
END $$;
CREATE TRIGGER sdk_source_kept_session_end AFTER DELETE ON sessions
    FOR EACH ROW WHEN (OLD.kind = 'web') EXECUTE FUNCTION sdk_source_kept_session_end();
CREATE FUNCTION sdk_source_kept_disconnect() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM sdk_source_kept WHERE user_id = OLD.user_id AND plugin_id = OLD.plugin_id;
    RETURN OLD;
END $$;
CREATE TRIGGER sdk_source_kept_disconnect AFTER DELETE ON plugin_connections
    FOR EACH ROW EXECUTE FUNCTION sdk_source_kept_disconnect();

-- A sign-in at another service in progress (OAuth 2.0 with PKCE): used
-- once, within minutes, by the person who started it.
CREATE TABLE plugin_connect_states (
    state       text PRIMARY KEY CHECK (length(state) BETWEEN 32 AND 128),
    plugin_id   text NOT NULL,
    name        text NOT NULL,
    user_id     bigint REFERENCES users(id) ON DELETE CASCADE,
    instance    boolean NOT NULL DEFAULT false,
    verifier    bytea NOT NULL,
    scopes      text[] NOT NULL DEFAULT '{}',
    return_path text NOT NULL CHECK (return_path ~ '^/[^/\\]'),
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (instance OR user_id IS NOT NULL)
);
CREATE INDEX plugin_connect_states_created ON plugin_connect_states (created_at);

-- ---------------------------------------------------------------- plugin accounts
-- the account of an SDK plugin gets no session, role, key or rule here
-- (refuse_plugin_account, created with the accounts)
CREATE TRIGGER sessions_no_plugin BEFORE INSERT OR UPDATE ON sessions
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER mfa_enroll_no_plugin BEFORE INSERT OR UPDATE ON mfa_enroll
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER auth_challenges_no_plugin BEFORE INSERT OR UPDATE ON auth_challenges
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER mfa_pending_no_plugin BEFORE INSERT OR UPDATE ON mfa_pending
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER user_roles_no_plugin BEFORE INSERT OR UPDATE ON user_roles
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER api_keys_no_plugin BEFORE INSERT OR UPDATE ON api_keys
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('user_id');
CREATE TRIGGER acl_rules_no_plugin BEFORE INSERT OR UPDATE ON acl_rules
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('subject_id', 'subject');
CREATE TRIGGER element_rules_no_plugin BEFORE INSERT OR UPDATE ON element_rules
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('subject_id', 'subject');
CREATE TRIGGER instance_rules_no_plugin BEFORE INSERT OR UPDATE ON instance_rules
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('subject_id', 'subject');
CREATE TRIGGER media_acl_no_plugin BEFORE INSERT OR UPDATE ON media_acl
    FOR EACH ROW EXECUTE FUNCTION refuse_plugin_account('subject_id', 'subject');

-- Runs of the full import (internal/importer, plan-import-technik.md): an
-- import file uploaded in parts or named by path below import.dir, its dry
-- run and the report. The file itself lies in the storage (imports/).
CREATE TABLE import_runs (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    file_name   text NOT NULL,
    -- checksum and size: given at the start of an upload, known at the end
    -- of a delivery by a plugin (NULL only while it delivers)
    file_sha256 text CHECK (file_sha256 ~ '^[0-9a-f]{64}$'),
    file_bytes  bigint CHECK (file_bytes > 0),
    received    bigint NOT NULL DEFAULT 0 CHECK (received BETWEEN 0 AND coalesce(file_bytes, 0)),
    server_path text,                          -- a file below import.dir: never removed by the wiki
    -- the test run (the writing without writing) and the writing: queued,
    -- running, done; a writing stopped by an error goes on when started
    -- again (import_refs)
    state       text NOT NULL CHECK (state IN ('uploading', 'delivering', 'queued', 'checking', 'checked', 'refused', 'failed',
                                               'test_queued', 'testing', 'tested',
                                               'write_queued', 'writing', 'written', 'write_failed', 'undoing', 'undone')),
    progress    int NOT NULL DEFAULT 0 CHECK (progress BETWEEN 0 AND 1000),
    manifest    jsonb,
    report      jsonb,
    answers     jsonb NOT NULL DEFAULT '{}',
    -- the person who started the test run or the writing: it runs with
    -- their rights
    written_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    -- the report of the test run or of the writing (counts, how people
    -- were matched, what was refused or left out and why)
    result      jsonb,
    error       text NOT NULL DEFAULT '',
    -- the end of the last writing: what changed after it counts as edited,
    -- and the run is not undone (decision of 22.12.2026)
    written_at  timestamptz,
    -- an import file an SDK plugin delivered (importers): plugin, importer
    -- and the warnings of the delivery; never the answers to its form,
    -- which may hold the access to the source
    delivery    jsonb,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (state IN ('delivering', 'failed') OR (file_sha256 IS NOT NULL AND file_bytes IS NOT NULL))
);
CREATE INDEX import_runs_queued ON import_runs (id) WHERE state IN ('queued', 'checking', 'test_queued', 'testing', 'write_queued', 'writing');

-- What a run created, per ref of the import file: a second writing of the
-- same run creates nothing twice and goes on where it stopped; the whole
-- import can be taken back from here.
CREATE TABLE import_refs (
    run_id     bigint NOT NULL REFERENCES import_runs(id) ON DELETE CASCADE,
    ref        text NOT NULL,
    kind       text NOT NULL CHECK (kind IN ('category', 'element', 'draft', 'draft_file', 'rules', 'file', 'comment', 'links', 'template', 'redirect', 'old_id', 'group', 'event')),
    target_id  bigint NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (run_id, ref)
);
-- Old identifiers of the source (decision of 22.12.2026): the redirect
-- lines of an import name a page or space of the source by its number, its
-- space key and its title. The wiki keeps them, so that an old address of
-- the forms in import_old_addresses leads to what the line became. An
-- administrator deletes them by source system when they are no longer
-- needed; a deleted target takes its rows with it.
CREATE TABLE import_old_ids (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    system      text NOT NULL CHECK (system <> '' AND length(system) <= 100),
    kind        text NOT NULL CHECK (kind <> '' AND length(kind) <= 100),
    old_id      text NOT NULL DEFAULT '' CHECK (length(old_id) <= 200),
    space       text NOT NULL DEFAULT '' CHECK (length(space) <= 200),
    title       text NOT NULL DEFAULT '' CHECK (length(title) <= 1000),
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    category_id bigint REFERENCES categories(id) ON DELETE CASCADE,
    run_id      bigint REFERENCES import_runs(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((element_id IS NULL) <> (category_id IS NULL)),
    CHECK (old_id <> '' OR title <> '')
);
CREATE INDEX import_old_ids_id ON import_old_ids (system, old_id) WHERE old_id <> '';
CREATE INDEX import_old_ids_title ON import_old_ids (system, space, lower(title)) WHERE title <> '';
CREATE INDEX import_old_ids_element ON import_old_ids (element_id) WHERE element_id IS NOT NULL;
CREATE INDEX import_old_ids_category ON import_old_ids (category_id) WHERE category_id IS NOT NULL;
CREATE INDEX import_old_ids_run ON import_old_ids (run_id) WHERE run_id IS NOT NULL;

-- The forms of old addresses of a source system (importfile.Address), from
-- the manifests of its imports.
CREATE TABLE import_old_addresses (
    system     text NOT NULL CHECK (system <> '' AND length(system) <= 100),
    pattern    text NOT NULL CHECK (pattern LIKE '/%' AND length(pattern) <= 200),
    kind       text NOT NULL CHECK (kind IN ('element', 'category')),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (system, pattern)
);

ALTER TABLE element_revisions ADD CONSTRAINT element_revisions_import_run
    FOREIGN KEY (import_run) REFERENCES import_runs(id) ON DELETE SET NULL;
CREATE INDEX element_revisions_import_run ON element_revisions(import_run) WHERE import_run IS NOT NULL;

-- the names of authors of the source without an account, in the order of
-- the list of names without an account (content.ImportNameKeySQL: the
-- first 500 characters, then the MD5 of the whole name, so that no name is
-- too long for the index)
CREATE INDEX element_revisions_imported_author ON element_revisions((left(imported_author, 500) COLLATE "C"), (md5(imported_author) COLLATE "C")) WHERE imported_author IS NOT NULL;

-- A name of the source without an account assigned to an account later
-- (decision of the project owner of 29.12.2026, proposal A5). Never done
-- by the wiki on its own. The versions (and, through their plugins,
-- comments) that got the account are kept, so that the assignment can be
-- taken back while they exist. A deleted account takes its assignments
-- with it.
CREATE TABLE import_name_assignments (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text NOT NULL CHECK (name <> ''),
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    -- how many versions, and by plugin how many of its entries (e.g.
    -- {"core.comments": 3}), got the account; taking it back needs each of
    -- these plugins on
    revisions   int NOT NULL CHECK (revisions >= 0),
    parts       jsonb NOT NULL DEFAULT '{}',
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX import_name_assignments_user ON import_name_assignments(user_id);
CREATE INDEX import_name_assignments_created_by ON import_name_assignments(created_by) WHERE created_by IS NOT NULL;

-- The versions an assignment gave the account, with who they stood with
-- before (the person who owned the category above).
CREATE TABLE import_name_assigned_revisions (
    assignment_id     bigint NOT NULL REFERENCES import_name_assignments(id) ON DELETE CASCADE,
    revision_id       bigint NOT NULL REFERENCES element_revisions(id) ON DELETE CASCADE,
    created_by_before bigint REFERENCES users(id) ON DELETE SET NULL,
    PRIMARY KEY (assignment_id, revision_id)
);
CREATE INDEX import_name_assigned_revisions_revision ON import_name_assigned_revisions(revision_id);
CREATE INDEX import_name_assigned_revisions_before ON import_name_assigned_revisions(created_by_before) WHERE created_by_before IS NOT NULL;

-- The pages whose newest version got the account: "changed by" shows it,
-- and taking the assignment back shows the name again.
CREATE TABLE import_name_assigned_elements (
    assignment_id     bigint NOT NULL REFERENCES import_name_assignments(id) ON DELETE CASCADE,
    element_id        bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    updated_by_before bigint REFERENCES users(id) ON DELETE SET NULL,
    PRIMARY KEY (assignment_id, element_id)
);
CREATE INDEX import_name_assigned_elements_element ON import_name_assigned_elements(element_id);
CREATE INDEX import_name_assigned_elements_before ON import_name_assigned_elements(updated_by_before) WHERE updated_by_before IS NOT NULL;
