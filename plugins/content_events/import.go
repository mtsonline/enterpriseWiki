package content_events

// Events of the full import (decision of the project owner of 22.12.2026,
// plan-import-kalender-technik): written with the checks of a new event and
// the rights of who imports, without notification, reminder or invitation.

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// maxUIDLength bounds a UID taken over from the source.
const maxUIDLength = 255

// importEvent writes an event of the full import (content.ImportEvent).
// The test run checks the event as a new one (the calendar does not exist
// yet; its rights are those its creator gets).
func (p *Plugin) importEvent(ctx context.Context, in content.ImportedEvent) (content.ImportedEventResult, error) {
	var res content.ImportedEventResult
	cfg := &Config{}
	if !in.Test {
		cal, err := p.loadCalendar(ctx, in.CalendarID, "")
		if err != nil {
			return res, err
		}
		if !cal.canCreate() {
			return res, apperr.Forbidden("writing events in this calendar is not allowed")
		}
		cfg = cal.Config
	}
	tz := in.TimeZone
	if tz == "" {
		tz = "UTC"
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return res, apperr.BadRequest("unknown time zone %q", tz)
	}
	desc := strings.TrimSpace(in.Description)
	if in.Author == nil && strings.TrimSpace(in.AuthorName) != "" {
		// who organised it in the source, when no account matched
		desc = strings.TrimSpace(desc + "\n\n" + p.host.T(ctx, p.host.Config.Get().I18n.DefaultLanguage, "content.events.import_organiser",
			map[string]string{"name": strings.TrimSpace(in.AuthorName)}))
	}
	exdates := make([]string, 0, len(in.Exclusions))
	for _, x := range in.Exclusions {
		d, err := localDate(x, loc)
		if err != nil {
			return res, apperr.BadRequest("excluded occurrence %q: %v", x, err)
		}
		exdates = append(exdates, d)
	}
	waitlist := true
	input := Input{Title: in.Title, Description: desc, Location: strings.TrimSpace(in.Location), URL: in.URL, StartsAt: in.Start, EndsAt: in.End,
		AllDay: in.AllDay, TZ: tz, RRule: in.Recurrence, ExDates: exdates, Waitlist: &waitlist}
	if err := input.check(cfg); err != nil {
		return res, err
	}
	if in.Test {
		return res, nil
	}
	host := ""
	if u, err := url.Parse(p.host.Config.Get().Server.BaseURL); err == nil {
		host = u.Hostname()
	}
	uid := strings.TrimSpace(in.UID)
	if uid == "" || utf8.RuneCountInString(uid) > maxUIDLength || strings.ContainsAny(uid, "\r\n") {
		res.UIDChanged = uid != ""
		uid = newUID(host)
	}
	by := identity.From(ctx).ID()
	author := nullID(by)
	if in.Author != nil {
		author = in.Author
	}
	err = pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var taken bool
		// acl: checked above (writing in the calendar); a UID is unique among all events
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_events WHERE uid = $1)`, uid).Scan(&taken); err != nil {
			return err
		}
		if taken {
			// e.g. imported again after an undone import: the old calendar
			// is in the trash with its events. It stays there (decision of
			// the project owner of 27.12.2026: restored, it is there twice),
			// and the result says so.
			// acl: only whether the holder of the UID is in the trash
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM plugin_events ev JOIN elements e ON e.id = ev.calendar_id
				JOIN categories c ON c.id = e.category_id WHERE ev.uid = $1 AND (e.deleted_at IS NOT NULL OR c.deleted_at IS NOT NULL))`, uid).Scan(&res.UIDInTrash); err != nil {
				return err
			}
			uid, res.UIDChanged = newUID(host), true
		}
		if err := tx.QueryRow(ctx, `INSERT INTO plugin_events(calendar_id, uid, title, description, location, url, category, starts_at, ends_at, all_day, tz,
			rrule, exdates, registration, capacity, waitlist, reg_deadline, reminders, created_by, updated_by)
			VALUES ($1,$2,$3,$4,$5,$6,'',$7,$8,$9,$10,$11,$12::date[],false,0,true,0,'{}',$13,$13) RETURNING id`,
			in.CalendarID, uid, input.Title, input.Description, input.Location, input.URL, input.StartsAt, input.EndsAt, input.AllDay, input.TZ,
			input.RRule, input.ExDates, author).Scan(&res.ID); err != nil {
			return err
		}
		if len(in.Invitees) > 0 {
			// invited: interested in the first occurrence (no notification;
			// the event has no reminders)
			first := input.StartsAt.In(loc).Format("2006-01-02")
			if _, err := tx.Exec(ctx, `INSERT INTO plugin_event_registrations(event_id, occurrence, user_id, status)
				SELECT $1, $2::date, u, 'interested' FROM unnest($3::bigint[]) AS u ON CONFLICT DO NOTHING`, res.ID, first, in.Invitees); err != nil {
				return err
			}
		}
		if err := audit.Log(ctx, tx, "event.import", "event", res.ID, nil, map[string]any{"run": in.Run, "calendar": in.CalendarID,
			"uid_changed": res.UIDChanged, "invitees": len(in.Invitees)}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, res.ID)
		}
		return nil
	})
	return res, err
}

