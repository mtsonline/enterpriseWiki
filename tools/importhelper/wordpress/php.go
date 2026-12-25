package wordpress

import (
	"strconv"
	"strings"
)

// Limits for a value in the notation the old site stores settings in.
const (
	maxPHPBytes = 200_000
	maxPHPDepth = 12
	maxPHPItems = 5000
)

// phpValue reads a value in the notation of serialize() of the old site:
// text, numbers, truth values, nothing, and lists (as map[string]any, the
// keys as text). Objects are not read: a stored object names a class of
// the old site and means nothing here. ok is false for anything that is
// not such a value in full; nothing is ever executed.
func phpValue(s string) (v any, ok bool) {
	if len(s) > maxPHPBytes {
		return nil, false
	}
	p := &phpReader{s: s}
	v, ok = p.value(0)
	return v, ok && p.i == len(p.s)
}

type phpReader struct {
	s     string
	i     int
	items int
}

// until returns the text up to the next c and steps over it.
func (p *phpReader) until(c byte) (string, bool) {
	j := strings.IndexByte(p.s[p.i:], c)
	if j < 0 {
		return "", false
	}
	out := p.s[p.i : p.i+j]
	p.i += j + 1
	return out, true
}

func (p *phpReader) value(depth int) (any, bool) {
	if depth > maxPHPDepth || p.i+1 >= len(p.s) {
		return nil, false
	}
	p.items++
	if p.items > maxPHPItems {
		return nil, false
	}
	kind := p.s[p.i]
	if kind == 'N' {
		if p.s[p.i+1] != ';' {
			return nil, false
		}
		p.i += 2
		return nil, true
	}
	if p.s[p.i+1] != ':' {
		return nil, false
	}
	p.i += 2
	switch kind {
	case 'i', 'd', 'b':
		raw, ok := p.until(';')
		if !ok {
			return nil, false
		}
		if kind == 'b' {
			return raw == "1", raw == "0" || raw == "1"
		}
		if kind == 'i' {
			n, err := strconv.ParseInt(raw, 10, 64)
			return n, err == nil
		}
		f, err := strconv.ParseFloat(raw, 64)
		return f, err == nil
	case 's':
		raw, ok := p.until(':')
		n, err := strconv.Atoi(raw)
		// the length counts bytes; the text stands between quotes
		if !ok || err != nil || n < 0 || n > len(p.s) || p.i+n+2 >= len(p.s) {
			return nil, false
		}
		if p.s[p.i] != '"' || p.s[p.i+1+n] != '"' || p.s[p.i+n+2] != ';' {
			return nil, false
		}
		out := p.s[p.i+1 : p.i+1+n]
		p.i += n + 3
		return out, true
	case 'a':
		raw, ok := p.until(':')
		n, err := strconv.Atoi(raw)
		if !ok || err != nil || n < 0 || n > maxPHPItems || p.i >= len(p.s) || p.s[p.i] != '{' {
			return nil, false
		}
		p.i++
		out := make(map[string]any, n)
		for k := 0; k < n; k++ {
			key, ok := p.value(depth + 1)
			if !ok {
				return nil, false
			}
			val, ok := p.value(depth + 1)
			if !ok {
				return nil, false
			}
			switch name := key.(type) {
			case string:
				out[name] = val
			case int64:
				out[strconv.FormatInt(name, 10)] = val
			default:
				return nil, false
			}
		}
		if p.i >= len(p.s) || p.s[p.i] != '}' {
			return nil, false
		}
		p.i++
		return out, true
	}
	return nil, false
}

// phpList returns the values of a list in the order of its keys 0, 1, 2 …
func phpList(v any) []any {
	m, _ := v.(map[string]any)
	out := make([]any, 0, len(m))
	for i := 0; i < len(m); i++ {
		x, ok := m[strconv.Itoa(i)]
		if !ok {
			return nil // not a plain list
		}
		out = append(out, x)
	}
	return out
}

// phpText returns a text or a whole number as text.
func phpText(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case int64:
		return strconv.FormatInt(x, 10)
	}
	return ""
}

// phpAt follows the names into nested lists.
func phpAt(v any, names ...string) any {
	for _, n := range names {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[n]
	}
	return v
}
