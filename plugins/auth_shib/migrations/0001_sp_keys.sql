-- Key pairs of the SAML service provider (generated on first use, renewed
-- every year: a successor is published in the metadata before it is used,
-- the predecessor still decrypts after the switch; see spkeys.go).
CREATE TABLE plugin_shib_sp (
    id              int PRIMARY KEY CHECK (id = 1),
    key_pem         text NOT NULL,
    cert_pem        text NOT NULL,
    created_at      timestamptz NOT NULL DEFAULT now(),
    next_key_pem    text,
    next_cert_pem   text,
    next_created_at timestamptz,
    prev_key_pem    text,
    prev_cert_pem   text,
    changed_at      timestamptz NOT NULL DEFAULT now(),
    CHECK ((next_key_pem IS NULL) = (next_cert_pem IS NULL) AND (next_key_pem IS NULL) = (next_created_at IS NULL)),
    CHECK ((prev_key_pem IS NULL) = (prev_cert_pem IS NULL))
);
