package auth

import (
	"context"
	"errors"
	"net/mail"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// User fields (decision of the project owner of 30.12.2026): the
// administration defines the fields of every user account. Each field is
// a placeholder {{person.<key>}} wherever the wiki fills in placeholders,
// can be mapped from sign-in providers and directories, and stands on the
// business card. A removed field is archived: hidden everywhere, its
// values kept, until it is restored or purged on purpose (with a recent
// sign-in; the values are then removed from every account).
//
// The values live in users.profile next to the profile photo; a field a
// provider maps is recorded in users.field_sources and locked there for
// the person and the administration alike, as the user name is.

// photoKeys are the keys of users.profile that are no user fields: the
// profile photo and the choices that go with it (profile.go).
var photoKeys = map[string]bool{"photo": true, "photo_visibility": true, "email_hidden": true}

// Field types and their checks.
var fieldTypes = map[string]bool{"text": true, "textarea": true, "email": true, "url": true, "phone": true, "date": true, "select": true}

// Visibility of a field's value, narrowest first (as for profile photos).
var fieldLevels = map[string]int{"nobody": 0, "users": 1, "public": 2}

var (
	fieldKeyRe = regexp.MustCompile(`^[a-z][a-z0-9_]{1,39}$`)
	phoneRe    = regexp.MustCompile(`^\+?[0-9 ()./-]{3,40}$`)
)

// Limits of the definitions.
const (
	maxUserFields   = 100
	maxFieldOptions = 100
	maxFieldLabel   = 100
	maxFieldHelp    = 500
)

// UserField is the definition of a field of every user account.
type UserField struct {
	Key        string            `json:"key"`
	Labels     map[string]string `json:"labels"` // per language; builtin fields fall back to the translations of the interface
	Help       map[string]string `json:"help"`
	Type       string            `json:"type"`
	Options    []FieldOption     `json:"options"`
	MaxLength  int               `json:"max_length"`
	Required   bool              `json:"required"`
	Visibility string            `json:"visibility"`  // nobody | users | public
	EditableBy string            `json:"editable_by"` // self | admins
	Sort       int               `json:"sort"`
	Builtin    bool              `json:"builtin"`
	ArchivedAt *time.Time        `json:"archived_at,omitempty"`
}

// FieldOption is one choice of a select field.
type FieldOption struct {
	Value  string            `json:"value"`
	Labels map[string]string `json:"labels"`
}

const userFieldCols = `key, labels, help, type, options, max_length, required, visibility, editable_by, sort, builtin, archived_at`

func scanUserField(row pgx.Row) (UserField, error) {
	var f UserField
	err := row.Scan(&f.Key, &f.Labels, &f.Help, &f.Type, &f.Options, &f.MaxLength, &f.Required, &f.Visibility, &f.EditableBy, &f.Sort, &f.Builtin, &f.ArchivedAt)
	return f, err
}

// UserFields lists the field definitions in their order; archived ones
// only with all (for the administration).
func (s *Service) UserFields(ctx context.Context, all bool) ([]UserField, error) {
	return ListUserFields(ctx, s.pool, all)
}

// ListUserFields is UserFields with the given querier: within a
// transaction, pass the transaction, so that the list never waits for a
// second connection of the pool (with few connections it would wait for
// itself).
func ListUserFields(ctx context.Context, q db.Querier, all bool) ([]UserField, error) {
	rows, err := q.Query(ctx, `SELECT `+userFieldCols+` FROM user_fields WHERE $1 OR archived_at IS NULL ORDER BY sort, key`, all)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []UserField{}
	for rows.Next() {
		f, err := scanUserField(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// requireFieldAdmin: defining fields is managing accounts.
func requireFieldAdmin(ctx context.Context) (*identity.Principal, error) {
	p := identity.From(ctx)
	if p == nil || !perm.HasP(p, "core.users.manage") {
		return nil, apperr.ErrForbidden
	}
	return p, nil
}

// normalize checks a definition and fills its defaults.
func (f *UserField) normalize() error {
	f.Key = strings.TrimSpace(f.Key)
	if !fieldKeyRe.MatchString(f.Key) || strings.HasPrefix(f.Key, "core_") {
		return apperr.BadRequest("the key of a field is 2 to 40 lower-case letters, digits or _, starting with a letter")
	}
	if photoKeys[f.Key] || f.Key == "display_name" || f.Key == "email" || f.Key == "username" || f.Key == "id" {
		return apperr.BadRequest("the key %q is reserved", f.Key)
	}
	if f.Type == "" {
		f.Type = "text"
	}
	if !fieldTypes[f.Type] {
		return apperr.BadRequest("the type of a field is text, textarea, email, url, phone, date or select")
	}
	if f.Visibility == "" {
		f.Visibility = "users"
	}
	if _, ok := fieldLevels[f.Visibility]; !ok {
		return apperr.BadRequest("the visibility of a field is nobody, users or public")
	}
	if f.EditableBy == "" {
		f.EditableBy = "self"
	}
	if f.EditableBy != "self" && f.EditableBy != "admins" {
		return apperr.BadRequest("a field is editable by self or admins")
	}
	if f.MaxLength == 0 {
		f.MaxLength = 200
		if f.Type == "textarea" {
			f.MaxLength = 2000
		}
	}
	if f.MaxLength < 1 || f.MaxLength > 4000 {
		return apperr.BadRequest("the length of a field is 1 to 4000 characters")
	}
	if err := fieldTexts(f.Labels, maxFieldLabel, "label"); err != nil {
		return err
	}
	if err := fieldTexts(f.Help, maxFieldHelp, "help"); err != nil {
		return err
	}
	if !f.Builtin && f.Labels["en"] == "" {
		return apperr.BadRequest("a field needs an English label")
	}
	if (f.Type == "select") != (len(f.Options) > 0) || len(f.Options) > maxFieldOptions {
		return apperr.BadRequest("a select field has 1 to %d options, other fields none", maxFieldOptions)
	}
	seen := map[string]bool{}
	for i := range f.Options {
		o := &f.Options[i]
		o.Value = strings.TrimSpace(o.Value)
		if o.Value == "" || utf8.RuneCountInString(o.Value) > maxFieldLabel || seen[o.Value] || !oneLine(o.Value) {
			return apperr.BadRequest("the values of the options are different lines of 1 to %d characters", maxFieldLabel)
		}
		seen[o.Value] = true
		if err := fieldTexts(o.Labels, maxFieldLabel, "label"); err != nil {
			return err
		}
	}
	if f.Labels == nil {
		f.Labels = map[string]string{}
	}
	if f.Help == nil {
		f.Help = map[string]string{}
	}
	if f.Options == nil {
		f.Options = []FieldOption{}
	}
	return nil
}

// fieldTexts checks texts per language: two-letter languages, one line
// each (help may have several), at most max characters.
func fieldTexts(m map[string]string, max int, what string) error {
	if len(m) > 20 {
		return apperr.BadRequest("at most 20 languages per text")
	}
	for lang, t := range m {
		if !langRe.MatchString(lang) || utf8.RuneCountInString(t) > max || (what == "label" && !oneLine(t)) {
			return apperr.BadRequest("a %s is one text per language (en, de …) of at most %d characters", what, max)
		}
		m[lang] = strings.TrimSpace(t)
	}
	return nil
}

var langRe = regexp.MustCompile(`^[a-z]{2}$`)

// oneLine tells whether s has no control characters.
func oneLine(s string) bool { return !strings.ContainsFunc(s, unicode.IsControl) }

// AddUserField defines a new field for all accounts.
func (s *Service) AddUserField(ctx context.Context, f UserField) (UserField, error) {
	if _, err := requireFieldAdmin(ctx); err != nil {
		return UserField{}, err
	}
	f.Builtin = false
	if err := f.normalize(); err != nil {
		return UserField{}, err
	}
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM user_fields`).Scan(&n); err != nil {
			return err
		}
		if n >= maxUserFields {
			return apperr.Conflict("at most %d user fields (archived ones count)", maxUserFields)
		}
		tag, err := tx.Exec(ctx, `INSERT INTO user_fields (key, labels, help, type, options, max_length, required, visibility, editable_by, sort)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10) ON CONFLICT (key) DO NOTHING`,
			f.Key, f.Labels, f.Help, f.Type, f.Options, f.MaxLength, f.Required, f.Visibility, f.EditableBy, f.Sort)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("a field %q exists already (it may be archived)", f.Key)
		}
		return audit.Log(ctx, tx, "user.field.add", "user_field", 0, nil, map[string]any{"field": f})
	})
	if err != nil {
		return UserField{}, err
	}
	return f, nil
}

// SetUserField changes a definition (not its key). A builtin field keeps
// being builtin; its labels may be set to differ from the translations.
func (s *Service) SetUserField(ctx context.Context, key string, f UserField) (UserField, error) {
	if _, err := requireFieldAdmin(ctx); err != nil {
		return UserField{}, err
	}
	var out UserField
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := scanUserField(tx.QueryRow(ctx, `SELECT `+userFieldCols+` FROM user_fields WHERE key = $1 FOR UPDATE`, key))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("user field")
		}
		if err != nil {
			return err
		}
		f.Key, f.Builtin, f.ArchivedAt = cur.Key, cur.Builtin, cur.ArchivedAt
		if err := f.normalize(); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE user_fields SET labels = $2, help = $3, type = $4, options = $5, max_length = $6, required = $7,
			visibility = $8, editable_by = $9, sort = $10, updated_at = now() WHERE key = $1`,
			key, f.Labels, f.Help, f.Type, f.Options, f.MaxLength, f.Required, f.Visibility, f.EditableBy, f.Sort); err != nil {
			return err
		}
		out = f
		return audit.Log(ctx, tx, "user.field.set", "user_field", 0, map[string]any{"field": cur}, map[string]any{"field": f})
	})
	return out, err
}

