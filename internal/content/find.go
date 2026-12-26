package content

import (
	"context"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// FindOptions filters FindElements.
type FindOptions struct {
	Q         string // part of a title or short URL
	Type      string
	Category  int64 // 0 = all
	Recursive bool
	Sort      string // title | updated (default) | created | type
	Lang      string
	Limit     int // default 50, max 500
	Offset    int
}

// FoundElement is an element with the path of its category.
type FoundElement struct {
	Element
	Title        string   `json:"title"`         // in the requested language (or another)
	CategoryPath []string `json:"category_path"` // titles from the top
}

// FindElements lists the elements the caller may view (all of them for
// administrators), with paging and the count. The count goes only up to
// core.request.count_ahead beyond the offset; more reports that there are
// more (counting all pages of a large wiki costs more than the page).
func (s *Service) FindElements(ctx context.Context, o FindOptions) (list []FoundElement, total int, more bool, err error) {
	if o.Limit <= 0 || o.Limit > 500 {
		o.Limit = 50
	}
	if o.Lang == "" || !s.validLang(o.Lang) {
		o.Lang = s.DefaultLanguage()
	}
	var cats []int64 // nil = all
	if o.Category != 0 {
		scope, err := s.Scope(ctx, o.Category, o.Recursive)
		if err != nil {
			return nil, 0, false, err
		}
		cats = scope
	}
	// pages the caller may see (their own rights apply)
	f, err := s.acl.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return nil, 0, false, err
	}
	order := "e.updated_at DESC, e.id DESC"
	switch o.Sort {
	case "title":
		order = "lower(COALESCE(e.titles->>$5, e.titles->>e.original_lang)), e.id"
	case "created":
		order = "e.created_at DESC, e.id DESC"
	case "type":
		order = "e.type, lower(COALESCE(e.titles->>$5, e.titles->>e.original_lang)), e.id"
	}
	q := strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(o.Q), "%", ""), "_", "")
	where := `e.deleted_at IS NULL AND ($1::bigint[] IS NULL OR ` + acl.InList("e.category_id", "$1", "bigint") + `) AND ($2 = '' OR e.type = $2)
		AND ($3 = '' OR e.short_url ILIKE '%' || $3 || '%' OR EXISTS (SELECT 1 FROM jsonb_each_text(e.titles) t WHERE t.value ILIKE '%' || $3 || '%'))`
	args := []any{cats, o.Type, q, o.Limit, o.Lang, o.Offset}
	fw := f.SQL("e", &args)
	o.Offset = max(o.Offset, 0)
	ahead := o.Offset + int(limits.Value(s.cfg.Get(), limits.ListCountAhead))
	cargs := []any{cats, o.Type, q, ahead + 1}
	cw := f.SQL("e", &cargs)
	// acl: filtered (ElementFilter)
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM (SELECT 1 FROM elements e WHERE `+where+` AND `+cw+` LIMIT $4) x`, acl.Planned(cargs)...).Scan(&total); err != nil {
		return nil, 0, false, err
	}
	if total > ahead {
		total, more = ahead, true
	}
	// acl: filtered (ElementFilter)
	rows, err := s.pool.Query(ctx, `SELECT `+elemCols+`, COALESCE(NULLIF(e.titles->>$5, ''), e.titles->>e.original_lang, '')
		FROM elements e WHERE `+where+` AND `+fw+` ORDER BY `+order+` LIMIT $4 OFFSET $6`, acl.Planned(args)...)
	if err != nil {
		return nil, 0, false, err
	}
	list, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (FoundElement, error) {
		var f FoundElement
		e := &f.Element
		var imported *string
		err := r.Scan(&e.ID, &e.CategoryID, &e.Type, &e.Position, &e.OriginalLang, &e.Titles, &e.Tags, &e.CreatedAt, &e.UpdatedAt,
			&e.UpdatedBy, &e.DeletedAt, &e.ShortURL, &e.PreviewImage, &e.CreatedByID, &e.ShortOnly, &e.OwnerInstance, &e.Hidden, &e.Classification, &e.OwnRules, &e.updatedByID,
			&imported, &f.Title)
		if imported != nil { // as scanElement
			e.UpdatedBy, e.UpdatedByImported, e.updatedByID = *imported, true, nil
		}
		return f, err
	})
	if err != nil {
		return nil, 0, false, err
	}
	// category paths
	ids := make([]int64, 0, len(list))
	for _, f := range list {
		ids = append(ids, f.CategoryID)
	}
	paths, err := s.categoryPaths(ctx, ids, o.Lang)
	if err != nil {
		return nil, 0, false, err
	}
	for i := range list {
		list[i].CategoryPath = paths[list[i].CategoryID]
	}
	return list, total, more, nil
}
