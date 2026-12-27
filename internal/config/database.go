package config

// Settings in the database (decision of the project owner, 05.12.2026):
// everything that can be changed in the interface lives in the database,
// one document per scope (the instance, each site), alone or in a cluster.
// config.yaml always counts: it holds the start (database, listener, paths,
// references to secrets) and, optionally, fixed values – a setting written
// there wins and cannot be changed in the interface ("set by the file").
// The order of the layers is: defaults, the document of the instance, the
// document of a site, the file of the instance, the file of the site.
//
// Without a database (setting up, the command line on the server before
// the database is reached) the store writes the file as before.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// Backend keeps the document of one scope in the database.
type Backend interface {
	// Load returns the document and its version (0: none yet).
	Load(ctx context.Context) (map[string]any, int64, error)
	// Save writes doc if the stored version is still version and returns
	// the new one; ErrConflict when somebody else saved in between.
	Save(ctx context.Context, doc map[string]any, version int64) (int64, error)
	// Version is the stored version (to notice changes of other nodes).
	Version(ctx context.Context) (int64, error)
}

// ErrConflict: the settings were changed elsewhere in between.
var ErrConflict = apperr.Conflict("the settings were changed at the same time; please load them again")

// FileOnly are the settings that live in config.yaml only: what the wiki
// needs before it reaches the database, and the protection of secrets.
// The switches that open the wiki to dangers (shell and HTTP macros,
// internal addresses for feeds and webhooks) are set only there as well:
// an administrator account alone must not switch them on.
var FileOnly = []string{"mode", "cluster", "database", "secrets", "server.listen", "server.trusted_proxies", "server.client_ip_header", "storage.path", "import.dir",
	"plugins.macros", "plugins.sdk_dev", "plugins.sdk_unsigned", "plugins.sandbox", "plugins.runner", "feeds.allow_private", "webhooks.allow_private"}

// errLocked: a setting is fixed in config.yaml (or lives only there) and
// cannot be changed in the interface.
func errLocked(path string) error {
	return apperr.BadRequest("the setting %s is set in config.yaml and cannot be changed here", path)
}

// covers reports whether the setting key is path or lies inside it.
func covers(path, key string) bool {
	return key == path || strings.HasPrefix(key, path+".")
}

func isFileOnly(key string) bool {
	return slices.ContainsFunc(FileOnly, func(p string) bool { return covers(p, key) })
}

// A setting is addressed by the keys from the top of a document down to
// it. The keys are kept apart, not joined by dots: the ids of plugins
// contain dots (plugin_settings → auth.oidc → client_id).

// dotted is the name of a setting as shown and as locked paths are kept.
func dotted(path []string) string { return strings.Join(path, ".") }

// leafPaths lists the paths of the values in m (maps are followed, a list
// is one value).
func leafPaths(m map[string]any) [][]string {
	var out [][]string
	var walk func(m map[string]any, prefix []string)
	walk = func(m map[string]any, prefix []string) {
		for k, v := range m {
			p := append(slices.Clip(prefix), k)
			if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
				walk(sub, p)
				continue
			}
			out = append(out, p)
		}
	}
	walk(m, nil)
	return out
}

// changedPaths lists the paths whose values differ between two documents.
func changedPaths(a, b map[string]any) [][]string {
	var out [][]string
	seen := map[string]bool{}
	for _, p := range append(leafPaths(a), leafPaths(b)...) {
		k := strings.Join(p, "\x00")
		if seen[k] {
			continue
		}
		seen[k] = true
		va, oka := getPath(a, p)
		vb, okb := getPath(b, p)
		if oka != okb || !reflect.DeepEqual(va, vb) {
			out = append(out, p)
		}
	}
	return out
}

// deletePath removes the value at the path (and parents left empty).
func deletePath(m map[string]any, path []string) {
	if len(path) == 1 {
		delete(m, path[0])
		return
	}
	if sub, ok := m[path[0]].(map[string]any); ok {
		deletePath(sub, path[1:])
		if len(sub) == 0 {
			delete(m, path[0])
		}
	}
}

// DeepCopy copies a document (maps and lists).
func DeepCopy(v any) any { return deepCopy(v) }

// deepCopy copies a document (maps and lists).
func deepCopy(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, w := range x {
			out[k] = deepCopy(w)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, w := range x {
			out[i] = deepCopy(w)
		}
		return out
	}
	return v
}

// normalize turns the numbers of a JSON document into int64 where they are
// whole (YAML then reads them into integer fields).
func normalize(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, w := range x {
			x[k] = normalize(w)
		}
	case []any:
		for i, w := range x {
			x[i] = normalize(w)
		}
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	}
	return v
}

// DecodeDocument reads a stored document (JSON) with exact numbers.
func DecodeDocument(b []byte) (map[string]any, error) {
	doc := map[string]any{}
	if len(b) == 0 {
		return doc, nil
	}
	d := json.NewDecoder(strings.NewReader(string(b)))
	d.UseNumber()
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	normalize(doc)
	return doc, nil
}

