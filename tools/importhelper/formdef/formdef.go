// Package formdef holds the settings of a form element of the wiki
// (element type content.forms) as the import helper writes them, for
// every system forms are read from.
package formdef

import (
	"regexp"
	"strconv"
	"strings"
)

// Field is a field in the settings of a form element of the wiki.
type Field struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	Label       string `json:"label"`
	Help        string `json:"help,omitempty"`
	Required    bool   `json:"required,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Default     string `json:"default,omitempty"`
	Prefill     string `json:"prefill,omitempty"`
	Rows        int    `json:"rows,omitempty"`
	// Options are the choices of a field to choose from.
	Options []Option `json:"options,omitempty"`
	Min     *float64 `json:"min,omitempty"`
	Max     *float64 `json:"max,omitempty"`
	Step    float64  `json:"step,omitempty"`
	MinLen  int      `json:"min_length,omitempty"`
	MaxLen  int      `json:"max_length,omitempty"`
	// files: kinds or extensions the field takes, and the limit of one file
	Accept    []string `json:"accept,omitempty"`
	MaxSizeMB int      `json:"max_size_mb,omitempty"`
	// ShowIf shows the field only when a field above it has a value.
	ShowIf *Condition `json:"show_if,omitempty"`
}

// Option is one choice of a field.
type Option struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// Condition is the condition of a field.
type Condition struct {
	Field string `json:"field"`
	Op    string `json:"op"`
	Value string `json:"value,omitempty"`
}

// Limits of the wiki for one form.
const (
	MaxOptions = 200 // choices of one field
	MaxFields  = 200
	MaxLabel   = 500
)

var notIDChar = regexp.MustCompile(`[^a-z0-9_]+`)

// MailAddress is the form of one plain e-mail address. Only such a value
// becomes an e-mail target; a name, a list or a placeholder of the source
// never does.
var MailAddress = regexp.MustCompile(`^[^\s@,;<>"\[\]{}]{1,64}@[A-Za-z0-9.-]{1,200}\.[A-Za-z]{2,24}$`)

// ID makes the id of a field from its name: lower case letters, digits
// and underscores, starting with a letter, unique in the form.
func ID(name string, used map[string]bool) string {
	id := strings.Trim(notIDChar.ReplaceAllString(strings.ToLower(name), "_"), "_")
	if id == "" || id[0] < 'a' || id[0] > 'z' {
		id = "f_" + id
	}
	if len(id) > 36 {
		id = id[:36]
	}
	id = strings.TrimRight(id, "_")
	for base, n := id, 2; used[id]; n++ {
		id = base + "_" + strconv.Itoa(n)
	}
	used[id] = true
	return id
}