// importOccurrence changes one occurrence of an imported series (a line
// with recurrence_id), with the checks of changing it by hand.
func (p *Plugin) importOccurrence(ctx context.Context, in content.ImportedOccurrence) error {
	if in.Test {
		return nil // the series is written by the import only
	}
	before, _, err := p.event(ctx, in.EventID, "")
	if err != nil {
		return err
	}
	if !before.CanEdit {
		return apperr.Forbidden("changing this event is not allowed")
	}
	if before.RRule == "" {
		return apperr.BadRequest("only occurrences of a series can be changed one by one")
	}
	loc, err := time.LoadLocation(before.TZ)
	if err != nil {
		return err
	}
	date := in.Original.In(loc).Format("2006-01-02")
	old, ok := before.InstanceAt(date)
	if !ok {
		return apperr.NotFound("occurrence")
	}
	start, end := in.Start, in.End
	ov := &Override{Title: in.Title, Description: strings.TrimSpace(in.Description), Location: in.Location, StartsAt: &start, EndsAt: &end}
	if ov, err = checkOverride(before, old, ov); err != nil {
		return err
	}
	if ov == nil {
		return nil // as the series
	}
	return pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		// acl: checked above (CanEdit)
		if _, err := tx.Exec(ctx, `UPDATE plugin_events SET overrides = jsonb_set(overrides, ARRAY[$2::text], $3::jsonb), sequence = sequence + 1 WHERE id = $1`,
			in.EventID, date, ov); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "event.import_occurrence", "event", in.EventID, nil, map[string]any{"run": in.Run, "date": date}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, in.EventID)
		}
		return nil
	})
}

// localDate is the local date of a time of the source (RFC 3339) or a date.
func localDate(v string, loc *time.Location) (string, error) {
	if t, err := time.Parse(time.RFC3339, v); err == nil {
		return t.In(loc).Format("2006-01-02"), nil
	}
	if _, err := time.Parse("2006-01-02", v); err == nil {
		return v, nil
	}
	return "", errors.New("neither a time nor a date")
}

// importChanges names the events of imported calendars changed or added
// after a run was written, and new registrations (content.ImportChangeFinder):
// the run is then not undone.
func (p *Plugin) importChanges(ctx context.Context, elements []int64, since time.Time, limit int) ([]content.ImportChange, error) {
	// acl: internal – the person undoing a run may import (core.import.run);
	// only numbers of calendars of that run and times are returned
	rows, err := p.host.DB.Query(ctx, `SELECT calendar_id, max(at) FROM (
			SELECT calendar_id, greatest(created_at, updated_at) AS at FROM plugin_events
				WHERE calendar_id = ANY($1) AND (created_at > $2 OR updated_at > $2)
			UNION ALL
			SELECT e.calendar_id, greatest(r.created_at, r.updated_at) FROM plugin_event_registrations r JOIN plugin_events e ON e.id = r.event_id
				WHERE e.calendar_id = ANY($1) AND (r.created_at > $2 OR r.updated_at > $2)
		) x GROUP BY calendar_id ORDER BY 2 DESC LIMIT $3`, elements, since, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(r pgx.CollectableRow) (content.ImportChange, error) {
		c := content.ImportChange{Kind: "event", What: "edited"}
		var at time.Time
		err := r.Scan(&c.ID, &at)
		c.At = &at
		return c, err
	})
}

// relinkEvent puts the addresses of the wiki in the description of an event
// of the full import and in those of its changed occurrences (the second
// pass, after all lines; the import names only events its run wrote, from
// import_refs). Its link (url) is always an address outside and stays. The
// time of the event stays, nobody is told and the iCalendar SEQUENCE is
// kept: the import is still being written.
func (p *Plugin) relinkEvent(ctx context.Context, run, id int64, rewrite func(string) string) (bool, error) {
	changed := false
	err := pgx.BeginFunc(ctx, p.host.DB, func(tx pgx.Tx) error {
		var desc string
		var overrides map[string]map[string]any
		// acl: internal – an event the run wrote (named by the import)
		err := tx.QueryRow(ctx, `SELECT description, overrides FROM plugin_events WHERE id = $1 FOR UPDATE`, id).Scan(&desc, &overrides)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		next := rewrite(desc)
		moved := next != desc
		for _, o := range overrides {
			if d, ok := o["description"].(string); ok {
				if nd := rewrite(d); nd != d {
					o["description"] = nd
					moved = true
				}
			}
		}
		if !moved {
			return nil
		}
		if _, err := tx.Exec(ctx, `UPDATE plugin_events SET description = $2, overrides = $3 WHERE id = $1`, id, next, overrides); err != nil {
			return err
		}
		changed = true
		return audit.Log(ctx, tx, "event.import_links", "event", id, nil, map[string]any{"run": run})
	})
	return changed, err
}
