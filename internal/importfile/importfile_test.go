package importfile

import (
	"archive/zip"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, lines []Line) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.ewikiimport")
	w, err := Create(path)
	if err != nil {
		t.Fatal(err)
	}
	sum, size, err := w.AddFile(strings.NewReader("file content"))
	if err != nil {
		t.Fatal(err)
	}
	if again, _, _ := w.AddFile(strings.NewReader("file content")); again != sum {
		t.Fatal("the same content got two sums")
	}
	for i := range lines {
		if lines[i].Kind == "file" {
			lines[i].Versions = []FileVersion{{Number: 1, SHA256: sum, Bytes: size}}
		}
		if err := w.Add(&lines[i]); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(&Manifest{Tool: Tool{Name: "test"}}, []byte(`{}`)); err != nil {
		t.Fatal(err)
	}
	return path
}

func goodLines() []Line {
	return []Line{
		{Kind: "user", Ref: "u1", Username: "a"},
		{Kind: "group", Ref: "g1", Name: "g", Members: []string{"u1"}},
		{Kind: "category", Ref: "c1", Title: "C"},
		{Kind: "category", Ref: "c2", Parent: "c1", Title: "D"},
		{Kind: "element", Ref: "e1", Category: "c2", Type: "core.html", CreatedBy: "u1"},
		{Kind: "revision", Element: "e1", Number: 1, Title: "T", Body: &Body{Format: FormatMarkdown, Source: "x\n"}, Author: "u1"},
		{Kind: "file", Ref: "f1", Element: "e1", Name: "a.txt"},
		{Kind: "comment", Ref: "k1", Element: "e1", Body: &Body{Format: FormatMarkdown}},
		{Kind: "comment", Ref: "k2", Element: "e1", Parent: "k1", Body: &Body{Format: FormatMarkdown}},
		{Kind: "watch", Category: "c1", Author: "u1"},
		{Kind: "favorite", Element: "e1", Author: "u1"},
		{Kind: "like", OnComment: "k1", Author: "u1"},
		{Kind: "permission", Category: "c1", Subject: "g1", Rights: []string{"view"}},
		{Kind: "permission", Element: "e1", Subject: "anonymous", Rights: []string{"view"}},
		{Kind: "redirect", To: "e1"},
		{Kind: "skipped", Reason: "r"},
	}
}

