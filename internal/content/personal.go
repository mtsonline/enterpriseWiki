package content

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// The category "Personal" (decisions of the project owner, 02.12.2026): a
// top-level category made by the wiki, always the last one, that holds the
// personal spaces, one
// subcategory per person (CreatePersonalSpace). So the names of people do
// not take the names of the top level, and the overview of "/" stays tidy.
// It has no rules of its own (it is read like every category without
// rules: as the category Website allows); every personal space has its own
// rules, by default only for its owner. It cannot be deleted, moved, copied
// or archived; nothing else is created or moved into it, and a personal
// space does not leave it. Its titles can be changed like any.

var (
	errPersonalDelete   = apperr.BadRequest("the category Personal cannot be deleted")
	errPersonalMove     = apperr.BadRequest("the category Personal and the personal spaces in it cannot be moved")
	errPersonalCopy     = apperr.BadRequest("the category Personal cannot be copied")
	errPersonalArchive  = apperr.BadRequest("the category Personal cannot be archived")
	errPersonalTemplate = apperr.BadRequest("the category Personal cannot be a template")
	errPersonalInto     = apperr.BadRequest("the category Personal holds only the personal spaces (user menu → My personal space)")
)

// personalTitles are the names of the category Personal when it is made.
var personalTitles = map[string]string{"en": "Personal", "de": "Persönlich"}

// personalRoot returns the id of the category Personal (0 if there is none).
func (s *Service) personalRoot(ctx context.Context) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `SELECT id FROM categories WHERE personal_root`).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// notPersonal returns err when id is the category Personal or, with
// spaces, one of the personal spaces directly in it.
func (s *Service) notPersonal(ctx context.Context, id int64, spaces bool, err error) error {
	var root, inRoot bool
	if e := s.pool.QueryRow(ctx, `SELECT c.personal_root, COALESCE(p.personal_root, false)
		FROM categories c LEFT JOIN categories p ON p.id = c.parent_id WHERE c.id=$1`, id).Scan(&root, &inRoot); e != nil && !errors.Is(e, pgx.ErrNoRows) {
		return e
	}
	if root || (spaces && inRoot) {
		return err
	}
	return nil
}

// notIntoPersonal refuses parent as the place of a new or moved category
// when it is the category Personal (only CreatePersonalSpace puts one there).
func (s *Service) notIntoPersonal(ctx context.Context, parent int64) error {
	if parent == 0 {
		return nil
	}
	root, err := s.personalRoot(ctx)
	if err != nil {
		return err
	}
	if parent == root {
		return errPersonalInto
	}
	return nil
}

// EnsurePersonalCategory creates the category Personal if it does not exist
// (at every start and after the site is reset), without rules of its own.
// It is listed after the other top-level categories (personal_root sorts
// first in every order of categories). It never changes an existing one.
func (s *Service) EnsurePersonalCategory(ctx context.Context) error {
	if id, err := s.personalRoot(ctx); err != nil || id != 0 {
		return err
	}
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO categories(id, path, position, slug, titles, original_lang, personal_root)
		SELECT n.id, text2ltree(n.id::text), COALESCE((SELECT max(position) + 1 FROM categories WHERE parent_id IS NULL AND NOT site), 0), $1, $2, 'en', true
		FROM (SELECT nextval('categories_id_seq') AS id) n
		RETURNING id`, Slugify(personalTitles["en"]), personalTitles).Scan(&id)
	var pe *pgconn.PgError
	if errors.As(err, &pe) && pe.Code == "23505" {
		return nil // another node of the cluster was faster
	}
	if err != nil {
		return err
	}
	// its readable addresses (/personal, /persoenlich), free variants if a
	// top-level name is taken already
	return s.syncSlug(ctx, "category", id, 0)
}
