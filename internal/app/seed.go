package app

import (
	"context"
	"encoding/json"
	"slices"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// SeedWelcomeIfNew creates the welcome page (SeedWelcome) only for a new
// wiki: no category of its own (the category Personal is made at the
// start) and nothing in the category Website yet. A second run of the
// setup adds nothing. It reports whether it created the page.
func (a *App) SeedWelcomeIfNew(ctx context.Context, editors int64) (bool, error) {
	var used bool
	// acl: setup only; it asks whether any page exists at all and shows nothing
	if err := a.DB.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM categories WHERE NOT site AND NOT personal_root)
		OR EXISTS (SELECT 1 FROM elements WHERE category_id = 0)`).Scan(&used); err != nil || used {
		return false, err
	}
	return true, a.SeedWelcome(ctx, editors)
}

// SeedWelcome creates the welcome page of a new site: a page of the
// category Website (the root "/", decision of the project owner,
// 02.12.2026), shown on its page – the start page of the site. Signed-in
// people read it and the role editors edit it (rules of the page; the
// category Website keeps its own rules, which apply to every category
// without rules).
func (a *App) SeedWelcome(ctx context.Context, editors int64) error {
	// (after a reset the category Personal is there again too)
	if err := a.Content.EnsurePersonalCategory(ctx); err != nil {
		return err
	}
	def := a.Config.Get().I18n.DefaultLanguage
	texts := map[string][2]string{
		"en": {"Welcome to Enterprise Wiki", `<h2>Welcome!</h2><p>This is your new knowledge base. Content is organised in <strong>categories</strong> (with unlimited subcategories) that contain <strong>elements</strong> such as pages.</p><ul><li>Use <em>Edit</em> to switch on the edit mode (requires permission).</li><li>Every change is versioned and can be restored.</li><li>Pages can be translated into every configured language.</li></ul>`},
		"de": {"Willkommen im Enterprise Wiki", `<h2>Willkommen!</h2><p>Das ist Ihre neue Wissensdatenbank. Inhalte sind in <strong>Kategorien</strong> (mit beliebig vielen Unterkategorien) organisiert, die <strong>Elemente</strong> wie Seiten enthalten.</p><ul><li>Mit <em>Bearbeiten</em> schalten Sie den Bearbeitungsmodus ein (Berechtigung erforderlich).</li><li>Jede Änderung wird versioniert und kann wiederhergestellt werden.</li><li>Seiten können in jede konfigurierte Sprache übersetzt werden.</li></ul>`},
	}
	first, ok := texts[def]
	if !ok {
		first, def = texts["en"], "en"
		if !slices.Contains(a.Config.Get().I18n.Languages, "en") {
			def = a.Config.Get().I18n.DefaultLanguage
		}
	}
	body, _ := json.Marshal(map[string]string{"format": "html", "source": first[1]})
	el, err := a.Content.CreateElement(ctx, content.ElementInput{CategoryID: content.SiteCategory, Type: "core.html", Lang: def, Title: first[0], Body: body, Tags: []string{"welcome"}})
	if err != nil {
		return err
	}
	for lang, t := range texts {
		if lang == def || !slices.Contains(a.Config.Get().I18n.Languages, lang) {
			continue
		}
		b, _ := json.Marshal(map[string]string{"format": "html", "source": t[1]})
		if _, err := a.Content.SaveElement(ctx, el.ID, content.SaveInput{Lang: lang, Title: t[0], Body: b, Comment: "Initial translation"}); err != nil {
			return err
		}
	}
	// the pages of the category Website show by their own rules only (its
	// rules are administrative rights, decision of the project owner,
	// 02.12.2026)
	if err := a.siteElementRules(ctx, el.ID, editors); err != nil {
		return err
	}
	shown := true
	// … on the page of the category Website (the box "Show on the category
	// start page"; no page becomes a default element by itself)
	if _, err := a.Content.SetStartPage(ctx, content.SiteCategory, el.ID, &shown); err != nil {
		return err
	}
	// below it the spaces: the top-level categories the reader may see (the
	// former directory of spaces, decision of the project owner, 02.12.2026)
	spaces := map[string]string{"en": "Spaces", "de": "Bereiche"}
	title := spaces[def]
	if title == "" {
		title = spaces["en"]
	}
	list, err := a.Content.CreateElement(ctx, content.ElementInput{CategoryID: content.SiteCategory, Type: "content.category.subcategories", Lang: def, Title: title,
		Body: json.RawMessage(`{"intro":{"format":"markdown","source":""},"category_id":0,"depth":1,"layout":"cards","descriptions":true,"elements":false,"max_elements":5}`)})
	if err != nil {
		return err
	}
	for lang, t := range spaces {
		if lang == def || !slices.Contains(a.Config.Get().I18n.Languages, lang) {
			continue
		}
		if _, err := a.Content.SaveElement(ctx, list.ID, content.SaveInput{Lang: lang, Title: t, Body: list.Body, Comment: "Initial translation"}); err != nil {
			return err
		}
	}
	if err := a.siteElementRules(ctx, list.ID, editors); err != nil {
		return err
	}
	_, err = a.Content.SetStartPage(ctx, content.SiteCategory, list.ID, &shown)
	return err
}

// siteElementRules lets all signed-in people view an element of the
// category Website and the editors change it.
func (a *App) siteElementRules(ctx context.Context, id, editors int64) error {
	for _, r := range []content.ElementRuleInput{
		{SubjectType: "authenticated", Permissions: acl.View},
		{SubjectType: "role", SubjectID: &editors, Permissions: acl.View | acl.Edit | acl.Delete},
	} {
		if _, err := a.Content.AddElementRule(ctx, id, r); err != nil {
			return err
		}
	}
	return nil
}
