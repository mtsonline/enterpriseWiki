package pluginrunner

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// Own users of plugins (decision of the project owner, 23.12.2026;
// plan-plugin-eigener-benutzer-technik.md): with a range of user ids
// (--uid-range), the runner starts every plugin as a user of its own, so
// one plugin cannot reach another's files even if its sandbox (Landlock)
// were broken. The runner gives each plugin the lowest free id of the
// range at its first start and keeps the mapping in a file of its own
// (--uid-state, written whole and replaced at once), so a plugin keeps its
// id across restarts and no id is ever given twice. The group id is the
// same number; a plugin has no other groups. Switching users needs the
// capabilities CAP_SETUID and CAP_SETGID, which only the runner has (its
// systemd unit or container); the plugin keeps none.

// UIDRange is a range of user ids for plugins, both ends included.
type UIDRange struct{ First, Last int }

// minPluginUID keeps plugins away from the ids of the system and of
// people (Linux gives people ids from 1000; a range below this is
// refused).
const minPluginUID = 100000

// maxRangeSize bounds a range (the mapping is read whole).
const maxRangeSize = 1 << 20

// ParseUIDRange reads "FIRST-LAST".
func ParseUIDRange(s string) (UIDRange, error) {
	a, b, ok := strings.Cut(strings.TrimSpace(s), "-")
	first, err1 := strconv.Atoi(a)
	last, err2 := strconv.Atoi(b)
	switch {
	case !ok || err1 != nil || err2 != nil:
		return UIDRange{}, errors.New("a range of user ids is FIRST-LAST, for example 200000-265535")
	case first < minPluginUID || last < first:
		return UIDRange{}, fmt.Errorf("a range of user ids starts at %d or above and ends at or after its start", minPluginUID)
	case last-first+1 > maxRangeSize || last > 1<<31-2:
		return UIDRange{}, fmt.Errorf("a range of user ids holds at most %d ids", maxRangeSize)
	}
	return UIDRange{First: first, Last: last}, nil
}

// Contains reports whether uid lies in the range.
func (r UIDRange) Contains(uid int) bool { return uid >= r.First && uid <= r.Last }

// uidMap is the runner's mapping of plugins to their user ids.
type uidMap struct {
	mu    sync.Mutex
	path  string
	rng   UIDRange
	byID  map[string]int
	taken map[int]bool
}

// loadUIDs reads the mapping (a missing file: none yet). An entry outside
// the range or an id given twice refuses the start: the file was changed
// by someone else, or the range was narrowed.
func loadUIDs(path string, rng UIDRange) (*uidMap, error) {
	m := &uidMap{path: path, rng: rng, byID: map[string]int{}, taken: map[int]bool{}}
	raw, err := os.ReadFile(path) // #nosec G304 -- the runner's own state file, named by its operator
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	var stored map[string]int
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	for id, uid := range stored {
		switch {
		case !pluginID.MatchString(id):
			return nil, fmt.Errorf("%s: %q is no plugin id", path, id)
		case !rng.Contains(uid):
			return nil, fmt.Errorf("%s: the user id %d of %s is outside the range %d-%d", path, uid, id, rng.First, rng.Last)
		case m.taken[uid]:
			return nil, fmt.Errorf("%s: the user id %d is given twice", path, uid)
		}
		m.byID[id], m.taken[uid] = uid, true
	}
	return m, nil
}

// uidOf returns the user id of plugin id, giving it the lowest free one of
// the range at its first start (kept before it is returned).
func (m *uidMap) uidOf(id string) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if uid, ok := m.byID[id]; ok {
		return uid, nil
	}
	for uid := m.rng.First; uid <= m.rng.Last; uid++ {
		if m.taken[uid] {
			continue
		}
		m.byID[id], m.taken[uid] = uid, true
		if err := m.save(); err != nil {
			delete(m.byID, id)
			delete(m.taken, uid)
			return 0, err
		}
		return uid, nil
	}
	return 0, fmt.Errorf("every user id of the range %d-%d is given", m.rng.First, m.rng.Last)
}

// save writes the mapping to a new file and puts it in place at once
// (0600): a crash leaves the old file or the new one, never half of one.
func (m *uidMap) save() error {
	raw, err := json.MarshalIndent(m.byID, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.path), ".uids-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(raw, '\n')); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.path)
}
