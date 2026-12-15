package content

import (
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// attrNameRe is a name of a block attribute as the editor writes it.
var attrNameRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// MacroMarkdown writes a block as the editor writes it in Markdown
// (formatAttrs in web/src/editor/attrs.ts): "::name{attrs}" for a block,
// ":::name{attrs}" with its body for one that wraps content, and
// ":name[text]{attrs}" in a line for an inline block (the parameter text
// is its label). Attributes are sorted; a value with a space, a quote, a
// brace or a backslash is quoted.
func MacroMarkdown(name string, params map[string]string, body string, hasBody, inline bool) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		if attrNameRe.MatchString(k) && !(inline && k == "text") {
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	attrs := ""
	if len(keys) > 0 {
		parts := make([]string, len(keys))
		for i, k := range keys {
			v := params[k]
			if v != "" && !strings.ContainsAny(v, " \t\r\n\"}\\") {
				parts[i] = k + "=" + v
				continue
			}
			v = strings.ReplaceAll(strings.ReplaceAll(v, `\`, `\\`), `"`, `\"`)
			parts[i] = k + `="` + strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(v) + `"`
		}
		attrs = "{" + strings.Join(parts, " ") + "}"
	}
	switch {
	case inline:
		label := strings.NewReplacer("[", "", "]", "", "\n", " ").Replace(params["text"])
		return ":" + name + "[" + label + "]" + attrs
	case hasBody:
		return ":::" + name + attrs + "\n" + strings.TrimRight(body, "\n") + "\n:::\n"
	}
	return "::" + name + attrs + "\n"
}

var (
	errUnknownParam = errors.New("unknown parameter")
	errParamValue   = errors.New("parameter value does not fit its type")
	errParamMissing = errors.New("required parameter missing")
)

// CheckMacroParams checks values for the parameters of a block as the
// dialog of the editor would write them: only known parameters, required
// ones present, choices from the options, and the form of numbers, dates,
// times and yes/no. Text, addresses and controls of plugins are checked
// when the page is saved and shown, like typed text.
func CheckMacroParams(params []MacroParam, values map[string]string) error {
	for k, v := range values {
		i := slices.IndexFunc(params, func(p MacroParam) bool { return p.Name == k })
		if i < 0 {
			return errUnknownParam
		}
		if !paramValueFits(params[i], v) {
			return errParamValue
		}
	}
	for _, p := range params {
		if p.Required && values[p.Name] == "" {
			return errParamMissing
		}
	}
	return nil
}

func paramValueFits(p MacroParam, v string) bool {
	if v == "" {
		return true
	}
	switch p.Type {
	case "select":
		return len(p.Options) == 0 || slices.Contains(p.Options, v)
	case "bool":
		return v == "true" || v == "false"
	case "number":
		_, err := strconv.ParseFloat(v, 64)
		return err == nil
	case "date":
		_, err := time.Parse("2006-01-02", v)
		return err == nil
	case "time":
		_, err := time.Parse("15:04", v)
		return err == nil
	}
	return true
}
