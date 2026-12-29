CREATE TABLE plugin_comments (
    id          bigserial PRIMARY KEY,
    element_id  bigint NOT NULL REFERENCES elements(id) ON DELETE CASCADE,
    parent_id   bigint REFERENCES plugin_comments(id) ON DELETE CASCADE,
    author_id   bigint REFERENCES users(id) ON DELETE SET NULL,
    author      text NOT NULL,
    body        text NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    edited      boolean NOT NULL DEFAULT false,
    deleted_at  timestamptz,
    deleted_by  text,
    -- moderation: a pending comment is seen by its author and the
    -- moderators only, until a moderator approves it
    status      text NOT NULL DEFAULT 'published' CHECK (status IN ('published', 'pending')),
    approved_by text,
    approved_at timestamptz,
    -- comments of guests: the network of the sender, shortened (IPv4 /24,
    -- IPv6 /48), for the limit per hour and the audit log
    guest_net   text,
    -- comments of the full import whose author matched no account: the
    -- name of the source (also in author) until an administrator assigns
    -- it to an account (internal/app/importnames.go)
    imported_author text
);
CREATE INDEX plugin_comments_element ON plugin_comments(element_id, id);
CREATE INDEX plugin_comments_guest_net ON plugin_comments(guest_net, created_at) WHERE guest_net IS NOT NULL;
CREATE INDEX plugin_comments_imported_author ON plugin_comments((left(imported_author, 500) COLLATE "C"), (md5(imported_author) COLLATE "C")) WHERE imported_author IS NOT NULL;

-- the comments an assignment of an imported name gave the account, so
-- that it can be taken back (importnames.go)
CREATE TABLE plugin_comments_name_assigned (
    assignment_id bigint NOT NULL REFERENCES import_name_assignments(id) ON DELETE CASCADE,
    comment_id    bigint NOT NULL REFERENCES plugin_comments(id) ON DELETE CASCADE,
    PRIMARY KEY (assignment_id, comment_id)
);
CREATE INDEX plugin_comments_name_assigned_comment ON plugin_comments_name_assigned(comment_id);

-- whether comments need approval before they are visible, set on a
-- category (for it and below) or on one page; nothing set: as above, then
-- the global setting "moderation" of the plugin
CREATE TABLE plugin_comments_moderation (
    id          bigserial PRIMARY KEY,
    category_id bigint REFERENCES categories(id) ON DELETE CASCADE,
    element_id  bigint REFERENCES elements(id) ON DELETE CASCADE,
    moderated   boolean NOT NULL,
    updated_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK ((category_id IS NULL) <> (element_id IS NULL))
);
CREATE UNIQUE INDEX plugin_comments_moderation_category ON plugin_comments_moderation(category_id) WHERE category_id IS NOT NULL;
CREATE UNIQUE INDEX plugin_comments_moderation_element ON plugin_comments_moderation(element_id) WHERE element_id IS NOT NULL;
