package content

import (
	"context"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// SearchHit is an element found by the full text search.
type SearchHit struct {
	ElementID  int64    `json:"element_id"`
	CategoryID int64    `json:"category_id"`
	Lang       string   `json:"lang"`
	Type       string   `json:"type"`
	Title      string   `json:"title"`
	Snippet    string   `json:"snippet"` // HTML-escaped, matches wrapped in <mark>
	Tags       []string `json:"tags"`
	Rank       float32  `json:"rank"`
}

// CategoryHit is a category found by title or tag.
type CategoryHit struct {
	ID     int64             `json:"id"`
	Titles map[string]string `json:"titles"`
	Tags   []string          `json:"tags"`
}

// SearchResult is the result of Search.
type SearchResult struct {
	Elements   []SearchHit   `json:"elements"`
	Categories []CategoryHit `json:"categories"`
	// Engine that found the elements: postgres or the name of a search backend.
	Engine string `json:"engine"`
}

// buildTSQuery turns user input into a safe prefix tsquery: "foo ba" -> "foo:* & ba:*".
func buildTSQuery(q string) string {
	var terms []string
	for _, f := range strings.FieldsFunc(q, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsNumber(r) }) {
		if len(terms) >= 10 {
			break
		}
		terms = append(terms, strings.ToLower(f)+":*")
	}
	return strings.Join(terms, " & ")
}

// Search runs a full text search over all element languages plus category
// titles, filtered by tags and by the caller's view permission.
func (s *Service) Search(ctx context.Context, q string, tags []string, lang string, limit int) (*SearchResult, error) {
	return s.SearchIn(ctx, q, tags, lang, limit, nil)
}

// SearchIn is Search limited to the given categories (nil = everywhere).
// Scoped searches always use PostgreSQL.
func (s *Service) SearchIn(ctx context.Context, q string, tags []string, lang string, limit int, scope []int64) (*SearchResult, error) {
	if limit <= 0 || limit > 100 {
		limit = 30
	}
	tags, err := NormalizeTags(tags)
	if err != nil {
		return nil, err
	}
	tsq := buildTSQuery(q)
	if tsq == "" && len(tags) == 0 {
		return nil, apperr.BadRequest("enter a search term or a tag")
	}
	p := identity.From(ctx)
	res := &SearchResult{Elements: []SearchHit{}, Categories: []CategoryHit{}, Engine: "postgres"}
	var rows pgx.Rows
	if b := s.searchBackend(ctx); b != nil && strings.TrimSpace(q) != "" && scope == nil {
		if err := s.searchExternal(ctx, b, q, tags, lang, limit, res); err == nil {
			res.Engine = b.Name()
			return s.searchCategories(ctx, q, tags, res, nil)
		} else {
			s.log.Warn("external search failed, using PostgreSQL", "engine", b.Name(), "err", err)
			res.Elements = []SearchHit{}
		}
	}
	// only pages the caller may view (their own rights apply): otherwise
	// matches they may not see could fill the result window and hide the
	// ones they may see
	f, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	if !f.All && len(f.Cats) == 0 && len(f.Extra) == 0 {
		return s.searchCategories(ctx, q, tags, res, scope)
	}
	if tsq != "" {
		args := []any{tsq, tags, lang, scope}
		// acl: filtered (ElementFilter)
		rows, err = s.pool.Query(ctx, `SELECT d.element_id, d.category_id, d.lang, e.type, d.title,
				ts_headline('simple', left(d.body_text, 20000), q, 'StartSel=⟦, StopSel=⟧, MaxFragments=2, MaxWords=24, MinWords=8, FragmentDelimiter=" … "'),
				e.tags, ts_rank(d.tsv, q)
			FROM search_docs d JOIN elements e ON e.id = d.element_id, to_tsquery('simple', $1) q
			WHERE d.tsv @@ q AND e.deleted_at IS NULL AND NOT e.hidden AND (cardinality($2::text[]) = 0 OR e.tags @> $2)
				AND ($4::bigint[] IS NULL OR d.category_id = ANY($4))
				AND `+f.SQL("e", &args)+`
				AND ($4::bigint[] IS NOT NULL OR (e.classification < 3 AND NOT EXISTS (SELECT 1 FROM categories hc JOIN categories hx ON hx.id = d.category_id WHERE (hc.hidden OR hc.archived_at IS NOT NULL OR hc.classification >= 3) AND hx.path <@ hc.path))) -- hidden categories only when searched explicitly
			ORDER BY ts_rank(d.tsv, q) DESC, (d.lang = $3) DESC LIMIT 1000`, acl.Planned(args)...)
	} else {
		args := []any{tags, lang, scope}
		// acl: filtered (ElementFilter)
		rows, err = s.pool.Query(ctx, `SELECT d.element_id, d.category_id, d.lang, e.type, d.title, left(d.body_text, 200), e.tags, 1::real
			FROM search_docs d JOIN elements e ON e.id = d.element_id
			WHERE e.deleted_at IS NULL AND NOT e.hidden AND e.tags @> $1 AND ($3::bigint[] IS NULL OR d.category_id = ANY($3))
				AND `+f.SQL("e", &args)+`
				AND ($3::bigint[] IS NOT NULL OR (e.classification < 3 AND NOT EXISTS (SELECT 1 FROM categories hc JOIN categories hx ON hx.id = d.category_id WHERE (hc.hidden OR hc.archived_at IS NOT NULL OR hc.classification >= 3) AND hx.path <@ hc.path)))
			ORDER BY e.updated_at DESC, (d.lang = $2) DESC LIMIT 1000`, acl.Planned(args)...)
	}
	if err != nil {
		return nil, err
	}
	hits, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (SearchHit, error) {
		var h SearchHit
		return h, r.Scan(&h.ElementID, &h.CategoryID, &h.Lang, &h.Type, &h.Title, &h.Snippet, &h.Tags, &h.Rank)
	})
	if err != nil {
		return nil, err
	}
	best := map[int64]int{} // element -> index in res
	for _, h := range hits {
		if !f.Allows(h.ElementID, h.CategoryID) {
			continue
		}
		h.Snippet = strings.NewReplacer("⟦", "<mark>", "⟧", "</mark>").Replace(htmlEscape(h.Snippet))
		if i, ok := best[h.ElementID]; ok {
			if h.Lang == lang && res.Elements[i].Lang != lang {
				res.Elements[i] = h
			}
			continue
		}
		if len(res.Elements) >= limit {
			continue
		}
		best[h.ElementID] = len(res.Elements)
		res.Elements = append(res.Elements, h)
	}
	return s.searchCategories(ctx, q, tags, res, scope)
}

