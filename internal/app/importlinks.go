package app

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/importfile"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

// The second pass of the full import (plan-import-schritt4-5-technik.md,
// B): after all lines, the addresses of the import file in the versions
// the run wrote become the numbers and addresses of the wiki. A link to
// something the run did not create keeps its address and is named in the
// result, so somebody looks at it; nothing is dropped from a text.

// importAddress is an address of the import file: /.ewiki-import/ref/<ref>
// (an element or a category), …/file/<ref>, …/user/<ref>.
var importAddress = regexp.MustCompile(regexp.QuoteMeta(importfile.RefPrefix) + `(ref|file|user)/([A-Za-z0-9_-]+)`)

// importUserLink is a link to a person of the import file in Markdown.
var importUserLink = regexp.MustCompile(`\[([^\]\n]*)\]\(` + regexp.QuoteMeta(importfile.RefPrefix) + `user/([A-Za-z0-9_-]+)\)`)

// importTarget is what an address of the import file stands for in the wiki.
type importTarget struct {
	kind string // element, category, draft, file, comment
	id   int64
}

// importLinker puts the addresses of the wiki in place, for one run.
type importLinker struct {
	targets map[string]importTarget // by ref
	// files of drafts by ref (importWriter.draftFiles)
	draftFiles map[string]draftFileOf
	people     map[string]int64 // user ref -> account (0: none)
	handles    map[int64]string // account -> user name
	// missing addresses of the element being rewritten, and the blocks to
	// look at (a list whose question is incomplete, a placeholder)
	missing []string
	review  []ImportItem
	done    int
	// boxes of page properties on the page being rewritten
	boxes int
}

// resolveLinks runs the second pass over the elements the run wrote.
func (w *importWriter) resolveLinks() error {
	l, err := w.linker()
	if err != nil {
		return err
	}
	// the elements in the order they were written, each once (links:<ref>)
	type el struct {
		ref string
		id  int64
	}
	var els []el
	for ref, t := range l.targets {
		if t.kind == "element" {
			if _, done := w.written["links:"+ref]; !done {
				els = append(els, el{ref, t.id})
			}
		}
	}
	slices.SortFunc(els, func(a, b el) int { return cmp.Compare(a.id, b.id) })
	for _, e := range els {
		l.missing, l.review = nil, nil
		key := "links:" + e.ref
		_, err := w.a.Content.ImportRelink(w.ctx, w.run, e.id, l.body, func(ctx context.Context, tx pgx.Tx) error {
			return w.keepRef(key, "links")(ctx, tx, e.id)
		})
		if err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(0, e.ref, "links", "", err)
			continue
		}
		w.written[key] = e.id
		for _, a := range uniq(l.missing) {
			w.item(&w.res.Review, ImportItem{Ref: e.ref, Kind: "element", Code: "link_missing", Detail: a, Target: e.id})
		}
		for _, it := range l.review {
			it.Ref, it.Target = e.ref, e.id
			w.item(&w.res.Review, it)
		}
	}
	// the drafts of the run, in the order they were written: their
	// addresses, and the files they hold that the text does not name
	var drafts []el
	for ref, t := range l.targets {
		if _, done := w.written["links:"+ref]; t.kind == "draft" && !done {
			drafts = append(drafts, el{ref, t.id})
		}
	}
	slices.SortFunc(drafts, func(a, b el) int { return cmp.Compare(a.id, b.id) })
	for _, d := range drafts {
		l.missing, l.review = nil, nil
		key := "links:" + d.ref
		rewrite := func(typ string, raw json.RawMessage) json.RawMessage {
			body := l.body(typ, raw)
			if body == nil {
				body = raw
			}
			return withDraftFiles(body, l.filesOf(d.ref))
		}
		_, err := w.a.Content.ImportRelinkDraft(w.ctx, w.run, d.id, rewrite, func(ctx context.Context, tx pgx.Tx) error {
			return w.keepRef(key, "links")(ctx, tx, d.id)
		})
		if err != nil {
			if isFatal(err) {
				return err
			}
			w.refuse(0, d.ref, "links", "", err)
			continue
		}
		w.written[key] = d.id
		for _, a := range uniq(l.missing) {
			w.item(&w.res.Review, ImportItem{Ref: d.ref, Kind: "draft", Code: "link_missing", Detail: a})
		}
		for _, it := range l.review {
			it.Ref = d.ref
			w.item(&w.res.Review, it)
		}
	}
	// the comments of the run (only Markdown, no blocks)
	for ref, t := range l.targets {
		key := "links:" + ref
		if _, done := w.written[key]; t.kind != "comment" || done {
			continue
		}
		l.missing = nil
		_, err := w.a.Content.ImportRelinkComment(w.ctx, w.run, t.id, func(body string) string {
			return markdown.Rewrite(body, l.text, nil)
		})
		if err != nil && !errors.Is(err, content.ErrNoComments) {
			if isFatal(err) {
				return err
			}
			w.refuse(0, ref, "links", "", err)
			continue
		}
		// remembered after the comment: an import that stops in between
		// rewrites it once more, which changes nothing a second time
		if err := pgx.BeginFunc(w.ctx, w.a.DB, func(tx pgx.Tx) error { return w.keepRef(key, "links")(w.ctx, tx, t.id) }); err != nil {
			return err
		}
		w.written[key] = t.id
		for _, a := range uniq(l.missing) {
			w.item(&w.res.Review, ImportItem{Ref: ref, Kind: "comment", Code: "link_missing", Detail: a})
		}
	}
	if err := w.relinkEvents(l); err != nil {
		return err
	}
	w.res.Counts["link"] += l.done
	return nil
}

