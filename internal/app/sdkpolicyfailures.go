package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/notify"
)

// Content policies that do not answer (decision of the project owner of
// 16.12.2026): the administration sees them clearly, and the
// administrators are told. A failure (the plugin is off, too slow or gives
// no valid verdict) is counted in sdk_policy_failures; the first one, and
// then at most one an hour, is a notification to every administrator. The
// administration of plugins shows each failing policy with how often and
// since when, and whether saving is refused meanwhile; the overview counts
// them. When the policy answers again, the entry goes.

// policyFailureKind is the notification to the administrators.
const policyFailureKind = "policy_failing"

func init() { notify.RegisterKind(policyFailureKind, "") }

// policyFailureRepeat is how often the administrators are told at most
// while a policy keeps failing.
const policyFailureRepeat = time.Hour

// failingPolicies are the policies this process knows to be failing, so
// an answer only clears an entry that may exist (no write on every save).
var failingPolicies = struct {
	mu     sync.Mutex
	m      map[string]bool
	loaded map[string]bool // sites whose recorded failures are in m
}{m: map[string]bool{}, loaded: map[string]bool{}}

func failingKey(site, plugin, policy string) string { return site + "\x00" + plugin + "\x00" + policy }

// policyFailed records that a policy did not answer and tells the
// administrators if it is the first failure or the last notice is older
// than policyFailureRepeat. refused says whether saving was refused.
func (a *App) policyFailed(ctx context.Context, plugin, policy string, cause error, refused bool) {
	failingPolicies.mu.Lock()
	failingPolicies.m[failingKey(a.Site, plugin, policy)] = true
	failingPolicies.mu.Unlock()
	msg := "no valid verdict"
	if cause != nil {
		msg = cause.Error()
	}
	if len(msg) > 500 {
		msg = msg[:500]
	}
	// its own transaction, without the context of the save: the record
	// stays even when the save is refused or the request ends
	ctx = context.WithoutCancel(ctx)
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var notify bool
		err := tx.QueryRow(ctx, `INSERT INTO sdk_policy_failures (plugin_id, policy, last_error, notified_at) VALUES ($1, $2, $3, now())
			ON CONFLICT (plugin_id, policy) DO UPDATE SET failures = sdk_policy_failures.failures + 1, last_at = now(), last_error = EXCLUDED.last_error,
				notified_at = CASE WHEN sdk_policy_failures.notified_at IS NULL OR sdk_policy_failures.notified_at < now() - $4::interval
					THEN now() ELSE sdk_policy_failures.notified_at END
			RETURNING notified_at = now()`, plugin, policy, msg, fmt.Sprintf("%d seconds", int(policyFailureRepeat.Seconds()))).Scan(&notify)
		if err != nil || !notify {
			return err
		}
		admins, err := adminIDs(ctx, tx)
		if err != nil {
			return err
		}
		_, err = a.Notify.SendQ(ctx, tx, admins, notifyPolicyFailure(a, ctx, plugin, policy, refused))
		return err
	})
	if err != nil {
		a.Log.Warn("SDK plugin: the failure of a content policy is not recorded", "plugin", plugin, "policy", policy, "err", err)
	}
}

// notifyPolicyFailure is the notification about a failing policy.
func notifyPolicyFailure(a *App, ctx context.Context, plugin, policy string, refused bool) notify.Message {
	body := "policy.failing_body_allowed"
	if refused {
		body = "policy.failing_body_refused"
	}
	return notify.Message{Kind: policyFailureKind, ToActor: true, EntityType: "plugin", Link: "/app/admin/plugins",
		Text: func(lang string) (string, string) {
			params := map[string]string{"plugin": plugin, "policy": policy}
			return a.I18n.T(ctx, lang, "policy.failing_title", params), a.I18n.T(ctx, lang, body, params)
		}}
}

// policyAnswered clears the failure of a policy that answers again.
func (a *App) policyAnswered(ctx context.Context, plugin, policy string) {
	a.loadFailingPolicies(ctx)
	key := failingKey(a.Site, plugin, policy)
	failingPolicies.mu.Lock()
	failing := failingPolicies.m[key]
	delete(failingPolicies.m, key)
	failingPolicies.mu.Unlock()
	if !failing {
		return
	}
	if _, err := a.DB.Exec(context.WithoutCancel(ctx), `DELETE FROM sdk_policy_failures WHERE plugin_id = $1 AND policy = $2`, plugin, policy); err != nil {
		a.Log.Warn("SDK plugin: the failure of a content policy is not cleared", "plugin", plugin, "policy", policy, "err", err)
	}
}

// loadFailingPolicies marks the failures recorded before this process
// started (once per site), so that the next answer clears them.
func (a *App) loadFailingPolicies(ctx context.Context) {
	failingPolicies.mu.Lock()
	done := failingPolicies.loaded[a.Site]
	failingPolicies.mu.Unlock()
	if done {
		return
	}
	rows, err := a.DB.Query(ctx, `SELECT plugin_id, policy FROM sdk_policy_failures`)
	if err != nil {
		return // tried again with the next answer
	}
	defer rows.Close()
	var keys []string
	for rows.Next() {
		var plugin, policy string
		if rows.Scan(&plugin, &policy) == nil {
			keys = append(keys, failingKey(a.Site, plugin, policy))
		}
	}
	if rows.Err() != nil {
		return
	}
	failingPolicies.mu.Lock()
	defer failingPolicies.mu.Unlock()
	for _, k := range keys {
		failingPolicies.m[k] = true
	}
	failingPolicies.loaded[a.Site] = true
}

// PolicyFailure is how a policy fails, for the administration.
type PolicyFailure struct {
	Failures  int64     `json:"failures"`
	FirstAt   time.Time `json:"first_at"`
	LastAt    time.Time `json:"last_at"`
	LastError string    `json:"last_error"`
}

// policyFailures returns the failing policies of a plugin by name.
func (a *App) policyFailures(ctx context.Context, plugin string) (map[string]PolicyFailure, error) {
	rows, err := a.DB.Query(ctx, `SELECT policy, failures, first_at, last_at, last_error FROM sdk_policy_failures WHERE plugin_id = $1`, plugin)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]PolicyFailure{}
	for rows.Next() {
		var name string
		var f PolicyFailure
		if err := rows.Scan(&name, &f.Failures, &f.FirstAt, &f.LastAt, &f.LastError); err != nil {
			return nil, err
		}
		out[name] = f
	}
	return out, rows.Err()
}

// adminIDs are the active accounts with an administrator role (directly or
// through a group).
func adminIDs(ctx context.Context, q pgx.Tx) ([]int64, error) {
	rows, err := q.Query(ctx, `SELECT DISTINCT u.id FROM users u WHERE NOT u.disabled AND (
		EXISTS (SELECT 1 FROM user_roles ur JOIN roles ro ON ro.id = ur.role_id WHERE ur.user_id = u.id AND ro.is_admin)
		OR EXISTS (SELECT 1 FROM user_groups ug JOIN group_roles gr ON gr.group_id = ug.group_id JOIN roles ro ON ro.id = gr.role_id
			WHERE ug.user_id = u.id AND ro.is_admin))`)
	if err != nil {
		return nil, err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	return ids, nil
}
