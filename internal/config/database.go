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
	"encoding/json"
	"fmt"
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
var ErrConflict error = conflictError{}

type conflictError struct{}

func (conflictError) Error() string {
	return "the settings were changed at the same time; please try again"
}
func (conflictError) ClientError() bool { return true }

// FileOnly are the settings that live in config.yaml only: what the wiki
// needs before it reaches the database, and the protection of secrets.
var FileOnly = []string{"mode", "database", "secrets", "server.listen", "server.trusted_proxies", "server.client_ip_header", "storage.path"}

// LockedError: a setting is fixed in config.yaml (or lives only there) and
// cannot be changed in the interface.
type LockedError struct{ Path string }

func (e *LockedError) Error() string {
	return fmt.Sprintf("the setting %s is set in config.yaml and cannot be changed here", e.Path)
}

// ClientError marks the error as one of the request.
func (e *LockedError) ClientError() bool { return true }

// covers reports whether the setting path is path or lies inside or above
// it (a list or a whole section).
func covers(path, key string) bool {
	return key == path || strings.HasPrefix(key, path+".") || strings.HasPrefix(path, key+".")
}

func isFileOnly(key string) bool {
	return slices.ContainsFunc(FileOnly, func(p string) bool { return covers(p, key) })
}

// leaves lists the dotted paths of the values in m (maps are followed).
func leaves(m map[string]any, prefix string, out *[]string) {
	for k, v := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if sub, ok := v.(map[string]any); ok && len(sub) > 0 {
			leaves(sub, key, out)
			continue
		}
		*out = append(*out, key)
	}
}

// deletePath removes the value at the dotted path (and empty parents).
func deletePath(m map[string]any, path string) {
	k, rest, more := strings.Cut(path, ".")
	if !more {
		delete(m, k)
		return
	}
	if sub, ok := m[k].(map[string]any); ok {
		deletePath(sub, rest)
		if len(sub) == 0 {
			delete(m, k)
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

// saveDB writes the settings c of the store to its document: what differs
// from the layers below, without what a file fixes. It refuses a change of
// a setting fixed by a file.
func (s *Store) saveDB(before, c *Config) error {
	for _, k := range ChangedKeys(before, c) {
		if s.IsLocked(k) {
			return &LockedError{Path: k}
		}
	}
	cm, err := toMap(c)
	if err != nil {
		return err
	}
	below, err := s.belowDB()
	if err != nil {
		return err
	}
	doc := diff(cm, below)
	if s.base != nil {
		stripInstanceOnly(doc, "")
	}
	var drop []string
	leaves(doc, "", &drop)
	for _, k := range drop {
		if s.IsLocked(k) {
			deletePath(doc, k)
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
// defaults for the instance; for a site the instance (defaults and its
// document) without the files, which lie above every document.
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
		if s.base.backend != nil {
			// the files lie above: a site differs from what it sees
			if f, _, err := s.base.fileLayer(); err == nil {
				merge(m, f)
			}
		}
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
	s.mu.Lock()
	s.dbDoc, s.dbVersion = doc, v
	s.mu.Unlock()
	return true, nil
}

// lockedOf lists the leaves of the file layers of a store, sorted.
func lockedOf(layers ...map[string]any) []string {
	var out []string
	for _, l := range layers {
		leaves(l, "", &out)
	}
	sort.Strings(out)
	return slices.Compact(out)
}

// getPath returns the value at the dotted path of a document.
func getPath(m map[string]any, path string) (any, bool) {
	k, rest, more := strings.Cut(path, ".")
	v, ok := m[k]
	if !ok || !more {
		return v, ok
	}
	sub, isMap := v.(map[string]any)
	if !isMap {
		return nil, false
	}
	return getPath(sub, rest)
}

// setPath sets the value at the dotted path of a document.
func setPath(m map[string]any, path string, v any) {
	k, rest, more := strings.Cut(path, ".")
	if !more {
		m[k] = v
		return
	}
	sub, ok := m[k].(map[string]any)
	if !ok {
		sub = map[string]any{}
		m[k] = sub
	}
	setPath(sub, rest, v)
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
	var all []string
	leaves(settings, "", &all)
	for _, k := range all {
		v, _ := getPath(settings, k)
		if isFileOnly(k) || envRefIn(v) {
			setPath(file, k, v)
			deletePath(settings, k)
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
// secret or a key): such values are masked in the API and sealed by the
// vault in the database.
func IsSecretKey(k string) bool {
	lk := strings.ToLower(k)
	return strings.Contains(lk, "password") || strings.Contains(lk, "secret") || strings.HasSuffix(lk, "_key")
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