// relinkEvents puts the addresses of the wiki in the descriptions of the
// events the run wrote (Markdown, no blocks), each event once also when
// changed occurrences of a series name it again.
func (w *importWriter) relinkEvents(l *importLinker) error {
	// acl: internal – what this run created; an event is named by its own
	// line, a changed occurrence (occurrence:<ref>) names its series again
	rows, err := w.a.DB.Query(w.ctx, `SELECT target_id, coalesce(min(ref) FILTER (WHERE ref NOT LIKE 'occurrence:%'), min(ref))
		FROM import_refs WHERE run_id = $1 AND kind = 'event' GROUP BY target_id ORDER BY target_id`, w.run)
	if err != nil {
		return err
	}
	type ev struct {
		id  int64
		ref string
	}
	evs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (ev, error) {
		var e ev
		err := r.Scan(&e.id, &e.ref)
		return e, err
	})
	if err != nil {
		return err
	}
	for _, e := range evs {
		id := e.id
		key := "links:" + e.ref
		if _, done := w.written[key]; done {
			continue
		}
		l.missing = nil
		_, err := w.a.Content.ImportRelinkEvent(w.ctx, w.run, id, func(body string) string {
			return markdown.Rewrite(body, l.text, nil)
		})
		if err != nil && !errors.Is(err, content.ErrNoEvents) {
			if isFatal(err) {
				return err
			}
			w.refuse(0, e.ref, "links", "", err)
			continue
		}
		// remembered after the event: an import that stops in between
		// rewrites it once more, which changes nothing a second time
		if err := pgx.BeginFunc(w.ctx, w.a.DB, func(tx pgx.Tx) error { return w.keepRef(key, "links")(w.ctx, tx, id) }); err != nil {
			return err
		}
		w.written[key] = id
		for _, a := range uniq(l.missing) {
			w.item(&w.res.Review, ImportItem{Ref: e.ref, Kind: "event", Code: "link_missing", Detail: a})
		}
	}
	return nil
}