// searchCategories adds categories matching by title or tag.
func (s *Service) searchCategories(ctx context.Context, q string, tags []string, res *SearchResult, scope []int64) (*SearchResult, error) {
	// the snippets come from the text of the pages, which holds "@name" as
	// written: show the mentions as the reader may see them in the page
	snippets := make([]string, len(res.Elements))
	for i, h := range res.Elements {
		snippets[i] = h.Snippet
	}
	for i, sn := range s.MentionsHTML(ctx, snippets) {
		res.Elements[i].Snippet = sn
	}
	p := identity.From(ctx)
	// a backslash is the escape of LIKE: written twice, it stands for itself
	like := "%" + strings.ReplaceAll(strings.ReplaceAll(strings.ReplaceAll(strings.TrimSpace(q), "%", ""), "_", ""), `\`, `\\`) + "%"
	// titles::text ILIKE first: a quick look at the whole titles as text
	// leaves out most categories before each title is read on its own
	// (half the time with 100 000 categories). The text of JSON writes ",
	// \ and control characters with a backslash, so a term with these
	// skips the quick look.
	quick := strings.IndexFunc(like, func(r rune) bool { return r == '"' || r == '\\' || r < 0x20 }) < 0
	crow, err := s.pool.Query(ctx, `SELECT id, titles, tags FROM categories WHERE deleted_at IS NULL AND (
			($1 <> '%%' AND (NOT $4 OR titles::text ILIKE $1) AND EXISTS (SELECT 1 FROM jsonb_each_text(titles) t WHERE t.value ILIKE $1))
			OR (cardinality($2::text[]) > 0 AND tags @> $2)) AND ($3::bigint[] IS NULL OR id = ANY($3))
			AND ($3::bigint[] IS NOT NULL OR NOT EXISTS (SELECT 1 FROM categories hc WHERE (hc.hidden OR hc.archived_at IS NOT NULL OR hc.classification >= 3) AND categories.path <@ hc.path))
			ORDER BY nlevel(path), position LIMIT 200`, like, tags, scope, quick)
	if err != nil {
		return nil, err
	}
	chits, err := pgx.CollectRows(crow, func(r pgx.CollectableRow) (CategoryHit, error) {
		var c CategoryHit
		return c, r.Scan(&c.ID, &c.Titles, &c.Tags)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(chits))
	for i, c := range chits {
		ids[i] = c.ID
	}
	cperm, err := s.acl.PermsMap(ctx, p, ids)
	if err != nil {
		return nil, err
	}
	for _, c := range chits {
		if cperm[c.ID]&acl.View != 0 && len(res.Categories) < 20 {
			res.Categories = append(res.Categories, c)
		}
	}
	return res, nil
}

// TagCount is a tag with its usage count.
type TagCount struct {
	Tag   string `json:"tag"`
	Count int    `json:"count"`
}

// Tags lists tags (optionally by prefix) used in visible content.
func (s *Service) Tags(ctx context.Context, prefix string, limit int) ([]TagCount, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	// acl: checked below (ElementFilter for pages, category permissions for categories)
	rows, err := s.pool.Query(ctx, `SELECT t.tag, t.cat, t.el FROM (
			SELECT unnest(tags) AS tag, category_id AS cat, id AS el FROM elements WHERE deleted_at IS NULL AND NOT hidden
			UNION ALL SELECT unnest(tags), id, 0 FROM categories WHERE deleted_at IS NULL) t
		WHERE t.tag LIKE $1 || '%'`, strings.ToLower(strings.TrimSpace(prefix)))
	if err != nil {
		return nil, err
	}
	type tc struct {
		tag     string
		cat, el int64
	}
	all, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (tc, error) {
		var x tc
		return x, r.Scan(&x.tag, &x.cat, &x.el)
	})
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(all))
	for i, x := range all {
		ids[i] = x.cat
	}
	perms, err := s.acl.PermsMap(ctx, identity.From(ctx), ids)
	if err != nil {
		return nil, err
	}
	f, err := s.acl.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return nil, err
	}
	counts := map[string]int{}
	for _, x := range all {
		if (x.el == 0 && perms[x.cat]&acl.View != 0) || (x.el != 0 && f.Allows(x.el, x.cat)) {
			counts[x.tag]++
		}
	}
	out := make([]TagCount, 0, len(counts))
	for t, c := range counts {
		out = append(out, TagCount{t, c})
	}
	// sort by count desc, then name
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && (out[j].Count > out[j-1].Count || out[j].Count == out[j-1].Count && out[j].Tag < out[j-1].Tag); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

// ---------------------------------------------------------------- ACL management

// ACLView is the permission configuration of a category: its own rules and
// those that apply from above (the nearest category above with rules, when
// it has none of its own, and the managers above).
type ACLView struct {
	Own       []acl.Rule `json:"own"`
	Inherited []acl.Rule `json:"inherited"`
	// Users names the people the rules are for and who gave them, so a
	// manager sees whom a rule gives access (not only an id).
	Users map[int64]RuleUser `json:"users"`
}

// RuleUser is a person a rule is for.
type RuleUser struct {
	Handle      string `json:"handle"`
	DisplayName string `json:"display_name"`
}

// GetACL returns the rules of a category (requires manage).
func (s *Service) GetACL(ctx context.Context, id int64) (*ACLView, error) {
	if err := s.require(ctx, id, acl.Manage); err != nil {
		return nil, err
	}
	own, inh, err := s.acl.Rules(ctx, id)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for _, r := range append(append([]acl.Rule{}, own...), inh...) {
		if r.SubjectType == "user" && r.SubjectID != nil {
			ids = append(ids, *r.SubjectID)
		}
		if r.GrantedBy != nil {
			ids = append(ids, *r.GrantedBy)
		}
	}
	users := map[int64]RuleUser{}
	if len(ids) > 0 {
		rows, err := s.pool.Query(ctx, `SELECT id, username || '@' || provider, display_name FROM users WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		for rows.Next() {
			var uid int64
			var u RuleUser
			if err := rows.Scan(&uid, &u.Handle, &u.DisplayName); err != nil {
				return nil, err
			}
			users[uid] = u
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return &ACLView{Own: own, Inherited: inh, Users: users}, nil
}

// RuleInput adds or changes a rule.
type RuleInput struct {
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	// SubjectName names the user, group or role instead of SubjectID
	// (resolved by the route, see auth.ResolveSubject).
	SubjectName string   `json:"subject_name,omitempty"`
	Permissions acl.Perm `json:"permissions"`
	// Actions are named category permissions of plugins.
	Actions []string `json:"actions"`
	// Preset (reader, editor, manager) sets permissions and actions.
	Preset string `json:"preset"`
}

// PresetPerms returns the core bits and named actions of a preset.
func PresetPerms(name string) (acl.Perm, []string, bool) {
	switch name {
	case perm.Reader:
		return acl.View, perm.Preset(perm.Reader), true
	case perm.Editor:
		return acl.View | acl.Edit | acl.Create | acl.Delete, perm.Preset(perm.Editor), true
	case perm.Manager:
		return acl.All, perm.Preset(perm.Manager), true
	case perm.Guest:
		return acl.View, perm.Preset(perm.Guest), true
	}
	return 0, nil, false
}

// checkGrant validates permissions a caller wants to grant on a category.
// Who is neither administrator nor category administrator cannot grant
// more than they have themselves.
func (s *Service) checkGrant(ctx context.Context, categoryID int64, in *RuleInput) error {
	if in.Preset != "" {
		bits, acts, ok := PresetPerms(in.Preset)
		if !ok {
			return apperr.BadRequest("preset must be reader, editor, manager or guest")
		}
		in.Permissions, in.Actions = bits, acts
	}
	if in.Actions == nil {
		in.Actions = []string{}
	}
	if in.Permissions < 0 || in.Permissions > acl.All || (in.Permissions == 0 && len(in.Actions) == 0) {
		return apperr.BadRequest("permissions must be between 1 and %d", acl.All)
	}
	if err := perm.Validate(perm.Category, in.Actions); err != nil {
		return err
	}
	p := identity.From(ctx)
	if p.Admin() || perm.HasP(p, "core.categories.admin") {
		return nil
	}
	mine, _ := s.acl.Perms(ctx, p, categoryID)
	if in.Permissions&^mine != 0 {
		return apperr.BadRequest("you cannot grant permissions you do not have")
	}
	acts, _ := s.acl.Actions(ctx, p, categoryID)
	if in.Preset != "" {
		// a template gives the permissions of plugins in it that the
		// caller has (a new plugin permission does not block templates)
		in.Actions = slices.DeleteFunc(in.Actions, func(a string) bool { return !slices.Contains(acts, a) })
	}
	for _, a := range in.Actions {
		if !slices.Contains(acts, a) {
			return apperr.BadRequest("you cannot grant the permission %s, which you do not have", a)
		}
	}
	return nil
}

// SubjectUnavailable is the one answer for a person, group or role that does
// not exist and for one the caller may not see (ref: its id or the name
// given): the two must not be told apart, or anyone could probe for people
// outside their view through the API or the CLI.
func SubjectUnavailable(kind string, ref any) error {
	return apperr.BadRequest("%s %v does not exist or you may not choose it", kind, ref)
}

// subjectExists checks that person, group or role id (kind "user", "group"
// or "role") exists.
func (s *Service) subjectExists(ctx context.Context, kind string, id int64) error {
	table := map[string]string{"user": "users", "group": "groups", "role": "roles"}[kind]
	if table == "" {
		return apperr.BadRequest("subject_type must be user, group or role")
	}
	var ok bool
	// table comes from the map above, never from the request
	if err := s.pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM `+table+` WHERE id=$1)`, id).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return SubjectUnavailable(kind, id)
	}
	return nil
}

// subjectChoosable checks that a new rule may be for person, group or role
// id: one the caller may list (SetSubjectCheck) and that exists, with the
// same answer for both refusals. It runs after the checks of the caller's
// own permissions, so that someone without them hears that first. Changing
// an existing rule does not ask it again: whoever has a rule keeps it, also
// when the one who changes it cannot list them.
func (s *Service) subjectChoosable(ctx context.Context, at place, kind string, id int64) error {
	if r, ok := ctx.Value(requesterKey{}).(int64); ok && kind == "user" && r == id {
		return s.subjectExists(ctx, kind, id)
	}
	if kind == "group" {
		// a group of a category: only where its scope allows it
		if handled, err := s.categoryGroupUsable(ctx, at, id); handled {
			return err
		}
	}
	if s.subjectInView != nil && !s.subjectInView(ctx, kind, id) {
		return SubjectUnavailable(kind, id)
	}
	return s.subjectExists(ctx, kind, id)
}

type requesterKey struct{}

// ForRequester marks ctx for granting an access request: the person who
// asked (uid) may get the rule although the one who answers cannot list
// them – they made themselves known by asking. Nobody else is affected.
func ForRequester(ctx context.Context, uid int64) context.Context {
	return context.WithValue(ctx, requesterKey{}, uid)
}

// checkSubject checks whom a new rule of a category is for: a user, group
// or role the caller may choose (subjectChoosable), all signed-in people or
// guests (view only).
func (s *Service) checkSubject(ctx context.Context, at place, in *RuleInput) error {
	switch in.SubjectType {
	case "guest", "authenticated":
		in.SubjectID = nil
	case "user", "group", "role":
		if in.SubjectID == nil {
			return apperr.BadRequest("subject_id is required")
		}
		if err := s.subjectChoosable(ctx, at, in.SubjectType, *in.SubjectID); err != nil {
			return err
		}
	default:
		return apperr.BadRequest("subject_type must be user, group, role, guest or authenticated")
	}
	if in.SubjectType == "guest" && (in.Permissions&^acl.View != 0 || !perm.ForGuests(in.Actions)) {
		return apperr.BadRequest("guests can only be granted view and the permissions marked for guests")
	}
	return nil
}

// AddRule adds a permission rule to a category (requires manage). Users
// cannot grant more than they have themselves (except admins).
func (s *Service) AddRule(ctx context.Context, categoryID int64, in RuleInput) (*acl.Rule, error) {
	if err := s.require(ctx, categoryID, acl.Manage); err != nil {
		return nil, err
	}
	if err := s.checkGrant(ctx, categoryID, &in); err != nil {
		return nil, err
	}
	if err := s.checkSubject(ctx, place{cat: categoryID}, &in); err != nil {
		return nil, err
	}
	if err := checkSiteSubject(categoryID, in.SubjectType); err != nil {
		return nil, err
	}
	// the first rule of a category replaces the inherited ones: whoever adds
	// it keeps managing it only through a manager above or a rule of their own
	r := &acl.Rule{CategoryID: categoryID, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
	err := s.pool.QueryRow(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions, actions, created_by)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, categoryID, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy).Scan(&r.ID)
	if err != nil {
		return nil, err
	}
	_ = auditLog(ctx, s, "acl.add", "category", categoryID, nil, r)
	s.aclChanged(ctx)
	return r, nil
}

// UpdateRule changes the permissions of a rule (requires manage).
func (s *Service) UpdateRule(ctx context.Context, ruleID int64, in RuleInput) (*acl.Rule, error) {
	var r acl.Rule
	err := s.pool.QueryRow(ctx, `SELECT id, category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM acl_rules WHERE id=$1`, ruleID).
		Scan(&r.ID, &r.CategoryID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone)
	if err != nil {
		return nil, apperr.NotFound("rule")
	}
	if err := s.require(ctx, r.CategoryID, acl.Manage); err != nil {
		return nil, err
	}
	if err := s.checkGrant(ctx, r.CategoryID, &in); err != nil {
		return nil, err
	}
	if r.SubjectType == "guest" && (in.Permissions&^acl.View != 0 || !perm.ForGuests(in.Actions)) {
		return nil, apperr.BadRequest("guests can only be granted view and the permissions marked for guests")
	}
	before := r
	// whoever changes a rule gives it from now on (and limits it)
	r.Permissions, r.Actions, r.GrantedBy, r.GrantorGone = in.Permissions, in.Actions, grantor(ctx), false
	if _, err := s.pool.Exec(ctx, `UPDATE acl_rules SET permissions=$2, actions=$3, created_by=$4, grantor_gone=false WHERE id=$1`, r.ID, r.Permissions, r.Actions, r.GrantedBy); err != nil {
		return nil, err
	}
	_ = auditLog(ctx, s, "acl.update", "category", r.CategoryID, before, r)
	s.aclChanged(ctx)
	return &r, nil
}

// DeleteRule removes a rule (requires manage on its category).
func (s *Service) DeleteRule(ctx context.Context, ruleID int64) error {
	var r acl.Rule
	err := s.pool.QueryRow(ctx, `SELECT id, category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM acl_rules WHERE id=$1`, ruleID).
		Scan(&r.ID, &r.CategoryID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone)
	if err != nil {
		return apperr.NotFound("rule")
	}
	if err := s.require(ctx, r.CategoryID, acl.Manage); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM acl_rules WHERE id=$1`, ruleID); err != nil {
		return err
	}
	_ = auditLog(ctx, s, "acl.delete", "category", r.CategoryID, r, nil)
	s.aclChanged(ctx)
	return nil
}

