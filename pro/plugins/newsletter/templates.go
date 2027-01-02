package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Templates of a newsletter (decision of 30.12.2026): a template is a page
// of the type pro.newsletter.template in the category of its newsletter,
// written with the editor of the wiki (blocks, pictures, placeholders such
// as {{person.display_name}}). "New issue from a template" makes an issue
// page that starts with the content of the template; the template stays as
// it is. The plugin keeps the templates of each newsletter (table
// templates); deleting one there keeps its page.

const templateType = "pro.newsletter.template"

// maxTemplates bounds the templates of one newsletter the view and the
// list show.
const maxTemplates = 100

// templateEntry is a template of a newsletter.
type templateEntry struct {
	Element int64  `json:"element"`
	Title   string `json:"title"`
}

// addTemplate makes a template page of the newsletter.
func (n *newsletter) addTemplate(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	title, ok := pageTitle(w, in.Title)
	if !ok {
		return
	}
	e, err := n.createPage(r.Context(), nl, templateType, title, "markdown", "")
	if err != nil {
		contentError(w, err)
		return
	}
	element, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	call := plugin.Call(r.Context())
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO templates (site, newsletter, element, title, created_by) VALUES ($1, $2, $3, $4, NULLIF($5, 0))`,
			site(call), nl, element, title, personID(call)); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.template.add", nl, map[string]any{"element": element})
	})
	if err != nil {
		dbError(w) // the page stays, nothing written is lost
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"element": element, "path": e.GetPath()})
}

// importTemplate makes a template from an e-mail (.eml or .msg, as a
// file the wiki checked and scanned): its subject is the title, its HTML
// or text the content; attachments and embedded pictures are left out and
// counted in the answer.
func (n *newsletter) importTemplate(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		File *struct {
			Name string `json:"name"`
			Data []byte `json:"data"` // Base64 in JSON
		} `json:"file"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.File == nil {
		http.Error(w, "invalid body: a file", http.StatusBadRequest)
		return
	}
	m, err := readMail(in.File.Data)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	title := cleanName(m.Subject)
	if r := []rune(title); len(r) > 190 {
		title = string(r[:190])
	}
	if title == "" {
		title = "Imported e-mail"
		if plugin.Call(r.Context()).GetLanguage() == "de" {
			title = "Importierte E-Mail"
		}
	}
	e, err := n.createPage(r.Context(), nl, templateType, title, "html", m.HTML)
	if err != nil {
		contentError(w, err)
		return
	}
	element, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	call := plugin.Call(r.Context())
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(r.Context(), `INSERT INTO templates (site, newsletter, element, title, created_by) VALUES ($1, $2, $3, $4, NULLIF($5, 0))`,
			site(call), nl, element, title, personID(call)); err != nil {
			return err
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.template.import", nl, map[string]any{"element": element, "skipped": m.Skipped})
	})
	if err != nil {
		dbError(w) // the page stays, nothing is lost
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"element": element, "path": e.GetPath(), "title": title, "skipped": m.Skipped})
}

// listTemplates lists the templates of the newsletter.
func (n *newsletter) listTemplates(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	list, err := templatesOf(r.Context(), db, siteOf(r), nl)
	if err != nil {
		dbError(w)
		return
	}
	n.withTitles(plugin.ForCall(r.Context()), nl, list)
	writeJSON(w, http.StatusOK, map[string]any{"templates": list})
}

// withTitles puts the current titles of the template pages into list, as
// the person of the call sees them (one list of the pages of the category
// of the newsletter, no call per template); a template whose page is not
// there keeps the title it was made with.
func (n *newsletter) withTitles(ctx context.Context, nl int64, list []templateEntry) {
	if len(list) == 0 {
		return
	}
	page, err := n.host.Content.GetElement(ctx, &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}})
	if err != nil {
		return
	}
	res, err := n.host.Content.ListElements(ctx, &pluginv1.ListElementsRequest{Category: page.GetCategory(), Types: []string{templateType},
		Page: &pluginv1.PageRequest{Size: maxTemplates}})
	if err != nil {
		return
	}
	lang := plugin.Call(ctx).GetLanguage()
	titles := map[string]string{}
	for _, e := range res.GetElements() {
		titles[e.GetRef().GetId()] = pickTitle(e.GetTitle().GetText(), lang, "")
	}
	for i := range list {
		if t := titles[strconv.FormatInt(list[i].Element, 10)]; t != "" {
			list[i].Title = t
		}
	}
}

