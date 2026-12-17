package app

import "context"

// cleanInboundSeen removes the signatures of requests to inbound endpoints
// of SDK plugins whose time against replays is over
// (internal/server/api_sdkinbound.go).
func (a *App) cleanInboundSeen(ctx context.Context) error {
	_, err := a.DB.Exec(ctx, `DELETE FROM sdk_inbound_seen WHERE expires_at < now()`)
	return err
}
