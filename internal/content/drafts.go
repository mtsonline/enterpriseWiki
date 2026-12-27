package content

// Drafts, scheduled publication and templates.
//
// A draft holds unpublished changes of one language of an element, or a new
// element that does not exist yet. Readers always see the published
// revisions; a draft is visible to its author and to everybody who may edit
// in the category (so it can be worked on together). Publishing turns the
// draft into a revision (or a new element) – immediately or at a set time.

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// Draft is an unpublished state of an element.
type Draft struct {
	ID         int64           `json:"id"`
	ElementID  *int64          `json:"element_id"` // nil: a new element
	CategoryID int64           `json:"category_id"`
	Type       string          `json:"type"`
	Lang       string          `json:"lang"`
	Title      string          `json:"title"`
	Body       json.RawMessage `json:"body,omitempty"`
	// Tags replace the tags of the element on publishing (null: keep them).
	Tags      []string        `json:"tags"`
	Comment   string          `json:"comment"`
	BaseRev   int             `json:"base_rev"`
	CreatedBy string          `json:"created_by"`
	UpdatedBy string          `json:"updated_by"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	PublishAt *time.Time      `json:"publish_at"`
	Options   json.RawMessage `json:"publish_options"`
	// Fields of plugins (e.g. properties) to store on publishing.
	Fields map[string]json.RawMessage `json:"fields"`
	// Via: a new element on behalf of this instance (see ElementInput.Via).
	Via *int64 `json:"via,omitempty"`
	// UpdatedByID is who changed it last (else who created it), only for
	// readers who may open the person (menu on the name).
	UpdatedByID *int64 `json:"updated_by_id,omitempty"`
	createdBy   *int64
	publishBy   *int64
	updatedBy   *int64
}

const draftCols = `d.id, d.element_id, d.category_id, d.type, d.lang, d.title, d.body, d.tags, d.comment, d.base_rev,
	COALESCE((SELECT u.display_name FROM users u WHERE u.id = d.created_by), ''), COALESCE((SELECT u.display_name FROM users u WHERE u.id = d.updated_by), ''),
	d.created_at, d.updated_at, d.publish_at, d.publish_options, d.fields, d.created_by, d.publish_by, d.via, d.updated_by`

func scanDraft(r pgx.CollectableRow) (Draft, error) {
	var d Draft
	err := r.Scan(&d.ID, &d.ElementID, &d.CategoryID, &d.Type, &d.Lang, &d.Title, &d.Body, &d.Tags, &d.Comment, &d.BaseRev,
		&d.CreatedBy, &d.UpdatedBy, &d.CreatedAt, &d.UpdatedAt, &d.PublishAt, &d.Options, &d.Fields, &d.createdBy, &d.publishBy, &d.Via, &d.updatedBy)
	return d, err
}

// DraftInput saves a draft.
type DraftInput struct {
	ElementID  *int64          `json:"element_id"`  // changes of an existing element
	CategoryID int64           `json:"category_id"` // new element: its category
	Type       string          `json:"type"`        // new element: its type
	Lang       string          `json:"lang"`
	Title      string          `json:"title"`
	Body       json.RawMessage `json:"body"`
	// Tags of the element; null or missing keeps them, [] removes all.
	Tags    []string `json:"tags"`
	Comment string   `json:"comment"`
	BaseRev int      `json:"base_rev"`
	// Fields of plugins (e.g. properties); null or missing keeps them.
	Fields map[string]json.RawMessage `json:"fields"`
	// Via: a new element on behalf of an instance (see ElementInput.Via).
	Via int64 `json:"via,omitempty"`
}

// canSeeDraft: the author, or edit permission in the category (for a new
// element on behalf of an instance: its contributors see their own, its
// editors all).
func (s *Service) canSeeDraft(ctx context.Context, d *Draft) bool {
	return s.canSeeDraftOf(ctx, d, nil)
}

// canSeeDraftOf is canSeeDraft with the elements of the drafts loaded
// before (elems; nil: load the element).
func (s *Service) canSeeDraftOf(ctx context.Context, d *Draft, elems map[int64]*Element) bool {
	p := identity.From(ctx)
	if p == nil {
		return false
	}
	if d.Via != nil {
		if inst, err := s.Instance(ctx, *d.Via); err == nil {
			// a new post through an instance: its writer (write), or who may
			// change all of them (edit)
			if d.createdBy != nil && *d.createdBy == p.ID() && s.acl.CanInstance(ctx, p, inst, instanceKey(inst.Type, "write")) {
				return true
			}
			if s.acl.CanInstance(ctx, p, inst, instanceKey(inst.Type, "edit")) {
				return true
			}
		}
	}
	if d.ElementID != nil {
		// a draft of an existing element: its own rights apply (also for
		// the author); instance permissions as for the element itself
		e := elems[*d.ElementID]
		if elems == nil {
			var err error
			if e, err = s.loadElement(ctx, s.pool, *d.ElementID, false); err != nil {
				return false
			}
		}
		return e != nil && s.elementPerms(ctx, e)&acl.Edit != 0
	}
	if d.createdBy != nil && *d.createdBy == p.ID() && (s.acl.Can(ctx, p, d.CategoryID, acl.Create) || s.acl.Can(ctx, p, d.CategoryID, acl.Edit)) {
		return true
	}
	return s.acl.Can(ctx, p, d.CategoryID, acl.Edit)
}

// SaveDraft creates or updates a draft (one per element and language;
// new elements: in.ID via UpdateDraft).
func (s *Service) SaveDraft(ctx context.Context, id int64, in DraftInput) (*Draft, error) {
	p := identity.From(ctx)
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	if id != 0 {
		d, err := s.GetDraft(ctx, id)
		if err != nil {
			return nil, err
		}
		in.ElementID, in.CategoryID, in.Type = d.ElementID, d.CategoryID, d.Type
		in.Via = 0
		if d.Via != nil {
			in.Via = *d.Via
		}
		if in.Lang == "" {
			in.Lang = d.Lang
		}
	}
	if in.ElementID != nil {
		e, err := s.loadElement(ctx, s.pool, *in.ElementID, false)
		if err != nil {
			return nil, err
		}
		if err := s.requireElement(ctx, e, acl.Edit); err != nil {
			return nil, err
		}
		in.CategoryID, in.Type, in.Via = e.CategoryID, e.Type, 0
		if in.Lang == "" {
			in.Lang = e.OriginalLang
		}
	} else {
		if in.Via != 0 {
			if _, err := s.requireVia(ctx, in.Via, in.CategoryID, in.Type); err != nil {
				return nil, err
			}
			ctx = withVia(ctx, in.Via)
		} else if err := s.require(ctx, in.CategoryID, acl.Create); err != nil {
			return nil, err
		}
		if err := s.guardCreate(ctx, in.Type, in.CategoryID); err != nil {
			return nil, err
		}
		if in.Lang == "" {
			in.Lang = s.DefaultLanguage()
		}
	}
	if !s.validLang(in.Lang) {
		return nil, apperr.BadRequest("language %q is not enabled", in.Lang)
	}
	t := s.Type(in.Type)
	if t == nil {
		return nil, apperr.BadRequest("unknown or disabled element type %q", in.Type)
	}
	if len(in.Body) == 0 {
		in.Body = t.EmptyBody()
	}
	body, err := t.Normalize(in.Body)
	if err != nil {
		return nil, apperr.BadRequest("invalid body: %v", err)
	}
	var eid int64
	if in.ElementID != nil {
		eid = *in.ElementID
	}
	checked, err := s.checkFields(ctx, eid, in.CategoryID, in.Type, in.Fields, false)
	if err != nil {
		return nil, err
	}
	var tags []string // nil (NULL): keep the tags of the element
	if in.Tags != nil {
		if tags, err = NormalizeTags(in.Tags); err != nil {
			return nil, err
		}
	}
	uid := nullID(ctx)
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := endForeignSchedule(ctx, tx, id, in.ElementID, in.Lang, uid); err != nil {
			return err
		}
		return writeDraft(ctx, tx, &id, in, body, tags, uid, draftFields(in.Fields, checked))
	})
	if err != nil {
		return nil, err
	}
	_ = audit.Log(ctx, s.pool, "draft.save", "draft", id, nil, map[string]any{"element_id": in.ElementID, "category_id": in.CategoryID, "lang": in.Lang, "title": in.Title})
	return s.GetDraft(ctx, id)
}

// endForeignSchedule ends the scheduled publication of the draft (id, or
// the draft of element and lang) in tx if someone other than uid scheduled
// it. A scheduled publication runs as the person who scheduled it; were a
// change by someone else published with that person's rights, it could do
// what only that person may, such as steps of a workflow that then run
// with their rights (security review U3). The draft row stays locked until
// tx ends, so scheduling and saving do not overlap.
func endForeignSchedule(ctx context.Context, tx pgx.Tx, id int64, element *int64, lang string, uid *int64) error {
	where, args := `id=$1`, []any{id}
	switch {
	case id != 0:
	case element != nil:
		where, args = `element_id=$1 AND lang=$2`, []any{*element, lang}
	default:
		return nil // a new draft has no schedule
	}
	var did int64
	var by *int64
	var at *time.Time
	err := tx.QueryRow(ctx, `SELECT id, publish_by, publish_at FROM element_drafts WHERE `+where+` FOR UPDATE`, args...).Scan(&did, &by, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil || at == nil || (by != nil && uid != nil && *by == *uid) {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE element_drafts SET publish_at=NULL, publish_by=NULL WHERE id=$1`, did); err != nil {
		return err
	}
	return audit.Log(ctx, tx, "draft.schedule_ended", "draft", did, map[string]any{"at": at, "by": by}, map[string]any{"reason": "changed by another person"})
}

