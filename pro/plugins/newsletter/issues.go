package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// sendPortion is how many contacts one outbox entry of list mail names;
// the wiki's limit core.plugins.sdk_bulk_portion is 200 by default.
const sendPortion = 100

// recipientsLimit is the key of the plugin's limit of recipients of an
// issue (plugin.yaml, limits).
const recipientsLimit = "pro.newsletter.recipients"

// issue is an issue as the actions show it.
type issue struct {
	ID         int64  `json:"id"`
	Subject    string `json:"subject"`
	Body       string `json:"body"`
	State      string `json:"state"`
	UpdatedAt  string `json:"updated_at"`
	SentAt     string `json:"sent_at,omitempty"`
	Recipients int    `json:"recipients,omitempty"`
	// Element is the page of an issue written as a page, Revision its
	// version that went out
	Element  int64 `json:"element,omitempty"`
	Revision int64 `json:"revision,omitempty"`
	// ScheduledAt: the moment of a planned send; ScheduleError: why the
	// last planned send did not go out
	ScheduledAt   string `json:"scheduled_at,omitempty"`
	ScheduleError string `json:"schedule_error,omitempty"`
	// ReviewState: pending, approved or rejected (approval.go), with the
	// note of the decision
	ReviewState string `json:"review_state,omitempty"`
	ReviewNote  string `json:"review_note,omitempty"`
}

// issueInput is the body of a new or changed draft.
type issueInput struct {
	Subject string `json:"subject"`
	Body    string `json:"body"`
}

// valid tells what is wrong with a draft, or "" (the limits of the
// schema and of the table; a subject is one line, as in the e-mail).
func (in issueInput) valid() string {
	switch {
	case in.Subject == "" || utf8.RuneCountInString(in.Subject) > 190 || !oneLine(in.Subject):
		return "the subject is one line of 1 to 190 characters"
	case in.Body == "" || utf8.RuneCountInString(in.Body) > 17000:
		return "the text has 1 to 17000 characters"
	}
	return ""
}

// errNotDraft: the issue was sent and stays as it is.
var errNotDraft = errors.New("the issue was sent and cannot change")

// errIsPage: the issue is written as a page and changes on its page.
var errIsPage = errors.New("the issue is a page; change it on its page")

// listIssues lists the latest 100 issues of a newsletter, newest first.
func listIssues(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	rows, err := db.QueryContext(r.Context(), `SELECT id, subject, body, state,
		to_char(updated_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		COALESCE(to_char(sent_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''), COALESCE(recipients, 0),
		COALESCE(element, 0), COALESCE(revision, 0),
		COALESCE(to_char(scheduled_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''), COALESCE(schedule_error, ''),
		COALESCE(review_state, ''), COALESCE(review_note, '')
		FROM issues WHERE site = $2 AND newsletter = $1 ORDER BY id DESC LIMIT 100`, nl, siteOf(r))
	if err != nil {
		dbError(w)
		return
	}
	defer func() { _ = rows.Close() }()
	out := []issue{}
	for rows.Next() {
		var x issue
		if err := rows.Scan(&x.ID, &x.Subject, &x.Body, &x.State, &x.UpdatedAt, &x.SentAt, &x.Recipients, &x.Element, &x.Revision, &x.ScheduledAt, &x.ScheduleError, &x.ReviewState, &x.ReviewNote); err != nil {
			dbError(w)
			return
		}
		out = append(out, x)
	}
	if rows.Err() != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"issues": out})
}

// addIssue writes a new draft.
func addIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in issueInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if msg := in.valid(); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	var id int64
	if err := db.QueryRowContext(r.Context(), `INSERT INTO issues (site, newsletter, subject, body, created_by) VALUES ($5, $1, $2, $3, $4) RETURNING id`,
		nl, in.Subject, in.Body, personID(plugin.Call(r.Context())), siteOf(r)).Scan(&id); err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// updateIssue changes a draft; a sent issue stays as it was sent (409).
func updateIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	var in issueInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	if msg := in.valid(); msg != "" {
		http.Error(w, msg, http.StatusBadRequest)
		return
	}
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := lockDraft(r.Context(), tx, siteOf(r), nl, id); err != nil {
			return err
		}
		// an issue written as a page is changed on its page
		res, err := tx.ExecContext(r.Context(), `UPDATE issues SET subject = $2, body = $3, updated_at = now() WHERE id = $1 AND element IS NULL`, id, in.Subject, in.Body)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return errIsPage
		}
		return nil
	})
	answerChange(w, err)
}

// removeIssue deletes a draft; a sent issue is kept (409). The mandate of
// a planned send is revoked with it.
func (n *newsletter) removeIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	var mandate string
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := lockDraft(r.Context(), tx, siteOf(r), nl, id); err != nil {
			return err
		}
		return tx.QueryRowContext(r.Context(), `DELETE FROM issues WHERE id = $1 RETURNING COALESCE(scheduled_mandate, '')`, id).Scan(&mandate)
	})
	if err == nil {
		n.revokeMandate(r.Context(), siteOf(r), mandate)
	}
	answerChange(w, err)
}

// maxTestPeople bounds the people of the wiki one test goes to.
const maxTestPeople = 10

// testIssue sends the issue, marked as a test, to the person who asks
// (action test) or to people of the wiki the sender names (test-people) (by e-mail address or user name,
// as the sender may see them), through the outbox to their accounts: the
// wiki finds the addresses. A test never goes to other addresses, so it
// cannot carry mail to anyone outside the wiki.
func (n *newsletter) testIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	me := personID(call)
	if me == 0 {
		http.Error(w, "only a person can send a test", http.StatusForbidden)
		return
	}
	// people: e-mail addresses or user names, separated by commas,
	// semicolons or line breaks (a form field of the view)
	var in struct {
		People string `json:"people"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	people := strings.FieldsFunc(in.People, func(r rune) bool { return r == ',' || r == ';' || r == '\n' || r == '\r' })
	people = slices.DeleteFunc(people, func(s string) bool { return strings.TrimSpace(s) == "" })
	if len(people) == 0 && strings.HasSuffix(r.URL.Path, "/test-people") {
		http.Error(w, "name the people of the test", http.StatusBadRequest)
		return
	}
	if len(people) > maxTestPeople {
		http.Error(w, "a test goes to at most 10 people", http.StatusBadRequest)
		return
	}
	ids := []int64{me}
	if len(people) > 0 {
		ids = ids[:0]
		ctx := plugin.ForCall(r.Context())
		for _, who := range people {
			p, err := n.host.People.Resolve(ctx, &pluginv1.ResolveRequest{Identifier: strings.TrimSpace(who)})
			if err != nil {
				peopleError(w, err)
				return
			}
			if !slices.Contains(ids, p.GetRef().GetId()) {
				ids = append(ids, p.GetRef().GetId())
			}
		}
	}
	// the issue, for an issue written as a page the page as the person may
	// see it (asked before the transaction: the host is not part of it)
	c, err := n.readIssue(r.Context(), db, nl, id)
	if err != nil && !errors.Is(err, errNotFound) {
		contentError(w, err)
		return
	}
	if err == nil {
		err = inTx(r.Context(), db, func(tx *sql.Tx) error {
			l, err := lettersOf(r.Context(), tx, site(call), nl)
			if err != nil {
				return err
			}
			footer, fallback := l.footer, l.fallback
			startText, startHTML := map[string]string{}, map[string]string{}
			if l.webLink && c.URL != "" {
				for _, lang := range []string{"en", "de"} {
					startText[lang], startHTML[lang] = webLinkText(c.URL, lang), webLinkHTML(c.URL, lang)
				}
			}
			subj, _ := json.Marshal(map[string]string{"en": "[Test] " + testMarks(c.Subject, "en", fallback), "de": "[Test] " + testMarks(c.Subject, "de", fallback)})
			text, _ := json.Marshal(map[string]string{"en": startText["en"] + testMarks(c.Text, "en", fallback) + footer, "de": startText["de"] + testMarks(c.Text, "de", fallback) + footer})
			var htmlParts []byte
			if c.HTML != "" {
				htmlParts, _ = json.Marshal(map[string]string{"en": startHTML["en"] + testMarks(c.HTML, "en", fallback) + htmlFooter(footer, "en", false, false), "de": startHTML["de"] + testMarks(c.HTML, "de", fallback) + htmlFooter(footer, "de", false, false)})
			}
			people, _ := json.Marshal(ids)
			err = withHTML(r.Context(), tx, htmlParts, func(h any) error {
				var pictures any // only with the HTML part
				if h != nil {
					var err error
					if pictures, err = putPictures(r.Context(), tx, "test-"+strconv.FormatInt(id, 10)+"-"+strconv.FormatInt(time.Now().UnixNano(), 36), c.Pictures); err != nil {
						return err
					}
				}
				var preview any // the preview text goes with the HTML part only
				if h != nil && c.Preview != "" {
					b, _ := json.Marshal(map[string]string{"en": c.Preview, "de": c.Preview})
					preview = string(b)
				}
				_, err := tx.ExecContext(r.Context(), `SELECT ewiki_outbox.mail($1, ARRAY(SELECT jsonb_array_elements_text($2::jsonb)::bigint), NULL, $3::jsonb, $4::jsonb, NULL, NULL, NULL, $5::jsonb,
					images_key => $6::text, preheader => $7::jsonb)`, site(call), string(people), string(subj), string(text), h, pictures, preview)
				return err
			})
			if err != nil {
				return err
			}
			return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.issue.test", nl, map[string]any{"issue": id, "people": ids})
		})
	}
	answerChange(w, err)
}

// withHTML queues an e-mail with its HTML part, or with the text part only
// where the administration did not allow HTML for the plugin (the outbox
// refuses it with 42501; a savepoint keeps the transaction).
func withHTML(ctx context.Context, tx *sql.Tx, htmlParts []byte, queue func(h any) error) error {
	if htmlParts == nil {
		return queue(nil)
	}
	if _, err := tx.ExecContext(ctx, `SAVEPOINT with_html`); err != nil {
		return err
	}
	err := queue(string(htmlParts))
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" && strings.Contains(pgErr.Message, "HTML") {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT with_html`); err != nil {
			return err
		}
		return queue(nil)
	}
	return err
}

