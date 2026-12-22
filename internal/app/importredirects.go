package app

import (
	"errors"
	"fmt"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
)

// redirect writes a redirect line (step 5 of the import, approved
// 21.12.2026): the path of an old address of the source leads to the
// imported element or category (the plugin site.seo keeps redirects).
// Old identifiers, titles and space keys without a path need a way to
// find them that the wiki does not have yet: they are counted as later.
func (w *importWriter) redirect(n int, l *importfile.Line) error {
	if l.Source == nil || l.Source.Path == "" {
		w.res.Later["redirect"]++
		return nil
	}
	key := fmt.Sprintf("redirect:%d", n)
	if _, done := w.written[key]; done {
		w.res.Counts["redirect"]++
		return nil
	}
	in := content.ImportedRedirect{Run: w.run, From: l.Source.Path, Test: w.test}
	// only a page or category that is shown (no draft, nothing in the trash)
	target, ok := w.written[l.To]
	kind := w.kinds[l.To]
	if w.test && kind == "element" {
		ok = true // the test run writes no element (target 0: checks only)
	}
	if !ok || (kind != "" && kind != "element") {
		w.item(&w.res.Skipped, ImportItem{Line: n, Ref: key, Kind: l.Kind, Title: l.Source.Path, Code: "no_target"})
		return nil
	}
	if kind == "element" {
		in.ElementID = target
	} else {
		in.CategoryID = target
	}
	if !w.test {
		in.InTx = w.keepRef(key, "redirect")
	}
	if err := w.a.Content.ImportRedirect(w.ctx, in); err != nil {
		if errors.Is(err, content.ErrNoRedirects) {
			w.res.Later["redirect"]++
			return nil
		}
		if isFatal(err) {
			return err
		}
		w.refuse(n, key, l.Kind, l.Source.Path, err)
		return nil
	}
	if !w.test {
		w.written[key] = 0
	}
	w.res.Counts["redirect"]++
	return nil
}
