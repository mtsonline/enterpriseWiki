package sdkplugins

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/sdk/pkg"
)

// OfficialPackageKeys are the project's keys for packages of SDK plugins
// (plan P5b): a package signed with one is official, a partner's key
// endorsed by one is verified. The project owner makes the key of the
// project on his own computer; only its public part comes here. Until then
// the list is empty and no package is official or verified.
var OfficialPackageKeys []pkg.PublicKey

// PackageKey is a key of the organization for packages (level
// organization), kept in the shared schema for the whole instance.
type PackageKey struct {
	KeyID     string    `json:"key_id"`
	PublicKey string    `json:"public_key"`
	Name      string    `json:"name"`
	AddedAt   time.Time `json:"added_at"`
	AddedBy   *int64    `json:"added_by,omitempty"`
}

// PackageKeys lists the keys of the organization, by name.
func PackageKeys(ctx context.Context, q db.Querier) ([]PackageKey, error) {
	rows, err := q.Query(ctx, `SELECT key_id, public_key, name, added_at, added_by FROM sdk_package_keys ORDER BY name, key_id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (PackageKey, error) {
		var k PackageKey
		err := row.Scan(&k.KeyID, &k.PublicKey, &k.Name, &k.AddedAt, &k.AddedBy)
		return k, err
	})
}

// PackageTrust is what this wiki trusts when it reads a package at now:
// the project's keys and the keys of the organization (q reaches the
// shared schema).
func PackageTrust(ctx context.Context, q db.Querier, now time.Time) (pkg.Trust, error) {
	ks, err := PackageKeys(ctx, q)
	if err != nil {
		return pkg.Trust{}, err
	}
	org := make([]pkg.PublicKey, 0, len(ks))
	for _, k := range ks {
		pk, err := pkg.ParsePublicKey(k.PublicKey)
		if err != nil || pk.ID() != k.KeyID {
			// stored only after the same check: a changed row is an error, never a key
			return pkg.Trust{}, fmt.Errorf("sdkplugins: the key %s of the organization cannot be read", k.KeyID)
		}
		org = append(org, pk)
	}
	revoked, err := Revocations(ctx, q)
	if err != nil {
		return pkg.Trust{}, err
	}
	return pkg.Trust{Official: OfficialPackageKeys, Organization: org, Now: now, Revoked: revoked}, nil
}

// Revocations is the newest revocation list of the project the wiki took
// (nil: none), its signature checked again: a changed row is an error,
// never a list.
func Revocations(ctx context.Context, q db.Querier) (*pkg.Revocations, error) {
	var b []byte
	err := q.QueryRow(ctx, `SELECT list FROM sdk_revocations WHERE id = 1`).Scan(&b)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	r, err := pkg.ParseRevocations(b, OfficialPackageKeys)
	if err != nil {
		return nil, fmt.Errorf("sdkplugins: the stored revocation list does not hold: %w", err)
	}
	return r, nil
}
