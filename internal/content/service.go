package content

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/events"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Hook is called after content changes (plugins may subscribe, e.g. for
// notifications or external indexing). It must not block.
type Hook func(ctx context.Context, event string, entityType string, id int64)

// Service is the content service.
type Service struct {
	// switches: the features that can be switched off (switches.go)
	switches switchRegistry
	// commentImporter writes imported comments (the plugin of comments)
	commentImporter atomic.Pointer[commentImporter]
	// propertyImporter writes imported properties (the plugin of properties)
	propertyImporter atomic.Pointer[propertyImporter]
	// redirectImporter writes imported redirects (the plugin site.seo)
	redirectImporter atomic.Pointer[redirectImporter]
	// eventImporter writes imported events (the plugin content.events)
	eventImporter atomic.Pointer[eventImporter]
	// markImporters write imported favorites and likes (their plugins),
	// by kind
	markImporters sync.Map
	// importUndo: what plugins say about undoing a run (importundo.go)
	importUndo importUndoRegistry
	// importNames: plugins that keep entries of names of the source
	// without an account (importnames.go)
	importNames importNameRegistry
	// status is the provider of status properties (RegisterStatusProvider)
	status statusProviders
	pool   *pgxpool.Pool
	acl    *acl.Service
	bus    *events.Bus
	cfg    *config.Store
	log    *slog.Logger
	types  typeRegistry
	// commentCheck is the check of comments (SetCommentCheck)
	commentCheck commentChecker
	macros       macroRegistry
	data         dataRegistry
	backend      backendRegistry
	enabled      func(pluginID string) bool
	// labelKeys: texts a plugin's instances may change
	labelKeys func(plugin string) []string
	// templateOK reports whether id is an active template plugin
	templateOK func(id string) bool
	// templatePositions are the positions of an active template plugin
	templatePositions func(id string) ([]string, bool)
	// elementParts are the parts of element pages that exist now (core
	// and enabled plugins)
	elementParts func() []ElementPart
	// templateWishes are the wishes of template plugins; blockPlugin the
	// plugin a block belongs to (see SetTemplateWishesFunc)
	templateWishes func(template string) ([]TemplateWish, bool)
	blockPlugin    func(block string) (id string, installed, enabled bool)
	// kinds of empty instances (see RegisterInstanceKind)
	kinds    instanceKindRegistry
	hooks    []Hook
	durable  []durableHook // see changes.go
	inTx     []TxHook      // see changes.go
	actorCtx func(ctx context.Context, uid int64) context.Context
	// subjectInView tells whether the caller may choose a person, group or
	// role for a rule (see SetSubjectCheck)
	subjectInView func(ctx context.Context, kind string, id int64) bool
	// ruleGuard compares the rights from rules (SetRuleGuard)
	ruleGuard func(ctx context.Context, caller, target *identity.Principal, within int64) (string, error)

	views viewCounter
	// viewSource is the active counter of a plugin, if any (SetViewSource)
	viewSource atomic.Pointer[func() ViewSource]
	resolvers  map[string]SourceResolver

	mu             sync.Mutex
	tplSources     []templateSource
	publishOptions map[string]publishOption
	fields         map[string]elementField
	headHooks      []pageHeadHook
	redirectors    []redirector
	// policies asks the content policies of extensions (policies.go)
	policies PolicySource
	// publishChoices knows the publish options of extensions (drafts.go)
	publishChoices PublishChoiceSource
	// formFieldTypes gives the form field types of extensions (formfieldtypes.go)
	formFieldTypes FormFieldTypeSource
	// workflowExt gives the workflow building blocks of extensions (workflowext.go)
	workflowExt WorkflowExtSource
}

// New creates the content service.
func New(pool *pgxpool.Pool, a *acl.Service, bus *events.Bus, cfg *config.Store, log *slog.Logger) *Service {
	s := &Service{pool: pool, acl: a, bus: bus, cfg: cfg, log: log, enabled: func(string) bool { return true }}
	s.OnChange(s.onChangeSlugs)
	return s
}

// SetTemplateFunc wires the check for active template plugins.
func (s *Service) SetTemplateFunc(f func(string) bool) { s.templateOK = f }

// SetSubjectCheck sets how to tell whether the caller may choose a person,
// group or role for a new rule: only those they may list, as in the
// choosers of the interface (auth.SubjectInView). Without it every subject
// that exists may be chosen.
func (s *Service) SetSubjectCheck(f func(ctx context.Context, kind string, id int64) bool) {
	s.subjectInView = f
}

// SetRuleGuard sets how the rights from permission rules are compared
// (packages acl and media): a place where target has more than caller, or
// "". Without it, only administrators add members to groups of categories.
func (s *Service) SetRuleGuard(f func(ctx context.Context, caller, target *identity.Principal, within int64) (string, error)) {
	s.ruleGuard = f
}

// SetTemplatePositionsFunc wires the positions of template plugins.
func (s *Service) SetTemplatePositionsFunc(f func(string) ([]string, bool)) { s.templatePositions = f }

