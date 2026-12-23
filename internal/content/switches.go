package content

import (
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
)

// Switches of features such as comments and reactions (decision of the
// project owner of 22.12.2026). A plugin registers a feature that can be
// switched off; it is on unless switched off for the whole site (the
// plugin's own setting, which nothing below overrules), on a category (for
// it and everything below) or on one page. The nearest switch counts. Off
// means hidden: the plugin shows nothing of it there and refuses new
// entries; what was stored stays and is back when switched on again.

// Switch is a feature that can be switched off.
type Switch struct {
	// ID is the feature, with the plugin ID as its namespace (core.comments).
	ID string `json:"id"`
	// Labels names it per language.
	Labels map[string]string `json:"labels"`
	// Global reports whether the feature is on for the whole site (nil: always).
	Global func() bool `json:"-"`
}

// SwitchState is a feature on one page or category.
type SwitchState struct {
	ID     string            `json:"id"`
	Labels map[string]string `json:"labels"`
	// Own is the switch here (nil: as above).
	Own *bool `json:"own"`
	// On is what counts here, From where it is set: element, category,
	// site (the whole site switched it off) or default.
	On   bool   `json:"on"`
	From string `json:"from"`
}

type switchRegistry struct {
	mu   sync.RWMutex
	list []Switch
}

// RegisterSwitch registers a feature that can be switched off (plugins call
// it in their setup).
func (s *Service) RegisterSwitch(sw Switch) {
	s.switches.mu.Lock()
	defer s.switches.mu.Unlock()
	s.switches.list = slices.DeleteFunc(s.switches.list, func(x Switch) bool { return x.ID == sw.ID })
	s.switches.list = append(s.switches.list, sw)
	slices.SortFunc(s.switches.list, func(a, b Switch) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
}

func (s *Service) switchesList() []Switch {
	s.switches.mu.RLock()
	defer s.switches.mu.RUnlock()
	return slices.Clone(s.switches.list)
}

func (s *Service) switchOf(id string) (Switch, bool) {
	for _, sw := range s.switchesList() {
		if sw.ID == id {
			return sw, true
		}
	}
	return Switch{}, false
}

func globalOn(sw Switch) bool { return sw.Global == nil || sw.Global() }

// FeatureOn reports whether a feature is on for an element (elementID 0: for
// the category itself) in category cat, and where that is decided. The
// caller has checked that it may see the element or category.
func (s *Service) FeatureOn(ctx context.Context, feature string, elementID, cat int64) (bool, string, error) {
	sw, ok := s.switchOf(feature)
	if !ok {
		return true, "default", nil
	}
	if !globalOn(sw) {
		return false, "site", nil
	}
	var on bool
	var from string
	// acl: internal – the switches of the element and its categories (the caller checked them)
	err := s.pool.QueryRow(ctx, `SELECT enabled, src FROM (
			SELECT enabled, 'element' AS src, 100000 AS lvl FROM feature_switches WHERE feature = $1 AND element_id = $2
			UNION ALL
			SELECT f.enabled, 'category', nlevel(c.path) FROM feature_switches f JOIN categories c ON c.id = f.category_id
			WHERE f.feature = $1 AND c.path @> (SELECT path FROM categories WHERE id = $3)
		) x ORDER BY lvl DESC LIMIT 1`, feature, elementID, cat).Scan(&on, &from)
	if errors.Is(err, pgx.ErrNoRows) {
		return true, "default", nil
	}
	return on, from, err
}

// Switches gives every feature on an element (elementID 0: the category
// cat itself), with its own switch and what counts there. The caller may
// see it (checked here).
func (s *Service) Switches(ctx context.Context, elementID, cat int64) ([]SwitchState, error) {
	if elementID != 0 {
		c, err := s.ElementCategory(ctx, elementID, acl.View)
		if err != nil {
			return nil, err
		}
		cat = c
	} else if err := s.require(ctx, cat, acl.View); err != nil {
		return nil, err
	}
	out := []SwitchState{}
	for _, sw := range s.switchesList() {
		st := SwitchState{ID: sw.ID, Labels: sw.Labels}
		var own bool
		var err error
		if elementID != 0 {
			// acl: checked above
			err = s.pool.QueryRow(ctx, `SELECT enabled FROM feature_switches WHERE feature=$1 AND element_id=$2`, sw.ID, elementID).Scan(&own)
		} else {
			// acl: checked above
			err = s.pool.QueryRow(ctx, `SELECT enabled FROM feature_switches WHERE feature=$1 AND category_id=$2`, sw.ID, cat).Scan(&own)
		}
		switch {
		case err == nil:
			st.Own = &own
		case !errors.Is(err, pgx.ErrNoRows):
			return nil, err
		}
		if st.On, st.From, err = s.FeatureOn(ctx, sw.ID, elementID, cat); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, nil
}

// SetSwitches sets the switches of an element (elementID 0: of the category
// cat) by feature: true on, false off, nil as above. An element needs the
// right to edit it, a category the right to manage it. In one transaction
// with the audit log.
func (s *Service) SetSwitches(ctx context.Context, elementID, cat int64, values map[string]*bool) ([]SwitchState, error) {
	if elementID != 0 {
		c, err := s.ElementCategory(ctx, elementID, acl.Edit)
		if err != nil {
			return nil, err
		}
		cat = c
	} else if err := s.require(ctx, cat, acl.Manage); err != nil {
		return nil, err
	}
	for id := range values {
		if _, ok := s.switchOf(id); !ok {
			return nil, apperr.BadRequest("unknown feature %q", id)
		}
	}
	entity, target := "category", cat
	if elementID != 0 {
		entity, target = "element", elementID
	}
	before, err := s.Switches(ctx, elementID, cat)
	if err != nil {
		return nil, err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for id, v := range values {
			var q string
			switch {
			case v == nil && elementID != 0:
				q = `DELETE FROM feature_switches WHERE feature=$1 AND element_id=$2`
			case v == nil:
				q = `DELETE FROM feature_switches WHERE feature=$1 AND category_id=$2`
			case elementID != 0:
				q = `INSERT INTO feature_switches(feature, element_id, enabled, updated_by) VALUES ($1,$2,$3,$4)
					ON CONFLICT (feature, element_id) WHERE element_id IS NOT NULL DO UPDATE SET enabled=EXCLUDED.enabled, updated_by=EXCLUDED.updated_by, updated_at=now()`
			default:
				q = `INSERT INTO feature_switches(feature, category_id, enabled, updated_by) VALUES ($1,$2,$3,$4)
					ON CONFLICT (feature, category_id) WHERE category_id IS NOT NULL DO UPDATE SET enabled=EXCLUDED.enabled, updated_by=EXCLUDED.updated_by, updated_at=now()`
			}
			args := []any{id, target}
			if v != nil {
				args = append(args, *v, nullID(ctx))
			}
			// acl: checked above (edit the element or manage the category)
			if _, err := tx.Exec(ctx, q, args...); err != nil {
				return err
			}
		}
		return audit.Log(ctx, tx, "feature.switch", entity, target, ownSwitches(before), values)
	})
	if err != nil {
		return nil, err
	}
	return s.Switches(ctx, elementID, cat)
}

func ownSwitches(list []SwitchState) map[string]*bool {
	out := map[string]*bool{}
	for _, st := range list {
		out[st.ID] = st.Own
	}
	return out
}
