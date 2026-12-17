package app

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"slices"
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/keys"
	"github.com/mtsonline/enterprisewiki/internal/limits"
	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// ActionRenew is the critical action that renews a key (K2a); it runs only
// through an approved request (K3b, internal/keys/approvals.go).
const ActionRenew = "core.keys.renew"

// TrustMail is the purpose of the trust list of the mail servers.
const TrustMail = "core.mail"

// keyRequestKind is the kind of the notifications about requests.
const keyRequestKind = "keys_request"

func init() { notify.RegisterKind(keyRequestKind, "") }

// registerKeyActions makes renewing keys and changing policies critical
// actions and sends the notifications of their requests.
func (a *App) registerKeyActions() {
	a.Keys.RegisterAction(ActionRenew, keys.Action{
		Check: func(ctx context.Context, _ db.Querier, raw json.RawMessage) (json.RawMessage, error) {
			var in struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(raw, &in); err != nil || in.Name == "" {
				return nil, apperr.BadRequest("name the key to renew")
			}
			if !a.Keys.CanRenew(in.Name) {
				return nil, apperr.BadRequest("this key cannot be renewed here")
			}
			return json.Marshal(map[string]string{"name": in.Name})
		},
		Run: func(ctx context.Context, tx pgx.Tx, req *keys.Request) error {
			var in struct {
				Name string `json:"name"`
			}
			if err := json.Unmarshal(req.Params, &in); err != nil {
				return err
			}
			return a.Keys.Renew(ctx, tx, in.Name)
		},
	})
	a.Keys.RegisterPolicyAction()
	a.Keys.RegisterEmergencyAction(func() int { return int(limits.Value(a.Config.Get(), limits.KeysEmergencyMax)) })
	// the key file belongs to the instance: it is backed up in the site main
	a.Keys.RegisterBackupAction(func() bool { return a.Site == "main" }, func() int { return int(limits.Value(a.Config.Get(), limits.KeysBackupShares)) })
	// what a policy may ask is bounded by the expert settings
	a.Keys.SetBounds(func() keys.Bounds {
		c := a.Config.Get()
		return keys.Bounds{
			Approvals:  int(limits.Value(c, limits.KeysApprovals)),
			WaitHours:  int(limits.Value(c, limits.KeysWaitHours)),
			ValidHours: int(limits.Value(c, limits.KeysValidHours)),
			Entries:    int(limits.Value(c, limits.KeysApprovers)),
			Listed:     int(limits.Value(c, limits.KeysRequestsListed)),
		}
	})
	a.Keys.SetRequestEvents(a.notifyKeyRequest)
	// the trust list of the mail servers (SMTP relay, bounce mailbox)
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: TrustMail, Owner: "core", Label: "keys.trust.core.mail"})
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: keys.TrustTSA, Owner: "core", Label: "keys.trust.core.keys.tsa"})
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: keys.TrustOTS, Owner: "core", Label: "keys.trust.core.keys.ots"})
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: TrustConnections, Owner: "core", Label: "keys.trust.core.plugins.connections"})
	_ = a.Keys.RegisterTrustPurpose(keys.TrustPurpose{ID: keys.TrustS3, Owner: "core", Label: "keys.trust.core.keys.s3"})
	a.Mail.Trust = func(ctx context.Context) (*x509.CertPool, error) { return keys.TrustPool(ctx, a.DB, TrustMail) }
	a.registerSDKPackageKeys()
}

// notifyKeyRequest tells about a step of a request, in its transaction: a
// new request and each vote go to everybody who may approve it (under its
// policy) and to the person who asked; the end goes to the same people. Nobody is told about
// their own step (the notify service leaves out the actor).
func (a *App) notifyKeyRequest(ctx context.Context, tx pgx.Tx, r *keys.Request, event string) error {
	// a request is only told about once it is confirmed: before that it
	// is a draft of the person who asked
	if event == "request" || (event == "vote" && !r.Confirmed()) {
		return nil
	}
	// the confirmation of a request that needs no approval: only its end
	// is news
	if event == "vote" && r.Policy.Approvals == 0 && r.Votes[len(r.Votes)-1].Vote == keys.VoteConfirm {
		return nil
	}
	// who may approve under the policy of the request, and who asked
	to, err := keys.EligibleIDs(ctx, tx, r.Policy.Participants())
	if err != nil {
		return err
	}
	if !slices.Contains(to, r.RequestedBy) {
		to = append(to, r.RequestedBy)
	}
	// the use of the emergency code goes to every administrator as well
	if event == "emergency" {
		rows, err := tx.Query(ctx, `SELECT DISTINCT u.id FROM users u WHERE NOT u.disabled AND (
			EXISTS (SELECT 1 FROM user_roles ur JOIN roles ro ON ro.id = ur.role_id WHERE ur.user_id = u.id AND ro.is_admin)
			OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles ro ON ro.id = gr.role_id
				WHERE ug.user_id = u.id AND ro.is_admin))`)
		if err != nil {
			return err
		}
		admins, err := pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return err
		}
		for _, id := range admins {
			if !slices.Contains(to, id) {
				to = append(to, id)
			}
		}
	}
	key := "keys.request." + event
	if event == "vote" {
		key = "keys.request.vote_" + r.Votes[len(r.Votes)-1].Vote
	}
	params := map[string]string{"id": strconv.FormatInt(r.ID, 10), "approvals": strconv.Itoa(r.Approvals()), "needed": strconv.Itoa(r.Policy.Approvals)}
	_, err = a.Notify.SendQ(ctx, tx, to, notify.Message{Kind: keyRequestKind, EntityType: "key_request", EntityID: r.ID, Link: "/app/admin/keys#ew-requests",
		Text: func(lang string) (string, string) {
			params["action"] = a.I18n.T(ctx, lang, "keys.action."+r.Action, nil)
			return a.I18n.T(ctx, lang, key+"_title", params), a.I18n.T(ctx, lang, key+"_body", params)
		}})
	return err
}
