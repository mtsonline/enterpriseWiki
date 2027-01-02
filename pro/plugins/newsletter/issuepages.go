package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/mtsonline/enterprisewiki/sdk/plugin"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Issues written as pages (the type pro.newsletter.issue, decision of
// 31.12.2026): the page lies in the category of its newsletter and is
// written and designed with the editor of the wiki; the plugin keeps the
// issue (its row in issues) and the page together. Tests and sending read
// the page as the host shows it, cleaned (Content.GetElement), and send it
// as HTML e-mail with a text part. Once sent, the page stays as it went
// out: ValidateElement refuses every change.

const issueType = "pro.newsletter.issue"

// errNoDatabase: the plugin runs without its database (a check without one).
var errNoDatabase = status.Error(codes.Unavailable, "the plugin has no database")

// addIssuePage starts an issue written as a page: the page in the category
// of the newsletter, with the newsletter as its field, and the draft that
// belongs to it. The host creates the page with the rights of the person.
func (n *newsletter) addIssuePage(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, ok := pathID(w, r, "newsletter")
	if !ok {
		return
	}
	var in struct {
		Title string `json:"title"`
		// Template: a template of this newsletter whose content the new
		// issue starts with (templates.go); 0: an empty page
		Template int64 `json:"template"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Template < 0 {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	title, ok := pageTitle(w, in.Title)
	if !ok {
		return
	}
	call := plugin.Call(r.Context())
	format, source := "markdown", ""
	if in.Template > 0 {
		var err error
		if format, source, err = n.templateContent(r, db, nl, in.Template); err != nil {
			if errors.Is(err, errNotFound) {
				http.Error(w, "no such template of this newsletter", http.StatusNotFound)
				return
			}
			contentError(w, err)
			return
		}
	}
	e, err := n.createPage(r, nl, issueType, title, format, source)
	if err != nil {
		contentError(w, err)
		return
	}
	element, _ := strconv.ParseInt(e.GetRef().GetId(), 10, 64)
	var id int64
	err = inTx(r.Context(), db, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(r.Context(), `INSERT INTO issues (site, newsletter, subject, element, created_by) VALUES ($1, $2, $3, $4, NULLIF($5, 0)) RETURNING id`,
			site(call), nl, title, element, personID(call)).Scan(&id); err != nil {
			return err
		}
		detail := map[string]any{"issue": id, "element": element}
		if in.Template > 0 {
			detail["template"] = in.Template
		}
		return audit(r.Context(), tx, call.GetSite(), "pro.newsletter.issue.add", nl, detail)
	})
	if err != nil {
		// the page stays: it is a page of the wiki like any other, and the
		// person sees the error (nothing they wrote is lost)
		dbError(w)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"id": id, "element": element, "path": e.GetPath()})
}

// pageTitle checks the title of a new page of the newsletter: one line of
// 1 to 190 characters (it is the subject of an issue).
func pageTitle(w http.ResponseWriter, title string) (string, bool) {
	title = strings.TrimSpace(title)
	if title == "" || utf8.RuneCountInString(title) > 190 || !oneLine(title) {
		http.Error(w, "the title is one line of 1 to 190 characters", http.StatusBadRequest)
		return "", false
	}
	return title, true
}

// errNotNewsletter: the page of the path is no newsletter.
var errNotNewsletter = status.Error(codes.NotFound, "not a newsletter")

// createPage makes a page of the type typ (an issue or a template) in the
// category of the newsletter nl, with the newsletter as its field, in the
// language of the call; the host creates it with the rights of the person.
func (n *newsletter) createPage(r *http.Request, nl int64, typ, title, format, source string) (*pluginv1.Element, error) {
	ctx := plugin.ForCall(r.Context())
	page, err := n.host.Content.GetElement(ctx, &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}})
	if err != nil {
		return nil, err
	}
	if page.GetType() != newsletterType {
		return nil, errNotNewsletter
	}
	lang := plugin.Call(r.Context()).GetLanguage()
	if lang == "" {
		lang = "en"
	}
	body, _ := json.Marshal(map[string]any{"format": format, "source": source, "fields": map[string]any{"newsletter": nl}})
	return n.host.Content.CreateElement(ctx, &pluginv1.CreateElementRequest{
		Type:     typ,
		Category: page.GetCategory(),
		Title:    &pluginv1.LocalizedText{Text: map[string]string{lang: title}},
		BodyJson: string(body),
	})
}

// issueContent is what an issue sends: its subject, its text and, for an
// issue written as a page, the HTML for mail programs and the version of
// the page. The page is read with the rights of the person of the call.
type issueContent struct {
	Subject  string
	Text     string
	HTML     string
	Element  int64
	Revision int64
	// Interactive: the page has blocks that work only on the page (tabs,
	// accordions, sliders, forms): a warning of the check
	Interactive bool
	// Images: the page has images; the wiki sends no images in e-mails of
	// plugins (a warning of the check)
	Images bool
}

// readIssue reads an issue of the newsletter: from its row, and for an
// issue written as a page the page itself (asked outside any transaction:
// the host is not part of it).
func (n *newsletter) readIssue(r *http.Request, db *sql.DB, nl, id int64) (issueContent, error) {
	var c issueContent
	var element sql.NullInt64
	err := db.QueryRowContext(r.Context(), `SELECT subject, body, element FROM issues WHERE id = $1 AND site = $3 AND newsletter = $2`, id, nl, siteOf(r)).
		Scan(&c.Subject, &c.Text, &element)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil || !element.Valid {
		return c, err
	}
	c.Element = element.Int64
	e, err := n.host.Content.GetElement(plugin.ForCall(r.Context()), &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(c.Element, 10)}})
	if err != nil {
		return c, err
	}
	base := plugin.Call(r.Context()).GetSiteUrl()
	c.Subject = pickTitle(e.GetTitle().GetText(), plugin.Call(r.Context()).GetLanguage(), c.Subject)
	c.Revision = e.GetRevision()
	c.HTML = emailHTML(e.GetHtml(), base)
	c.Text = htmlText(e.GetHtml(), base)
	c.Interactive = interactive(e.GetHtml())
	c.Images = strings.Contains(e.GetHtml(), "<img")
	return c, nil
}

// pickTitle is the title of a page in the language of the call, else in
// any language, else fallback; one line of at most 190 characters (the
// limits of a subject).
func pickTitle(titles map[string]string, lang, fallback string) string {
	t := titles[lang]
	if t == "" {
		for _, v := range titles {
			if v != "" {
				t = v
				break
			}
		}
	}
	t = strings.Join(strings.Fields(t), " ")
	if t == "" {
		return fallback
	}
	if r := []rune(t); len(r) > 190 {
		t = string(r[:190])
	}
	return t
}

// interactive tells whether the cleaned HTML of a page has blocks that work
// only on the page, not in a mail program.
func interactive(h string) bool {
	for _, mark := range []string{"data-ew-widget", "<details", "<form", "<button"} {
		if strings.Contains(h, mark) {
			return true
		}
	}
	return false
}

// htmlFooter is the footer of an issue as HTML (its text escaped) and,
// with leave, the line to leave the list ({{unsubscribe_url}} is filled by
// the host for each contact of list mail; a test has no such line).
func htmlFooter(footer, lang string, leave bool) string {
	line := "To receive this newsletter no more"
	if lang == "de" {
		line = "Um diesen Newsletter nicht mehr zu erhalten"
	}
	var b strings.Builder
	b.WriteString(`<div style="max-width:640px;margin:24px auto 0;font-family:Arial,Helvetica,sans-serif;font-size:13px;color:#44546f;border-top:1px solid #c1c7d0;padding-top:12px">`)
	if f := strings.TrimSpace(footer); f != "" {
		b.WriteString(`<p style="margin:0 0 8px;white-space:pre-line">` + html.EscapeString(f) + `</p>`)
	}
	if leave {
		b.WriteString(`<p style="margin:0"><a style="color:#0c66e4" href="{{unsubscribe_url}}">` + line + `</a></p>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

// ValidateElement keeps a sent issue as it went out: a page of the type
// pro.newsletter.issue whose issue was sent cannot change any more, and
// the newsletter of an issue's page stays the one it belongs to.
func (n *newsletter) ValidateElement(ctx context.Context, req *pluginv1.ValidateElementRequest) (*pluginv1.ValidateElementResponse, error) {
	if req.GetType() == templateType {
		return n.validateTemplate(ctx, req)
	}
	if req.GetType() != issueType || req.GetElement().GetId() == "" {
		return &pluginv1.ValidateElementResponse{}, nil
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
	element, err := strconv.ParseInt(req.GetElement().GetId(), 10, 64)
	if err != nil {
		return &pluginv1.ValidateElementResponse{}, nil
	}
	var state string
	var nl int64
	err = db.QueryRowContext(ctx, `SELECT state, newsletter FROM issues WHERE site = $1 AND element = $2`, site(req.GetContext()), element).Scan(&state, &nl)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		// a page of this type that no newsletter started: a page like any other
		return &pluginv1.ValidateElementResponse{}, nil
	case err != nil:
		return nil, err
	case state == "sent":
		return &pluginv1.ValidateElementResponse{Problems: []*pluginv1.ErrorInfo{{Code: "sent",
			Message: "this issue was sent and stays as it went out; start a new issue for changes"}}}, nil
	case in.Fields.Newsletter != nl:
		return &pluginv1.ValidateElementResponse{Problems: []*pluginv1.ErrorInfo{{Code: "newsletter", Field: "newsletter",
			Message: "an issue stays with its newsletter"}}}, nil
	}
	return &pluginv1.ValidateElementResponse{}, nil
}
