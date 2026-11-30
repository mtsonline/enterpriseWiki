package content_category

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/content"
)

// ReferenceType shows a page of another category in this one (decision of
// the project owner, 30.11.2026): an element of its own here, which can be
// placed on the start page of this category like a page, while content,
// title and actions (edit, comments, reactions, favourite, watching,
// sharing) belong to the original. The core loads the original with the
// permissions of the reader (content.Reference); the search finds only
// the original.
const ReferenceType = "content.category.page"

// RefConfig is the body of a reference: the page it shows.
type RefConfig struct {
	ElementID int64 `json:"element_id"`
}

// RefType is the element type "Page from another category".
type RefType struct{}

// TypeID implements content.ElementType.
func (RefType) TypeID() string { return ReferenceType }

// Labels implements content.ElementType.
func (RefType) Labels() map[string]string {
	return map[string]string{"en": "Page from another category", "de": "Seite aus anderer Kategorie"}
}

// EmptyBody implements content.ElementType: no page chosen yet.
func (RefType) EmptyBody() json.RawMessage { return json.RawMessage(`{"element_id":0}`) }

func decodeRef(raw json.RawMessage) (*RefConfig, error) {
	c := &RefConfig{}
	if err := json.Unmarshal(raw, c); err != nil {
		return nil, apperr.BadRequest("invalid settings: %v", err)
	}
	if c.ElementID < 0 {
		return nil, apperr.BadRequest("element_id: the page to show")
	}
	return c, nil
}

// Normalize implements content.ElementType.
func (RefType) Normalize(raw json.RawMessage) (json.RawMessage, error) {
	c, err := decodeRef(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(c)
}

// Prepare implements content.Preparer: the page to show must be one the
// person saving may view, a page that is listed (no block) and never a
// reference itself (no chains), checked with their permissions.
func (RefType) Prepare(ctx context.Context, svc *content.Service, _ int64, _, _ string, body json.RawMessage) (json.RawMessage, error) {
	c, err := decodeRef(body)
	if err != nil {
		return nil, err
	}
	if c.ElementID == 0 {
		return nil, apperr.BadRequest("choose the page to show")
	}
	src, err := svc.GetElement(ctx, c.ElementID, "", false)
	if err != nil {
		return nil, apperr.BadRequest("the page to show was not found")
	}
	if _, ref := svc.Type(src.Type).(content.Reference); ref || svc.Unlisted(src.Type) {
		return nil, apperr.BadRequest("a page from another category shows a page, not a reference or a block")
	}
	return json.Marshal(c)
}

// Source implements content.Reference.
func (RefType) Source(body json.RawMessage) int64 {
	c, err := decodeRef(body)
	if err != nil {
		return 0
	}
	return c.ElementID
}

// Text implements content.ElementType: nothing to find (the search finds
// the original).
func (RefType) Text(json.RawMessage) string { return "" }

// Render implements content.ElementType: what is shown when the core does
// not show the original – the reader may not view it, or it is gone.
func (RefType) Render(_ context.Context, rc content.RenderContext, _ json.RawMessage) (string, error) {
	text := "This page is not available."
	if rc.Lang == "de" {
		text = "Diese Seite ist nicht verfügbar."
	}
	return fmt.Sprintf(`<p class="ew-muted" role="note">%s</p>`, text), nil
}
