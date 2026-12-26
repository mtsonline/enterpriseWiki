package main

// The scale test: how the wiki answers when it is very large (plan of
// 19.11.2026: hundreds of thousands of pages in hundreds of thousands of
// categories). "scale-seed" creates, through the API, the area and the
// template rows that tests/qa/scale.sql multiplies directly in the
// database of a throw-away instance; "scale" then measures the usual
// paths as a guest, as a person with few rights and as an administrator,
// and how long a change of rights takes until it applies.

import (
	"errors"
	"fmt"
	"math/rand/v2"
	"strings"
	"time"
)

const scaleRootTitle = "QA scale (large wiki)"

// ScaleSeed names what scale-seed created; tests/qa/local.sh passes it to
// scale.sql.
type ScaleSeed struct {
	Base    string `json:"base"`
	Root    int64  `json:"root"`    // the area below which scale.sql builds the tree
	Tpl     int64  `json:"tpl"`     // the template page (revision, search entry, properties)
	Admin   int64  `json:"admin"`   // account of the administrator (created_by)
	Readers int64  `json:"readers"` // group of the QA readers: the person with few rights
}

// ScaleResult is scale.json.
type ScaleResult struct {
	Started   time.Time    `json:"started"`
	Machine   string       `json:"machine"`
	Data      ScaleData    `json:"data"`
	Actors    []ScaleActor `json:"actors"`
	Rights    []ScaleRight `json:"rights"`             // time until a new rule applies (F3: the snapshot of the rights)
	Problems  []string     `json:"problems,omitempty"` // steps that could not be measured
	ServerMB  float64      `json:"server_rss_mb,omitempty"`
	ServerCPU float64      `json:"server_cpu_s,omitempty"`
}

// ScaleData is what the wiki under test holds, as the API sees it.
type ScaleData struct {
	SamplePages      int `json:"sample_pages"`
	SampleCategories int `json:"sample_categories"`
	TreeNodes        int `json:"tree_nodes"` // nodes of /categories/tree (limited by the server)
}

// ScaleActor holds the response times of one kind of caller.
type ScaleActor struct {
	Actor string     `json:"actor"`
	Ops   []OpResult `json:"ops"`
}

// ScaleRight is one measured change of rights.
type ScaleRight struct {
	Change string  `json:"change"`
	SaveMs float64 `json:"save_ms"` // answer of the request that changed the rule
	SeenMs float64 `json:"seen_ms"` // until the person's next request saw it
	OK     bool    `json:"ok"`
}

