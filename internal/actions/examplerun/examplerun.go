// Package examplerun holds what running the examples of the action
// register needs everywhere: filling in the placeholders an example may
// use and comparing an answer with what the example expects. The test of
// the core (internal/server, TestActionExamples) builds on it, and so will
// the check of SDK plugins before they are installed (plan P5e), so that an
// example means the same in both. What only the core's tests know (test
// systems, passkeys, certificates of a test authority) stays with them.
package examplerun

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var (
	givenRe     = regexp.MustCompile(`\$\{given\.([^#}]+#[^.}]+)\.([^}]+)\}`)
	daysAheadRe = regexp.MustCompile(`\$\{days_ahead:([0-9]{1,3})\}`)
)

// RawSuffix marks, in the values of the given examples, the whole answer of
// a reference ("${given.REF.$raw}").
const RawSuffix = "\x00raw"

// Field returns the value at path ("a.b.0"; a negative index counts from
// the end of a list) in v, a decoded JSON answer; nil when there is none.
// An index outside a list is an error.
func Field(v any, path string) (any, error) {
	if path == "" {
		return v, nil
	}
	for _, f := range strings.Split(path, ".") {
		switch x := v.(type) {
		case map[string]any:
			v = x[f]
		case []any:
			i, err := strconv.Atoi(f)
			if err == nil && i < 0 {
				i += len(x)
			}
			if err != nil || i < 0 || i >= len(x) {
				return nil, fmt.Errorf("no element %s", f)
			}
			v = x[i]
		default:
			v = nil
		}
	}
	return v, nil
}

// FillGiven replaces "${given.REF.PATH}" with the value at PATH in the
// answer of the given example REF (in vars): numbers as integers, texts as
// they are, lists and objects as JSON; "${given.REF.$raw}" is the whole
// answer as it came.
func FillGiven(s string, vars map[string]any) (string, error) {
	var first error
	out := givenRe.ReplaceAllStringFunc(s, func(m string) string {
		p := givenRe.FindStringSubmatch(m)
		res, ok := vars[p[1]]
		if !ok {
			first = errors.Join(first, fmt.Errorf("%s: %s is not given", m, p[1]))
			return m
		}
		if p[2] == "$raw" {
			raw, _ := vars[p[1]+RawSuffix].(string)
			return raw
		}
		v, err := Field(res, p[2])
		if err != nil {
			first = errors.Join(first, fmt.Errorf("%s: %w in %v", m, err, res))
			return m
		}
		switch x := v.(type) {
		case nil:
			first = errors.Join(first, fmt.Errorf("%s: no such field in %v", m, res))
			return m
		case float64:
			return fmt.Sprint(int64(x))
		case string:
			return x
		case []any, map[string]any: // a list or object as JSON (outside quotes)
			b, err := json.Marshal(x)
			if err != nil {
				first = errors.Join(first, err)
				return m
			}
			return string(b)
		}
		return fmt.Sprint(v)
	})
	return out, first
}

// FillDaysAhead replaces "${days_ahead:N}" with 16:00 UTC N days after
// now (RFC 3339), for values that must lie in the future.
func FillDaysAhead(s string, now time.Time) string {
	return daysAheadRe.ReplaceAllStringFunc(s, func(m string) string {
		n, _ := strconv.Atoi(daysAheadRe.FindStringSubmatch(m)[1])
		d := now.UTC().AddDate(0, 0, n)
		return time.Date(d.Year(), d.Month(), d.Day(), 16, 0, 0, 0, time.UTC).Format(time.RFC3339)
	})
}

// FillUnique replaces every "${unique}" with a value no other example of
// the run gets ("x" and the next number of seq), and "${unique_lang}" with
// an ISO 639-2 code for local use (qaa–qtz).
func FillUnique(s string, seq *atomic.Int64) string {
	for strings.Contains(s, "${unique_lang}") {
		n := seq.Add(1) % (20 * 26)
		s = strings.Replace(s, "${unique_lang}", string([]byte{'q', byte('a' + n/26), byte('a' + n%26)}), 1)
	}
	for strings.Contains(s, "${unique}") {
		s = strings.Replace(s, "${unique}", fmt.Sprintf("x%d", seq.Add(1)), 1)
	}
	return s
}

// Subset reports whether got contains want: every field of a wanted
// object with a matching value, every wanted list item somewhere in the
// list, other values equal.
func Subset(want, got any) bool {
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			return false
		}
		for k, v := range w {
			if !Subset(v, g[k]) {
				return false
			}
		}
		return true
	case []any:
		g, ok := got.([]any)
		if !ok {
			return false
		}
		for _, x := range w {
			found := false
			for _, y := range g {
				if Subset(x, y) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(want, got)
}