// ArchiveUserField hides a field everywhere and keeps its values; with
// restore it comes back as it was.
func (s *Service) ArchiveUserField(ctx context.Context, key string, restore bool) error {
	if _, err := requireFieldAdmin(ctx); err != nil {
		return err
	}
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		q := `UPDATE user_fields SET archived_at = now(), updated_at = now() WHERE key = $1 AND archived_at IS NULL`
		action := "user.field.archive"
		if restore {
			q = `UPDATE user_fields SET archived_at = NULL, updated_at = now() WHERE key = $1 AND archived_at IS NOT NULL`
			action = "user.field.restore"
		}
		tag, err := tx.Exec(ctx, q, key)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_fields WHERE key = $1)`, key).Scan(&exists); err != nil {
				return err
			}
			if !exists {
				return apperr.NotFound("user field")
			}
			return nil // archived (or restored) already
		}
		return audit.Log(ctx, tx, action, "user_field", 0, nil, map[string]any{"key": key})
	})
}

// PurgeUserField deletes an archived field and its values in every
// account, in one transaction, after a recent sign-in. It returns how many
// accounts had a value.
func (s *Service) PurgeUserField(ctx context.Context, key string) (int64, error) {
	if _, err := requireFieldAdmin(ctx); err != nil {
		return 0, err
	}
	if err := RequireFreshSession(ctx); err != nil {
		return 0, err
	}
	var n int64
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var archived *time.Time
		err := tx.QueryRow(ctx, `SELECT archived_at FROM user_fields WHERE key = $1 FOR UPDATE`, key).Scan(&archived)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("user field")
		}
		if err != nil {
			return err
		}
		if archived == nil {
			return apperr.Conflict("only an archived field can be deleted for good: archive it first")
		}
		tag, err := tx.Exec(ctx, `UPDATE users SET profile = profile - $1::text, field_sources = field_sources - $1::text, updated_at = now() WHERE profile ? $1`, key)
		if err != nil {
			return err
		}
		n = tag.RowsAffected()
		if _, err := tx.Exec(ctx, `DELETE FROM user_fields WHERE key = $1`, key); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "user.field.purge", "user_field", 0, nil, map[string]any{"key": key, "accounts": n})
	})
	return n, err
}

// checkFieldValue checks one value of a field (empty is always allowed
// here; required is checked by the caller).
func checkFieldValue(f UserField, v string) error {
	if v == "" {
		return nil
	}
	if utf8.RuneCountInString(v) > f.MaxLength {
		return apperr.BadRequest("%s: at most %d characters", f.Key, f.MaxLength)
	}
	if f.Type != "textarea" && !oneLine(v) {
		return apperr.BadRequest("%s: one line", f.Key)
	}
	switch f.Type {
	case "email":
		if a, err := mail.ParseAddress(v); err != nil || a.Name != "" || a.Address != v {
			return apperr.BadRequest("%s: an e-mail address", f.Key)
		}
	case "url":
		if u, err := url.Parse(v); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
			return apperr.BadRequest("%s: a web address (https://…)", f.Key)
		}
	case "phone":
		if !phoneRe.MatchString(v) {
			return apperr.BadRequest("%s: a phone number", f.Key)
		}
	case "date":
		if _, err := time.Parse("2006-01-02", v); err != nil {
			return apperr.BadRequest("%s: a date (YYYY-MM-DD)", f.Key)
		}
	case "select":
		for _, o := range f.Options {
			if o.Value == v {
				return nil
			}
		}
		return apperr.BadRequest("%s: one of its options", f.Key)
	}
	return nil
}

// FieldVisible reports whether the caller of ctx may see a value of the
// field in the account uid: always the person and who manages accounts,
// otherwise as the field's visibility says.
func FieldVisible(ctx context.Context, f UserField, uid int64) bool {
	p := identity.From(ctx)
	if p != nil && ((p.UserID > 0 && p.UserID == uid) || perm.HasP(p, "core.users.manage")) {
		return true
	}
	switch f.Visibility {
	case "public":
		return true
	case "users":
		return p != nil && p.UserID > 0
	}
	return false
}

// FieldSources tells which fields of the account uid a sign-in provider
// set (key -> provider); they are locked in the profile.
func (s *Service) FieldSources(ctx context.Context, uid int64) (map[string]string, error) {
	out := map[string]string{}
	if err := s.pool.QueryRow(ctx, `SELECT field_sources FROM users WHERE id = $1`, uid).Scan(&out); err != nil {
		return nil, apperr.NotFound("user")
	}
	return out, nil
}

// syncFields takes the values of the user fields a sign-in provider maps
// into the account and marks them as the provider's (locked in the
// profile). A field the provider stopped mapping is unlocked and keeps
// its value; a value that does not fit its field is left out (and logged),
// never stored. Unknown or archived fields are ignored. Profile, sources
// and the audit entry change together.
func (s *Service) syncFields(ctx context.Context, uid int64, ext *ExternalIdentity) error {
	if ext.Provider == "local" {
		return nil
	}
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error { return s.syncFieldsTx(ctx, tx, uid, ext.Provider, ext.Fields) })
}

// syncFieldsTx is syncFields within tx (SCIM writes the account in its own
// transaction): values maps the fields the provider sets.
func (s *Service) syncFieldsTx(ctx context.Context, tx pgx.Tx, uid int64, provider string, values map[string]string) error {
	return s.syncFieldsBulk(ctx, tx, provider, map[int64]map[string]string{uid: values})
}

// syncFieldsBulk takes the values of many accounts of one provider in a
// few statements (the directory sync): values maps each account to the
// fields the provider sets (nil: none). One audit entry for all accounts
// that changed.
func (s *Service) syncFieldsBulk(ctx context.Context, tx pgx.Tx, provider string, values map[int64]map[string]string) error {
	if len(values) == 0 {
		return nil
	}
	fields, err := ListUserFields(ctx, tx, false)
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(values))
	for id := range values {
		ids = append(ids, id)
	}
	rows, err := tx.Query(ctx, `SELECT id, profile, field_sources FROM users WHERE id = ANY($1) ORDER BY id FOR UPDATE`, ids)
	if err != nil {
		return err
	}
	type account struct {
		id               int64
		profile, sources map[string]string
		changed          map[string]string
	}
	var changed []account
	for rows.Next() {
		var a account
		if err := rows.Scan(&a.id, &a.profile, &a.sources); err != nil {
			rows.Close()
			return err
		}
		if a.changed = s.applyFieldValues(fields, provider, values[a.id], &a.profile, &a.sources); len(a.changed) > 0 {
			changed = append(changed, a)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	if len(changed) == 0 {
		return nil
	}
	upd := make([]int64, len(changed))
	profiles := make([]map[string]string, len(changed))
	sources := make([]map[string]string, len(changed))
	for i, a := range changed {
		upd[i], profiles[i], sources[i] = a.id, a.profile, a.sources
	}
	if _, err := tx.Exec(ctx, `UPDATE users u SET profile = t.p, field_sources = t.s, updated_at = now()
		FROM unnest($1::bigint[], $2::jsonb[], $3::jsonb[]) AS t(id, p, s) WHERE u.id = t.id`, upd, profiles, sources); err != nil {
		return err
	}
	if len(changed) == 1 {
		return audit.Log(ctx, tx, "user.fields.sync", "user", changed[0].id, nil, map[string]any{"provider": provider, "fields": changed[0].changed})
	}
	// many accounts (a directory sync): one entry, as the sync itself
	list := make([]map[string]any, len(changed))
	for i, a := range changed {
		list[i] = map[string]any{"user": a.id, "fields": a.changed}
	}
	return audit.Log(ctx, tx, "user.fields.sync", "provider", 0, nil, map[string]any{"provider": provider, "accounts": list})
}

// applyFieldValues puts the values of a provider into a profile and its
// sources and returns what changed: a mapped field takes the value (one
// that does not fit its field is left out and logged) and is marked as the
// provider's; a field the provider marked but maps no longer is unlocked
// and keeps its value.
func (s *Service) applyFieldValues(fields []UserField, provider string, values map[string]string, profile, sources *map[string]string) map[string]string {
	if *profile == nil {
		*profile = map[string]string{}
	}
	if *sources == nil {
		*sources = map[string]string{}
	}
	p, src := *profile, *sources
	changed := map[string]string{}
	for _, f := range fields {
		v, mapped := values[f.Key]
		switch {
		case mapped:
			v = cleanFieldValue(f, v)
			if err := checkFieldValue(f, v); err != nil {
				s.log.Warn("value of a sign-in provider does not fit its user field", "provider", provider, "field", f.Key, "err", err)
				continue
			}
			if p[f.Key] != v || src[f.Key] != provider {
				changed[f.Key] = v
			}
			if v == "" {
				delete(p, f.Key)
			} else {
				p[f.Key] = v
			}
			src[f.Key] = provider
		case src[f.Key] == provider:
			delete(src, f.Key) // no longer mapped: the person may change it again
			changed[f.Key] = p[f.Key]
		}
	}
	return changed
}

// cleanFieldValue trims a value of a provider and makes it one line for
// fields that are one line (directories may bring line breaks).
func cleanFieldValue(f UserField, v string) string {
	v = strings.TrimSpace(v)
	if f.Type == "textarea" {
		return v
	}
	return strings.Join(strings.FieldsFunc(v, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }), " ")
}