// writeDraft stores the draft in tx (*id 0: by element and language, or a
// new one; *id is set).
func writeDraft(ctx context.Context, tx pgx.Tx, id *int64, in DraftInput, body json.RawMessage, tags []string, uid *int64, fields []byte) error {
	var err error
	switch {
	case *id != 0:
		_, err = tx.Exec(ctx, `UPDATE element_drafts SET title=$2, body=$3, tags=$4, comment=$5, base_rev=GREATEST(base_rev, $6), lang=$7, updated_by=$8, updated_at=now(),
			fields = CASE WHEN $9::jsonb IS NULL THEN fields ELSE fields || $9::jsonb END WHERE id=$1`,
			*id, in.Title, body, tags, in.Comment, in.BaseRev, in.Lang, uid, fields)
	case in.ElementID != nil:
		err = tx.QueryRow(ctx, `INSERT INTO element_drafts(element_id, category_id, type, lang, title, body, tags, comment, base_rev, created_by, updated_by, fields)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$10,COALESCE($11::jsonb, '{}'))
			ON CONFLICT (element_id, lang) WHERE element_id IS NOT NULL DO UPDATE SET title=EXCLUDED.title, body=EXCLUDED.body, tags=EXCLUDED.tags,
				comment=EXCLUDED.comment, updated_by=EXCLUDED.updated_by, updated_at=now(),
				fields = CASE WHEN $11::jsonb IS NULL THEN element_drafts.fields ELSE element_drafts.fields || $11::jsonb END
			RETURNING id`, *in.ElementID, in.CategoryID, in.Type, in.Lang, in.Title, body, tags, in.Comment, in.BaseRev, uid, fields).Scan(id)
	default:
		var via *int64
		if in.Via != 0 {
			via = &in.Via
		}
		err = tx.QueryRow(ctx, `INSERT INTO element_drafts(category_id, type, lang, title, body, tags, comment, created_by, updated_by, fields, via)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$8,COALESCE($9::jsonb, '{}'),$10) RETURNING id`, in.CategoryID, in.Type, in.Lang, in.Title, body, tags, in.Comment, uid, fields, via).Scan(id)
	}
	return err
}

