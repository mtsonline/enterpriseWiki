package app

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	"github.com/mtsonline/enterprisewiki/internal/sdkplugins"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Calendars at other services (calendar_providers of SDK plugins;
// plan-sdk-kalender-technik.md, step 1, decision of 17.12.2026). A person
// who connected their account at the service chooses its calendar in the
// profile (one per person, table calendar_choices). Core plugins pass the
// events of that person through coreplugin.Calendars.Queue, in the
// transaction of the change: one row in calendar_outbox, which replaces a
// waiting row of the same event. The job plugin.calendar.deliver writes it
// with the call token of the person, at least once, with a growing wait;
// after core.plugins.sdk_calendar_attempts the row is failed and kept
// until an administrator retries or discards it. Without a choice, with a
// calendar that is gone or a disabled account, nothing is written.

// wireCalendars connects the core plugins with the calendars of people.
func (a *App) wireCalendars() {
	a.Calendars.SetSink(a.queueCalendar)
}

// calendarOf returns the calendar the person chose, if its plugin still
// offers it.
func (a *App) calendarOf(ctx context.Context, q db.Querier, userID int64) (*sdkplugins.CalendarProvider, error) {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil, nil
	}
	var plugin, provider string
	err := q.QueryRow(ctx, `SELECT plugin, provider FROM calendar_choices WHERE user_id = $1`, userID).Scan(&plugin, &provider)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	for _, cp := range a.Instance.SDK.CalendarProviders() {
		if cp.Plugin == plugin && cp.Def.GetName() == provider {
			return &cp, nil
		}
	}
	return nil, nil
}

// queueCalendar is the sink of coreplugin.Calendars: it queues the event
// for the person's calendar in q and reports whether the person has one.
func (a *App) queueCalendar(ctx context.Context, q db.Querier, userID int64, ev coreplugin.CalendarEvent) (bool, error) {
	cp, err := a.calendarOf(ctx, q, userID)
	if err != nil || cp == nil {
		return false, err
	}
	var msg proto.Message
	op := "put"
	if ev.Cancel {
		op, msg = "delete", &pluginv1.DeleteEventRequest{Uid: ev.UID}
	} else {
		msg = &pluginv1.PutEventRequest{Uid: ev.UID, Title: ev.Title, Description: ev.Description, Location: ev.Location,
			Start: timestamppb.New(ev.Start), End: timestamppb.New(ev.End), AllDay: ev.AllDay, Ical: ev.ICal}
	}
	payload, err := proto.Marshal(msg)
	if err != nil {
		return false, err
	}
	// the newest state of the event wins: an older entry waiting for it
	// (or failed) would only write an outdated one
	if _, err := q.Exec(ctx, `DELETE FROM calendar_outbox WHERE user_id = $1 AND event_uid = $2`, userID, ev.UID); err != nil {
		return false, err
	}
	if _, err := q.Exec(ctx, `INSERT INTO calendar_outbox (user_id, plugin, provider, event_uid, op, payload) VALUES ($1, $2, $3, $4, $5, $6)`,
		userID, cp.Plugin, cp.Def.GetName(), ev.UID, op, payload); err != nil {
		return false, err
	}
	if a.Workers != nil {
		a.Workers.Trigger("plugin.calendar.deliver")
	}
	return true, nil
}

// DeliverCalendars writes the waiting events into the calendars (job
// plugin.calendar.deliver).
func (a *App) DeliverCalendars(ctx context.Context) error {
	if a.Instance == nil || a.Instance.SDK == nil {
		return nil
	}
	cfg := a.Config.Get()
	for range 50 {
		if ctx.Err() != nil {
			return nil
		}
		done, err := a.deliverOneEvent(ctx, cfg)
		if err != nil || done {
			return err
		}
	}
	return nil
}

