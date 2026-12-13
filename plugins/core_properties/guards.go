package core_properties

import (
	"bytes"
	"context"
	"encoding/json"
	"sync"
)

// ValueGuard checks a change of a defined property by the caller: a rule
// of another plugin, e.g. that only those with the right "assign" of a
// task list give tasks to other people. old is nil for a new value, new is
// nil when the value is removed; elementID is 0 for a new element. It runs
// for every way of changing properties (the editor, PUT /elements/{id},
// the API and the CLI), before anything is stored.
type ValueGuard func(ctx context.Context, elementID, categoryID int64, old, new json.RawMessage) error

var (
	guardsMu sync.RWMutex
	guards   = map[string]ValueGuard{}
)

// RegisterValueGuard sets the guard of the property key (one per key; a
// plugin registers it in its Setup, again for every site).
func RegisterValueGuard(key string, g ValueGuard) {
	guardsMu.Lock()
	defer guardsMu.Unlock()
	guards[key] = g
}

func valueGuard(key string) ValueGuard {
	guardsMu.RLock()
	defer guardsMu.RUnlock()
	return guards[key]
}

// guardValue runs the guard of key k (if any) when its value changes from
// the stored one (existing) to tv (nil: removed).
func guardValue(ctx context.Context, k string, elementID, categoryID int64, existing map[string]Value, tv *Typed) error {
	g := valueGuard(k)
	if g == nil {
		return nil
	}
	var oldRaw, newRaw json.RawMessage
	if e, had := existing[k]; had {
		oldRaw = e.Value
	}
	if tv != nil {
		newRaw = tv.Raw
	}
	if jsonEqual(oldRaw, newRaw) {
		return nil
	}
	return g(ctx, elementID, categoryID, oldRaw, newRaw)
}

// jsonEqual compares two stored values (compact JSON).
func jsonEqual(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	var ca, cb bytes.Buffer
	if json.Compact(&ca, a) != nil || json.Compact(&cb, b) != nil {
		return bytes.Equal(a, b)
	}
	return bytes.Equal(ca.Bytes(), cb.Bytes())
}
