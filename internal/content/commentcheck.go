package content

import (
	"errors"
	"sync"
)

// The import checks the comments of a file before it writes anything
// (plan-import-technik.md). Comments are a plugin (core.comments): it
// tells the core how it checks a comment. Without the plugin, the wiki
// has no comments to import into.

// ErrNoComments is the answer of CheckComment without the plugin of
// comments.
var ErrNoComments = errors.New("comments are not available in this wiki")

// ErrCommentChanged is the answer of CheckComment for a comment the
// cleaning of comments would change.
var ErrCommentChanged = errors.New("the cleaning of comments would change the comment")

// commentChecker holds the check of the plugin of comments.
type commentChecker struct {
	mu       sync.RWMutex
	pluginID string
	fn       func(src string) error
}

// SetCommentCheck sets how the plugin pluginID checks a comment as saving
// it would: an error names what the wiki would remove, change or refuse.
func (s *Service) SetCommentCheck(pluginID string, fn func(src string) error) {
	s.commentCheck.mu.Lock()
	defer s.commentCheck.mu.Unlock()
	s.commentCheck.pluginID, s.commentCheck.fn = pluginID, fn
}

// CheckComment checks the Markdown of a comment as saving it would.
func (s *Service) CheckComment(src string) error {
	s.commentCheck.mu.RLock()
	id, fn := s.commentCheck.pluginID, s.commentCheck.fn
	s.commentCheck.mu.RUnlock()
	if fn == nil || !s.pluginOn(id) {
		return ErrNoComments
	}
	return fn(src)
}