// deliverOneEvent writes the next due event; done when there is none.
func (a *App) deliverOneEvent(ctx context.Context, cfg *config.Config) (bool, error) {
	var (
		id, userID       int64
		plugin, provider string
		op               string
		attempts         int
		payload          []byte
	)
	// the lease covers the call to the plugin (at least once)
	err := a.DB.QueryRow(ctx, `UPDATE calendar_outbox SET attempts = attempts + 1, next_at = now() + interval '10 minutes'
		WHERE id = (SELECT id FROM calendar_outbox WHERE status = 'queued' AND next_at <= now() ORDER BY id LIMIT 1 FOR UPDATE SKIP LOCKED)
		RETURNING id, user_id, plugin, provider, op, attempts, payload`).Scan(&id, &userID, &plugin, &provider, &op, &attempts, &payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	// still the person's calendar, and an account that may act
	cp, err := a.calendarOf(ctx, a.DB, userID)
	if err != nil {
		return false, err
	}
	p, perr := a.Auth.LoadPrincipal(ctx, userID)
	if cp == nil || cp.Plugin != plugin || cp.Def.GetName() != provider || perr != nil {
		_, err := a.DB.Exec(ctx, `DELETE FROM calendar_outbox WHERE id = $1`, id)
		return false, err
	}
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}
	tctx := identity.With(ctx, p)
	var callErr error
	if op == "delete" {
		req := &pluginv1.DeleteEventRequest{}
		if callErr = proto.Unmarshal(payload, req); callErr == nil {
			callErr = a.Instance.SDK.DeleteEvent(tctx, plugin, req, call)
		}
	} else {
		req := &pluginv1.PutEventRequest{}
		if callErr = proto.Unmarshal(payload, req); callErr == nil {
			_, callErr = a.Instance.SDK.PutEvent(tctx, plugin, req, call)
		}
	}
	if callErr == nil {
		_, err := a.DB.Exec(ctx, `DELETE FROM calendar_outbox WHERE id = $1`, id)
		return false, err
	}
	reason := previewText(callErr.Error(), 300)
	if int64(attempts) >= limits.Value(cfg, limits.SDKCalendarAttempts) {
		return false, pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, `UPDATE calendar_outbox SET status = 'failed', reason = $2 WHERE id = $1`, id, reason); err != nil {
				return err
			}
			return audit.Log(ctx, tx, "plugin.calendar.failed", "plugin", 0, nil, map[string]any{"plugin": plugin, "entry": id, "error": reason})
		})
	}
	wait := time.Minute << min(attempts-1, 8) // 1 minute … about 4 hours
	_, err = a.DB.Exec(ctx, `UPDATE calendar_outbox SET reason = $2, next_at = now() + make_interval(secs => $3) WHERE id = $1`, id, reason, wait.Seconds())
	return false, err
}

// CalendarChoice is a calendar a person can choose: a calendar of a plugin
// whose connection the person made.
type CalendarChoice struct {
	Plugin    string            `json:"plugin"`
	Provider  string            `json:"provider"`
	Labels    map[string]string `json:"labels"`
	Connected bool              `json:"connected"`
	Chosen    bool              `json:"chosen"`
}

// MyCalendars lists the calendars of the plugins for the person of ctx,
// with whether the person connected the account and which one is chosen.
func (a *App) MyCalendars(ctx context.Context) ([]CalendarChoice, error) {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	out := []CalendarChoice{}
	if a.Instance == nil || a.Instance.SDK == nil {
		return out, nil
	}
	chosen, err := a.calendarOf(ctx, a.DB, uid)
	if err != nil {
		return nil, err
	}
	rows, err := a.DB.Query(ctx, `SELECT plugin_id || '/' || name FROM plugin_connections WHERE user_id = $1 AND status = 'connected'`, uid)
	if err != nil {
		return nil, err
	}
	connected, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	for _, cp := range a.Instance.SDK.CalendarProviders() {
		out = append(out, CalendarChoice{Plugin: cp.Plugin, Provider: cp.Def.GetName(), Labels: cp.Def.GetLabel().GetText(),
			Connected: slices.Contains(connected, cp.Plugin+"/"+cp.Def.GetName()),
			Chosen:    chosen != nil && chosen.Plugin == cp.Plugin && chosen.Def.GetName() == cp.Def.GetName()})
	}
	return out, nil
}