// GetDraft returns a draft the caller may see.
func (s *Service) GetDraft(ctx context.Context, id int64) (*Draft, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM element_drafts d WHERE d.id=$1`, id)
	if err != nil {
		return nil, err
	}
	d, err := pgx.CollectExactlyOneRow(rows, scanDraft)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("draft")
	}
	if err != nil {
		return nil, err
	}
	if !s.canSeeDraft(ctx, &d) {
		return nil, apperr.NotFound("draft")
	}
	one := []Draft{d}
	if err := s.draftPeople(ctx, one); err != nil {
		return nil, err
	}
	return &one[0], nil
}

// draftPeople sets the id of who is named on drafts (who changed them
// last, else who created them) for readers who may open the person.
func (s *Service) draftPeople(ctx context.Context, list []Draft) error {
	who := func(d *Draft) *int64 {
		if d.updatedBy != nil {
			return d.updatedBy
		}
		return d.createdBy
	}
	var ids []int64
	for i := range list {
		if w := who(&list[i]); w != nil {
			ids = append(ids, *w)
		}
	}
	refs, err := s.PeopleRefs(ctx, ids)
	if err != nil {
		return err
	}
	for i := range list {
		if w := who(&list[i]); w != nil {
			list[i].UpdatedByID = refs[*w].ID
		}
	}
	return nil
}

// Drafts lists the drafts of a category (new elements and changes) or of
// an element that the caller may see; bodies are left out.
func (s *Service) Drafts(ctx context.Context, categoryID, elementID int64) ([]Draft, error) {
	if identity.From(ctx) == nil {
		return []Draft{}, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM element_drafts d
		WHERE ($1::bigint = 0 OR d.category_id = $1::bigint) AND ($2::bigint = 0 OR d.element_id = $2::bigint) AND ($1::bigint <> 0 OR $2::bigint <> 0 OR d.created_by = $3 OR d.updated_by = $3)
		ORDER BY d.updated_at DESC LIMIT 200`, categoryID, elementID, identity.From(ctx).ID())
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, scanDraft)
	if err != nil {
		return nil, err
	}
	ids := []int64{}
	for _, d := range all {
		if d.ElementID != nil {
			ids = append(ids, *d.ElementID)
		}
	}
	elems, err := s.loadElements(ctx, ids)
	if err != nil {
		return nil, err
	}
	out := []Draft{}
	for i := range all {
		if s.canSeeDraftOf(ctx, &all[i], elems) {
			all[i].Body = nil
			out = append(out, all[i])
		}
	}
	return out, s.draftPeople(ctx, out)
}

