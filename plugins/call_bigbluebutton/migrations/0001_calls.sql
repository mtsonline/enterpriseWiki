-- Video calls with BigBlueButton: who started a call and who was invited.
-- The meeting itself lives on the BigBlueButton server; the wiki keeps only
-- what it needs to let the right people join.
CREATE TABLE plugin_bbb_calls (
    id          bigserial PRIMARY KEY,
    meeting_id  text NOT NULL UNIQUE CHECK (meeting_id ~ '^[0-9a-f]{32}$'),
    name        text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    created_by  bigint REFERENCES users(id) ON DELETE SET NULL,
    create_time bigint NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    expires_at  timestamptz NOT NULL
);
CREATE INDEX plugin_bbb_calls_expires ON plugin_bbb_calls(expires_at);

CREATE TABLE plugin_bbb_call_members (
    call_id     bigint NOT NULL REFERENCES plugin_bbb_calls(id) ON DELETE CASCADE,
    user_id     bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    moderator   boolean NOT NULL DEFAULT false,
    PRIMARY KEY (call_id, user_id)
);
CREATE INDEX plugin_bbb_call_members_user ON plugin_bbb_call_members(user_id);
