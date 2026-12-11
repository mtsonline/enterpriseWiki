-- Nextcloud Files: the connected account of each person (an app password
-- only for the wiki, sealed by the vault) and the sign-ins still running
-- (Login Flow v2: the token to ask Nextcloud for the result, sealed).
CREATE TABLE plugin_storage_nextcloud_accounts (
    user_id      bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    login_name   text NOT NULL CHECK (length(login_name) BETWEEN 1 AND 200),
    app_password bytea NOT NULL,
    connected_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE plugin_storage_nextcloud_flows (
    user_id    bigint PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    token      bytea NOT NULL,
    endpoint   text NOT NULL CHECK (length(endpoint) BETWEEN 9 AND 500),
    expires_at timestamptz NOT NULL
);
