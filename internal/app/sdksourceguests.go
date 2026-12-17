package app

import (
	"context"

	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// Guests and lists from sources read through the connection of the wiki
// (plan-sdk-quellenarten-schritt3-technik.md): each such list a guest's
// browser asks the plugin for counts against two limits per day, for the
// guest's session (core.plugins.sdk_source_guest_day) and for all guests
// of the site (core.plugins.sdk_source_guests_day). A list kept for the
// guest does not count. The counts are kept in the database, so they hold
// for all processes of a cluster; the job plugin.sources.cleanup removes
// the days that are over.

// allGuests is the row that counts all guests of a day.
const allGuests = "*"

// countGuestSource counts one list for the guest (guest: the hash of the
// session; "" without a session, then only all guests count) and reports
// whether it is within both limits.
func (a *App) countGuestSource(ctx context.Context, guest string) (bool, error) {
	cfg := a.Config.Get()
	var total int64
	if err := a.DB.QueryRow(ctx, `INSERT INTO sdk_source_guest_calls (day, guest, calls) VALUES (current_date, $1, 1)
		ON CONFLICT (day, guest) DO UPDATE SET calls = sdk_source_guest_calls.calls + 1 RETURNING calls`, allGuests).Scan(&total); err != nil {
		return false, err
	}
	if total > limits.Value(cfg, limits.SDKSourceGuestsDay) {
		return false, nil
	}
	if guest == "" {
		return true, nil
	}
	var mine int64
	if err := a.DB.QueryRow(ctx, `INSERT INTO sdk_source_guest_calls (day, guest, calls) VALUES (current_date, $1, 1)
		ON CONFLICT (day, guest) DO UPDATE SET calls = sdk_source_guest_calls.calls + 1 RETURNING calls`, guest).Scan(&mine); err != nil {
		return false, err
	}
	return mine <= limits.Value(cfg, limits.SDKSourceGuestDay), nil
}

// instanceConnected reports whether the plugin has a connection of the
// instance that is connected (the connection of the wiki).
func (a *App) instanceConnected(ctx context.Context, plugin string) bool {
	var ok bool
	err := a.Instance.Shared.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_connections_instance WHERE plugin_id = $1 AND status = 'connected')`, plugin).Scan(&ok)
	return err == nil && ok
}

// cleanGuestCounts removes the counts of days that are over (job
// plugin.sources.cleanup).
func (a *App) cleanGuestCounts(ctx context.Context) error {
	_, err := a.DB.Exec(ctx, `DELETE FROM sdk_source_guest_calls WHERE day < current_date`)
	return err
}