// SetElementPartsFunc wires the parts of element pages of the plugins.
func (s *Service) SetElementPartsFunc(f func() []ElementPart) { s.elementParts = f }

// ElementParts are the parts of element pages that exist now (without a
// source: those of the core).
func (s *Service) ElementParts() []ElementPart {
	if s.elementParts == nil {
		return CoreElementParts
	}
	return s.elementParts()
}

// SetEnabledFunc wires the plugin enabled check.
func (s *Service) SetEnabledFunc(f func(string) bool) { s.enabled = f }

// SetLabelKeysFunc sets where the texts come from that a plugin's
// instances may change (i18n.Service.InstanceLabelKeys).
func (s *Service) SetLabelKeysFunc(f func(plugin string) []string) { s.labelKeys = f }

// OnChange registers a hook.
func (s *Service) OnChange(h Hook) { s.hooks = append(s.hooks, h) }

// fire reports a change that is committed. Where the change was written
// to the queue of durable hooks in its own transaction use fireNoted.
func (s *Service) fire(ctx context.Context, event, etype string, id int64) {
	s.fireAfter(ctx, false, 0, event, etype, id)
}

// fireNoted is fire for a change that was noted (note) in its own
// transaction; entry is the queue's entry (0: no durable hooks).
func (s *Service) fireNoted(ctx context.Context, entry int64, event, etype string, id int64) {
	s.fireAfter(ctx, true, entry, event, etype, id)
}

// fireAfter runs what follows from a committed change. A change not noted
// in its own transaction is noted now, before the caller gets the answer.
func (s *Service) fireAfter(ctx context.Context, noted bool, entry int64, event, etype string, id int64) {
	dctx := context.WithoutCancel(ctx) // a closed browser must not cancel what follows from a stored change
	if importRun(ctx) != 0 {
		// the full import: only what follows inside this process (caches,
		// readable paths, the use of media), nothing outside (importwrite.go)
		for _, h := range s.hooks {
			h(ctx, event, etype, id)
		}
		return
	}
	if !noted && (len(s.durable) > 0 || len(s.inTx) > 0) {
		var err error
		for try := 0; try < 3; try++ { // the change is stored already: insist
			// one transaction: the hooks of the transaction and the queue's
			// entry together, so a repetition doubles nothing
			err = pgx.BeginFunc(dctx, s.pool, func(tx pgx.Tx) error {
				var err error
				entry, err = s.note(dctx, tx, event, etype, id)
				return err
			})
			if err == nil {
				break
			}
			time.Sleep(time.Duration(try+1) * 100 * time.Millisecond)
		}
		if err != nil {
			s.log.Error("queueing a change failed", "event", event, "type", etype, "id", id, "err", err)
		}
	}
	for _, h := range s.hooks {
		h(ctx, event, etype, id)
	}
	if len(s.durable) > 0 {
		s.deliver(dctx, s.pool, entry, nil, 0, event, etype, id)
	}
}

func (s *Service) aclChanged(ctx context.Context) {
	s.acl.Invalidate()
	s.bus.Publish(ctx, "acl", "")
}

// require checks that the caller has want on category id.
func (s *Service) require(ctx context.Context, categoryID int64, want acl.Perm) error {
	p := identity.From(ctx)
	if s.acl.Can(ctx, p, categoryID, want) {
		return nil
	}
	if p == nil {
		// Guests get 401 for anything they cannot see, so the UI can offer a login.
		return apperr.ErrUnauthorized
	}
	if !s.acl.Can(ctx, p, categoryID, acl.View) && !s.acl.Can(ctx, p, categoryID, acl.Manage) {
		return apperr.NotFound("category")
	}
	return apperr.ErrForbidden
}

// requirePart checks that the caller may do one part of managing category
// id (acl.Service.CanPart): with manage or with the part granted alone.
func (s *Service) requirePart(ctx context.Context, categoryID int64, part string) error {
	if s.acl.CanPart(ctx, identity.From(ctx), categoryID, part) {
		return nil
	}
	return s.require(ctx, categoryID, acl.Manage) // the right error (401, 404 or 403)
}

// RequirePart is requirePart for the server and plugins.
func (s *Service) RequirePart(ctx context.Context, categoryID int64, part string) error {
	return s.requirePart(ctx, categoryID, part)
}

// Require checks that the caller has want on category id (for plugins).
func (s *Service) Require(ctx context.Context, categoryID int64, want acl.Perm) error {
	return s.require(ctx, categoryID, want)
}

// ElementCategory returns the category of a (not deleted) element after
// checking that the caller has want on the element (its own rights apply,
// see acl.Service.ElementPerms).
func (s *Service) ElementCategory(ctx context.Context, elementID int64, want acl.Perm) (int64, error) {
	var cat int64
	// acl: checked below (requireOn: ElementPerms)
	err := s.pool.QueryRow(ctx, `SELECT e.category_id FROM elements e JOIN categories c ON c.id=e.category_id
		WHERE e.id=$1 AND e.deleted_at IS NULL AND c.deleted_at IS NULL`, elementID).Scan(&cat)
	if err != nil {
		if identity.From(ctx) == nil {
			return 0, apperr.ErrUnauthorized
		}
		return 0, apperr.NotFound("element")
	}
	if err := s.requireOn(ctx, elementID, cat, want); err != nil {
		if errors.Is(err, apperr.ErrUnauthorized) || errors.Is(err, apperr.ErrForbidden) {
			return cat, err
		}
		return 0, apperr.NotFound("element")
	}
	return cat, nil
}

