package keys

// Approvals of critical key actions (key management K3b, "k of n"). A
// critical action – renewing the seal, changing a policy – is never done
// at once: it becomes a request. The person who asks confirms it with a
// signature; the policy of the action says how many other people approve
// it (each with a signature), how long it then waits so that anyone who
// may approve can still veto it, and how long the request is valid. When
// all of that is met, the wiki carries out the action in the transaction
// that marks the request done, so it happens exactly once.
//
// The signatures themselves are made by the server (internal/signature);
// this file keeps policies, requests and votes and decides the state.

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// PermApprove is the permission to approve or veto requests of others.
const PermApprove = "core.keys.approve"

// ActionPolicy is the action that changes the policy of another action.
const ActionPolicy = "core.keys.policy"

// Events of the key log for requests.
const (
	EventRequest  = "request"
	EventVote     = "vote"
	EventDone     = "request_done"
	EventVetoed   = "request_vetoed"
	EventFailed   = "request_failed"
	EventExpired  = "request_expired"
	EventCanceled = "request_cancelled"
	EventPolicy   = "policy"
)

// States of a request.
const (
	StateOpen      = "open"      // collects the confirmation and the approvals
	StateWaiting   = "waiting"   // approved; runs at ReadyAt unless vetoed
	StateDone      = "done"      // carried out
	StateVetoed    = "vetoed"    // somebody said no
	StateExpired   = "expired"   // not approved in time
	StateCancelled = "cancelled" // withdrawn
	StateFailed    = "failed"    // carried out, but the action failed (Error)
)

// Votes.
const (
	VoteConfirm = "confirm" // the person who asks
	VoteApprove = "approve"
	VoteVeto    = "veto"
)

// Bounds limit what a policy may ask; they are limits of the expert
// settings (core.keys.*), set by the app (Registry.SetBounds).
type Bounds struct {
	Approvals  int // most approvals of others
	WaitHours  int // longest waiting time
	ValidHours int // longest validity of a request
	Entries    int // most people, groups and roles each among the approvers
	Listed     int // most requests in a list
}

// DefaultBounds are the bounds without settings.
var DefaultBounds = Bounds{Approvals: 20, WaitHours: 720, ValidHours: 720, Entries: 50, Listed: 200}

// Policy says what a critical action needs.
type Policy struct {
	Action string `json:"action"`
	// Approvals of other people (the person who asks never counts).
	Approvals int `json:"approvals"`
	// WaitHours: after the last approval the request waits this long;
	// until then anyone who may approve can veto it.
	WaitHours int `json:"wait_hours"`
	// ValidHours: an open request ends after this long.
	ValidHours int `json:"valid_hours"`
	// Require is what every vote is signed with: "advanced" (any advanced
	// method), "qualified", or the id of a method (e.g. signature.passkey).
	Require string `json:"require"`
	// Approvers narrows who may approve; empty: everybody with
	// core.keys.approve.
	Approvers Approvers `json:"approvers"`
	// Mode is how approvals are counted: ModeKOfN (any Approvals of the
	// Approvers, in any order) or ModeChain (every step of Chain in turn).
	Mode string `json:"mode,omitempty"`
	// Chain are the steps of ModeChain in their order; in each step one of
	// its people, groups or roles approves. Approvals is its length.
	Chain     []Approvers `json:"chain,omitempty"`
	ChangedAt *time.Time  `json:"changed_at,omitempty"`
	ChangedBy *int64      `json:"changed_by,omitempty"`
}

// Modes of a policy.
const (
	ModeKOfN  = "k_of_n" // any k of the approvers, in any order (also "")
	ModeChain = "chain"  // a fixed order: one step after the other
)

// IsChain reports whether p approves in a fixed order.
func (p Policy) IsChain() bool { return p.Mode == ModeChain }

// Participants are everybody who may vote on a request under p (approve
// their step or veto): the approvers, or all steps of the chain.
func (p Policy) Participants() Approvers {
	if !p.IsChain() {
		return p.Approvers
	}
	var all Approvers
	for _, st := range p.Chain {
		all.Users = append(all.Users, st.Users...)
		all.Roles = append(all.Roles, st.Roles...)
		for _, g := range st.Groups {
			all.Groups = append(all.Groups, GroupMin{ID: g.ID})
		}
	}
	return all
}

// normalized gives a policy its canonical form: the mode spelled out, the
// lists sorted, the approvals of a chain its length.
func (p Policy) normalized() Policy {
	if p.Mode == "" {
		p.Mode = ModeKOfN
	}
	p.Approvers = p.Approvers.sorted()
	if p.IsChain() {
		steps := make([]Approvers, len(p.Chain))
		for i, st := range p.Chain {
			steps[i] = st.sorted()
		}
		p.Chain, p.Approvals, p.Approvers = steps, len(steps), Approvers{}
	} else {
		p.Chain = nil
	}
	return p
}

