package auth

import (
	"context"
	"maps"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// The profile of a user holds the values of the user fields (userfields.go)
// and the profile photo: photo is the SHA-256 of an uploaded image (GET
// /api/v1/files/{hash}); photo_visibility is the person's choice who sees
// it (see PhotoPolicy); email_hidden ("true") hides the own e-mail address
// from other people, if the administration allows it (see EmailPolicy).

// Visibility levels of profile photos, narrowest first: nobody (only the
// person), signed-in people, everybody. People with the permission
// core.photos.view see every photo.
var photoLevels = map[string]int{"nobody": 0, "users": 1, "public": 2}

// PhotoPolicy is the administrators' rule for profile photos.
type PhotoPolicy struct {
	Default string `json:"default"` // nobody | users | public
	Max     string `json:"max"`     // widest a person may choose
	Fixed   bool   `json:"fixed"`   // no choice: always Default
}

// PhotoPolicy returns the configured rule (default: signed-in people see
// photos, a person may make theirs public or private).
func (s *Service) PhotoPolicy() PhotoPolicy {
	a := s.cfg.Get().Auth
	p := PhotoPolicy{Default: a.PhotoVisibility, Max: a.PhotoVisibilityMax, Fixed: a.PhotoVisibilityFixed}
	if _, ok := photoLevels[p.Default]; !ok {
		p.Default = "users"
	}
	if _, ok := photoLevels[p.Max]; !ok {
		p.Max = "public"
	}
	if photoLevels[p.Default] > photoLevels[p.Max] {
		p.Default = p.Max
	}
	return p
}

// Effective returns who sees a photo for the person's choice.
func (p PhotoPolicy) Effective(choice string) string {
	if _, ok := photoLevels[choice]; !ok || p.Fixed {
		choice = p.Default
	}
	if photoLevels[choice] > photoLevels[p.Max] {
		choice = p.Max
	}
	return choice
}

// PhotoVisible reports whether the caller of ctx may see the photo of the
// person uid whose own choice is choice.
func (s *Service) PhotoVisible(ctx context.Context, uid int64, choice string) bool {
	p := identity.From(ctx)
	if p != nil && p.UserID > 0 && (p.UserID == uid || perm.Has(ctx, "core.photos.view")) {
		return true
	}
	switch s.PhotoPolicy().Effective(choice) {
	case "public":
		return true
	case "users":
		return p != nil && p.UserID > 0
	}
	return false
}

// PhotoHashVisible reports whether the caller may see the image hash as the
// profile photo of somebody (any person using it who allows it).
func (s *Service) PhotoHashVisible(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, hash string) bool {
	rows, err := q.Query(ctx, `SELECT id, COALESCE(profile->>'photo_visibility', '') FROM users WHERE profile->>'photo' = $1 LIMIT 50`, hash)
	if err != nil {
		return false
	}
	defer rows.Close()
	for rows.Next() {
		var uid int64
		var choice string
		if rows.Scan(&uid, &choice) == nil && s.PhotoVisible(ctx, uid, choice) {
			return true
		}
	}
	return false
}

var hashRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// Profile returns the profile of a user.
func (s *Service) Profile(ctx context.Context, uid int64) (map[string]string, error) {
	var p map[string]string
	if err := s.pool.QueryRow(ctx, `SELECT profile FROM users WHERE id=$1`, uid).Scan(&p); err != nil {
		return nil, apperr.NotFound("user")
	}
	if p == nil {
		p = map[string]string{}
	}
	return p, nil
}

// SetProfile replaces the given fields of a profile (empty = remove): the
// user fields that are not archived and the photo keys. The caller must be
// the user or manage accounts (core.users.manage, which also changes
// names, addresses and passwords); a field editable only by admins needs
// core.users.manage, and a field a sign-in provider maps is locked for
// everybody (users.field_sources).
func (s *Service) SetProfile(ctx context.Context, uid int64, in map[string]string) (map[string]string, error) {
	p := identity.From(ctx)
	if p == nil || (p.UserID != uid && !perm.HasP(p, "core.users.manage")) {
		return nil, apperr.ErrForbidden
	}
	if p.UserID != uid {
		if err := s.requireShared(ctx); err != nil {
			return nil, err
		}
		if err := s.guardTarget(ctx, s.pool, uid); err != nil {
			return nil, err
		}
	}
	cur, err := s.Profile(ctx, uid)
	if err != nil {
		return nil, err
	}
	before := maps.Clone(cur)
	fields, err := s.UserFields(ctx, false)
	if err != nil {
		return nil, err
	}
	byKey := map[string]UserField{}
	for _, f := range fields {
		byKey[f.Key] = f
	}
	sources, err := s.FieldSources(ctx, uid)
	if err != nil {
		return nil, err
	}
	manager := perm.HasP(p, "core.users.manage")
	for k, v := range in {
		v = strings.TrimSpace(v)
		if f, ok := byKey[k]; ok {
			if cur[k] == v {
				continue // unchanged: a form sends every field, the locked ones too
			}
			switch {
			case sources[k] != "":
				return nil, apperr.Forbidden("%s comes from the sign-in provider %s and is changed there", k, sources[k])
			case f.EditableBy == "admins" && !manager:
				return nil, apperr.Forbidden("%s is changed only by who manages accounts", k)
			}
			if f.Required && v == "" {
				return nil, apperr.BadRequest("%s is required", k)
			}
			if err := checkFieldValue(f, v); err != nil {
				return nil, err
			}
		} else if !photoKeys[k] {
			return nil, apperr.BadRequest("unknown profile field %q (see the user fields)", k)
		} else if utf8.RuneCountInString(v) > 200 {
			return nil, apperr.BadRequest("%s: at most %d characters", k, 200)
		}
		if k == "photo_visibility" && v != "" {
			pol := s.PhotoPolicy()
			if _, ok := photoLevels[v]; !ok {
				return nil, apperr.BadRequest("photo_visibility must be nobody, users or public")
			}
			if pol.Fixed && v != pol.Default {
				return nil, apperr.BadRequest("the visibility of profile photos is fixed (%s)", pol.Default)
			}
			if photoLevels[v] > photoLevels[pol.Max] {
				return nil, apperr.BadRequest("profile photos may be visible at most to: %s", pol.Max)
			}
		}
		if k == "email_hidden" && v != "" {
			if v != "true" {
				return nil, apperr.BadRequest("email_hidden must be true or empty")
			}
			if !s.EmailPolicy().HideAllowed {
				return nil, apperr.BadRequest("hiding the own e-mail address is not allowed on this site")
			}
		}
		if k == "photo" && v != "" {
			var mime string
			if !hashRe.MatchString(v) || s.pool.QueryRow(ctx, `SELECT mime FROM files WHERE hash=$1`, v).Scan(&mime) != nil ||
				!strings.HasPrefix(mime, "image/") || strings.Contains(mime, "svg") {
				return nil, apperr.BadRequest("photo must be an uploaded image (PNG, JPEG, GIF or WebP)")
			}
		}
		if v == "" {
			delete(cur, k)
		} else {
			cur[k] = v
		}
	}
	// the profile and its audit entry together (the fields before and after)
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE users SET profile=$2, updated_at=now() WHERE id=$1`, uid, cur); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "user.profile", "user", uid, map[string]any{"profile": before}, map[string]any{"profile": cur})
	})
	if err != nil {
		return nil, err
	}
	return cur, nil
}
