package main

// Approval of issues through a workflow of the wiki. Who manages a
// newsletter names the workflow that approves its issues (the setting
// approval_workflow). A person who writes issues asks for the approval;
// the trigger pro.newsletter.approval starts a case of exactly that
// workflow, and its step pro.newsletter.decide approves or rejects. With
// an approval, an issue goes out only as it was approved: a change of the
// page or the text afterwards asks for a new approval. The person who asks
// may choose that the issue goes out right after the approval; then the
// person gives a mandate for the send (as for a planned send, schedule.go)
// and the job scheduled-send sends it in that person's name.

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// workflowType is the element type of a workflow of the wiki
	workflowType = "workflow.process"
	// reviewMandateDays: how long the mandate for a send right after the
	// approval holds (the approval has to come within this time)
	reviewMandateDays = 30
	// reviewNoteMax: characters of the note of a decision
	reviewNoteMax = 1000
	// approvalMatches: approvals the trigger reports at most per poll
	approvalMatches = 100
)

// errNeedsApproval: the newsletter asks for an approval, and the issue
// has none for its current content.
type errNeedsApproval struct{ why string }

func (e errNeedsApproval) Error() string { return e.why }

// fingerprint names the content of an issue as it would go out: for a
// page the version of each language, for a text its subject and text. An
// approval holds for exactly this content.
func fingerprint(c issueContent) string {
	if c.Element == 0 {
		sum := sha256.Sum256([]byte(c.Subject + "\x00" + c.Text))
		return "text:" + hex.EncodeToString(sum[:16])
	}
	parts := []string{}
	for _, versions := range []map[string]issueVersion{c.Versions, c.OutdatedVersions} {
		for _, lang := range slices.Sorted(maps.Keys(versions)) {
			parts = append(parts, lang+"="+strconv.FormatInt(versions[lang].Revision, 10))
		}
	}
	return shorten("page:"+strconv.FormatInt(c.Element, 10)+":"+strings.Join(parts, ","), 200)
}

// checkApproval tells whether the issue may go out as c under the
// approval rule of its newsletter (in the transaction of the send, the
// issue locked).
func checkApproval(ctx context.Context, tx *sql.Tx, st string, nl, id int64, c issueContent) error {
	var workflow int64
	var state, approved sql.NullString
	err := tx.QueryRowContext(ctx, `SELECT n.approval_workflow, i.review_state, i.review_fingerprint FROM issues i
		JOIN newsletters n ON n.site = i.site AND n.id = i.newsletter WHERE i.id = $1 AND i.site = $2 AND i.newsletter = $3`, id, st, nl).Scan(&workflow, &state, &approved)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errNotFound
	case err != nil:
		return err
	case workflow == 0:
		return nil
	case state.String != "approved":
		return errNeedsApproval{"the newsletter asks for an approval of each issue before it is sent, and this issue is not approved"}
	case approved.String != fingerprint(c):
		return errNeedsApproval{"the issue changed after it was approved: ask for an approval again"}
	}
	return nil
}

// checkApprovalWorkflow tells what is wrong with a workflow chosen to
// approve issues, or "": it must be a workflow the person may see.
func (n *newsletter) checkApprovalWorkflow(ctx context.Context, id int64) string {
	e, err := n.host.Content.GetElement(plugin.ForCall(ctx), &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(id, 10)}})
	switch {
	case status.Code(err) == codes.NotFound || status.Code(err) == codes.PermissionDenied:
		return "approval_workflow: no page with this number that you may see"
	case err != nil:
		return "approval_workflow: the wiki did not answer"
	case e.GetType() != workflowType:
		return "approval_workflow: the page is no workflow"
	}
	return ""
}

