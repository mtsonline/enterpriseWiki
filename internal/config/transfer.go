package config

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// A settings file carries settings from one wiki to another, or keeps them
// as a copy. It is a file of its own (kind: settings), never config.yaml:
// importing it changes the settings in the database once, it is never read
// on its own, and secrets stand in it only as placeholders.

// SettingsKind and SettingsVersion mark a settings file.
const (
	SettingsKind    = "settings"
	SettingsVersion = 1
)

// SettingsFile is the content of a settings file.
type SettingsFile struct {
	Kind     string         `yaml:"kind"`
	Version  int            `yaml:"version"`
	Site     string         `yaml:"site,omitempty"`
	Exported time.Time      `yaml:"exported,omitempty"`
	Settings map[string]any `yaml:"settings"`
}

// Change is one setting an import changes (values as shown: secrets
// masked).
type Change struct {
	Key string `json:"key"`
	Old any    `json:"old"`
	New any    `json:"new"`
}

// ToDocument turns settings into a document (YAML names of the fields).
func ToDocument(c *Config) (map[string]any, error) { return toMap(c) }

// FromDocument reads a document into settings over the defaults.
func FromDocument(m map[string]any) (*Config, error) { return fromMap(m) }

// Merge puts every value of over into base (maps are merged, everything
// else is replaced).
func Merge(base, over map[string]any) { merge(base, deepCopy(over).(map[string]any)) }

// Diff returns the values of doc that differ from base.
func Diff(doc, base map[string]any) map[string]any { return diff(doc, base) }

// Changes lists the settings whose values differ between two documents,
// sorted by key.
func Changes(before, after map[string]any) []Change {
	var out []Change
	for _, p := range changedPaths(before, after) {
		o, _ := getPath(before, p)
		n, _ := getPath(after, p)
		out = append(out, Change{Key: dotted(p), Old: o, New: n})
	}
	slices.SortFunc(out, func(a, b Change) int {
		switch {
		case a.Key < b.Key:
			return -1
		case a.Key > b.Key:
			return 1
		}
		return 0
	})
	return out
}

// DropLocked removes from doc every value a file fixes (or that lives only
// in the file) and returns their keys, sorted.
func (s *Store) DropLocked(doc map[string]any) []string {
	var out []string
	for _, p := range leafPaths(doc) {
		if k := dotted(p); s.IsLocked(k) {
			deletePath(doc, p)
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// Keep removes from doc every value outside the given places (top-level
// sections such as "ui", or deeper ones such as "plugins.catalog") and
// returns their keys, sorted.
func Keep(doc map[string]any, places ...string) []string {
	var out []string
	for _, p := range leafPaths(doc) {
		k := dotted(p)
		if !slices.ContainsFunc(places, func(pl string) bool { return k == pl || strings.HasPrefix(k, pl+".") }) {
			deletePath(doc, p)
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// EncodeSettingsFile writes a settings file.
func EncodeSettingsFile(f SettingsFile) ([]byte, error) {
	f.Kind, f.Version = SettingsKind, SettingsVersion
	b, err := yaml.Marshal(f)
	if err != nil {
		return nil, err
	}
	return append([]byte(settingsFileHeader), b...), nil
}

const settingsFileHeader = `# Enterprise Wiki settings (export). Import it under Administration →
# Settings or with "ewiki config import FILE"; it is never read on its own.
# Secrets stand here only as placeholders: the wiki keeps its own.
`

// DecodeSettingsFile reads a settings file and checks its kind and version.
func DecodeSettingsFile(b []byte) (*SettingsFile, error) {
	var f SettingsFile
	if err := yaml.Unmarshal(b, &f); err != nil {
		return nil, apperr.BadRequest("the settings file cannot be read: %s", err.Error())
	}
	if f.Kind != SettingsKind {
		return nil, apperr.BadRequest("this is no settings file (kind: %s expected)", SettingsKind)
	}
	if f.Version != SettingsVersion {
		return nil, apperr.BadRequest("settings file version %d is not supported", f.Version)
	}
	if f.Settings == nil {
		f.Settings = map[string]any{}
	}
	// a document of plain values: maps, lists, text, numbers, yes/no
	if err := plainValues(f.Settings); err != nil {
		return nil, err
	}
	return &f, nil
}

func plainValues(v any) error {
	switch x := v.(type) {
	case map[string]any:
		for _, w := range x {
			if err := plainValues(w); err != nil {
				return err
			}
		}
	case []any:
		for _, w := range x {
			if err := plainValues(w); err != nil {
				return err
			}
		}
	case nil, string, bool, int, int64, float64:
	default:
		return apperr.BadRequest("the settings file holds a value of an unknown kind (%s)", fmt.Sprint(reflect.TypeOf(v)))
	}
	return nil
}
