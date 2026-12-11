-- Microsoft Teams: linked accounts (with the personal chat of the bot),
-- codes to link them, the messages still to deliver and the activities
-- already taken (no replays).

-- One Teams account (Entra object id) per wiki account and the other way
-- round; the personal chat with the bot gets the notifications.
CREATE TABLE plugin_chat_teams_links (
    user_id         bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    aad_object_id   text NOT NULL UNIQUE CHECK (aad_object_id ~ '^[0-9a-fA-F-]{36}$'),
    tenant_id       text NOT NULL CHECK (tenant_id ~ '^[0-9a-fA-F-]{36}$'),
    service_url     text NOT NULL CHECK (length(service_url) BETWEEN 9 AND 300),
    conversation_id text NOT NULL CHECK (length(conversation_id) BETWEEN 1 AND 500),
    notify          boolean NOT NULL DEFAULT true,
    full_text       boolean NOT NULL DEFAULT false,
    linked_at       timestamptz NOT NULL DEFAULT now()
);

-- A code a person got in the wiki to link the Teams account (only its
-- SHA-256 is kept; one per person, short-lived, used once).
CREATE TABLE plugin_chat_teams_codes (
    code_hash   bytea PRIMARY KEY CHECK (length(code_hash) = 32),
    user_id     bigint NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    expires_at  timestamptz NOT NULL
);
CREATE INDEX plugin_chat_teams_codes_expires ON plugin_chat_teams_codes(expires_at);

-- Messages to deliver (written in the transaction of what they are about).
CREATE TABLE plugin_chat_teams_outbox (
    id              bigserial PRIMARY KEY,
    service_url     text NOT NULL CHECK (length(service_url) BETWEEN 9 AND 300),
    conversation_id text NOT NULL CHECK (length(conversation_id) BETWEEN 1 AND 500),
    message         text NOT NULL CHECK (length(message) BETWEEN 1 AND 28000),
    attempts        integer NOT NULL DEFAULT 0,
    next_at         timestamptz NOT NULL DEFAULT now(),
    last_error      text NOT NULL DEFAULT '',
    created_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plugin_chat_teams_outbox_next ON plugin_chat_teams_outbox(next_at);

-- Ids of activities of the last day: each is taken once.
CREATE TABLE plugin_chat_teams_seen (
    activity_id text PRIMARY KEY CHECK (length(activity_id) BETWEEN 1 AND 300),
    seen_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plugin_chat_teams_seen_at ON plugin_chat_teams_seen(seen_at);