// linker reads what the run created and the user names of the people.
func (w *importWriter) linker() (*importLinker, error) {
	l := &importLinker{targets: map[string]importTarget{}, draftFiles: w.draftFiles, people: w.people, handles: map[int64]string{}}
	// acl: internal – what this run created
	rows, err := w.a.DB.Query(w.ctx, `SELECT ref, kind, target_id FROM import_refs WHERE run_id = $1 AND kind IN ('element', 'category', 'draft', 'file', 'comment')`, w.run)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var ref string
		var t importTarget
		if err := rows.Scan(&ref, &t.kind, &t.id); err != nil {
			rows.Close()
			return nil, err
		}
		l.targets[ref] = t
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var ids []int64
	for _, id := range w.people {
		if id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) > 0 {
		// acl: internal – the user names of the accounts the people of the file were matched to
		rows, err := w.a.DB.Query(w.ctx, `SELECT id, username FROM users WHERE id = ANY($1)`, ids)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			var name string
			if err := rows.Scan(&id, &name); err != nil {
				rows.Close()
				return nil, err
			}
			l.handles[id] = name
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	return l, nil
}

// body rewrites one version: Markdown with its blocks, or the settings of
// an element type (strings with addresses).
func (l *importLinker) body(_ string, raw json.RawMessage) json.RawMessage {
	// only what has addresses or blocks the pass looks at
	if s := string(raw); !strings.Contains(s, importfile.RefPrefix) && !strings.Contains(s, "pageproperties") &&
		!strings.Contains(s, "_import_query") && !strings.Contains(s, "import-missing") {
		return nil
	}
	var md struct {
		Format string `json:"format"`
		Source string `json:"source"`
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) == nil && json.Unmarshal(raw, &md) == nil && md.Format == "markdown" {
		l.boxes = 0
		markdown.Rewrite(md.Source, func(s string) string { return s }, func(name string, p map[string]string) (string, map[string]string) {
			if name == "pageproperties" {
				l.boxes++
			}
			return name, p
		})
		src := markdown.Rewrite(md.Source, l.text, l.params)
		if src == md.Source {
			return nil
		}
		b, err := json.Marshal(src)
		if err != nil {
			return nil
		}
		fields["source"] = b
		out, err := json.Marshal(fields)
		if err != nil {
			return nil
		}
		return out
	}
	// settings: every string, the text form of sources as sources
	var v interface{}
	if json.Unmarshal(raw, &v) != nil {
		return nil
	}
	out, err := json.Marshal(l.walk("", v))
	if err != nil {
		return nil
	}
	return out
}

// walk rewrites the strings of settings.
func (l *importLinker) walk(key string, v interface{}) interface{} {
	switch x := v.(type) {
	case string:
		if !strings.Contains(x, importfile.RefPrefix) {
			return x
		}
		if sourceKeys[key] {
			if s, ok := l.sources(x, key == "conditions"); ok {
				return s
			}
			return x
		}
		return l.text(x)
	case map[string]interface{}:
		for k, e := range x {
			x[k] = l.walk(k, e)
		}
	case []interface{}:
		for i, e := range x {
			x[i] = l.walk(key, e)
		}
	}
	return v
}

// sourceKeys are the parameters and settings in the text form of sources
// and conditions: the numbers go where the addresses stand.
var sourceKeys = map[string]bool{"source": true, "conditions": true, "more_sources": true}

// text puts the addresses of the wiki in a text: a link to a person becomes
// the mention of the account (or the name, without an account), an
// element /e/N, a category /c/N, a file the address of its view.
func (l *importLinker) text(s string) string {
	if !strings.Contains(s, importfile.RefPrefix) {
		return s
	}
	s = importUserLink.ReplaceAllStringFunc(s, func(m string) string {
		sub := importUserLink.FindStringSubmatch(m)
		if h := l.handles[l.people[sub[2]]]; h != "" {
			l.done++
			return "@" + h
		}
		// no account: the name stays as text, the link goes
		name := strings.TrimPrefix(sub[1], "@")
		if name == "" {
			name = sub[2]
		}
		return name
	})
	return importAddress.ReplaceAllStringFunc(s, func(m string) string {
		sub := importAddress.FindStringSubmatch(m)
		if p := l.path(sub[1], sub[2]); p != "" {
			l.done++
			return p
		}
		l.missing = append(l.missing, m)
		return m
	})
}

// path is the address of the wiki for an address of the import file.
func (l *importLinker) path(kind, ref string) string {
	if kind == "user" {
		if id := l.people[ref]; id > 0 {
			return "/app/people/" + strconv.FormatInt(id, 10)
		}
		return ""
	}
	if f, ok := l.draftFiles[ref]; ok && kind == "file" {
		// a file of a draft: delivered by its hash to whoever sees the draft
		if isPicture(f.mime) {
			return "/api/v1/files/" + f.hash
		}
		return "/api/v1/files/" + f.hash + "/download"
	}
	t, ok := l.targets[ref]
	if !ok {
		return ""
	}
	n := strconv.FormatInt(t.id, 10)
	switch {
	case kind == "file" && t.kind == "file":
		return "/api/v1/media/" + n + "/view"
	case kind == "ref" && t.kind == "element":
		return "/e/" + n
	case kind == "ref" && t.kind == "category":
		return "/c/" + n
	}
	return ""
}

// id is the number of the wiki for an address of the import file (0: none).
func (l *importLinker) id(kind, ref string) int64 {
	if kind == "user" {
		return l.people[ref]
	}
	t, ok := l.targets[ref]
	if !ok || (kind == "file") != (t.kind == "file") || (kind == "ref" && t.kind != "element" && t.kind != "category") {
		return 0
	}
	return t.id
}

// params puts numbers in the place of addresses in the parameters of a
// block: a parameter that is one address (page, category, medium, user)
// gets the number, sources and conditions their numbers part by part.
// The parameters of the source (_import…) stay as they are. A list whose
// sources all point to what was not imported becomes a placeholder with
// all its parameters; blocks to look at are named in the result.
func (l *importLinker) params(name string, p map[string]string) (string, map[string]string) {
	if q, ok := p["_import_query"]; ok {
		l.review = append(l.review, ImportItem{Kind: "block", Title: name, Code: "query_incomplete", Detail: q})
	}
	if name == "import-missing" {
		l.review = append(l.review, ImportItem{Kind: "block", Title: p["source"], Code: "placeholder"})
	}
	changed := false
	// several boxes of page properties on a page: each shows the
	// properties of its box (keys of the file, in their order)
	if name == "pageproperties" && l.boxes > 1 && (p["show"] == "" || p["show"] == "all") {
		var imp struct {
			Keys []string `json:"keys"`
		}
		if json.Unmarshal([]byte(p["_import"]), &imp) == nil && len(imp.Keys) > 0 {
			p["show"], p["keys"], changed = "selected", strings.Join(imp.Keys, ","), true
		}
	}
	placeholder := false
	for k, v := range p {
		if strings.HasPrefix(k, "_import") || !strings.Contains(v, importfile.RefPrefix) {
			continue
		}
		if m := importAddress.FindStringSubmatch(v); m != nil && m[0] == strings.TrimSpace(v) {
			if id := l.id(m[1], m[2]); id > 0 {
				p[k] = strconv.FormatInt(id, 10)
				l.done++
			} else {
				l.missing = append(l.missing, m[0])
				continue
			}
			changed = true
			continue
		}
		if sourceKeys[k] {
			s, ok := l.sources(v, k == "conditions")
			if !ok && k == "source" {
				placeholder = true
				continue // the sources stay as written (see below)
			}
			if s != v {
				p[k], changed = s, true
			}
			continue
		}
		if t := l.text(v); t != v {
			p[k], changed = t, true
		}
	}
	if placeholder && name != "import-missing" {
		// the sources of the block stay as written, the placeholder names
		// the block (its parameter "source")
		p["_import_sources"], p["source"] = p["source"], name
		l.review = append(l.review, ImportItem{Kind: "block", Title: name, Code: "placeholder"})
		return "import-missing", p
	}
	if !changed {
		return name, nil
	}
	return name, p
}

// sources rewrites the text form of sources ("category:A+sub; -tag:x") or
// conditions ("created_by has A,B"): each address gets its number; a value
// of a list without a number is left out, and a part left without any of
// its values goes. ok is false when sources are left with nothing to
// include (the block cannot show what the source meant).
func (l *importLinker) sources(s string, conditions bool) (string, bool) {
	var parts []string
	including, included := 0, 0
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		inc := !conditions && !strings.HasPrefix(part, "-") && !strings.HasPrefix(part, "+")
		if inc {
			including++
		}
		if !strings.Contains(part, importfile.RefPrefix) {
			parts = append(parts, part)
			if inc {
				included++
			}
			continue
		}
		had, kept := 0, 0
		var out []string
		// a list of values: each one by itself
		for _, item := range splitValues(part) {
			if m := importAddress.FindStringSubmatchIndex(item); m != nil {
				had++
				kind, ref := item[m[2]:m[3]], item[m[4]:m[5]]
				id := l.id(kind, ref)
				if id <= 0 {
					l.missing = append(l.missing, item[m[0]:m[1]])
					continue
				}
				l.done++
				kept++
				item = item[:m[0]] + strconv.FormatInt(id, 10) + item[m[1]:]
			}
			out = append(out, item)
		}
		if had > 0 && kept == 0 {
			continue // nothing of this part was imported
		}
		parts = append(parts, strings.Join(out, ","))
		if inc {
			included++
		}
	}
	return strings.Join(parts, "; "), including == 0 || included > 0
}