// AdoptRules copies the rules that apply to a category from above into its
// own rules (requires manage; only while it has none), so that a manager can
// restrict them there. The copies keep their grantors: nothing changes until
// one of them is changed or removed.
func (s *Service) AdoptRules(ctx context.Context, id int64) (*ACLView, error) {
	if err := s.require(ctx, id, acl.Manage); err != nil {
		return nil, err
	}
	own, inh, err := s.acl.Rules(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(own) > 0 {
		return nil, apperr.BadRequest("the category has rules of its own already")
	}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		adopted, err := s.adoptTx(ctx, tx, id, inh)
		if err != nil {
			return err
		}
		if !adopted {
			return apperr.BadRequest("the category has rules of its own already")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return s.GetACL(ctx, id)
}

// adoptTx copies the rules that apply on category id from above (inh, from
// acl.Service.Rules) to the category itself, under a row lock of the
// category, unless it has rules of its own already (adopted is false then).
func (s *Service) adoptTx(ctx context.Context, tx pgx.Tx, id int64, inh []acl.Rule) (adopted bool, err error) {
	// acl: internal – row lock of the category after the permission check of the caller
	if _, err := tx.Exec(ctx, `SELECT 1 FROM categories WHERE id=$1 FOR UPDATE`, id); err != nil {
		return false, err
	}
	var n int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM acl_rules WHERE category_id=$1`, id).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	// the rules of the nearest category above with rules; those of the
	// category Website always apply and are never copied
	src := int64(-1)
	for _, r := range inh {
		if r.CategoryID != SiteCategory {
			src = r.CategoryID
			break
		}
	}
	for _, r := range inh {
		if r.CategoryID != src {
			continue // a manager above or the Website: keeps everything here anyway
		}
		if _, err := tx.Exec(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone)
			VALUES ($1,$2,$3,$4,$5,$6,$7)`, id, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy, r.GrantorGone); err != nil {
			return false, err
		}
	}
	return true, audit.Log(ctx, tx, "acl.adopt", "category", id, nil, map[string]any{"rules": len(inh)})
}

