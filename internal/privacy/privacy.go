// Package privacy keeps the register of personal data (plan
// "Datenschutz-Übersicht", approved by the project owner on 13.12.2026):
// every kind of personal data the wiki keeps is declared once, by the core,
// a core plugin or an SDK plugin, with what is kept, why, on which legal
// basis, how long and who receives it, and with the tables and columns
// that hold the person. From the register the wiki shows each person what
// it keeps about them, builds a copy of their data, the record of
// processing activities for the administration, and erases or anonymises
// a person. A test checks that every table with a column naming a person
// belongs to a kind, so nothing is left out.
package privacy

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// Kind is a kind of personal data.
type Kind struct {
	// Key: "core.<name>" for the core, "<plugin-id>.<name>" for a plugin.
	Key string `json:"key"`
	// Plugin that declared it ("" for the core).
	Plugin string `json:"plugin,omitempty"`
	// TextKey is the prefix of its texts in the translations of the
	// interface (<TextKey>.name, .what, .purpose, .basis, .retention,
	// .recipients); empty when Texts holds them (SDK plugins).
	TextKey string `json:"-"`
	// Texts by language, for kinds whose texts come with them (the
	// manifest of an SDK plugin).
	Texts map[string]Texts `json:"-"`
	// Columns that hold the person, as "table.column": the id of the
	// account; "table.column:handle" for a column with the person's
	// handle (user name@provider), "table.column:email" for one with an
	// e-mail address and "table.column:name" for one with a name as it was
	// written (shown, not counted: the entry is counted by its account
	// column). A last ":own" marks the column through which a row is the
	// person's own (their account, their sign-ins, a comment they wrote):
	// a copy of their data holds these rows whole. Rows found through
	// other columns are shared with others (a page they edited, a request
	// they decided); the copy holds only a reference to them (OwnRows).
	Columns []string `json:"columns"`
}

// How a column holds the person.
const (
	ByAccount = ""       // the id of the account
	ByHandle  = "handle" // the user name
	ByEmail   = "email"  // an e-mail address
	ByName    = "name"   // a name as written (a display name, a guest's name)
	// ByText: a text the person wrote in a row that is theirs (the body of
	// a comment); found through the account column of the same rows. When
	// an administrator erases such rows that others' rows depend on, the
	// rows stay and the text is replaced (decision of 14.12.2026).
	ByText = "text"
)

// SplitColumn returns the table.column and how it holds the person.
func SplitColumn(c string) (column, by string) {
	column, by, _ = strings.Cut(strings.TrimSuffix(c, ":own"), ":")
	return column, by
}

// OwnRows reports whether the rows found through the column c (as in
// Kind.Columns) are the person's own.
func OwnRows(c string) bool { return strings.HasSuffix(c, ":own") }

// Texts describe a kind in one language.
type Texts struct {
	Name       string `json:"name"`
	What       string `json:"what"`
	Purpose    string `json:"purpose"`
	Basis      string `json:"basis"`
	Retention  string `json:"retention"`
	Recipients string `json:"recipients"`
}

var (
	keyRe    = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z][a-z0-9_-]*)+$`)
	columnRe = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}\.[a-z_][a-z0-9_]{0,62}$`)
)

// Registry holds the declared kinds.
type Registry struct {
	mu    sync.RWMutex
	kinds map[string]Kind
	owner map[string]string // column → key of its kind
}

// NewRegistry returns a registry with the kinds of the core.
func NewRegistry() *Registry {
	r := &Registry{kinds: map[string]Kind{}, owner: map[string]string{}}
	for _, k := range coreKinds {
		if err := r.Register(k); err != nil {
			panic(err)
		}
	}
	return r
}

// Register adds a kind. Its key carries the namespace of who declares it,
// it has texts, and each column belongs to one kind only.
func (r *Registry) Register(k Kind) error {
	switch {
	case !keyRe.MatchString(k.Key):
		return fmt.Errorf("personal data %q: a key of the form <owner>.<name>", k.Key)
	case k.Plugin == "" && !strings.HasPrefix(k.Key, "core."):
		return fmt.Errorf("personal data %s: kinds of the core start with core.", k.Key)
	case k.Plugin != "" && !strings.HasPrefix(k.Key, k.Plugin+"."):
		return fmt.Errorf("personal data %s: not in the namespace of the plugin %s", k.Key, k.Plugin)
	case k.TextKey == "" && len(k.Texts) == 0:
		return fmt.Errorf("personal data %s: no texts", k.Key)
	}
	for _, c := range k.Columns {
		col, by := SplitColumn(c)
		if !columnRe.MatchString(col) || (by != ByAccount && by != ByHandle && by != ByEmail && by != ByName && by != ByText) {
			return fmt.Errorf("personal data %s: %q is not table.column or table.column:handle|email|name|text, optionally followed by :own", k.Key, c)
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.kinds[k.Key]; ok {
		return fmt.Errorf("personal data %s is declared twice", k.Key)
	}
	for _, c := range k.Columns {
		col, _ := SplitColumn(c)
		if other, ok := r.owner[col]; ok {
			return fmt.Errorf("personal data %s: the column %s belongs to %s already", k.Key, col, other)
		}
	}
	k.Columns = slices.Clone(k.Columns)
	r.kinds[k.Key] = k
	for _, c := range k.Columns {
		col, _ := SplitColumn(c)
		r.owner[col] = k.Key
	}
	return nil
}

// Kinds lists the declared kinds, the core first, then by key.
func (r *Registry) Kinds() []Kind {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]Kind, 0, len(r.kinds))
	for _, k := range r.kinds {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool {
		if (out[i].Plugin == "") != (out[j].Plugin == "") {
			return out[i].Plugin == ""
		}
		return out[i].Key < out[j].Key
	})
	return out
}

// Owner returns the kind a column belongs to ("" if none).
func (r *Registry) Owner(column string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.owner[column]
}
