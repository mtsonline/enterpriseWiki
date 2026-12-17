package workflow_process

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

// Deadlines in the calendars of people (decision of the project owner,
// 17.12.2026): when the current step of a case has a deadline, the people
// assigned to it directly (a person, the starter; never a group or a role,
// which would fill many calendars) get it as an event in the calendar
// they chose at another service (coreplugin.Calendars, written by the
// wiki). When the step is done, the case ends or a person is no longer
// assigned, the event goes again. Table plugin_workflow_deadlines notes
// who got which event; everything happens in the transaction of the change.

// deadlineLength is how long the event before the deadline lasts.
const deadlineLength = 30 * time.Minute

// syncDeadlines brings the calendar events of the deadline of x in line
// with its state, in tx.
func (pl *Plugin) syncDeadlines(ctx context.Context, tx pgx.Tx, x *Instance) error {
	if pl.host.Calendars == nil {
		return nil
	}
	want := []int64{}
	uid := ""
	var s *Step
	if x.Status == "open" && x.DueAt != nil && !x.Test {
		if s = x.Definition.Step(x.Step); s != nil && s.Manual() {
			uid = fmt.Sprintf("workflow-%d-%s-%d", x.ID, x.Step, x.DueAt.Unix())
			direct := slices.DeleteFunc(slices.Clone(x.assignees(s)), func(a Assignee) bool { return a.Type != "user" && a.Type != "starter" })
			ids, err := pl.membersOf(ctx, tx, x, direct)
			if err != nil {
				return err
			}
			want = pl.canView(ctx, tx, x, ids)
		}
	}
	rows, err := tx.Query(ctx, `SELECT user_id, uid FROM plugin_workflow_deadlines WHERE instance_id = $1`, x.ID)
	if err != nil {
		return err
	}
	type had struct {
		User int64
		UID  string
	}
	have, err := pgx.CollectRows(rows, pgx.RowToStructByPos[had])
	if err != nil {
		return err
	}
	// events that are no longer right go: another step or deadline, or the
	// person is no longer assigned
	for _, h := range have {
		if h.UID == uid && slices.Contains(want, h.User) {
			continue
		}
		if _, err := pl.host.Calendars.Queue(ctx, tx, h.User, coreplugin.CalendarEvent{UID: h.UID, Cancel: true}); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM plugin_workflow_deadlines WHERE instance_id = $1 AND user_id = $2`, x.ID, h.User); err != nil {
			return err
		}
	}
	if len(want) == 0 {
		return nil
	}
	us, err := pl.host.Mail.Users(ctx, tx, want)
	if err != nil {
		return err
	}
	vars := pl.vars(ctx, tx, x, actorInfo{})
	for _, u := range us {
		if slices.ContainsFunc(have, func(h had) bool { return h.User == u.ID && h.UID == uid }) {
			continue
		}
		params := map[string]string{"step": s.Name, "case": x.Title}
		ev := coreplugin.CalendarEvent{UID: uid, Title: pl.host.T(ctx, u.Lang, "workflow.deadline_title", params),
			Description: strings.TrimSpace(pl.host.T(ctx, u.Lang, "workflow.deadline_description", params) + "\n\n" + vars["case.url"]),
			Start:       x.DueAt.Add(-deadlineLength), End: *x.DueAt}
		written, err := pl.host.Calendars.Queue(ctx, tx, u.ID, ev)
		if err != nil {
			return err
		}
		if !written {
			continue // the person has no calendar: nothing to remove later
		}
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_workflow_deadlines (instance_id, user_id, uid) VALUES ($1, $2, $3)
			ON CONFLICT (instance_id, user_id) DO UPDATE SET uid = EXCLUDED.uid`, x.ID, u.ID, uid); err != nil {
			return err
		}
	}
	return nil
}

// dropDeadlines removes the events of the deadline of a case that ended
// without passing through syncDeadlines (a branch that is cancelled).
func (pl *Plugin) dropDeadlines(ctx context.Context, tx pgx.Tx, id int64) error {
	if pl.host.Calendars == nil {
		return nil
	}
	rows, err := tx.Query(ctx, `DELETE FROM plugin_workflow_deadlines WHERE instance_id = $1 RETURNING user_id, uid`, id)
	if err != nil {
		return err
	}
	type had struct {
		User int64
		UID  string
	}
	have, err := pgx.CollectRows(rows, pgx.RowToStructByPos[had])
	if err != nil {
		return err
	}
	for _, h := range have {
		if _, err := pl.host.Calendars.Queue(ctx, tx, h.User, coreplugin.CalendarEvent{UID: h.UID, Cancel: true}); err != nil {
			return err
		}
	}
	return nil
}