// scaleSeed creates the scale area with a rule for guests and signed-in
// people, the template page with the token scale.sql replaces and two
// free properties.
func scaleSeed(o Options, w *World) (*ScaleSeed, error) {
	adm, err := adminClient(o)
	if err != nil {
		return nil, err
	}
	var tree []catNode
	if err := adm.Do("GET", "/api/v1/categories/tree", nil).JSON(&tree); err != nil {
		return nil, fmt.Errorf("tree: %w", err)
	}
	if findTop(tree, scaleRootTitle) != 0 {
		return nil, errors.New("the scale area exists already: the scale test needs a fresh instance (tests/qa/local.sh scale)")
	}
	s := &ScaleSeed{Base: o.Base, Readers: w.ReadersGroup}
	var me struct {
		User idObj `json:"user"`
	}
	if err := adm.Do("GET", "/api/v1/auth/me", nil).JSON(&me); err != nil || me.User.ID == 0 {
		return nil, fmt.Errorf("own account: %v", err)
	}
	s.Admin = me.User.ID
	r := adm.Do("POST", "/api/v1/categories", map[string]any{"titles": map[string]string{"en": scaleRootTitle, "de": scaleRootTitle}})
	if err := must(r, 201); err != nil {
		return nil, fmt.Errorf("scale area: %w", err)
	}
	var c idObj
	_ = r.JSON(&c)
	s.Root = c.ID
	for _, in := range []map[string]any{
		{"subject_type": "guest", "preset": "guest"},
		{"subject_type": "authenticated", "preset": "reader"},
	} {
		if err := must(adm.Do("POST", fmt.Sprintf("/api/v1/categories/%d/acl", s.Root), in), 201); err != nil {
			return nil, fmt.Errorf("rule of the scale area: %w", err)
		}
	}
	r = adm.Do("POST", "/api/v1/elements", map[string]any{"category_id": s.Root, "type": "core.html", "lang": "en", "title": "Scale template",
		"body": mdBody("## Scale page SCALETOKEN\n\nA page of the scale test with a few paragraphs of text, a list and a table, as a typical page has.\n\n- first point\n- second point\n\n| A | B |\n|---|---|\n| 1 | 2 |\n\nThe word SCALETOKEN makes this page findable together with a few hundred others.")})
	if err := must(r, 201); err != nil {
		return nil, fmt.Errorf("template page: %w", err)
	}
	var e idObj
	_ = r.JSON(&e)
	s.Tpl = e.ID
	r = adm.Do("PUT", fmt.Sprintf("/api/v1/x/core.properties/elements/%d", s.Tpl), map[string]any{"values": map[string]any{"qa_scale_room": "Room 1", "qa_scale_budget": 1},
		"free": map[string]any{"qa_scale_room": map[string]string{"type": "text", "label": "Room"}, "qa_scale_budget": map[string]string{"type": "integer", "label": "Budget"}}})
	if err := must(r, 200); err != nil {
		return nil, fmt.Errorf("properties of the template: %w", err)
	}
	return s, nil
}

// scaleRuns is how often each path is measured per caller.
const scaleRuns = 20

