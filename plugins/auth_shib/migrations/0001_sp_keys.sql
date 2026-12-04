-- Key pairs of the SAML service provider (generated on first use, renewed
-- every year: a successor is published in the metadata before it is used,
-- the predecessor still decrypts after the switch; see spkeys.go).
CREATE TABLE plugin_shib_sp (
    id              int PRIMARY KEY CHECK (id = 1),
    -- the pairs are versions of auth.shib/sp in the key store (table keys):
    -- the sealed private keys stay there, these are references
    key_id          bigint NOT NULL REFERENCES keys(id),
    created_at      timestamptz NOT NULL DEFAULT now(),
    next_key_id     bigint REFERENCES keys(id),
    next_created_at timestamptz,
    prev_key_id     bigint REFERENCES keys(id),
    changed_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((next_key_id IS NULL) = (next_created_at IS NULL))
);
