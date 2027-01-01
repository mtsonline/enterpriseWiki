package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// newsletterType is the element type of a newsletter (plugin.yaml).
const newsletterType = "pro.newsletter.newsletter"

// errNotFound: nothing of that id in this newsletter.
var errNotFound = errors.New("not found")

// createNewsletter creates the page of a newsletter in the category of the
// query; the host has checked that the person may create pages there, and
// the Content service checks it again with the person's call token.
func (n *newsletter) createNewsletter(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
		Text  string `json:"text"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	call := plugin.Call(r.Context())
	lang := call.GetLanguage()
	if lang == "" {
		lang = "en"
	}
	// the page ends with the block that shows its contacts and issues to
	// who manages the newsletter (views.go); the editors may move it
	source := strings.TrimRight(in.Text, "\n") + "\n\n" + manageBlock
	body, _ := json.Marshal(map[string]any{"format": "markdown", "source": source, "fields": map[string]any{}})
	e, err := n.host.Content.CreateElement(plugin.ForCall(r.Context()), &pluginv1.CreateElementRequest{
		Type:     newsletterType,
		Category: &pluginv1.ObjectRef{Kind: "category", Id: r.URL.Query().Get("category")},
		Title:    &pluginv1.LocalizedText{Text: map[string]string{lang: in.Title}},
		BodyJson: string(body),
	})
	if err != nil {
		contentError(w, err)
		return
	}
	id, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	title, _ := json.Marshal(map[string]string{lang: in.Title})
	if db := n.database(); db != nil {
		// a failure here only delays it: the newsletter becomes known with
		// the first action on it
		_, _ = db.ExecContext(r.Context(), `INSERT INTO newsletters (site, id, title) VALUES ($1, $2, $3::jsonb) ON CONFLICT (site, id) DO UPDATE SET title = EXCLUDED.title`,
			site(call), id, string(title))
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id})
}

// knowNewsletter notes a newsletter of the site that the host has just
// checked, with the title of its page as the caller sees it (asked only
// the first time).
func (n *newsletter) knowNewsletter(ctx context.Context, db *sql.DB, st string, nl int64) error {
	var known bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM newsletters WHERE site = $1 AND id = $2)`, st, nl).Scan(&known); err != nil || known {
		return err
	}
	title := []byte("{}")
	if e, err := n.host.Content.GetElement(plugin.ForCall(ctx), &pluginv1.GetElementRequest{
		Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}}); err == nil {
		title, _ = json.Marshal(e.GetTitle().GetText())
	}
	_, err := db.ExecContext(ctx, `INSERT INTO newsletters (site, id, title) VALUES ($1, $2, $3::jsonb) ON CONFLICT (site, id) DO NOTHING`, st, nl, string(title))
	return err
}

// pathID reads a positive id of the path (the host checked the pattern).
func pathID(w http.ResponseWriter, r *http.Request, name string) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
	if err != nil || id <= 0 {
		http.Error(w, "invalid "+name, http.StatusBadRequest)
		return 0, false
	}
	return id, true
}

// personID is the id of the person of the call, 0 for anyone else.
func personID(call *pluginv1.CallContext) int64 {
	if call.GetPrincipal().GetKind() != pluginv1.Principal_KIND_PERSON {
		return 0
	}
	return call.GetPrincipal().GetPerson().GetId()
}

// site is the site of the call as the outbox names it.
// siteOf is the site of the request a handler serves. The ids of pages
// belong to a site, so every newsletter is its site and its id.
func siteOf(r *http.Request) string { return site(plugin.Call(r.Context())) }

func site(call *pluginv1.CallContext) string {
	if s := call.GetSite(); s != "" {
		return s
	}
	return "main"
}

// inTx runs fn in a transaction: committed if fn succeeds, else rolled back.
func inTx(ctx context.Context, db *sql.DB, fn func(*sql.Tx) error) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		_ = tx.Rollback()
		return err
	}
	return tx.Commit()
}

// audit records an event of a newsletter in the wiki's audit log through
// the outbox, in the plugin's transaction (grant audit.write): written
// exactly when the transaction commits.
func audit(ctx context.Context, tx *sql.Tx, siteName, action string, nl int64, detail map[string]any) error {
	if siteName == "" {
		siteName = "main"
	}
	b, err := json.Marshal(detail)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `SELECT ewiki_outbox.audit($1, $2, 'element', $3, $4::jsonb)`, siteName, action, nl, string(b))
	return err
}

// answerChange answers a change of an issue: 204, 404 or 409.
func answerChange(w http.ResponseWriter, err error) {
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, errNotFound):
		http.Error(w, "no such issue", http.StatusNotFound)
	case errors.Is(err, errNotDraft), errors.Is(err, errIsPage):
		http.Error(w, err.Error(), http.StatusConflict)
	default:
		dbError(w)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func dbError(w http.ResponseWriter) {
	http.Error(w, "the database did not answer", http.StatusBadGateway)
}

// contentError answers a refusal of the Content service.
func contentError(w http.ResponseWriter, err error) {
	switch status.Code(err) {
	case codes.NotFound:
		http.Error(w, "not found", http.StatusNotFound)
	case codes.PermissionDenied:
		http.Error(w, status.Convert(err).Message(), http.StatusForbidden)
	case codes.InvalidArgument:
		http.Error(w, status.Convert(err).Message(), http.StatusBadRequest)
	default:
		http.Error(w, "the wiki did not answer", http.StatusBadGateway)
	}
}

// cleanName makes a name one line: control characters (line breaks, tabs)
// become spaces, runs of spaces one. Names go into the subject of issues
// ({{person.display_name}}), so a name must never bring a header of its own.
func cleanName(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}), " ")
}

// oneLine tells whether s has no control characters (a subject).
func oneLine(s string) bool {
	return !strings.ContainsFunc(s, unicode.IsControl)
}
