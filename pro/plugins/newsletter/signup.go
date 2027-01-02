package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Signing up with double opt-in. The block "Newsletter sign-up" is a
// public form of the wiki (manifest public_forms: signup): the wiki draws
// it, also for guests, checks the fields, limits the attempts and sends
// the settings of the block (the newsletter) and the fields here. The
// address becomes a pending contact and gets an e-mail with a link to the
// wiki's confirmation page (confirm_pages: signup); only the button there
// makes it an active contact. A sign-up that is not confirmed in time is
// deleted (job pending-cleanup). The answers never tell whether an address
// is a contact already.

// The versions of the consent texts a contact agreed to: the manager's
// confirmation when adding (contacts.go) and the text of the sign-up form
// in plugin.yaml. A new text gets a new version.
const (
	consentManager = "manager-1"
	consentSignup  = "signup-1"
)

const (
	pendingLimit = "pro.newsletter.pending"      // sign-ups waiting per newsletter
	pendingDays  = "pro.newsletter.pending_days" // days a sign-up waits for its confirmation
)

// errPendingFull: too many sign-ups of the newsletter wait for their
// confirmation (a guard against filling the database).
var errPendingFull = errors.New("too many pending sign-ups")

// signUp takes a sign-up from the public form: a pending contact and the
// e-mail with the link to confirm, in one transaction.
func (n *newsletter) signUp(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		// the settings of the block as the wiki read them from the page:
		// the consent text the person saw when the block has its own
		Settings struct {
			ConsentText string `json:"consent_text"`
		} `json:"settings"`
		Fields struct {
			Address string `json:"address"`
			Name    string `json:"name"`
			Consent bool   `json:"consent"`
		} `json:"fields"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || !in.Fields.Consent {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	addr, err := normalAddress(in.Fields.Address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	call := plugin.Call(r.Context())
	st := site(call)
	page := pageOf(call.GetFormPage())
	// only a newsletter the plugin knows (made with its action or used by
	// someone with a permission on it): the block names it by a number
	var titleJSON []byte
	var footer string
	err = db.QueryRowContext(r.Context(), `SELECT title, footer FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&titleJSON, &footer)
	if errors.Is(err, sql.ErrNoRows) {
		http.Error(w, "no such newsletter", http.StatusNotFound)
		return
	}
	if err != nil {
		dbError(w)
		return
	}
	title := map[string]string{}
	_ = json.Unmarshal(titleJSON, &title)
	maxPending, err := n.limit(r.Context(), pendingLimit)
	if err != nil {
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	version, consentText := consentOf(in.Settings.ConsentText)
	// the language the person signed up in: the issues come in it, where
	// an issue page has a version in it
	lang, ok := normalLang(plugin.Call(r.Context()).GetLanguage())
	if !ok {
		lang = ""
	}
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		if consentText != "" {
			if _, err := tx.ExecContext(r.Context(), `INSERT INTO consent_texts (version, text) VALUES ($1, $2) ON CONFLICT (version) DO NOTHING`, version, consentText); err != nil {
				return err
			}
		}
		return askConsent(r.Context(), tx, call, nl, addr, cleanName(in.Fields.Name), version, page, lang, maxPending, title, footer)
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errPendingFull):
		http.Error(w, "too many sign-ups wait for their confirmation", http.StatusTooManyRequests)
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		// the administration did not allow e-mail to other addresses
		http.Error(w, pgErr.Message, http.StatusForbidden)
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		// the same address at the same moment: one of them waits
		w.WriteHeader(http.StatusAccepted)
	case err != nil:
		dbError(w)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}

// askConsent makes a sign-up of addr to the newsletter wait for the link of
// its e-mail (double opt-in) in tx: a contact already gets nothing (and
// the answer is the same), a sign-up that waits gets a new link (the old
// one ends), a new one counts against the limit of waiting sign-ups
// (errPendingFull). The e-mail goes into the outbox of tx.
func askConsent(ctx context.Context, tx *sql.Tx, call *pluginv1.CallContext, nl int64, addr, name, version string, page signupPage, lang string, maxPending int64, title map[string]string, footer string) error {
	st := site(call)
	token, hash, err := newToken()
	if err != nil {
		return err
	}
	var active bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'active' AND lower(address) = $3)`,
		st, nl, addr).Scan(&active); err != nil {
		return err
	}
	if active {
		return nil // a contact already: nothing to confirm, and the answer is the same
	}
	// a sign-up that waits gets a new link (the old one ends); a new
	// one counts against the limit of waiting sign-ups
	res, err := tx.ExecContext(ctx, `UPDATE contacts SET confirm_hash = $4, name = $5, consent_version = $6, added_at = now(),
			page_id = $7, page_title = $8, page_path = $9, lang = $10
			WHERE site = $1 AND newsletter = $2 AND state = 'pending' AND lower(address) = $3`, st, nl, addr, hash[:], name, version,
		page.id, page.title, page.path, lang)
	if err != nil {
		return err
	}
	if k, _ := res.RowsAffected(); k == 0 {
		var waiting int64
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'pending'`, st, nl).Scan(&waiting); err != nil {
			return err
		}
		if waiting >= maxPending {
			return errPendingFull
		}
		ah := addressHash(addr)
		if _, err := tx.ExecContext(ctx, `INSERT INTO contacts (site, newsletter, address, name, state, source, consent_version, confirm_hash, address_hash, page_id, page_title, page_path, lang)
				VALUES ($1, $2, $3, $4, 'pending', 'signup', $5, $6, $7, $8, $9, $10, $11)`, st, nl, addr, name, version, hash[:], ah[:],
			page.id, page.title, page.path, lang); err != nil {
			return err
		}
	}
	return confirmMail(ctx, tx, call, title, footer, addr, token)
}

