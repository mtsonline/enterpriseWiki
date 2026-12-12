-- Subscribers of the circular of notes (list mail through the outbox,
-- ewiki_outbox.bulk_mail). The id is the subscription the wiki puts into
-- the address to leave the list; who leaves gets left_at, from the event
-- core.mail.unsubscribed. Subscribing again makes a new subscription.
CREATE TABLE subscribers (
    id      bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    address text NOT NULL CHECK (length(address) BETWEEN 3 AND 254),
    left_at timestamptz
);
CREATE UNIQUE INDEX subscribers_active ON subscribers (lower(address)) WHERE left_at IS NULL;
