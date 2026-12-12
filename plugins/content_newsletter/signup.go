package content_newsletter

import (
	"context"
	"fmt"
	"html"
	"strconv"

	"github.com/mtsonline/enterprisewiki/internal/content"
)

// signupMacro (::newsletter-signup) is the block "Sign up for the newsletter": a
// form with the address, an optional name and the consent text of the
// list. It is shown only for a list with public sign-up.
type signupMacro struct{ s *site }

func lm(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

func (signupMacro) Name() string  { return "newsletter-signup" }
func (signupMacro) Group() string { return "forms" }
func (signupMacro) Labels() map[string]string {
	return lm("Sign up for the newsletter", "Newsletter-Anmeldung")
}
func (signupMacro) Description() map[string]string {
	return lm("A form to sign up for a newsletter of the wiki, with confirmation by e-mail.",
		"Ein Formular zur Anmeldung für einen Newsletter des Wikis, mit Bestätigung per E-Mail.")
}
func (signupMacro) HasBody() bool { return false }
func (signupMacro) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "list", Labels: lm("Number of the newsletter", "Nummer des Newsletters"), Type: "number", Required: true},
		{Name: "title", Labels: lm("Heading", "Überschrift"), Type: "text"},
	}
}

// Render implements content.Macro.
func (m signupMacro) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	esc := html.EscapeString
	lid, err := strconv.ParseInt(mc.Params["list"], 10, 64)
	if err != nil || lid <= 0 {
		return "", nil
	}
	var name, description string
	var public bool
	var consent map[string]string
	// acl: public – what the sign-up form of a public list shows
	err = m.s.host.DB.QueryRow(ctx, `SELECT name, description, public_signup, consent FROM plugin_newsletter_lists WHERE id=$1`, lid).Scan(&name, &description, &public, &consent)
	if err != nil || !public {
		return "", nil
	}
	lang := m.s.lang(mc.Lang)
	text := consent[lang]
	if text == "" {
		for _, l := range []string{"en", "de"} {
			if text = consent[l]; text != "" {
				break
			}
		}
	}
	t := func(key string) string { return esc(m.s.tr(ctx, lang, key, nil)) }
	title := mc.Params["title"]
	if title == "" {
		title = name
	}
	uid := fmt.Sprintf("ewnl-%d-%d", lid, mc.Index)
	var b []byte
	// method="post" and a disabled button until the application takes the
	// form over: sent by the browser alone (before the application started,
	// without JavaScript) the address would end up in the URL and its logs
	b = fmt.Appendf(b, `<form class="ewnl-signup" method="post" data-ew-widget="content.newsletter.signup" data-list="%d" aria-labelledby="%s-title">`, lid, uid)
	b = fmt.Appendf(b, `<h2 class="ewnl-signup-title" id="%s-title">%s</h2>`, uid, esc(title))
	if description != "" {
		b = fmt.Appendf(b, `<p class="ewnl-signup-text">%s</p>`, esc(description))
	}
	b = fmt.Appendf(b, `<div class="ew-field"><label for="%s-email">%s</label><input class="ew-input" id="%s-email" name="email" type="email" autocomplete="email" required maxlength="320"></div>`,
		uid, t("content.newsletter.signup_email"), uid)
	b = fmt.Appendf(b, `<div class="ew-field"><label for="%s-name">%s</label><input class="ew-input" id="%s-name" name="name" type="text" autocomplete="name" maxlength="200"></div>`,
		uid, t("content.newsletter.signup_name"), uid)
	b = fmt.Appendf(b, `<div class="ew-check"><input id="%s-consent" name="consent" type="checkbox" required><label for="%s-consent">%s</label></div>`, uid, uid, esc(text))
	b = fmt.Appendf(b, `<button class="ew-btn ew-btn--primary" type="submit" disabled>%s</button><p class="ewnl-signup-status" role="status"></p></form>`, t("content.newsletter.signup_submit"))
	return string(b), nil
}
