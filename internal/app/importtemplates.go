package app

import (
	"fmt"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

// Templates of the full import (plan of step 4, approved 21.12.2026): a
// template of a category the run created, or of the whole site, written
// after the addresses of the wiki are in place, so their bodies link to
// the imported pages. Their variables are kept with them; the places in
// the body become blocks variable, which the wiki asks for when a page is
// created from the template (decision of 22.12.2026).

// pendingTemplate is a template line kept for the end of the run.
type pendingTemplate struct {
	n    int
	line *importfile.Line
}

// templateKey is the entry of a template in import_refs.
func templateKey(p pendingTemplate) string {
	if p.line.Ref != "" {
		return p.line.Ref
	}
	return fmt.Sprintf("template:%d", p.n)
}

// writeTemplates writes (or, in the test run, checks) the templates.
func (w *importWriter) writeTemplates() error {
	if len(w.templates) == 0 {
		return nil
	}
	var l *importLinker
	if !w.test {
		var err error
		if l, err = w.linker(); err != nil {
			return err
		}
	}
	for _, p := range w.templates {
		t := p.line
		key := templateKey(p)
		if _, done := w.written[key]; done {
			w.res.Counts["template"]++
			continue
		}
		in := content.ImportedTemplate{Run: w.run, Global: t.Category == "", Name: t.Name, Description: t.Description,
			Title: t.Title, Type: "core.html", Choice: w.choice(key), Test: w.test}
		if !in.Global {
			cat, ok := w.written[t.Category]
			if !ok {
				w.item(&w.res.Skipped, ImportItem{Line: p.n, Ref: t.Ref, Kind: t.Kind, Title: t.Name, Code: "parent"})
				continue
			}
			in.CategoryID = cat
		}
		if t.Body == nil || t.Body.Format != importfile.FormatMarkdown {
			// a template of settings needs the type of its elements,
			// which the format does not name yet
			w.res.Later["template_config"]++
			continue
		}
		in.Body = bodyJSON(&importfile.Body{Format: t.Body.Format, Source: variablePlaces(t.Body.Source)})
		if l != nil {
			l.missing, l.review = nil, nil
			if b := l.body("", in.Body); b != nil {
				in.Body = b
			}
		}
		for _, v := range t.Variables {
			in.Variables = append(in.Variables, content.TemplateVariable{Name: v.Name, Type: v.Type, Options: v.Options})
		}
		if !w.test {
			in.InTx = w.keepRef(key, "template")
		}
		id, err := w.a.Content.ImportTemplate(w.ctx, in)
		if err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(p.n, key, t.Kind, t.Name, err)
			continue
		}
		if !w.test {
			w.written[key] = id
			if l != nil {
				for _, a := range uniq(l.missing) {
					w.item(&w.res.Review, ImportItem{Ref: key, Kind: "template", Title: t.Name, Code: "link_missing", Detail: a})
				}
			}
		}
		w.res.Counts["template"]++
	}
	return nil
}

// variablePlaces makes the places of template variables, which the file
// marks as blocks import-missing with the source "template variable",
// blocks variable of the wiki (the label of the placeholder goes; the
// name stays).
func variablePlaces(src string) string {
	return markdown.ReplaceBlocks(src, func(name string, p map[string]string, inline, _ bool) (string, bool) {
		if name != importfile.BlockMissing || p["source"] != "template variable" || strings.TrimSpace(p["name"]) == "" {
			return "", false
		}
		block := markdown.FormatAttrs(map[string]string{"name": strings.TrimSpace(p["name"])})
		if inline {
			return ":" + content.VariableBlock + block, true
		}
		return "::" + content.VariableBlock + block, true
	})
}
