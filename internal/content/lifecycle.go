package content

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// The lifecycle of an element. Its first part is the expiry date (decision
// of the project owner, 11.12.2026; milestone 16 adds rules of categories
// such as "not updated for X months" as further kinds): at a set time the
// element is hidden, moved (e.g. into an archive), gets a tag or goes to
// the trash. The action runs with the rights of the person who set it, as
// the scheduled publication does; notify_days before, the person who set
// it and the creator of the element are told, in the transaction that
// marks them as told.

// LifecycleActions are the actions at the expiry date.
var LifecycleActions = []string{"hide", "move", "tag", "trash"}

// MaxLifecycleNotifyDays is the earliest notice before the date.
const MaxLifecycleNotifyDays = 365

// Lifecycle is the expiry date of an element.
type Lifecycle struct {
	ElementID      int64      `json:"element_id"`
	Kind           string     `json:"kind"`
	DueAt          time.Time  `json:"due_at"`
	Action         string     `json:"action"`
	TargetCategory *int64     `json:"target_category,omitempty"`
	Tag            string     `json:"tag,omitempty"`
	NotifyDays     int        `json:"notify_days"`
	NotifiedAt     *time.Time `json:"notified_at,omitempty"`
	SetBy          string     `json:"set_by,omitempty"`
	SetAt          time.Time  `json:"set_at"`
	setByID        *int64
}

// LifecycleInput sets the expiry date of an element.
type LifecycleInput struct {
	DueAt          time.Time `json:"due_at"`
	Action         string    `json:"action"`
	TargetCategory int64     `json:"target_category"`
	Tag            string    `json:"tag"`
	NotifyDays     *int      `json:"notify_days"`
}

const lifecycleCols = `l.element_id, l.kind, l.due_at, l.action, l.target_category, l.tag, l.notify_days, l.notified_at,
	COALESCE((SELECT u.display_name FROM users u WHERE u.id = l.set_by), ''), l.set_at, l.set_by`

func scanLifecycle(r pgx.CollectableRow) (Lifecycle, error) {
	var l Lifecycle
	err := r.Scan(&l.ElementID, &l.Kind, &l.DueAt, &l.Action, &l.TargetCategory, &l.Tag, &l.NotifyDays, &l.NotifiedAt, &l.SetBy, &l.SetAt, &l.setByID)
	return l, err
}

// GetLifecycle returns the expiry date of element id (nil: none), for
// those who may edit it.
func (s *Service) GetLifecycle(ctx context.Context, id int64) (*Lifecycle, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.Edit); err != nil {
		return nil, err
	}
	return s.lifecycleOf(ctx, s.pool, id)
}

func (s *Service) lifecycleOf(ctx context.Context, q db.Querier, id int64) (*Lifecycle, error) {
	// acl: callers checked the element
	rows, err := q.Query(ctx, `SELECT `+lifecycleCols+` FROM element_lifecycle l WHERE l.element_id=$1`, id)
	if err != nil {
		return nil, err
	}
	l, err := pgx.CollectExactlyOneRow(rows, scanLifecycle)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

// SetLifecycle sets the expiry date of element id (right to edit it; to
// move it also the rights for the move, to put it into the trash the
// right to delete it): checked now and again, with the rights of the same
// person, when the action runs.
func (s *Service) SetLifecycle(ctx context.Context, id int64, in LifecycleInput) (*Lifecycle, error) {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return nil, err
	}
	if err := s.requireElement(ctx, e, acl.Edit); err != nil {
		return nil, err
	}
	if err := s.guardChange(ctx, e); err != nil {
		return nil, err
	}
	if !in.DueAt.After(time.Now()) {
		return nil, apperr.BadRequest("due_at: a time in the future")
	}
	if in.DueAt.After(time.Now().AddDate(20, 0, 0)) {
		return nil, apperr.BadRequest("due_at: at most 20 years ahead")
	}
	days := 7
	if in.NotifyDays != nil {
		days = *in.NotifyDays
	}
	if days < 0 || days > MaxLifecycleNotifyDays {
		return nil, apperr.BadRequest("notify_days: from 0 to %d", MaxLifecycleNotifyDays)
	}
	var target *int64
	tag := ""
	switch in.Action {
	case "hide":
		if s.unlisted(e.Type) {
			return nil, apperr.BadRequest("this element is never listed; hiding changes nothing")
		}
	case "move":
		if in.TargetCategory <= 0 || in.TargetCategory == e.CategoryID {
			return nil, apperr.BadRequest("target_category: the category the element moves to")
		}
		if err := s.requireMove(ctx, e, in.TargetCategory); err != nil {
			return nil, err
		}
		target = &in.TargetCategory
	case "tag":
		tags, err := NormalizeTags([]string{in.Tag})
		if err != nil || len(tags) != 1 {
			return nil, apperr.BadRequest("tag: the tag the element gets")
		}
		tag = tags[0]
	case "trash":
		if err := s.requireElement(ctx, e, acl.Delete); err != nil && !s.deletesOwn(ctx, e) {
			return nil, err
		}
	default:
		return nil, apperr.BadRequest("action: one of hide, move, tag, trash")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := s.lifecycleOf(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO element_lifecycle(element_id, kind, due_at, action, target_category, tag, notify_days, notified_at, set_by, set_at)
			VALUES ($1,'expiry',$2,$3,$4,$5,$6,NULL,$7,now())
			ON CONFLICT (element_id) DO UPDATE SET kind='expiry', due_at=$2, action=$3, target_category=$4, tag=$5, notify_days=$6, notified_at=NULL, set_by=$7, set_at=now()`,
			id, in.DueAt, in.Action, target, tag, days, nullID(ctx)); err != nil {
			return err
		}
		var before any
		if old != nil {
			before = old
		}
		return audit.Log(ctx, tx, "element.lifecycle", "element", id, before, map[string]any{"due_at": in.DueAt, "action": in.Action, "target_category": target, "tag": tag, "notify_days": days})
	})
	if err != nil {
		return nil, err
	}
	return s.lifecycleOf(ctx, s.pool, id)
}

// DeleteLifecycle removes the expiry date of element id.
func (s *Service) DeleteLifecycle(ctx context.Context, id int64) error {
	e, err := s.loadElement(ctx, s.pool, id, false)
	if err != nil {
		return err
	}
	if err := s.requireElement(ctx, e, acl.Edit); err != nil {
		return err
	}
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		old, err := s.lifecycleOf(ctx, tx, id)
		if err != nil || old == nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM element_lifecycle WHERE element_id=$1`, id); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "element.lifecycle", "element", id, old, nil)
	})
}

