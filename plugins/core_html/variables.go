package core_html

import (
	"encoding/json"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/content"
	"github.com/mtsonline/enterprisewiki/internal/markdown"
)

// Variables of page templates (content.VariableBody): the places are
// blocks :variable{name=…} (inline) or ::variable{name=…} (a line of its
// own). Values are plain text of a person: every line is escaped, so a
// value never becomes a link, HTML, a block or a directive.

var _ content.VariableBody = (*Type)(nil)

// markdownOf gives the Markdown of a body (stored bodies are Markdown;
// HTML is converted as when saving).
func (t *Type) markdownOf(raw json.RawMessage) (string, error) {
	norm, err := t.Normalize(raw)
	if err != nil {
		return "", err
	}
	b, err := Decode(norm)
	if err != nil {
		return "", err
	}
	return b.Source, nil
}

// VariableNames lists the names of the variable blocks, each once.
func (t *Type) VariableNames(raw json.RawMessage) ([]string, error) {
	src, err := t.markdownOf(raw)
	if err != nil {
		return nil, err
	}
	names := []string{}
	seen := map[string]bool{}
	markdown.ReplaceBlocks(src, func(name string, p map[string]string, _, _ bool) (string, bool) {
		if name == content.VariableBlock && !seen[p["name"]] {
			seen[p["name"]] = true
			names = append(names, p["name"])
		}
		return "", false
	})
	return names, nil
}

// FillVariables puts the values in the places of the variable blocks.
func (t *Type) FillVariables(raw json.RawMessage, value func(name string) (string, bool)) (json.RawMessage, error) {
	src, err := t.markdownOf(raw)
	if err != nil {
		return nil, err
	}
	out := markdown.ReplaceBlocks(src, func(name string, p map[string]string, inline, table bool) (string, bool) {
		if name != content.VariableBlock {
			return "", false
		}
		v, ok := value(p["name"])
		if !ok {
			return "", false
		}
		return variableMarkdown(v, inline, table), true
	})
	return json.Marshal(Body{Format: "markdown", Source: out})
}

// variableMarkdown escapes a value for its place: in a table on one line,
// within a line with hard line breaks, on a line of its own as paragraphs
// (an empty line of the value starts a new one). Leading white space is
// dropped, so that no line becomes code.
func variableMarkdown(v string, inline, table bool) string {
	var paras [][]string
	cur := []string{}
	for _, line := range strings.Split(v, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(cur) > 0 {
				paras = append(paras, cur)
				cur = []string{}
			}
			continue
		}
		cur = append(cur, strings.ReplaceAll(markdown.EscapeText(line), "&", `\&`))
	}
	if len(cur) > 0 {
		paras = append(paras, cur)
	}
	if table {
		var all []string
		for _, p := range paras {
			all = append(all, p...)
		}
		return strings.Join(all, " ")
	}
	joined := make([]string, len(paras))
	for i, p := range paras {
		joined[i] = strings.Join(p, "\\\n")
	}
	if inline {
		return strings.Join(joined, "\\\n")
	}
	return strings.Join(joined, "\n\n")
}
