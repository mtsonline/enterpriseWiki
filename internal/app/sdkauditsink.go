package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// The audit log for SDK plugins that receive it (manifest audit_sink with
// the provider grant audit.export confirmed at the installation; see
// internal/sdkplugins/auditsink.go). Like the forwarding of the
// administration (internal/audit/forward.go), the job audit.plugins reads
// new entries of this site by id and hands them over in batches, oldest
// first; the place per plugin is kept in audit_forward_state
// ("plugin:<id>"), so nothing is lost or skipped when the plugin is
// stopped or slow, and only one node sends at a time (row lock). The
// plugin answers up to which id it stored the entries for good; the rest
// is sent again. A plugin starts with the entries written after it was
// first asked, as a destination of the forwarding does.

// auditSinkBatch is the most entries of one batch; auditSinkBatches the
// most batches per run and plugin.
const (
	auditSinkBatch   = 500
	auditSinkBatches = 20
)

// auditSinkID is the place of a plugin in audit_forward_state.
func auditSinkID(plugin string) string { return "plugin:" + plugin }

// sendAuditToPlugins hands the new entries of the audit log to every
// plugin that receives it (job audit.plugins).
func (a *App) sendAuditToPlugins(ctx context.Context) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	var errs []error
	for _, plugin := range a.Instance.SDK.AuditSinks() {
		if err := a.sendAuditTo(ctx, plugin); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", plugin, err))
		}
	}
	return errors.Join(errs...)
}

func (a *App) sendAuditTo(ctx context.Context, plugin string) error {
	id := auditSinkID(plugin)
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO audit_forward_state(id, last_id) VALUES ($1, (SELECT COALESCE(max(id), 0) FROM audit_log))
			ON CONFLICT (id) DO NOTHING`, id); err != nil {
			return err
		}
		var last int64
		err := tx.QueryRow(ctx, `SELECT last_id FROM audit_forward_state WHERE id = $1 FOR UPDATE SKIP LOCKED`, id).Scan(&last)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another node is sending
		}
		if err != nil {
			return err
		}
		for range auditSinkBatches {
			entries, _, err := audit.Find(ctx, tx, audit.Search{AfterID: last, Limit: auditSinkBatch})
			if err != nil || len(entries) == 0 {
				return err
			}
			stored, err := a.writeAudit(ctx, plugin, entries)
			if err != nil {
				_, _ = tx.Exec(ctx, `UPDATE audit_forward_state SET last_error = $2, errors = errors + 1, error_at = now() WHERE id = $1`, id, err.Error())
				return nil // the place stays; sent again on the next run
			}
			last = stored
			if _, err := tx.Exec(ctx, `UPDATE audit_forward_state SET last_id = $2, last_at = now(), last_error = '', errors = 0 WHERE id = $1`, id, last); err != nil {
				return err
			}
			if stored < entries[len(entries)-1].ID {
				return nil // the plugin took part of the batch: the rest next time
			}
		}
		return nil
	})
}

// writeAudit hands entries (ids rising) to the plugin and returns up to
// which id it stored them; an answer outside the batch is an error.
func (a *App) writeAudit(ctx context.Context, plugin string, entries []audit.Entry) (int64, error) {
	batch := &pluginv1.AuditBatch{Site: a.Site, Entries: make([]*pluginv1.AuditBatch_Entry, 0, len(entries))}
	for _, e := range entries {
		batch.Entries = append(batch.Entries, auditSinkEntry(e))
	}
	res, err := a.Instance.SDK.WriteAudit(ctx, plugin, batch)
	if err != nil {
		return 0, err
	}
	return storedUpTo(entries, res.GetStoredUpTo())
}

// storedUpTo checks the answer of a plugin to a batch: the id up to which
// it stored the entries must lie within the batch.
func storedUpTo(entries []audit.Entry, up int64) (int64, error) {
	first, lastID := entries[0].ID, entries[len(entries)-1].ID
	switch {
	case up < first:
		return 0, fmt.Errorf("the plugin stored nothing (stored_up_to %d, first id %d)", up, first)
	case up > lastID:
		return 0, fmt.Errorf("the plugin claims entries it did not get (stored_up_to %d, last id %d)", up, lastID)
	default:
		return up, nil
	}
}

// auditSinkEntry is an entry of the audit log as the contract has it.
func auditSinkEntry(e audit.Entry) *pluginv1.AuditBatch_Entry {
	actor := &pluginv1.Principal{Kind: pluginv1.Principal_KIND_SYSTEM, System: e.Actor}
	if e.UserID != nil {
		actor = &pluginv1.Principal{Kind: pluginv1.Principal_KIND_PERSON, Person: &pluginv1.PersonRef{Id: *e.UserID, Username: e.Actor}}
	}
	obj := &pluginv1.ObjectRef{Kind: e.EntityType}
	if e.EntityID != nil {
		obj.Id = strconv.FormatInt(*e.EntityID, 10)
	}
	detail := map[string]any{}
	if len(e.Before) > 0 {
		detail["before"] = e.Before
	}
	if len(e.After) > 0 {
		detail["after"] = e.After
	}
	if e.UserAgent != "" {
		detail["user_agent"] = e.UserAgent
	}
	if e.Via != "" {
		detail["via"] = e.Via
	}
	raw, _ := json.Marshal(detail) // json.RawMessage from the database and strings: always valid
	return &pluginv1.AuditBatch_Entry{Id: e.ID, At: timestamppb.New(e.At), Actor: actor, Action: e.Action, Object: obj, DetailJson: string(raw), Ip: e.IP}
}

// AuditSinkStatus is the state of the audit log for one plugin.
type AuditSinkStatus struct {
	Plugin string `json:"plugin"`
	audit.ForwardStatus
}

// AuditSinkStatuses returns the state of every plugin that receives the
// audit log (for the administration of the audit log).
func (a *App) AuditSinkStatuses(ctx context.Context) ([]AuditSinkStatus, error) {
	out := []AuditSinkStatus{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	var max int64
	if err := a.DB.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM audit_log`).Scan(&max); err != nil {
		return nil, err
	}
	for _, plugin := range a.Instance.SDK.AuditSinks() {
		st := AuditSinkStatus{Plugin: plugin, ForwardStatus: audit.ForwardStatus{ID: auditSinkID(plugin), LastID: max}}
		err := a.DB.QueryRow(ctx, `SELECT last_id, last_at, last_error, errors FROM audit_forward_state WHERE id = $1`, st.ID).
			Scan(&st.LastID, &st.LastAt, &st.LastError, &st.Errors)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		st.Pending = max - st.LastID
		out = append(out, st)
	}
	return out, nil
}