// AttachDB moves the settings of the store (and, for the instance, of
// every site opened from it later) into the database: they are read from
// there on top of the defaults, config.yaml stays on top of them.
func (s *Store) AttachDB(ctx context.Context, b Backend) error {
	doc, version, err := b.Load(ctx)
	if err != nil {
		return err
	}
	dropUnsafe(doc)
	s.mu.Lock()
	s.backend, s.dbDoc, s.dbVersion = b, doc, version
	s.mu.Unlock()
	return s.Reload()
}

// Locked lists the settings fixed by a file (dotted paths): config.yaml,
// and for a site also its own file. Empty without a database (then the
// file is the only source and everything is changed there).
func (s *Store) Locked() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.backend == nil {
		return nil
	}
	return slices.Clone(s.locked)
}

// IsLocked reports whether the dotted setting key is fixed by a file or
// lives only there.
func (s *Store) IsLocked(key string) bool {
	if isFileOnly(key) {
		return true
	}
	return slices.ContainsFunc(s.Locked(), func(p string) bool { return covers(p, key) })
}

// fileLayer reads the file of the store as a document ({} when it does not
// exist); site files lose the settings of the instance.
func (s *Store) fileLayer() (map[string]any, time.Time, error) {
	if s.base != nil {
		return s.readOverlay()
	}
	return readDocument(s.path)
}

// lockedPaths are the settings a file fixes for the store: those that live
// only in config.yaml, and the values of its own file (config.yaml for the
// instance, the file of the site for a site: for a site, config.yaml is the
// default it may differ from).
func (s *Store) lockedPaths() ([][]string, error) {
	var out [][]string
	for _, p := range FileOnly {
		out = append(out, strings.Split(p, "."))
	}
	file, _, err := s.fileLayer()
	if err != nil {
		return nil, err
	}
	return append(out, leafPaths(file)...), nil
}

// CopyFixed puts into to the values the files fix (and those that live
// only in config.yaml) as they are in from: a change that sets many values
// at once (a reset of a site) leaves them as they are.
func (s *Store) CopyFixed(from, to *Config) error {
	fm, err := toMap(from)
	if err != nil {
		return err
	}
	tm, err := toMap(to)
	if err != nil {
		return err
	}
	locked, err := s.lockedPaths()
	if err != nil {
		return err
	}
	for _, p := range locked {
		if v, ok := getPath(fm, p); ok {
			setPath(tm, p, deepCopy(v))
		} else {
			deletePath(tm, p)
		}
	}
	n, err := fromMap(tm)
	if err != nil {
		return err
	}
	*to = *n
	return nil
}

// saveDB writes the settings c of the store to its document: what differs
// from the layers below, without what a file fixes. It refuses a change of
// a setting fixed by a file.
func (s *Store) saveDB(before, c *Config) error {
	bm, err := toMap(before)
	if err != nil {
		return err
	}
	cm, err := toMap(c)
	if err != nil {
		return err
	}
	locked, err := s.lockedPaths()
	if err != nil {
		return err
	}
	for _, p := range locked {
		vb, okb := getPath(bm, p)
		vc, okc := getPath(cm, p)
		if okb != okc || !reflect.DeepEqual(vb, vc) {
			return errLocked(dotted(p))
		}
	}
	below, err := s.belowDB()
	if err != nil {
		return err
	}
	doc := diff(cm, below)
	if s.base != nil {
		stripInstanceOnly(doc, "")
	}
	for _, p := range leafPaths(doc) {
		if s.IsLocked(dotted(p)) {
			deletePath(doc, p)
		}
	}
	s.mu.RLock()
	b, version := s.backend, s.dbVersion
	s.mu.RUnlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	nv, err := b.Save(ctx, doc, version)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.dbDoc, s.dbVersion = doc, nv
	s.mu.Unlock()
	return nil
}

// belowDB is what the document of the store is compared with: the
// defaults for the instance; for a site the settings of the instance (the
// defaults, its document and config.yaml), which lie below the document of
// the site.
func (s *Store) belowDB() (map[string]any, error) {
	m, err := toMap(Defaults())
	if err != nil {
		return nil, err
	}
	if s.base != nil {
		s.base.mu.RLock()
		bdoc := deepCopy(s.base.dbDoc)
		s.base.mu.RUnlock()
		if d, ok := bdoc.(map[string]any); ok {
			merge(m, d)
		}
		f, _, err := s.base.fileLayer()
		if err != nil {
			return nil, err
		}
		merge(m, f)
	}
	return m, nil
}

