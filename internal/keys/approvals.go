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

// Limits of a policy (also checked by the table).
const (
	MaxApprovals  = 20
	MaxWaitHours  = 720
	MaxValidHours = 720
)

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
	Require   string     `json:"require"`
	ChangedAt *time.Time `json:"changed_at,omitempty"`
	ChangedBy *int64     `json:"changed_by,omitempty"`
}

// DefaultPolicy is the template "single person": no approvals of others,
// the signed confirmation of the person who asks is enough.
func DefaultPolicy(action string) Policy {
	return Policy{Action: action, Approvals: 0, WaitHours: 0, ValidHours: 72, Require: "advanced"}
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
	return p.Approvals < old.Approvals || p.WaitHours < old.WaitHours || p.ValidHours > old.ValidHours ||
		requireRank(p.Require) < requireRank(old.Require) ||
		(requireRank(p.Require) == 2 && requireRank(old.Require) == 2 && p.Require != old.Require)
}

// Validate checks the numbers and the form of the requirement.
func (p Policy) Validate() error {
	if p.Approvals < 0 || p.Approvals > MaxApprovals {
		return apperr.BadRequest("approvals must be between 0 and %d", MaxApprovals)
	}
	if p.WaitHours < 0 || p.WaitHours > MaxWaitHours {
		return apperr.BadRequest("the waiting time must be between 0 and %d hours", MaxWaitHours)
	}
	if p.ValidHours < 1 || p.ValidHours > MaxValidHours {
		return apperr.BadRequest("the validity must be between 1 and %d hours", MaxValidHours)
	}
	if p.Require == "" || len(p.Require) > 100 || strings.ContainsAny(p.Require, " /") {
		return apperr.BadRequest("the signature requirement is not valid")
	}
	return nil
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

const policyCols = `action, approvals, wait_hours, valid_hours, require, changed_at, changed_by`

// PolicyOf returns the policy of action (the default without a row).
func PolicyOf(ctx context.Context, q db.Querier, action string) (Policy, error) {
	var p Policy
	var at time.Time
	err := q.QueryRow(ctx, `SELECT `+policyCols+` FROM key_policies WHERE action=$1`, action).
		Scan(&p.Action, &p.Approvals, &p.WaitHours, &p.ValidHours, &p.Require, &at, &p.ChangedBy)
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

// Approvers counts the people who may approve (enabled accounts with
// core.keys.approve or an administrator role, directly or through a
// group).
func Approvers(ctx context.Context, q db.Querier) (int, error) {
	var n int
	err := q.QueryRow(ctx, `SELECT count(DISTINCT u.id) FROM users u
		WHERE NOT u.disabled AND (
			EXISTS (SELECT 1 FROM user_roles ur JOIN roles r ON r.id = ur.role_id
				WHERE ur.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions)))
			OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles r ON r.id = gr.role_id
				WHERE ug.user_id = u.id AND (r.is_admin OR $1 = ANY(r.permissions))))`, PermApprove).Scan(&n)
	return n, err
}

// Reachable reports whether p can be met with the people there are today:
// the person who asks never approves, so one more than the approvals must
// be able to approve (protection against locking everybody out).
func Reachable(ctx context.Context, q db.Querier, p Policy) error {
	if p.Approvals == 0 {
		return nil
	}
	n, err := Approvers(ctx, q)
	if err != nil {
		return err
	}
	if n < p.Approvals+1 {
		return apperr.BadRequest("this policy cannot be met: it needs %d people who may approve, there are %d", p.Approvals+1, n)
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
			p := Policy{Action: in.Action, Approvals: in.Policy.Approvals, WaitHours: in.Policy.WaitHours, ValidHours: in.Policy.ValidHours, Require: in.Policy.Require}
			if err := p.Validate(); err != nil {
				return nil, err
			}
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
	if _, err := tx.Exec(ctx, `INSERT INTO key_policies(action, approvals, wait_hours, valid_hours, require, changed_at, changed_by)
		VALUES ($1,$2,$3,$4,$5,now(),NULLIF($6::bigint, 0))
		ON CONFLICT (action) DO UPDATE SET approvals=EXCLUDED.approvals, wait_hours=EXCLUDED.wait_hours,
			valid_hours=EXCLUDED.valid_hours, require=EXCLUDED.require, changed_at=now(), changed_by=EXCLUDED.changed_by`,
		p.Action, p.Approvals, p.WaitHours, p.ValidHours, p.Require, by); err != nil {
		return err
	}
	return AppendLog(ctx, tx, EventPolicy, p.Action, map[string]any{"approvals": p.Approvals, "wait_hours": p.WaitHours, "valid_hours": p.ValidHours, "require": p.Require})
}

// Strengthen saves a policy that asks at least as much as the current one
// at once (a weaker one goes through a request; see Policy.Weaker).
func (r *Registry) Strengthen(ctx context.Context, tx pgx.Tx, p Policy) error {
	if _, ok := r.action(p.Action); !ok || p.Action == ActionPolicy {
		return apperr.BadRequest("unknown action %q", p.Action)
	}
	if err := p.Validate(); err != nil {
		return err
	}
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
	UserID      int64     `json:"user_id"`
	Name        string    `json:"name"` // of the person (for display)
	Vote        string    `json:"vote"`
	SignatureID int64     `json:"signature_id"`
	At          time.Time `json:"at"`
}

// Record is what every vote on the request signs: the request as it was
// made (action, parameters, policy, who asked, when) and the vote.
func (q *Request) Record(vote string, voter int64) map[string]any {
	return map[string]any{
		"purpose": "core.keys.request", "request": q.ID, "action": q.Action, "params": q.Params,
		"policy":       map[string]any{"approvals": q.Policy.Approvals, "wait_hours": q.Policy.WaitHours, "valid_hours": q.Policy.ValidHours, "require": q.Policy.Require},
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
	rows, err := q.Query(ctx, `SELECT request_id, user_id, vote, signature_id, at FROM key_votes WHERE request_id = ANY($1) ORDER BY at, user_id`, ids)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id int64
		var v Vote
		if err := rows.Scan(&id, &v.UserID, &v.Vote, &v.SignatureID, &v.At); err != nil {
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

// MaxListedRequests bounds a list of requests.
const MaxListedRequests = 200

// ListRequests returns the newest requests (open ones first).
func ListRequests(ctx context.Context, q db.Querier, limit int) ([]*Request, error) {
	if limit <= 0 || limit > MaxListedRequests {
		limit = MaxListedRequests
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
	default:
		return apperr.BadRequest("unknown vote %q", vote)
	}
	tag, err := tx.Exec(ctx, `INSERT INTO key_votes(request_id, user_id, vote, signature_id) VALUES ($1,$2,$3,$4) ON CONFLICT DO NOTHING`, req.ID, uid, vote, signatureID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return apperr.Conflict("you have voted on this request already")
	}
	req.Votes = append(req.Votes, Vote{UserID: uid, Vote: vote, SignatureID: signatureID, At: time.Now()})
	if err := AppendLog(ctx, tx, EventVote, req.Action, map[string]any{"request": req.ID, "vote": vote, "signature": signatureID}); err != nil {
		return err
	}
	if err := r.event(ctx, tx, req, "vote"); err != nil {
		return err
	}
	if vote == VoteVeto {
		return r.finish(ctx, tx, req, StateVetoed, "")
	}
	if req.State != StateOpen || !req.Confirmed() || req.Approvals() < req.Policy.Approvals {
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
