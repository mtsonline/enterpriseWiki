// Package content implements categories, elements, revisions, translations,
// trash, rollback, tags and full text search.
package content

import (
	"context"
	"encoding/json"
	"reflect"
	"sort"
	"sync"

	"github.com/mtsonline/enterprisewiki/internal/perm"

	"github.com/mtsonline/enterprisewiki/internal/identity"
)

// RenderContext is passed to element types when rendering.
type RenderContext struct {
	ElementID  int64
	CategoryID int64
	Lang       string
	Principal  *identity.Principal
	// Service gives renderers (e.g. macros listing child pages) read access
	// with the permissions of the viewer.
	Service *Service
}

// ElementType is implemented by element type plugins (core.html, ...).
//
// Types can build on each other with Go struct embedding: a plugin embeds the
// base type and overrides only the methods it wants to change (see
// plugins/example_notice).
type ElementType interface {
	// TypeID is the unique id stored with each element, e.g. "core.html".
	TypeID() string
	// Labels returns the human readable name per language.
	Labels() map[string]string
	// Normalize validates and sanitizes a body before it is stored.
	Normalize(body json.RawMessage) (json.RawMessage, error)
	// Render returns safe HTML for displaying the body.
	Render(ctx context.Context, rc RenderContext, body json.RawMessage) (string, error)
	// Text extracts plain text for the full text index.
	Text(body json.RawMessage) string
	// EmptyBody returns the body of a new element.
	EmptyBody() json.RawMessage
}

// KeepChecker is implemented by element types whose storing may change a
// body (e.g. pages convert HTML to Markdown): CheckKept reports what would
// be lost. The import refuses such a body instead of changing it quietly;
// for other types it compares the body with Normalize.
type KeepChecker interface {
	CheckKept(body json.RawMessage) error
}

// Preparer is implemented by element types that complete a body before it
// is validated, with the permissions of the caller: e.g. the blog creates a
// category for its posts when none was chosen. categoryID is the category
// of the element.
type Preparer interface {
	Prepare(ctx context.Context, svc *Service, categoryID int64, lang, title string, body json.RawMessage) (json.RawMessage, error)
}

// ElementPreparer is a Preparer that also learns which element is saved
// (0 for a new one), e.g. for a plugin that keeps a sent newsletter issue
// as it went out. A type that implements it is asked this instead of
// Prepare.
type ElementPreparer interface {
	PrepareElement(ctx context.Context, svc *Service, elementID, categoryID int64, lang, title string, body json.RawMessage) (json.RawMessage, error)
}

// RestoreChecker is implemented by element types that check an old
// revision before it becomes the content again (restoring a version
// saves no body through Prepare).
type RestoreChecker interface {
	CheckRestore(ctx context.Context, el *Element, lang string, body json.RawMessage) error
}

// prepareBody completes a body before it is validated, with the element
// where the type wants to know it (ElementPreparer).
func prepareBody(ctx context.Context, t ElementType, svc *Service, elementID, categoryID int64, lang, title string, body json.RawMessage) (json.RawMessage, error) {
	if p, ok := t.(ElementPreparer); ok {
		return p.PrepareElement(ctx, svc, elementID, categoryID, lang, title, body)
	}
	if p, ok := t.(Preparer); ok {
		return p.Prepare(ctx, svc, categoryID, lang, title, body)
	}
	return body, nil
}

// SecretHolder is implemented by element types that keep secrets outside
// of the body (package secrets): the references in a saved body are bound
// to the element in the transaction of the change.
type SecretHolder interface {
	SecretRefs(body json.RawMessage) []string
}

// Guard is implemented by element types with own permissions (declared in
// the plugin.json of their plugin), in addition to the category permissions
// create, edit and delete.
type Guard interface {
	// CheckCreate is called before an element of the type is created or
	// duplicated into categoryID.
	CheckCreate(ctx context.Context, svc *Service, categoryID int64) error
	// CheckChange is called before a revision is saved (newBody set) or the
	// element is deleted or moved away (newBody nil). oldBody is the latest
	// body of the language (nil for a new translation).
	CheckChange(ctx context.Context, svc *Service, el *Element, oldBody, newBody json.RawMessage) error
}

// Definer is implemented by element types whose body holds a definition
// that later runs with the rights of a person (workflow steps, form
// targets). That person is the one who last changed the definition
// (element_revisions.definer_id), not whoever last saved the element: a
// change of the title or of a text by an administrator must not make the
// steps of a less privileged author run as administrator (security review
// U1). Saving a body with the same definition keeps the person.
type Definer interface {
	// SameDefinition reports whether two bodies hold the same definition.
	SameDefinition(a, b json.RawMessage) bool
}

// SameBodyExcept reports whether two JSON object bodies are equal when the
// top-level keys texts are left out (texts that never run as anyone).
// Bodies that are no objects are equal only if they are the same.
func SameBodyExcept(a, b json.RawMessage, texts ...string) bool {
	var ma, mb map[string]any
	if json.Unmarshal(a, &ma) != nil || json.Unmarshal(b, &mb) != nil || ma == nil || mb == nil {
		return false
	}
	for _, k := range texts {
		delete(ma, k)
		delete(mb, k)
	}
	return reflect.DeepEqual(ma, mb)
}

// Unlisted is implemented by element types whose elements are never listed:
// they are always hidden (not in listings, sources, feeds and the search)
// and reached through where they are shown (e.g. blocks at positions).
type Unlisted interface {
	Unlisted() bool
}

