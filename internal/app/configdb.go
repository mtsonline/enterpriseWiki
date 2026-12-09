package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/mtsonline/enterprisewiki/internal/config"
	"github.com/mtsonline/enterprisewiki/internal/secrets"
)

// configBackend keeps the settings of one scope (the instance or a site)
// in the shared schema (table config_documents, see internal/config).
type configBackend struct {
	pool  *pgxpool.Pool
	scope string
	// box seals the secrets of the document (passwords, client secrets)
	// in the mode of the vault, bound to the scope and their place
	box *secrets.Box
}

func (b configBackend) aad(path string) string { return configAAD(b.scope, path) }

// configAAD binds a sealed value to its document and place, so that it
// cannot be moved to another setting or another site.
func configAAD(scope, path string) string { return "config_documents:" + scope + ":" + path }

// The vault counts the secrets of the settings documents and stores them
// in its current mode on a rewrap, like those of the registered columns.
func init() {
	secrets.RegisterDocuments(secrets.Documents{Name: "config_documents", Count: countConfigSecrets, Rewrap: rewrapConfigSecrets})
}

func countConfigSecrets(ctx context.Context, q secrets.DB) (secrets.Stats, error) {
	var st secrets.Stats
	rows, err := q.Query(ctx, `SELECT doc FROM config_documents`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return st, err
		}
		doc, err := config.DecodeDocument(raw)
		if err != nil {
			return st, err
		}
		_ = config.MapSecrets(doc, func(_, v string) (string, error) { st.Add([]byte(v)); return v, nil })
	}
	return st, rows.Err()
}

// rewrapConfigSecrets seals the secrets of every settings document in the
// current mode. A changed document gets a new version, so that every node
// reloads it and a save that read the old one is refused, not lost.
func rewrapConfigSecrets(ctx context.Context, q secrets.DB, b *secrets.Box) (int, error) {
	type item struct {
		scope   string
		raw     []byte
		version int64
	}
	rows, err := q.Query(ctx, `SELECT scope, doc, version FROM config_documents ORDER BY scope`)
	if err != nil {
		return 0, err
	}
	var list []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.scope, &it.raw, &it.version); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	for _, it := range list {
		doc, err := config.DecodeDocument(it.raw)
		if err != nil {
			return n, err
		}
		changed := 0
		err = config.MapSecrets(doc, func(path, v string) (string, error) {
			aad := configAAD(it.scope, path)
			plain, err := b.OpenString(v, aad)
			if err != nil {
				return "", fmt.Errorf("%s %s: %w", it.scope, path, err)
			}
			out, err := b.SealString(plain, aad)
			if err == nil && out != v {
				changed++
			}
			return out, err
		})
		if err != nil {
			return n, err
		}
		if changed == 0 {
			continue
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			return n, err
		}
		tag, err := q.Exec(ctx, `WITH s AS (UPDATE config_documents SET doc=$2, version=version+1, changed_at=now()
			WHERE scope=$1 AND version=$3 RETURNING scope, version)
			SELECT pg_notify('`+configChannel+`', s.scope || ':' || s.version) FROM s`, it.scope, raw, it.version)
		if err != nil {
			return n, err
		}
		if tag.RowsAffected() == 0 {
			return n, config.ErrConflict
		}
		n += changed
	}
	return n, nil
}

// instanceScope and siteScope name the documents.
const instanceScope = "instance"

func siteScope(site string) string { return "site:" + site }