// refreshDB reads the document again when another node changed it.
// Reports whether it changed.
func (s *Store) refreshDB() (bool, error) {
	s.mu.RLock()
	b, version := s.backend, s.dbVersion
	s.mu.RUnlock()
	if b == nil {
		return false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, err := b.Version(ctx)
	if err != nil || v == version {
		return false, err
	}
	doc, v, err := b.Load(ctx)
	if err != nil {
		return false, err
	}
	dropUnsafe(doc)
	s.mu.Lock()
	s.dbDoc, s.dbVersion = doc, v
	s.mu.Unlock()
	return true, nil
}

// FileSum is the fingerprint of the fixed values of the store (its file;
// for a site its own file), the same on every node with the same file. A
// secret counts only by its key, so the fingerprint tells nothing about it.
func (s *Store) FileSum() (string, error) {
	doc, _, err := s.fileLayer()
	if err != nil {
		return "", err
	}
	doc, _ = deepCopy(doc).(map[string]any)
	if err := MapSecrets(doc, func(_, _ string) (string, error) { return "(secret)", nil }); err != nil {
		return "", err
	}
	b, err := json.Marshal(doc) // keys of maps in sorted order
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// dropUnsafe removes from a document of the database what never counts
// there, whoever wrote it into the table: the settings that live only in
// config.yaml, and references to the environment (they would read
// variables of the server such as the database password; only the
// operator writes them, into the file).
func dropUnsafe(doc map[string]any) {
	for _, p := range leafPaths(doc) {
		v, _ := getPath(doc, p)
		if isFileOnly(dotted(p)) || envRefIn(v) {
			deletePath(doc, p)
		}
	}
}

// lockedOf lists the leaves of the file layers of a store, sorted.
func lockedOf(layers ...map[string]any) []string {
	var out []string
	for _, l := range layers {
		for _, p := range leafPaths(l) {
			out = append(out, dotted(p))
		}
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// getPath returns the value at the path of a document.
func getPath(m map[string]any, path []string) (any, bool) {
	v, ok := m[path[0]]
	if !ok || len(path) == 1 {
		return v, ok
	}
	sub, isMap := v.(map[string]any)
	if !isMap {
		return nil, false
	}
	return getPath(sub, path[1:])
}

// setPath sets the value at the path of a document.
func setPath(m map[string]any, path []string, v any) {
	if len(path) == 1 {
		m[path[0]] = v
		return
	}
	sub, ok := m[path[0]].(map[string]any)
	if !ok {
		sub = map[string]any{}
		m[path[0]] = sub
	}
	setPath(sub, path[1:], v)
}

// envRefIn reports whether a value holds a reference to the environment.
func envRefIn(v any) bool {
	switch x := v.(type) {
	case string:
		return HasEnvRef(x)
	case []any:
		return slices.ContainsFunc(x, envRefIn)
	case map[string]any:
		for _, w := range x {
			if envRefIn(w) {
				return true
			}
		}
	}
	return false
}

// SplitDocuments divides the settings of c that differ from the defaults
// into what belongs in config.yaml – the start (FileOnly) and every value
// that references the environment – and the settings of the database.
func SplitDocuments(c *Config) (file, settings map[string]any, err error) {
	cm, err := toMap(c)
	if err != nil {
		return nil, nil, err
	}
	dm, err := toMap(Defaults())
	if err != nil {
		return nil, nil, err
	}
	settings = diff(cm, dm)
	file = map[string]any{}
	for _, p := range leafPaths(settings) {
		v, _ := getPath(settings, p)
		if isFileOnly(dotted(p)) || envRefIn(v) {
			setPath(file, p, v)
			deletePath(settings, p)
		}
	}
	return file, settings, nil
}

// ApplyDocument puts the settings of doc into the store (the database
// once attached): every value of doc replaces the one there.
func (s *Store) ApplyDocument(doc map[string]any) error {
	return s.Update(func(c *Config) error {
		m, err := toMap(c)
		if err != nil {
			return err
		}
		merge(m, deepCopy(doc).(map[string]any))
		n, err := fromMap(m)
		if err != nil {
			return err
		}
		*c = *n
		return nil
	})
}

// Fresh reports whether the store has no document in the database yet
// (the first start of an installation).
func (s *Store) Fresh() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.backend != nil && s.dbVersion == 0
}

// IsSecretKey reports whether a setting key holds a secret (a password, a
// secret, a key or a token, such as the access data of plugin sources):
// such values are masked in the API and sealed by the vault in the
// database.
func IsSecretKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.HasSuffix(lk, "_key") ||
		lk == "token" || strings.HasSuffix(lk, "_token")
}

// MapSecrets replaces every secret value of a document (strings under a
// secret key, also in nested maps and lists, not references to the
// environment) by fn(path, value).
func MapSecrets(doc map[string]any, fn func(path, v string) (string, error)) error {
	return mapSecrets(doc, "", fn)
}

func mapSecrets(v any, path string, fn func(path, v string) (string, error)) error {
	switch x := v.(type) {
	case map[string]any:
		for k, w := range x {
			p := k
			if path != "" {
				p = path + "." + k
			}
			if s, ok := w.(string); ok && IsSecretKey(k) && s != "" && !HasEnvRef(s) {
				out, err := fn(p, s)
				if err != nil {
					return err
				}
				x[k] = out
				continue
			}
			if err := mapSecrets(w, p, fn); err != nil {
				return err
			}
		}
	case []any:
		for i, w := range x {
			if err := mapSecrets(w, fmt.Sprintf("%s[%d]", path, i), fn); err != nil {
				return err
			}
		}
	}
	return nil
}
