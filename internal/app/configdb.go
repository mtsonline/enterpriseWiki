package app

import (
	"context"
	"encoding/json"
	"errors"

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

func (b configBackend) aad(path string) string { return "config_documents:" + b.scope + ":" + path }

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
	var nv int64
	if version == 0 {
		err = b.pool.QueryRow(ctx, `INSERT INTO config_documents(scope, doc, version) VALUES ($1,$2,1)
			ON CONFLICT (scope) DO NOTHING RETURNING version`, b.scope, raw).Scan(&nv)
	} else {
		err = b.pool.QueryRow(ctx, `UPDATE config_documents SET doc=$2, version=version+1, changed_at=now()
			WHERE scope=$1 AND version=$3 RETURNING version`, b.scope, raw, version).Scan(&nv)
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
