package auth

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/db"
)

// PluginProvider is the provider of the accounts of SDK plugins
// (users.kind = 'plugin'). No sign-in provider has this id: such an
// account never signs in.
const PluginProvider = "plugin"

// PluginAccount returns the id of the account of the SDK plugin pluginID
// in the accounts q reaches (the shared accounts, or a site's own),
// creating it on first use. The account is always disabled, has no
// password, e-mail address or wiki user name, and the database refuses it
// groups, roles, keys, sessions and rules (refuse_plugin_account): it
// stands for the plugin in the audit log and in what the plugin changes,
// with only the grants the administrator confirmed for the plugin.
func PluginAccount(ctx context.Context, q db.Querier, pluginID string) (int64, error) {
	var id int64
	err := q.QueryRow(ctx, `INSERT INTO users (username, provider, subject, display_name, disabled, kind)
		VALUES ($1, 'plugin', $1, $1, true, 'plugin')
		ON CONFLICT (provider, subject) DO UPDATE SET kind = EXCLUDED.kind
		RETURNING id`, pluginID).Scan(&id)
	return id, err
}

// DeletePluginAccount deletes the account of the SDK plugin pluginID in
// the accounts q reaches; audit entries keep its name (actor) and lose
// the link to it, as for a deleted person.
func DeletePluginAccount(ctx context.Context, q db.Querier, pluginID string) error {
	_, err := q.Exec(ctx, `DELETE FROM users WHERE kind = 'plugin' AND provider = 'plugin' AND subject = $1`, pluginID)
	return err
}