// DeleteDraft discards a draft.
func (s *Service) DeleteDraft(ctx context.Context, id int64) error {
	d, err := s.GetDraft(ctx, id)
	if err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM element_drafts WHERE id=$1`, id); err != nil {
		return err
	}
	_ = audit.Log(ctx, s.pool, "draft.delete", "draft", id, map[string]any{"element_id": d.ElementID, "title": d.Title}, nil)
	return nil
}

// PublishInput publishes a draft.
type PublishInput struct {
	// CategoryID is the target category of a new element (default: the
	// category of the draft); the caller needs create permission there.
	CategoryID int64 `json:"category_id"`
	// At schedules the publication (nil or past: now).
	At *time.Time `json:"at"`
	// Notify tells the watchers (default true).
	Notify *bool `json:"notify"`
	// Options are passed to publish options of plugins (e.g. news carousels).
	Options map[string]json.RawMessage `json:"options"`
	// Rules and InstanceRules are the first rules of a new element (see
	// ElementInput); kept with a scheduled publication.
	Rules         []ElementRuleInput  `json:"rules,omitempty"`
	InstanceRules []InstanceRuleInput `json:"instance_rules,omitempty"`
	// PolicyDecision answers the content policies (policies.go); a
	// scheduled publication never accepts warnings (nobody is there).
	PolicyDecision
}

// PublishResult is the result of publishing.
type PublishResult struct {
	Element   *ElementView `json:"element,omitempty"`
	Scheduled *time.Time   `json:"scheduled,omitempty"`
}

// PublishOption is an extension of the publish dialog by a plugin (e.g.
// "show as news"). Apply runs after the element was published.
type PublishOption interface {
	ID() string
	Apply(ctx context.Context, svc *Service, el *ElementView, value json.RawMessage) error
}

// PublishChoiceSource knows the publish options of extensions (SDK
// plugins): CheckChoice reports whether key is one, and checks and
// normalises its value.
type PublishChoiceSource interface {
	CheckChoice(key string, value json.RawMessage) (known bool, norm json.RawMessage, err error)
}

// SetPublishChoiceSource sets the source of publish options of extensions.
func (s *Service) SetPublishChoiceSource(src PublishChoiceSource) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.publishChoices = src
}

// publishChoices are the chosen publish options of extensions of one
// publication, taken once by the transaction of the publication (the
// events core.element.published).
type publishChoices struct {
	mu    sync.Mutex
	taken bool
	m     map[string]json.RawMessage
}

type publishChoicesKey struct{}

// TakePublishChoices returns the publish options of extensions chosen for
// the publication running with ctx, once (nil afterwards or without one).
func TakePublishChoices(ctx context.Context) map[string]json.RawMessage {
	c, _ := ctx.Value(publishChoicesKey{}).(*publishChoices)
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.taken {
		return nil
	}
	c.taken = true
	return c.m
}

// checkChoices checks the options of extensions in opts and normalises
// their values in place; options of core plugins and unknown keys stay.
func (s *Service) checkChoices(opts map[string]json.RawMessage) error {
	s.mu.Lock()
	src := s.publishChoices
	s.mu.Unlock()
	if src == nil {
		return nil
	}
	for key, v := range opts {
		known, norm, err := src.CheckChoice(key, v)
		if err != nil {
			return err
		}
		if known {
			opts[key] = norm
		}
	}
	return nil
}

// extensionChoices picks the options of extensions out of opts (null
// values are not chosen).
func (s *Service) extensionChoices(opts map[string]json.RawMessage) map[string]json.RawMessage {
	s.mu.Lock()
	src := s.publishChoices
	s.mu.Unlock()
	out := map[string]json.RawMessage{}
	if src == nil {
		return out
	}
	for key, v := range opts {
		if string(v) == "null" {
			continue
		}
		if known, norm, err := src.CheckChoice(key, v); known && err == nil {
			out[key] = norm
		}
	}
	return out
}

// RegisterPublishOption adds a publish option of a plugin.
func (s *Service) RegisterPublishOption(pluginID string, o PublishOption) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.publishOptions == nil {
		s.publishOptions = map[string]publishOption{}
	}
	s.publishOptions[o.ID()] = publishOption{pluginID, o}
}

type publishOption struct {
	plugin string
	opt    PublishOption
}

// PublishDraft publishes a draft now or schedules it.
func (s *Service) PublishDraft(ctx context.Context, id int64, in PublishInput) (*PublishResult, error) {
	d, err := s.GetDraft(ctx, id)
	if err != nil {
		return nil, err
	}
	target := d.CategoryID
	if d.ElementID == nil && in.CategoryID != 0 {
		target = in.CategoryID
	}
	switch {
	case d.ElementID != nil:
		e, err := s.loadElement(ctx, s.pool, *d.ElementID, false)
		if err != nil {
			return nil, err
		}
		if err := s.requireElement(ctx, e, acl.Edit); err != nil {
			return nil, err
		}
	case d.Via != nil:
		if _, err := s.requireVia(ctx, *d.Via, target, d.Type); err != nil {
			return nil, err
		}
	default:
		if err := s.require(ctx, target, acl.Create); err != nil {
			return nil, err
		}
	}
	if len(in.Rules)+len(in.InstanceRules) > 0 {
		// first rules belong to a new element; checked now, so a scheduled
		// publication does not fail later because of them (and again when
		// it creates the element)
		if d.ElementID != nil {
			return nil, apperr.BadRequest("first rules are only for a new element: change the rights of the page instead")
		}
		if _, err := s.checkFirstRules(ctx, target, d.Type, in.Rules, in.InstanceRules); err != nil {
			return nil, err
		}
	}
	// the options of extensions are checked now, also for a later publication
	if err := s.checkChoices(in.Options); err != nil {
		return nil, err
	}
	if in.At != nil && in.At.After(time.Now().Add(30*time.Second)) {
		opts, _ := json.Marshal(in)
		if _, err := s.pool.Exec(ctx, `UPDATE element_drafts SET publish_at=$2, publish_by=$3, publish_options=$4, category_id=CASE WHEN element_id IS NULL THEN $5 ELSE category_id END WHERE id=$1`,
			id, *in.At, nullID(ctx), opts, target); err != nil {
			return nil, err
		}
		_ = audit.Log(ctx, s.pool, "draft.schedule", "draft", id, nil, map[string]any{"at": in.At, "category_id": target, "title": d.Title})
		return &PublishResult{Scheduled: in.At}, nil
	}
	return s.publish(ctx, d, target, in)
}

// Unschedule cancels a scheduled publication.
func (s *Service) Unschedule(ctx context.Context, id int64) error {
	if _, err := s.GetDraft(ctx, id); err != nil {
		return err
	}
	// the cancelled publication and its audit entry together
	return db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		var at *time.Time
		if err := tx.QueryRow(ctx, `UPDATE element_drafts d SET publish_at=NULL, publish_by=NULL FROM element_drafts o
			WHERE d.id=$1 AND o.id=d.id RETURNING o.publish_at`, id).Scan(&at); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "draft.unschedule", "draft", id, map[string]any{"publish_at": at}, nil)
	})
}

func (s *Service) publish(ctx context.Context, d *Draft, target int64, in PublishInput) (*PublishResult, error) {
	if in.Notify != nil && !*in.Notify {
		ctx = WithSilent(ctx)
	}
	// the options of extensions go to their plugins with the event
	// core.element.published, written in the transaction of the version
	if c := s.extensionChoices(in.Options); len(c) > 0 {
		ctx = context.WithValue(ctx, publishChoicesKey{}, &publishChoices{m: c})
	}
	var el *ElementView
	var err error
	if d.ElementID != nil {
		base := d.BaseRev
		el, err = s.SaveElement(ctx, *d.ElementID, SaveInput{Lang: d.Lang, Title: d.Title, Body: d.Body, Comment: d.Comment, BaseRev: baseRev(base), Fields: d.Fields,
			PolicyDecision: in.PolicyDecision})
		if err == nil && d.Tags != nil {
			_, err = s.UpdateElementMeta(ctx, *d.ElementID, MetaInput{Tags: d.Tags})
		}
	} else {
		in := ElementInput{CategoryID: target, Type: d.Type, Lang: d.Lang, Title: d.Title, Body: d.Body, Tags: d.Tags, Comment: d.Comment, Fields: d.Fields,
			Rules: in.Rules, InstanceRules: in.InstanceRules, PolicyDecision: in.PolicyDecision}
		if d.Via != nil {
			in.Via = *d.Via
		}
		el, err = s.CreateElement(ctx, in)
	}
	if err != nil {
		return nil, err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM element_drafts WHERE id=$1`, d.ID); err != nil {
		return nil, err
	}
	_ = audit.Log(ctx, s.pool, "draft.publish", "element", el.ID, map[string]any{"draft": d.ID}, map[string]any{"lang": d.Lang, "title": d.Title})
	s.mu.Lock()
	opts := s.publishOptions
	s.mu.Unlock()
	for key, v := range in.Options {
		if o, ok := opts[key]; ok && (s.enabled == nil || s.enabled(o.plugin)) {
			if err := o.opt.Apply(ctx, s, el, v); err != nil {
				s.log.Error("publish option failed", "option", key, "element", el.ID, "err", err)
			}
		}
	}
	return &PublishResult{Element: el}, nil
}