// sendIssue sends a draft to every active contact as list mail, in
// portions, and keeps it as sent: everything in one transaction, so the
// issue is either sent to all of them and marked, or not at all. A
// newsletter with more contacts than the plugin's limit is refused before
// anything is queued.
func (n *newsletter) sendIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	// translations older than the original go out only when the sender
	// confirms it (send-outdated): a translation may have come first
	mandate := scheduledMandate(r.Context(), db, siteOf(r), id)
	sent, err := n.send(r.Context(), db, nl, id, strings.HasSuffix(r.URL.Path, "/send-outdated"))
	if err != nil {
		sendError(w, err)
		return
	}
	// sent by hand before its time: the schedule's mandate is not needed
	n.revokeMandate(r.Context(), siteOf(r), mandate)
	writeJSON(w, http.StatusOK, map[string]any{"sent": sent})
}

// outdatedError: translations older than the original, not confirmed.
type outdatedError struct{ langs []string }

func (e outdatedError) Error() string {
	return "the translations " + strings.Join(e.langs, ", ") + " are older than the original: send with send-outdated to include them"
}

// sendError answers a send that did not happen.
func sendError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	var outdated outdatedError
	var needs errNeedsApproval
	switch {
	case errors.As(err, &outdated):
		http.Error(w, outdated.Error(), http.StatusConflict)
	case errors.As(err, &needs):
		http.Error(w, needs.Error(), http.StatusConflict)
	case errors.Is(err, errAudienceTooLarge):
		http.Error(w, "the newsletter has more recipients than an issue may reach (limit "+recipientsLimit+")", http.StatusConflict)
	case errors.Is(err, errTooMany):
		http.Error(w, "the newsletter has more contacts than an issue may reach (limit "+recipientsLimit+")", http.StatusConflict)
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		// the administration did not allow list mail for the plugin
		http.Error(w, pgErr.Message, http.StatusForbidden)
	case errors.Is(err, errNotFound), errors.Is(err, errNotDraft), errors.Is(err, errIsPage):
		answerChange(w, err)
	case errors.Is(err, errHost):
		http.Error(w, "the host did not answer", http.StatusBadGateway)
	case status.Code(err) != codes.Unknown:
		// a refusal of the host (people or content), as the sender may see them
		contentError(w, err)
	default:
		answerChange(w, err)
	}
}

