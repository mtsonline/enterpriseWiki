package main

// The page of one's subscriptions ("My subscriptions"). A page of the wiki
// with the block pro.newsletter.preferences shows, to everyone, guests too,
// a public live view (ui: preferences). Each issue of a newsletter whose
// setting preferences_page names such a page ends with a link to it that
// carries a token of the contact's address (?t=…). With that token the view
// lists the newsletters of the site whose contacts have this address, each
// with a button: leaving works at once, joining again only with a new
// consent through the e-mail with the link to confirm (double opt-in),
// since a token proves no consent. Without a token, or with one that names
// nothing, the view says how to get here. The plugin keeps only hashes:
// the token is HMAC-SHA256 of the lower-case address with a key of the
// site, and preference_links maps the SHA-256 of a token to the SHA-256 of
// its address, as a contact that left keeps it.

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	// preferencesView is the public view of the block (ui: preferences)
	preferencesView = "preferences"
	// preferencesMark is how the wiki marks the block in the HTML of a page
	// (the wrapper of a live block)
	preferencesMark = `data-island="` + pluginID + `/` + preferencesView + `"`
	// preferencesVar is the value of each recipient of list mail with the
	// address of the page and the token ({{var.preferences_url}})
	preferencesVar = "preferences_url"
	// preferencesConsent is the consent a contact gives who joins again on
	// the page of subscriptions: the e-mail with the link to confirm
	preferencesConsent = "preferences-1"
	// preferencesShown: newsletters the view lists at most
	preferencesShown = 50
	// maxVar is what the wiki allows for a value of a recipient
	maxVar = 200
)

// preferencesToken is the token of an address on the page of
// subscriptions: HMAC-SHA256 with the key of the site, in base64url.
func preferencesToken(key []byte, addr string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(strings.ToLower(addr)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// siteKey is the key of the tokens of a site, made the first time.
func siteKey(ctx context.Context, tx *sql.Tx, st string) ([]byte, error) {
	fresh := make([]byte, 32)
	if _, err := rand.Read(fresh); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO preference_keys (site, key) VALUES ($1, $2) ON CONFLICT (site) DO NOTHING`, st, fresh); err != nil {
		return nil, err
	}
	var key []byte
	err := tx.QueryRowContext(ctx, `SELECT key FROM preference_keys WHERE site = $1`, st).Scan(&key)
	return key, err
}

// preferenceLinks makes the links of one send: the address of the page of
// subscriptions (url, "" for none) and the key of the site.
type preferenceLinks struct {
	url string
	key []byte
}

// preferencesOf reads the page of subscriptions of a newsletter for a
// send: its address on the site of the call, if the newsletter names one
// and the address with a token fits into a value of a recipient.
func preferencesOf(ctx context.Context, tx *sql.Tx, call *pluginv1.CallContext, nl int64) (preferenceLinks, error) {
	var page int64
	if err := tx.QueryRowContext(ctx, `SELECT preferences_page FROM newsletters WHERE site = $1 AND id = $2`, site(call), nl).Scan(&page); err != nil || page == 0 {
		if errors.Is(err, sql.ErrNoRows) {
			err = nil
		}
		return preferenceLinks{}, err
	}
	base := strings.TrimRight(call.GetSiteUrl(), "/")
	url := base + "/e/" + strconv.FormatInt(page, 10)
	if base == "" || len(url)+len("?t=")+43 > maxVar {
		return preferenceLinks{}, nil // no address of the site, or too long: the issue goes out without the link
	}
	key, err := siteKey(ctx, tx, site(call))
	if err != nil {
		return preferenceLinks{}, err
	}
	return preferenceLinks{url: url, key: key}, nil
}

// link is the address of the page of subscriptions for one contact.
func (p preferenceLinks) link(addr string) string {
	return p.url + "?t=" + preferencesToken(p.key, addr)
}

// keepLinks records the tokens of the addresses of a portion of a send, so
// the page of subscriptions finds them (each once).
func (p preferenceLinks) keepLinks(ctx context.Context, tx *sql.Tx, st string, addrs []string) error {
	if p.url == "" || len(addrs) == 0 {
		return nil
	}
	tokens, hashes := make([][]byte, 0, len(addrs)), make([][]byte, 0, len(addrs))
	for _, a := range addrs {
		t := sha256.Sum256([]byte(preferencesToken(p.key, a)))
		h := addressHash(a)
		tokens, hashes = append(tokens, t[:]), append(hashes, h[:])
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO preference_links (site, token_hash, address_hash)
		SELECT $1, t, h FROM unnest($2::bytea[], $3::bytea[]) AS x(t, h) ON CONFLICT DO NOTHING`, st, tokens, hashes)
	return err
}

// preferencesLine is the line of an issue with the link to one's
// subscriptions, as text.
func preferencesLine(lang string) string {
	if mailLang(lang) == "de" {
		return "Ihre Abos verwalten: {{var." + preferencesVar + "}}"
	}
	return "Manage your subscriptions: {{var." + preferencesVar + "}}"
}

// preferencesHTML is that line as HTML (in the footer of an issue page).
func preferencesHTML(lang string) string {
	label := "Manage your subscriptions"
	if lang == "de" {
		label = "Ihre Abos verwalten"
	}
	return `<p style="margin:0 0 4px"><a style="color:#0c66e4" href="{{var.` + preferencesVar + `}}">` + label + `</a></p>`
}

// checkPreferencesPage tells what is wrong with a page as the page of
// subscriptions, as the person of the call may see it, or "".
func (n *newsletter) checkPreferencesPage(ctx context.Context, page int64) string {
	e, err := n.host.Content.GetElement(plugin.ForCall(ctx), &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(page, 10)}})
	switch {
	case status.Code(err) == codes.NotFound || status.Code(err) == codes.PermissionDenied:
		return "preferences_page: no page with this number that you may see"
	case err != nil:
		return "preferences_page: the host did not answer"
	case !strings.Contains(e.GetHtml(), preferencesMark):
		return "preferences_page: the page has no block \"My subscriptions\" (or the wiki does not show live blocks of the plugin)"
	}
	return ""
}

