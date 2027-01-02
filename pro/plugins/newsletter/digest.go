package main

// Issues from the content of the wiki. Who manages a newsletter can have
// a draft issue made regularly from the new pages of a category of the
// wiki: every few days the job digest lists the pages created since the
// last run (title and link), as the person who set it up may see them, in
// a new issue page of the newsletter. The person gives a mandate for this
// (Host.Mandates), which holds as long as the wiki allows mandates; after
// that the digest stops and says so until someone sets it up again. An
// issue made this way is a draft: it never goes out by itself.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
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
	// digestUses: runs a mandate of a digest allows (the wiki allows 100)
	digestUses = 100
	// digestPages: the new pages one issue lists at most (the newest ones)
	digestPages = 50
	// digestBatch: newsletters one run of the job handles per site
	digestBatch = 10
)

// digestDays are the lengths of a mandate the digest asks for, longest
// first: the wiki allows mandates up to its limit core.plugins.
// sdk_mandate_days (90 by default, at most 366), which the plugin cannot
// read; a day less than the limit, since the limit counts from the moment
// the wiki checks.
var digestDays = []int{365, 180, 89, 60, 30, 14, 7, 1}

// digestPurpose names the one thing a mandate of a digest allows.
func digestPurpose(nl int64) string { return "digest:" + strconv.FormatInt(nl, 10) }