// errHost: the host did not answer a question of the plugin.
var errHost = errors.New("the host did not answer")

// send sends an issue as list mail to every active contact, with the
// rights of the person of the call in ctx (by hand, or through the
// mandate of a scheduled send): the people and groups of the wiki as the
// sender may see them, the page as the sender may see it now. Everything
// that follows is stored in one transaction: the mail in the outbox, the
// issue as sent (no longer scheduled) and the audit entry; the issue is
// locked, so it never goes out twice. withOutdated includes translations
// older than the original, otherwise they stop the send.
func (n *newsletter) send(ctx context.Context, db *sql.DB, nl, id int64, withOutdated bool) (int, error) {
	call := plugin.Call(ctx)
	limit, err := n.limit(ctx, recipientsLimit)
	if err != nil {
		return 0, errHost
	}
	// the people and groups of the wiki, as the sender may see them (asked
	// before the transaction: the host is not part of it)
	wiki, err := n.audienceAddresses(plugin.ForCall(ctx), db, site(call), nl, limit)
	if err != nil {
		return 0, err
	}
	// the issue, for an issue written as a page the page as the sender may
	// see it now (the version that goes out is recorded with it)
	c, err := n.readIssue(ctx, db, nl, id)
	if err != nil {
		return 0, err
	}
	if len(c.Outdated) > 0 {
		if !withOutdated {
			return 0, outdatedError{c.Outdated}
		}
		c.withOutdated()
	}
	sent := 0
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		if err := lockDraft(ctx, tx, site(call), nl, id); err != nil {
			return err
		}
		// an approval holds for exactly the content that goes out
		if err := checkApproval(ctx, tx, site(call), nl, id, c); err != nil {
			return err
		}
		if err := addWikiContacts(ctx, tx, site(call), nl, wiki, personID(call)); err != nil {
			return err
		}
		var count int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM contacts WHERE site = $2 AND newsletter = $1 AND state = 'active'`, nl, site(call)).Scan(&count); err != nil {
			return err
		}
		if count > limit {
			return errTooMany
		}
		l, err := lettersOf(ctx, tx, site(call), nl)
		if err != nil {
			return err
		}
		fallback := l.fallback
		// the link to one's subscriptions, with a token for each contact
		prefs, err := preferencesOf(ctx, tx, call, nl)
		if err != nil {
			return err
		}
		l.preferences = prefs.url != ""
		subj, text, htmlParts := mailParts(c, l)
		after := int64(0)
		for {
			portion, last, err := contactPortion(ctx, tx, site(call), nl, after, fallback, c, prefs)
			if err != nil {
				return err
			}
			if len(portion) == 0 {
				break
			}
			addrs := make([]string, 0, len(portion))
			for _, r := range portion {
				addrs = append(addrs, r["address"].(string))
			}
			if err := prefs.keepLinks(ctx, tx, site(call), addrs); err != nil {
				return err
			}
			b, _ := json.Marshal(portion)
			if err := withHTML(ctx, tx, htmlParts, func(h any) error {
				var pictures any // only with the HTML part; kept once for all portions
				if h != nil {
					var err error
					if pictures, err = putPictures(ctx, tx, "issue-"+strconv.FormatInt(id, 10), c.Pictures); err != nil {
						return err
					}
				}
				var preview any // the preview texts go with the HTML part only
				if h != nil {
					preview = previewParts(c)
				}
				_, err := tx.ExecContext(ctx, `SELECT ewiki_outbox.bulk_mail($1, $2::jsonb, $3::jsonb, $4::jsonb, $5::jsonb, images_key => $6::text, preheader => $7::jsonb)`,
					site(call), string(b), string(subj), string(text), h, pictures, preview)
				return err
			}); err != nil {
				return err
			}
			sent += len(portion)
			after = last
		}
		// the subject and, for a page, the version that went out; a
		// schedule ends with the send (its mandate is revoked after it)
		var scheduled sql.NullTime // the row is locked (lockDraft)
		if err := tx.QueryRowContext(ctx, `SELECT scheduled_at FROM issues WHERE id = $1`, id).Scan(&scheduled); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE issues SET state = 'sent', sent_at = now(), sent_by = $2, recipients = $3, subject = $4, revision = NULLIF($5, 0),
				scheduled_at = NULL, scheduled_by = NULL, scheduled_mandate = NULL, scheduled_outdated = false, scheduled_revision = NULL, schedule_error = NULL, schedule_tries = 0
			WHERE id = $1`, id, personID(call), sent, c.Subject, c.Revision); err != nil {
			return err
		}
		detail := map[string]any{"issue": id, "recipients": sent}
		if scheduled.Valid {
			detail["scheduled"] = scheduled.Time.UTC().Format(time.RFC3339)
		}
		if c.Element != 0 {
			detail["element"], detail["revision"] = c.Element, c.Revision
			revisions := map[string]int64{}
			for lang, v := range c.Versions {
				revisions[lang] = v.Revision
			}
			detail["revisions"] = revisions // the version that went out in each language
			if len(c.Outdated) > 0 {
				detail["outdated"] = c.Outdated // confirmed by the sender
			}
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.issue.send", nl, detail)
	})
	return sent, err
}