// baseRev: 0 (a draft of a new translation) means no conflict check.
func baseRev(v int) *int {
	if v <= 0 {
		return nil
	}
	return &v
}

// PublishDue publishes scheduled drafts (worker). The publication runs with
// the permissions of the person who scheduled it.
//
// A publication a content policy stops (a refusal, or a warning: nobody is
// there to accept it) leaves the draft as it is; refused gets the person
// who scheduled it, the draft and the error, so the person can be told.
func (s *Service) PublishDue(ctx context.Context, load func(context.Context, int64) (*identity.Principal, error), refused func(ctx context.Context, d *Draft, err error)) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM element_drafts d WHERE d.publish_at <= now() ORDER BY d.publish_at LIMIT 50`)
	if err != nil {
		return 0, err
	}
	due, err := pgx.CollectRows(rows, scanDraft)
	if err != nil {
		return 0, err
	}
	n := 0
	for i := range due {
		d := &due[i]
		// claim it (cluster: only one node publishes)
		tag, err := s.pool.Exec(ctx, `UPDATE element_drafts SET publish_at=NULL WHERE id=$1 AND publish_at IS NOT NULL`, d.ID)
		if err != nil || tag.RowsAffected() == 0 || d.publishBy == nil {
			continue
		}
		p, err := load(ctx, *d.publishBy)
		if err != nil {
			s.log.Error("scheduled publication: publisher not found", "draft", d.ID, "err", err)
			continue
		}
		var in PublishInput
		_ = json.Unmarshal(d.Options, &in)
		// nobody is there to answer a content policy now
		in.PolicyDecision = PolicyDecision{}
		pctx := identity.With(ctx, p)
		if _, err := s.publish(pctx, d, d.CategoryID, in); err != nil {
			s.log.Error("scheduled publication failed", "draft", d.ID, "err", err)
			_ = audit.Log(pctx, s.pool, "draft.publish_failed", "draft", d.ID, nil, map[string]string{"error": err.Error()})
			if IsPolicyStop(err) && refused != nil {
				refused(pctx, d, err)
			}
			continue
		}
		n++
	}
	return n, nil
}

// ---------------------------------------------------------------- silent changes

type silentKey struct{}

// WithSilent marks changes that should not notify watchers.
func WithSilent(ctx context.Context) context.Context {
	return context.WithValue(ctx, silentKey{}, true)
}

// IsSilent reports whether watchers should not be notified.
func IsSilent(ctx context.Context) bool { v, _ := ctx.Value(silentKey{}).(bool); return v }

// ---------------------------------------------------------------- templates

// Template is a template for new elements.
type Template struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	// Kind: "page" (a template for a new page) or "block" (blocks to insert
	// into a page: a block template)
	Kind  string          `json:"kind"`
	Type  string          `json:"type"`
	Lang  string          `json:"lang"`
	Title string          `json:"title"`
	Body  json.RawMessage `json:"body,omitempty"`
	Tags  []string        `json:"tags"`
	// Variables: what creating a page from it asks for (see templatevars.go)
	Variables []TemplateVariable `json:"variables"`
	Global    bool               `json:"global"`
	SpaceID   int64              `json:"space_id,omitempty"` // template of a space
	Mine      bool               `json:"mine"`
	CreatedBy string             `json:"created_by"`
	UpdatedAt time.Time          `json:"updated_at"`
}

// TemplateInput saves a template.
type TemplateInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Kind: "page" (default) or "block"; it cannot be changed later. Block
	// templates are always Markdown of a page (type core.html).
	Kind  string          `json:"kind"`
	Type  string          `json:"type"`
	Lang  string          `json:"lang"`
	Title string          `json:"title"`
	Body  json.RawMessage `json:"body"`
	Tags  []string        `json:"tags"`
	// Variables: the settings of the variables of the body (type, options,
	// required) by name; a variable block not named here asks for a line of
	// text, a name the body does not use is left out
	Variables []TemplateVariable `json:"variables"`
	Global    bool               `json:"global"` // for everybody (core.templates.global)
	// SpaceID: for everybody in this category and below (Manage on it; named space_id
	// because it started with spaces)
	SpaceID int64 `json:"space_id"`
}

// Templates lists the personal templates of the caller, the global ones and
// those of the space of categoryID (optionally of one element type); with id
// only that template, including its body.
func (s *Service) Templates(ctx context.Context, typ string, id, categoryID int64) ([]Template, error) {
	kind := "page"
	if id != 0 {
		kind = "" // one template by its id: of any kind
	}
	return s.TemplatesOfKind(ctx, kind, typ, id, categoryID)
}

// TemplatesOfKind is Templates for one kind ("page", "block"; "": all).
func (s *Service) TemplatesOfKind(ctx context.Context, kind, typ string, id, categoryID int64) ([]Template, error) {
	if kind != "" && kind != "page" && kind != "block" {
		return nil, apperr.BadRequest("kind must be page or block")
	}
	p := identity.From(ctx)
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	// templates of a category apply to it and everything below
	path := []int64{}
	if categoryID != 0 && s.require(ctx, categoryID, acl.View) == nil {
		if c, err := s.loadCategory(ctx, s.pool, categoryID, false); err == nil {
			path = c.Path
		}
	}
	rows, err := s.pool.Query(ctx, `SELECT t.id, t.name, t.description, t.kind, t.type, t.lang, t.title, CASE WHEN $3::bigint <> 0 THEN t.body END, t.tags,
			t.owner_id IS NULL AND t.space_id IS NULL, COALESCE(t.space_id, 0),
			COALESCE(t.owner_id = $1, false), COALESCE((SELECT u.display_name FROM users u WHERE u.id = t.created_by), ''), t.updated_at, t.variables
		FROM element_templates t
		WHERE (t.owner_id = $1 OR (t.owner_id IS NULL AND t.space_id IS NULL) OR t.space_id = ANY($4::bigint[]) OR ($3::bigint <> 0 AND t.space_id IS NOT NULL))
			AND ($2 = '' OR t.type = $2) AND ($3::bigint = 0 OR t.id = $3::bigint) AND ($5 = '' OR t.kind = $5)
		ORDER BY t.space_id IS NULL, t.owner_id IS NULL, t.name`, p.ID(), typ, id, path, kind)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Template, error) {
		var t Template
		var vars []byte
		if err := r.Scan(&t.ID, &t.Name, &t.Description, &t.Kind, &t.Type, &t.Lang, &t.Title, &t.Body, &t.Tags, &t.Global, &t.SpaceID, &t.Mine, &t.CreatedBy, &t.UpdatedAt, &vars); err != nil {
			return t, err
		}
		t.Variables = []TemplateVariable{}
		return t, json.Unmarshal(vars, &t.Variables)
	})
	if err != nil {
		return nil, err
	}
	enabled := out[:0]
	for _, t := range out {
		// templates of other categories only for readers of that category
		if s.Type(t.Type) != nil && (t.SpaceID == 0 || slices.Contains(path, t.SpaceID) || s.require(ctx, t.SpaceID, acl.View) == nil) {
			enabled = append(enabled, t)
		}
	}
	return enabled, nil
}

// SaveTemplate creates (id 0) or changes a template: own ones, global ones
// with core.templates.global.
func (s *Service) SaveTemplate(ctx context.Context, id int64, in TemplateInput) (*Template, error) {
	p := identity.From(ctx)
	if p == nil {
		return nil, apperr.ErrUnauthorized
	}
	if in.Name == "" {
		return nil, apperr.BadRequest("name is required")
	}
	switch in.Kind {
	case "":
		in.Kind = "page"
	case "page":
	case "block":
		// blocks are Markdown of a page, inserted into pages
		in.Type, in.Title, in.Tags = "core.html", "", nil
	default:
		return nil, apperr.BadRequest("kind must be page or block")
	}
	if in.SpaceID != 0 {
		in.Global = false
		if err := s.requirePart(ctx, in.SpaceID, "core.templates.manage"); err != nil {
			return nil, err
		}

	} else if in.Global && !perm.HasP(p, "core.templates.global") {
		return nil, apperr.Forbidden("saving templates for everybody needs the permission %q", "Save templates for everybody")
	}
	t := s.Type(in.Type)
	if t == nil {
		return nil, apperr.BadRequest("unknown or disabled element type %q", in.Type)
	}
	body, err := t.Normalize(in.Body)
	if err != nil {
		return nil, apperr.BadRequest("invalid body: %v", err)
	}
	if in.Lang == "" || !s.validLang(in.Lang) {
		in.Lang = s.DefaultLanguage()
	}
	// block templates are inserted into pages as they are: no variables
	variables := []TemplateVariable{}
	if in.Kind == "page" {
		if variables, err = templateVariables(t, body, in.Variables); err != nil {
			return nil, err
		}
	} else if len(in.Variables) > 0 {
		return nil, apperr.BadRequest("only a template of a page has variables")
	}
	vars, err := json.Marshal(variables)
	if err != nil {
		return nil, err
	}
	tags, err := NormalizeTags(in.Tags)
	if err != nil {
		return nil, err
	}
	if tags == nil {
		tags = []string{}
	}
	var owner, space *int64
	if in.SpaceID != 0 {
		space = &in.SpaceID
	} else if !in.Global {
		uid := p.ID()
		owner = &uid
	}
	if id == 0 {
		err = s.pool.QueryRow(ctx, `INSERT INTO element_templates(name, description, kind, type, lang, title, body, tags, owner_id, space_id, created_by, variables)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12) RETURNING id`, in.Name, in.Description, in.Kind, in.Type, in.Lang, in.Title, body, tags, owner, space, nullID(ctx), vars).Scan(&id)
	} else {
		if err := s.canChangeTemplate(ctx, id); err != nil {
			return nil, err
		}
		var kind string
		if err := s.pool.QueryRow(ctx, `SELECT kind FROM element_templates WHERE id=$1`, id).Scan(&kind); err != nil {
			return nil, apperr.NotFound("template")
		}
		if kind != in.Kind {
			return nil, apperr.BadRequest("the kind of a template cannot be changed")
		}
		_, err = s.pool.Exec(ctx, `UPDATE element_templates SET name=$2, description=$3, type=$4, lang=$5, title=$6, body=$7, tags=$8, owner_id=$9, space_id=$10, variables=$11, updated_at=now() WHERE id=$1`,
			id, in.Name, in.Description, in.Type, in.Lang, in.Title, body, tags, owner, space, vars)
	}
	if err != nil {
		return nil, err
	}
	_ = audit.Log(ctx, s.pool, "template.save", "template", id, nil, map[string]any{"name": in.Name, "kind": in.Kind, "type": in.Type, "global": in.Global, "space": in.SpaceID, "variables": len(variables)})
	list, err := s.Templates(ctx, "", id, 0)
	if err != nil || len(list) == 0 {
		return nil, apperr.NotFound("template")
	}
	return &list[0], nil
}

func (s *Service) canChangeTemplate(ctx context.Context, id int64) error {
	p := identity.From(ctx)
	var owner, space *int64
	if err := s.pool.QueryRow(ctx, `SELECT owner_id, space_id FROM element_templates WHERE id=$1`, id).Scan(&owner, &space); err != nil {
		return apperr.NotFound("template")
	}
	if space != nil {
		if s.require(ctx, *space, acl.View) != nil {
			return apperr.NotFound("template")
		}
		return s.requirePart(ctx, *space, "core.templates.manage")
	}
	if owner == nil {
		if !perm.HasP(p, "core.templates.global") {
			return apperr.ErrForbidden
		}
		return nil
	}
	if *owner != p.ID() {
		return apperr.NotFound("template")
	}
	return nil
}

// ChangeableTemplates reports which of the templates ids the caller may
// change (the rules of canChangeTemplate, for all at once; for the list of
// all files, internal/library).
func (s *Service) ChangeableTemplates(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	p := identity.From(ctx)
	if len(ids) == 0 || p == nil || p.ID() <= 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `SELECT id, owner_id, space_id FROM element_templates WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var owner, space *int64
		if err := rows.Scan(&id, &owner, &space); err != nil {
			return nil, err
		}
		switch {
		case space != nil:
			out[id] = s.require(ctx, *space, acl.View) == nil && s.requirePart(ctx, *space, "core.templates.manage") == nil
		case owner == nil:
			out[id] = perm.HasP(p, "core.templates.global")
		default:
			out[id] = *owner == p.ID()
		}
	}
	return out, rows.Err()
}

