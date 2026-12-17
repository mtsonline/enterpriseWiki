package site_stats

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/coreplugin"
)

// TestKeepViewKeepsAll: everything of a page shown is kept, also when the
// counts are full already (before, the properties of the page and the
// visit were left out then), and a hit for the analytics of SDK plugins
// only while a plugin receives them, with the reader only where named.
func TestKeepViewKeepsAll(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("limits:\n  site.stats.pending: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	wanted := false
	an := &coreplugin.Analytics{}
	an.SetSink(func() bool { return wanted }, func(context.Context, pgx.Tx, []coreplugin.AnalyticsHit) error { return nil })
	s := newSite(&coreplugin.Host{Config: cfg, Analytics: an})
	k := key{"2026-12-17", "element", 7, "user"}
	page := []pageDimKey{{"2026-12-17", "element", 7, dimLang, "de"}}
	if !s.keepView(k, nil, nil, page, &visit{}) {
		t.Fatal("the counts are full, but not written")
	}
	if s.counts[k] != 1 || len(s.pageDims) != 1 || len(s.visits) != 1 {
		t.Fatalf("left out: counts %v, page %v, visits %d", s.counts, s.pageDims, len(s.visits))
	}
	if len(s.hits) != 0 {
		t.Fatal("hits kept without a plugin that receives them")
	}
	wanted = true
	s.keepView(k, &read{"2026-12-17", 7, 42}, nil, nil, nil)
	s.keepView(k, nil, nil, nil, nil)
	if len(s.hits) != 2 || s.hits[0].UserID != 42 || s.hits[1].UserID != 0 || s.hits[0].Kind != "view" || s.hits[0].ObjectID != 7 || s.hits[0].At.Second() != 0 {
		t.Fatalf("the hits: %+v", s.hits)
	}
}
