package content

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Retention per category and legal hold (plan of the project owner,
// 04.12.2026, step 2 of the retention with tiers):
//
//   - A category may keep versions longer than the site's rules say
//     (categories.retention, inherited downwards, the nearest one counts).
//     Per value the rule that keeps more applies, so a category never keeps
//     less than the site: a longer time with all versions, per day, per
//     week, or a longer maximum age (0 = never deleted). Without thinning
//     on the site (all three 0) there is nothing to keep longer.
//   - A legal hold on a category (and so on everything below it) stops the
//     retention run there: no versions are thinned or deleted, no media
//     versions, nothing is purged from the trash. Set and lifted with a note,
//     both in the audit log.
//
// Both are part of the setup of the site: only who may manage the settings
// (core.settings.manage) sees and changes them; a hold can be part of a
// confidential matter.

// ErrLegalHold refuses to delete for good what lies under a legal hold.
var ErrLegalHold = apperr.New(http.StatusConflict, "legal_hold", "under a legal hold: nothing here may be deleted for good until the hold is lifted")

// AnyLegalHold reports whether a legal hold is set anywhere on the site
// (resetting the site deletes everything, so it is refused then).
func (s *Service) AnyLegalHold(ctx context.Context) (bool, error) {
	var held bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM categories WHERE legal_hold)`).Scan(&held)
	return held, err
}

// RetentionPerm is the permission to see and change the retention of a
// category and its legal hold.
const RetentionPerm = "core.settings.manage"

// MaxRetentionDays bounds every value of a category (100 years).
const MaxRetentionDays = 36500

// CategoryRetention holds the values a category sets itself; a value that is
// nil is taken from above (the next category with a rule, else the site).
type CategoryRetention struct {
	// AllDays: every version up to this age
	AllDays *int `json:"all_days,omitempty"`
	// DailyDays: then the last one of each day up to this age
	DailyDays *int `json:"daily_days,omitempty"`
	// WeeklyDays: then the last one of each week up to this age, after
	// that the last one of each month
	WeeklyDays *int `json:"weekly_days,omitempty"`
	// KeepDays: no version older than this (0 = never deleted for age)
	KeepDays *int `json:"keep_days,omitempty"`
}

func (r *CategoryRetention) empty() bool {
	return r == nil || (r.AllDays == nil && r.DailyDays == nil && r.WeeklyDays == nil && r.KeepDays == nil)
}

func (r *CategoryRetention) check() error {
	if r == nil {
		return nil
	}
	for _, v := range []*int{r.AllDays, r.DailyDays, r.WeeklyDays, r.KeepDays} {
		if v != nil && (*v < 0 || *v > MaxRetentionDays) {
			return apperr.BadRequest("retention: every value is a number of days from 0 to 36500")
		}
	}
	return nil
}

// RetentionValues are the values that apply to a category.
type RetentionValues struct {
	AllDays    int `json:"all_days"`
	DailyDays  int `json:"daily_days"`
	WeeklyDays int `json:"weekly_days"`
	KeepDays   int `json:"keep_days"`
	KeepMin    int `json:"keep_min"`
}

// CategoryRetentionView is what GET categories/{id}/retention shows.
type CategoryRetentionView struct {
	CategoryID int64 `json:"category_id"`
	// Own: the values set here (null: none)
	Own *CategoryRetention `json:"own"`
	// RuleFrom: the category whose rule applies here (0: only the site's)
	RuleFrom int64 `json:"rule_from"`
	// Site: the rules of the site; Effective: what applies here
	Site      RetentionValues `json:"site"`
	Effective RetentionValues `json:"effective"`
	// LegalHold set here, with its note; HeldBy: the category whose hold
	// applies here (itself or one above; 0: none)
	LegalHold     bool   `json:"legal_hold"`
	LegalHoldNote string `json:"legal_hold_note"`
	HeldBy        int64  `json:"held_by"`
}

// CategoryRetentionInput changes the retention of a category and its hold;
// a field that is missing stays as it is.
type CategoryRetentionInput struct {
	// Retention: the own values; an object without values (or "inherit":
	// true) removes the rule of the category
	Retention *CategoryRetention `json:"retention"`
	Inherit   bool               `json:"inherit"`
	LegalHold *bool              `json:"legal_hold"`
	// LegalHoldNote: why the hold is set or lifted (required for both)
	LegalHoldNote *string `json:"legal_hold_note"`
}

// siteRetention is the site's part of the values.
func (s *Service) siteRetention() RetentionValues {
	r := s.cfg.Get().Retention
	return RetentionValues{AllDays: r.RevisionsAllDays, DailyDays: r.RevisionsDailyDays, WeeklyDays: r.RevisionsWeeklyDays, KeepDays: r.RevisionsKeepDays, KeepMin: r.RevisionsKeepMin}
}

// effectiveRetention combines the site's values with the rule of a category:
// per value the one that keeps more, then the order all <= daily <= weekly.
// Without thinning on the site there is no thinning here either; a maximum
// age of 0 keeps for ever.
func effectiveRetention(site RetentionValues, rule *CategoryRetention) RetentionValues {
	out := site
	if rule == nil {
		return out
	}
	if site.AllDays > 0 {
		if rule.AllDays != nil {
			out.AllDays = max(out.AllDays, *rule.AllDays)
		}
		if rule.DailyDays != nil {
			out.DailyDays = max(out.DailyDays, *rule.DailyDays)
		}
		if rule.WeeklyDays != nil {
			out.WeeklyDays = max(out.WeeklyDays, *rule.WeeklyDays)
		}
		out.DailyDays = max(out.DailyDays, out.AllDays)
		out.WeeklyDays = max(out.WeeklyDays, out.DailyDays)
	}
	if site.KeepDays > 0 && rule.KeepDays != nil {
		if *rule.KeepDays == 0 {
			out.KeepDays = 0
		} else {
			out.KeepDays = max(out.KeepDays, *rule.KeepDays)
		}
	}
	return out
}

// CategoryRetention shows the retention and the legal hold of a category.
func (s *Service) CategoryRetention(ctx context.Context, id int64) (*CategoryRetentionView, error) {
	if err := perm.Require(ctx, RetentionPerm); err != nil {
		return nil, err
	}
	if err := s.requireCategory(ctx, id); err != nil {
		return nil, err
	}
	return s.categoryRetention(ctx, s.pool, id)
}

func (s *Service) categoryRetention(ctx context.Context, q interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, id int64) (*CategoryRetentionView, error) {
	v := &CategoryRetentionView{CategoryID: id, Site: s.siteRetention()}
	var own, rule []byte
	// acl: internal – the setup of the site (core.settings.manage, checked above)
	err := q.QueryRow(ctx, `SELECT c.retention, c.legal_hold, c.legal_hold_note,
			COALESCE(r.id, 0), r.retention,
			COALESCE((SELECT h.id FROM categories h WHERE h.path @> c.path AND h.legal_hold ORDER BY nlevel(h.path) DESC LIMIT 1), 0)
		FROM categories c
		LEFT JOIN LATERAL (SELECT a.id, a.retention FROM categories a WHERE a.path @> c.path AND a.retention IS NOT NULL
			ORDER BY nlevel(a.path) DESC LIMIT 1) r ON true
		WHERE c.id = $1 AND c.deleted_at IS NULL`, id).Scan(&own, &v.LegalHold, &v.LegalHoldNote, &v.RuleFrom, &rule, &v.HeldBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("category")
	}
	if err != nil {
		return nil, err
	}
	if own != nil {
		v.Own = &CategoryRetention{}
		if err := json.Unmarshal(own, v.Own); err != nil {
			return nil, err
		}
	}
	var r *CategoryRetention
	if rule != nil {
		r = &CategoryRetention{}
		if err := json.Unmarshal(rule, r); err != nil {
			return nil, err
		}
	}
	v.Effective = effectiveRetention(v.Site, r)
	return v, nil
}

// SetCategoryRetention changes the retention of a category and its legal
// hold, in one transaction with the entries of the audit log.
func (s *Service) SetCategoryRetention(ctx context.Context, id int64, in CategoryRetentionInput) (*CategoryRetentionView, error) {
	if err := perm.Require(ctx, RetentionPerm); err != nil {
		return nil, err
	}
	if err := s.requireCategory(ctx, id); err != nil {
		return nil, err
	}
	if err := in.Retention.check(); err != nil {
		return nil, err
	}
	note := ""
	if in.LegalHoldNote != nil {
		note = strings.TrimSpace(*in.LegalHoldNote)
		if len(note) > 2000 {
			return nil, apperr.BadRequest("legal_hold_note: at most 2000 characters")
		}
	}
	var out *CategoryRetentionView
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// acl: internal – the setup of the site (core.settings.manage, checked above)
		if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 FOR UPDATE`, id); err != nil {
			return err
		}
		before, err := s.categoryRetention(ctx, tx, id)
		if err != nil {
			return err
		}
		if in.Inherit || in.Retention != nil {
			var rule *CategoryRetention
			if !in.Inherit && !in.Retention.empty() {
				rule = in.Retention
			}
			var data []byte // NULL: as above
			if rule != nil {
				if data, err = json.Marshal(rule); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `UPDATE categories SET retention=$2 WHERE id=$1`, id, data); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "category.retention", "category", id, map[string]any{"retention": before.Own}, map[string]any{"retention": rule}); err != nil {
				return err
			}
		}
		if in.LegalHold != nil && *in.LegalHold != before.LegalHold {
			// a hold is set and lifted for a reason: the note says it
			if note == "" {
				return apperr.BadRequest("legal_hold_note: say why the legal hold is set or lifted")
			}
			stored := note
			if !*in.LegalHold {
				stored = ""
			}
			if _, err := tx.Exec(ctx, `UPDATE categories SET legal_hold=$2, legal_hold_note=$3 WHERE id=$1`, id, *in.LegalHold, stored); err != nil {
				return err
			}
			action := "category.legal_hold.set"
			if !*in.LegalHold {
				action = "category.legal_hold.lift"
			}
			if err := audit.Log(ctx, tx, action, "category", id, map[string]any{"legal_hold": before.LegalHold, "note": before.LegalHoldNote}, map[string]any{"legal_hold": *in.LegalHold, "note": note}); err != nil {
				return err
			}
		} else if in.LegalHoldNote != nil && before.LegalHold && note != before.LegalHoldNote {
			if note == "" {
				return apperr.BadRequest("legal_hold_note: say why the legal hold is set")
			}
			if _, err := tx.Exec(ctx, `UPDATE categories SET legal_hold_note=$2 WHERE id=$1`, id, note); err != nil {
				return err
			}
			if err := audit.Log(ctx, tx, "category.legal_hold.note", "category", id, map[string]any{"note": before.LegalHoldNote}, map[string]any{"note": note}); err != nil {
				return err
			}
		}
		out, err = s.categoryRetention(ctx, tx, id)
		return err
	})
	return out, err
}