// setDigest (PUT …/digest) sets up the digest of a newsletter:
// {"category": number, "days": 1–31, "recursive": bool}. The person who
// manages the newsletter gives a mandate for it; setting it up again
// renews the mandate (in the name of that person). The first issue lists
// what is new from now on.
func (n *newsletter) setDigest(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		Category  int64 `json:"category"`
		Days      int   `json:"days"`
		Recursive bool  `json:"recursive"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Category <= 0 || in.Days < 1 || in.Days > 31 {
		http.Error(w, "the number of a category and every 1 to 31 days", http.StatusBadRequest)
		return
	}
	ctx := r.Context()
	call := plugin.Call(ctx)
	st := site(call)
	// a category the person may see (asked before the transaction)
	if _, err := n.host.Content.GetCategory(plugin.ForCall(ctx), &pluginv1.GetCategoryRequest{Ref: &pluginv1.ObjectRef{Kind: "category", Id: strconv.FormatInt(in.Category, 10)}}); err != nil {
		if status.Code(err) == codes.NotFound || status.Code(err) == codes.PermissionDenied {
			http.Error(w, "no category with this number that you may see", http.StatusBadRequest)
			return
		}
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	m, until, err := n.digestMandate(ctx, nl)
	if err != nil {
		mandateError(w, err)
		return
	}
	var before string
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		var old sql.NullString
		err := tx.QueryRowContext(ctx, `SELECT digest_mandate FROM newsletters WHERE site = $1 AND id = $2 FOR UPDATE`, st, nl).Scan(&old)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		before = old.String
		if _, err := tx.ExecContext(ctx, `UPDATE newsletters SET digest_category = $3, digest_days = $4, digest_recursive = $5, digest_by = $6,
				digest_mandate = $7, digest_until = $8, digest_last = COALESCE(CASE WHEN digest_category = $3 THEN digest_last END, now()), digest_error = NULL
			WHERE site = $1 AND id = $2`, st, nl, in.Category, in.Days, in.Recursive, personID(call), m, until); err != nil {
			return err
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.digest", nl, map[string]any{"category": in.Category, "days": in.Days, "recursive": in.Recursive})
	})
	if err != nil {
		n.revokeMandate(ctx, st, m)
		answerChange(w, err)
		return
	}
	if before != m {
		n.revokeMandate(ctx, st, before)
	}
	writeJSON(w, http.StatusOK, map[string]any{"until": until.UTC().Format(time.RFC3339)})
}

// digestMandate asks for the longest mandate the wiki allows for the
// digest of a newsletter.
func (n *newsletter) digestMandate(ctx context.Context, nl int64) (string, time.Time, error) {
	var err error
	for _, days := range digestDays {
		until := time.Now().AddDate(0, 0, days)
		var m *pluginv1.Mandate
		m, err = n.host.Mandates.CreateMandate(plugin.ForCall(ctx), &pluginv1.CreateMandateRequest{
			Purpose: digestPurpose(nl), NotAfter: timestamppb.New(until), Uses: digestUses,
			Label: &pluginv1.LocalizedText{Text: map[string]string{
				"en": "Make a draft issue of a newsletter from new pages of the wiki, regularly",
				"de": "Regelmäßig eine Entwurfs-Ausgabe eines Newsletters aus neuen Seiten des Wikis anlegen"}}})
		if err == nil {
			return m.GetId(), until, nil
		}
		if status.Code(err) != codes.InvalidArgument || !strings.Contains(status.Convert(err).Message(), "not_after") {
			return "", time.Time{}, err
		}
	}
	return "", time.Time{}, err
}

// stopDigest (DELETE …/digest) ends the digest; its mandate is revoked.
func (n *newsletter) stopDigest(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	ctx := r.Context()
	call := plugin.Call(ctx)
	var mandate string
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		var m sql.NullString
		var cat int64
		err := tx.QueryRowContext(ctx, `SELECT digest_mandate, digest_category FROM newsletters WHERE site = $1 AND id = $2 FOR UPDATE`, site(call), nl).Scan(&m, &cat)
		if errors.Is(err, sql.ErrNoRows) {
			return errNotFound
		}
		if err != nil {
			return err
		}
		if cat == 0 {
			return errNoDigest
		}
		mandate = m.String
		if _, err := tx.ExecContext(ctx, `UPDATE newsletters SET digest_category = 0, digest_by = NULL, digest_mandate = NULL, digest_until = NULL, digest_error = NULL
			WHERE site = $1 AND id = $2`, site(call), nl); err != nil {
			return err
		}
		return audit(ctx, tx, call.GetSite(), "pro.newsletter.digest_stopped", nl, map[string]any{})
	})
	if errors.Is(err, errNoDigest) {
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

// digestState is the digest of a newsletter as the settings show it.
type digestState struct {
	Category  int64  `json:"category"`
	Days      int    `json:"days"`
	Recursive bool   `json:"recursive"`
	By        int64  `json:"by,omitempty"`
	Until     string `json:"until,omitempty"`
	Last      string `json:"last,omitempty"`
	Error     string `json:"error,omitempty"`
}

// readDigest reads the digest of a newsletter (category 0: none).
func readDigest(ctx context.Context, db *sql.DB, st string, nl int64) (digestState, error) {
	var d digestState
	var by sql.NullInt64
	var until, last sql.NullTime
	var why sql.NullString
	err := db.QueryRowContext(ctx, `SELECT digest_category, digest_days, digest_recursive, digest_by, digest_until, digest_last, digest_error
		FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&d.Category, &d.Days, &d.Recursive, &by, &until, &last, &why)
	if errors.Is(err, sql.ErrNoRows) {
		return digestState{Days: 7}, nil
	}
	d.By, d.Error = by.Int64, why.String
	if until.Valid {
		d.Until = until.Time.UTC().Format(time.RFC3339)
	}
	if last.Valid {
		d.Last = last.Time.UTC().Format(time.RFC3339)
	}
	return d, err
}

// errNoDigest: the newsletter has no digest.
var errNoDigest = errors.New("the newsletter makes no issues from the wiki")

// runDigests (job digest, per site) makes the issues of the digests that
// are due. A trial run (dryRun) only counts them.
func (n *newsletter) runDigests(ctx context.Context, st string, dryRun bool) (string, error) {
	db := n.database()
	if db == nil {
		return "", errors.New("not started")
	}
	rows, err := db.QueryContext(ctx, `SELECT id FROM newsletters
		WHERE site = $1 AND digest_category > 0 AND digest_mandate IS NOT NULL AND digest_last + make_interval(days => digest_days) <= now()
		ORDER BY digest_last, id LIMIT $2`, st, digestBatch)
	if err != nil {
		return "", err
	}
	var list []int64
	for rows.Next() {
		var nl int64
		if err := rows.Scan(&nl); err != nil {
			_ = rows.Close()
			return "", err
		}
		list = append(list, nl)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return "", err
	}
	if dryRun {
		return fmt.Sprintf("%d digests due (trial run: nothing made)", len(list)), nil
	}
	made, empty, failed := 0, 0, 0
	for _, nl := range list {
		switch r, _ := n.digestOne(ctx, db, st, nl, false); r {
		case digestMade:
			made++
		case digestEmpty:
			empty++
		case digestFailed:
			failed++
		}
	}
	return fmt.Sprintf("%d issues made from the wiki, %d without new pages, %d failed", made, empty, failed), nil
}