// scale measures the paths of a large wiki. It needs the data of
// scale.sql: pages are found through the words it wrote.
func scale(o Options, w *World, s *ScaleSeed) error {
	adm, err := adminClient(o)
	if err != nil {
		return err
	}
	adm.Patient = true
	var reader *QAUser
	for i := range w.Users {
		if w.Users[i].Role == "reader" {
			reader = &w.Users[i]
			break
		}
	}
	if reader == nil {
		return errors.New("no QA reader account: run qa seed first")
	}
	res := &ScaleResult{Started: time.Now().UTC(), Machine: machine()}
	cpu0 := cpuSeconds(o.ServerPID)

	// samples: pages and their categories, as the administrator finds them
	pages, cats := map[int64]bool{}, map[int64]bool{}
	for k := 0; k < 40 && len(pages) < 200; k++ {
		var hits struct {
			Elements []struct {
				ElementID  int64 `json:"element_id"`
				CategoryID int64 `json:"category_id"`
			} `json:"elements"`
		}
		r := adm.Do("GET", fmt.Sprintf("/api/v1/search?q=scaleword%d&limit=10", k*23%1000), nil)
		if err := r.JSON(&hits); err != nil {
			return fmt.Errorf("search for samples: %d %s", r.Status, r.Text(200))
		}
		for _, h := range hits.Elements {
			pages[h.ElementID], cats[h.CategoryID] = true, true
		}
	}
	if len(pages) < 20 {
		return fmt.Errorf("only %d pages of the scale data found: run tests/qa/scale.sql first", len(pages))
	}
	pageList, catList := keys(pages), keys(cats)
	res.Data.SamplePages, res.Data.SampleCategories = len(pageList), len(catList)
	var tree []catNode
	_ = adm.Do("GET", "/api/v1/categories/tree", nil).JSON(&tree)
	res.Data.TreeNodes = len(tree)

	guest := newClient(o.Base, "guest")
	guest.Patient = true
	few := newClient(o.Base, "reader")
	few.Patient = true
	if r := few.Login(reader.Name, QAPassword()); r.Status != 200 {
		return fmt.Errorf("sign-in of %s: %d", reader.Name, r.Status)
	}
	rnd := rand.New(rand.NewPCG(1, 2)) // #nosec G404 -- picks test samples; a fixed seed keeps runs comparable
	for _, a := range []struct {
		name string
		c    *Client
	}{{"guest", guest}, {"few rights", few}, {"administrator", adm}} {
		rec := newRecorder()
		a.c.rec = rec
		for i := 0; i < scaleRuns; i++ {
			pg, ct := pageList[rnd.IntN(len(pageList))], catList[rnd.IntN(len(catList))]
			a.c.DoOp("read: page", "GET", fmt.Sprintf("/api/v1/elements/%d", pg), nil)
			a.c.DoOp("read: category", "GET", fmt.Sprintf("/api/v1/categories/%d", ct), nil)
			a.c.DoOp("read: pages of a category", "GET", fmt.Sprintf("/api/v1/elements?category=%d&limit=20", ct), nil)
			a.c.DoOp("read: overview of a category", "GET", fmt.Sprintf("/api/v1/categories/%d/overview", ct), nil)
			a.c.DoOp("read: overview of the whole area", "GET", fmt.Sprintf("/api/v1/categories/%d/overview", s.Root), nil)
			a.c.DoOp("read: latest pages of the whole area", "GET", fmt.Sprintf("/api/v1/elements?category=%d&recursive=1&sort=updated&limit=20", s.Root), nil)
			a.c.DoOp("read: search", "GET", fmt.Sprintf("/api/v1/search?q=scaleword%d", rnd.IntN(1000)), nil)
			a.c.DoOp("read: search in German", "GET", fmt.Sprintf("/api/v1/search?q=umfangwort%d&lang=de", rnd.IntN(1000)), nil)
			a.c.DoOp("read: recently changed", "GET", "/api/v1/recent?limit=8", nil)
			a.c.DoOp("read: properties report", "POST", "/api/v1/x/core.properties/query", map[string]any{"sources": []map[string]any{{"kind": "category", "id": s.Root, "sub": true}}, "limit": 20})
			if i%10 == 0 { // large: a few times are enough
				a.c.DoOp("read: navigation tree", "GET", "/api/v1/categories/tree", nil)
			}
			// the category pickers: the start (upper levels and the way to a
			// category) and a search in the titles
			a.c.DoOp("read: category picker", "GET", fmt.Sprintf("/api/v1/categories/picker?around=%d", s.Root), nil)
			a.c.DoOp("read: category picker search", "GET", "/api/v1/categories/picker?q=scale", nil)
			if a.c != guest {
				a.c.DoOp("read: dashboard (my latest)", "GET", "/api/v1/recent?by=me&limit=8", nil)
			}
		}
		if a.c == adm {
			for i := 0; i < 10; i++ {
				ct := catList[rnd.IntN(len(catList))]
				r := adm.DoOp("write: create page", "POST", "/api/v1/elements", map[string]any{"category_id": ct, "type": "core.html", "lang": "en",
					"title": fmt.Sprintf("Scale new %d", i), "body": mdBody("new page")})
				var e idObj
				_ = r.JSON(&e)
				if e.ID != 0 {
					adm.DoOp("write: save page", "PUT", fmt.Sprintf("/api/v1/elements/%d", e.ID), map[string]any{"lang": "en", "title": fmt.Sprintf("Scale new %d", i),
						"body": mdBody("second version"), "comment": "v2", "base_rev": 1})
				}
			}
			// moving a large subtree: a category of the first level holds a
			// quarter of the tree; it goes below its neighbour and back
			if err := scaleMove(adm, s.Root, catList); err != nil {
				res.Problems = append(res.Problems, err.Error())
			}
		}
		ops, _ := rec.Results()
		res.Actors = append(res.Actors, ScaleActor{Actor: a.name, Ops: ops})
		// kept after every caller: a later failure loses nothing measured
		if err := writeJSON(o.Out, "scale.json", res); err != nil {
			return err
		}
	}
	rights, err := scaleRights(adm, few, s, catList, pageList)
	res.Rights = rights
	if err != nil {
		res.Problems = append(res.Problems, err.Error())
	}
	res.ServerMB = rssMB(o.ServerPID)
	if cpu0 > 0 {
		res.ServerCPU = round1(cpuSeconds(o.ServerPID) - cpu0)
	}
	if err := writeJSON(o.Out, "scale.json", res); err != nil {
		return err
	}
	for _, a := range res.Actors {
		for _, op := range a.Ops {
			fmt.Printf("scale: %-14s %-40s p50 %7.1f ms  p95 %7.1f ms  errors %d\n", a.Actor, op.Op, op.P50, op.P95, op.Errors)
		}
	}
	for _, r := range res.Rights {
		fmt.Printf("scale: rights %-44s saved %7.1f ms, seen after %7.1f ms (ok %v)\n", r.Change, r.SaveMs, r.SeenMs, r.OK)
	}
	return nil
}