// GrantAccess answers a request for access with a rule for one user (preset
// reader or editor), with the part core.categories.members. A category
// without rules of its own takes over the rules from above first, in the same
// transaction: its first rule would replace them and cut everybody else off.
func (s *Service) GrantAccess(ctx context.Context, categoryID, userID int64, preset string) (*acl.Rule, error) {
	if err := s.requirePart(ctx, categoryID, "core.categories.members"); err != nil {
		return nil, err
	}
	if preset != "reader" && preset != "editor" {
		return nil, apperr.BadRequest("preset must be reader or editor")
	}
	in := RuleInput{SubjectType: "user", SubjectID: &userID, Preset: preset}
	if err := s.checkGrant(ctx, categoryID, &in); err != nil {
		return nil, err
	}
	if err := s.checkSubject(ctx, place{cat: categoryID}, &in); err != nil {
		return nil, err
	}
	if err := checkSiteSubject(categoryID, in.SubjectType); err != nil {
		return nil, err
	}
	_, inh, err := s.acl.Rules(ctx, categoryID)
	if err != nil {
		return nil, err
	}
	r := &acl.Rule{CategoryID: categoryID, SubjectType: in.SubjectType, SubjectID: in.SubjectID, Permissions: in.Permissions, Actions: in.Actions, GrantedBy: grantor(ctx)}
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := s.adoptTx(ctx, tx, categoryID, inh); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO acl_rules(category_id, subject_type, subject_id, permissions, actions, created_by)
			VALUES ($1,$2,$3,$4,$5,$6) RETURNING id`, categoryID, r.SubjectType, r.SubjectID, r.Permissions, r.Actions, r.GrantedBy).Scan(&r.ID); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "acl.add", "category", categoryID, nil, r)
	})
	if err != nil {
		return nil, err
	}
	s.aclChanged(ctx)
	return r, nil
}

// RecentItem is a recently changed element.
type RecentItem struct {
	ID         int64             `json:"id"`
	CategoryID int64             `json:"category_id"`
	Titles     map[string]string `json:"titles"`
	UpdatedAt  time.Time         `json:"updated_at"`
}

// Recent lists recently changed elements the caller can see (optionally
// within the subtree of category).
func (s *Service) Recent(ctx context.Context, category int64, limit int) ([]RecentItem, error) {
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	f, err := s.acl.ElementFilter(ctx, identity.From(ctx), acl.View)
	if err != nil {
		return nil, err
	}
	args := []any{category, limit}
	// acl: filtered (ElementFilter)
	rows, err := s.pool.Query(ctx, `SELECT e.id, e.category_id, e.titles, e.updated_at FROM elements e JOIN categories c ON c.id=e.category_id
		WHERE e.deleted_at IS NULL AND NOT e.hidden AND c.deleted_at IS NULL
		AND ($1::bigint = 0 OR c.path <@ (SELECT path FROM categories WHERE id=$1::bigint))
		AND `+f.SQL("e", &args)+`
		ORDER BY e.updated_at DESC LIMIT $2`, acl.Planned(args)...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (RecentItem, error) {
		var x RecentItem
		return x, r.Scan(&x.ID, &x.CategoryID, &x.Titles, &x.UpdatedAt)
	})
	if out == nil {
		out = []RecentItem{}
	}
	return out, err
}

// RecentlyEditedByMe lists the elements the caller edited last (newest own
// revision first) that the caller can still see.
func (s *Service) RecentlyEditedByMe(ctx context.Context, limit int) ([]RecentItem, error) {
	p := identity.From(ctx)
	if p == nil || p.UserID <= 0 {
		return nil, apperr.ErrUnauthorized
	}
	if limit <= 0 || limit > 100 {
		limit = 10
	}
	f, err := s.acl.ElementFilter(ctx, p, acl.View)
	if err != nil {
		return nil, err
	}
	// The person's revisions newest first, through the index on
	// (created_by, created_at), in batches: a person who imported or
	// edited millions of revisions is not read in full (load test of large
	// wikis, 24.12.2026). Each page counts once, at its newest own
	// revision; pages the person may no longer see or that are deleted are
	// skipped, so the result is the same as reading everything.
	const batch = 1000
	out := []RecentItem{}
	seen := map[int64]bool{}
	var curAt time.Time
	var curID int64
	for first := true; len(out) < limit; first = false {
		rows, err := s.pool.Query(ctx, `SELECT id, element_id, created_at FROM element_revisions
			WHERE created_by = $1 AND ($2 OR created_at < $3 OR (created_at = $3 AND id < $4))
			ORDER BY created_at DESC, id DESC LIMIT $5`, p.UserID, first, curAt, curID, batch)
		if err != nil {
			return nil, err
		}
		type rev struct {
			id, element int64
			at          time.Time
		}
		revs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (rev, error) {
			var x rev
			return x, r.Scan(&x.id, &x.element, &x.at)
		})
		if err != nil {
			return nil, err
		}
		if len(revs) == 0 {
			break
		}
		curAt, curID = revs[len(revs)-1].at, revs[len(revs)-1].id
		var ids []int64
		at := map[int64]time.Time{}
		for _, r := range revs {
			if !seen[r.element] {
				seen[r.element] = true
				ids = append(ids, r.element)
				at[r.element] = r.at
			}
		}
		if len(ids) > 0 {
			args := []any{ids}
			// acl: filtered (ElementFilter)
			rows, err := s.pool.Query(ctx, `SELECT e.id, e.category_id, e.titles FROM elements e JOIN categories c ON c.id = e.category_id
				WHERE e.id = ANY($1) AND e.deleted_at IS NULL AND c.deleted_at IS NULL AND `+f.SQL("e", &args), args...)
			if err != nil {
				return nil, err
			}
			found, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (RecentItem, error) {
				var x RecentItem
				return x, r.Scan(&x.ID, &x.CategoryID, &x.Titles)
			})
			if err != nil {
				return nil, err
			}
			byID := map[int64]RecentItem{}
			for _, x := range found {
				x.UpdatedAt = at[x.ID]
				byID[x.ID] = x
			}
			for _, id := range ids { // in the order of the revisions
				if x, ok := byID[id]; ok && len(out) < limit {
					out = append(out, x)
				}
			}
		}
		if len(revs) < batch {
			break
		}
	}
	return out, nil
}

// searchExternal queries a search backend and applies tags, trash and
// permissions like the PostgreSQL search.
func (s *Service) searchExternal(ctx context.Context, b SearchBackend, q string, tags []string, lang string, limit int, res *SearchResult) error {
	p := identity.From(ctx)
	best := map[int64]int{}
	const page = 100
	for off := 0; off < 5*page && len(res.Elements) < limit; off += page {
		hits, err := b.Search(ctx, SearchQuery{Q: q, Tags: tags, Lang: lang, Limit: page, Offset: off, Viewers: acl.Tokens(p)})
		if err != nil {
			return err
		}
		if len(hits) == 0 {
			break
		}
		ids := make([]int64, 0, len(hits))
		for _, h := range hits {
			ids = append(ids, h.ElementID)
		}
		// acl: checked below (ElementFilter for every hit; the index stores viewers per element)
		rows, err := s.pool.Query(ctx, `SELECT e.id, e.category_id, e.type, e.tags FROM elements e JOIN categories c ON c.id=e.category_id
			WHERE e.id = ANY($1) AND e.deleted_at IS NULL AND NOT e.hidden AND e.classification < 3 AND c.deleted_at IS NULL AND (cardinality($2::text[]) = 0 OR e.tags @> $2)
				AND NOT EXISTS (SELECT 1 FROM categories hc WHERE (hc.hidden OR hc.archived_at IS NOT NULL OR hc.classification >= 3) AND c.path <@ hc.path)`, ids, tags)
		if err != nil {
			return err
		}
		type info struct {
			cat  int64
			typ  string
			tags []string
		}
		known := map[int64]info{}
		for rows.Next() {
			var id int64
			var in info
			if err := rows.Scan(&id, &in.cat, &in.typ, &in.tags); err != nil {
				rows.Close()
				return err
			}
			known[id] = in
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		f, err := s.acl.ElementFilter(ctx, p, acl.View)
		if err != nil {
			return err
		}
		mark := strings.NewReplacer("\x01", "<mark>", "\x02", "</mark>")
		strip := strings.NewReplacer("\x01", "", "\x02", "")
		for _, h := range hits {
			in, ok := known[h.ElementID]
			if !ok || !f.Allows(h.ElementID, in.cat) {
				continue
			}
			hit := SearchHit{ElementID: h.ElementID, CategoryID: in.cat, Lang: h.Lang, Type: in.typ, Title: strip.Replace(h.Title),
				Snippet: mark.Replace(htmlEscape(h.Snippet)), Tags: in.tags, Rank: float32(h.Score)}
			if i, ok := best[h.ElementID]; ok {
				if h.Lang == lang && res.Elements[i].Lang != lang {
					res.Elements[i] = hit
				}
				continue
			}
			if len(res.Elements) >= limit {
				continue
			}
			best[h.ElementID] = len(res.Elements)
			res.Elements = append(res.Elements, hit)
		}
		if len(hits) < page {
			break
		}
	}
	return nil
}