// askApproval (POST …/review) asks for the approval of a draft:
// {"send": bool, "include_outdated": bool}. With send, the issue goes out
// right after the approval, in the name of the person who asks (who needs
// the permission to send and gives a mandate for it). Asking again
// replaces an earlier request; a planned send ends with it.
func (n *newsletter) askApproval(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	var in struct {
		Send            bool `json:"send"`
		IncludeOutdated bool `json:"include_outdated"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	call := plugin.Call(ctx)
	st := site(call)
	cur, err := readSettings(ctx, db, st, nl)
	if err != nil {
		dbError(w)
		return
	}
	if cur.ApprovalWorkflow == 0 {
		http.Error(w, "the newsletter has no workflow that approves its issues", http.StatusConflict)
		return
	}
	c, err := n.readIssue(ctx, db, nl, id)
	if err != nil {
		sendError(w, err)
		return
	}
	if in.Send && len(c.Outdated) > 0 && !in.IncludeOutdated {
		sendError(w, outdatedError{c.Outdated})
		return
	}
	mandate := ""
	if in.Send {
		may, err := n.host.CheckPermission(plugin.ForCall(ctx), &pluginv1.CheckPermissionRequest{
			Key: "pro.newsletter.send", Object: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}})
		if err != nil {
			http.Error(w, "the host did not answer", http.StatusBadGateway)
			return
		}
		if !may.GetAllowed() {
			http.Error(w, "sending right after the approval needs the permission to send issues", http.StatusForbidden)
			return
		}
		m, err := n.host.Mandates.CreateMandate(plugin.ForCall(ctx), &pluginv1.CreateMandateRequest{
			Purpose: mandatePurpose(id), NotAfter: timestamppb.New(time.Now().AddDate(0, 0, reviewMandateDays)), Uses: scheduleUses,
			Label: &pluginv1.LocalizedText{Text: approvalMandateLabel(c.Subject)}})
		if err != nil {
			mandateError(w, err)
			return
		}
		mandate = m.GetId()
	}
	token := make([]byte, 16)
	_, _ = rand.Read(token)
	var before []string
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockDraft(ctx, tx, st, nl, id); err != nil {
			return err
		}
		var oldReview, oldSchedule sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT review_mandate, scheduled_mandate FROM issues WHERE id = $1`, id).Scan(&oldReview, &oldSchedule); err != nil {
			return err
		}
		before = []string{oldReview.String, oldSchedule.String}
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET review_state = 'pending', review_seq = nextval('review_seq'), review_token = $2,
				review_fingerprint = $3, review_by = $4, review_at = now(), review_send = $5, review_outdated = $6, review_mandate = NULLIF($7, ''),
				review_note = NULL, reviewed_at = NULL,
				scheduled_at = NULL, scheduled_by = NULL, scheduled_mandate = NULL, scheduled_outdated = false, scheduled_revision = NULL, schedule_error = NULL, schedule_tries = 0
			WHERE id = $1`, id, hex.EncodeToString(token), fingerprint(c), personID(call), in.Send, in.IncludeOutdated, mandate); err != nil {
			return err
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.issue.review", nl,
			map[string]any{"issue": id, "send": in.Send, "workflow": cur.ApprovalWorkflow, "content": fingerprint(c)})
	})
	if err != nil {
		n.revokeMandate(ctx, st, mandate)
		answerChange(w, err)
		return
	}
	for _, m := range before {
		n.revokeMandate(ctx, st, m)
	}
	writeJSON(w, http.StatusOK, map[string]any{"state": "pending", "send": in.Send})
}

// withdrawApproval (DELETE …/review) withdraws a request for approval
// that is still pending; its mandate is revoked.
func (n *newsletter) withdrawApproval(w http.ResponseWriter, r *http.Request, db *sql.DB) {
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
		var state, m sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT review_state, review_mandate FROM issues WHERE id = $1`, id).Scan(&state, &m); err != nil {
			return err
		}
		if state.String != "pending" {
			return errNotPending
		}
		mandate = m.String
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET review_state = NULL, review_token = NULL, review_mandate = NULL, review_send = false WHERE id = $1`, id); err != nil {
			return err
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.issue.review_withdrawn", nl, map[string]any{"issue": id})
	})
	if errors.Is(err, errNotPending) {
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

// errNotPending: no request for approval waits.
var errNotPending = errors.New("the issue waits for no approval")

// approvalMandateLabel is what the person sees of the mandate for a send
// right after the approval.
func approvalMandateLabel(subject string) map[string]string {
	s := shorten(subject, 120)
	return map[string]string{
		"en": "Send the newsletter issue “" + s + "” right after it is approved",
		"de": "Die Newsletter-Ausgabe „" + s + "“ gleich nach der Freigabe verschicken",
	}
}

// Poll is the trigger pro.newsletter.approval (manifest
// workflow_triggers): each request for approval of an issue of a
// newsletter whose approval workflow is the workflow that asks, on the
// site that asks. Another workflow learns nothing.
func (n *newsletter) Poll(ctx context.Context, req *pluginv1.PollRequest) (*pluginv1.PollResponse, error) {
	if req.GetTrigger() != "approval" {
		return nil, status.Errorf(codes.NotFound, "unknown trigger %q", req.GetTrigger())
	}
	db := n.database()
	if db == nil {
		return nil, status.Error(codes.Unavailable, "not started")
	}
	workflow, err := strconv.ParseInt(req.GetWorkflow().GetId(), 10, 64)
	if err != nil || workflow <= 0 || req.GetWorkflow().GetKind() != "element" {
		return &pluginv1.PollResponse{Cursor: req.GetCursor()}, nil
	}
	after, _ := strconv.ParseInt(req.GetCursor(), 10, 64)
	st := site(&pluginv1.CallContext{Site: req.GetSite()})
	rows, err := db.QueryContext(ctx, `SELECT i.review_seq, i.id, i.newsletter, i.subject, COALESCE(i.element, 0), i.review_token, COALESCE(i.review_by, 0), i.review_send
		FROM issues i JOIN newsletters n ON n.site = i.site AND n.id = i.newsletter
		WHERE i.site = $1 AND n.approval_workflow = $2 AND i.review_state = 'pending' AND i.review_seq > $3 ORDER BY i.review_seq LIMIT $4`,
		st, workflow, after, approvalMatches)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	defer func() { _ = rows.Close() }()
	res := &pluginv1.PollResponse{Cursor: req.GetCursor()}
	for rows.Next() {
		var seq, id, nl, element, by int64
		var subject, token string
		var send bool
		if err := rows.Scan(&seq, &id, &nl, &subject, &element, &token, &by, &send); err != nil {
			return nil, status.Error(codes.Unavailable, "database")
		}
		// the data of the case: which issue, and the token of this request
		// (a step of another request or workflow cannot use it)
		d, _ := json.Marshal(map[string]any{"newsletter": nl, "issue": id, "subject": subject, "page": element,
			"asked_by": by, "send": send, "review": token})
		res.Matches = append(res.Matches, &pluginv1.PollResponse_Match{Id: "review-" + strconv.FormatInt(seq, 10), DataJson: string(d)})
		res.Cursor = strconv.FormatInt(seq, 10)
	}
	if rows.Err() != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	return res, nil
}

// RunStep is the step pro.newsletter.decide (manifest workflow_steps):
// it approves or rejects the issue the case was started for. Only the
// workflow the newsletter names may decide, only on its site, only for
// the request the case carries (its token), and only while it is pending;
// the same decision again is done already (a step may run twice).
func (n *newsletter) RunStep(ctx context.Context, req *pluginv1.RunStepRequest) (*pluginv1.RunStepResponse, error) {
	if req.GetStep() != "decide" {
		return nil, status.Error(codes.InvalidArgument, "unknown step")
	}
	db := n.database()
	if db == nil {
		return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_RETRY, Message: "the plugin is starting"}, nil
	}
	var cfg struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if json.Unmarshal([]byte(req.GetConfigJson()), &cfg) != nil || (cfg.Decision != "approve" && cfg.Decision != "reject") {
		return failed("the step needs the decision approve or reject"), nil
	}
	// which request: from the trigger that started the case, as the wiki
	// kept it (the people of the case cannot change it)
	var trigger map[string]string
	_ = json.Unmarshal([]byte(req.GetWorkflow().GetTriggerJson()), &trigger)
	var data struct {
		Issue  int64
		Review string
	}
	data.Issue, _ = strconv.ParseInt(trigger["trigger.data.issue"], 10, 64)
	data.Review = trigger["trigger.data.review"]
	if data.Issue <= 0 || len(data.Review) != 32 {
		return failed("the case was not started by the trigger of an approval of a newsletter issue"), nil
	}
	workflow, err := strconv.ParseInt(req.GetWorkflow().GetWorkflow().GetId(), 10, 64)
	if err != nil || workflow <= 0 {
		return failed("the case names no workflow"), nil
	}
	st := site(req.GetWorkflow().GetContext())
	state := "approved"
	if cfg.Decision == "reject" {
		state = "rejected"
	}
	note := shorten(strings.TrimSpace(cfg.Note), reviewNoteMax)
	var nl int64
	var revoke string
	var sends bool
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		var approver int64
		var current, token sql.NullString
		var send bool
		var mandate sql.NullString
		var outdated bool
		var by sql.NullInt64
		err := tx.QueryRowContext(ctx, `SELECT i.newsletter, n.approval_workflow, i.review_state, i.review_token, i.review_send, i.review_mandate, i.review_outdated, i.review_by
			FROM issues i JOIN newsletters n ON n.site = i.site AND n.id = i.newsletter WHERE i.id = $1 AND i.site = $2 AND i.state = 'draft' FOR UPDATE OF i`,
			data.Issue, st).Scan(&nl, &approver, &current, &token, &send, &mandate, &outdated, &by)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return errStep{"the issue is gone or was sent already"}
		case err != nil:
			return err
		case approver != workflow:
			return errStep{"this workflow does not approve the issues of the newsletter"}
		case token.String != data.Review:
			return errStep{"the issue was asked for approval again or the request was withdrawn: the newer case decides"}
		case current.String == state:
			return nil // decided already (the step ran again)
		case current.String != "pending":
			return errStep{"the request was decided otherwise already"}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET review_state = $2, review_note = NULLIF($3, ''), reviewed_at = now() WHERE id = $1`, data.Issue, state, note); err != nil {
			return err
		}
		if state == "approved" && send && mandate.Valid {
			// right after the approval: the job scheduled-send sends it now,
			// in the name of the person who asked, with all checks again
			sends = true
			if _, err := tx.ExecContext(ctx, `UPDATE issues SET scheduled_at = now(), scheduled_by = $2, scheduled_mandate = $3, scheduled_outdated = $4,
					scheduled_revision = NULL, schedule_error = NULL, schedule_tries = 0, review_mandate = NULL WHERE id = $1`, data.Issue, by, mandate.String, outdated); err != nil {
				return err
			}
		} else if mandate.Valid {
			revoke = mandate.String
			if _, err := tx.ExecContext(ctx, `UPDATE issues SET review_mandate = NULL WHERE id = $1`, data.Issue); err != nil {
				return err
			}
		}
		return audit(ctx, tx, st, "pro.newsletter.issue."+map[string]string{"approved": "approve", "rejected": "reject"}[state], nl,
			map[string]any{"issue": data.Issue, "workflow": workflow, "case": req.GetWorkflow().GetCase().GetId(), "note": note != "", "send": sends})
	})
	var stepErr errStep
	switch {
	case errors.As(err, &stepErr):
		return failed(stepErr.why), nil
	case err != nil:
		return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_RETRY, Message: "the database did not answer"}, nil
	}
	n.revokeMandate(ctx, st, revoke)
	out, _ := json.Marshal(map[string]any{"decision": state, "sends": sends})
	msg := "The issue is " + state + "."
	if sends {
		msg += " It goes out within a minute."
	}
	return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_DONE, OutputJson: string(out), Message: msg}, nil
}

// errStep: a decision the step cannot make, with why.
type errStep struct{ why string }

func (e errStep) Error() string { return e.why }

func failed(why string) *pluginv1.RunStepResponse {
	return &pluginv1.RunStepResponse{Result: pluginv1.RunStepResponse_RESULT_FAILED, Message: why}
}
