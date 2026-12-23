package htmltidy

import (
	"regexp"
	"strings"

	"golang.org/x/net/html"
)

// The surroundings of a change. The check of the wiki shows 80 characters
// around the first difference; ChangeKind keeps the markup of that piece.
// Often the cause lies further out: in what the place is nested in, or in
// what stands a few elements before it. ChangeContext finds the place in
// the page and names the elements around it in a wider frame, again
// without any text.

// ContextPrefix starts the losses that name the surroundings of a change.
const ContextPrefix = "surroundings of a change (markup only, no content): "

const (
	// contextTags is how many tags before and after the place are named.
	contextTags = 24
	// maxContext limits the length of one description.
	maxContext = 900
	// maxContexts limits the different descriptions in one import file.
	maxContexts = 60
	// maxGap is how many tags the check may have left out between two
	// tags of its piece.
	maxGap = 4
)

// tagOf is one tag of a page: its name ("/ul" for an end tag) and how it
// is written in a description.
type tagOf struct {
	name, text string
}

// contextValues are attributes whose value says how the wiki reads an
// element; it is written when it is one plain word.
var contextValues = words(`data-type data-checked data-macro start`)

// contextWord is one plain word as the value of such an attribute.
var contextWord = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,40}$`)

// skipped are elements the check of the wiki writes differently from the
// page (a line break with an end tag, the box of a task); they are left
// out when the place is searched.
var skipped = words(`br /br input /input x /x`)

// tagsOf lists the tags of a page.
func tagsOf(page string) []tagOf {
	var out []tagOf
	z := html.NewTokenizer(strings.NewReader(page))
	for {
		tt := z.Next()
		if tt == html.ErrorToken {
			return out
		}
		if tt != html.StartTagToken && tt != html.EndTagToken && tt != html.SelfClosingTagToken {
			continue
		}
		tok := z.Token()
		name := strings.ToLower(tok.Data)
		if !changeElements[name] {
			name = "x"
		}
		if tt == html.EndTagToken {
			out = append(out, tagOf{"/" + name, "</" + name + ">"})
			continue
		}
		text := "<" + name
		for _, a := range tok.Attr {
			attr := strings.ToLower(a.Key)
			if !changeAttributes[attr] {
				attr = "attr"
			}
			text += " " + attr
			if contextValues[attr] && contextWord.MatchString(a.Val) {
				text += "=" + a.Val
			}
		}
		out = append(out, tagOf{name, text + ">"})
	}
}

// windowNames returns the names of the complete tags in the piece the
// check shows, without the elements it writes differently.
func windowNames(piece string) []string {
	var names []string
	for _, part := range strings.Split(markupOnly(piece), "<")[1:] {
		if strings.Contains(part, "(cut)") || !strings.Contains(part, ">") {
			continue
		}
		name := strings.Fields(strings.SplitN(part, ">", 2)[0] + " ")
		if len(name) == 0 || skipped[name[0]] {
			continue
		}
		names = append(names, name[0])
	}
	return names
}

// ChangeContext describes the surroundings of the change err names in
// page: the elements the place is nested in and the tags before and
// after it. It returns "" when the place cannot be found.
func ChangeContext(page string, err error) string {
	if err == nil {
		return ""
	}
	m := changeMessage.FindStringSubmatch(err.Error())
	if m == nil {
		return ""
	}
	before, uerr := strconvUnquote(m[2])
	if uerr != nil {
		return ""
	}
	want := windowNames(before)
	if len(want) < 3 {
		return "" // too little to find the place
	}
	tags := tagsOf(page)
	// the tags of the page without the skipped ones, with their places
	var names []string
	var at []int
	for i, t := range tags {
		if !skipped[t.name] {
			names = append(names, t.name)
			at = append(at, i)
		}
	}
	// The check of the wiki leaves out what changes nothing for a reader
	// (an empty paragraph, a container without attributes), so the tags of
	// the piece need not follow each other directly in the page: up to
	// maxGap other tags may stand between two of them. Exact places come
	// first.
	found, count := -1, 0
	for _, gap := range []int{0, maxGap} {
		for i := 0; i < len(names) && found < 0 || i < len(names) && gap == 0; i++ {
			if names[i] != want[0] {
				continue
			}
			k, ok := i, true
			for j := 1; j < len(want) && ok; j++ {
				ok = false
				for step := 1; step <= gap+1 && k+step < len(names); step++ {
					if names[k+step] == want[j] {
						k, ok = k+step, true
						break
					}
				}
			}
			if ok {
				if found < 0 {
					found = at[i]
				}
				count++
			}
		}
		if found >= 0 {
			break
		}
	}
	if found < 0 {
		return ""
	}
	// what the place is nested in
	var open []string
	for _, t := range tags[:found] {
		switch {
		case strings.HasPrefix(t.name, "/"):
			for k := len(open) - 1; k >= 0; k-- {
				if open[k] == t.name[1:] {
					open = open[:k]
					break
				}
			}
		case t.name != "br" && t.name != "hr" && t.name != "img" && t.name != "input" && t.name != "col":
			open = append(open, t.name)
		}
	}
	if len(open) > 12 {
		open = append([]string{"…"}, open[len(open)-12:]...)
	}
	var b strings.Builder
	b.WriteString("inside " + strings.Join(open, ">") + " | ")
	from, to := max(0, found-contextTags), min(len(tags), found+len(want)+contextTags)
	for i := from; i < to; i++ {
		if i == found {
			b.WriteString(" [place] ")
		}
		b.WriteString(tags[i].text)
	}
	if count > 1 {
		b.WriteString(" | first of several places with this form")
	}
	s := b.String()
	if len(s) > maxContext {
		s = s[:maxContext]
	}
	return s
}

// CountContext counts the surroundings of a change among the losses of
// an import file, for the kinds of change that are not explained yet:
// those of the conversion to Markdown.
func CountContext(losses map[string]int, page string, err error) {
	if err == nil || !strings.Contains(err.Error(), "Markdown") {
		return
	}
	ctx := ChangeContext(page, err)
	if ctx == "" {
		return
	}
	key := ContextPrefix + ctx
	if _, known := losses[key]; !known {
		n := 0
		for k := range losses {
			if strings.HasPrefix(k, ContextPrefix) {
				n++
			}
		}
		if n >= maxContexts {
			return
		}
	}
	losses[key]++
}
