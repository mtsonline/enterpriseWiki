package content

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// ImportedComment is a comment of the full import on a page (decisions of
// the project owner of 21.12.2026). A comment on a piece of text becomes a
// comment of the page with the text as a quote; a closed one is marked.
type ImportedComment struct {
	Run       int64
	ElementID int64
	// ParentID: the comment it answers (a reply belongs to the first
	// comment of the thread)
	ParentID *int64
	// Author: the account (nil: the name from the source in AuthorName)
	Author     *int64
	AuthorName string
	At         time.Time
	// Body: Markdown, checked as every comment
	Body string
	// Quote: the text a comment on a piece of text belongs to; Resolved:
	// that comment was closed in the source
	Quote    string
	Resolved bool
	// AcceptChange: stored although the cleaning of the wiki changes it
	AcceptChange bool
	// Test: checks only (the page need not exist yet; ElementID 0 and
	// CategoryID give where it will be)
	Test       bool
	CategoryID int64
	InTx       func(ctx context.Context, tx pgx.Tx, id int64) error
}

// CommentImporter writes an imported comment; the plugin of comments sets
// it (core.comments).
type CommentImporter func(ctx context.Context, in ImportedComment) (int64, error)

// CommentRelinker puts the addresses of the wiki in place of those of the
// import file in a comment the run wrote (rewrite returns the new body);
// it reports whether the comment changed.
type CommentRelinker func(ctx context.Context, run, id int64, rewrite func(body string) string) (bool, error)

// commentImporter is the writer of imported comments and its plugin.
type commentImporter struct {
	pluginID string
	write    CommentImporter
	relink   CommentRelinker
}

// SetCommentImporter sets the writer of imported comments (the plugin of
// comments, when it starts); it is used only while that plugin is on.
func (s *Service) SetCommentImporter(pluginID string, f CommentImporter, relink CommentRelinker) {
	s.commentImporter.Store(&commentImporter{pluginID: pluginID, write: f, relink: relink})
}

// ImportRelinkComment puts the addresses of the wiki in place in a comment
// the run wrote, through the plugin of comments (the second pass of the
// import, importlinks.go).
func (s *Service) ImportRelinkComment(ctx context.Context, run, id int64, rewrite func(string) string) (bool, error) {
	ci := s.commentImporter.Load()
	if ci == nil || ci.relink == nil || !s.pluginOn(ci.pluginID) {
		return false, ErrNoComments
	}
	if run == 0 {
		return false, apperr.BadRequest("an imported comment needs its run")
	}
	return ci.relink(WithImporting(ctx, run), run, id, rewrite)
}

// ImportComment writes a comment of the full import through the plugin of
// comments, without notifications.
func (s *Service) ImportComment(ctx context.Context, in ImportedComment) (int64, error) {
	ci := s.commentImporter.Load()
	if ci == nil || ci.write == nil || !s.pluginOn(ci.pluginID) {
		return 0, ErrNoComments
	}
	if in.Run == 0 {
		return 0, apperr.BadRequest("an imported comment needs its run")
	}
	return ci.write(WithImporting(ctx, in.Run), in)
}
