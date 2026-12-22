package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	h "github.com/mtsonline/enterprisewiki/internal/httpx"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/perm"
	"github.com/mtsonline/enterprisewiki/internal/shamir"
	"github.com/mtsonline/enterprisewiki/internal/signature"
)

// keyRequestPurpose is the purpose of the signatures of votes on requests.
const keyRequestPurpose = "core.keys.request"

func keyRequestRef(id int64) string { return fmt.Sprintf("key_request:%d", id) }

// routesKeyRequests: approvals of critical key actions (K3b,
// internal/keys/approvals.go). A critical action – renewing a key,
// weakening a policy – becomes a request; the person who asks confirms it
// with a signature, others approve or veto it with theirs, and the wiki
// carries it out when the policy of the action is met. Every vote signs
// the request exactly as it was made.
func (s *Server) routesKeyRequests() {
	// votes are evidence about keys: who may see keys may see them
	s.app.Signatures.RegisterViewer(keyRequestPurpose, func(ctx context.Context, _ string) bool {
		return perm.Has(ctx, "core.keys.view")
	})
	// GET /api/v1/admin/keys/policies: the policy of every critical action
	// and how many people may approve
	// action: core.keys.policies
	s.handle("GET /api/v1/admin/keys/policies", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		ps, err := s.app.Keys.Policies(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		n, _, err := keys.Eligible(r.Context(), s.app.DB, keys.Approvers{})
		if err != nil {
			return nil, err
		}
		names, err := keys.ApproverNames(r.Context(), s.app.DB, ps)
		if err != nil {
			return nil, err
		}
		return map[string]any{"policies": ps, "approvers": n, "names": names}, nil
	})
	// PUT /api/v1/admin/keys/policies {"action", "approvals", "wait_hours",
	// "valid_hours", "require"}: a stronger policy applies at once (200);
	// a weaker one becomes a request under the current policy (202)
	// action: core.keys.policy
	s.handle("PUT /api/v1/admin/keys/policies", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var p keys.Policy
		if err := h.Decode(r, &p); err != nil {
			return nil, err
		}
		if err := p.Validate(s.app.Keys.Bounds()); err != nil {
			return nil, err
		}
		ctx := r.Context()
		var out any
		var weaker bool
		err := db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error {
			old, err := keys.PolicyOf(ctx, tx, p.Action)
			if err != nil {
				return err
			}
			if weaker = p.Weaker(old); !weaker {
				if err := s.app.Keys.Strengthen(ctx, tx, p); err != nil {
					return err
				}
				if out, err = keys.PolicyOf(ctx, tx, p.Action); err != nil {
					return err
				}
				return audit.Log(ctx, tx, "keys.policy", "key_action", 0, map[string]any{"action": p.Action, "policy": old}, map[string]any{"action": p.Action, "policy": out})
			}
			params, err := json.Marshal(map[string]any{"action": p.Action, "policy": p})
			if err != nil {
				return err
			}
			req, err := s.app.Keys.NewRequest(ctx, tx, keys.ActionPolicy, params)
			if err != nil {
				return err
			}
			out = req
			// weaker: a request that runs after the approvals of the current policy
			return audit.Log(ctx, tx, "keys.request", "key_request", req.ID, nil, map[string]any{"action": keys.ActionPolicy, "params": json.RawMessage(params)})
		})
		if err != nil {
			return nil, err
		}
		if weaker {
			return h.Accepted{V: out}, nil
		}
		return out, nil
	})
	// GET /api/v1/admin/keys/requests: the newest requests, open ones first,
	// with their votes; can_approve says whether the caller may approve
	// action: core.keys.requests
	s.handle("GET /api/v1/admin/keys/requests", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		rs, err := keys.ListRequests(r.Context(), s.app.DB, s.app.Keys.Bounds().Listed)
		if err != nil {
			return nil, err
		}
		return map[string]any{"requests": rs, "can_approve": perm.Has(r.Context(), keys.PermApprove), "can_request": perm.Has(r.Context(), "core.keys.manage")}, nil
	})
	// POST /api/v1/admin/keys/requests {"action": "core.keys.renew", "params":
	// {"name": "core/seal"}}: asks for a critical action; it runs only after
	// the confirmation of the caller and the approvals the policy needs
	// action: core.keys.request
	s.handle("POST /api/v1/admin/keys/requests", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			Action string          `json:"action"`
			Params json.RawMessage `json:"params"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if in.Action == keys.ActionPolicy {
			return nil, apperr.BadRequest("change a policy with PUT /api/v1/admin/keys/policies")
		}
		var req *keys.Request
		err := db.Tx(r.Context(), s.app.DB, func(tx pgx.Tx) error {
			var err error
			if req, err = s.app.Keys.NewRequest(r.Context(), tx, in.Action, in.Params); err != nil {
				return err
			}
			return audit.Log(r.Context(), tx, "keys.request", "key_request", req.ID, nil, map[string]any{"action": in.Action, "params": in.Params})
		})
		if err != nil {
			return nil, err
		}
		return h.Created{V: req}, nil
	})
	// POST /api/v1/admin/keys/requests/{id}/sign {"vote": "confirm"|"approve"|
	// "veto", "method", "lang"}: starts the signature of a vote; the answer
	// of the browser goes to …/votes
	// action: core.keys.request.sign
	s.handle("POST /api/v1/admin/keys/requests/{id}/sign", func(w http.ResponseWriter, r *http.Request) (any, error) {
		req, vote, in, err := s.keyVoteStart(r)
		if err != nil {
			return nil, err
		}
		token, ch, err := s.app.Signatures.Begin(r.Context(), signature.Start{Purpose: keyRequestPurpose, Ref: keyRequestRef(req.ID),
			Method: in.Method, Require: req.Policy.Require, Lang: in.Lang, Record: req.Record(vote, identity.From(r.Context()).UserID)})
		if err != nil {
			return nil, err
		}
		return map[string]any{"token": token, "challenge": ch, "require": req.Policy.Require}, nil
	})
	// POST /api/v1/admin/keys/requests/{id}/votes {"vote", "signature":
	// {"token", "answer"}, "lang"}: stores the signed vote; the request may
	// run at once (no approvals or waiting time left)
	// action: core.keys.request.vote
	s.handle("POST /api/v1/admin/keys/requests/{id}/votes", func(w http.ResponseWriter, r *http.Request) (any, error) {
		_, vote, in, err := s.keyVoteStart(r)
		if err != nil {
			return nil, err
		}
		if in.Signature == nil || in.Signature.Token == "" {
			return nil, &apperr.Error{Status: signature.ErrStatus, Code: "signature_required", Msg: "every vote on a request needs a signature"}
		}
		ctx := r.Context()
		uid := identity.From(ctx).UserID
		id, _ := pathID(r)
		var req *keys.Request
		err = db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error {
			var err error
			if req, err = keys.GetRequest(ctx, tx, id, true); err != nil {
				return err
			}
			_, digest, err := signature.Canonical(req.Record(vote, uid))
			if err != nil {
				return err
			}
			sig, _, err := s.app.Signatures.Complete(ctx, tx, in.Signature.Token, in.Lang, in.Signature.Answer, func(pd signature.Pending) error {
				if pd.Purpose != keyRequestPurpose || pd.Ref != keyRequestRef(req.ID) {
					return apperr.BadRequest("the signature belongs to another request")
				}
				if !bytes.Equal(pd.Digest, digest) {
					return apperr.Conflict("the signature is for another vote – please sign again")
				}
				return nil
			})
			if err != nil {
				return err
			}
			return s.app.Keys.AddVote(ctx, tx, req, vote, sig)
		})
		if err != nil {
			return nil, err
		}
		return req, nil
	})
	// GET /api/v1/admin/keys/trust: the trust lists – per purpose the
	// certificate authorities trusted besides those of the system; changed
	// through requests (action core.keys.trust.<purpose>)
	// action: core.keys.trust.list
	s.handle("GET /api/v1/admin/keys/trust", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		as, err := keys.Anchors(r.Context(), s.app.DB, "")
		if err != nil {
			return nil, err
		}
		type list struct {
			keys.TrustPurpose
			Action  string        `json:"action"`
			Anchors []keys.Anchor `json:"anchors"`
		}
		out := []list{}
		for _, p := range s.app.Keys.TrustPurposes() {
			l := list{TrustPurpose: p, Action: keys.TrustAction(p.ID), Anchors: []keys.Anchor{}}
			for _, a := range as {
				if a.Purpose == p.ID {
					l.Anchors = append(l.Anchors, a)
				}
			}
			out = append(out, l)
		}
		return map[string]any{"lists": out}, nil
	})
	// GET /api/v1/admin/keys/emergency: the emergency code in force (how it
	// was split, when, by whom; never the code) and the most shares allowed
	// action: core.keys.emergency.status
	s.handle("GET /api/v1/admin/keys/emergency", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		e, err := keys.ActiveEmergency(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		return map[string]any{"active": e, "max_shares": limits.Value(s.app.Config.Get(), limits.KeysEmergencyMax)}, nil
	})
	// POST /api/v1/admin/keys/requests/{id}/emergency {"shares": ["EWK1-…", …]}:
	// carries out a confirmed request without its missing approvals and
	// waiting time when the shares give the emergency code; the code is
	// spent, every administrator is told; wrong shares are logged
	// action: core.keys.request.emergency
	s.handle("POST /api/v1/admin/keys/requests/{id}/emergency", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		if identity.From(r.Context()).UserID == 0 {
			return nil, apperr.Forbidden("only a person can use the emergency code")
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Shares []string `json:"shares"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if len(in.Shares) == 0 || len(in.Shares) > shamir.MaxShares {
			return nil, apperr.BadRequest("enter the shares of the emergency code")
		}
		ctx := r.Context()
		var req *keys.Request
		err = db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error {
			if req, err = keys.GetRequest(ctx, tx, id, true); err != nil {
				return err
			}
			return s.app.Keys.UseEmergency(ctx, tx, req, in.Shares)
		})
		if errors.Is(err, keys.ErrWrongEmergency) {
			if lerr := db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error { return keys.LogEmergencyFailed(ctx, tx, req) }); lerr != nil {
				return nil, lerr
			}
		}
		if err != nil {
			return nil, err
		}
		return req, nil
	})
	// GET /api/v1/admin/keys/backup: the backup of the key file of the vault –
	// the fingerprint of the keys in use, the newest backup (never the
	// backup) and whether it holds these keys
	// action: core.keys.backup.status
	s.handle("GET /api/v1/admin/keys/backup", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		last, err := keys.LastBackup(r.Context(), s.app.DB)
		if err != nil {
			return nil, err
		}
		box := s.app.Instance.Secrets
		fp := box.Fingerprint()
		c := s.app.Config.Get()
		ready, err := keys.ReadyBackups(r.Context(), s.app.DB, identity.From(r.Context()).UserID, time.Duration(limits.Value(c, limits.KeysValidHours))*time.Hour)
		if err != nil {
			return nil, err
		}
		return map[string]any{"mode": box.Mode(), "key": fp != "", "fingerprint": fp, "last": last, "ready": ready,
			"current": last != nil && fp != "" && last.Fingerprint == fp, "here": s.app.Site == "main",
			"password_min": limits.Value(c, limits.KeysBackupPassword), "max_shares": limits.Value(c, limits.KeysBackupShares)}, nil
	})
	// POST /api/v1/admin/keys/requests/{id}/backup {"password": "…"}: makes the
	// backup of an approved request, once, by the person who asked: a file
	// wrapped with the recovery password, or the shares (shown once)
	// action: core.keys.backup.make
	s.handle("POST /api/v1/admin/keys/requests/{id}/backup", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		var in struct {
			Password string `json:"password"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		ctx := r.Context()
		c := s.app.Config.Get()
		valid := time.Duration(limits.Value(c, limits.KeysValidHours)) * time.Hour
		var made *keys.MadeBackup
		err = db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error {
			req, err := keys.GetRequest(ctx, tx, id, true)
			if err != nil {
				return err
			}
			made, err = keys.MakeBackup(ctx, tx, req, s.app.Instance.Secrets, in.Password, int(limits.Value(c, limits.KeysBackupPassword)), valid)
			return err
		})
		if err != nil {
			return nil, err
		}
		_ = audit.Log(ctx, s.app.DB, "keys.backup", "key", made.Backup.ID, nil, map[string]any{"form": made.Backup.Form, "fingerprint": made.Backup.Fingerprint})
		return made, nil
	})
	// POST /api/v1/admin/keys/backup/test {"file": "…", "password": "…"} or
	// {"shares": ["EWK1-…", …]}: the test run – opens the backup only in
	// memory and checks that it holds the keys in use; nothing is changed
	// action: core.keys.backup.test
	s.handle("POST /api/v1/admin/keys/backup/test", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		var in struct {
			File     string   `json:"file"`
			Password string   `json:"password"`
			Shares   []string `json:"shares"`
		}
		if err := h.Decode(r, &in); err != nil {
			return nil, err
		}
		if (in.File == "") == (len(in.Shares) == 0) || len(in.File) > 64*1024 || len(in.Shares) > shamir.MaxShares {
			return nil, apperr.BadRequest("give the backup file with its password, or the shares")
		}
		material, err := keys.BackupMaterial(in.File, in.Password, in.Shares)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		box := s.app.Instance.Secrets
		err = db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error { return keys.TestBackup(ctx, tx, box, material) })
		if errors.Is(err, keys.ErrOtherKeys) {
			if lerr := db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error { return keys.LogBackupTestFailed(ctx, tx, material) }); lerr != nil {
				return nil, lerr
			}
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "fingerprint": box.Fingerprint()}, nil
	})
	// POST /api/v1/admin/keys/requests/{id}/cancel: withdraws an open or
	// waiting request (the person who asked, or who manages keys)
	// action: core.keys.request.cancel
	s.handle("POST /api/v1/admin/keys/requests/{id}/cancel", func(w http.ResponseWriter, r *http.Request) (any, error) {
		if err := requireAdmin(r); err != nil {
			return nil, err
		}
		id, err := pathID(r)
		if err != nil {
			return nil, err
		}
		ctx := r.Context()
		var req *keys.Request
		err = db.Tx(ctx, s.app.DB, func(tx pgx.Tx) error {
			if req, err = keys.GetRequest(ctx, tx, id, true); err != nil {
				return err
			}
			if req.RequestedBy != identity.From(ctx).UserID && !perm.Has(ctx, "core.keys.manage") {
				return apperr.ErrForbidden
			}
			return s.app.Keys.Cancel(ctx, tx, req)
		})
		if err != nil {
			return nil, err
		}
		return req, nil
	})
}

// keyVoteIn is the body of …/sign and …/votes.
type keyVoteIn struct {
	Vote      string `json:"vote"`
	Method    string `json:"method"`
	Lang      string `json:"lang"`
	Signature *struct {
		Token  string          `json:"token"`
		Answer json.RawMessage `json:"answer"`
	} `json:"signature"`
}

// keyVoteStart checks who may cast which vote on a request: the person who
// asked confirms (and needs core.keys.manage), others approve or veto with
// core.keys.approve. The request must still take votes.
func (s *Server) keyVoteStart(r *http.Request) (*keys.Request, string, keyVoteIn, error) {
	var in keyVoteIn
	if err := requireAdmin(r); err != nil {
		return nil, "", in, err
	}
	p := identity.From(r.Context())
	if p.UserID == 0 {
		return nil, "", in, apperr.Forbidden("only a person can vote on a request")
	}
	id, err := pathID(r)
	if err != nil {
		return nil, "", in, err
	}
	if err := h.Decode(r, &in); err != nil {
		return nil, "", in, err
	}
	in.Vote = strings.TrimSpace(in.Vote)
	req, err := keys.GetRequest(r.Context(), s.app.DB, id, false)
	if err != nil {
		return nil, "", in, err
	}
	switch in.Vote {
	case keys.VoteConfirm:
		if req.RequestedBy != p.UserID {
			return nil, "", in, apperr.Forbidden("only the person who asked confirms a request")
		}
		if err := perm.Require(r.Context(), "core.keys.manage"); err != nil {
			return nil, "", in, err
		}
	case keys.VoteApprove, keys.VoteVeto:
		if req.RequestedBy == p.UserID {
			return nil, "", in, apperr.Forbidden("the person who asked cannot approve or veto the own request")
		}
		if err := perm.Require(r.Context(), keys.PermApprove); err != nil {
			return nil, "", in, err
		}
		if err := keys.MayVote(r.Context(), s.app.DB, req, in.Vote, p.UserID); err != nil {
			return nil, "", in, err
		}
	default:
		return nil, "", in, apperr.BadRequest("unknown vote %q", in.Vote)
	}
	if !req.Open() {
		return nil, "", in, apperr.Conflict("this request is closed")
	}
	return req, in.Vote, in, nil
}