// subscription is one newsletter on the page of subscriptions.
type subscription struct {
	newsletter int64
	title      map[string]string
	state      string // active, pending, left
}

// subscriptionsOf lists the newsletters of the site whose contacts have
// the address of a token, and the address itself if a contact still has
// it (a contact that left keeps only its hash). ok is false for a token
// the plugin did not make.
func subscriptionsOf(ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}, st, token string) (list []subscription, addr string, addrHash []byte, ok bool, err error) {
	th := sha256.Sum256([]byte(token))
	err = q.QueryRowContext(ctx, `SELECT address_hash FROM preference_links WHERE site = $1 AND token_hash = $2`, st, th[:]).Scan(&addrHash)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, "", nil, false, nil
	}
	if err != nil {
		return nil, "", nil, false, err
	}
	// one row per newsletter: active before pending before left
	rows, err := q.QueryContext(ctx, `SELECT DISTINCT ON (c.newsletter) c.newsletter, n.title, c.state, COALESCE(c.address, '')
		FROM contacts c JOIN newsletters n ON n.site = c.site AND n.id = c.newsletter
		WHERE c.site = $1 AND c.address_hash = $2
		ORDER BY c.newsletter, CASE c.state WHEN 'active' THEN 0 WHEN 'pending' THEN 1 ELSE 2 END, c.id DESC
		LIMIT $3`, st, addrHash, preferencesShown)
	if err != nil {
		return nil, "", nil, false, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var s subscription
		var title []byte
		var a string
		if err := rows.Scan(&s.newsletter, &title, &s.state, &a); err != nil {
			return nil, "", nil, false, err
		}
		_ = json.Unmarshal(title, &s.title)
		if a != "" {
			addr = a
		}
		list = append(list, s)
	}
	return list, addr, addrHash, true, rows.Err()
}

// preferencesTree is the public view of the block: the reader's
// newsletters with a button each, or how to get here.
func (n *newsletter) preferencesTree(ctx context.Context, st, token, lang string) (node, error) {
	intro := node{"kind": "text", "text": tr(
		"Open this page with the link at the end of a newsletter e-mail. It shows the newsletters your address receives here.",
		"Öffnen Sie diese Seite mit dem Link am Ende einer Newsletter-E-Mail. Sie zeigt die Newsletter, die Ihre Adresse hier erhält.")}
	if token == "" {
		return node{"kind": "stack", "children": []node{intro}}, nil
	}
	db := n.database()
	if db == nil {
		return nil, status.Error(codes.Unavailable, "not started")
	}
	list, addr, _, ok, err := subscriptionsOf(ctx, db, st, token)
	if err != nil {
		return nil, status.Error(codes.Unavailable, "database")
	}
	if !ok || len(list) == 0 {
		return node{"kind": "stack", "children": []node{intro, {"kind": "notice", "tone": "warning", "text": tr(
			"This link names no subscription (any more). Use the link of a newer e-mail.",
			"Dieser Link nennt kein Abo (mehr). Nutzen Sie den Link einer neueren E-Mail.")}}}, nil
	}
	children := []node{{"kind": "text", "text": tr("Your newsletters on this site:", "Ihre Newsletter auf dieser Website:")}}
	for _, s := range list {
		name := pickTitle(s.title, lang, "Newsletter")
		p := node{"newsletter": strconv.FormatInt(s.newsletter, 10), "token": token}
		switch s.state {
		case "active":
			children = append(children,
				node{"kind": "text", "tone": "strong", "text": tr(name+": you receive it.", name+": Sie erhalten ihn.")},
				node{"kind": "button", "label": tr("Leave "+name, name+" abbestellen"), "action": "pro.newsletter.preferences.leave", "params": p, "variant": "secondary"})
		case "pending":
			children = append(children, node{"kind": "text", "tone": "strong", "text": tr(
				name+": waiting for your confirmation (see the e-mail with the link).",
				name+": wartet auf Ihre Bestätigung (siehe die E-Mail mit dem Link).")})
		default:
			children = append(children, node{"kind": "text", "tone": "strong", "text": tr(name+": you left it.", name+": Sie haben ihn abbestellt.")})
			if addr != "" {
				children = append(children, node{"kind": "button", "label": tr("Receive "+name+" again", name+" wieder erhalten"),
					"action": "pro.newsletter.preferences.join", "params": p, "variant": "secondary"})
			}
		}
	}
	if addr == "" {
		children = append(children, node{"kind": "text", "tone": "muted", "text": tr(
			"To receive a newsletter again, sign up on its page: after leaving every newsletter the wiki no longer keeps your address.",
			"Um einen Newsletter wieder zu erhalten, melden Sie sich auf seiner Seite an: Nach dem Abbestellen aller Newsletter behält das Wiki Ihre Adresse nicht mehr.")})
	} else {
		children = append(children, node{"kind": "text", "tone": "muted", "text": tr(
			"Leaving works at once. To receive a newsletter again you confirm it with the link of an e-mail.",
			"Abbestellen gilt sofort. Um einen Newsletter wieder zu erhalten, bestätigen Sie es mit dem Link einer E-Mail.")})
	}
	return node{"kind": "stack", "children": children}, nil
}

