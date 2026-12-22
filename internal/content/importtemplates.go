package content

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/identity"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// TemplateVariable is a variable of an imported template: a value the
// person is asked for when creating a page from it (type text, textarea or
// list with its options). The body marks its places with a block
// import-missing (source "template variable").
type TemplateVariable struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Options []string `json:"options,omitempty"`
}

// ImportedTemplate is a template of the full import: of a category the
// run wrote (CategoryID) or, with Global, of the whole site.
type ImportedTemplate struct {
	Run         int64
	CategoryID  int64
	Global      bool
	Name        string
	Description string
	Type        string
	Lang        string
	Title       string
	Body        json.RawMessage
	Variables   []TemplateVariable
	// Choice: what the person accepted after the test run
	Choice ImportChoice
	// Test: check everything, write nothing (the test run)
	Test bool
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// maxTemplateVariables bounds the variables of one imported template.
const maxTemplateVariables = 100

// ImportTemplate writes an imported template with the checks of saving one:
// a template of a category needs the permission to manage its templates,
// one of the whole site the permission to save templates for everybody.
func (s *Service) ImportTemplate(ctx context.Context, in ImportedTemplate) (int64, error) {
	if in.Run <= 0 {
		return 0, apperr.BadRequest("an imported template needs its run")
	}
	ctx = WithImporting(ctx, in.Run)
	p := identity.From(ctx)
	if p == nil {
		return 0, apperr.ErrUnauthorized
	}
	switch {
	case in.Global:
		if !perm.HasP(p, "core.templates.global") {
			return 0, apperr.Forbidden("saving templates for everybody needs the permission %q", "Save templates for everybody")
		}
	case in.CategoryID != 0:
		if err := s.requirePart(ctx, in.CategoryID, "core.templates.manage"); err != nil {
			return 0, err
		}
	case !in.Test:
		// the test run of an import into the top level has no category
		// yet; the writing checks the one it created
		return 0, apperr.BadRequest("an imported template needs its category")
	}
	if in.Name == "" {
		return 0, apperr.BadRequest("name is required")
	}
	t := s.Type(in.Type)
	if t == nil {
		return 0, apperr.BadRequest("unknown or disabled element type %q", in.Type)
	}
	body, err := t.Normalize(in.Body)
	if err != nil {
		return 0, apperr.BadRequest("invalid body: %v", err)
	}
	if err := s.importUnchanged(t, in.Body, body, in.Choice); err != nil {
		return 0, err
	}
	if len(in.Variables) > maxTemplateVariables {
		return 0, apperr.BadRequest("at most %d variables per template", maxTemplateVariables)
	}
	for _, v := range in.Variables {
		if v.Name == "" || (v.Type != "text" && v.Type != "textarea" && v.Type != "list") {
			return 0, apperr.BadRequest("variable %q: the type must be text, textarea or list", v.Name)
		}
	}
	lang := in.Lang
	if lang == "" || !s.validLang(lang) {
		lang = s.DefaultLanguage()
	}
	title := ""
	if in.Title != "" { // a template may leave the title to the page
		if title, err = cleanTitle(in.Title); err != nil {
			return 0, err
		}
	}
	if in.Test {
		return 0, nil
	}
	vars, err := json.Marshal(in.Variables)
	if err != nil {
		return 0, err
	}
	if in.Variables == nil {
		vars = []byte("[]")
	}
	var space *int64
	if !in.Global {
		space = &in.CategoryID
	}
	var id int64
	err = db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, `INSERT INTO element_templates(name, description, kind, type, lang, title, body, tags, space_id, created_by, variables)
			VALUES ($1, $2, 'page', $3, $4, $5, $6, '{}', $7, $8, $9) RETURNING id`,
			in.Name, in.Description, in.Type, lang, title, body, space, nullID(ctx), vars).Scan(&id); err != nil {
			return err
		}
		if err := audit.Log(ctx, tx, "template.import", "template", id, nil, map[string]any{"run": in.Run, "name": in.Name, "space": in.CategoryID, "variables": len(in.Variables)}); err != nil {
			return err
		}
		if in.InTx != nil {
			return in.InTx(ctx, tx, id)
		}
		return nil
	})
	return id, err
}
