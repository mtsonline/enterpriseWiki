package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
)

// leaveContact is the update that ends a contact: only the hash of the
// address stays (data protection: nothing more than what proves the
// earlier consent ended).
const leaveContact = `UPDATE contacts SET state = 'left', left_at = now(), address = NULL, name = '', confirm_hash = NULL`

// contactsPage is how many contacts one answer lists.
const contactsPage = 100

// contact is a contact as the actions show it.
type contact struct {
	ID      int64  `json:"id"`
	Address string `json:"address"`
	Name    string `json:"name"`
	Lang    string `json:"language"` // "" for the wiki's default language
	AddedAt string `json:"added_at"`
	// the proof of the consent: how it was given ("manager" or "signup"),
	// the version of its text and when it was confirmed
	Source      string `json:"source"`
	Consent     string `json:"consent"`
	ConfirmedAt string `json:"confirmed_at,omitempty"`
}

// listContacts lists the active contacts of a newsletter in pages of
// contactsPage, optionally those whose address or name contains q.
func listContacts(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	q := strings.ToLower(r.URL.Query().Get("q"))
	st := siteOf(r)
	rows, err := db.QueryContext(r.Context(), `SELECT id, address, name, lang, to_char(added_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'),
		source, consent_version, COALESCE(to_char(confirmed_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')
		FROM contacts WHERE site = $5 AND newsletter = $1 AND state = 'active' AND id > $2
		AND ($3 = '' OR strpos(lower(address), $3) > 0 OR strpos(lower(name), $3) > 0)
		ORDER BY id LIMIT $4`, nl, after, q, contactsPage+1, st)
	if err != nil {
		dbError(w)
		return
	}
	defer func() { _ = rows.Close() }()
	out := []contact{}
	for rows.Next() {
		var c contact
		if err := rows.Scan(&c.ID, &c.Address, &c.Name, &c.Lang, &c.AddedAt, &c.Source, &c.Consent, &c.ConfirmedAt); err != nil {
			dbError(w)
			return
		}
		out = append(out, c)
	}
	if rows.Err() != nil {
		dbError(w)
		return
	}
	next := ""
	if len(out) > contactsPage {
		out = out[:contactsPage]
		next = strconv.FormatInt(out[len(out)-1].ID, 10)
	}
	var active int
	if err := db.QueryRowContext(r.Context(), `SELECT count(*) FROM contacts WHERE site = $2 AND newsletter = $1 AND state = 'active'`, nl, st).Scan(&active); err != nil {
		dbError(w)
		return
	}
	// the own consent texts of blocks that these contacts agreed to
	versions := []string{}
	for _, c := range out {
		if strings.HasPrefix(c.Consent, "custom-") {
			versions = append(versions, c.Consent)
		}
	}
	texts := map[string]string{}
	if len(versions) > 0 {
		trows, err := db.QueryContext(r.Context(), `SELECT version, text FROM consent_texts WHERE version = ANY($1)`, versions)
		if err != nil {
			dbError(w)
			return
		}
		defer func() { _ = trows.Close() }()
		for trows.Next() {
			var v, t string
			if err := trows.Scan(&v, &t); err != nil {
				dbError(w)
				return
			}
			texts[v] = t
		}
		if trows.Err() != nil {
			dbError(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"contacts": out, "active": active, "next": next, "consent_texts": texts})
}

// addContact adds an active contact. The person confirms the contact's
// consent (the schema demands "consent": true). An address that is already
// an active contact stays as it is (added: false, the same id).
func addContact(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		Address  string `json:"address"`
		Name     string `json:"name"`
		Language string `json:"language"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	addr, err := normalAddress(in.Address)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	lang, ok := normalLang(in.Language)
	if !ok {
		http.Error(w, "language: not a language tag", http.StatusBadRequest)
		return
	}
	call := plugin.Call(r.Context())
	st := site(call)
	var id int64
	added := false
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		err := tx.QueryRowContext(r.Context(), `SELECT id FROM contacts WHERE site = $3 AND newsletter = $1 AND state = 'active' AND lower(address) = $2`, nl, addr, st).Scan(&id)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		// the consent the manager confirms takes the place of a sign-up
		// that still waits for its confirmation
		if _, err := tx.ExecContext(r.Context(), `DELETE FROM contacts WHERE site = $3 AND newsletter = $1 AND state = 'pending' AND lower(address) = $2`, nl, addr, st); err != nil {
			return err
		}
		h := addressHash(addr)
		if err := tx.QueryRowContext(r.Context(), `INSERT INTO contacts (site, newsletter, address, name, lang, state, source, consent_version, added_by, address_hash, confirmed_at)
			VALUES ($7, $1, $2, $3, $8, 'active', 'manager', $4, $5, $6, now()) RETURNING id`, nl, addr, cleanName(in.Name), consentManager, personID(call), h[:], st, lang).Scan(&id); err != nil {
			return err
		}
		added = true
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.contact.add", nl, map[string]any{"contact": id})
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		// added at the same moment by someone else: the same contact
		http.Error(w, "the address was just added", http.StatusConflict)
		return
	}
	if err != nil {
		dbError(w)
		return
	}
	code := http.StatusCreated
	if !added {
		code = http.StatusOK
	}
	writeJSON(w, code, map[string]any{"id": id, "added": added})
}

// removeContact ends a contact of the newsletter; only the hash of its
// address stays.
func removeContact(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	id, ok := pathID(w, r, "contact")
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	found := false
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), leaveContact+` WHERE id = $1 AND site = $3 AND newsletter = $2 AND state = 'active'`, id, nl, site(call))
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return nil
		}
		found = true
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.contact.remove", nl, map[string]any{"contact": id})
	})
	switch {
	case err != nil:
		dbError(w)
	case !found:
		http.Error(w, "no such contact", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// normalAddress checks a bare e-mail address (no name, no list, no line
// break) and returns it in lower case.
func normalAddress(s string) (string, error) {
	s = strings.TrimSpace(s)
	a, err := mail.ParseAddress(s)
	if err != nil || a.Name != "" || a.Address != s || len(s) > 254 || strings.ContainsAny(s, "\r\n<>") {
		return "", errors.New("not a single e-mail address")
	}
	return strings.ToLower(s), nil
}

// addressHash is the SHA-256 of an address in lower case.
func addressHash(addr string) [32]byte { return sha256.Sum256([]byte(strings.ToLower(addr))) }

// newContact is an address (normalised), a name (one line) and a
// language (normalised, or "" for the wiki's default language) to add.
type newContact struct {
	address, name, lang string
}

// langTag is a language as the wiki names languages ("de", "pt-BR").
var langTag = regexp.MustCompile(`^[a-z]{2,3}(-[A-Za-z0-9]{1,8})?$`)

// normalLang normalises a language of a contact ("DE" and " de " are "de";
// "" stays ""); ok is false for a value that is no language tag.
func normalLang(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", true
	}
	base, region, _ := strings.Cut(s, "-")
	if region != "" {
		s = strings.ToLower(base) + "-" + region
	} else {
		s = strings.ToLower(s)
	}
	return s, langTag.MatchString(s)
}

// contactSource is how contacts that are added at once came: the source
// and the version of their consent; replacePending makes them take the
// place of sign-ups that wait for their confirmation (when a manager
// confirmed the consent of each, as with an import).
type contactSource struct {
	source, consent string
	replacePending  bool
}

// addContactsTx adds the contacts in a few statements within tx (never a
// statement per contact): not those that are contacts already, nor those
// that left the newsletter before (only their hash is kept). It returns
// how many were added and how many had left.
func addContactsTx(ctx context.Context, tx *sql.Tx, st string, nl int64, list []newContact, src contactSource, by int64) (added, left int, err error) {
	if len(list) == 0 {
		return 0, 0, nil
	}
	addrs := make([]string, len(list))
	names := make([]string, len(list))
	langs := make([]string, len(list))
	hashes := make([][]byte, len(list))
	for i, c := range list {
		h := addressHash(c.address)
		addrs[i], names[i], langs[i], hashes[i] = c.address, c.name, c.lang, h[:]
	}
	if err := tx.QueryRowContext(ctx, `SELECT count(DISTINCT address_hash) FROM contacts l WHERE l.site = $1 AND l.newsletter = $2 AND l.state = 'left'
		AND l.address_hash = ANY($3::bytea[])
		AND NOT EXISTS (SELECT 1 FROM contacts a WHERE a.site = $1 AND a.newsletter = $2 AND a.state = 'active' AND a.address_hash = l.address_hash)`,
		st, nl, hashes).Scan(&left); err != nil {
		return 0, 0, err
	}
	if src.replacePending {
		if _, err := tx.ExecContext(ctx, `DELETE FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'pending' AND lower(address) = ANY($3::text[])`, st, nl, addrs); err != nil {
			return 0, 0, err
		}
	}
	// ON CONFLICT: an address added at the same time by someone else
	res, err := tx.ExecContext(ctx, `INSERT INTO contacts (site, newsletter, address, name, lang, state, source, consent_version, added_by, address_hash, confirmed_at)
		SELECT $1, $2, u.address, u.name, u.lang, 'active', $8, $4, $5, u.hash, now()
		FROM unnest($3::text[], $6::text[], $7::bytea[], $9::text[]) AS u(address, name, hash, lang)
		WHERE NOT EXISTS (SELECT 1 FROM contacts c WHERE c.site = $1 AND c.newsletter = $2
			AND (c.state = 'active' AND lower(c.address) = u.address OR c.state = 'left' AND c.address_hash = u.hash))
		ON CONFLICT DO NOTHING`,
		st, nl, addrs, src.consent, by, names, hashes, src.source, langs)
	if err != nil {
		return 0, 0, err
	}
	k, _ := res.RowsAffected()
	return int(k), left, nil
}