// DefaultPolicy is the template "single person": no approvals of others,
// the signed confirmation of the person who asks is enough.
func DefaultPolicy(action string) Policy {
	return Policy{Action: action, Approvals: 0, WaitHours: 0, ValidHours: 72, Require: "advanced", Mode: ModeKOfN}
}

// requireRank orders signature requirements: qualified above a named
// method above any advanced method.
func requireRank(req string) int {
	switch req {
	case "qualified":
		return 3
	case "advanced":
		return 1
	}
	return 2
}

// Weaker reports whether p asks less than old in any way: fewer approvals,
// a shorter wait, a longer validity or a weaker signature. Such a change
// needs the approvals of the old policy; a stronger one applies at once.
func (p Policy) Weaker(old Policy) bool {
	p, old = p.normalized(), old.normalized()
	// another mode counts another way: never taken as stronger. A chain is
	// stronger only when it keeps every step of the old one in its place
	// and adds steps at the end.
	if p.Mode != old.Mode {
		return true
	}
	if p.IsChain() && !chainExtends(p.Chain, old.Chain) {
		return true
	}
	return p.Approvals < old.Approvals || p.WaitHours < old.WaitHours || p.ValidHours > old.ValidHours ||
		requireRank(p.Require) < requireRank(old.Require) ||
		(requireRank(p.Require) == 2 && requireRank(old.Require) == 2 && p.Require != old.Require) ||
		p.Approvers.broader(old.Approvers)
}

// chainExtends reports whether steps begins with old, step by step.
func chainExtends(steps, old []Approvers) bool {
	if len(steps) < len(old) {
		return false
	}
	for i, st := range old {
		if !sameApprovers(steps[i], st) {
			return false
		}
	}
	return true
}

func sameApprovers(a, b Approvers) bool {
	a, b = a.sorted(), b.sorted()
	return slices.Equal(a.Users, b.Users) && slices.Equal(a.Roles, b.Roles) && slices.Equal(a.Groups, b.Groups)
}

// Validate checks the numbers within b and the form of the requirement.
func (p Policy) Validate(b Bounds) error {
	switch p.Mode {
	case "", ModeKOfN:
	case ModeChain:
		if len(p.Chain) == 0 || len(p.Chain) > b.Approvals {
			return apperr.BadRequest("a fixed order needs 1 to %d steps", b.Approvals)
		}
		for _, st := range p.Chain {
			if st.Empty() {
				return apperr.BadRequest("every step of the order names who approves")
			}
			for _, g := range st.Groups {
				if g.Min != 0 {
					return apperr.BadRequest("a step approves with one person: no minimum per group")
				}
			}
			if err := st.validate(1, b.Entries); err != nil {
				return err
			}
		}
	default:
		return apperr.BadRequest("unknown mode %q", p.Mode)
	}
	if p.Approvals < 0 || p.Approvals > b.Approvals {
		return apperr.BadRequest("approvals must be between 0 and %d", b.Approvals)
	}
	if p.WaitHours < 0 || p.WaitHours > b.WaitHours {
		return apperr.BadRequest("the waiting time must be between 0 and %d hours", b.WaitHours)
	}
	if p.ValidHours < 1 || p.ValidHours > b.ValidHours {
		return apperr.BadRequest("the validity must be between 1 and %d hours", b.ValidHours)
	}
	if p.Require == "" || len(p.Require) > 100 || strings.ContainsAny(p.Require, " /") {
		return apperr.BadRequest("the signature requirement is not valid")
	}
	return p.Approvers.validate(p.Approvals, b.Entries)
}

// Approvers narrows who may approve the requests of an action: listed
// people, members of listed groups (each with a minimum of approvals from
// it, e.g. "1 from IT and 1 from data protection") and holders of listed
// roles. Everybody also needs core.keys.approve. Empty: all who have it.
type Approvers struct {
	Users  []int64    `json:"users,omitempty"`
	Groups []GroupMin `json:"groups,omitempty"`
	Roles  []int64    `json:"roles,omitempty"`
}

// GroupMin is a group of approvers and how many approvals must come from
// its members (0: members may approve, no minimum).
type GroupMin struct {
	ID  int64 `json:"id"`
	Min int   `json:"min"`
}

// sorted returns a in a fixed order (what is signed does not depend on the
// order of the form).
func (a Approvers) sorted() Approvers {
	out := Approvers{Users: slices.Sorted(slices.Values(a.Users)), Roles: slices.Sorted(slices.Values(a.Roles)), Groups: slices.Clone(a.Groups)}
	slices.SortFunc(out.Groups, func(x, y GroupMin) int { return cmp.Compare(x.ID, y.ID) })
	return out
}

// Empty reports whether everybody with core.keys.approve may approve.
func (a Approvers) Empty() bool { return len(a.Users) == 0 && len(a.Groups) == 0 && len(a.Roles) == 0 }

func (a Approvers) groupIDs() []int64 {
	out := make([]int64, len(a.Groups))
	for i, g := range a.Groups {
		out[i] = g.ID
	}
	return out
}