// scaleMove moves a subtree of the first level below another one and back.
// The first level is found through the paths of sample categories: the
// navigation tree of the API is cut off at its limit in a large wiki.
func scaleMove(adm *Client, root int64, cats []int64) error {
	seen := map[int64]bool{}
	var top []int64
	for _, c := range cats {
		var v struct {
			Category struct {
				Path []int64 `json:"path"`
			} `json:"category"`
		}
		if adm.DoOp("read: category", "GET", fmt.Sprintf("/api/v1/categories/%d", c), nil).JSON(&v) != nil {
			continue
		}
		path := v.Category.Path
		for k, id := range path {
			if id == root && k+1 < len(path) && !seen[path[k+1]] {
				seen[path[k+1]] = true
				top = append(top, path[k+1])
			}
		}
		if len(top) == 2 {
			break
		}
	}
	if len(top) < 2 {
		return fmt.Errorf("found %d categories on the first level of the scale area", len(top))
	}
	for _, mv := range [][2]int64{{top[0], top[1]}, {top[0], root}} {
		r := adm.DoOp("write: move a large subtree", "POST", fmt.Sprintf("/api/v1/categories/%d/move", mv[0]), map[string]any{"parent_id": mv[1]})
		if r.Status != 200 && r.Status != 204 {
			return fmt.Errorf("move %d below %d: %d %s", mv[0], mv[1], r.Status, r.Text(200))
		}
	}
	return nil
}

// scaleRights measures how long a new rule takes until the person with few
// rights sees a page (the snapshot of the rights is rebuilt on a change),
// and the same when it is removed again.
func scaleRights(adm, few *Client, s *ScaleSeed, cats, pages []int64) ([]ScaleRight, error) {
	var out []ScaleRight
	for i := 0; i < 5; i++ {
		// a page the person cannot read now
		var page, cat int64
		for _, p := range pages {
			if st := few.Do("GET", fmt.Sprintf("/api/v1/elements/%d", p), nil).Status; st == 403 || st == 404 {
				var e struct {
					CategoryID int64 `json:"category_id"`
				}
				if adm.Do("GET", fmt.Sprintf("/api/v1/elements/%d", p), nil).JSON(&e) == nil && e.CategoryID != 0 {
					page, cat = p, e.CategoryID
					break
				}
			}
		}
		if page == 0 {
			return out, errors.New("no page found that the person with few rights cannot read: the rules of scale.sql are missing")
		}
		pages = without(pages, page)
		t0 := time.Now()
		r := adm.Do("POST", fmt.Sprintf("/api/v1/categories/%d/acl", cat), map[string]any{"subject_type": "group", "subject_id": s.Readers, "permissions": 1})
		saved := time.Since(t0)
		if r.Status != 201 {
			return out, fmt.Errorf("add a rule: %d %s", r.Status, r.Text(200))
		}
		var rule idObj
		_ = r.JSON(&rule)
		seen, ok := scaleUntil(few, page, 200)
		out = append(out, ScaleRight{Change: "rule added for the readers' group", SaveMs: ms(saved), SeenMs: ms(seen), OK: ok})
		// removed by saving the own rules without it (there is no route for
		// one rule)
		var view struct {
			Own []struct {
				ID          int64    `json:"id"`
				SubjectType string   `json:"subject_type"`
				SubjectID   *int64   `json:"subject_id"`
				Permissions int      `json:"permissions"`
				Actions     []string `json:"actions"`
			} `json:"own"`
		}
		if err := adm.Do("GET", fmt.Sprintf("/api/v1/categories/%d/acl", cat), nil).JSON(&view); err != nil {
			return out, fmt.Errorf("rules of %d: %w", cat, err)
		}
		keep := []map[string]any{}
		for _, x := range view.Own {
			if x.ID != rule.ID {
				keep = append(keep, map[string]any{"id": x.ID, "subject_type": x.SubjectType, "subject_id": x.SubjectID, "permissions": x.Permissions, "actions": x.Actions})
			}
		}
		t0 = time.Now()
		r = adm.Do("PUT", fmt.Sprintf("/api/v1/categories/%d/acl", cat), map[string]any{"rules": keep})
		saved = time.Since(t0)
		if r.Status != 204 && r.Status != 200 {
			return out, fmt.Errorf("remove the rule: %d %s", r.Status, r.Text(200))
		}
		seen, ok = scaleUntil(few, page, 403, 404)
		out = append(out, ScaleRight{Change: "rule removed again", SaveMs: ms(saved), SeenMs: ms(seen), OK: ok})
	}
	return out, nil
}

