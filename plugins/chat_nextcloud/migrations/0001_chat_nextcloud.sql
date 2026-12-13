-- Nextcloud Talk: linked accounts, codes to link them, the messages still to
-- deliver and the random values of webhooks already seen (no replays).

-- One Talk account per wiki account and the other way round. room is the
-- token of the conversation that gets the notifications.
CREATE TABLE plugin_chat_nextcloud_links (
    user_id     bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    talk_user   text NOT NULL UNIQUE CHECK (length(talk_user) BETWEEN 1 AND 200),
    room        text NOT NULL CHECK (room ~ '^[A-Za-z0-9]{1,64}$'),
    room_name   text NOT NULL DEFAULT '' CHECK (length(room_name) <= 200),
    notify      boolean NOT NULL DEFAULT true,
    full_text   boolean NOT NULL DEFAULT false,
    linked_at   timestamptz NOT NULL DEFAULT now()
);

-- A code a person got in the wiki to link the Talk account: whoever sends
-- it to the bot in Talk is linked to this person (only its SHA-256 is
-- kept; one code per person, short-lived, used once).
CREATE TABLE plugin_chat_nextcloud_codes (
    code_hash   bytea PRIMARY KEY CHECK (length(code_hash) = 32),
    user_id     bigint NOT NULL UNIQUE REFERENCES users(id) ON DELETE CASCADE,
    expires_at  timestamptz NOT NULL
);
CREATE INDEX plugin_chat_nextcloud_codes_expires ON plugin_chat_nextcloud_codes(expires_at);

-- Messages to deliver (written in the transaction of what they are about).
CREATE TABLE plugin_chat_nextcloud_outbox (
    id          bigserial PRIMARY KEY,
    room        text NOT NULL CHECK (room ~ '^[A-Za-z0-9]{1,64}$'),
    message     text NOT NULL CHECK (length(message) BETWEEN 1 AND 32000),
    reference   text NOT NULL CHECK (reference ~ '^[0-9a-f]{64}$'),
    attempts    integer NOT NULL DEFAULT 0,
    next_at     timestamptz NOT NULL DEFAULT now(),
    last_error  text NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plugin_chat_nextcloud_outbox_next ON plugin_chat_nextcloud_outbox(next_at);

-- Random values of webhooks of the last day: a request is taken once.
CREATE TABLE plugin_chat_nextcloud_seen (
    random      text PRIMARY KEY CHECK (length(random) BETWEEN 32 AND 128),
    seen_at     timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX plugin_chat_nextcloud_seen_at ON plugin_chat_nextcloud_seen(seen_at);