func (a Approvers) validate(approvals, entries int) error {
	if len(a.Users) > entries || len(a.Groups) > entries || len(a.Roles) > entries {
		return apperr.BadRequest("at most %d people, groups and roles each may approve", entries)
	}
	sum := 0
	for _, list := range [][]int64{a.Users, a.groupIDs(), a.Roles} {
		seen := map[int64]bool{}
		for _, id := range list {
			if id <= 0 || seen[id] {
				return apperr.BadRequest("the approvers are not valid")
			}
			seen[id] = true
		}
	}
	for _, g := range a.Groups {
		if g.Min < 0 || g.Min > approvals {
			return apperr.BadRequest("the approvers are not valid")
		}
		sum += g.Min
	}
	if sum > approvals {
		return apperr.BadRequest("the minimums of the groups (%d) are more than the approvals (%d)", sum, approvals)
	}
	return nil
}

// broader reports whether a lets more people approve, or asks less of a
// group, than old: everybody instead of a list, a person, group or role
// that was not listed, or a lower minimum of a group.
func (a Approvers) broader(old Approvers) bool {
	if old.Empty() {
		return false
	}
	if a.Empty() {
		return true
	}
	for _, id := range a.Users {
		if !slices.Contains(old.Users, id) {
			return true
		}
	}
	for _, id := range a.Roles {
		if !slices.Contains(old.Roles, id) {
			return true
		}
	}
	mins := map[int64]int{}
	for _, g := range a.Groups {
		mins[g.ID] = g.Min
	}
	for _, g := range a.Groups {
		if !slices.ContainsFunc(old.Groups, func(o GroupMin) bool { return o.ID == g.ID }) {
			return true
		}
	}
	for _, o := range old.Groups {
		if m, ok := mins[o.ID]; (!ok && o.Min > 0) || (ok && m < o.Min) {
			return true
		}
	}
	return false
}

// Action is a critical action that runs only through an approved request.
type Action struct {
	// Check validates the parameters of a new request and returns them in
	// their canonical form (what every vote signs).
	Check func(ctx context.Context, q db.Querier, params json.RawMessage) (json.RawMessage, error)
	// Run carries the action out in tx, the transaction that marks the
	// request done (req.Params are the checked parameters).
	Run func(ctx context.Context, tx pgx.Tx, req *Request) error
}

// RequestEvent tells about a step of a request inside its transaction (for
// notifications): "request", "vote", "done", "vetoed", "failed", "expired",
// "cancelled".
type RequestEvent func(ctx context.Context, tx pgx.Tx, r *Request, event string) error

// RegisterAction makes id a critical action (core only: plugins ask the
// core for these actions, never register their own yet).
func (r *Registry) RegisterAction(id string, a Action) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.actions == nil {
		r.actions = map[string]Action{}
	}
	r.actions[id] = a
}

// SetBounds sets where the bounds of policies come from (the limits of the
// expert settings).
func (r *Registry) SetBounds(fn func() Bounds) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bounds = fn
}

// Bounds returns the bounds of policies now.
func (r *Registry) Bounds() Bounds {
	r.mu.Lock()
	fn := r.bounds
	r.mu.Unlock()
	if fn == nil {
		return DefaultBounds
	}
	return fn()
}

// SetRequestEvents sets what happens at each step of a request.
func (r *Registry) SetRequestEvents(fn RequestEvent) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.onRequest = fn
}

func (r *Registry) action(id string) (Action, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.actions[id]
	return a, ok
}

// Actions lists the critical actions, sorted.
func (r *Registry) Actions() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.actions))
	for id := range r.actions {
		out = append(out, id)
	}
	slices.Sort(out)
	return out
}

func (r *Registry) event(ctx context.Context, tx pgx.Tx, req *Request, ev string) error {
	r.mu.Lock()
	fn := r.onRequest
	r.mu.Unlock()
	if fn == nil {
		return nil
	}
	return fn(ctx, tx, req, ev)
}

const policyCols = `action, approvals, wait_hours, valid_hours, require, approvers, mode, chain, changed_at, changed_by`

// PolicyOf returns the policy of action (the default without a row).
func PolicyOf(ctx context.Context, q db.Querier, action string) (Policy, error) {
	var p Policy
	var at time.Time
	err := q.QueryRow(ctx, `SELECT `+policyCols+` FROM key_policies WHERE action=$1`, action).
		Scan(&p.Action, &p.Approvals, &p.WaitHours, &p.ValidHours, &p.Require, &p.Approvers, &p.Mode, &p.Chain, &at, &p.ChangedBy)
	if errors.Is(err, pgx.ErrNoRows) {
		return DefaultPolicy(action), nil
	}
	p.ChangedAt = &at
	return p, err
}

