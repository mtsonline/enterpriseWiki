-- OneDrive and SharePoint: the connected Microsoft account of each person
-- (the refresh token of the delegated sign-in, sealed by the vault) and the
-- sign-ins still running (the state and the PKCE verifier, sealed, for one
-- use within minutes).
CREATE TABLE plugin_storage_m365_accounts (
    user_id       bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    ms_user_id    text NOT NULL CHECK (length(ms_user_id) BETWEEN 1 AND 100),
    account_name  text NOT NULL CHECK (length(account_name) BETWEEN 1 AND 300),
    refresh_token bytea NOT NULL,
    connected_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE plugin_storage_m365_flows (
    user_id    bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    state_hash bytea NOT NULL CHECK (length(state_hash) = 32),
    verifier   bytea NOT NULL,
    expires_at timestamptz NOT NULL
);