// runDigest (POST …/digest/run) makes the issue of a digest now, as the
// job would (in the name of the person who set it up), without waiting
// for its days.
func (n *newsletter) runDigest(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	res, err := n.digestOne(r.Context(), db, site(plugin.Call(r.Context())), nl, true)
	switch {
	case res == digestBusy:
		http.Error(w, "the issue is being made right now", http.StatusConflict)
	case res == digestNone:
		http.Error(w, errNoDigest.Error(), http.StatusConflict)
	case res == digestFailed && err == nil:
		http.Error(w, "the issues from the wiki stopped; see why in the settings", http.StatusConflict)
	case res == digestFailed:
		http.Error(w, "the host did not answer", http.StatusBadGateway)
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"made": res == digestMade})
	}
}

type digestResult int

const (
	digestMade   digestResult = iota // an issue was made
	digestEmpty                      // no new pages
	digestFailed                     // stopped (err nil) or tried again later (err)
	digestNone                       // no digest set up
	digestBusy                       // another run makes it right now
	digestNotDue                     // its days have not passed
)

// digestOne makes the issue of one digest: the pages of the category
// created after the last run, as the person of the mandate may see them.
// A lock of the database keeps two runs (job and button, or two nodes of
// a cluster) from making the same issue twice; the row is read again
// under it. now: whether its days must have passed (false) or not.
func (n *newsletter) digestOne(ctx context.Context, db *sql.DB, st string, nl int64, now bool) (digestResult, error) {
	conn, err := db.Conn(ctx)
	if err != nil {
		return digestFailed, err
	}
	defer func() { _ = conn.Close() }()
	key := st + ":" + strconv.FormatInt(nl, 10)
	var locked bool
	if err := conn.QueryRowContext(ctx, `SELECT pg_try_advisory_lock(hashtext('pro.newsletter.digest'), hashtext($1))`, key).Scan(&locked); err != nil {
		return digestFailed, err
	}
	if !locked {
		return digestBusy, nil
	}
	defer func() {
		_, _ = conn.ExecContext(context.WithoutCancel(ctx), `SELECT pg_advisory_unlock(hashtext('pro.newsletter.digest'), hashtext($1))`, key)
	}()
	var category int64
	var recursive, due bool
	var mandate sql.NullString
	var last time.Time
	err = conn.QueryRowContext(ctx, `SELECT digest_category, digest_recursive, digest_mandate, digest_last, digest_last + make_interval(days => digest_days) <= now()
		FROM newsletters WHERE site = $1 AND id = $2 AND digest_category > 0`, st, nl).Scan(&category, &recursive, &mandate, &last, &due)
	if errors.Is(err, sql.ErrNoRows) {
		return digestNone, nil
	}
	if err != nil {
		return digestFailed, err
	}
	if !mandate.Valid {
		return digestFailed, nil // stopped; digest_error says why
	}
	if !due && !now {
		return digestNotDue, nil
	}
	res, err := n.host.Mandates.UseMandate(ctx, &pluginv1.UseMandateRequest{Id: mandate.String, Purpose: digestPurpose(nl), Site: st})
	if status.Code(err) == codes.NotFound {
		n.digestFailure(ctx, db, st, nl, mandate.String, "the mandate of the person who set it up was revoked, ran out, or the person's account is disabled: set it up again")
		return digestFailed, nil
	}
	if err != nil {
		return digestFailed, err // tried again at the next run
	}
	pctx := plugin.WithCall(ctx, res.GetContext())
	started := time.Now()
	var pages []*pluginv1.Element
	cursor := ""
	for len(pages) < digestPages {
		list, err := n.host.Content.ListElements(plugin.ForCall(pctx), &pluginv1.ListElementsRequest{
			Category: &pluginv1.ObjectRef{Kind: "category", Id: strconv.FormatInt(category, 10)}, Recursive: recursive,
			UpdatedSince: timestamppb.New(last), Page: &pluginv1.PageRequest{Size: 100, Cursor: cursor}})
		if status.Code(err) == codes.NotFound || status.Code(err) == codes.PermissionDenied {
			n.digestFailure(ctx, db, st, nl, mandate.String, "the person who set it up may no longer see the category")
			return digestFailed, nil
		}
		if err != nil {
			return digestFailed, err
		}
		for _, e := range list.GetElements() {
			// new pages only (changed ones were there before; made
			// after this run began: the next run lists them), not the
			// newsletter's own issues and templates
			created := e.GetCreatedAt().AsTime()
			if created.After(last) && !created.After(started) && !strings.HasPrefix(e.GetType(), pluginID+".") && len(pages) < digestPages {
				pages = append(pages, e)
			}
		}
		cursor = list.GetPage().GetNextCursor()
		if cursor == "" {
			break
		}
	}
	if len(pages) == 0 {
		if _, err := db.ExecContext(ctx, `UPDATE newsletters SET digest_last = $3, digest_error = NULL WHERE site = $1 AND id = $2`, st, nl, started); err != nil {
			return digestFailed, err
		}
		return digestEmpty, nil
	}
	title, source := digestPage(pages, last, res.GetContext().GetLanguage())
	e, err := n.createPage(pctx, nl, issueType, title, "markdown", source)
	if err != nil {
		n.digestFailure(ctx, db, st, nl, mandate.String, "the issue page could not be made: "+status.Convert(err).Message())
		return digestFailed, nil
	}
	element, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	err = inTx(ctx, db, func(tx *sql.Tx) error {
		var id int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO issues (site, newsletter, subject, element, created_by) VALUES ($1, $2, $3, $4, NULLIF($5, 0)) RETURNING id`,
			st, nl, title, element, personID(res.GetContext())).Scan(&id); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE newsletters SET digest_last = $3, digest_error = NULL WHERE site = $1 AND id = $2`, st, nl, started); err != nil {
			return err
		}
		return audit(ctx, tx, st, "pro.newsletter.issue.add", nl, map[string]any{"issue": id, "element": element, "digest": len(pages)})
	})
	if err != nil {
		return digestFailed, err // the page stays a page of the wiki; the next run tries again
	}
	return digestMade, nil
}

