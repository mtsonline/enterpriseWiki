package app

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/db/migrations"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// eventStore is a store on a schema of its own, with the given limits.
func eventStore(t *testing.T, lim map[string]int64) *sdkEventStore {
	t.Helper()
	url := os.Getenv("EWIKI_TEST_DATABASE_URL")
	if url == "" {
		t.Skip("EWIKI_TEST_DATABASE_URL not set")
	}
	ctx := context.Background()
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	schema := "sdkevents_" + hex.EncodeToString(b)
	pool, err := db.OpenSchema(ctx, url, 4, schema)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DROP SCHEMA `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
		pool.Close()
	})
	if _, err := db.Migrate(ctx, pool, []db.MigrationSource{{Name: "identity", Files: migrations.Identity}, {Name: "core", Files: migrations.Shared}}); err != nil {
		t.Fatal(err)
	}
	c := &config.Config{Limits: lim}
	bg, cancel := context.WithCancel(ctx)
	wg := &sync.WaitGroup{}
	t.Cleanup(func() { cancel(); wg.Wait() })
	return &sdkEventStore{pool: pool, conf: func() *config.Config { return c }, log: slog.New(slog.DiscardHandler), ctx: bg, wg: wg,
		wake: make(chan struct{})}
}

func (s *sdkEventStore) put(t *testing.T, plugin, kind string, object int64) {
	t.Helper()
	if _, err := s.pool.Exec(context.Background(), `INSERT INTO sdk_events (plugin_id, site, type, object_kind, object_id) VALUES ($1, 'main', 'core.element.updated', $2, $3)`,
		plugin, kind, object); err != nil {
		t.Fatal(err)
	}
}

// TestEventStoreClaim: oldest first; an object's later event waits for
// the earlier; a lease hands an event out once until its deadline; the
// attempts end in "failed"; a plugin never touches another's events.
func TestEventStoreClaim(t *testing.T) {
	s := eventStore(t, map[string]int64{limits.EventAckSeconds: 5, limits.EventMaxAttempts: 2})
	ctx := context.Background()
	s.put(t, "a.one", "element", 1) // 1
	s.put(t, "a.one", "element", 1) // 2: waits for 1
	s.put(t, "a.one", "element", 2) // 3
	s.put(t, "a.two", "element", 1) // 4: another plugin
	claim := func(plugin string, n int) []int64 {
		t.Helper()
		evs, err := s.Claim(ctx, plugin, n)
		if err != nil {
			t.Fatal(err)
		}
		var out []int64
		for _, e := range evs {
			out = append(out, e.GetId())
		}
		return out
	}
	base := claim("a.one", 10)
	if len(base) != 2 {
		t.Fatalf("first claim %v", base)
	}
	first, third := base[0], base[1]
	if got := claim("a.one", 10); len(got) != 0 {
		t.Fatalf("leased events handed out again: %v", got)
	}
	// another plugin can neither acknowledge nor delay them
	if err := s.Ack(ctx, "a.two", []int64{first}); err != nil {
		t.Fatal(err)
	}
	if err := s.Retry(ctx, "a.two", third, 0, "x"); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM sdk_events WHERE plugin_id = 'a.one' AND next_at > now()`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("another plugin changed the events: %d %v", n, err)
	}
	// acknowledged: the object's next event comes
	if err := s.Ack(ctx, "a.one", []int64{first}); err != nil {
		t.Fatal(err)
	}
	second := claim("a.one", 10)
	if len(second) != 1 || second[0] != first+1 {
		t.Fatalf("after the acknowledgement %v", second)
	}
	// not acknowledged in time: due again; after two deliveries failed
	if _, err := s.pool.Exec(ctx, `UPDATE sdk_events SET next_at = now() WHERE plugin_id = 'a.one'`); err != nil {
		t.Fatal(err)
	}
	if again := claim("a.one", 10); !slices.Equal(again, []int64{first + 1, third}) {
		t.Fatalf("due again %v", again)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE sdk_events SET next_at = now() WHERE plugin_id = 'a.one'`); err != nil {
		t.Fatal(err)
	}
	if got := claim("a.one", 10); len(got) != 0 {
		t.Fatalf("beyond the attempts %v", got)
	}
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM sdk_events WHERE plugin_id = 'a.one' AND state = 'failed'`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("failed %d %v", n, err)
	}
	// the other plugin still has its event
	if got := claim("a.two", 10); len(got) != 1 {
		t.Fatalf("the other plugin %v", got)
	}
}

// TestEventStoreExpire: open events older than the retention are removed
// and their types noted for a full sync, until the plugin confirms it;
// failed events stay.
func TestEventStoreExpire(t *testing.T) {
	s := eventStore(t, map[string]int64{limits.EventRetentionDays: 3})
	ctx := context.Background()
	s.put(t, "a.one", "element", 1)
	s.put(t, "a.one", "category", 2)
	s.put(t, "a.one", "element", 3)
	if _, err := s.pool.Exec(ctx, `UPDATE sdk_events SET occurred_at = now() - interval '4 days', type = 'core.category.updated' WHERE object_id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.pool.Exec(ctx, `UPDATE sdk_events SET occurred_at = now() - interval '4 days', state = 'failed' WHERE object_id = 3`); err != nil {
		t.Fatal(err)
	}
	if err := s.expire(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM sdk_events`).Scan(&left); err != nil || left != 2 {
		t.Fatalf("left %d %v", left, err)
	}
	for range 2 { // asked again on every stream
		types, err := s.Resync(ctx, "a.one", false)
		if err != nil || !slices.Equal(types, []string{"core.category.updated"}) {
			t.Fatalf("resync %v %v", types, err)
		}
	}
	if types, err := s.Resync(ctx, "a.two", false); err != nil || len(types) != 0 {
		t.Fatalf("another plugin %v %v", types, err)
	}
	if _, err := s.Resync(ctx, "a.one", true); err != nil {
		t.Fatal(err)
	}
	if types, err := s.Resync(ctx, "a.one", false); err != nil || len(types) != 0 {
		t.Fatalf("after the sync %v %v", types, err)
	}
}