func TestWriteAndVerify(t *testing.T) {
	path := writeFile(t, goodLines())
	m, err := Verify(path, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	if m.Counts["category"] != 2 || m.Counts["comment"] != 2 || m.Files.Count != 1 || m.Entries[ReportName].Bytes != 2 {
		t.Errorf("manifest: %+v", m)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", st.Mode().Perm())
	}
	if left, _ := filepath.Glob(path + ".*"); len(left) != 0 {
		t.Errorf("temporary files left: %v", left)
	}
}

func TestWriterRefusesWrongOrder(t *testing.T) {
	w, err := Create(filepath.Join(t.TempDir(), "x"))
	if err != nil {
		t.Fatal(err)
	}
	defer w.Abort()
	if err := w.Add(&Line{Kind: "element", Ref: "e", Category: "c"}); err != nil {
		t.Fatal(err)
	}
	if err := w.Add(&Line{Kind: "user", Ref: "u"}); err == nil {
		t.Error("a user after an element was accepted")
	}
	if err := w.Add(&Line{Kind: "nonsense"}); err == nil {
		t.Error("an unknown kind was accepted")
	}
}

func TestVerifyFindsBrokenReferences(t *testing.T) {
	broken := map[string]func([]Line) []Line{
		"unknown category": func(l []Line) []Line { l[4].Category = "c9"; return l },
		"unknown author":   func(l []Line) []Line { l[5].Author = "u9"; return l },
		"wrong kind":       func(l []Line) []Line { l[5].Element = "c1"; return l },
		"double ref":       func(l []Line) []Line { l[3].Ref = "c1"; l[4].Category = "c1"; return l },
		"later parent":     func(l []Line) []Line { l[7].Parent = "k2"; return l },
		"no body":          func(l []Line) []Line { l[5].Body = nil; return l },
		"html comment":     func(l []Line) []Line { l[7].Body = &Body{Format: "html", Source: "<p>x</p>"}; return l },
		"comment no body":  func(l []Line) []Line { l[7].Body = nil; return l },
		"unknown subject":  func(l []Line) []Line { l[12].Subject = "nobody"; return l },
		"like of nothing":  func(l []Line) []Line { l[11].OnComment = ""; return l },
		"watch by nobody":  func(l []Line) []Line { l[9].Author = ""; return l },
		"no target":        func(l []Line) []Line { l[12].Category = ""; return l },
	}
	for name, change := range broken {
		path := writeFile(t, change(goodLines()))
		if _, err := Verify(path, 1<<20); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

// rewrite copies an import file and changes entries on the way.
func rewrite(t *testing.T, path string, change func(name string, data []byte) (string, []byte)) string {
	t.Helper()
	zr, err := zip.OpenReader(path)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	out := filepath.Join(t.TempDir(), "changed.ewikiimport")
	f, err := os.Create(out)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for _, zf := range zr.File {
		rc, err := zf.Open()
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		name, data := change(zf.Name, data)
		if name == "" {
			continue
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestVerifyFindsTampering(t *testing.T) {
	good := writeFile(t, goodLines())
	changes := map[string]func(string, []byte) (string, []byte){
		"changed content": func(n string, d []byte) (string, []byte) {
			if n == ContentName {
				return n, []byte(strings.Replace(string(d), `"title":"T"`, `"title":"U"`, 1))
			}
			return n, d
		},
		"changed file": func(n string, d []byte) (string, []byte) {
			if strings.HasPrefix(n, FilesDir) {
				return n, []byte("other content")
			}
			return n, d
		},
		"missing file": func(n string, d []byte) (string, []byte) {
			if strings.HasPrefix(n, FilesDir) {
				return "", nil
			}
			return n, d
		},
		"extra entry": func(n string, d []byte) (string, []byte) {
			if n == ReportName {
				return "../evil", d
			}
			return n, d
		},
		"other format": func(n string, d []byte) (string, []byte) {
			if n == ManifestName {
				return n, []byte(strings.Replace(string(d), `"version": 1`, `"version": 2`, 1))
			}
			return n, d
		},
	}
	for name, change := range changes {
		if _, err := Verify(rewrite(t, good, change), 1<<20); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
	if _, err := Verify(rewrite(t, good, func(n string, d []byte) (string, []byte) { return n, d }), 1<<20); err != nil {
		t.Errorf("an unchanged copy fails: %v", err)
	}
}

// Calendars, events and links of the navigation: what a line must name.
func TestVerifyCalendarsAndShortcuts(t *testing.T) {
	lines := func() []Line {
		return []Line{
			{Kind: "user", Ref: "u1", Username: "a"},
			{Kind: "category", Ref: "c1", Title: "C"},
			{Kind: "element", Ref: "e1", Category: "c1", Type: "core.html"},
			{Kind: "calendar", Ref: "cal1", Name: "Team", Type: "calendar", Category: "c1", ShownIn: []string{"c1"}},
			{Kind: "calendar", Ref: "cal2", Name: "Events", Type: "events", Parent: "cal1"},
			{Kind: "event", Ref: "ev1", Calendar: "cal2", Title: "T", Start: "2026-06-12T05:00:00Z", Invitees: []string{"u1"}},
			{Kind: "shortcut", Category: "c1", Title: "Home", To: "e1"},
			{Kind: "shortcut", Category: "c1", Title: "Out", URL: "https://example.com/"},
			{Kind: "permission", Calendar: "cal1", Subject: "u1", SourceRights: []string{"VIEW"}, Restrict: true},
		}
	}
	if m, err := Verify(writeFile(t, lines()), 1<<20); err != nil || m.Counts["calendar"] != 2 || m.Counts["event"] != 1 || m.Counts["shortcut"] != 2 {
		t.Fatalf("good lines: %v %+v", err, m)
	}
	broken := map[string]func([]Line) []Line{
		"calendar without a name":      func(l []Line) []Line { l[3].Name = ""; return l },
		"calendar inside a later one":  func(l []Line) []Line { l[3].Parent = "cal2"; return l },
		"calendar shown in nothing":    func(l []Line) []Line { l[3].ShownIn = []string{"c9"}; return l },
		"event without a calendar":     func(l []Line) []Line { l[5].Calendar = ""; return l },
		"event in an element":          func(l []Line) []Line { l[5].Calendar = "e1"; return l },
		"event without a start":        func(l []Line) []Line { l[5].Start = ""; return l },
		"unknown invitee":              func(l []Line) []Line { l[5].Invitees = []string{"u9"}; return l },
		"shortcut to nothing":          func(l []Line) []Line { l[6].To = ""; return l },
		"shortcut with two targets":    func(l []Line) []Line { l[6].URL = "https://example.com/"; return l },
		"shortcut without a category":  func(l []Line) []Line { l[7].Category = ""; return l },
		"right on two targets":         func(l []Line) []Line { l[8].Category = "c1"; return l },
		"right on an unknown calendar": func(l []Line) []Line { l[8].Calendar = "cal9"; return l },
	}
	for name, change := range broken {
		if _, err := Verify(writeFile(t, change(lines())), 1<<20); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v, want ErrInvalid", name, err)
		}
	}
}

// TestVerifyRevisions: versions stand together, from 1 without gaps; the
// languages of a version share its number; a page is Markdown, never HTML.
func TestVerifyRevisions(t *testing.T) {
	rev := func(el string, n int, lang string) Line {
		return Line{Kind: "revision", Element: el, Number: n, Lang: lang, Title: "T", Body: &Body{Format: FormatMarkdown, Source: "x\n"}}
	}
	head := []Line{
		{Kind: "user", Ref: "u1", Username: "a"},
		{Kind: "category", Ref: "c1", Title: "C"},
		{Kind: "element", Ref: "e1", Category: "c1", Type: "core.html"},
		{Kind: "element", Ref: "e2", Category: "c1", Type: "core.html"},
	}
	html := rev("e1", 1, "")
	html.Body = &Body{Format: "html", Source: "<p>x</p>"}
	for name, c := range map[string]struct {
		revs []Line
		ok   bool
	}{
		"in order":          {[]Line{rev("e1", 1, ""), rev("e1", 2, ""), rev("e2", 1, "")}, true},
		"languages":         {[]Line{rev("e1", 1, "de"), rev("e1", 1, "en"), rev("e1", 2, "de"), rev("e1", 2, "en")}, true},
		"gap":               {[]Line{rev("e1", 1, ""), rev("e1", 3, "")}, false},
		"not from 1":        {[]Line{rev("e1", 2, "")}, false},
		"apart":             {[]Line{rev("e1", 1, ""), rev("e2", 1, ""), rev("e1", 2, "")}, false},
		"a language twice":  {[]Line{rev("e1", 1, "de"), rev("e1", 1, "de")}, false},
		"older after newer": {[]Line{rev("e1", 1, ""), rev("e1", 2, ""), rev("e1", 1, "en")}, false},
		"a page as HTML":    {[]Line{html}, false},
	} {
		t.Run(name, func(t *testing.T) {
			path := writeFile(t, append(append([]Line{}, head...), c.revs...))
			if _, err := Verify(path, 1<<20); (err == nil) != c.ok {
				t.Fatalf("ok %v, got %v", c.ok, err)
			}
		})
	}
}

// TestPageBody: a page from HTML becomes the Markdown the wiki stores, and
// what the wiki would change is named.
func TestPageBody(t *testing.T) {
	b, err := PageBody(`<h2 id="costs-2026">Costs</h2><p>See <strong>this</strong>.</p><p><img src="/a.png" alt="A" width="300"></p>`)
	if err != nil || b.Format != FormatMarkdown || b.Source != "## Costs {#costs-2026}\n\nSee **this**.\n\n![A](/a.png){width=300}\n" {
		t.Fatalf("%+v %v", b, err)
	}
	if b, err := PageBody(`<p style="color:red">red</p>`); err == nil || b == nil {
		t.Fatalf("a loss not named: %+v %v", b, err)
	}
}

// TestCommentBody: comments are small pages, converted as pages are; what
// the wiki would change is named as a loss.
func TestCommentBody(t *testing.T) {
	b, err := CommentBody(`<p>Hi <b>you</b><br>next</p><div data-macro="info" data-params="{}"><p>note</p></div>`)
	if err != nil || b.Format != FormatMarkdown || !strings.HasPrefix(b.Source, "Hi **you**\\\nnext\n\n:::info") {
		t.Fatalf("%+v %v", b, err)
	}
	if b, err := CommentBody(`<p style="color:red">red</p>`); err == nil || b == nil {
		t.Fatalf("a loss not named: %+v %v", b, err)
	}
}