// errTooMany: more contacts than the limit of recipients allows.
var errTooMany = errors.New("too many recipients")

// mailParts are the subject, the text and the HTML (JSON null for none)
// of list mail for an issue, by language: for a page one of each version,
// for a text issue the text with the line to leave in English and German.
// previewParts are the preview texts of an issue page by language (JSON
// null for none): they go with the HTML part only.
func previewParts(c issueContent) any {
	out := map[string]string{}
	for lang, v := range c.Versions {
		if v.Preview != "" {
			out[lang] = v.Preview
		}
	}
	if len(out) == 0 {
		return nil
	}
	b, _ := json.Marshal(out)
	return string(b)
}

func mailParts(c issueContent, l letters) (subject, text, htmlParts []byte) {
	subjects, texts, htmls := map[string]string{}, map[string]string{}, map[string]string{}
	add := func(lang, subj, body, page, url string) {
		startText, startHTML := "", ""
		if l.webLink && url != "" {
			startText, startHTML = webLinkText(url, lang), webLinkHTML(url, lang)
		}
		subjects[lang] = personalize(subj)
		texts[lang] = startText + personalize(body) + l.footer + "\n\n--\n" + leaveLine(lang) + ": {{unsubscribe_url}}"
		if l.preferences {
			texts[lang] += "\n" + preferencesLine(lang)
		}
		if page != "" {
			htmls[lang] = startHTML + personalize(page) + htmlFooter(l.footer, mailLang(lang), true, l.preferences)
		}
	}
	if len(c.Versions) == 0 {
		add("en", c.Subject, c.Text, c.HTML, "")
		add("de", c.Subject, c.Text, c.HTML, "")
	}
	for lang, v := range c.Versions {
		add(lang, v.Subject, v.Text, v.HTML, v.URL)
	}
	subject, _ = json.Marshal(subjects)
	text, _ = json.Marshal(texts)
	if len(htmls) > 0 {
		htmlParts, _ = json.Marshal(htmls)
	}
	return subject, text, htmlParts
}

// mailLang is the language of the plugin's own words in an e-mail in
// lang: German for German, else English.
func mailLang(lang string) string {
	if base, _, _ := strings.Cut(lang, "-"); base == "de" {
		return "de"
	}
	return "en"
}