// confirmMail puts the e-mail with the link to confirm into the outbox of
// the transaction (to this one address, which needs the administration's
// permission for e-mail to other addresses).
func confirmMail(ctx context.Context, tx *sql.Tx, call *pluginv1.CallContext, title map[string]string, footer, addr, token string) error {
	link := strings.TrimRight(call.GetSiteUrl(), "/") + "/app/confirm/" + pluginID + "/signup?token=" + url.QueryEscape(token)
	name := func(lang string) string {
		if t := title[lang]; t != "" {
			return t
		}
		for _, t := range title {
			return t
		}
		return "Newsletter"
	}
	subject, _ := json.Marshal(map[string]string{
		"en": "Please confirm: " + name("en"),
		"de": "Bitte bestätigen: " + name("de")})
	// only the confirmation, the link and the footer (imprint): the e-mail
	// carries no advertising (it goes out before any consent)
	foot := ""
	if footer != "" {
		foot = "\n\n--\n" + footer
	}
	body, _ := json.Marshal(map[string]string{
		"en": "Someone signed up this address for the newsletter \"" + name("en") + "\".\n\nTo receive it, confirm with this link: " + link +
			"\n\nIf it was not you, do nothing: without the confirmation the address is deleted." + foot,
		"de": "Jemand hat diese Adresse für den Newsletter „" + name("de") + "“ angemeldet.\n\nUm ihn zu erhalten, bestätigen Sie mit diesem Link: " + link +
			"\n\nWaren Sie es nicht, tun Sie nichts: Ohne Bestätigung wird die Adresse gelöscht." + foot})
	_, err := tx.ExecContext(ctx, `SELECT ewiki_outbox.mail($1, NULL, NULL, $2::jsonb, $3::jsonb, NULL, NULL, ARRAY[$4]::text[])`,
		site(call), string(subject), string(body), addr)
	return err
}