func templatesOf(ctx context.Context, db *sql.DB, st string, nl int64) ([]templateEntry, error) {
	rows, err := db.QueryContext(ctx, `SELECT element, title FROM templates WHERE site = $1 AND newsletter = $2 ORDER BY lower(title), element LIMIT $3`, st, nl, maxTemplates)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []templateEntry{}
	for rows.Next() {
		var e templateEntry
		if err := rows.Scan(&e.Element, &e.Title); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// removeTemplate takes a template off the newsletter; its page stays a
// page of the wiki (delete it there).
func removeTemplate(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	element, ok := pathID(w, r, "template")
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	found := false
	err := inTx(r.Context(), db, func(tx *sql.Tx) error {
		res, err := tx.ExecContext(r.Context(), `DELETE FROM templates WHERE site = $1 AND newsletter = $2 AND element = $3`, site(call), nl, element)
		if err != nil {
			return err
		}
		if k, _ := res.RowsAffected(); k == 0 {
			return nil
		}
		found = true
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.template.remove", nl, map[string]any{"element": element})
	})
	switch {
	case err != nil:
		dbError(w)
	case !found:
		http.Error(w, "no such template", http.StatusNotFound)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

// templateContent reads the content of a template of the newsletter as
// the person of the call may see it: its format and source. errNotFound
// if it is no template of this newsletter.
func (n *newsletter) templateContent(r *http.Request, db *sql.DB, nl, element int64) (format, source string, err error) {
	var one int
	err = db.QueryRowContext(r.Context(), `SELECT 1 FROM templates WHERE site = $1 AND newsletter = $2 AND element = $3`, siteOf(r), nl, element).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", errNotFound
	}
	if err != nil {
		return "", "", err
	}
	e, err := n.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{
		Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(element, 10)}, WithBody: true})
	if err != nil {
		return "", "", err
	}
	if e.GetType() != templateType {
		return "", "", errNotFound
	}
	var body struct {
		Format string `json:"format"`
		Source string `json:"source"`
	}
	if err := json.Unmarshal([]byte(e.GetBodyJson()), &body); err != nil || body.Format == "" {
		return "", "", errNotFound
	}
	return body.Format, body.Source, nil
}

// validateTemplate keeps a template with its newsletter: the newsletter of
// its page does not change.
func (n *newsletter) validateTemplate(ctx context.Context, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error) {
	element, err := strconv.ParseInt(req.GetElement().GetId(), 10, 64)
	if err != nil {
		return &pluginv1.ValidateElementResponse{}, nil // a new page
	}
	db := n.database()
	if db == nil {
		return nil, errNoDatabase
	}
	var in struct {
		Fields struct {
			Newsletter int64 `json:"newsletter"`
		} `json:"fields"`
	}
	_ = json.Unmarshal([]byte(req.GetBodyJson()), &in)
	var nl int64
	err = db.QueryRowContext(ctx, `SELECT newsletter FROM templates WHERE site = $1 AND element = $2`, site(req.GetContext()), element).Scan(&nl)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return &pluginv1.ValidateElementResponse{}, nil // a page of this type no newsletter keeps
	case err != nil:
		return nil, err
	case in.Fields.Newsletter != nl:
		return &pluginv1.ValidateElementResponse{Problems: []*pluginv1.ErrorInfo{{Code: "newsletter", Field: "newsletter",
			Message: "a template stays with its newsletter"}}}, nil
	}
	return &pluginv1.ValidateElementResponse{}, nil
}
