package main

// Scheduled sending: a person with the permission to send an issue picks
// a moment; the wiki gives the plugin a mandate of that person for exactly
// this send (Host.Mandates). The job scheduled-send uses the mandate when
// the moment has come and sends as the person would by hand: with the
// person's permissions at that moment, the page as the person may see it
// then, all checks again. Nothing is sent with the plugin's own rights.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// scheduleUses: a scheduled send may try again after the host or the
	// database did not answer, at most this often (each try uses the
	// mandate once)
	scheduleUses = 3
	// scheduleGrace: the mandate holds this long after the moment, for
	// the job to catch up after the wiki was down
	scheduleGrace = 24 * time.Hour
	// scheduleBatch: issues sent in one run of the job per site; the
	// others follow at the next run
	scheduleBatch = 5
	// scheduleErrorMax: characters of the error kept with an issue
	scheduleErrorMax = 500
)

// mandatePurpose names the one thing a mandate of a schedule allows.
func mandatePurpose(id int64) string { return "issue:" + strconv.FormatInt(id, 10) + ":send" }

// scheduleIssue (POST …/schedule) plans the send of a draft for a moment:
// {"at": RFC 3339, "include_outdated": bool}. The checks of a send run now
// as well (the page as the person may see it, translations older than the
// original only when confirmed) and again at the moment. Scheduling again
// replaces the moment.
func (n *newsletter) scheduleIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	var in struct {
		At              string `json:"at"`
		IncludeOutdated bool   `json:"include_outdated"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	at, err := time.Parse(time.RFC3339, in.At)
	if err != nil {
		http.Error(w, "at: a moment in RFC 3339 (2027-01-02T09:30:00Z)", http.StatusBadRequest)
		return
	}
	if !at.After(time.Now()) {
		http.Error(w, "at: a moment in the future", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	call := plugin.Call(ctx)
	st := site(call)
	c, err := n.readIssue(ctx, db, nl, id)
	if err != nil {
		sendError(w, err)
		return
	}
	if len(c.Outdated) > 0 && !in.IncludeOutdated {
		sendError(w, outdatedError{c.Outdated})
		return
	}
	// with an approval: planned only as approved (checked again at the send)
	if err := inTx(ctx, db, func(tx *sql.Tx) error { return checkApproval(ctx, tx, st, nl, id, c) }); err != nil {
		sendError(w, err)
		return
	}
	// the mandate first (the host is not part of the transaction); if the
	// issue cannot take it, it is revoked again
	m, err := n.host.Mandates.CreateMandate(plugin.ForCall(ctx), &pluginv1.CreateMandateRequest{
		Purpose: mandatePurpose(id), NotAfter: timestamppb.New(at.Add(scheduleGrace)), Uses: scheduleUses,
		Label: &pluginv1.LocalizedText{Text: mandateLabel(c.Subject, at)}})
	if err != nil {
		mandateError(w, err)
		return
	}
	var before string
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockDraft(ctx, tx, st, nl, id); err != nil {
			return err
		}
		var old sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT scheduled_mandate FROM issues WHERE id = $1`, id).Scan(&old); err != nil {
			return err
		}
		before = old.String
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET scheduled_at = $2, scheduled_by = $3, scheduled_mandate = $4, scheduled_outdated = $5,
				scheduled_revision = NULLIF($6, 0), schedule_error = NULL, schedule_tries = 0 WHERE id = $1`,
			id, at.UTC(), personID(call), m.GetId(), in.IncludeOutdated, c.Revision); err != nil {
			return err
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.issue.schedule", nl,
			map[string]any{"issue": id, "at": at.UTC().Format(time.RFC3339), "include_outdated": in.IncludeOutdated})
	})
	if err != nil {
		n.revokeMandate(ctx, st, m.GetId())
		answerChange(w, err)
		return
	}
	n.revokeMandate(ctx, st, before)
	writeJSON(w, http.StatusOK, map[string]any{"at": at.UTC().Format(time.RFC3339)})
}

// unscheduleIssue (DELETE …/schedule) cancels a planned send; the issue
// stays a draft and the mandate is revoked.
func (n *newsletter) unscheduleIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	call := plugin.Call(ctx)
	var mandate string
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockDraft(ctx, tx, site(call), nl, id); err != nil {
			return err
		}
		var err error
		if mandate, err = clearSchedule(ctx, tx, id, ""); err != nil {
			return err
		}
		if mandate == "" {
			return errNotScheduled
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.issue.unschedule", nl, map[string]any{"issue": id})
	})
	if errors.Is(err, errNotScheduled) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		answerChange(w, err)
		return
	}
	n.revokeMandate(ctx, site(call), mandate)
	w.WriteHeader(http.StatusNoContent)
}

// errNotScheduled: the issue has no planned send.
var errNotScheduled = errors.New("the issue is not scheduled")

// clearSchedule ends the schedule of a locked issue, keeping why (empty:
// cancelled), and gives the mandate it had ("" for none).
func clearSchedule(ctx context.Context, tx *sql.Tx, id int64, why string) (string, error) {
	var mandate sql.NullString
	if err := tx.QueryRowContext(ctx, `SELECT scheduled_mandate FROM issues WHERE id = $1`, id).Scan(&mandate); err != nil {
		return "", err
	}
	_, err := tx.ExecContext(ctx, `UPDATE issues SET scheduled_at = NULL, scheduled_by = NULL, scheduled_mandate = NULL, scheduled_outdated = false,
		scheduled_revision = NULL, schedule_tries = 0, schedule_error = NULLIF($2, '') WHERE id = $1`, id, shorten(why, scheduleErrorMax))
	return mandate.String, err
}

// scheduledMandate is the mandate of an issue's schedule ("" for none).
func scheduledMandate(ctx context.Context, db *sql.DB, st string, id int64) string {
	var mandate sql.NullString
	_ = db.QueryRowContext(ctx, `SELECT scheduled_mandate FROM issues WHERE id = $1 AND site = $2`, id, st).Scan(&mandate)
	return mandate.String
}

// revokeMandate revokes a mandate no longer needed. A mandate the host
// cannot revoke now is never used (only the one an issue names is) and
// ends on its own; the person sees it until then and may revoke it.
func (n *newsletter) revokeMandate(ctx context.Context, st, id string) {
	if id == "" {
		return
	}
	_, _ = n.host.Mandates.RevokeMandate(ctx, &pluginv1.RevokeMandateRequest{Id: id, Site: st})
}

// mandateLabel is what the person sees of the mandate in the profile.
func mandateLabel(subject string, at time.Time) map[string]string {
	s := shorten(subject, 120)
	when := at.UTC().Format("2006-01-02 15:04") + " UTC"
	return map[string]string{
		"en": "Send the newsletter issue “" + s + "” at " + when,
		"de": "Die Newsletter-Ausgabe „" + s + "“ am " + when + " verschicken",
	}
}

// shorten cuts s to at most max characters.
func shorten(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	return string([]rune(s)[:max-1]) + "…"
}

// mandateError answers a refusal of the Mandates service.
func mandateError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.InvalidArgument, codes.FailedPrecondition:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	case codes.ResourceExhausted:
		http.Error(w, status.Convert(err).Message(), http.StatusTooManyRequests)
	case codes.PermissionDenied:
		http.Error(w, status.Convert(err).Message(), http.StatusForbidden)
	default:
		http.Error(w, "the host did not answer", http.StatusBadGateway)
	}
}

// sendScheduled (job scheduled-send, per site) sends the issues whose
// moment has come, each with the mandate of the person who planned it. A
// trial run (dryRun) only counts them.
func (n *newsletter) sendScheduled(ctx context.Context, st string, dryRun bool) (string, error) {
	db := n.database()
	if db == nil {
		return "", errors.New("not started")
	}
	rows, err := db.QueryContext(ctx, `SELECT id, newsletter, scheduled_mandate, scheduled_outdated FROM issues
		WHERE site = $1 AND state = 'draft' AND scheduled_at <= now() ORDER BY scheduled_at, id LIMIT $2`, st, scheduleBatch)
	if err != nil {
		return "", err
	}
	type due struct {
		id, nl   int64
		mandate  string
		outdated bool
	}
	var list []due
	for rows.Next() {
		var d due
		if err := rows.Scan(&d.id, &d.nl, &d.mandate, &d.outdated); err != nil {
			_ = rows.Close()
			return "", err
		}
		list = append(list, d)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if dryRun {
		return fmt.Sprintf("%d scheduled issues due (trial run: nothing sent)", len(list)), nil
	}
	sent, failed, later := 0, 0, 0
	for _, d := range list {
		switch n.sendOne(ctx, db, st, d.id, d.nl, d.mandate, d.outdated) {
		case scheduleSent:
			sent++
		case scheduleFailed:
			failed++
		default:
			later++
		}
	}
	return fmt.Sprintf("%d scheduled issues sent, %d failed, %d to try again", sent, failed, later), nil
}

// scheduleResult is how one scheduled send ended.
type scheduleResult int

const (
	scheduleSent scheduleResult = iota
	scheduleFailed
	scheduleLater
)

// sendOne sends one scheduled issue as the person of its mandate. A send
// that can never succeed (mandate gone, permission gone, a check that
// fails) ends the schedule and keeps why; the issue stays a draft. A send
// the host or the database did not answer stays scheduled and is tried
// again at the next run, as long as the mandate has uses left.
func (n *newsletter) sendOne(ctx context.Context, db *sql.DB, st string, id, nl int64, mandate string, outdated bool) scheduleResult {
	res, err := n.host.Mandates.UseMandate(ctx, &pluginv1.UseMandateRequest{Id: mandate, Purpose: mandatePurpose(id), Site: st})
	switch status.Code(err) {
	case codes.OK:
	case codes.NotFound:
		// revoked, ended, used up, or the person's account is disabled
		return n.failSchedule(ctx, db, st, id, nl, mandate, "the mandate of the person who scheduled the send was revoked, ran out, or the person's account is disabled")
	default:
		return n.retrySchedule(ctx, db, id)
	}
	pctx := plugin.WithCall(ctx, res.GetContext())
	may, err := n.host.CheckPermission(plugin.ForCall(pctx), &pluginv1.CheckPermissionRequest{
		Key: "pro.newsletter.send", Object: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}})
	if err != nil {
		return n.retrySchedule(ctx, db, id)
	}
	if !may.GetAllowed() {
		return n.failSchedule(ctx, db, st, id, nl, mandate, "the person who scheduled the send may no longer send issues of this newsletter")
	}
	_, err = n.send(pctx, db, nl, id, outdated)
	if err == nil {
		n.revokeMandate(ctx, st, mandate) // the uses it did not need
		return scheduleSent
	}
	if transient(err) {
		return n.retrySchedule(ctx, db, id)
	}
	return n.failSchedule(ctx, db, st, id, nl, mandate, sendFailure(err))
}

// transient tells whether a send may succeed when tried again: the host
// or the database did not answer.
func transient(err error) bool {
	var pgErr *pgconn.PgError
	var outdated outdatedError
	switch {
	case errors.As(err, &outdated), errors.As(err, new(errNeedsApproval)), errors.Is(err, errAudienceTooLarge), errors.Is(err, errTooMany),
		errors.Is(err, errNotFound), errors.Is(err, errNotDraft), errors.Is(err, errIsPage):
		return false
	case errors.As(err, &pgErr):
		return pgErr.Code != "42501" // list mail not allowed stays so
	case errors.Is(err, errHost):
		return true
	}
	switch status.Code(err) {
	case codes.NotFound, codes.PermissionDenied, codes.InvalidArgument, codes.FailedPrecondition:
		return false
	}
	return true
}

// sendFailure says why a scheduled send failed, for the people who
// manage the newsletter.
func sendFailure(err error) string {
	var pgErr *pgconn.PgError
	var outdated outdatedError
	switch {
	case errors.As(err, &outdated):
		return "the translations " + strings.Join(outdated.langs, ", ") + " became older than the original after the send was scheduled"
	case errors.As(err, new(errNeedsApproval)):
		return err.Error()
	case errors.Is(err, errAudienceTooLarge), errors.Is(err, errTooMany):
		return "the newsletter has more recipients than an issue may reach (limit " + recipientsLimit + ")"
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		return "the administration does not allow list mail for the plugin"
	case errors.Is(err, errNotFound):
		return "the issue or its page is gone, or the person who scheduled the send may no longer see it"
	case status.Code(err) == codes.NotFound, status.Code(err) == codes.PermissionDenied:
		return "the person who scheduled the send may no longer see the page or the recipients"
	}
	return "the send failed: " + err.Error()
}

// failSchedule ends a schedule that cannot succeed, keeping why, with an
// audit entry, and revokes the mandate.
func (n *newsletter) failSchedule(ctx context.Context, db *sql.DB, st string, id, nl int64, mandate, why string) scheduleResult {
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockDraft(ctx, tx, st, nl, id); err != nil {
			return err
		}
		if _, err := clearSchedule(ctx, tx, id, why); err != nil {
			return err
		}
		return audit(ctx, tx, st, "pro.newsletter.issue.schedule_failed", nl, map[string]any{"issue": id, "error": shorten(why, scheduleErrorMax)})
	})
	if err != nil && !errors.Is(err, errNotDraft) && !errors.Is(err, errNotFound) {
		return scheduleLater // kept: the next run decides again
	}
	n.revokeMandate(ctx, st, mandate)
	return scheduleFailed
}

// retrySchedule counts a try that did not get an answer; the issue stays
// scheduled for the next run.
func (n *newsletter) retrySchedule(ctx context.Context, db *sql.DB, id int64) scheduleResult {
	_, _ = db.ExecContext(ctx, `UPDATE issues SET schedule_tries = schedule_tries + 1 WHERE id = $1 AND scheduled_at IS NOT NULL`, id)
	return scheduleLater
}