// splitValues splits a part of sources or conditions at the commas of its
// list of values; the key and the operator stay with the first value.
func splitValues(part string) []string {
	return strings.Split(part, ",")
}

// uniq keeps each address once, in order.
func uniq(list []string) []string {
	seen := map[string]bool{}
	out := list[:0]
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// filesOf returns the files of the draft page, in the order of their refs.
func (l *importLinker) filesOf(page string) []draftFileOf {
	var out []draftFileOf
	refs := make([]string, 0, len(l.draftFiles))
	for ref, f := range l.draftFiles {
		if f.page == page {
			refs = append(refs, ref)
		}
	}
	slices.Sort(refs)
	for _, ref := range refs {
		out = append(out, l.draftFiles[ref])
	}
	return out
}

// withDraftFiles adds to a body in Markdown the block "file" for every file
// of the draft its text does not name (by its hash), so that no file of
// the source is lost; other formats stay as they are.
func withDraftFiles(raw json.RawMessage, files []draftFileOf) json.RawMessage {
	if len(files) == 0 {
		return raw
	}
	var fields map[string]json.RawMessage
	var md struct {
		Format string `json:"format"`
		Source string `json:"source"`
	}
	if json.Unmarshal(raw, &fields) != nil || json.Unmarshal(raw, &md) != nil || md.Format != "markdown" {
		return raw
	}
	src := md.Source
	for _, f := range files {
		if strings.Contains(src, f.hash) {
			continue
		}
		src = strings.TrimRight(src, "\n") + "\n\n::file" + markdown.FormatAttrs(map[string]string{"file": f.hash, "name": f.name}) + "\n"
	}
	if src == md.Source {
		return raw
	}
	b, err := json.Marshal(src)
	if err != nil {
		return raw
	}
	fields["source"] = b
	out, err := json.Marshal(fields)
	if err != nil {
		return raw
	}
	return out
}

// isPicture reports whether files of this type are shown as pictures by
// /api/v1/files/{hash}.
func isPicture(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/gif", "image/webp", "image/avif":
		return true
	}
	return false
}
