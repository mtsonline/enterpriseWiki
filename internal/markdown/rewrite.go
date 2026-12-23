package markdown

import (
	"strings"
	"unicode"
)

// Rewrite goes through Markdown as the wiki stores it and lets the caller
// change it outside code: text gets every piece of text (links, HTML and
// the labels of inline blocks included) and returns it changed; params
// gets the name and the parameters of every block and returns its name and
// the new parameters, or nil to keep them as written (a block can become
// another one, a placeholder for example). Fenced code blocks and code
// spans stay exactly as they are, and so does everything the callbacks do
// not change. The full import uses it to put the numbers and addresses of
// the wiki in the place of the addresses of the import file.
func Rewrite(src string, text func(string) string, params func(name string, p map[string]string) (string, map[string]string)) string {
	return rewrite(src, text, params, nil)
}

// Replacer gives the Markdown that takes the place of a block: name and
// parameters of the block, inline for a block within a line (else it
// stands on a line of its own), table for a block in a row of a table
// (where the text must stay on one line). ok false keeps the block.
type Replacer func(name string, p map[string]string, inline, table bool) (md string, ok bool)

// ReplaceBlocks puts Markdown in the place of blocks outside code (the
// variables of a template, for example). A block on a line of its own
// is replaced with its whole line; an empty replacement removes the line.
// The caller escapes what it puts in (EscapeText).
func ReplaceBlocks(src string, replace Replacer) string {
	keep := func(s string) string { return s }
	return rewrite(src, keep, nil, replace)
}

// EscapeText escapes plain text so that Markdown shows it as written:
// no emphasis, links, HTML, blocks or directives come from it.
func EscapeText(s string) string { return escapeText(s) }

func rewrite(src string, text func(string) string, params func(name string, p map[string]string) (string, map[string]string), replace Replacer) string {
	var out strings.Builder
	out.Grow(len(src))
	var fence string // the fence of the open code block ("" outside)
	for len(src) > 0 {
		line := src
		if i := strings.IndexByte(src, '\n'); i >= 0 {
			line = src[:i+1]
		}
		src = src[len(line):]
		trimmed := strings.TrimLeft(line, " \t")
		if fence != "" {
			out.WriteString(line)
			if f := fenceOf(trimmed); f != "" && f[0] == fence[0] && len(f) >= len(fence) && strings.TrimSpace(trimmed[len(f):]) == "" {
				fence = ""
			}
			continue
		}
		if f := fenceOf(trimmed); f != "" {
			fence = f
			out.WriteString(line)
			continue
		}
		out.WriteString(rewriteLine(line, len(line)-len(trimmed), text, params, replace))
	}
	return out.String()
}

// fenceOf is the fence a line (without its indent) opens with: three or
// more backticks or tildes, or "".
func fenceOf(s string) string {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return ""
	}
	n := 0
	for n < len(s) && s[n] == s[0] {
		n++
	}
	if n < 3 {
		return ""
	}
	return s[:n]
}

