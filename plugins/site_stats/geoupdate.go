package site_stats

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/audit"
	"github.com/mtsonline/enterprisewiki/internal/geodb"
)

// The monthly update of the databases of IP ranges (decision of the
// project owner of 13.12.2026): off by default; the administration
// switches it on in the plugin's settings (geo_update). The job looks
// every few hours and fetches a kind again when its file is older than
// geoUpdateAge, only from download.db-ip.com, checked before it is used
// (internal/geodb). A failed fetch keeps the database in use. Nothing of
// the wiki is sent: only the file is requested.

const (
	// geoUpdateEvery is how often the job looks.
	geoUpdateEvery = 6 * time.Hour
	// geoUpdateAge is how old a fetched database may get before it is
	// fetched again (DB-IP publishes once a month).
	geoUpdateAge = 25 * 24 * time.Hour
	// geoSourcesTTL is how long the sources fetched by the update are
	// reused before they are read from the table again (other nodes of a
	// cluster see a new file after this at the latest).
	geoSourcesTTL = 5 * time.Minute
)

// fetchedGeo is a database fetched by the update.
type fetchedGeo struct {
	hash, month string
	at          time.Time
}

// geoSources caches the fetched databases and which shipped ones exist.
type geoSources struct {
	mu      sync.Mutex
	read    time.Time
	fetched map[geodb.Kind]fetchedGeo
	shipped map[geodb.Kind]bool // checked once per process
}

// updatedGeo returns the databases fetched by the update, read from the
// table at most every geoSourcesTTL (the old ones when reading fails).
func (s *site) updatedGeo() map[geodb.Kind]fetchedGeo {
	s.geo.mu.Lock()
	defer s.geo.mu.Unlock()
	if s.geo.fetched != nil && time.Since(s.geo.read) < geoSourcesTTL {
		return s.geo.fetched
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	m := map[geodb.Kind]fetchedGeo{}
	rows, err := s.host.DB.Query(ctx, `SELECT kind, hash, month, fetched_at FROM plugin_stats_geo`)
	if err == nil {
		for rows.Next() {
			var k string
			var f fetchedGeo
			if err = rows.Scan(&k, &f.hash, &f.month, &f.at); err != nil {
				break
			}
			m[geodb.Kind(k)] = f
		}
		rows.Close()
		if err == nil {
			err = rows.Err()
		}
	}
	if err != nil {
		s.host.Log.Warn("statistics: the fetched databases of IP ranges cannot be read", "err", err)
		if s.geo.fetched != nil {
			return s.geo.fetched
		}
		return map[geodb.Kind]fetchedGeo{}
	}
	s.geo.fetched, s.geo.read = m, time.Now()
	return m
}

// shipped reports whether a database of kind k was shipped (checked once).
func (s *site) shipped(k geodb.Kind) bool {
	s.geo.mu.Lock()
	defer s.geo.mu.Unlock()
	if s.geo.shipped == nil {
		s.geo.shipped = map[geodb.Kind]bool{}
		for _, kind := range geodb.Kinds {
			s.geo.shipped[kind] = shippedExists(kind)
		}
	}
	return s.geo.shipped[k]
}

// shippedExists looks for the shipped database of kind k without reading it.
func shippedExists(k geodb.Kind) bool {
	name := geodb.Prefix(k) + ".mmdb"
	if _, err := shippedFS.Open("shipped/" + name); err == nil {
		return true
	}
	if k != geodb.City {
		return false
	}
	for _, dir := range shippedCityDirs() {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			return true
		}
	}
	return false
}

// updateGeo is the job of the update: nothing unless the administration
// switched it on; then every kind whose fetched file is older than
// geoUpdateAge (or that has none) is fetched again.
func (s *site) updateGeo(ctx context.Context) error {
	if on, _ := s.host.Settings()["geo_update"].(bool); !on {
		return nil
	}
	return s.fetchGeo(ctx, time.Now())
}

// fetchGeo fetches the kinds that are due at now; a failure of one kind is
// logged and the others go on (its old database stays in use).
func (s *site) fetchGeo(ctx context.Context, now time.Time) error {
	fetched := s.updatedGeo()
	var firstErr error
	for _, k := range geodb.Kinds {
		if f, ok := fetched[k]; ok && now.Sub(f.at) < geoUpdateAge {
			continue
		}
		data, month, err := geodb.Fetch(ctx, k, now)
		if err == nil {
			err = s.storeGeo(ctx, k, data, month)
		}
		if err != nil {
			s.host.Log.Warn("statistics: a database of IP ranges was not updated", "kind", k, "err", err)
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	s.geo.mu.Lock()
	s.geo.fetched = nil // read again
	s.geo.mu.Unlock()
	return firstErr
}

// storeGeo keeps a checked database in the file store and records it with
// its audit entry in one transaction.
func (s *site) storeGeo(ctx context.Context, k geodb.Kind, data []byte, month string) error {
	f, err := s.host.Files.PutLimited(ctx, bytes.NewReader(data), geodb.Prefix(k)+".mmdb", geodb.MaxBytes)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, s.host.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO plugin_stats_geo (kind, hash, month, fetched_at) VALUES ($1, $2, $3, now())
			ON CONFLICT (kind) DO UPDATE SET hash = EXCLUDED.hash, month = EXCLUDED.month, fetched_at = EXCLUDED.fetched_at`, string(k), f.Hash, month); err != nil {
			return err
		}
		return audit.Log(ctx, tx, "site.stats.geo.updated", "plugin", 0, nil, map[string]any{"kind": string(k), "month": month, "file": f.Hash, "source": geodb.Host})
	})
}
