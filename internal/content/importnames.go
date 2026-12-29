package content

import (
	"cmp"
	"context"
	"crypto/md5" // #nosec G501 -- an ordering key of names, no security
	"encoding/hex"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
)

// Names are listed in the order of their indexes: by their first
// ImportNamePrefix characters in byte order, then by the MD5 of the whole
// name. An index on the whole name would refuse names longer than an
// index entry may be (about 2700 bytes); the import keeps every name.
const ImportNamePrefix = 500

// ImportNameKeySQL is the order of names of the column col, as the
// indexes have it.
func ImportNameKeySQL(col string) string {
	return `(left(` + col + `, 500) COLLATE "C"), (md5(` + col + `) COLLATE "C")`
}

// ImportNameAfterSQL is the condition "col comes after the name p".
func ImportNameAfterSQL(col, p string) string {
	return `(` + ImportNameKeySQL(col) + `) > (` + ImportNameKeySQL(p+`::text`) + `)`
}

// ImportNameEqualSQL is the condition "col is the name p", in a form the
// indexes of names serve.
func ImportNameEqualSQL(col, p string) string {
	return `(left(` + col + `, 500) COLLATE "C") = (left(` + p + `::text, 500) COLLATE "C") AND (md5(` + col + `) COLLATE "C") = (md5(` + p + `::text) COLLATE "C") AND ` + col + ` = ` + p
}

// ImportNamesSQL lists the distinct names of the column imported_author
// of table after the name $1 that contain $2 (any case; empty for all), at
// most $3. It walks the index of names from one name to the next, so a
// name with many entries costs one step.
func ImportNamesSQL(table string) string {
	next := func(t string) string {
		return `(SELECT ` + t + `.imported_author FROM ` + table + ` ` + t + ` WHERE ` + t + `.imported_author IS NOT NULL AND `
	}
	return `WITH RECURSIVE n(name) AS (
			(` + next("x") + ImportNameAfterSQL("x.imported_author", "$1") + ` ORDER BY ` + ImportNameKeySQL("x.imported_author") + ` LIMIT 1))
			UNION ALL
			SELECT ` + next("y") + ImportNameAfterSQL("y.imported_author", "n.name") + ` ORDER BY ` + ImportNameKeySQL("y.imported_author") + ` LIMIT 1)
			FROM n WHERE n.name IS NOT NULL)
		SELECT name FROM n WHERE name IS NOT NULL AND ($2::text = '' OR strpos(lower(name), lower($2::text)) > 0) LIMIT $3`
}

// CompareImportNames orders two names as ImportNameKeySQL does.
func CompareImportNames(a, b string) int {
	if c := strings.Compare(namePrefix(a), namePrefix(b)); c != 0 {
		return c
	}
	return cmp.Compare(nameMD5(a), nameMD5(b))
}

func namePrefix(s string) string {
	n := 0
	for i := range s {
		if n == ImportNamePrefix {
			return s[:i]
		}
		n++
	}
	return s
}

func nameMD5(s string) string {
	sum := md5.Sum([]byte(s)) // #nosec G401 -- an ordering key, as PostgreSQL's md5()
	return hex.EncodeToString(sum[:])
}

// Names of the source without an account (decision of the project owner
// of 29.12.2026, proposal A5): the full import keeps the name of an author
// who matched no account (element_revisions.imported_author, and comments
// in their plugin). An administrator assigns such a name to an account
// later and can take that back (internal/app/importnames.go). The core
// knows the versions; plugins that keep such entries register a keeper.

// ImportNameKeeper is what a plugin keeps of authors of the source without
// an account. Names are compared byte for byte (COLLATE "C").
type ImportNameKeeper struct {
	// Kind names the entries in counts (e.g. "comments")
	Kind string
	// Names lists the distinct names after after (byte order) that
	// contain q (any case; "" for all), at most limit
	Names func(ctx context.Context, q, after string, limit int) ([]string, error)
	// Count says how many entries carry each of the names
	Count func(ctx context.Context, names []string) (map[string]int, error)
	// Assign gives the entries of name the account user (display: its
	// name) in the transaction of the assignment and keeps which ones;
	// it returns how many
	Assign func(ctx context.Context, tx pgx.Tx, assignment int64, name string, user int64, display string) (int, error)
	// Unassign gives the entries kept for the assignment the name again
	// (only those still with the account); it returns how many
	Unassign func(ctx context.Context, tx pgx.Tx, assignment int64, name string, user int64) (int, error)
}

type importNameRegistry struct {
	mu      sync.Mutex
	keepers []importNameKeeper
}

type importNameKeeper struct {
	plugin string
	ImportNameKeeper
}

// RegisterImportNames adds the keeper of a plugin; it is asked only while
// the plugin is on. A plugin set up again replaces its keeper.
func (s *Service) RegisterImportNames(pluginID string, k ImportNameKeeper) {
	s.importNames.mu.Lock()
	defer s.importNames.mu.Unlock()
	list := make([]importNameKeeper, 0, len(s.importNames.keepers)+1)
	for _, x := range s.importNames.keepers {
		if x.plugin != pluginID {
			list = append(list, x)
		}
	}
	s.importNames.keepers = append(list, importNameKeeper{pluginID, k})
}

// ImportNameKeepers returns the keepers of the plugins that are on, by
// plugin.
func (s *Service) ImportNameKeepers() map[string]ImportNameKeeper {
	s.importNames.mu.Lock()
	list := s.importNames.keepers
	s.importNames.mu.Unlock()
	out := make(map[string]ImportNameKeeper, len(list))
	for _, k := range list {
		if s.pluginOn(k.plugin) {
			out[k.plugin] = k.ImportNameKeeper
		}
	}
	return out
}