func (b configBackend) Load(ctx context.Context) (map[string]any, int64, error) {
	var raw []byte
	var version int64
	err := b.pool.QueryRow(ctx, `SELECT doc, version FROM config_documents WHERE scope=$1`, b.scope).Scan(&raw, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return map[string]any{}, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	doc, err := config.DecodeDocument(raw)
	if err != nil {
		return nil, 0, err
	}
	err = config.MapSecrets(doc, func(path, v string) (string, error) { return b.box.OpenString(v, b.aad(path)) })
	return doc, version, err
}

func (b configBackend) Save(ctx context.Context, doc map[string]any, version int64) (int64, error) {
	sealed, _ := config.DeepCopy(doc).(map[string]any)
	if err := config.MapSecrets(sealed, func(path, v string) (string, error) { return b.box.SealString(v, b.aad(path)) }); err != nil {
		return 0, err
	}
	raw, err := json.Marshal(sealed)
	if err != nil {
		return 0, err
	}
	// the document and the notification of the other processes are one
	// statement, so one transaction: the notification goes out with the
	// commit and only then (see ListenConfig)
	var nv int64
	if version == 0 {
		err = b.pool.QueryRow(ctx, `WITH s AS (INSERT INTO config_documents(scope, doc, version) VALUES ($1,$2,1)
			ON CONFLICT (scope) DO NOTHING RETURNING scope, version)
			SELECT version FROM s, pg_notify('`+configChannel+`', s.scope || ':' || s.version)`, b.scope, raw).Scan(&nv)
	} else {
		err = b.pool.QueryRow(ctx, `WITH s AS (UPDATE config_documents SET doc=$2, version=version+1, changed_at=now()
			WHERE scope=$1 AND version=$3 RETURNING scope, version)
			SELECT version FROM s, pg_notify('`+configChannel+`', s.scope || ':' || s.version)`, b.scope, raw, version).Scan(&nv)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, config.ErrConflict
	}
	return nv, err
}

func (b configBackend) Version(ctx context.Context) (int64, error) {
	var v int64
	err := b.pool.QueryRow(ctx, `SELECT version FROM config_documents WHERE scope=$1`, b.scope).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	return v, err
}

// ConfigNode is a node and the fingerprint of its fixed values.
type ConfigNode struct {
	Node    string    `json:"node"`
	FileSum string    `json:"file_sum"`
	SeenAt  time.Time `json:"seen_at"`
}

// configNodesShown: nodes that reported within this time count as running.
const configNodesShown = 10 * time.Minute

// configScope names the settings document of the site.
func (a *App) configScope() string {
	if a.Site == "main" {
		return instanceScope
	}
	return siteScope(a.Site)
}

// nodeName names this node: its host and the address it listens on.
func (a *App) nodeName() string { return nodeNameOf(a.Config.Get()) }

// nodeNameOf names the node of the configuration c (config_nodes).
func nodeNameOf(c *config.Config) string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "unknown"
	}
	n := host + " " + c.Server.Listen
	if len(n) > 200 {
		n = n[:200]
	}
	return n
}

// ReportConfig records the fingerprint of the fixed values of this node
// (see table config_nodes) and removes entries of nodes gone for a day.
func (a *App) ReportConfig(ctx context.Context) error {
	sum, err := a.Config.FileSum()
	if err != nil {
		return err
	}
	if _, err := a.Instance.Shared.Exec(ctx, `INSERT INTO config_nodes(node, scope, file_sum) VALUES ($1,$2,$3)
		ON CONFLICT (scope, node) DO UPDATE SET file_sum=EXCLUDED.file_sum, seen_at=now()`, a.nodeName(), a.configScope(), sum); err != nil {
		return err
	}
	_, err = a.Instance.Shared.Exec(ctx, `DELETE FROM config_nodes WHERE seen_at < now() - interval '1 day'`)
	return err
}

// ConfigNodes lists the nodes of the site that reported lately, with the
// fingerprints of their fixed values (at most 1000).
func (a *App) ConfigNodes(ctx context.Context) ([]ConfigNode, error) {
	rows, err := a.Instance.Shared.Query(ctx, `SELECT node, file_sum, seen_at FROM config_nodes
		WHERE scope=$1 AND seen_at > now() - make_interval(secs => $2) ORDER BY node LIMIT 1000`, a.configScope(), configNodesShown.Seconds())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ConfigNode])
}