// requireOn checks want on element id in category cat: 401 for guests, 404
// without seeing it, else 403.
func (s *Service) requireOn(ctx context.Context, id, cat int64, want acl.Perm) error {
	p := identity.From(ctx)
	got, err := s.acl.ElementPerms(ctx, p, id, cat)
	if err != nil {
		return err
	}
	if got&want == want {
		return nil
	}
	if p == nil {
		return apperr.ErrUnauthorized
	}
	if got&acl.View == 0 {
		return apperr.NotFound("element")
	}
	return apperr.ErrForbidden
}

// ElementPerms returns the caller's permissions on element id in category
// cat (for plugins; the element's own rights apply).
func (s *Service) ElementPerms(ctx context.Context, id, cat int64) acl.Perm {
	got, err := s.acl.ElementPerms(ctx, identity.From(ctx), id, cat)
	if err != nil {
		return acl.None
	}
	return got
}

// CanAction reports whether the caller has the category permission action
// on category cat.
func (s *Service) CanAction(ctx context.Context, cat int64, action string) bool {
	return s.acl.CanAction(ctx, identity.From(ctx), cat, action)
}

// CanElementAction reports whether the caller has the category permission
// action on element id in category cat (the element's own rights apply).
func (s *Service) CanElementAction(ctx context.Context, id, cat int64, action string) bool {
	return s.acl.CanElementAction(ctx, identity.From(ctx), id, cat, action)
}

// Languages returns the configured content languages.
func (s *Service) Languages() []string { return s.cfg.Get().I18n.Languages }

// DefaultLanguage returns the configured default language.
func (s *Service) DefaultLanguage() string { return s.cfg.Get().I18n.DefaultLanguage }

// ValidLang reports whether l is a language of this wiki.
func (s *Service) ValidLang(l string) bool { return s.validLang(l) }

func (s *Service) validLang(l string) bool {
	for _, x := range s.Languages() {
		if x == l {
			return true
		}
	}
	return false
}

// normalizeTexts validates a language map (titles, descriptions).
func (s *Service) normalizeTexts(m map[string]string, maxLen int, required bool) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range m {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		if !config.ValidLanguage(k) {
			return nil, apperr.BadRequest("invalid language %q", k)
		}
		if utf8.RuneCountInString(v) > maxLen {
			return nil, apperr.BadRequest("text too long (max %d characters)", maxLen)
		}
		out[k] = v
	}
	if required && len(out) == 0 {
		return nil, apperr.BadRequest("a title in at least one language is required")
	}
	return out, nil
}

var tagRe = regexp.MustCompile(`^[\p{L}\p{N}_.+#-]{1,50}$`)

// NormalizeTags lowercases, trims, validates and de-duplicates tags.
func NormalizeTags(in []string) ([]string, error) {
	seen := map[string]bool{}
	out := []string{}
	for _, t := range in {
		t = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "#")))
		if t == "" || seen[t] {
			continue
		}
		if !tagRe.MatchString(t) {
			return nil, apperr.BadRequest("invalid tag %q (letters, digits, _ . + # - ; max 50 characters)", t)
		}
		seen[t] = true
		out = append(out, t)
	}
	if len(out) > 30 {
		return nil, apperr.BadRequest("at most 30 tags allowed")
	}
	return out, nil
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// Slugify builds a URL slug from a title.
func Slugify(s string) string {
	s = strings.ToLower(s)
	r := strings.NewReplacer("ä", "ae", "ö", "oe", "ü", "ue", "ß", "ss", "é", "e", "è", "e", "à", "a", "ç", "c")
	s = slugRe.ReplaceAllString(r.Replace(s), "-")
	s = strings.Trim(s, "-")
	if len(s) > 80 {
		s = strings.Trim(s[:80], "-")
	}
	return s
}

// firstText returns the text in lang, the default language or any language.
func firstText(m map[string]string, lang, def string) string {
	if v := m[lang]; v != "" {
		return v
	}
	if v := m[def]; v != "" {
		return v
	}
	for _, v := range m {
		return v
	}
	return ""
}

func auditLog(ctx context.Context, s *Service, action, etype string, id int64, before, after any) error {
	return audit.Log(ctx, s.pool, action, etype, id, before, after)
}

// Touch reports a change of an element that is stored outside its
// revisions (e.g. events of a calendar): watchers are notified and caches
// invalidated, no revision is created. The change is queued when Touch is
// called, not with the data of the caller: use TouchTx inside the
// transaction that stores them, so that no notification can be lost.
func (s *Service) Touch(ctx context.Context, elementID int64) {
	s.fire(ctx, "update", "element", elementID)
}
