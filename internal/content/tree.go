package content

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/db"
)

// A tree of new categories and elements below one category, created all or
// nothing (templates of extensions; decision of the project owner of
// 16.12.2026): every category and element is checked first with the rights
// of the caller, then all are written in one transaction, and only after
// the commit are they announced (notifications, webhooks). If one part
// fails, nothing is created and nobody is told about anything.
//
// New categories have no rules or settings of their own, so what applies
// in them is what applies in the category the tree is created in: each
// part is checked there (rights, element types, properties, content
// policies) and written into its own category.

// Limits of a tree.
const (
	TreeMaxCategories = 20
	TreeMaxElements   = 100
)

// TreeCategory is a new category of a tree. Parent is the index of its
// parent in Categories (an earlier one), or -1 for the category the tree is
// created in.
type TreeCategory struct {
	Titles map[string]string
	Parent int
}

// TreeElement is a new element of a tree. Category is the index of its
// category in Categories, or -1 for the category the tree is created in;
// Input.CategoryID is ignored.
type TreeElement struct {
	Input    ElementInput
	Category int
}

// Tree is what CreateTree creates in CategoryID. Source names what made it
// for the audit log (e.g. "example.hello/project", a template of a plugin).
type Tree struct {
	CategoryID int64
	Categories []TreeCategory
	Elements   []TreeElement
	Source     string
}

// TreeResult holds the ids of the new categories and elements, in the
// order of the tree.
type TreeResult struct {
	Categories []int64 `json:"categories"`
	Elements   []int64 `json:"elements"`
}

// treePartError says which part of a tree a check refused (the error of
// the part, with its place, for the person).
func treePartError(kind string, i int, err error) error {
	var e *apperr.Error
	if !errors.As(err, &e) || IsPolicyStop(err) {
		return err // policy answers keep their code and findings
	}
	return &apperr.Error{Status: e.Status, Code: e.Code, Msg: fmt.Sprintf("%s %d: %s", kind, i+1, e.Msg), Detail: e.Detail}
}

// CreateTree checks and creates t (see above).
func (s *Service) CreateTree(ctx context.Context, t Tree) (*TreeResult, error) {
	if len(t.Categories) > TreeMaxCategories || len(t.Elements) > TreeMaxElements {
		return nil, apperr.BadRequest("at most %d categories and %d elements at once", TreeMaxCategories, TreeMaxElements)
	}
	if len(t.Elements) == 0 && len(t.Categories) == 0 {
		return nil, apperr.BadRequest("nothing to create")
	}
	parent := t.CategoryID
	cats := make([]*categoryPlan, len(t.Categories))
	for i, c := range t.Categories {
		if c.Parent < -1 || c.Parent >= i {
			return nil, apperr.BadRequest("category %d: its parent must be an earlier category (or -1)", i+1)
		}
		plan, err := s.prepareCategory(ctx, CategoryInput{ParentID: &parent, Titles: c.Titles})
		if err != nil {
			return nil, treePartError("category", i, err)
		}
		cats[i] = plan
	}
	els := make([]*elementPlan, len(t.Elements))
	for i, e := range t.Elements {
		if e.Category < -1 || e.Category >= len(t.Categories) {
			return nil, apperr.BadRequest("element %d: no such category", i+1)
		}
		in := e.Input
		in.CategoryID, in.Via, in.Once = parent, 0, nil
		plan, err := s.prepareElement(ctx, in)
		if err != nil {
			return nil, treePartError("element", i, err)
		}
		if err := s.checkTreeBlocks(plan); err != nil {
			return nil, treePartError("element", i, err)
		}
		els[i] = plan
	}
	res := &TreeResult{Categories: make([]int64, len(cats)), Elements: make([]int64, len(els))}
	catNoted := make([]int64, len(cats))
	elNoted := make([]int64, len(els))
	err := db.Tx(ctx, s.pool, func(tx pgx.Tx) error {
		for i, plan := range cats {
			at := &parent
			if p := t.Categories[i].Parent; p >= 0 {
				at = &res.Categories[p]
			}
			id, noted, err := s.writeCategory(ctx, tx, plan, at)
			if err != nil {
				return treePartError("category", i, err)
			}
			res.Categories[i], catNoted[i] = id, noted
		}
		for i, plan := range els {
			cat := parent
			if c := t.Elements[i].Category; c >= 0 {
				cat = res.Categories[c]
			}
			id, noted, err := s.writeElement(ctx, tx, plan, cat)
			if err != nil {
				return treePartError("element", i, err)
			}
			res.Elements[i], elNoted[i] = id, noted
		}
		return audit.Log(ctx, tx, "content.tree", "category", parent, nil, map[string]any{"source": t.Source, "created": res})
	})
	if err != nil {
		return nil, err
	}
	if len(cats) > 0 {
		s.aclChanged(ctx)
	}
	for i, id := range res.Categories {
		s.fireNoted(ctx, catNoted[i], "create", "category", id)
	}
	for i, id := range res.Elements {
		els[i].afterCommit(ctx, s, id, elNoted[i])
	}
	return res, nil
}

// checkTreeBlocks checks the blocks in the body of an element of a tree as
// the editor would allow them: each one is a block that is on (of the core
// or of a plugin), with parameters that fit its form. A page saved by a
// person may keep a block that does not fit (it shows a notice); content
// made by a template must not.
func (s *Service) checkTreeBlocks(plan *elementPlan) error {
	mh, ok := plan.t.(MacroHTMLer)
	if !ok {
		return nil
	}
	src, ok := mh.MacroHTML(plan.body)
	if !ok {
		return nil
	}
	uses := macroUses(src, func(string) bool { return false })
	if len(uses) == 0 {
		return nil
	}
	infos := map[string]MacroInfo{}
	for _, m := range s.Macros() {
		infos[m.Name] = m
	}
	for _, u := range uses {
		info, ok := infos[u.Name]
		if !ok {
			return apperr.BadRequest("the block %q is not available", u.Name)
		}
		params := maps.Clone(u.Params)
		if !slices.ContainsFunc(info.Params, func(p MacroParam) bool { return p.Name == "text" }) {
			delete(params, "text") // the text of an inline block, not a parameter
		}
		if err := CheckMacroParams(info.Params, params); err != nil {
			return apperr.BadRequest("the block %q: %s", u.Name, err.Error())
		}
	}
	return nil
}