// Policies returns the policy of every critical action.
func (r *Registry) Policies(ctx context.Context, q db.Querier) ([]Policy, error) {
	out := []Policy{}
	for _, id := range r.Actions() {
		if id == ActionPolicy {
			continue // a change of a policy follows the policy it changes
		}
		p, err := PolicyOf(ctx, q, id)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// eligibleSQL selects the enabled accounts that hold core.keys.approve
// (or an administrator role), directly or through a group, and – unless the
// lists are empty ($5) – are listed, are in a listed group or hold a listed
// role. Parameters: $1 the permission, $2 users, $3 groups, $4 roles, $5
// whether the lists are empty.
const eligibleSQL = `SELECT u.id FROM users u
	WHERE NOT u.disabled AND (
		EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
			WHERE ur.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions)))
		OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles r ON r.id = gr.role_id
			WHERE ug.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions))))
	AND ($5 OR u.id = ANY($2)
		OR EXISTS (SELECT 1 FROM user_groups ug WHERE ug.user_id = u.id AND ug.group_id = ANY($3))
		OR EXISTS (SELECT 1 FROM user_roles ur WHERE ur.user_id = u.id AND ur.role_id = ANY($4))
		OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id
			WHERE ug.user_id = u.id AND gr.role_id = ANY($4)))`

func (a Approvers) args() []any {
	users, roles := a.Users, a.Roles
	if users == nil {
		users = []int64{}
	}
	if roles == nil {
		roles = []int64{}
	}
	return []any{PermApprove, users, a.groupIDs(), roles, a.Empty()}
}

// Eligible counts the people who may approve under a, in all and per
// listed group.
func Eligible(ctx context.Context, q db.Querier, a Approvers) (int, map[int64]int, error) {
	var n int
	if err := q.QueryRow(ctx, `SELECT count(*) FROM (`+eligibleSQL+`) e`, a.args()...).Scan(&n); err != nil {
		return 0, nil, err
	}
	per := map[int64]int{}
	if len(a.Groups) == 0 {
		return n, per, nil
	}
	rows, err := q.Query(ctx, `SELECT ug.group_id, count(*) FROM (`+eligibleSQL+`) e
		JOIN user_groups ug ON ug.user_id = e.id AND ug.group_id = ANY($3) GROUP BY ug.group_id`, a.args()...)
	if err != nil {
		return 0, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var g int64
		var c int
		if err := rows.Scan(&g, &c); err != nil {
			return 0, nil, err
		}
		per[g] = c
	}
	return n, per, rows.Err()
}

// ApproverNames returns the names of the people, groups and roles the
// policies list (for display), each by id.
func ApproverNames(ctx context.Context, q db.Querier, ps []Policy) (map[string]map[int64]string, error) {
	var users, groups, roles []int64
	for _, p := range ps {
		all := p.Participants()
		users = append(users, all.Users...)
		groups = append(groups, all.groupIDs()...)
		roles = append(roles, all.Roles...)
	}
	out := map[string]map[int64]string{"users": {}, "groups": {}, "roles": {}}
	for kind, query := range map[string]string{
		"users":  `SELECT id, COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id = ANY($1)`,
		"groups": `SELECT id, name FROM groups WHERE id = ANY($1)`,
		"roles":  `SELECT id, name FROM roles WHERE id = ANY($1)`,
	} {
		ids := map[string][]int64{"users": users, "groups": groups, "roles": roles}[kind]
		if len(ids) == 0 {
			continue
		}
		rows, err := q.Query(ctx, query, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var n string
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return nil, err
			}
			out[kind][id] = n
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// EligibleIDs lists the accounts that may approve under a.
func EligibleIDs(ctx context.Context, q db.Querier, a Approvers) ([]int64, error) {
	rows, err := q.Query(ctx, eligibleSQL+` ORDER BY u.id`, a.args()...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// MayVote checks that uid may cast vote (approve or veto) on req: in a
// fixed order only the people of the step whose turn it is approve; anyone
// of any step may veto. Otherwise the approvers of the policy.
func MayVote(ctx context.Context, q db.Querier, req *Request, vote string, uid int64) error {
	who := req.Policy.Participants()
	if req.Policy.IsChain() && vote == VoteApprove {
		step := req.Approvals()
		if step >= len(req.Policy.Chain) {
			return apperr.Conflict("this request is approved already")
		}
		who = req.Policy.Chain[step]
	}
	ok, err := MayApprove(ctx, q, who, uid)
	if err != nil {
		return err
	}
	if !ok {
		if req.Policy.IsChain() && vote == VoteApprove {
			return apperr.Forbidden("it is not your turn to approve this request")
		}
		return apperr.Forbidden("you are not among the approvers of this action")
	}
	return nil
}

// MayApprove reports whether the account uid may approve or veto under a.
func MayApprove(ctx context.Context, q db.Querier, a Approvers, uid int64) (bool, error) {
	var ok bool
	err := q.QueryRow(ctx, `SELECT EXISTS (`+eligibleSQL+` AND u.id = $6)`, append(a.args(), uid)...).Scan(&ok)
	return ok, err
}

// checkApprovers makes sure that the listed people, groups and roles
// exist; groups of categories do not approve key actions.
func checkApprovers(ctx context.Context, q db.Querier, a Approvers) error {
	var users, groups, roles int
	if err := q.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM users WHERE id = ANY($1)),
		(SELECT count(*) FROM groups WHERE id = ANY($2) AND category_id IS NULL),
		(SELECT count(*) FROM roles WHERE id = ANY($3))`, a.args()[1], a.groupIDs(), a.args()[3]).Scan(&users, &groups, &roles); err != nil {
		return err
	}
	if users != len(a.Users) || groups != len(a.Groups) || roles != len(a.Roles) {
		return apperr.BadRequest("an approver does not exist (or is a group of a category)")
	}
	return nil
}

// Reachable reports whether p can be met with the people there are today:
// the person who asks never approves, so one more than the approvals must
// be able to approve, and every group must have as many people who may
// approve as its minimum (protection against locking everybody out).
func Reachable(ctx context.Context, q db.Querier, p Policy) error {
	if p.IsChain() {
		// every step needs somebody who may approve
		for i, st := range p.Chain {
			if err := checkApprovers(ctx, q, st); err != nil {
				return err
			}
			n, _, err := Eligible(ctx, q, st)
			if err != nil {
				return err
			}
			if n == 0 {
				return apperr.BadRequest("this policy cannot be met: nobody may approve step %d", i+1)
			}
		}
		return nil
	}
	if err := checkApprovers(ctx, q, p.Approvers); err != nil {
		return err
	}
	if p.Approvals == 0 {
		return nil
	}
	n, per, err := Eligible(ctx, q, p.Approvers)
	if err != nil {
		return err
	}
	if n < p.Approvals+1 {
		return apperr.BadRequest("this policy cannot be met: it needs %d people who may approve, there are %d", p.Approvals+1, n)
	}
	for _, g := range p.Approvers.Groups {
		if per[g.ID] < g.Min {
			return apperr.BadRequest("this policy cannot be met: a group needs %d approvals, but only %d of its members may approve", g.Min, per[g.ID])
		}
	}
	return nil
}

// policyParams are the parameters of the action core.keys.policy.
type policyParams struct {
	Action string `json:"action"`
	Policy Policy `json:"policy"`
}

// RegisterPolicyAction makes policy changes a critical action.
func (r *Registry) RegisterPolicyAction() {
	r.RegisterAction(ActionPolicy, Action{
		Check: func(ctx context.Context, q db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			var in policyParams
			if err := json.Unmarshal(raw, &in); err != nil {
				return nil, apperr.BadRequest("invalid parameters")
			}
			if _, ok := r.action(in.Action); !ok || in.Action == ActionPolicy {
				return nil, apperr.BadRequest("unknown action %q", in.Action)
			}
			p := Policy{Action: in.Action, Approvals: in.Policy.Approvals, WaitHours: in.Policy.WaitHours, ValidHours: in.Policy.ValidHours, Require: in.Policy.Require,
				Approvers: in.Policy.Approvers, Mode: in.Policy.Mode, Chain: in.Policy.Chain}
			if err := p.Validate(r.Bounds()); err != nil {
				return nil, err
			}
			p = p.normalized()
			if err := Reachable(ctx, q, p); err != nil {
				return nil, err
			}
			return json.Marshal(policyParams{Action: in.Action, Policy: p})
		},
		Run: func(ctx context.Context, tx pgx.Tx, req *Request) error {
			var in policyParams
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return err
			}
			return savePolicy(ctx, tx, in.Policy, req.RequestedBy)
		},
	})
}

// savePolicy writes p, changed by the account by, and logs it.
func savePolicy(ctx context.Context, tx pgx.Tx, p Policy, by int64) error {
	p = p.normalized()
	chain := p.Chain
	if chain == nil {
		chain = []Approvers{}
	}
	if _, err := tx.Exec(ctx, `INSERT INTO key_policies(action, approvals, wait_hours, valid_hours, require, approvers, mode, chain, changed_at, changed_by)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,now(),NULLIF($9::bigint, 0))
		ON CONFLICT (action) DO UPDATE SET approvals=EXCLUDED.approvals, wait_hours=EXCLUDED.wait_hours,
			valid_hours=EXCLUDED.valid_hours, require=EXCLUDED.require, approvers=EXCLUDED.approvers,
			mode=EXCLUDED.mode, chain=EXCLUDED.chain, changed_at=now(), changed_by=EXCLUDED.changed_by`,
		p.Action, p.Approvals, p.WaitHours, p.ValidHours, p.Require, p.Approvers, p.Mode, chain, by); err != nil {
		return err
	}
	return AppendLog(ctx, tx, EventPolicy, p.Action, map[string]any{"approvals": p.Approvals, "wait_hours": p.WaitHours, "valid_hours": p.ValidHours,
		"require": p.Require, "approvers": p.Approvers, "mode": p.Mode, "chain": chain})
}

// Strengthen saves a policy that asks at least as much as the current one
// at once (a weaker one goes through a request; see Policy.Weaker).
func (r *Registry) Strengthen(ctx context.Context, tx pgx.Tx, p Policy) error {
	if _, ok := r.action(p.Action); !ok || p.Action == ActionPolicy {
		return apperr.BadRequest("unknown action %q", p.Action)
	}
	if err := p.Validate(r.Bounds()); err != nil {
		return err
	}
	p = p.normalized()
	old, err := PolicyOf(ctx, tx, p.Action)
	if err != nil {
		return err
	}
	if p.Weaker(old) {
		return apperr.Conflict("this change weakens the policy and needs approval")
	}
	if err := Reachable(ctx, tx, p); err != nil {
		return err
	}
	return savePolicy(ctx, tx, p, principal(ctx))
}

// Request is a request for a critical action.
type Request struct {
	ID          int64           `json:"id"`
	Action      string          `json:"action"`
	Params      json.RawMessage `json:"params"`
	Policy      Policy          `json:"policy"`
	RequestedBy int64           `json:"requested_by"`
	// RequestedByName is the name of the person who asked (for display).
	RequestedByName string     `json:"requested_by_name"`
	CreatedAt       time.Time  `json:"created_at"`
	ExpiresAt       time.Time  `json:"expires_at"`
	State           string     `json:"state"`
	ReadyAt         *time.Time `json:"ready_at,omitempty"`
	FinishedAt      *time.Time `json:"finished_at,omitempty"`
	Error           string     `json:"error,omitempty"`
	Votes           []Vote     `json:"votes"`
}

// Vote is one signed vote on a request.
type Vote struct {
	UserID      int64  `json:"user_id"`
	Name        string `json:"name"` // of the person (for display)
	Vote        string `json:"vote"`
	SignatureID int64  `json:"signature_id"`
	// Groups the voter was in at the vote (for the minimums per group).
	Groups []int64   `json:"groups"`
	At     time.Time `json:"at"`
}

// Record is what every vote on the request signs: the request as it was
// made (action, parameters, policy, who asked, when) and the vote.
func (q *Request) Record(vote string, voter int64) map[string]any {
	return map[string]any{
		"purpose": "core.keys.request", "request": q.ID, "action": q.Action, "params": q.Params,
		"policy": map[string]any{"approvals": q.Policy.Approvals, "wait_hours": q.Policy.WaitHours, "valid_hours": q.Policy.ValidHours, "require": q.Policy.Require,
			"approvers": q.Policy.Approvers, "mode": q.Policy.Mode, "chain": q.Policy.Chain},
		"requested_by": q.RequestedBy, "created_at": q.CreatedAt.UTC().Format(time.RFC3339Nano),
		"vote": vote, "voter": voter,
	}
}

// Approvals counts the approvals of others.
func (q *Request) Approvals() int {
	n := 0
	for _, v := range q.Votes {
		if v.Vote == VoteApprove {
			n++
		}
	}
	return n
}

// Approved reports whether the approvals meet the policy: enough in all,
// and from every listed group at least its minimum.
func (q *Request) Approved() bool {
	if q.Policy.IsChain() {
		return q.Approvals() >= len(q.Policy.Chain)
	}
	if q.Approvals() < q.Policy.Approvals {
		return false
	}
	for _, g := range q.Policy.Approvers.Groups {
		n := 0
		for _, v := range q.Votes {
			if v.Vote == VoteApprove && slices.Contains(v.Groups, g.ID) {
				n++
			}
		}
		if n < g.Min {
			return false
		}
	}
	return true
}

// Confirmed reports whether the person who asks has confirmed.
func (q *Request) Confirmed() bool {
	return slices.ContainsFunc(q.Votes, func(v Vote) bool { return v.Vote == VoteConfirm })
}

// Open reports whether votes are still taken.
func (q *Request) Open() bool { return q.State == StateOpen || q.State == StateWaiting }

const requestCols = `id, action, params, policy, requested_by, created_at, expires_at, state, ready_at, finished_at, error`

func scanRequest(row pgx.Row) (*Request, error) {
	var q Request
	var pol []byte
	if err := row.Scan(&q.ID, &q.Action, &q.Params, &pol, &q.RequestedBy, &q.CreatedAt, &q.ExpiresAt, &q.State, &q.ReadyAt, &q.FinishedAt, &q.Error); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(pol, &q.Policy); err != nil {
		return nil, err
	}
	return &q, nil
}

func loadVotes(ctx context.Context, q db.Querier, reqs []*Request) error {
	if len(reqs) == 0 {
		return nil
	}
	ids := make([]int64, len(reqs))
	by := map[int64]*Request{}
	for i, r := range reqs {
		ids[i] = r.ID
		r.Votes = []Vote{}
		by[r.ID] = r
	}
	rows, err := q.Query(ctx, `SELECT request_id, user_id, vote, signature_id, groups, at FROM key_votes WHERE request_id = ANY($1) ORDER BY at, user_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var v Vote
		if err := rows.Scan(&id, &v.UserID, &v.Vote, &v.SignatureID, &v.Groups, &v.At); err != nil {
			return err
		}
		by[id].Votes = append(by[id].Votes, v)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return fillNames(ctx, q, reqs)
}

// fillNames adds the names of the people who asked and voted, in one query.
func fillNames(ctx context.Context, q db.Querier, reqs []*Request) error {
	ids := []int64{}
	for _, r := range reqs {
		ids = append(ids, r.RequestedBy)
		for _, v := range r.Votes {
			ids = append(ids, v.UserID)
		}
	}
	rows, err := q.Query(ctx, `SELECT id, COALESCE(NULLIF(display_name, ''), username) FROM users WHERE id = ANY($1)`, ids)
	if err != nil {
		return err
	}
	names := map[int64]string{}
	for rows.Next() {
		var id int64
		var n string
		if err := rows.Scan(&id, &n); err != nil {
			rows.Close()
			return err
		}
		names[id] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, r := range reqs {
		r.RequestedByName = names[r.RequestedBy]
		for i := range r.Votes {
			r.Votes[i].Name = names[r.Votes[i].UserID]
		}
	}
	return nil
}

// GetRequest returns a request with its votes; lock holds it for tx.
func GetRequest(ctx context.Context, q db.Querier, id int64, lock bool) (*Request, error) {
	sql := `SELECT ` + requestCols + ` FROM key_requests WHERE id=$1`
	if lock {
		sql += ` FOR UPDATE`
	}
	r, err := scanRequest(q.QueryRow(ctx, sql, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, apperr.NotFound("request")
	}
	if err != nil {
		return nil, err
	}
	return r, loadVotes(ctx, q, []*Request{r})
}

// ListRequests returns the newest requests (open ones first).
func ListRequests(ctx context.Context, q db.Querier, limit int) ([]*Request, error) {
	if limit <= 0 {
		limit = DefaultBounds.Listed
	}
	rows, err := q.Query(ctx, `SELECT `+requestCols+` FROM key_requests
		ORDER BY (state IN ('open','waiting')) DESC, id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (*Request, error) { return scanRequest(row) })
	if err != nil {
		return nil, err
	}
	return out, loadVotes(ctx, q, out)
}

// NewRequest makes a request for action with params by the caller; the
// policy that applies is fixed with it. For a change of a policy that is
// the current policy of the action it changes.
func (r *Registry) NewRequest(ctx context.Context, tx pgx.Tx, action string, params json.RawMessage) (*Request, error) {
	uid := principal(ctx)
	if uid == 0 {
		return nil, apperr.ErrUnauthorized
	}
	a, ok := r.action(action)
	if !ok {
		return nil, apperr.BadRequest("unknown action %q", action)
	}
	if len(params) == 0 {
		params = json.RawMessage(`{}`)
	}
	canon, err := a.Check(ctx, tx, params)
	if err != nil {
		return nil, err
	}
	governs := action
	if action == ActionPolicy {
		var pp policyParams
		if err := json.Unmarshal(canon, &pp); err != nil {
			return nil, err
		}
		governs = pp.Action
	}
	pol, err := PolicyOf(ctx, tx, governs)
	if err != nil {
		return nil, err
	}
	pol.ChangedAt, pol.ChangedBy = nil, nil
	polJSON, err := json.Marshal(pol)
	if err != nil {
		return nil, err
	}
	var id int64
	if err := tx.QueryRow(ctx, `INSERT INTO key_requests(action, params, policy, requested_by, expires_at)
		VALUES ($1,$2,$3,$4, now() + make_interval(hours => $5)) RETURNING id`, action, canon, polJSON, uid, pol.ValidHours).Scan(&id); err != nil {
		return nil, err
	}
	req, err := GetRequest(ctx, tx, id, false)
	if err != nil {
		return nil, err
	}
	if err := AppendLog(ctx, tx, EventRequest, action, map[string]any{"request": id, "params": canon, "approvals": pol.Approvals, "wait_hours": pol.WaitHours}); err != nil {
		return nil, err
	}
	return req, r.event(ctx, tx, req, "request")
}

// AddVote stores the signed vote of the caller on req (held with
// GetRequest(…, true) in tx) and moves the request on: a veto ends it; the
// confirmation and enough approvals let it wait, or run at once without a
// waiting time. Who may vote is checked by the caller of AddVote (the
// person who asks confirms, others need core.keys.approve).
func (r *Registry) AddVote(ctx context.Context, tx pgx.Tx, req *Request, vote string, signatureID int64) error {
	uid := principal(ctx)
	if uid == 0 {
		return apperr.ErrUnauthorized
	}
	if !req.Open() || (req.State == StateOpen && time.Now().After(req.ExpiresAt)) {
		return apperr.Conflict("this request is closed")
	}
	switch vote {
	case VoteConfirm:
		if uid != req.RequestedBy {
			return apperr.Forbidden("only the person who asked confirms a request")
		}
	case VoteApprove, VoteVeto:
		if uid == req.RequestedBy {
			return apperr.Forbidden("the person who asked cannot approve or veto the own request")
		}
		if vote == VoteApprove && req.State != StateOpen {
			return apperr.Conflict("this request is approved already")
		}
		if err := MayVote(ctx, tx, req, vote, uid); err != nil {
			return err
		}
	default:
		return apperr.BadRequest("unknown vote %q", vote)
	}
	// the groups of the voter now count for the minimums of the policy
	var groups []int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(array_agg(group_id ORDER BY group_id), '{}') FROM user_groups WHERE user_id=$1`, uid).Scan(&groups); err != nil {
		return err
	}
	tag, err := tx.Exec(ctx, `INSERT INTO key_votes(request_id, user_id, vote, signature_id, groups) VALUES ($1,$2,$3,$4,$5) ON CONFLICT DO NOTHING`, req.ID, uid, vote, signatureID, groups)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("you have voted on this request already")
	}
	req.Votes = append(req.Votes, Vote{UserID: uid, Vote: vote, SignatureID: signatureID, Groups: groups, At: time.Now()})
	if err := AppendLog(ctx, tx, EventVote, req.Action, map[string]any{"request": req.ID, "vote": vote, "signature": signatureID}); err != nil {
		return err
	}
	if err := r.event(ctx, tx, req, "vote"); err != nil {
		return err
	}
	if vote == VoteVeto {
		return r.finish(ctx, tx, req, StateVetoed, "")
	}
	if req.State != StateOpen || !req.Confirmed() || !req.Approved() {
		return nil
	}
	if req.Policy.WaitHours == 0 {
		return r.run(ctx, tx, req)
	}
	ready := time.Now().Add(time.Duration(req.Policy.WaitHours) * time.Hour)
	if _, err := tx.Exec(ctx, `UPDATE key_requests SET state=$2, ready_at=$3 WHERE id=$1`, req.ID, StateWaiting, ready); err != nil {
		return err
	}
	req.State, req.ReadyAt = StateWaiting, &ready
	return nil
}

// run carries out an approved request in tx. The action runs in a
// savepoint: when it fails, the request is marked failed with the reason
// and nothing of the action stays.
func (r *Registry) run(ctx context.Context, tx pgx.Tx, req *Request) error {
	a, ok := r.action(req.Action)
	if !ok {
		return r.finish(ctx, tx, req, StateFailed, "the action is not available")
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	if err := a.Run(ctx, sp, req); err != nil {
		_ = sp.Rollback(ctx)
		msg := err.Error()
		var ae *apperr.Error
		if !errors.As(err, &ae) {
			msg = "the action failed"
		}
		return r.finish(ctx, tx, req, StateFailed, msg)
	}
	if err := sp.Commit(ctx); err != nil {
		return err
	}
	return r.finish(ctx, tx, req, StateDone, "")
}

// finish closes a request with state.
func (r *Registry) finish(ctx context.Context, tx pgx.Tx, req *Request, state, reason string) error {
	if _, err := tx.Exec(ctx, `UPDATE key_requests SET state=$2, finished_at=now(), error=$3 WHERE id=$1`, req.ID, state, reason); err != nil {
		return err
	}
	now := time.Now()
	req.State, req.FinishedAt, req.Error = state, &now, reason
	ev := map[string]string{StateDone: EventDone, StateVetoed: EventVetoed, StateFailed: EventFailed, StateExpired: EventExpired, StateCancelled: EventCanceled}[state]
	if err := AppendLog(ctx, tx, ev, req.Action, map[string]any{"request": req.ID, "error": reason}); err != nil {
		return err
	}
	return r.event(ctx, tx, req, state)
}

// Cancel withdraws an open or waiting request (held in tx).
func (r *Registry) Cancel(ctx context.Context, tx pgx.Tx, req *Request) error {
	if !req.Open() {
		return apperr.Conflict("this request is closed")
	}
	return r.finish(ctx, tx, req, StateCancelled, "")
}

// RunDue carries out the waiting requests whose time has come and ends
// the open ones that are no longer valid; each in its own transaction, so
// one failure does not hold up the others. Safe to run on every node at
// once: a request is held while it is handled and its state checked again.
func (r *Registry) RunDue(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx, `SELECT id FROM key_requests
		WHERE (state='waiting' AND ready_at <= now()) OR (state='open' AND expires_at <= now())
		ORDER BY id LIMIT 100`)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return err
	}
	for _, id := range ids {
		err := db.Tx(ctx, pool, func(tx pgx.Tx) error {
			req, err := GetRequest(ctx, tx, id, true)
			if err != nil {
				return err
			}
			switch {
			case req.State == StateWaiting && req.ReadyAt != nil && !req.ReadyAt.After(time.Now()):
				return r.run(ctx, tx, req)
			case req.State == StateOpen && !req.ExpiresAt.After(time.Now()):
				return r.finish(ctx, tx, req, StateExpired, "")
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// principal is the account of the caller (0: none, e.g. the CLI without --as).
func principal(ctx context.Context) int64 {
	if p := identity.From(ctx); p != nil {
		return p.UserID
	}
	return 0
}