// digestPage is the title and the Markdown of an issue from new pages:
// each page as a link to it, with the beginning of its text (as the lists
// of the wiki show it), in the language of the person.
func digestPage(pages []*pluginv1.Element, since time.Time, lang string) (title, source string) {
	if strings.HasPrefix(lang, "de") {
		title = "Neu seit " + since.Format("02.01.2006")
	} else {
		title = "New since " + since.Format("2 January 2006")
	}
	// the oldest first, as they came (the host lists the newest first)
	slices.SortStableFunc(pages, func(a, b *pluginv1.Element) int {
		return a.GetCreatedAt().AsTime().Compare(b.GetCreatedAt().AsTime())
	})
	var b strings.Builder
	for _, e := range pages {
		t := pickTitle(e.GetTitle().GetText(), e.GetLanguage(), e.GetRef().GetId())
		b.WriteString("- [" + markdownText(t) + "](/e/" + e.GetRef().GetId() + ")\n")
		if sum := markdownText(e.GetSummary()); sum != "" {
			b.WriteString("\n  " + sum + "\n\n")
		}
	}
	return title, b.String()
}

// markdownText escapes the characters of a title that Markdown would read
// as markup (a title is text, never a link or a block of its own).
func markdownText(s string) string {
	var b strings.Builder
	for _, r := range strings.Join(strings.Fields(s), " ") {
		if strings.ContainsRune("\\`*_{}[]()<>#+-.!|~:", r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// digestFailure stops a digest that cannot go on and keeps why, until
// someone sets it up again or stops it; its mandate is revoked.
func (n *newsletter) digestFailure(ctx context.Context, db *sql.DB, st string, nl int64, mandate, why string) {
	err := inTx(ctx, db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `UPDATE newsletters SET digest_mandate = NULL, digest_error = $3 WHERE site = $1 AND id = $2`, st, nl, shorten(why, 500)); err != nil {
			return err
		}
		return audit(ctx, tx, st, "pro.newsletter.digest_failed", nl, map[string]any{"error": shorten(why, 500)})
	})
	if err == nil {
		n.revokeMandate(ctx, st, mandate)
	}
}