// leaveLine is the line before the address to leave the list, in the
// language of an e-mail.
func leaveLine(lang string) string {
	if mailLang(lang) == "de" {
		return "Um diesen Newsletter nicht mehr zu erhalten"
	}
	return "To receive this newsletter no more"
}

// contactPortion returns the next sendPortion active contacts after the id
// after, as recipients of list mail with their name for {{person.display_name}} (the
// fallback for a contact without one), the link to their subscriptions
// (with prefs) and their language, and the last id.
// For a page the language is that of the version the contact gets (see
// issueContent.versionFor); for a text issue the contact's own.
func contactPortion(ctx context.Context, tx *sql.Tx, st string, nl, after int64, fallback string, c issueContent, prefs preferenceLinks) ([]map[string]any, int64, error) {
	rows, err := tx.QueryContext(ctx, `SELECT id, address, name, lang FROM contacts WHERE site = $4 AND newsletter = $1 AND state = 'active' AND id > $2 ORDER BY id LIMIT $3`,
		nl, after, sendPortion, st)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()
	var out []map[string]any
	last := after
	for rows.Next() {
		var id int64
		var addr, name, lang string
		if err := rows.Scan(&id, &addr, &name, &lang); err != nil {
			return nil, 0, err
		}
		if name == "" {
			name = fallback
		}
		if len(c.Versions) > 0 {
			lang = c.versionFor(lang)
		} else if lang != "" {
			lang = mailLang(lang) // the text issue has the words of the plugin in English and German
		}
		vars := map[string]string{"display_name": name}
		if prefs.url != "" {
			vars[preferencesVar] = prefs.link(addr)
		}
		recipient := map[string]any{"address": addr, "subscription": id, "vars": vars}
		if lang != "" {
			recipient["lang"] = lang
		}
		out = append(out, recipient)
		last = id
	}
	return out, last, rows.Err()
}

// lockDraft locks the issue of the newsletter of the site for a change:
// errNotFound if there is none, errNotDraft if it was sent.
func lockDraft(ctx context.Context, tx *sql.Tx, st string, nl, id int64) error {
	var state string
	err := tx.QueryRowContext(ctx, `SELECT state FROM issues WHERE id = $1 AND site = $3 AND newsletter = $2 FOR UPDATE`, id, nl, st).Scan(&state)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return errNotFound
	case err != nil:
		return err
	case state != "draft":
		return errNotDraft
	}
	return nil
}

// issuePath reads the newsletter and the issue of the path.
func issuePath(w http.ResponseWriter, r *http.Request) (nl, id int64, ok bool) {
	if nl, ok = pathID(w, r, "newsletter"); !ok {
		return 0, 0, false
	}
	id, ok = pathID(w, r, "issue")
	return nl, id, ok
}

// limit reads a limit of the plugin as the administration set it.
func (n *newsletter) limit(ctx context.Context, key string) (int64, error) {
	res, err := n.host.GetSettings(ctx, &pluginv1.GetSettingsRequest{})
	if err != nil {
		return 0, err
	}
	if v, ok := res.GetLimits()[key]; ok {
		return v, nil
	}
	return 0, errors.New("unknown limit " + strconv.Quote(key))
}

// letters is what the newsletter adds to its e-mails: the footer (for
// example the imprint) as it ends an e-mail, or "" when none is set, the
// name for {{person.display_name}} of a contact without one, and whether
// an issue page starts with the link to its page.
type letters struct {
	footer, fallback string
	webLink          bool
	// preferences: each e-mail links to the page of one's subscriptions
	// ({{var.preferences_url}}, preferences.go)
	preferences bool
}