// DeleteTemplate deletes a template (own ones, global ones with core.templates.global).
func (s *Service) DeleteTemplate(ctx context.Context, id int64) error {
	if identity.From(ctx) == nil {
		return apperr.ErrUnauthorized
	}
	if err := s.canChangeTemplate(ctx, id); err != nil {
		return err
	}
	if _, err := s.pool.Exec(ctx, `DELETE FROM element_templates WHERE id=$1`, id); err != nil {
		return err
	}
	return audit.Log(ctx, s.pool, "template.delete", "template", id, nil, nil)
}

// VisibleDrafts reports which of the drafts ids the caller may see (the
// rules of canSeeDraft; for the list of all files, internal/library).
func (s *Service) VisibleDrafts(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 || identity.From(ctx) == nil {
		return out, nil
	}
	// acl: checked below (canSeeDraftOf)
	rows, err := s.pool.Query(ctx, `SELECT `+draftCols+` FROM element_drafts d WHERE d.id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	all, err := pgx.CollectRows(rows, scanDraft)
	if err != nil {
		return nil, err
	}
	els := []int64{}
	for _, d := range all {
		if d.ElementID != nil {
			els = append(els, *d.ElementID)
		}
	}
	elems, err := s.loadElements(ctx, els)
	if err != nil {
		return nil, err
	}
	for i := range all {
		if s.canSeeDraftOf(ctx, &all[i], elems) {
			out[all[i].ID] = true
		}
	}
	return out, nil
}
