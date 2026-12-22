package content

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/apperr"
)

// ErrNoRedirects is the answer of ImportRedirect without the plugin that
// keeps redirects (site.seo) on.
var ErrNoRedirects = errors.New("redirects are not available in this wiki")

// ImportedRedirect is a redirect of the full import: the path of an old
// address of the source to an imported element or category.
type ImportedRedirect struct {
	Run        int64
	From       string
	ElementID  int64
	CategoryID int64
	// Test: checks only (the targets do not exist yet)
	Test bool
	InTx func(ctx context.Context, tx pgx.Tx, id int64) error
}

// RedirectImporter writes an imported redirect; the plugin that keeps
// redirects sets it.
type RedirectImporter func(ctx context.Context, in ImportedRedirect) error

// redirectImporter is the writer of imported redirects and its plugin.
type redirectImporter struct {
	pluginID string
	write    RedirectImporter
}

// SetRedirectImporter sets the writer of imported redirects (the plugin
// site.seo, when it starts).
func (s *Service) SetRedirectImporter(pluginID string, f RedirectImporter) {
	s.redirectImporter.Store(&redirectImporter{pluginID: pluginID, write: f})
}

// ImportRedirect writes a redirect of the full import through the plugin
// that keeps redirects, with the checks of one added by hand.
func (s *Service) ImportRedirect(ctx context.Context, in ImportedRedirect) error {
	ri := s.redirectImporter.Load()
	if ri == nil || ri.write == nil || !s.pluginOn(ri.pluginID) {
		return ErrNoRedirects
	}
	if in.Run == 0 {
		return apperr.BadRequest("an imported redirect needs its run")
	}
	return ri.write(WithImporting(ctx, in.Run), in)
}