// LifecycleNotice tells people about an expiry date ahead (in tx).
type LifecycleNotice func(ctx context.Context, tx pgx.Tx, title string, l Lifecycle, userIDs []int64) error

// RunLifecycle tells about expiry dates ahead and runs the actions that are
// due, each claimed first (in a cluster, one node runs it). load gives the
// person who set the date, whose rights the action runs with; without that
// person, or without the rights now, the action is not run, the date is
// removed and the failure is in the audit log.
func (s *Service) RunLifecycle(ctx context.Context, load func(context.Context, int64) (*identity.Principal, error), tell LifecycleNotice) (int, error) {
	// the notices ahead
	// acl: internal – the job of the system
	rows, err := s.pool.Query(ctx, `SELECT `+lifecycleCols+` FROM element_lifecycle l
		WHERE l.notified_at IS NULL AND l.notify_days > 0 AND l.due_at > now()
		AND l.due_at - make_interval(days => l.notify_days) <= now() ORDER BY l.due_at LIMIT 100`)
	if err != nil {
		return 0, err
	}
	ahead, err := pgx.CollectRows(rows, scanLifecycle)
	if err != nil {
		return 0, err
	}
	for _, l := range ahead {
		err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
			tag, err := tx.Exec(ctx, `UPDATE element_lifecycle SET notified_at=now() WHERE element_id=$1 AND notified_at IS NULL AND due_at=$2`, l.ElementID, l.DueAt)
			if err != nil || tag.RowsAffected() == 0 {
				return err
			}
			var title string
			var creator *int64
			// acl: internal – the notice goes to the creator and the person who set the date
			if err := tx.QueryRow(ctx, `SELECT COALESCE(titles->>original_lang, ''), created_by FROM elements WHERE id=$1 AND deleted_at IS NULL`, l.ElementID).Scan(&title, &creator); err != nil {
				return nil
			}
			var to []int64
			for _, u := range []*int64{l.setByID, creator} {
				if u != nil {
					to = append(to, *u)
				}
			}
			return tell(ctx, tx, title, l, to)
		})
		if err != nil {
			s.log.Error("lifecycle notice failed", "element", l.ElementID, "err", err)
		}
	}
	// the actions that are due
	// acl: internal – the job of the system
	rows, err = s.pool.Query(ctx, `SELECT `+lifecycleCols+` FROM element_lifecycle l WHERE l.due_at <= now() ORDER BY l.due_at LIMIT 50`)
	if err != nil {
		return 0, err
	}
	due, err := pgx.CollectRows(rows, scanLifecycle)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, l := range due {
		tag, err := s.pool.Exec(ctx, `DELETE FROM element_lifecycle WHERE element_id=$1 AND due_at=$2`, l.ElementID, l.DueAt)
		if err != nil || tag.RowsAffected() == 0 {
			continue
		}
		if err := s.runLifecycleAction(ctx, load, l); err != nil {
			s.log.Warn("lifecycle action not run", "element", l.ElementID, "action", l.Action, "err", err)
			_ = audit.Log(ctx, s.pool, "element.lifecycle_failed", "element", l.ElementID, nil, map[string]string{"action": l.Action, "error": err.Error()})
			continue
		}
		_ = audit.Log(ctx, s.pool, "element.lifecycle_run", "element", l.ElementID, nil, map[string]string{"action": l.Action})
		n++
	}
	return n, nil
}

func (s *Service) runLifecycleAction(ctx context.Context, load func(context.Context, int64) (*identity.Principal, error), l Lifecycle) error {
	if l.setByID == nil {
		return errors.New("the person who set the date no longer exists")
	}
	p, err := load(ctx, *l.setByID)
	if err != nil {
		return err
	}
	pctx := identity.With(ctx, p)
	switch l.Action {
	case "hide":
		hidden := true
		_, err = s.UpdateElementMeta(pctx, l.ElementID, MetaInput{Hidden: &hidden})
	case "move":
		if l.TargetCategory == nil {
			return errors.New("the target category no longer exists")
		}
		_, err = s.MoveElement(pctx, l.ElementID, *l.TargetCategory)
	case "tag":
		var e *Element
		if e, err = s.loadElement(pctx, s.pool, l.ElementID, false); err == nil {
			_, err = s.UpdateElementMeta(pctx, l.ElementID, MetaInput{Tags: append(append([]string{}, e.Tags...), l.Tag)})
		}
	case "trash":
		err = s.DeleteElement(pctx, l.ElementID)
	default:
		err = errors.New("unknown action")
	}
	return err
}