// scaleUntil asks for a page until it answers with one of want, at most 60 s.
func scaleUntil(c *Client, page int64, want ...int) (time.Duration, bool) {
	t0 := time.Now()
	for time.Since(t0) < time.Minute {
		st := c.Do("GET", fmt.Sprintf("/api/v1/elements/%d", page), nil).Status
		for _, w := range want {
			if st == w {
				return time.Since(t0), true
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return time.Since(t0), false
}

func ms(d time.Duration) float64 { return round1(float64(d.Microseconds()) / 1000) }

func keys(m map[int64]bool) []int64 {
	out := make([]int64, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func without(l []int64, x int64) []int64 {
	out := l[:0:0]
	for _, v := range l {
		if v != x {
			out = append(out, v)
		}
	}
	return out
}

// scaleReport is the section of report.md for scale.json.
func scaleReport(b *strings.Builder, res *ScaleResult) {
	fmt.Fprintf(b, "\n## Large wiki\n\nMeasured %s on %s. Samples: %d pages, %d categories; the navigation tree of the API had %d nodes.\n\n",
		res.Started.Format("2006-01-02 15:04 UTC"), res.Machine, res.Data.SamplePages, res.Data.SampleCategories, res.Data.TreeNodes)
	b.WriteString("| Caller | Path | Count | p50 ms | p95 ms | max ms | Errors |\n|---|---|---:|---:|---:|---:|---:|\n")
	for _, a := range res.Actors {
		for _, op := range a.Ops {
			fmt.Fprintf(b, "| %s | %s | %d | %.1f | %.1f | %.1f | %d |\n", a.Actor, op.Op, op.Count, op.P50, op.P95, op.Max, op.Errors)
		}
	}
	b.WriteString("\n| Change of rights | Saved ms | Seen after ms | OK |\n|---|---:|---:|---|\n")
	for _, r := range res.Rights {
		fmt.Fprintf(b, "| %s | %.1f | %.1f | %v |\n", r.Change, r.SaveMs, r.SeenMs, r.OK)
	}
	for _, p := range res.Problems {
		fmt.Fprintf(b, "\nNot measured: %s\n", p)
	}
	if res.ServerMB > 0 {
		fmt.Fprintf(b, "\nServer: %.0f MB memory at the end, %.1f s CPU during the test.\n", res.ServerMB, res.ServerCPU)
	}
}
