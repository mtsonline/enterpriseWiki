package main

import (
	"database/sql"
	"errors"
	"net/http"
	"regexp"
	"strings"
)

// The text of an issue: placeholders for each contact and the checks
// before sending.
//
// An issue may greet each contact with {{person.display_name}} and name
// their address with {{person.email}}: the codes of the fields of people
// that the whole wiki uses (decision of 30.12.2026). The wiki fills them
// in for every recipient of list mail ({{var.display_name}} and {{email}},
// see ewiki_outbox.bulk_mail); a contact without a name gets the
// newsletter's name fallback. A test shows them as
// marks ("[name]"), since it goes to the sender's own account.

const (
	tagName  = "{{person.display_name}}"
	tagEmail = "{{person.email}}"
)

// personalize turns the placeholders of the author into those of the
// wiki's list mail.
func personalize(text string) string {
	return strings.NewReplacer(tagName, "{{var.display_name}}", tagEmail, "{{email}}").Replace(text)
}

// testMarks puts visible marks in place of the placeholders of a test, in
// the language of the text.
func testMarks(text, lang, fallback string) string {
	name, email := "[name]", "[e-mail address]"
	if lang == "de" {
		name, email = "[Name]", "[E-Mail-Adresse]"
	}
	if fallback != "" {
		name = fallback
	}
	return strings.NewReplacer(tagName, name, tagEmail, email).Replace(text)
}

// problem is one finding of the checks before sending.
type problem struct {
	Kind string `json:"kind"`
	Text string `json:"text"` // the place in the issue, as written there
}

var (
	placeholderRe = regexp.MustCompile(`\{\{[^{}]{0,60}\}\}`)
	mdLinkRe      = regexp.MustCompile(`(!?)\[([^\]]{0,500})\]\(([^)\s]{0,1000})\)`)
	plainURLRe    = regexp.MustCompile(`\bhttp://[^\s)>\]]+`)
)

// knownTags are the placeholders that are filled in: the author's and
// those of the wiki's list mail they become (the address to leave is
// filled in too).
var knownTags = map[string]bool{tagName: true, tagEmail: true, "{{var.display_name}}": true, "{{email}}": true, "{{unsubscribe_url}}": true}

// maxProblems bounds the findings of one check, maxProblemText the
// characters of the place each one names.
const (
	maxProblems    = 50
	maxProblemText = 200
)

// checkText finds what would go wrong or reach readers badly: unknown
// placeholders (they would arrive as typed), links that are not
// encrypted or not web links, links without a text, and images (a plain
// text e-mail shows only their address). It never changes the issue.
func checkText(subject, body string) []problem {
	out := []problem{}
	add := func(kind, text string) {
		if len(out) < maxProblems {
			if r := []rune(text); len(r) > maxProblemText {
				text = string(r[:maxProblemText]) + "…"
			}
			out = append(out, problem{Kind: kind, Text: text})
		}
	}
	for _, t := range placeholderRe.FindAllString(subject+"\n"+body, -1) {
		if !knownTags[t] {
			add("placeholder", t)
		}
	}
	for _, m := range mdLinkRe.FindAllStringSubmatch(body, -1) {
		image, text, href := m[1] == "!", strings.TrimSpace(m[2]), m[3]
		lower := strings.ToLower(href)
		switch {
		case image:
			add("image", m[0])
		case text == "":
			add("link-text", m[0])
		case !strings.HasPrefix(lower, "https://") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "mailto:"):
			add("link-scheme", m[0])
		}
	}
	for _, u := range plainURLRe.FindAllString(body, -1) {
		add("link-http", u)
	}
	return out
}

// checkIssue answers the findings of the checks for a draft, and how many
// active contacts have no name if the issue uses {{person.display_name}} without a name
// fallback.
func (n *newsletter) checkIssue(w http.ResponseWriter, r *http.Request, db *sql.DB) {
	nl, id, ok := issuePath(w, r)
	if !ok {
		return
	}
	st := siteOf(r)
	c, err := n.readIssue(r.Context(), db, nl, id)
	if errors.Is(err, errNotFound) {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if err != nil {
		contentError(w, err)
		return
	}
	var fallback string
	if err := db.QueryRowContext(r.Context(), `SELECT COALESCE(name_fallback, '') FROM newsletters WHERE site = $1 AND id = $2`, st, nl).Scan(&fallback); err != nil && !errors.Is(err, sql.ErrNoRows) {
		dbError(w)
		return
	}
	subject, body := c.Subject, c.Text
	var found []problem
	if c.Element != 0 {
		// a page: its text has no Markdown, its images go out as images
		found = checkPage(subject, body, c.Interactive, c.Images)
		var allowed bool
		if err := db.QueryRowContext(r.Context(), `SELECT mail_html FROM ewiki_outbox.config`).Scan(&allowed); err != nil && !errors.Is(err, sql.ErrNoRows) {
			dbError(w)
			return
		}
		if !allowed && len(found) < maxProblems {
			found = append(found, problem{Kind: "no-html", Text: ""})
		}
		if c.Pictures != nil {
			seen := map[string]bool{}
			for _, label := range c.Pictures.Skipped {
				if !seen[label] && len(found) < maxProblems {
					seen[label] = true
					found = append(found, problem{Kind: "picture-left-out", Text: label})
				}
			}
		}
		for _, lang := range c.Outdated {
			if len(found) < maxProblems {
				found = append(found, problem{Kind: "outdated", Text: lang})
			}
		}
	} else {
		found = checkText(subject, body)
	}
	nameless := int64(0)
	if fallback == "" && strings.Contains(subject+body, tagName) {
		if err := db.QueryRowContext(r.Context(), `SELECT count(*) FROM contacts WHERE site = $1 AND newsletter = $2 AND state = 'active' AND name = ''`,
			st, nl).Scan(&nameless); err != nil {
			dbError(w)
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"problems": found, "contacts_without_name": nameless})
}

// checkPage finds, for an issue written as a page, the unknown
// placeholders and unencrypted links of its text, whether the page has
// blocks that work only on the page (in an e-mail they show as they are
// when the page loads, without working) and whether it has images (the
// wiki sends no images in e-mails of plugins).
func checkPage(subject, text string, interactive, images bool) []problem {
	out := []problem{}
	for _, f := range checkText(subject, text) {
		if f.Kind == "placeholder" || f.Kind == "link-http" {
			out = append(out, f)
		}
	}
	if interactive && len(out) < maxProblems {
		out = append(out, problem{Kind: "interactive", Text: ""})
	}
	if images && len(out) < maxProblems {
		out = append(out, problem{Kind: "page-image", Text: ""})
	}
	return out
}
