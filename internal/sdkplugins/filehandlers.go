package sdkplugins

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mtsonline/enterprisewiki/internal/sdkhost"
	pluginv1 "github.com/mtsonline/enterprisewiki/sdk/proto/ewiki/plugin/v1"
)

// Views of files of SDK plugins (manifest: file_handlers, serves
// FileHandlers; plan-sdk-dateiansicht-technik.md, step 2). A plugin shows
// files of types the wiki cannot show itself on the page of the file. It
// reads the file only with the call token of the person who looks
// (Media, grant media.read), and its view stands at the place file.view
// (grant ui.slot:file.view). A protected file gets no view of a plugin
// unless the administration allowed it for the plugin (decision of the
// project owner, 17.12.2026); the wiki checks that before it asks the
// plugin (internal/app/sdkfileviews.go).

// ServesFileHandlers is the extension service of views of files.
const ServesFileHandlers = "FileHandlers"

// SlotFileView is the place of a view of a file.
const SlotFileView = "file.view"

const maxFileHandlers = 10

// checkFileHandlers: file_handlers need serves FileHandlers and the other
// way round, the grants media.read and ui.slot:file.view, and per entry a
// name, an English label and file types.
func checkFileHandlers(mf *pluginv1.Manifest) error {
	defs := mf.GetFileHandlers()
	serves := slices.Contains(mf.GetServes(), ServesFileHandlers)
	switch {
	case len(defs) > 0 && !serves:
		return fmt.Errorf("file_handlers need serves: [%s]", ServesFileHandlers)
	case serves && len(defs) == 0:
		return fmt.Errorf("serves %s needs file_handlers", ServesFileHandlers)
	case len(defs) == 0:
		return nil
	case len(defs) > maxFileHandlers:
		return fmt.Errorf("at most %d file_handlers", maxFileHandlers)
	case !asksGrant(mf, sdkhost.GrantMediaRead):
		return fmt.Errorf("file_handlers need the grant %s (the plugin reads the file with the rights of the person)", sdkhost.GrantMediaRead)
	case !asksGrant(mf, GrantUISlot+SlotFileView):
		return fmt.Errorf("file_handlers need the grant %s%s", GrantUISlot, SlotFileView)
	}
	names := map[string]bool{}
	for _, d := range defs {
		name := d.GetName()
		switch {
		case !macroLocalRe.MatchString(name) || names[name]:
			return fmt.Errorf("file_handlers %q: a unique name of lower-case letters, digits, - and _ (at most 31)", name)
		case d.GetLabel().GetText()["en"] == "":
			return fmt.Errorf("file_handlers %s: a label in English is required", name)
		case d.GetConfig().GetJson() != "" || d.GetOutput().GetJson() != "" || d.GetIcon() != "" || d.GetPreview():
			return fmt.Errorf("file_handlers %s: config, output, icon and preview are not offered", name)
		case len(d.GetPatterns()) == 0 || len(d.GetPatterns()) > maxThumbnailPatterns:
			return fmt.Errorf("file_handlers %s: 1 to %d file types", name, maxThumbnailPatterns)
		}
		for _, p := range d.GetPatterns() {
			if !thumbnailPattern.MatchString(p) {
				return fmt.Errorf("file_handlers %s: %q is not a file type (type/subtype or type/*)", name, p)
			}
		}
		names[name] = true
	}
	return nil
}

// FileHandler is a view of files of a usable plugin.
type FileHandler struct {
	Plugin string
	Def    *pluginv1.NamedDef
}

// FileHandlers lists the views of files of the type ct, of plugins with
// the grants media.read and ui.slot:file.view confirmed (by plugin id and
// name, so the order is stable).
func (m *Manager) FileHandlers(ct string) []FileHandler {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []FileHandler
	for _, e := range m.entries {
		if e.info.Error != "" || e.manifest == nil || !slices.Contains(e.info.Grants, sdkhost.GrantMediaRead) ||
			!slices.Contains(e.info.Grants, GrantUISlot+SlotFileView) {
			continue
		}
		for _, d := range e.manifest.GetFileHandlers() {
			if TypeMatches(d.GetPatterns(), ct) {
				out = append(out, FileHandler{Plugin: e.info.ID, Def: d})
			}
		}
	}
	slices.SortFunc(out, func(a, b FileHandler) int {
		return strings.Compare(a.Plugin+"\x00"+a.Def.GetName(), b.Plugin+"\x00"+b.Def.GetName())
	})
	return out
}

// ViewFile asks a plugin for its view of a file for the person of c.
func (m *Manager) ViewFile(ctx context.Context, pluginID string, req *pluginv1.ViewFileRequest, c sdkhost.Call) (*pluginv1.ViewFileResponse, error) {
	p, err := m.running(ctx, pluginID)
	if err != nil {
		return nil, err
	}
	return p.ViewFile(ctx, req, c)
}
