// Package acl evaluates category permissions.
//
// Rules are attached to a category (by its stable id) and grant a permission
// bitmask to a subject: a user, a group, a role, all guests or all
// authenticated users. A category with own rules uses only them; without,
// the rules of the nearest category above with rules apply. Whoever manages
// a category manages everything below. A rule never gives more than its
// grantor has (see grant.go). Admin roles bypass all checks. Without a
// matching rule nothing is allowed (deny by default).
//
// All rules and the category ancestry are held in an immutable in-memory
// snapshot that is rebuilt after changes (and invalidated on every node in
// cluster mode), so a permission check needs no database round trip.
package acl

import (
	"slices"

	"context"
	"fmt"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/events"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// Perm is a permission bitmask.
type Perm int

// Permission bits.
const (
	View   Perm = 1 << iota // read the category and its elements
	Edit                    // edit elements (and their drafts)
	Create                  // create, duplicate and publish elements
	Delete                  // delete / move away elements
	Manage                  // the category itself: texts, settings, subcategories, permissions
	None   Perm = 0
	All         = View | Edit | Create | Delete | Manage
	// Grant gives permissions on one element ("Rechte vergeben"); only in
	// element rules. Managers of the category (by a rule) and administrators
	// always have it.
	Grant Perm = Manage << 1
	// ElementBits are the bits an element rule may give.
	ElementBits = View | Edit | Delete | Grant
)

// Names maps permission bits to names (used by API and UI).
var Names = map[Perm]string{View: "view", Edit: "edit", Create: "create", Delete: "delete", Manage: "manage", Grant: "grant"}

// Strings returns the names of the set bits.
func (p Perm) Strings() []string {
	out := []string{}
	for _, b := range []Perm{View, Edit, Create, Delete, Manage, Grant} {
		if p&b != 0 {
			out = append(out, Names[b])
		}
	}
	return out
}

// Rule is one ACL rule.
type Rule struct {
	ID          int64  `json:"id"`
	CategoryID  int64  `json:"category_id"`
	SubjectType string `json:"subject_type"`
	SubjectID   *int64 `json:"subject_id"`
	Permissions Perm   `json:"permissions"`
	// Actions are named category permissions of plugins (package perm).
	Actions []string `json:"actions"`
	// GrantedBy is who gave the rule (nil: the system, or GrantorGone).
	GrantedBy   *int64 `json:"granted_by"`
	GrantorGone bool   `json:"grantor_gone"`
	// Effective and EffectiveActions are what the rule gives now: at most
	// what its grantor has here (Limited: less than it says).
	Effective        Perm     `json:"effective"`
	EffectiveActions []string `json:"effective_actions"`
	Limited          bool     `json:"limited"`
}

type snapshot struct {
	ancestors map[int64][]int64 // category id -> path ids (root..self)
	deleted   map[int64]bool
	archived  map[int64]bool // archived categories: read-only below them
	class     map[int64]int  // classification set on a category (strictest above applies)
	watermark map[int64]string
	downloads map[int64]string
	rules     map[int64][]Rule
	instance  map[int64][]InstanceRule // element id -> rules of that instance
	// elements with own rules or an own classification (all others follow
	// their category)
	elems map[int64]*elemInfo
	// grantors of rules (with groups, roles and global permissions)
	grantors map[int64]*identity.Principal
	// restrictUsed: some rule gives RestrictPages (else elemPerms skips
	// looking for it on every page)
	restrictUsed bool
}

type elemInfo struct {
	cat   int64 // category of the element (also when it is in the trash)
	class int   // classification set on the element
	rules []ElementRule
}

// Service evaluates permissions.
type Service struct {
	pool *pgxpool.Pool
	log  *slog.Logger
	snap atomic.Pointer[snapshot]
	gen  atomic.Uint64 // bumped by every invalidation
	mu   sync.Mutex    // serializes rebuilds
	// builder reads a snapshot (s.build; replaced in tests)
	builder func(context.Context) (*snapshot, error)
	// grantorLoader reads the grantors of rules (SetGrantorLoader)
	grantorLoader PrincipalLoader
}

// New creates the ACL service.
func New(pool *pgxpool.Pool, bus *events.Bus, log *slog.Logger) *Service {
	s := &Service{pool: pool, log: log}
	s.builder = s.build
	inv := func(string) { s.Invalidate() }
	bus.Subscribe("acl", inv)
	bus.Subscribe("*", inv)
	return s
}

// Invalidate drops the snapshot (local node only; publish "acl" for cluster).
// A rebuild that started before is not kept (see load).
func (s *Service) Invalidate() {
	s.gen.Add(1)
	s.snap.Store(nil)
}

func (s *Service) load(ctx context.Context) (*snapshot, error) {
	if sn := s.snap.Load(); sn != nil {
		return sn, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if sn := s.snap.Load(); sn != nil {
		return sn, nil
	}
	// a rebuild that read the database before an invalidation is not kept
	// (it could miss a new category or keep a revoked permission): build
	// again, a few times at most under constant changes
	var sn *snapshot
	for range 3 {
		gen := s.gen.Load()
		var err error
		if sn, err = s.builder(ctx); err != nil {
			return nil, err
		}
		if s.gen.Load() != gen {
			continue
		}
		s.snap.Store(sn)
		if s.gen.Load() != gen { // invalidated meanwhile
			s.snap.CompareAndSwap(sn, nil)
			continue
		}
		break
	}
	return sn, nil
}

// build reads categories and rules of one moment from the database.
func (s *Service) build(ctx context.Context) (*snapshot, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	sn := &snapshot{ancestors: map[int64][]int64{}, deleted: map[int64]bool{}, archived: map[int64]bool{}, class: map[int64]int{}, watermark: map[int64]string{}, downloads: map[int64]string{}, rules: map[int64][]Rule{}, instance: map[int64][]InstanceRule{}, elems: map[int64]*elemInfo{}, grantors: map[int64]*identity.Principal{}}
	rows, err := tx.Query(ctx, `SELECT id, path::text, deleted_at IS NOT NULL, archived_at IS NOT NULL, COALESCE(classification, 0), COALESCE(watermark, ''), COALESCE(downloads, '') FROM categories`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id int64
		var path string
		var del, arch bool
		var class int
		var wm, dl string
		if err := rows.Scan(&id, &path, &del, &arch, &class, &wm, &dl); err != nil {
			rows.Close()
			return nil, err
		}
		parts := strings.Split(path, ".")
		anc := make([]int64, 0, len(parts))
		for _, p := range parts {
			v, _ := strconv.ParseInt(p, 10, 64)
			anc = append(anc, v)
		}
		sn.ancestors[id] = anc
		if del {
			sn.deleted[id] = true
		}
		if arch {
			sn.archived[id] = true
		}
		if class > 0 {
			sn.class[id] = class
		}
		if wm != "" {
			sn.watermark[id] = wm
		}
		if dl != "" {
			sn.downloads[id] = dl
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	grantorIDs := map[int64]bool{}
	rows, err = tx.Query(ctx, `SELECT id, category_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM acl_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r Rule
		if err := rows.Scan(&r.ID, &r.CategoryID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone); err != nil {
			return nil, err
		}
		if r.GrantedBy != nil {
			grantorIDs[*r.GrantedBy] = true
		}
		sn.rules[r.CategoryID] = append(sn.rules[r.CategoryID], r)
		if slices.Contains(r.Actions, RestrictPages) {
			sn.restrictUsed = true
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT id, element_id, subject_type, subject_id, actions FROM instance_rules`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var r InstanceRule
		if err := rows.Scan(&r.ID, &r.ElementID, &r.SubjectType, &r.SubjectID, &r.Actions); err != nil {
			return nil, err
		}
		sn.instance[r.ElementID] = append(sn.instance[r.ElementID], r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// acl: snapshot of the element settings themselves
	rows, err = tx.Query(ctx, `SELECT e.id, e.category_id, e.classification FROM elements e
		WHERE e.classification > 0 OR EXISTS (SELECT 1 FROM element_rules r WHERE r.element_id = e.id)`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		ei := &elemInfo{}
		var id int64
		if err := rows.Scan(&id, &ei.cat, &ei.class); err != nil {
			return nil, err
		}
		sn.elems[id] = ei
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	rows, err = tx.Query(ctx, `SELECT id, element_id, subject_type, subject_id, permissions, actions, created_by, grantor_gone FROM element_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var r ElementRule
		if err := rows.Scan(&r.ID, &r.ElementID, &r.SubjectType, &r.SubjectID, &r.Permissions, &r.Actions, &r.GrantedBy, &r.GrantorGone); err != nil {
			return nil, err
		}
		if r.GrantedBy != nil {
			grantorIDs[*r.GrantedBy] = true
		}
		if ei := sn.elems[r.ElementID]; ei != nil {
			ei.rules = append(ei.rules, r)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	// the grantors as they are now (disabled accounts are left out: their
	// rules give nothing)
	if s.grantorLoader != nil && len(grantorIDs) > 0 {
		ids := keysOfID(grantorIDs)
		ps, err := s.grantorLoader(ctx, tx, ids)
		if err != nil {
			return nil, err
		}
		for _, p := range ps {
			sn.grantors[p.UserID] = p
		}
	}
	sn.resolve()
	return sn, nil
}

func keysOfID(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// Classification levels of categories.
const (
	Public             = 0
	Internal           = 1 // signed-in people only (no guests)
	Confidential       = 2 // also not in feeds and link previews; marked on every page
	StrictConfidential = 3 // also not in the general search, no export and copies
)

func (sn *snapshot) level(anc []int64) int {
	l := 0
	for _, cid := range anc {
		if sn.class[cid] > l {
			l = sn.class[cid]
		}
	}
	return l
}

// Classification returns the classification that applies to a category
// (the strictest set on it or above).
func (s *Service) Classification(ctx context.Context, categoryID int64) int {
	sn, err := s.load(ctx)
	if err != nil {
		return StrictConfidential // fail closed
	}
	return sn.level(sn.ancestors[categoryID])
}

// nearest returns the setting on the category or the nearest one above.
func nearest(m map[int64]string, anc []int64) string {
	for i := len(anc) - 1; i >= 0; i-- {
		if v, ok := m[anc[i]]; ok {
			return v
		}
	}
	return ""
}

// FileProtection says how files of a category are delivered: with the
// viewer's watermark (confidential and above, unless switched to the
// original) and whether downloads are blocked (strictly confidential,
// unless downloads are allowed).
func (s *Service) FileProtection(ctx context.Context, categoryID int64) (watermark, noDownload bool) {
	sn, err := s.load(ctx)
	if err != nil {
		return true, true // fail closed
	}
	anc := sn.ancestors[categoryID]
	l := sn.level(anc)
	return l >= Confidential && nearest(sn.watermark, anc) != "off", l >= StrictConfidential && nearest(sn.downloads, anc) != "allow"
}

// ElementFileProtection is FileProtection for the files of an element: its
// own classification applies too (the stricter one).
func (s *Service) ElementFileProtection(ctx context.Context, elementID, categoryID int64) (watermark, noDownload bool) {
	sn, err := s.load(ctx)
	if err != nil {
		return true, true // fail closed
	}
	anc := sn.ancestors[categoryID]
	l := sn.level(anc)
	if ei := sn.elems[elementID]; ei != nil && ei.class > l {
		l = ei.class
	}
	return l >= Confidential && nearest(sn.watermark, anc) != "off", l >= StrictConfidential && nearest(sn.downloads, anc) != "allow"
}

func (sn *snapshot) isArchived(anc []int64) bool {
	for _, cid := range anc {
		if sn.archived[cid] {
			return true
		}
	}
	return false
}

// Member reports whether p has own rules (as user, group or role, not as
// guest or signed-in user) on a category or above it.
func (s *Service) Member(ctx context.Context, p *identity.Principal, categoryID int64) bool {
	if p == nil || p.UserID <= 0 {
		return false
	}
	if p.Ceiling != nil {
		return s.Member(ctx, own(p), categoryID) && s.Member(ctx, p.Ceiling, categoryID)
	}
	sn, err := s.load(ctx)
	if err != nil {
		return false
	}
	for _, cid := range sn.rulePath(sn.ancestors[categoryID]) {
		for _, r := range sn.rules[cid] {
			if r.SubjectType != "guest" && r.SubjectType != "authenticated" && matches(r, p) {
				return true
			}
		}
	}
	return false
}

// Archived reports whether a category or one above it is archived.
func (s *Service) Archived(ctx context.Context, categoryID int64) bool {
	sn, err := s.load(ctx)
	if err != nil {
		return false
	}
	return sn.isArchived(sn.ancestors[categoryID])
}

func contains(xs []int64, v int64) bool {
	for _, x := range xs {
		if x == v {
			return true
		}
	}
	return false
}

func matches(r Rule, p *identity.Principal) bool {
	switch r.SubjectType {
	case "guest":
		return true // guest rules apply to everybody (logged in users see public content too)
	case "authenticated":
		return p != nil && p.UserID != 0
	case "user":
		return p != nil && r.SubjectID != nil && *r.SubjectID == p.UserID
	case "group":
		return p != nil && r.SubjectID != nil && contains(p.Groups, *r.SubjectID)
	case "role":
		return p != nil && r.SubjectID != nil && contains(p.Roles, *r.SubjectID)
	}
	return false
}

// Subject is someone permissions are given to: a user, group or role
// (with ID), all signed-in people ("authenticated") or everybody ("guest").
type Subject struct {
	Type string `json:"type"`
	ID   *int64 `json:"id,omitempty"`
}

// Valid reports whether a subject is well-formed.
func (s Subject) Valid() bool {
	switch s.Type {
	case "user", "group", "role":
		return s.ID != nil && *s.ID > 0
	case "guest", "authenticated":
		return s.ID == nil
	}
	return false
}

// MatchesAny reports whether p is one of the subjects (administrators
// always are). Used by plugins for permissions on parts (e.g. a property).
func MatchesAny(subjects []Subject, p *identity.Principal) bool {
	if p != nil && p.IsAdmin {
		return true
	}
	for _, s := range subjects {
		if matches(Rule{SubjectType: s.Type, SubjectID: s.ID}, p) {
			return true
		}
	}
	return false
}

// Perms returns the effective permissions of p on category id.
// Deleted (trashed) categories grant nothing except to admins.
func (s *Service) Perms(ctx context.Context, p *identity.Principal, categoryID int64) (Perm, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return None, err
	}
	return s.perms(sn, p, categoryID), nil
}

func (s *Service) perms(sn *snapshot, p *identity.Principal, categoryID int64) Perm {
	if p != nil && p.Ceiling != nil {
		return s.perms(sn, own(p), categoryID) & s.perms(sn, p.Ceiling, categoryID)
	}
	anc, ok := sn.ancestors[categoryID]
	if !ok {
		return None
	}
	var out Perm
	if p != nil && p.IsAdmin {
		// Administrators may access all content. For API keys the key's
		// permission mask below still applies; administrative endpoints
		// additionally require allow_admin (identity.Principal.Admin).
		out = All
	} else {
		out = sn.grantedPerms(p, anc)
		if sn.deletedPath(anc) {
			return None
		}
		// category administrators manage the structure of every category
		// (texts, settings, subcategories, permissions) – content only with
		// editor permissions
		if perm.HasP(p, "core.categories.admin") {
			out |= Manage
		}
	}
	// internal and above: never for guests (whatever the rules say)
	if (p == nil || p.UserID <= 0) && sn.level(anc) >= Internal {
		return None
	}
	// archived (also for administrators): read and manage (to restore) only
	if sn.isArchived(anc) {
		out &= View | Manage
	}
	// API keys narrow permissions.
	if p != nil && p.Via == "apikey" {
		out &= Perm(p.KeyPerms)
		if p.KeyCategory != 0 && !contains(anc, p.KeyCategory) {
			return None
		}
	}
	return out
}

// Can reports whether p has all bits of want on category id.
func (s *Service) Can(ctx context.Context, p *identity.Principal, categoryID int64, want Perm) bool {
	got, err := s.Perms(ctx, p, categoryID)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return got&want == want
}

// Actions returns the named category permissions of p on category id.
func (s *Service) Actions(ctx context.Context, p *identity.Principal, categoryID int64) ([]string, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return s.actions(sn, p, categoryID), nil
}

func (s *Service) actions(sn *snapshot, p *identity.Principal, categoryID int64) []string {
	if p != nil && p.Ceiling != nil {
		return both(s.actions(sn, own(p), categoryID), s.actions(sn, p.Ceiling, categoryID))
	}
	anc, ok := sn.ancestors[categoryID]
	if !ok || sn.isArchived(anc) {
		return nil // archived: no named actions (comments, workflows …)
	}
	if p != nil && p.IsAdmin {
		if p.Via == "apikey" && Perm(p.KeyPerms)&Edit == 0 {
			return nil
		}
		return perm.Keys(perm.Category)
	}
	for _, cid := range anc {
		if sn.deleted[cid] {
			return nil
		}
	}
	if p != nil && p.Via == "apikey" && (Perm(p.KeyPerms)&Edit == 0 || (p.KeyCategory != 0 && !contains(anc, p.KeyCategory))) {
		return nil // API keys need edit permission for named actions
	}
	if (p == nil || p.UserID <= 0) && s.perms(sn, p, categoryID)&View == 0 {
		return nil // guests: nothing where they may not view (classification)
	}
	acts := sn.grantedActions(p, anc)
	if s.perms(sn, p, categoryID)&Manage != 0 {
		for _, a := range perm.ManageParts() {
			acts[a] = true // manage includes all its parts
		}
	}
	return guestsOnly(p, perm.Expand(keysOf(acts)))
}

// guestsOnly keeps for guests only the permissions that may be given to
// guests (perm.Def.Guests), whatever a rule holds.
func guestsOnly(p *identity.Principal, acts []string) []string {
	if p != nil && p.UserID > 0 {
		return acts
	}
	return slices.DeleteFunc(acts, func(a string) bool { return !perm.ForGuests([]string{a}) })
}

// archivedParts are the parts of manage that work on archived categories
// (restoring, reading the figures, exporting); all others need an active one.
var archivedParts = map[string]bool{"core.categories.archive": true, "core.insights.view": true, "core.export.category": true}

// CanPart reports whether p may do one part of managing category id
// (perm.Def.ManagePart): with the permission manage, which includes every
// part, or with the part granted alone. Guests never manage; API keys need
// the bit manage in their mask.
func (s *Service) CanPart(ctx context.Context, p *identity.Principal, categoryID int64, part string) bool {
	if d, ok := perm.Lookup(part); !ok || !d.ManagePart {
		s.log.Error("check for an undeclared part of manage", "permission", part)
		return false
	}
	parts, err := s.Parts(ctx, p, categoryID)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return slices.Contains(parts, part)
}

// Parts returns the parts of managing category id that p may do (all of
// them with manage; see CanPart).
func (s *Service) Parts(ctx context.Context, p *identity.Principal, categoryID int64) ([]string, error) {
	if p != nil && p.Ceiling != nil {
		a, err := s.Parts(ctx, own(p), categoryID)
		if err != nil {
			return nil, err
		}
		b, err := s.Parts(ctx, p.Ceiling, categoryID)
		return both(a, b), err
	}
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	all := perm.ManageParts()
	if s.perms(sn, p, categoryID)&Manage != 0 {
		return all, nil
	}
	anc, ok := sn.ancestors[categoryID]
	if !ok || p == nil || p.UserID <= 0 || sn.deletedPath(anc) {
		return []string{}, nil
	}
	if p.Via == "apikey" && (Perm(p.KeyPerms)&Manage == 0 || (p.KeyCategory != 0 && !contains(anc, p.KeyCategory))) {
		return []string{}, nil
	}
	granted := sn.grantedActions(p, anc)
	// a top-level category (not the category Website): the global single
	// permissions of the top level give some parts there, never below
	if len(anc) == 1 && anc[0] != 0 && p.Via != "apikey" {
		if perm.HasP(p, perm.SettingsTop) {
			granted[perm.PartSettings], granted[perm.PartLook] = true, true
		}
		if perm.HasP(p, perm.DeleteTop) {
			granted[perm.PartDelete] = true
		}
	}
	archived := sn.isArchived(anc)
	out := []string{}
	for _, part := range all {
		if granted[part] && (!archived || archivedParts[part]) {
			out = append(out, part)
		}
	}
	return out, nil
}

// CanAction reports whether p has the named category permission action
// (declared with scope category) on category id.
func (s *Service) CanAction(ctx context.Context, p *identity.Principal, categoryID int64, action string) bool {
	if d, ok := perm.Lookup(action); !ok || d.Scope != perm.Category {
		s.log.Error("permission check for an undeclared category permission – declare it in plugin.json", "permission", action)
		return false
	}
	acts, err := s.Actions(ctx, p, categoryID)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return slices.Contains(acts, action)
}

// Source is a rule that contributes to the permissions on a category.
type Source struct {
	Rule
	// FromCategory is the category the rule is attached to (an ancestor
	// for inherited rules).
	Inherited bool `json:"inherited"`
}

// Explain lists the rules that give p permissions on category id.
func (s *Service) Explain(ctx context.Context, p *identity.Principal, categoryID int64) ([]Source, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := []Source{}
	for _, r := range sn.applying(categoryID) {
		if matches(r, p) {
			out = append(out, Source{Rule: r, Inherited: r.CategoryID != categoryID})
		}
	}
	return out, nil
}

// applying are the rules that apply on a category: its own or those of the
// nearest category above with rules, the rules of the managers above and
// always those of the category Website (SiteCategory).
func (sn *snapshot) applying(categoryID int64) []Rule {
	anc := sn.rulePath(sn.ancestors[categoryID])
	var out []Rule
	tp := treePath(anc)
	for i := len(tp) - 1; i >= 0; i-- {
		if rules := sn.rules[tp[i]]; len(rules) > 0 {
			out = append(out, rules...)
			break
		}
	}
	for _, r := range sn.rules[SiteCategory] {
		if !siteWide(r) && !slices.ContainsFunc(out, func(x Rule) bool { return x.ID == r.ID }) {
			out = append(out, r)
		}
	}
	if len(anc) > 1 {
		for _, r := range sn.managers(anc[:len(anc)-1]) {
			if !slices.ContainsFunc(out, func(x Rule) bool { return x.ID == r.ID }) {
				out = append(out, r)
			}
		}
	}
	return out
}

// RulesOf returns all rules of one subject (user, group, role, guest, authenticated).
func (s *Service) RulesOf(ctx context.Context, subjectType string, subjectID *int64) ([]Rule, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := []Rule{}
	for _, rules := range sn.rules {
		for _, r := range rules {
			if r.SubjectType == subjectType && (subjectID == nil || (r.SubjectID != nil && *r.SubjectID == *subjectID)) {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// Any reports whether p has want on at least one category.
func (s *Service) Any(ctx context.Context, p *identity.Principal, want Perm) bool {
	sn, err := s.load(ctx)
	if err != nil {
		return false
	}
	for id := range sn.ancestors {
		if s.perms(sn, p, id)&want == want {
			return true
		}
	}
	return false
}

// Filter returns the subset of ids on which p has want.
func (s *Service) Filter(ctx context.Context, p *identity.Principal, ids []int64, want Perm) ([]int64, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if s.perms(sn, p, id)&want == want {
			out = append(out, id)
		}
	}
	return out, nil
}

// PermsMap returns permissions for many categories with a single snapshot.
func (s *Service) PermsMap(ctx context.Context, p *identity.Principal, ids []int64) (map[int64]Perm, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]Perm, len(ids))
	for _, id := range ids {
		out[id] = s.perms(sn, p, id)
	}
	return out, nil
}

// Visible returns the categories on which p may view content. all is true
// for administrators (no restriction needed; ids is nil then). Searches
// restrict their query with it, so that matches someone may see are never
// crowded out by matches they may not see.
func (s *Service) Visible(ctx context.Context, p *identity.Principal) (ids []int64, all bool, err error) {
	return s.WithAny(ctx, p, View)
}

// WithAny returns the categories on which p has at least one of the
// permissions any (for example View|Manage: the categories a picker
// shows), sorted; all is true for administrators (ids is nil then).
func (s *Service) WithAny(ctx context.Context, p *identity.Principal, any Perm) (ids []int64, all bool, err error) {
	if p != nil && p.IsAdmin && p.Via != "apikey" {
		return nil, true, nil
	}
	sn, err := s.load(ctx)
	if err != nil {
		return nil, false, err
	}
	ids = make([]int64, 0, len(sn.ancestors))
	for id := range sn.ancestors {
		if s.perms(sn, p, id)&any != 0 {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids, false, nil
}

// Tokens names who p is for a search index that stores Viewers per
// document: "guest" (everybody), "authenticated", "user:ID", "group:ID",
// "role:ID". nil means no restriction (administrators). A document matches
// when one of its viewers is one of the tokens.
func Tokens(p *identity.Principal) []string {
	if p != nil && p.IsAdmin && p.Via != "apikey" {
		return nil
	}
	out := []string{"guest"}
	if p == nil || p.UserID <= 0 {
		return out
	}
	out = append(out, "authenticated", "user:"+strconv.FormatInt(p.UserID, 10))
	for _, g := range p.Groups {
		out = append(out, "group:"+strconv.FormatInt(g, 10))
	}
	for _, r := range p.Roles {
		out = append(out, "role:"+strconv.FormatInt(r, 10))
	}
	return out
}

// Viewers returns for each category the subjects that may view it (see
// Tokens); administrators are not listed, they see everything. A trashed
// category has no viewers. It is a superset of the exact check in perms
// for API keys, which the search narrows afterwards.
func (s *Service) Viewers(ctx context.Context, ids []int64) (map[int64][]string, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[int64][]string, len(ids))
	for _, id := range ids {
		out[id] = sn.viewers(id)
	}
	return out, nil
}

func (sn *snapshot) viewers(id int64) []string {
	anc, ok := sn.ancestors[id]
	if !ok {
		return []string{}
	}
	for _, cid := range anc {
		if sn.deleted[cid] {
			return []string{}
		}
	}
	internal := sn.level(anc) >= Internal
	seen := map[string]bool{}
	out := []string{}
	for _, r := range sn.applying(id) {
		// the rules that apply here need View; the managers above have
		// everything below
		if r.Effective&View == 0 && (r.CategoryID == anc[len(anc)-1] || r.Effective&Manage == 0 || !sn.managesAbove(r, anc)) {
			continue
		}
		t := subjectToken(r.SubjectType, r.SubjectID)
		// internal and above: never for guests, but a guest rule still
		// applies to everybody signed in
		if t == "guest" && internal {
			t = "authenticated"
		}
		if !seen[t] {
			seen[t] = true
			out = append(out, t)
		}
	}
	slices.Sort(out)
	return out
}

// Rules returns the rules attached directly to categoryID and those that
// apply from above: the rules of the nearest category above with rules
// (when it has none of its own) and those of the managers above.
func (s *Service) Rules(ctx context.Context, categoryID int64) (own []Rule, inherited []Rule, err error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, nil, err
	}
	if _, ok := sn.ancestors[categoryID]; !ok {
		return nil, nil, fmt.Errorf("category %d not found", categoryID)
	}
	own = append([]Rule{}, sn.rules[categoryID]...)
	inherited = []Rule{}
	for _, r := range sn.applying(categoryID) {
		if r.CategoryID != categoryID {
			inherited = append(inherited, r)
		}
	}
	return own, inherited, nil
}

// ParsePerms parses names ("view,edit") or a number into a bitmask.
func ParsePerms(s string) (Perm, error) {
	if n, err := strconv.Atoi(s); err == nil {
		if n < 1 || Perm(n) > All {
			return 0, fmt.Errorf("permissions out of range")
		}
		return Perm(n), nil
	}
	var p Perm
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		found := false
		for b, n := range Names {
			if n == part {
				p |= b
				found = true
			}
		}
		if part == "all" {
			p, found = All, true
		}
		if !found {
			return 0, fmt.Errorf("unknown permission %q", part)
		}
	}
	return p, nil
}

// InstanceRule grants named permissions on one instance of a plugin (an
// element of a type with instance permissions, e.g. a blog).
type InstanceRule struct {
	ID          int64    `json:"id"`
	ElementID   int64    `json:"element_id"`
	SubjectType string   `json:"subject_type"` // user, group, role, authenticated
	SubjectID   *int64   `json:"subject_id"`
	Actions     []string `json:"actions"`
}

// Instance identifies an instance: the element, its type and its category.
type Instance struct {
	ID         int64
	Type       string
	CategoryID int64
}

// InstanceActions returns the instance permissions of p on inst: those
// granted on the instance, those granted on its category (and above), and
// all of them with Manage on its category. Nothing without View on the
// category, in an archived or deleted category, or for API keys without
// Edit or outside their category.
func (s *Service) InstanceActions(ctx context.Context, p *identity.Principal, inst Instance) ([]string, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	return s.instanceActions(sn, p, inst), nil
}

func (s *Service) instanceActions(sn *snapshot, p *identity.Principal, inst Instance) []string {
	if p != nil && p.Ceiling != nil {
		return both(s.instanceActions(sn, own(p), inst), s.instanceActions(sn, p.Ceiling, inst))
	}
	keys := perm.InstanceKeys(inst.Type)
	if len(keys) == 0 || p == nil || (p.UserID <= 0 && !p.IsAdmin) {
		return nil // guests never have instance permissions
	}
	cat := s.perms(sn, p, inst.CategoryID)
	// the instance itself must be visible (its own rights apply)
	if s.elemPerms(sn, p, inst.ID, inst.CategoryID)&View == 0 {
		return nil
	}
	if anc := sn.ancestors[inst.CategoryID]; sn.isArchived(anc) {
		return nil
	}
	if p != nil && p.Via == "apikey" && Perm(p.KeyPerms)&Edit == 0 {
		return nil // API keys need edit permission for named actions (as on categories)
	}
	// administrators and managers of the category (by a rule; the global
	// core.categories.admin is for the structure only) manage its instances
	if cat&Manage != 0 && ((p != nil && p.IsAdmin) || s.manageByRule(sn, p, inst.CategoryID)) {
		return slices.Clone(keys)
	}
	set := map[string]bool{}
	// an instance with own rules: permissions given on the category do not
	// apply, those of the category Website always do
	if ei := sn.elems[inst.ID]; ei == nil || len(ei.rules) == 0 {
		for _, a := range s.actions(sn, p, inst.CategoryID) {
			set[a] = true
		}
	} else if acts := s.actions(sn, p, SiteCategory); len(acts) > 0 {
		for _, a := range acts {
			set[a] = true
		}
	}
	for _, r := range sn.instance[inst.ID] {
		if matches(Rule{SubjectType: r.SubjectType, SubjectID: r.SubjectID}, p) {
			for _, a := range r.Actions {
				set[a] = true
			}
		}
	}
	out := []string{}
	for _, k := range perm.Expand(keysOf(set)) {
		if slices.Contains(keys, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// manageByRule reports whether Manage on the category comes from a rule
// (not only from the global permission core.categories.admin, which is for
// the structure of categories, not their content).
func (s *Service) manageByRule(sn *snapshot, p *identity.Principal, categoryID int64) bool {
	if p != nil && p.Ceiling != nil {
		return s.manageByRule(sn, own(p), categoryID) && s.manageByRule(sn, p.Ceiling, categoryID)
	}
	anc, ok := sn.ancestors[categoryID]
	return ok && sn.grantedPerms(p, anc)&Manage != 0
}

// ManagesByRule reports whether p manages a category through a rule (not
// only through the global core.categories.admin).
func (s *Service) ManagesByRule(ctx context.Context, p *identity.Principal, categoryID int64) bool {
	sn, err := s.load(ctx)
	if err != nil {
		return false
	}
	return s.manageByRule(sn, p, categoryID)
}

// own is p without its ceiling: its own rights, which perms and the other
// checks combine with those of the ceiling (identity.Principal.Ceiling).
func own(p *identity.Principal) *identity.Principal {
	c := *p
	c.Ceiling = nil
	return &c
}

// both are the names in a and in b (sorted, as the checks return them).
func both(a, b []string) []string {
	out := []string{}
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	slices.Sort(out)
	return out
}

func keysOf(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// CanInstance reports whether p has the instance permission action (declared
// with "instance" for the type of inst) on inst.
func (s *Service) CanInstance(ctx context.Context, p *identity.Principal, inst Instance, action string) bool {
	if d, ok := perm.Lookup(action); !ok || d.Instance == "" || d.Instance != inst.Type {
		s.log.Error("instance permission check for a permission not declared for this element type", "permission", action, "type", inst.Type)
		return false
	}
	acts, err := s.InstanceActions(ctx, p, inst)
	if err != nil {
		s.log.Error("acl check failed", "err", err)
		return false
	}
	return slices.Contains(acts, action)
}

// InstanceRules returns the rules of an instance.
func (s *Service) InstanceRules(ctx context.Context, elementID int64) ([]InstanceRule, error) {
	sn, err := s.load(ctx)
	if err != nil {
		return nil, err
	}
	out := slices.Clone(sn.instance[elementID])
	if out == nil {
		out = []InstanceRule{}
	}
	return out, nil
}
