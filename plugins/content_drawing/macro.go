package content_drawing

import (
	"context"
	"fmt"
	"html"
	"strconv"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/acl"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// drawingMacro (::drawing{id=…}) shows a drawing in a page, always in its
// current state and only to readers who may see the drawing. The editor
// inserts it after a new drawing was saved.
type drawingMacro struct{}

func lm(en, de string) map[string]string { return map[string]string{"en": en, "de": de} }

func (drawingMacro) Name() string              { return "drawing" }
func (drawingMacro) Group() string             { return "media" }
func (drawingMacro) Labels() map[string]string { return lm("Drawing", "Zeichnung") }
func (drawingMacro) Description() map[string]string {
	return lm("Shows a drawing here. A new drawing is made with the button Drawing in the toolbar.",
		"Zeigt hier eine Zeichnung. Eine neue Zeichnung entsteht mit dem Knopf Zeichnung in der Werkzeugleiste.")
}
func (drawingMacro) HasBody() bool   { return false }
func (drawingMacro) Toolbar() string { return "✏️" }
func (drawingMacro) Params() []content.MacroParam {
	return []content.MacroParam{
		{Name: "id", Labels: lm("Drawing (its number)", "Zeichnung (ihre Nummer)"), Type: "custom:drawing", Required: true},
	}
}

// Render shows the drawing with the permissions of the reader; a drawing
// they may not see is not there for them, like one that does not exist.
func (drawingMacro) Render(ctx context.Context, mc content.MacroContext) (string, error) {
	if mc.Service == nil {
		return "", nil
	}
	id, err := strconv.ParseInt(strings.TrimSpace(mc.Params["id"]), 10, 64)
	if err != nil || id <= 0 {
		return "", apperr.BadRequest("choose the drawing (its number)")
	}
	notThere := apperr.BadRequest("the drawing %d is not there or not visible to you", id)
	cat, err := mc.Service.ElementCategory(ctx, id, acl.View)
	if err != nil {
		return "", notThere
	}
	// a drawing classified stricter than the page is not shown in it (it
	// would travel on in prints and e-mails of the page)
	if mc.Service.Classification(ctx, id, cat) > mc.Service.Classification(ctx, mc.ElementID, mc.CategoryID) {
		return fmt.Sprintf(`<p class="ew-notice ew-notice--info">%s <a href="/e/%d">%s</a></p>`,
			html.EscapeString(pick(lm("A drawing: it is classified stricter than this page, so it is not shown here.", "Eine Zeichnung: Sie ist strenger eingestuft als diese Seite und wird deshalb hier nicht gezeigt."), mc.Lang)),
			id, html.EscapeString(pick(lm("Open it", "Öffnen"), mc.Lang))), nil
	}
	v, err := mc.Service.GetElement(ctx, id, mc.Lang, false)
	if err != nil || v.Type != TypeID {
		return "", notThere
	}
	return v.HTML, nil // the figure of the drawing (Type.Render)
}

func pick(m map[string]string, lang string) string {
	if s, ok := m[lang]; ok {
		return s
	}
	return m["en"]
}
