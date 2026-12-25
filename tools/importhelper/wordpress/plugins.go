package wordpress

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
)

// A WordPress site gets most of its functions from plugins. The export
// does not list them, but each leaves traces: blocks with its prefix,
// shortcodes, types of items, settings of items (postmeta) and taxonomies.
// The catalogue names these traces for the plugins in wide use and says,
// for each, what of its data an export holds and what the wiki has for it.
// The names come from the public documentation and the public source of
// the plugins; an entry is confirmed only by an export that shows it.

// Plugin is one entry of the catalogue.
type Plugin struct {
	ID    string `json:"id"` // the name of the plugin in the public directory
	Name  string `json:"name"`
	Group string `json:"group"`
	Signs struct {
		Blocks     []string `json:"blocks"`     // prefixes of block names ("vendor/")
		Shortcodes []string `json:"shortcodes"` // names; a name ending in * is a prefix
		Types      []string `json:"types"`      // types of items
		Meta       []string `json:"meta"`       // prefixes of the names of settings of items
		Taxonomies []string `json:"taxonomies"` // names; a name ending in * is a prefix
	} `json:"signs"`
	// ContentTypes are types of items that are pages for readers: they
	// become elements. DraftTypes too, but always as drafts, because the
	// old site may have shown them to some people only or because they
	// make no sense without a function the wiki lacks.
	ContentTypes []string `json:"content_types"`
	DraftTypes   []string `json:"draft_types"`
	// RestrictMeta are the settings of an item by which the plugin limits
	// who may see it. An item that carries one never arrives public.
	RestrictMeta []string `json:"restrict_meta"`
	// Export says what of the data of the plugin a WordPress export holds.
	Export string `json:"export"`
	// State: mapped, partial, design, missing (as for blocks), or nothing
	// (the plugin holds nothing that belongs into the wiki).
	State string `json:"state"`
	Wiki  string `json:"wiki"`
}

//go:embed plugins.json
var pluginsJSON []byte

// PluginFile is the catalogue with its version.
type PluginFile struct {
	Version string   `json:"version"`
	Plugins []Plugin `json:"plugins"`
}

// catalogue is the catalogue with what is needed to look traces up.
type catalogue struct {
	file       *PluginFile
	shortcodes map[string]*Plugin
	types      map[string]*Plugin
	taxonomies map[string]*Plugin
	content    map[string]bool // type of items -> becomes an element
	draft      map[string]bool // type of items -> becomes an element, always a draft
	restrict   map[string]*Plugin
	byID       map[string]*Plugin
	prefixes   struct{ shortcodes, blocks, meta, taxonomies []prefix }
}

type prefix struct {
	text string
	p    *Plugin
}

// LoadPlugins reads the built-in catalogue and checks it.
func LoadPlugins() (*PluginFile, error) {
	c, err := plugins()
	if err != nil {
		return nil, err
	}
	return c.file, nil
}

var plugins = sync.OnceValues(func() (*catalogue, error) {
	var f PluginFile
	if err := json.Unmarshal(pluginsJSON, &f); err != nil {
		return nil, fmt.Errorf("plugins: %w", err)
	}
	c := &catalogue{file: &f, shortcodes: map[string]*Plugin{}, types: map[string]*Plugin{}, taxonomies: map[string]*Plugin{},
		content: map[string]bool{}, draft: map[string]bool{}, restrict: map[string]*Plugin{}, byID: map[string]*Plugin{}}
	states := map[string]bool{"mapped": true, "partial": true, "design": true, "missing": true, "nothing": true}
	ids := map[string]bool{}
	for i := range f.Plugins {
		p := &f.Plugins[i]
		if p.ID == "" || ids[p.ID] || p.Name == "" || p.Group == "" || p.Export == "" || p.Wiki == "" || !states[p.State] {
			return nil, fmt.Errorf("plugins: entry %d (%q) lacks a field, has an unknown state or an id used twice", i, p.ID)
		}
		ids[p.ID] = true
		c.byID[p.ID] = p
		for _, s := range p.Signs.Shortcodes {
			if rest, ok := strings.CutSuffix(s, "*"); ok {
				c.prefixes.shortcodes = append(c.prefixes.shortcodes, prefix{rest, p})
			} else if c.shortcodes[s] == nil {
				c.shortcodes[s] = p // the first plugin that names a trace gets it
			}
		}
		for _, s := range p.Signs.Blocks {
			c.prefixes.blocks = append(c.prefixes.blocks, prefix{s, p})
		}
		for _, s := range p.Signs.Meta {
			c.prefixes.meta = append(c.prefixes.meta, prefix{s, p})
		}
		for _, s := range p.Signs.Types {
			if c.types[s] == nil {
				c.types[s] = p
			}
		}
		for _, s := range p.Signs.Taxonomies {
			if rest, ok := strings.CutSuffix(s, "*"); ok {
				c.prefixes.taxonomies = append(c.prefixes.taxonomies, prefix{rest, p})
			} else if c.taxonomies[s] == nil {
				c.taxonomies[s] = p
			}
		}
		for _, s := range p.ContentTypes {
			c.content[s] = true
		}
		// Security: a type that any plugin wants as a draft is a draft
		for _, s := range p.DraftTypes {
			c.draft[s] = true
		}
		for _, s := range p.RestrictMeta {
			c.restrict[s] = p
		}
	}
	for t := range c.draft {
		delete(c.content, t)
	}
	return c, nil
})

func byPrefix(list []prefix, name string) *Plugin {
	for _, x := range list {
		if strings.HasPrefix(name, x.text) {
			return x.p
		}
	}
	return nil
}

// shortcode returns the plugin a shortcode belongs to, or nil.
func (c *catalogue) shortcode(name string) *Plugin {
	if p := c.shortcodes[name]; p != nil {
		return p
	}
	return byPrefix(c.prefixes.shortcodes, name)
}

// block returns the plugin a block ("vendor/name") belongs to, or nil.
func (c *catalogue) block(name string) *Plugin { return byPrefix(c.prefixes.blocks, name) }

// meta returns the plugin a setting of an item belongs to, or nil.
func (c *catalogue) meta(name string) *Plugin { return byPrefix(c.prefixes.meta, name) }

// taxonomy returns the plugin a taxonomy belongs to, or nil.
func (c *catalogue) taxonomy(name string) *Plugin {
	if p := c.taxonomies[name]; p != nil {
		return p
	}
	return byPrefix(c.prefixes.taxonomies, name)
}

// bareShortcodes are shortcodes of one common word that are written
// without settings and without an end. Other names in square brackets
// without settings count as shortcodes only when they hold "_" or "-":
// "[note]" in a text stays text.
var bareShortcodes = map[string]bool{"toc": true, "lwptoc": true, "sitemap": true, "gtranslate": true, "products": true, "jobs": true, "addtoany": true, "wedocs": true,
	"tabbyending": true, "subpages": true, "siblings": true, "pagelist": true, "childpages": true, "latexpage": true, "postexpirator": true}

// knownShortcode reports whether a name in square brackets without
// settings and without an end is a shortcode of the mapping or of a plugin
// of the catalogue.
func knownShortcode(name string) bool {
	if !bareShortcodes[name] && !strings.ContainsAny(name, "_-") {
		return false
	}
	if _, by, err := LoadMapping(); err == nil && by["["+name+"]"] != nil {
		return true
	}
	c, err := plugins()
	return err == nil && c.shortcode(name) != nil
}
