-- The data of the newsletters (pro.newsletter). Each newsletter is an
-- element of the wiki (the element type pro.newsletter.newsletter); its id
-- is the column "newsletter" here. The host runs this with the plugin's own
-- role, in its own schema.

-- Contacts of a newsletter. An active contact gets the issues as list mail
-- (ewiki_outbox.bulk_mail); its id is the subscription the wiki puts into
-- the address to leave. Data protection: no IP address is kept; who left
-- keeps only a hash of the address (so a later sign-up is a new consent),
-- the address and the name are removed.
CREATE TABLE contacts (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    newsletter      bigint NOT NULL CHECK (newsletter > 0),
    address         text CHECK (address IS NULL OR length(address) BETWEEN 3 AND 254),
    name            text NOT NULL DEFAULT '' CHECK (length(name) <= 200),
    state           text NOT NULL CHECK (state IN ('active', 'left')),
    -- how the contact came: added by a manager of the newsletter (their id)
    source          text NOT NULL CHECK (source IN ('manager')),
    added_by        bigint,
    added_at        timestamptz NOT NULL DEFAULT now(),
    left_at         timestamptz,
    -- SHA-256 of the lower-case address, kept after leaving
    address_hash    bytea NOT NULL CHECK (length(address_hash) = 32),
    CHECK ((state = 'left') = (address IS NULL))
);
CREATE UNIQUE INDEX contacts_active ON contacts (newsletter, lower(address)) WHERE state = 'active';
CREATE INDEX contacts_newsletter ON contacts (newsletter, id);

-- Issues of a newsletter: drafts until they are sent, then kept as sent
-- (text, time and the number of recipients) and never changed again.
CREATE TABLE issues (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    newsletter  bigint NOT NULL CHECK (newsletter > 0),
    subject     text NOT NULL CHECK (length(subject) BETWEEN 1 AND 200),
    body        text NOT NULL CHECK (length(body) BETWEEN 1 AND 100000),
    state       text NOT NULL DEFAULT 'draft' CHECK (state IN ('draft', 'sent')),
    created_by  bigint,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    sent_by     bigint,
    sent_at     timestamptz,
    recipients  int,
    CHECK ((state = 'sent') = (sent_at IS NOT NULL))
);
CREATE INDEX issues_newsletter ON issues (newsletter, id DESC);