// Reference is implemented by element types that show another element, a
// page from another category (decision of the project owner, 30.11.2026):
// the view of such an element is the page it shows (content, title and
// actions), loaded with the permissions of the viewer; nothing is shown
// to those who may not view it. A reference is not searched (the search
// finds the original) and never shows another reference.
type Reference interface {
	// Source is the element the body names (0: none).
	Source(body json.RawMessage) int64
}

// Linker is implemented by element types that lead somewhere else: a link
// element is an entry in categories and lists (title, description, preview
// image) that leads to another page or to an external address. Target is
// where it leads, checked with the permissions of the viewer: "" when it
// names nothing the viewer may follow. The interface takes readers there;
// people who may edit the entry see where it leads.
type Linker interface {
	Target(ctx context.Context, rc RenderContext, body json.RawMessage) string
}

// unlisted reports whether elements of the type are always hidden.
// Unlisted reports whether elements of a type are never listed (blocks,
// shown only where they are placed).
func (s *Service) Unlisted(typ string) bool {
	return s.unlisted(typ)
}

func (s *Service) unlisted(typ string) bool {
	u, ok := s.Type(typ).(Unlisted)
	return ok && u.Unlisted()
}

// TypeInfo describes a registered element type.
type TypeInfo struct {
	ID       string            `json:"id"`
	PluginID string            `json:"plugin"`
	Labels   map[string]string `json:"labels"`
	Empty    json.RawMessage   `json:"empty_body"`
	// Instance: elements of this type have permissions of their own
	// (GET /elements/{id}/rights).
	Instance bool `json:"instance"`
	// InstanceLabels are the UI texts an instance may change ("Labels" of
	// the instance, GET /elements/{id}/labels).
	InstanceLabels []string `json:"instance_labels"`
	// Extends and Fields: a type of an SDK plugin builds on a type of the
	// core and adds fields; the editor of that type and a form of the
	// fields edit it (no code of the plugin in the browser).
	Extends string       `json:"extends,omitempty"`
	Fields  []MacroParam `json:"fields,omitempty"`
}

type typeRegistry struct {
	mu    sync.RWMutex
	types map[string]registeredType
	// source: the element types that come and go (SDK plugins)
	source TypeSource
}

// TypeSource gives the element types that come and go with their plugins
// (SDK plugins): they are found after the types registered by core
// plugins, which keep their names.
type TypeSource interface {
	// SourceType returns the type with the id, if a usable plugin has it.
	SourceType(id string) (SourcedType, bool)
	// SourceTypes lists them.
	SourceTypes() []SourcedType
}

// SourcedType is an element type of a TypeSource with what the editor
// needs to build it: the type of the core it builds on and its fields.
type SourcedType struct {
	Plugin  string
	Type    ElementType
	Extends string
	Fields  []MacroParam
}

// SetTypeSource sets the source of the element types that come and go.
func (s *Service) SetTypeSource(src TypeSource) {
	s.types.mu.Lock()
	defer s.types.mu.Unlock()
	s.types.source = src
}

type registeredType struct {
	pluginID string
	t        ElementType
}

// RegisterType registers an element type owned by pluginID.
func (s *Service) RegisterType(pluginID string, t ElementType) {
	s.types.mu.Lock()
	defer s.types.mu.Unlock()
	if s.types.types == nil {
		s.types.types = map[string]registeredType{}
	}
	s.types.types[t.TypeID()] = registeredType{pluginID, t}
}

// Type returns the active element type id (nil if unknown or its plugin is disabled).
func (s *Service) Type(id string) ElementType {
	s.types.mu.RLock()
	defer s.types.mu.RUnlock()
	r, ok := s.types.types[id]
	if !ok && s.types.source != nil {
		if st, found := s.types.source.SourceType(id); found {
			return st.Type
		}
	}
	if !ok || !s.enabled(r.pluginID) {
		return nil
	}
	return r.t
}

// Listing is implemented by element types that show other elements (blog,
// FAQ, overviews); lists of several sources can leave them out.
type Listing interface{ ListsElements() bool }

// ListingTypes returns the ids of the registered types that list other elements.
func (s *Service) ListingTypes() []string {
	s.types.mu.RLock()
	defer s.types.mu.RUnlock()
	out := []string{}
	for id, r := range s.types.types {
		if l, ok := r.t.(Listing); ok && l.ListsElements() {
			out = append(out, id)
		}
	}
	return out
}

// Types lists active element types.
func (s *Service) Types() []TypeInfo {
	s.types.mu.RLock()
	defer s.types.mu.RUnlock()
	out := []TypeInfo{}
	for id, r := range s.types.types {
		if s.enabled(r.pluginID) {
			ti := TypeInfo{ID: id, PluginID: r.pluginID, Labels: r.t.Labels(), Empty: r.t.EmptyBody(), Instance: len(perm.InstanceKeys(id)) > 0, InstanceLabels: []string{}}
			if s.labelKeys != nil && ti.Instance {
				ti.InstanceLabels = s.labelKeys(r.pluginID)
			}
			out = append(out, ti)
		}
	}
	if s.types.source != nil {
		for _, st := range s.types.source.SourceTypes() {
			if _, taken := s.types.types[st.Type.TypeID()]; taken {
				continue
			}
			out = append(out, TypeInfo{ID: st.Type.TypeID(), PluginID: st.Plugin, Labels: st.Type.Labels(), Empty: st.Type.EmptyBody(),
				InstanceLabels: []string{}, Extends: st.Extends, Fields: st.Fields})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}
