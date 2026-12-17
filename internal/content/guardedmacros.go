package content

import (
	"context"
	"encoding/json"
	"sort"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
	"github.com/mtsonline/enterprisewiki/internal/perm"
)

// GuardedMacro is implemented by blocks whose use with some settings
// needs a permission of whoever puts it on a page (a list from a source
// of a plugin that runs with the connection of the wiki, for every
// reader). GuardKey returns the permission for these settings, or "".
type GuardedMacro interface {
	GuardKey(params map[string]string) string
}

// The setting of a block that lets it use the connection of the wiki (a
// list from a source of an SDK plugin, internal/app/sdksources.go) and
// the permission it needs.
const (
	SharedConnectionParam = "connection"
	SharedConnectionWiki  = "wiki"
	SharedConnectionUse   = "core.plugins.connections.shared.use"
)

// guardMacros checks the guarded blocks of a new body against the old one
// (nil for a new element or a copy): every use with settings that was not
// there before needs the permission the block names, of the caller. Uses
// that stay as they were do not, so a page can be edited around them
// (decision of the project owner of 16.12.2026). Counted per block and
// settings: a second copy of a guarded block is a new use.
func (s *Service) guardMacros(ctx context.Context, typ string, oldBody, newBody json.RawMessage) error {
	mh, ok := s.Type(typ).(MacroHTMLer)
	if !ok || newBody == nil {
		return nil
	}
	newUses := s.guardedUses(mh, newBody)
	if len(newUses) == 0 {
		return nil
	}
	oldUses := map[string]int{}
	if oldBody != nil {
		for k, u := range s.guardedUses(mh, oldBody) {
			oldUses[k] = u.count
		}
	}
	keys := make([]string, 0, len(newUses))
	for k := range newUses {
		keys = append(keys, k)
	}
	sort.Strings(keys) // the same answer for the same body
	for _, k := range keys {
		u := newUses[k]
		if u.count <= oldUses[k] {
			continue
		}
		if !perm.Has(ctx, u.perm) {
			return apperr.Forbidden("the block %s with these settings needs the permission %s", u.name, u.perm)
		}
	}
	return nil
}

// GuardBlocks checks the blocks of a text that is no element (a comment)
// as saving a page checks them: every guarded block with settings that the
// old text did not have needs its permission, of the caller.
func (s *Service) GuardBlocks(ctx context.Context, typ string, oldBody, newBody json.RawMessage) error {
	return s.guardMacros(ctx, typ, oldBody, newBody)
}

// guardedUse counts the uses of one guarded block with the same settings.
type guardedUse struct {
	name, perm string
	count      int
}

// guardedUses finds the uses of guarded blocks in body, by block and
// settings.
func (s *Service) guardedUses(mh MacroHTMLer, body json.RawMessage) map[string]*guardedUse {
	src, ok := mh.MacroHTML(body)
	if !ok {
		return nil
	}
	out := map[string]*guardedUse{}
	for _, u := range macroUses(src, func(string) bool { return false }) {
		key := ""
		switch m := s.macro(u.Name); {
		case m == nil:
			// a block whose plugin is off or not there now: it may come
			// back, so a use with the connection of the wiki is guarded
			// all the same (otherwise it could be placed while the plugin
			// is off and work for everyone when it is back)
			if u.Params[SharedConnectionParam] == SharedConnectionWiki {
				key = SharedConnectionUse
			}
		default:
			if g, ok := m.(GuardedMacro); ok {
				key = g.GuardKey(u.Params)
			}
		}
		if key == "" {
			continue
		}
		params, _ := json.Marshal(u.Params) // map keys in order: the same settings give the same text
		id := u.Name + "\x00" + string(params)
		if out[id] == nil {
			out[id] = &guardedUse{name: u.Name, perm: key}
		}
		out[id].count++
	}
	return out
}