// SetMyCalendar chooses the calendar of the person of ctx (one the person
// connected); empty plugin removes the choice and the events waiting for
// it. Audited.
func (a *App) SetMyCalendar(ctx context.Context, plugin, provider string) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	if plugin != "" {
		list, err := a.MyCalendars(ctx)
		if err != nil {
			return err
		}
		i := slices.IndexFunc(list, func(c CalendarChoice) bool { return c.Plugin == plugin && c.Provider == provider })
		if i < 0 {
			return apperr.NotFound("calendar")
		}
		if !list[i].Connected {
			return apperr.Conflict("connect your account at the service first")
		}
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM calendar_outbox WHERE user_id = $1`, uid); err != nil {
			return err
		}
		if plugin == "" {
			if _, err := tx.Exec(ctx, `DELETE FROM calendar_choices WHERE user_id = $1`, uid); err != nil {
				return err
			}
		} else if _, err := tx.Exec(ctx, `INSERT INTO calendar_choices (user_id, plugin, provider) VALUES ($1, $2, $3)
			ON CONFLICT (user_id) DO UPDATE SET plugin = EXCLUDED.plugin, provider = EXCLUDED.provider, chosen_at = now()`, uid, plugin, provider); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "calendar.choice", "user", uid, nil, map[string]any{"plugin": plugin, "provider": provider})
	})
}

// forgetCalendar removes the choice of the calendar of a connection that
// ends, and the events waiting for it (the events already written stay in
// the person's calendar).
func forgetCalendar(ctx context.Context, q db.Querier, plugin, connection string, user int64) error {
	if _, err := q.Exec(ctx, `DELETE FROM calendar_outbox WHERE user_id = $1 AND plugin = $2 AND provider = $3`, user, plugin, connection); err != nil {
		return err
	}
	_, err := q.Exec(ctx, `DELETE FROM calendar_choices WHERE user_id = $1 AND plugin = $2 AND provider = $3`, user, plugin, connection)
	return err
}

// CalendarEntry is a failed or waiting entry for the administration
// (without the content).
type CalendarEntry struct {
	ID        int64     `json:"id"`
	UserID    int64     `json:"user_id"`
	Provider  string    `json:"provider"`
	Op        string    `json:"op"`
	Status    string    `json:"status"`
	Attempts  int       `json:"attempts"`
	Reason    string    `json:"reason"`
	CreatedAt time.Time `json:"created_at"`
}

// CalendarQueue lists the waiting and failed entries of a plugin, failed
// ones first (at most 200).
func (a *App) CalendarQueue(ctx context.Context, plugin string) ([]CalendarEntry, error) {
	rows, err := a.DB.Query(ctx, `SELECT id, user_id, provider, op, status, attempts, reason, created_at FROM calendar_outbox
		WHERE plugin = $1 ORDER BY status = 'failed' DESC, id DESC LIMIT 200`, plugin)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[CalendarEntry])
}

// ErrNoFailedEntry: no failed calendar entry with that id for the plugin.
var ErrNoFailedEntry = errors.New("no failed calendar entry")

// RetryCalendarEntry writes a failed entry again (audited).
func (a *App) RetryCalendarEntry(ctx context.Context, plugin string, id int64) error {
	return a.failedCalendarEntry(ctx, plugin, id, "plugin.calendar.retry",
		`UPDATE calendar_outbox SET status = 'queued', attempts = 0, next_at = now() WHERE id = $1 AND plugin = $2 AND status = 'failed'`)
}

// DiscardCalendarEntry removes a failed entry (audited).
func (a *App) DiscardCalendarEntry(ctx context.Context, plugin string, id int64) error {
	return a.failedCalendarEntry(ctx, plugin, id, "plugin.calendar.discard",
		`DELETE FROM calendar_outbox WHERE id = $1 AND plugin = $2 AND status = 'failed'`)
}

func (a *App) failedCalendarEntry(ctx context.Context, plugin string, id int64, action, sql string) error {
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var user int64
		var reason string
		if err := tx.QueryRow(ctx, `SELECT user_id, reason FROM calendar_outbox WHERE id = $1 AND plugin = $2 AND status = 'failed' FOR UPDATE`,
			id, plugin).Scan(&user, &reason); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, sql, id, plugin); err != nil {
			return err
		}
		return audit.Log(ctx, tx, action, "plugin", 0, nil, map[string]any{"plugin": plugin, "entry": id, "user": user, "error": reason})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoFailedEntry
	}
	if err == nil && action == "plugin.calendar.retry" && a.Workers != nil {
		a.Workers.Trigger("plugin.calendar.deliver")
	}
	return err
}
