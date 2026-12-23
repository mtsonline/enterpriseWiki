package workflow_process

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// "Find a time" for deadlines (decision of the project owner, 23.12.2026;
// vorschlag-zeit-finden-fristen.md):
//   - next to a date field that sets the deadline of a step (deadline.field),
//     the browser offers "find a time" with the people assigned directly to
//     that step;
//   - a case's deadline can be changed ("Change deadline ..."), with "find a
//     time" for the people assigned to the current step.
// The browser only gets who is assigned; when they are busy comes from
// POST /api/v1/calendar/busy, which checks their consent and who may be
// seen. Only people assigned directly (a person, the starter) are named:
// a group or a role would name many.

// Person is someone "find a time" starts with.
type Person struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// maxFindPeople bounds the people named for "find a time" (the busy times
// are asked for at most 20 people at once).
const maxFindPeople = 20

// maxDeadlineAhead bounds how far ahead a changed deadline may lie.
const maxDeadlineAhead = 2 * 365 * 24 * time.Hour

// directPeople names the people assigned directly to step s of x (the
// starter: startedBy), who may see the workflow page; at most
// maxFindPeople.
func (pl *Plugin) directPeople(ctx context.Context, x *Instance, s *Step) ([]Person, error) {
	direct := slices.DeleteFunc(slices.Clone(x.assignees(s)), func(a Assignee) bool { return a.Type != "user" && a.Type != "starter" })
	if len(direct) == 0 {
		return nil, nil
	}
	var out []Person
	err := pgx.BeginFunc(ctx, pl.host.DB, func(tx pgx.Tx) error {
		ids, err := pl.membersOf(ctx, tx, x, direct)
		if err != nil {
			return err
		}
		ids = pl.canView(ctx, tx, x, ids)
		if len(ids) > maxFindPeople {
			ids = ids[:maxFindPeople]
		}
		if len(ids) == 0 {
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT id, display_name FROM users WHERE id = ANY($1) ORDER BY display_name, id`, ids)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[Person])
		return err
	})
	return out, err
}

// fieldPeople names, for each date field among fields that sets the
// deadline of a step of the definition, the people assigned directly to
// that step (several steps: together, each person once).
func (pl *Plugin) fieldPeople(ctx context.Context, x *Instance, fields []string) (map[string][]Person, error) {
	var out map[string][]Person
	for _, s := range x.Definition.Steps {
		if s.Deadline == nil || s.Deadline.Field == "" || !slices.Contains(fields, s.Deadline.Field) || !s.Manual() {
			continue
		}
		f := x.Definition.field(s.Deadline.Field)
		if f == nil || f.Type != "date" {
			continue
		}
		people, err := pl.directPeople(ctx, x, &s)
		if err != nil {
			return nil, err
		}
		if len(people) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]Person{}
		}
		for _, p := range people {
			if len(out[f.ID]) < maxFindPeople && !slices.Contains(out[f.ID], p) {
				out[f.ID] = append(out[f.ID], p)
			}
		}
	}
	return out, nil
}

// field returns the field of the case with id (nil: none).
func (d *Definition) field(id string) *Field {
	for i := range d.Fields {
		if d.Fields[i].ID == id {
			return &d.Fields[i]
		}
	}
	return nil
}

// findTimeFor fills in the people of "find a time" of the caller's view of
// x: those of the date fields of its form, and, when the caller may change
// the deadline, those assigned to the current step.
func (pl *Plugin) findTimeFor(ctx context.Context, x *Instance) error {
	if x.Status != "open" {
		return nil
	}
	var fields []string
	for _, f := range x.Form {
		if f.Mode == "edit" || f.Mode == "required" {
			fields = append(fields, f.Field)
		}
	}
	if len(fields) > 0 {
		fp, err := pl.fieldPeople(ctx, x, fields)
		if err != nil {
			return err
		}
		x.FieldPeople = fp
	}
	if x.CanSetDeadline {
		people, err := pl.directPeople(ctx, x, x.Definition.Step(x.Step))
		if err != nil {
			return err
		}
		x.DeadlinePeople = people
	}
	return nil
}

// setDeadline changes the deadline of the current step of an open case
// (who may: those who manage its cases, administrators). The warnings
// start again from the new deadline, an escalation is undone, the events
// in the calendars follow; everything in one transaction with the event
// of the case and the audit entry.
func (pl *Plugin) setDeadline(ctx context.Context, id int64, due time.Time, note string) (*Instance, error) {
	x, _, _, err := pl.load(ctx, id)
	if err != nil {
		return nil, err
	}
	if !x.CanSetDeadline {
		if x.Status != "open" {
			return nil, apperr.Conflict("the case is already closed")
		}
		return nil, apperr.ErrForbidden
	}
	now := time.Now()
	if !due.After(now) || due.After(now.Add(maxDeadlineAhead)) {
		return nil, apperr.BadRequest("the deadline must lie in the future, at most two years ahead")
	}
	note, err = clean(note, 5000)
	if err != nil {
		return nil, err
	}
	due = due.UTC().Truncate(time.Minute)
	err = pgx.BeginFunc(ctx, pl.host.DB, func(tx pgx.Tx) error {
		cur, err := pl.loadTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if cur.Status != "open" || cur.Step != x.Step || !cur.StepEntered.Equal(x.StepEntered) {
			return apperr.Conflict("the case was changed by someone else, please reload")
		}
		s := cur.Definition.Step(cur.Step)
		before := cur.DueAt
		cur.DueAt, cur.Warned, cur.Escalated = &due, 0, false
		if _, err := tx.Exec(ctx, `UPDATE plugin_workflow_instances SET due_at=$2, warned=0, escalated=false, check_at=$3, updated_at=now() WHERE id=$1`,
			id, due, checkTime(s.Deadline, &due, 0, false)); err != nil {
			return err
		}
		if err := pl.syncDeadlines(ctx, tx, cur); err != nil {
			return err
		}
		ai := actorInfo{p: identity.From(ctx), action: "deadline", note: note}
		if err := event(ctx, tx, id, sp(cur.Step), sp(cur.Step), "deadline", "", note, ai); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "workflow.deadline", "workflow_case", id,
			map[string]any{"step": cur.Step, "due_at": before}, map[string]any{"step": cur.Step, "due_at": due})
	})
	if err != nil {
		return nil, err
	}
	nx, _, _, err := pl.load(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("reload the case: %w", err)
	}
	return nx, nil
}
