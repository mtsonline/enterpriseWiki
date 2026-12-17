package importfile

import "regexp"

// secretName matches the names of settings that hold a key, a password or
// the address of a service to call. Apps and plugins of the source systems
// store such values in the settings of macros, blocks, shortcodes and
// widgets.
var secretName = regexp.MustCompile(`(?i)passw|secret|token|api[_-]?key|access[_-]?key|private[_-]?key|site[_-]?key|licen[cs]e|webhook|credential|oauth|authorization`)

// WithoutSecrets returns the settings of a block without the ones whose
// name says they hold a secret, at any depth, and calls dropped for each.
//
// Security: the settings travel inside the page, where everybody who may
// read the page can see them; in the source only editors saw them. The
// names of what was left out are not kept either. The rule goes by the
// name of a setting, not by its value: a key under a plain name stays.
func WithoutSecrets(v any, dropped func()) any {
	return withoutSecrets(v, dropped, 0)
}

func withoutSecrets(v any, dropped func(), depth int) any {
	if depth > 20 {
		return nil
	}
	switch m := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(m))
		for k, x := range m {
			if secretName.MatchString(k) {
				dropped()
				continue
			}
			out[k] = withoutSecrets(x, dropped, depth+1)
		}
		return out
	case map[string]string:
		out := make(map[string]string, len(m))
		for k, x := range m {
			if secretName.MatchString(k) {
				dropped()
				continue
			}
			out[k] = x
		}
		return out
	case []any:
		out := make([]any, len(m))
		for i, x := range m {
			out[i] = withoutSecrets(x, dropped, depth+1)
		}
		return out
	}
	return v
}