// rewriteLine rewrites one line outside a code block; indent is the width
// of its leading spaces.
func rewriteLine(line string, indent int, text func(string) string, params func(string, map[string]string) (string, map[string]string), replace Replacer) string {
	var out, pending strings.Builder
	flush := func() {
		if pending.Len() > 0 {
			out.WriteString(text(pending.String()))
			pending.Reset()
		}
	}
	i := 0
	// a block: two or more colons at the start of the line
	if rest := line[indent:]; strings.HasPrefix(rest, "::") {
		colons := 0
		for colons < len(rest) && rest[colons] == ':' {
			colons++
		}
		spaces := len(rest[colons:]) - len(strings.TrimLeft(rest[colons:], " "))
		at := indent + colons + spaces
		if name := nameRe.FindString(line[at:]); name != "" && strings.HasPrefix(line[at+len(name):], "{") {
			if end := attrEnd(line[at+len(name):]); end > 0 && replace != nil && colons == 2 {
				attrs := line[at+len(name) : at+len(name)+end+1]
				if p, valid := ParseAttrs(attrs[1 : len(attrs)-1]); valid {
					if md, ok := replace(name, p, false, false); ok {
						if md == "" {
							return ""
						}
						nl := ""
						if strings.HasSuffix(line, "\n") {
							nl = "\n"
						}
						// further lines keep the indent (in a list item)
						return line[:indent] + strings.ReplaceAll(md, "\n", "\n"+line[:indent]) + nl
					}
				}
			}
			if end := attrEnd(line[at+len(name):]); end > 0 {
				newName, attrs := rewriteAttrs(name, line[at+len(name):at+len(name)+end+1], params)
				out.WriteString(line[:at] + newName + attrs)
				i = at + len(name) + end + 1
			}
		}
	}
	for i < len(line) {
		c := line[i]
		switch {
		case c == '\\' && i+1 < len(line):
			pending.WriteString(line[i : i+2])
			i += 2
		case c == '`':
			// a code span: the same number of backticks closes it
			n := 0
			for i+n < len(line) && line[i+n] == '`' {
				n++
			}
			run := line[i : i+n]
			end := strings.Index(line[i+n:], run)
			for end >= 0 && i+n+end+n < len(line) && line[i+n+end+n] == '`' {
				next := strings.Index(line[i+n+end+n:], run)
				if next < 0 {
					end = -1
					break
				}
				end += n + next
			}
			if end < 0 {
				pending.WriteString(run)
				i += n
				continue
			}
			flush()
			out.WriteString(line[i : i+n+end+n])
			i += n + end + n
		case c == ':' && inlineStart(line, i):
			if j, label, attrs, name, ok := inlineDirective(line, i); ok {
				flush()
				if replace != nil && attrs != "" {
					if p, valid := ParseAttrs(attrs[1 : len(attrs)-1]); valid {
						if md, done := replace(name, p, true, strings.HasPrefix(strings.TrimSpace(line), "|")); done {
							out.WriteString(md)
							i = j
							continue
						}
					}
				}
				newName := name
				if attrs != "" {
					newName, attrs = rewriteAttrs(name, attrs, params)
				}
				out.WriteString(":" + newName)
				if label != "" {
					out.WriteString("[" + text(label[1:len(label)-1]) + "]")
				}
				out.WriteString(attrs)
				i = j
				continue
			}
			pending.WriteByte(c)
			i++
		default:
			pending.WriteByte(c)
			i++
		}
	}
	flush()
	return out.String()
}

// inlineStart reports whether an inline block may begin at line[i] (not
// inside a word, a time or an address: the rule of the inline parser).
func inlineStart(line string, i int) bool {
	if i == 0 {
		return true
	}
	prev := []rune(line[:i])
	p := prev[len(prev)-1]
	return !(p == '_' || p == ':' || p == '/' || unicode.IsLetter(p) || unicode.IsDigit(p))
}

// inlineDirective reads ":name[label]{attrs}" at line[i]; j is where it
// ends, label and attrs keep their brackets and braces ("" when missing).
func inlineDirective(line string, i int) (j int, label, attrs, name string, ok bool) {
	s := line[i+1:]
	name = nameRe.FindString(s)
	if name == "" {
		return 0, "", "", "", false
	}
	s = s[len(name):]
	j = i + 1 + len(name)
	if strings.HasPrefix(s, "[") {
		depth, end := 0, -1
		for k := 0; k < len(s) && end < 0; k++ {
			switch s[k] {
			case '\\':
				k++
			case '[':
				depth++
			case ']':
				depth--
				if depth == 0 {
					end = k
				}
			}
		}
		if end < 0 {
			return 0, "", "", "", false
		}
		label = s[:end+1]
		s = s[end+1:]
		j += end + 1
	}
	if strings.HasPrefix(s, "{") {
		end := attrEnd(s)
		if end < 0 {
			return 0, "", "", "", false
		}
		if _, valid := ParseAttrs(s[1:end]); !valid {
			return 0, "", "", "", false
		}
		attrs = s[:end+1]
		j += end + 1
	} else if label == "" {
		return 0, "", "", "", false // ":word" alone is text
	}
	return j, label, attrs, name, true
}

// rewriteAttrs lets params change the name and the attributes "{...}" of
// a block; they are written anew only when they changed.
func rewriteAttrs(name, attrs string, params func(string, map[string]string) (string, map[string]string)) (string, string) {
	p, ok := ParseAttrs(attrs[1 : len(attrs)-1])
	if !ok || params == nil {
		return name, attrs
	}
	newName, changed := params(name, p)
	if changed == nil {
		return name, attrs
	}
	if nameRe.FindString(newName) != newName || newName == "" {
		newName = name
	}
	if len(changed) == 0 {
		return newName, "{}"
	}
	return newName, FormatAttrs(changed)
}
