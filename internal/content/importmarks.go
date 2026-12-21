package content

import (
	"context"
	"errors"
	"time"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// ErrNoMarks is the answer of ImportMark when no plugin takes marks of the
// kind (it is off or not there).
var ErrNoMarks = errors.New("marks of this kind are not available in this wiki")

// ImportedMark is a personal mark of the full import: a favorite or a like
// of a person (watches are kept by the core, internal/watch). The context
// carries the person the mark belongs to, so the plugin checks what that
// person may see and do, as when they set it themselves; no notification
// goes out (decision of the project owner of 21.12.2026).
type ImportedMark struct {
	Run int64
	// Kind: favorite or like
	Kind string
	// TargetType: element or category (favorite), element, category or
	// comment (like)
	TargetType string
	TargetID   int64
	At         time.Time
	// Test: checks only what does not need the target (it may not exist
	// yet)
	Test bool
}

// MarkImporter writes an imported mark for the person of the context.
type MarkImporter func(ctx context.Context, in ImportedMark) error

// markImporter is the writer of imported marks of one kind and its plugin.
type markImporter struct {
	pluginID string
	write    MarkImporter
}

// SetMarkImporter sets the writer of imported marks of a kind (favorite,
// like) by the plugin that keeps them, when it starts; it is used only
// while that plugin is on.
func (s *Service) SetMarkImporter(kind, pluginID string, f MarkImporter) {
	s.markImporters.Store(kind, &markImporter{pluginID: pluginID, write: f})
}

// ImportMark writes a mark of the full import through the plugin of its
// kind, for the person of the context, without notifications.
func (s *Service) ImportMark(ctx context.Context, in ImportedMark) error {
	v, ok := s.markImporters.Load(in.Kind)
	if !ok {
		return ErrNoMarks
	}
	mi := v.(*markImporter)
	if mi.write == nil || !s.pluginOn(mi.pluginID) {
		return ErrNoMarks
	}
	if in.Run == 0 {
		return apperr.BadRequest("an imported mark needs its run")
	}
	return mi.write(WithImporting(ctx, in.Run), in)
}