// lettersOf reads what the newsletter adds to its e-mails.
func lettersOf(ctx context.Context, tx *sql.Tx, st string, nl int64) (letters, error) {
	var l letters
	err := tx.QueryRowContext(ctx, `SELECT footer, name_fallback, web_link FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&l.footer, &l.fallback, &l.webLink)
	if errors.Is(err, sql.ErrNoRows) {
		return letters{}, nil
	}
	if err != nil {
		return letters{}, err
	}
	if l.footer != "" {
		l.footer = "\n\n--\n" + l.footer
	}
	return l, nil
}

// webLinkText and webLinkHTML start an issue page with the link to its
// page (the address in the wiki, in the language of the e-mail).
func webLinkText(url, lang string) string {
	if mailLang(lang) == "de" {
		return "Im Browser ansehen: " + url + "\n\n"
	}
	return "View in the browser: " + url + "\n\n"
}

func webLinkHTML(url, lang string) string {
	label := "View in the browser"
	if mailLang(lang) == "de" {
		label = "Im Browser ansehen"
	}
	return `<p><a href="` + html.EscapeString(url) + `">` + label + `</a></p>`
}

// settings are the settings of a newsletter.
type settings struct {
	Footer         string `json:"footer"`
	NameFallback   string `json:"name_fallback"`
	WelcomeSubject string `json:"welcome_subject"`
	WelcomeBody    string `json:"welcome_body"`
	WebLink        bool   `json:"web_link"`
	TextOnly       bool   `json:"text_only"`
	// ApprovalWorkflow is the workflow that approves issues (0: none)
	ApprovalWorkflow int64 `json:"approval_workflow"`
	// PreferencesPage is the page with the block "My subscriptions" that
	// each issue links to (0: none; preferences.go)
	PreferencesPage int64 `json:"preferences_page"`
}

// settingsInput is the body of a change of the settings: a field that is
// missing stays as it is.
type settingsInput struct {
	Footer         *string `json:"footer"`
	NameFallback   *string `json:"name_fallback"`
	WelcomeSubject *string `json:"welcome_subject"`
	WelcomeBody    *string `json:"welcome_body"`
	WebLink        *bool   `json:"web_link"`
	TextOnly       *bool   `json:"text_only"`
	// ApprovalWorkflow: the number of a workflow the person may see, 0 for none
	ApprovalWorkflow *int64 `json:"approval_workflow"`
	// PreferencesPage: the number of a page with the block "My
	// subscriptions" the person may see, 0 for none
	PreferencesPage *int64 `json:"preferences_page"`
}

// readSettings reads the settings of a newsletter (the defaults if the
// plugin does not know it yet).
func readSettings(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, st string, nl int64) (settings, error) {
	var out settings
	err := q.QueryRowContext(ctx, `SELECT footer, name_fallback, welcome_subject, welcome_body, web_link, text_only, approval_workflow, preferences_page FROM newsletters WHERE site = $1 AND id = $2`, st, nl).
		Scan(&out.Footer, &out.NameFallback, &out.WelcomeSubject, &out.WelcomeBody, &out.WebLink, &out.TextOnly, &out.ApprovalWorkflow, &out.PreferencesPage)
	if errors.Is(err, sql.ErrNoRows) {
		return settings{}, nil
	}
	return out, err
}

// valid tells what is wrong with the settings, or "".
func (s settings) valid() string {
	switch {
	case utf8.RuneCountInString(s.Footer) > 2000:
		return "the footer has at most 2000 characters"
	case utf8.RuneCountInString(s.NameFallback) > 100 || !oneLine(s.NameFallback):
		return "the name fallback is one line of at most 100 characters"
	case utf8.RuneCountInString(s.WelcomeSubject) > 190 || !oneLine(s.WelcomeSubject):
		return "the subject of the welcome e-mail is one line of at most 190 characters"
	case utf8.RuneCountInString(s.WelcomeBody) > 10000:
		return "the welcome e-mail has at most 10000 characters"
	case (s.WelcomeSubject == "") != (s.WelcomeBody == ""):
		return "the welcome e-mail needs both a subject and a text, or neither"
	}
	return ""
}

// getSettings answers the settings of a newsletter.
func getSettings(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	s, err := readSettings(r.Context(), db, siteOf(r), nl)
	if err != nil {
		dbError(w)
		return
	}
	d, err := readDigest(r.Context(), db, siteOf(r), nl)
	if err != nil {
		dbError(w)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": nl, "digest": d, "footer": s.Footer, "name_fallback": s.NameFallback,
		"welcome_subject": s.WelcomeSubject, "welcome_body": s.WelcomeBody, "web_link": s.WebLink, "text_only": s.TextOnly, "approval_workflow": s.ApprovalWorkflow,
		"preferences_page": s.PreferencesPage})
}

// putSettings changes the settings of a newsletter (who manages it); the
// fields that the body leaves out stay as they are.
func (n *newsletter) putSettings(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in settingsInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	call := plugin.Call(r.Context())
	// a workflow that approves: one the person may see (asked before the
	// transaction: the host is not part of it)
	if in.ApprovalWorkflow != nil && *in.ApprovalWorkflow != 0 {
		if msg := n.checkApprovalWorkflow(r.Context(), *in.ApprovalWorkflow); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
	}
	// the page of one's subscriptions: one the person may see, with the block
	if in.PreferencesPage != nil && *in.PreferencesPage != 0 {
		if msg := n.checkPreferencesPage(r.Context(), *in.PreferencesPage); msg != "" {
			http.Error(w, msg, http.StatusBadRequest)
			return
		}
	}
	invalid := ""
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		var cur settings
		err := tx.QueryRowContext(r.Context(), `SELECT footer, name_fallback, welcome_subject, welcome_body, web_link, text_only, approval_workflow, preferences_page FROM newsletters WHERE site = $1 AND id = $2 FOR UPDATE`,
			site(call), nl).Scan(&cur.Footer, &cur.NameFallback, &cur.WelcomeSubject, &cur.WelcomeBody, &cur.WebLink, &cur.TextOnly, &cur.ApprovalWorkflow, &cur.PreferencesPage)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound // the action's wrapper registers every newsletter it is called for
		}
		if err != nil {
			return err
		}
		for _, f := range []struct{ dst, v *string }{{&cur.Footer, in.Footer}, {&cur.NameFallback, in.NameFallback},
			{&cur.WelcomeSubject, in.WelcomeSubject}, {&cur.WelcomeBody, in.WelcomeBody}} {
			if f.v != nil {
				*f.dst = strings.TrimSpace(*f.v)
			}
		}
		if in.WebLink != nil {
			cur.WebLink = *in.WebLink
		}
		if in.TextOnly != nil {
			cur.TextOnly = *in.TextOnly
		}
		if in.ApprovalWorkflow != nil {
			if *in.ApprovalWorkflow < 0 {
				invalid = "approval_workflow: the number of a workflow, or 0"
				return nil
			}
			cur.ApprovalWorkflow = *in.ApprovalWorkflow
		}
		if in.PreferencesPage != nil {
			if *in.PreferencesPage < 0 {
				invalid = "preferences_page: the number of a page, or 0"
				return nil
			}
			cur.PreferencesPage = *in.PreferencesPage
		}
		if invalid = cur.valid(); invalid != "" {
			return nil
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE newsletters SET footer = $3, name_fallback = $4, welcome_subject = $5, welcome_body = $6, web_link = $7, text_only = $8, approval_workflow = $9, preferences_page = $10 WHERE site = $1 AND id = $2`,
			site(call), nl, cur.Footer, cur.NameFallback, cur.WelcomeSubject, cur.WelcomeBody, cur.WebLink, cur.TextOnly, cur.ApprovalWorkflow, cur.PreferencesPage); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.settings", nl, map[string]any{
			"footer": cur.Footer != "", "name_fallback": cur.NameFallback != "", "welcome": cur.WelcomeBody != "", "web_link": cur.WebLink, "text_only": cur.TextOnly, "approval_workflow": cur.ApprovalWorkflow, "preferences_page": cur.PreferencesPage})
	})
	switch {
	case errors.Is(err, errNotFound):
		http.Error(w, "not found", http.StatusNotFound)
	case err != nil:
		dbError(w)
	case invalid != "":
		http.Error(w, invalid, http.StatusBadRequest)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
