// Package importer reads import files (.ewikiimport) as the import helper
// writes them for content from other systems (konzept-import-datei.md,
// plan-import-technik.md): a zip with manifest.json, content.jsonl,
// report.json and files/<sha256>. The file is foreign input: everything is
// checked here (names, sizes, checksums, every line against the schema of
// its kind, references, bodies against the cleaning of the wiki, files
// against the upload scanners), whatever the checksums of the file say.
// This package only reads and checks; writing the content is the job of
// the import run (step 2 of the plan).
package importer

import (
	"encoding/json"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/acl"
)

// Format and Version name the format this package reads.
const (
	Format  = "ewiki-import"
	Version = 1
)

// Manifest is manifest.json, the first entry of the file.
type Manifest struct {
	Format    string    `json:"format"`
	Version   int       `json:"version"`
	CreatedAt time.Time `json:"created_at"`
	Tool      struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"tool"`
	Source struct {
		System     string `json:"system"`
		Format     string `json:"format"`
		ExportType string `json:"export_type"`
		Build      string `json:"build"`
	} `json:"source"`
	Wiki struct {
		Capabilities string `json:"capabilities"`
		Mapping      string `json:"mapping"`
	} `json:"wiki"`
	Counts  map[string]int64 `json:"counts"`
	Entries map[string]Entry `json:"entries"`
	Files   struct {
		Count int64 `json:"count"`
		Bytes int64 `json:"bytes"`
	} `json:"files"`
	Needs     []string `json:"needs"`
	Questions []string `json:"questions"`
}

// Entry is a checksum and size of an entry of the file.
type Entry struct {
	SHA256 string `json:"sha256"`
	Bytes  int64  `json:"bytes"`
}

// The kinds of content.jsonl, in the order they stand in the file: every
// line refers only to lines before it.
var kindOrder = []string{"user", "group", "category", "property_definition", "element", "revision", "file", "comment",
	"permission", "watch", "favorite", "reaction", "template", "redirect", "skipped"}

// Questions the import may need answered before it writes.
var knownQuestions = map[string]bool{"target": true, "raw_html": true, "users": true, "permissions": true, "drafts": true, "trash": true, "inline_comments": true}

// line is the part every line has.
type line struct {
	Kind string `json:"kind"`
	Ref  string `json:"ref"`
}

// User is a person of the source.
type User struct {
	Kind        string `json:"kind"`
	Ref         string `json:"ref"`
	Username    string `json:"username"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email,omitempty"`
	SourceKey   string `json:"source_key"`
	Active      bool   `json:"active"`
}

// Group is a group of the source.
type Group struct {
	Kind    string   `json:"kind"`
	Ref     string   `json:"ref"`
	Name    string   `json:"name"`
	Members []string `json:"members"`
}

// Source names an object in the source system.
type Source struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
}

// Category is a category (a space, a page with sub-pages).
type Category struct {
	Kind       string            `json:"kind"`
	Ref        string            `json:"ref"`
	Parent     string            `json:"parent,omitempty"`
	Titles     map[string]string `json:"titles"`
	Position   int               `json:"position"`
	Source     Source            `json:"source"`
	Archived   bool              `json:"archived"`
	PersonalOf string            `json:"personal_of,omitempty"`
	Tags       []string          `json:"tags,omitempty"`
}

// PropertyDefinition is a property of a category.
type PropertyDefinition struct {
	Kind     string            `json:"kind"`
	Ref      string            `json:"ref"`
	Category string            `json:"category"`
	Key      string            `json:"key"`
	Label    map[string]string `json:"label"`
	Type     string            `json:"type"`
}

// Element is a page or another element.
type Element struct {
	Kind              string                     `json:"kind"`
	Ref               string                     `json:"ref"`
	Category          string                     `json:"category"`
	Type              string                     `json:"type"`
	StartPage         bool                       `json:"start_page"`
	Position          int                        `json:"position"`
	Tags              []string                   `json:"tags,omitempty"`
	CreatedBy         string                     `json:"created_by"`
	CreatedAt         time.Time                  `json:"created_at"`
	Source            Source                     `json:"source"`
	State             string                     `json:"state"`
	Properties        map[string]json.RawMessage `json:"properties,omitempty"`
	PropertiesVisible string                     `json:"properties_visible,omitempty"`
}

// Revision is a version of an element; all of one element stand together,
// the oldest first.
type Revision struct {
	Kind    string          `json:"kind"`
	Element string          `json:"element"`
	Number  int             `json:"number"`
	Lang    string          `json:"lang"`
	Title   string          `json:"title"`
	Body    json.RawMessage `json:"body"`
	Author  string          `json:"author"`
	At      time.Time       `json:"at"`
	Comment string          `json:"comment,omitempty"`
	Minor   bool            `json:"minor"`
}

// FileVersion is a version of a file.
type FileVersion struct {
	Number  int       `json:"number"`
	SHA256  string    `json:"sha256"`
	Bytes   int64     `json:"bytes"`
	Author  string    `json:"author"`
	At      time.Time `json:"at"`
	Comment string    `json:"comment,omitempty"`
}

// File is a file attached to an element.
type File struct {
	Kind      string        `json:"kind"`
	Ref       string        `json:"ref"`
	Element   string        `json:"element"`
	Name      string        `json:"name"`
	MediaType string        `json:"media_type"`
	Versions  []FileVersion `json:"versions"`
	Tags      []string      `json:"tags,omitempty"`
}

// Comment is a comment on an element or a file.
type Comment struct {
	Kind      string    `json:"kind"`
	Ref       string    `json:"ref"`
	Element   string    `json:"element,omitempty"`
	File      string    `json:"file,omitempty"`
	Parent    string    `json:"parent,omitempty"`
	Author    string    `json:"author"`
	At        time.Time `json:"at"`
	Body      string    `json:"body"`
	State     string    `json:"state"`
	Anchor    string    `json:"anchor,omitempty"`
	Selection string    `json:"selection,omitempty"`
}

// Permission is a permission on a category or an element.
type Permission struct {
	Kind         string   `json:"kind"`
	Category     string   `json:"category,omitempty"`
	Element      string   `json:"element,omitempty"`
	Subject      string   `json:"subject"`
	Rights       []string `json:"rights"`
	SourceRights []string `json:"source_rights,omitempty"`
	Inherit      bool     `json:"inherit"`
}

// Mark is a watch, a favorite or a reaction of a person.
type Mark struct {
	Kind     string `json:"kind"`
	User     string `json:"user"`
	Element  string `json:"element"`
	Reaction string `json:"reaction,omitempty"`
}

// Template is a page template of a category.
type Template struct {
	Kind        string          `json:"kind"`
	Category    string          `json:"category"`
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Type        string          `json:"type,omitempty"`
	Lang        string          `json:"lang"`
	Title       string          `json:"title"`
	Body        json.RawMessage `json:"body"`
}

// Redirect is an old address that leads to an imported object.
type Redirect struct {
	Kind string `json:"kind"`
	From string `json:"from"`
	To   string `json:"to"`
}

// Skipped is something the import helper did not take over, with why.
type Skipped struct {
	Kind   string `json:"kind"`
	Source Source `json:"source"`
	Reason string `json:"reason"`
}

// The rights of the wiki a permission line may name (acl.Names).
var knownRights = func() map[string]bool {
	m := map[string]bool{}
	for _, n := range acl.Names {
		m[n] = true
	}
	return m
}()
