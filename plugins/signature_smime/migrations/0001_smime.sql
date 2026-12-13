-- S/MIME certificates: of the organisation (user_id NULL, for the senders of
-- the wiki) and personal ones (for e-mails sent in the name of a person).
CREATE TABLE plugin_smime_certs (
    id            bigserial PRIMARY KEY,
    user_id       bigint REFERENCES users(id) ON DELETE CASCADE,
    label         text NOT NULL DEFAULT '',
    emails        text[] NOT NULL,            -- lower-case addresses of the certificate
    subject       text NOT NULL,
    issuer        text NOT NULL,
    serial        text NOT NULL,
    fingerprint   text NOT NULL,              -- hex SHA-256 of the certificate
    not_before    timestamptz NOT NULL,
    not_after     timestamptz NOT NULL,
    trusted       boolean NOT NULL,           -- chain verified against the system roots at upload
    chain         text NOT NULL,              -- PEM: the certificate first, then the intermediates
    -- the private key lives in the key store (table keys, K1c): one name per
    -- certificate (signature.smime/org-<n>, signature.smime/user-<id>-<n>),
    -- a renewal is the next version of that name; every version is kept
    -- until somebody deletes its certificate
    key_id        bigint NOT NULL REFERENCES keys(id),
    key_name      text NOT NULL,
    sign_mail     boolean NOT NULL DEFAULT true,
    seal          boolean NOT NULL DEFAULT false, -- organisation only: also seal signature evidence
    warned_days   int,                        -- smallest warning threshold already sent (days)
    expired_noted boolean NOT NULL DEFAULT false,
    -- revocation (K2c): checked with the revocation list of the issuer,
    -- else its OCSP server; "unknown" until an answer could be checked
    revocation        text NOT NULL DEFAULT 'unknown' CHECK (revocation IN ('good', 'revoked', 'unknown')),
    revocation_source text NOT NULL DEFAULT '',
    revocation_reason text NOT NULL DEFAULT '',
    revoked_at        timestamptz,
    revocation_checked timestamptz,
    revocation_next   timestamptz,
    revoked_noted     boolean NOT NULL DEFAULT false,
    created_by    bigint,
    created_at    timestamptz NOT NULL DEFAULT now(),
    CHECK (user_id IS NULL OR NOT seal)
);
CREATE UNIQUE INDEX plugin_smime_certs_unique ON plugin_smime_certs(fingerprint, COALESCE(user_id, 0));
CREATE INDEX plugin_smime_certs_emails ON plugin_smime_certs USING gin(emails);
CREATE INDEX plugin_smime_certs_user ON plugin_smime_certs(user_id);
CREATE INDEX plugin_smime_certs_revocation ON plugin_smime_certs(revocation_next);
CREATE UNIQUE INDEX plugin_smime_certs_key ON plugin_smime_certs(key_id);

-- a certificate that goes (deleted by hand, or with its person) takes its
-- key out of the key store: no secret part stays behind
CREATE FUNCTION plugin_smime_certs_drop_key() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    DELETE FROM keys WHERE id = OLD.key_id;
    RETURN NULL;
END $$;
CREATE TRIGGER plugin_smime_certs_drop_key AFTER DELETE ON plugin_smime_certs
    FOR EACH ROW EXECUTE FUNCTION plugin_smime_certs_drop_key();