// welcomeMail puts the newsletter's welcome e-mail to a contact who just
// confirmed into the outbox of tx, if the newsletter has one: with the
// contact's name and address for the placeholders and the footer. If the
// administration no longer allows e-mail to other addresses, the welcome
// is left out (a savepoint undoes only it): the confirmation never fails
// for it. It tells whether the welcome was queued.
func welcomeMail(ctx context.Context, tx *sql.Tx, st string, nl int64, addr, name string) (bool, error) {
	s, err := readSettings(ctx, tx, st, nl)
	if err != nil || s.WelcomeBody == "" {
		return false, err
	}
	if name == "" {
		name = s.NameFallback
	}
	fill := strings.NewReplacer(tagName, name, tagEmail, addr)
	foot := ""
	if s.Footer != "" {
		foot = "\n\n--\n" + s.Footer
	}
	subject, _ := json.Marshal(map[string]string{"en": fill.Replace(s.WelcomeSubject), "de": fill.Replace(s.WelcomeSubject)})
	body, _ := json.Marshal(map[string]string{
		"en": fill.Replace(s.WelcomeBody) + foot + "\n\n--\nYou can leave this newsletter with the link in every issue.",
		"de": fill.Replace(s.WelcomeBody) + foot + "\n\n--\nSie können diesen Newsletter mit dem Link in jeder Ausgabe abbestellen."})
	if _, err := tx.ExecContext(ctx, `SAVEPOINT welcome`); err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.mail($1, NULL, NULL, $2::jsonb, $3::jsonb, NULL, NULL, ARRAY[$4]::text[])`,
		st, string(subject), string(body), addr)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "42501" {
		_, err := tx.ExecContext(ctx, `ROLLBACK TO SAVEPOINT welcome`)
		return false, err
	}
	if err != nil {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `RELEASE SAVEPOINT welcome`)
	return err == nil, err
}

// confirmSignUp is the action of the wiki's confirmation page: the button
// there sends the token of the link. A pending contact becomes active; an
// unknown or expired token is 404 (the wiki then shows its own text).
func (n *newsletter) confirmSignUp(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	var in struct {
		Token string `json:"token"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Token == "" {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	days, err := n.limit(r.Context(), pendingDays)
	if err != nil {
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	hash := sha256.Sum256([]byte(in.Token))
	found := false
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		var id, nl int64
		var st, addr, name string
		err := tx.QueryRowContext(r.Context(), `SELECT id, site, newsletter, address, name FROM contacts
			WHERE state = 'pending' AND confirm_hash = $1 AND added_at > now() - make_interval(days => $2::int) FOR UPDATE`,
			hash[:], days).Scan(&id, &st, &nl, &addr, &name)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		// a manager may have added the address meanwhile: then the active
		// contact stays and the sign-up is done
		var active bool
		if err := tx.QueryRowContext(r.Context(), `SELECT EXISTS (SELECT 1 FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'active' AND lower(address) = lower($3))`,
			st, nl, addr).Scan(&active); err != nil {
			return err
		}
		if active {
			_, err := tx.ExecContext(r.Context(), `DELETE FROM contacts WHERE id = $1`, id)
			return err
		}
		if _, err := tx.ExecContext(r.Context(), `UPDATE contacts SET state = 'active', confirm_hash = NULL, confirmed_at = now() WHERE id = $1`, id); err != nil {
			return err
		}
		welcomed, err := welcomeMail(r.Context(), tx, st, nl, addr, name)
		if err != nil {
			return err
		}
		return audit(r.Context(), tx, st, "pro.newsletter.contact.confirm", nl, map[string]any{"contact": id, "welcome": welcomed})
	})
	switch {
	case err != nil:
		dbError(w)
	case !found:
		http.Error(w, "no such sign-up", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// cleanPending deletes the sign-ups that were not confirmed in time: they
// never gave consent (job pending-cleanup).
func (n *newsletter) cleanPending(ctx context.Context) (int64, error) {
	db := n.database()
	if db == nil {
		return 0, errors.New("not started")
	}
	days, err := n.limit(ctx, pendingDays)
	if err != nil {
		return 0, err
	}
	res, err := db.ExecContext(ctx, `DELETE FROM contacts WHERE state = 'pending' AND added_at <= now() - make_interval(days => $1::int)`, days)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RunJob runs the jobs of the plugin (manifest jobs).
func (n *newsletter) RunJob(ctx context.Context, req *pluginv1.RunJobRequest) (*pluginv1.RunJobResponse, error) {
	if req.GetName() == "digest" {
		summary, err := n.runDigests(ctx, site(&pluginv1.CallContext{Site: req.GetSite()}), req.GetDryRun())
		if err != nil {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		return &pluginv1.RunJobResponse{Summary: summary}, nil
	}
	if req.GetName() == "scheduled-send" {
		summary, err := n.sendScheduled(ctx, site(&pluginv1.CallContext{Site: req.GetSite()}), req.GetDryRun())
		if err != nil {
			return nil, status.Error(codes.Unavailable, err.Error())
		}
		return &pluginv1.RunJobResponse{Summary: summary}, nil
	}
	if req.GetName() != "pending-cleanup" {
		return nil, status.Error(codes.NotFound, "job")
	}
	k, err := n.cleanPending(ctx)
	if err != nil {
		return nil, status.Error(codes.Unavailable, err.Error())
	}
	return &pluginv1.RunJobResponse{Summary: strconv.FormatInt(k, 10) + " unconfirmed sign-ups deleted"}, nil
}

// consentOf is the version of the consent text a sign-up agreed to: the
// default of the form, or for a block with its own text "custom-" and the
// start of its SHA-256, with the text to keep.
func consentOf(text string) (version, keep string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return consentSignup, ""
	}
	h := sha256.Sum256([]byte(text))
	return "custom-" + hex.EncodeToString(h[:8]), text
}

// newToken is a token for the link of a confirmation (256 random bits,
// hex) and its SHA-256, which is all the plugin keeps.
func newToken() (string, [32]byte, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", [32]byte{}, err
	}
	t := hex.EncodeToString(b)
	return t, sha256.Sum256([]byte(t)), nil
}

// signupPage is the page of the block a sign-up came from, as the wiki
// named it (kept with the contact as the proof of the consent).
type signupPage struct {
	id          sql.NullInt64
	title, path string
}

// pageOf reads the page of a public form; the texts are cut to the
// columns (the wiki sends what the person saw, never more than that).
func pageOf(p *pluginv1.FormPage) signupPage {
	var out signupPage
	if id, err := strconv.ParseInt(p.GetId(), 10, 64); err == nil && id > 0 {
		out.id = sql.NullInt64{Int64: id, Valid: true}
	}
	out.title = cutRunes(strings.ReplaceAll(p.GetTitle(), "\x00", ""), 500)
	out.path = cutRunes(p.GetPath(), 2000)
	return out
}

// cutRunes keeps at most n characters of s.
func cutRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
