package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"html"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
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
		// issue starts with (templates.go); 0 or "": an empty page. A
		// number, or its text as the choice of a form sends it.
		Template json.RawMessage `json:"template"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		http.Error(w, "invalid body", http.StatusBadRequest)
		return
	}
	template, ok := templateNumber(in.Template)
	if !ok {
		http.Error(w, "invalid body: template", http.StatusBadRequest)
		return
	}
	title, ok := pageTitle(w, in.Title)
	if !ok {
		return
	}
	// a newsletter of plain text has no issues as pages
	if s, err := readSettings(r.Context(), db, siteOf(r), nl); err != nil {
		dbError(w)
		return
	} else if s.TextOnly {
		http.Error(w, "the issues of this newsletter are plain text (setting text_only)", http.StatusConflict)
		return
	}
	call := plugin.Call(r.Context())
	format, source := "markdown", ""
	if template > 0 {
		var err error
		if format, source, err = n.templateContent(r, db, nl, template); err != nil {
			if errors.Is(err, errNotFound) {
				http.Error(w, "no such template of this newsletter", http.StatusNotFound)
				return
			}
			contentError(w, err)
			return
		}
	}
	e, err := n.createPage(r.Context(), nl, issueType, title, format, source)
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
		if template > 0 {
			detail["template"] = template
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

// templateNumber reads the template of a new issue: a number, its text,
// or nothing (0).
func templateNumber(raw json.RawMessage) (int64, bool) {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` {
		return 0, true
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		raw = json.RawMessage(s)
	}
	id, err := strconv.ParseInt(string(raw), 10, 64)
	return id, err == nil && id > 0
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
func (n *newsletter) createPage(callCtx context.Context, nl int64, typ, title, format, source string) (*pluginv1.Element, error) {
	ctx := plugin.ForCall(callCtx)
	page, err := n.host.Content.GetElement(ctx, &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(nl, 10)}})
	if err != nil {
		return nil, err
	}
	if page.GetType() != newsletterType {
		return nil, errNotNewsletter
	}
	lang := plugin.Call(callCtx).GetLanguage()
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
// Subject, Text, HTML and Revision are the page in the wiki's default
// language (or its original language, without a translation in it).
type issueContent struct {
	// Preview: the preview text of the version in the default language
	Preview  string
	Subject  string
	Text     string
	HTML     string
	URL      string // the address of the page in the wiki
	Element  int64
	Revision int64
	// Versions: for a page, each language it goes out in (its original
	// language and the translations up to date with it); Default is the
	// one of contacts with the wiki's default language, Original the
	// original language of the page. Outdated: the translations that are
	// older than the original (a warning of the check; they go out only
	// when the sender confirms it), with OutdatedVersions their versions.
	Versions         map[string]issueVersion
	Default          string
	Original         string
	Outdated         []string
	OutdatedVersions map[string]issueVersion
	// Interactive: the page has blocks that work only on the page (tabs,
	// accordions, sliders, forms): a warning of the check
	Interactive bool
	// Images: the page has images, which cannot go out because HTML in
	// e-mails is not allowed for the plugin (a warning of the check)
	Images bool
	// Pictures: the pictures of the page as parts of the message, and
	// those left out (a warning of the check each)
	Pictures *pictureSet
}

// readIssue reads an issue of the newsletter: from its row, and for an
// issue written as a page the page itself, with the rights of the person
// of the call in ctx (asked outside any transaction: the host is not part
// of it).
func (n *newsletter) readIssue(ctx context.Context, db *sql.DB, nl, id int64) (issueContent, error) {
	var c issueContent
	var element sql.NullInt64
	err := db.QueryRowContext(ctx, `SELECT subject, body, element FROM issues WHERE id = $1 AND site = $3 AND newsletter = $2`, id, nl, site(plugin.Call(ctx))).
		Scan(&c.Subject, &c.Text, &element)
	if errors.Is(err, sql.ErrNoRows) {
		return c, errNotFound
	}
	if err != nil || !element.Valid {
		return c, err
	}
	c.Element = element.Int64
	ref := &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(c.Element, 10)}
	e, err := n.host.Content.GetElement(plugin.ForCall(ctx), &pluginv1.GetElementRequest{Ref: ref})
	if err != nil {
		return c, err
	}
	base := plugin.Call(ctx).GetSiteUrl()
	first := versionOf(e, base, c.Subject)
	c.Subject, c.Text, c.HTML, c.URL, c.Revision, c.Preview = first.Subject, first.Text, first.HTML, first.URL, first.Revision, first.Preview
	c.Default = e.GetLanguage()
	c.Versions = map[string]issueVersion{c.Default: first}
	c.Interactive = interactive(e.GetHtml())
	c.Images = strings.Contains(e.GetHtml(), "<img")
	// the other versions, one call for each language (the wiki has few)
	for _, t := range e.GetTranslations() {
		lang := t.GetLanguage()
		outdated := t.GetStatus() == "outdated"
		if t.GetStatus() == "original" {
			c.Original = lang
		}
		if _, ok := c.Versions[lang]; ok || len(c.Versions)+len(c.OutdatedVersions) >= maxVersions {
			continue
		}
		v, err := n.host.Content.GetElement(plugin.ForCall(ctx), &pluginv1.GetElementRequest{Ref: ref, Language: lang})
		if err != nil {
			return c, err
		}
		if v.GetLanguage() != lang {
			continue // gone since: the contacts get another version
		}
		if outdated {
			if c.OutdatedVersions == nil {
				c.OutdatedVersions = map[string]issueVersion{}
			}
			c.Outdated = append(c.Outdated, lang)
			c.OutdatedVersions[lang] = versionOf(v, base, c.Subject)
		} else {
			c.Versions[lang] = versionOf(v, base, c.Subject)
		}
		c.Interactive = c.Interactive || interactive(v.GetHtml())
		c.Images = c.Images || strings.Contains(v.GetHtml(), "<img")
	}
	if _, ok := c.Versions[c.Original]; !ok {
		c.Original = c.Default
	}
	slices.Sort(c.Outdated)
	if c.Images {
		if err := n.embedIssuePictures(plugin.ForCall(ctx), db, &c); err != nil {
			return c, err
		}
	}
	return c, nil
}

