package app

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// When people are busy, from the calendars they connected (FreeBusy of
// calendar_providers; plan-sdk-kalender-technik.md step 2, decisions of the
// project owner of 21.12.2026, vorschlag-kalender-schritt2.md):
//   - only for a person who chose a calendar and switched on "others may
//     see when I am busy" (off by default);
//   - only busy or free: spans of time, never titles, places or people;
//   - only for signed-in people, and only about people they may see in the
//     wiki; at most core.calendar.busy_people people and
//     core.calendar.busy_days days at once;
//   - the plugin is asked with the call token of the person whose calendar
//     it reads, as when it writes; the answers are kept 5 minutes.
// A person the wiki cannot ask (no consent, no calendar, the plugin off or
// failing) is "unknown": nothing tells why.

// busyKeep is how long an answer of a calendar is kept.
const busyKeep = 5 * time.Minute

// maxBusySpans bounds the spans of one person in one answer.
const maxBusySpans = 500

// BusySpan is a time a person is busy.
type BusySpan struct {
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Tentative bool      `json:"tentative,omitempty"`
}

// PersonBusy is what the calendar of one person says.
type PersonBusy struct {
	Person int64 `json:"person"`
	// Known: the person's calendar answered; otherwise nothing is known.
	Known bool       `json:"known"`
	Busy  []BusySpan `json:"busy"`
}

// busyCache keeps the answers of the calendars for a short time.
type busyCache struct {
	mu      sync.Mutex
	entries map[string]busyEntry
}

type busyEntry struct {
	spans []BusySpan
	known bool
	until time.Time
}

func (c *busyCache) get(key string) (busyEntry, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if !ok || time.Now().After(e.until) {
		return busyEntry{}, false
	}
	return e, true
}

func (c *busyCache) put(key string, e busyEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil || len(c.entries) >= 2000 {
		c.entries = map[string]busyEntry{} // bounded: start over
	}
	e.until = time.Now().Add(busyKeep)
	c.entries[key] = e
}

// Busy says when the people are busy between from and to, as far as their
// calendars may tell (see above). The caller must be signed in.
func (a *App) Busy(ctx context.Context, people []int64, from, to time.Time) ([]PersonBusy, error) {
	if identity.From(ctx).ID() <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	cfg := a.Config.Get()
	if n := limits.Value(cfg, limits.CalendarBusyPeople); int64(len(people)) > n {
		return nil, apperr.BadRequest("at most %d people at once", n)
	}
	if !from.Before(to) {
		return nil, apperr.BadRequest("from must be before to")
	}
	if days := limits.Value(cfg, limits.CalendarBusyDays); to.Sub(from) > time.Duration(days)*24*time.Hour {
		return nil, apperr.BadRequest("at most %d days at once", days)
	}
	from, to = from.UTC().Truncate(time.Minute), to.UTC().Truncate(time.Minute)
	out := make([]PersonBusy, 0, len(people))
	seen := map[int64]bool{}
	for _, uid := range people {
		if uid <= 0 || seen[uid] {
			continue
		}
		seen[uid] = true
		pb := PersonBusy{Person: uid, Busy: []BusySpan{}}
		// nothing about people the caller may not see (not even whether they exist)
		if a.Auth.SubjectInView(ctx, "user", uid) == nil {
			if e, ok := a.busyOf(ctx, uid, from, to); ok {
				pb.Known, pb.Busy = true, e
			}
		}
		out = append(out, pb)
	}
	return out, nil
}

// busyOf asks the calendar of one person (or takes the kept answer).
func (a *App) busyOf(ctx context.Context, uid int64, from, to time.Time) ([]BusySpan, bool) {
	key := fmt.Sprintf("%d|%d|%d", uid, from.Unix(), to.Unix())
	if e, ok := a.busy.get(key); ok {
		return e.spans, e.known
	}
	spans, known := a.askBusy(ctx, uid, from, to)
	a.busy.put(key, busyEntry{spans: spans, known: known})
	return spans, known
}

// askBusy calls the plugin of the person's calendar with the person's
// call token, if the person agreed.
func (a *App) askBusy(ctx context.Context, uid int64, from, to time.Time) ([]BusySpan, bool) {
	var share bool
	// acl: internal – the person's own consent, read for the check above
	if err := a.DB.QueryRow(ctx, `SELECT share_busy FROM calendar_choices WHERE user_id = $1`, uid).Scan(&share); err != nil || !share {
		return nil, false
	}
	cp, err := a.calendarOf(ctx, a.DB, uid)
	if err != nil || cp == nil {
		return nil, false
	}
	p, err := a.Auth.LoadPrincipal(ctx, uid)
	if err != nil || p == nil {
		return nil, false
	}
	call := sdkhost.Call{RequestID: newCallID(), Principal: PluginPrincipal(p), Site: a.Site, Language: p.Language, Identity: p}
	res, err := a.Instance.SDK.FreeBusy(identity.With(ctx, p), cp.Plugin, &pluginv1.FreeBusyRequest{
		People: []*pluginv1.PersonRef{{Id: p.UserID, Username: p.Username, DisplayName: p.DisplayName}},
		From:   timestamppb.New(from), To: timestamppb.New(to)}, call)
	if err != nil {
		a.Log.Warn("calendar did not tell when a person is busy", "plugin", cp.Plugin, "err", err)
		return nil, false
	}
	if slices.ContainsFunc(res.GetUnknown(), func(r *pluginv1.PersonRef) bool { return r.GetId() == uid }) {
		return nil, false
	}
	spans := []BusySpan{}
	for _, b := range res.GetBusy() {
		// only the spans of this person, within the asked time
		if b.GetPerson().GetId() != 0 && b.GetPerson().GetId() != uid {
			continue
		}
		s, e := b.GetStart().AsTime(), b.GetEnd().AsTime()
		if !s.Before(e) || !e.After(from) || !s.Before(to) {
			continue
		}
		spans = append(spans, BusySpan{Start: maxTime(s, from), End: minTime(e, to), Tentative: b.GetTentative()})
		if len(spans) >= maxBusySpans {
			break
		}
	}
	slices.SortFunc(spans, func(x, y BusySpan) int { return x.Start.Compare(y.Start) })
	return spans, true
}

func maxTime(a, b time.Time) time.Time {
	if a.After(b) {
		return a
	}
	return b
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// MyBusyShared reports whether others may see when the person of ctx is busy.
func (a *App) MyBusyShared(ctx context.Context) (bool, error) {
	var share bool
	err := a.DB.QueryRow(ctx, `SELECT COALESCE((SELECT share_busy FROM calendar_choices WHERE user_id = $1), false)`, identity.From(ctx).ID()).Scan(&share)
	return share, err
}

// SetMyBusyShared lets others see when the person of ctx is busy, or not.
// It needs a chosen calendar.
func (a *App) SetMyBusyShared(ctx context.Context, share bool) error {
	uid := identity.From(ctx).ID()
	if uid <= 0 {
		return apperr.ErrUnauthorized
	}
	tag, err := a.DB.Exec(ctx, `UPDATE calendar_choices SET share_busy = $2 WHERE user_id = $1`, uid, share)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.BadRequest("choose a calendar first")
	}
	a.busy.forget(uid)
	return audit.Log(ctx, a.DB, "calendar.busy_shared", "user", uid, nil, map[string]bool{"share": share})
}

// forget drops the kept answers of a person (after a change of consent).
func (c *busyCache) forget(uid int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := fmt.Sprintf("%d|", uid)
	for k := range c.entries {
		if len(k) >= len(prefix) && k[:len(prefix)] == prefix {
			delete(c.entries, k)
		}
	}
}
