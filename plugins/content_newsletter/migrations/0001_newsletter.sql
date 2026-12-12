-- Newsletters: the lists with their audience in the wiki (people, groups,
-- roles), external contacts with double opt-in, opt-outs (only a hash of
-- the address), issues and the deliveries of an issue (one per recipient,
-- so a send continues after a crash and never sends twice).

CREATE TABLE plugin_newsletter_lists (
    id              bigserial PRIMARY KEY,
    name            text NOT NULL CHECK (length(name) BETWEEN 1 AND 200),
    description     text NOT NULL DEFAULT '' CHECK (length(description) <= 2000),
    from_name       text NOT NULL DEFAULT '' CHECK (length(from_name) <= 200),
    reply_to        text NOT NULL DEFAULT '' CHECK (length(reply_to) <= 320),
    -- external people may sign up (the block "Sign up for the newsletter")
    public_signup   boolean NOT NULL DEFAULT false,
    -- the consent text shown at sign-up, per language; its version is kept
    -- with every contact (proof of what was agreed to)
    consent         jsonb NOT NULL DEFAULT '{}',
    consent_version int NOT NULL DEFAULT 1,
    -- key of the unsubscribe links (HMAC of the hash of the address)
    unsub_key       bytea NOT NULL CHECK (length(unsub_key) = 32),
    created_by      bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    extra           jsonb NOT NULL DEFAULT '{}'
);

-- People of the wiki who receive a list: single people, groups, roles.
CREATE TABLE plugin_newsletter_audience (
    list_id      bigint NOT NULL REFERENCES plugin_newsletter_lists(id) ON DELETE CASCADE,
    subject_type text NOT NULL CHECK (subject_type IN ('user', 'group', 'role')),
    subject_id   bigint NOT NULL,
    PRIMARY KEY (list_id, subject_type, subject_id)
);

-- External contacts: pending until the link in the confirmation mail is
-- used (only the SHA-256 of that token is kept); unconfirmed ones are
-- removed after a few days.
CREATE TABLE plugin_newsletter_contacts (
    id              bigserial PRIMARY KEY,
    list_id         bigint NOT NULL REFERENCES plugin_newsletter_lists(id) ON DELETE CASCADE,
    email           text NOT NULL CHECK (length(email) BETWEEN 3 AND 320),
    email_hash      bytea NOT NULL CHECK (length(email_hash) = 32),
    name            text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    lang            text NOT NULL DEFAULT '' CHECK (length(lang) <= 16),
    status          text NOT NULL CHECK (status IN ('pending', 'confirmed')),
    token_hash      bytea UNIQUE,
    consent_version int NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    mailed_at       timestamptz NOT NULL DEFAULT now(),
    confirmed_at    timestamptz,
    UNIQUE (list_id, email_hash)
);
CREATE INDEX plugin_newsletter_contacts_pending ON plugin_newsletter_contacts(created_at) WHERE status = 'pending';

-- Who unsubscribed (people of the wiki and contacts alike): only the hash
-- of the address, so nobody gets an issue again without a new consent.
CREATE TABLE plugin_newsletter_optouts (
    list_id    bigint NOT NULL REFERENCES plugin_newsletter_lists(id) ON DELETE CASCADE,
    email_hash bytea NOT NULL CHECK (length(email_hash) = 32),
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (list_id, email_hash)
);

-- An issue: a draft until it is sent; "sending" while the worker hands it
-- to the mail queue, then "sent".
CREATE TABLE plugin_newsletter_issues (
    id         bigserial PRIMARY KEY,
    list_id    bigint NOT NULL REFERENCES plugin_newsletter_lists(id) ON DELETE CASCADE,
    subject    text NOT NULL CHECK (length(subject) BETWEEN 1 AND 200),
    body       jsonb NOT NULL,
    status     text NOT NULL DEFAULT 'draft' CHECK (status IN ('draft', 'sending', 'sent')),
    recipients int NOT NULL DEFAULT 0,
    created_by bigint REFERENCES users(id) ON DELETE SET NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    sent_by    bigint REFERENCES users(id) ON DELETE SET NULL,
    sent_at    timestamptz,
    extra      jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX plugin_newsletter_issues_list ON plugin_newsletter_issues(list_id, created_at DESC);
CREATE INDEX plugin_newsletter_issues_sending ON plugin_newsletter_issues(id) WHERE status = 'sending';

-- One row per recipient of an issue, written with its message in the mail
-- queue (same transaction).
CREATE TABLE plugin_newsletter_deliveries (
    issue_id   bigint NOT NULL REFERENCES plugin_newsletter_issues(id) ON DELETE CASCADE,
    email_hash bytea NOT NULL CHECK (length(email_hash) = 32),
    mail_id    bigint,
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (issue_id, email_hash)
);