// embedIssuePictures makes the pictures of every version of an issue page
// parts of its e-mail (read once per medium, with the rights of the person
// who asks), where the administration allows HTML in e-mails.
func (n *newsletter) embedIssuePictures(ctx context.Context, db *sql.DB, c *issueContent) error {
	limit, err := pictureLimit(ctx, db)
	if err != nil || limit == 0 {
		return err // without HTML the pictures stay out (Images warns)
	}
	c.Images = false
	c.Pictures = &pictureSet{}
	for _, versions := range []map[string]issueVersion{c.Versions, c.OutdatedVersions} {
		for _, lang := range slices.Sorted(maps.Keys(versions)) {
			v := versions[lang]
			v.HTML = embedPictures(ctx, v.HTML, c.Pictures, limit, n.readPicture)
			versions[lang] = v
		}
	}
	c.HTML = c.Versions[c.Default].HTML
	return nil
}

// pageState is what the overview shows of an issue page: the
// translations older than its original and the current version, as the
// person of ctx may see the page (nothing for a text issue, or when the
// page cannot be read).
type pageState struct {
	Outdated []string
	Revision int64
}

func (n *newsletter) pageStateOf(ctx context.Context, element int64) pageState {
	if element == 0 {
		return pageState{}
	}
	e, err := n.host.Content.GetElement(ctx, &pluginv1.GetElementRequest{Ref: &pluginv1.ObjectRef{Kind: "element", Id: strconv.FormatInt(element, 10)}})
	if err != nil {
		return pageState{}
	}
	var out []string
	for _, t := range e.GetTranslations() {
		if t.GetStatus() == "outdated" {
			out = append(out, t.GetLanguage())
		}
	}
	slices.Sort(out)
	return pageState{Outdated: out, Revision: e.GetRevision()}
}

// withOutdated lets the outdated translations go out as well (the sender
// confirmed it): their contacts get them instead of the original.
func (c *issueContent) withOutdated() {
	maps.Copy(c.Versions, c.OutdatedVersions)
}

// maxVersions bounds the languages an issue page goes out in.
const maxVersions = 50

// issueVersion is an issue page in one language: the subject (its
// title), the text, the HTML for mail programs and its revision.
type issueVersion struct {
	Subject, Text, HTML, URL string
	// Preview is the preview text of the version (the field "preview" of
	// the page in this language): shown by mail programs next to the subject
	Preview  string
	Revision int64
}

// versionOf is the version of an issue page as the host showed it.
func versionOf(e *pluginv1.Element, base, fallback string) issueVersion {
	var fields struct {
		Preview string `json:"preview"`
	}
	_ = json.Unmarshal([]byte(e.GetTypeFieldsJson()), &fields)
	return issueVersion{Subject: pickTitle(e.GetTitle().GetText(), e.GetLanguage(), fallback),
		Text: htmlText(e.GetHtml(), base), HTML: emailHTML(e.GetHtml(), base), URL: pageURL(base, e.GetPath()), Revision: e.GetRevision(),
		Preview: previewLine(fields.Preview)}
}

// previewLine is a preview text as one line of at most 200 characters.
func previewLine(s string) string {
	return shorten(strings.Join(strings.FieldsFunc(s, unicode.IsControl), " "), 200)
}

// pageURL is the address of a page of the wiki, or "" if the wiki named
// none (an address of the wiki always starts with one slash).
func pageURL(base, path string) string {
	if base == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") {
		return ""
	}
	return strings.TrimRight(base, "/") + path
}

// versionFor is the language of the version a contact with the language
// lang gets: the wiki's default ("") gets Default; else its own language,
// or its base language (de for de-AT), or else the original language.
func (c issueContent) versionFor(lang string) string {
	if lang == "" {
		return c.Default
	}
	if _, ok := c.Versions[lang]; ok {
		return lang
	}
	if base, _, found := strings.Cut(lang, "-"); found {
		if _, ok := c.Versions[base]; ok {
			return base
		}
	}
	return c.Original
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
// the host for each contact of list mail; a test has no such line) and,
// with preferences, the link to one's subscriptions.
func htmlFooter(footer, lang string, leave, preferences bool) string {
	line := "To receive this newsletter no more"
	if lang == "de" {
		line = "Um diesen Newsletter nicht mehr zu erhalten"
	}
	var b strings.Builder
	b.WriteString(`<div style="max-width:640px;margin:24px auto 0;font-family:Arial,Helvetica,sans-serif;font-size:13px;color:#44546f;border-top:1px solid #c1c7d0;padding-top:12px">`)
	if f := strings.TrimSpace(footer); f != "" {
		b.WriteString(`<p style="margin:0 0 8px;white-space:pre-line">` + html.EscapeString(f) + `</p>`)
	}
	if preferences {
		b.WriteString(preferencesHTML(lang))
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