// preferenceInput is the body of the buttons of the view.
type preferenceInput struct {
	Newsletter string `json:"newsletter"`
	Token      string `json:"token"`
}

// readPreferenceInput reads and checks the body of a button of the view.
func readPreferenceInput(w http.ResponseWriter, r *http.Request) (nl int64, token string, ok bool) {
	var in preferenceInput
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return 0, "", false
	}
	nl, err := strconv.ParseInt(in.Newsletter, 10, 64)
	if err != nil || nl <= 0 || len(in.Token) < 16 || len(in.Token) > 512 {
		http.Error(w, "a newsletter and a token", http.StatusBadRequest)
		return 0, "", false
	}
	return nl, in.Token, true
}

// leavePreference (POST preferences/leave, public) ends the contact of the
// address of the token with one newsletter, at once, as the link to leave
// in each issue does.
func (n *newsletter) leavePreference(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, token, ok := readPreferenceInput(w, r)
	if !ok {
		return
	}
	st := siteOf(r)
	gone := false
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		_, _, hash, found, err := subscriptionsOf(r.Context(), tx, st, token)
		if err != nil || !found {
			return err
		}
		res, err := tx.ExecContext(r.Context(), leaveContact+` WHERE site = $1 AND newsletter = $2 AND address_hash = $3 AND state IN ('active', 'pending')`, st, nl, hash)
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return nil
		}
		gone = true
		return audit(r.Context(), tx, st, "pro.newsletter.contact.left", nl, map[string]any{"way": "preferences"})
	})
	switch {
	case err != nil:
		dbError(w)
	case !gone:
		http.Error(w, "no such subscription", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// joinPreference (POST preferences/join, public) asks for a new consent to
// a newsletter the address of the token left: a sign-up that waits for the
// link of its e-mail, as with the sign-up block. It needs the address,
// which the plugin knows only while another contact still has it.
func (n *newsletter) joinPreference(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, token, ok := readPreferenceInput(w, r)
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	st := site(call)
	maxPending, err := n.limit(r.Context(), pendingLimit)
	if err != nil {
		http.Error(w, "the host did not answer", http.StatusBadGateway)
		return
	}
	lang, okLang := normalLang(call.GetLanguage())
	if !okLang {
		lang = ""
	}
	found := false
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		list, addr, _, known, err := subscriptionsOf(r.Context(), tx, st, token)
		if err != nil || !known || addr == "" {
			return err
		}
		for _, s := range list {
			if s.newsletter == nl && s.state == "left" {
				found = true
			}
		}
		if !found {
			return nil
		}
		var titleJSON []byte
		var footer string
		if err := tx.QueryRowContext(r.Context(), `SELECT title, footer FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&titleJSON, &footer); err != nil {
			return err
		}
		title := map[string]string{}
		_ = json.Unmarshal(titleJSON, &title)
		return askConsent(r.Context(), tx, call, nl, addr, "", preferencesConsent, signupPage{}, lang, maxPending, title, footer)
	})
	var pgErr *pgconn.PgError
	switch {
	case errors.Is(err, errPendingFull):
		http.Error(w, "too many sign-ups wait for their confirmation", http.StatusTooManyRequests)
	case errors.As(err, &pgErr) && pgErr.Code == "42501":
		http.Error(w, pgErr.Message, http.StatusForbidden)
	case errors.As(err, &pgErr) && pgErr.Code == "23505":
		w.WriteHeader(http.StatusAccepted)
	case err != nil:
		dbError(w)
	case !found:
		http.Error(w, "no such subscription", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusAccepted)
	}
}
