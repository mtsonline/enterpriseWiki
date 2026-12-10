package storage

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/mtsonline/enterprisewiki/internal/db"
	"github.com/mtsonline/enterprisewiki/internal/limits"
)

// Quota is the upload quota of an account on a site (decisions of the
// project owner, 09.12.2026): the files the account uploaded first count
// with their size (a file stored already costs nothing), until the wiki
// deletes them as unreferenced. Limit 0 means no limit.
type Quota struct {
	UsedBytes  int64 `json:"used_bytes"`
	LimitBytes int64 `json:"limit_bytes"`
	// Source: where the limit comes from: account, role or default.
	Source string `json:"source"`
}

// quotaSQL reads the account's own quota and those of its roles on the
// site (directly and through groups): a role with 0 (no limit) wins, else
// the largest role value.
const quotaSQL = `SELECT u.upload_quota_mb,
		COALESCE(bool_or(r.upload_quota_mb = 0), false), max(r.upload_quota_mb),
		(SELECT COALESCE(sum(size), 0) FROM files WHERE created_by = u.id)
	FROM users u
	LEFT JOIN roles r ON r.upload_quota_mb IS NOT NULL AND (
		r.id IN (SELECT role_id FROM user_roles WHERE user_id = u.id) OR
		r.id IN (SELECT gr.role_id FROM group_roles gr JOIN user_groups ug ON ug.group_id = gr.group_id WHERE ug.user_id = u.id))
	WHERE u.id = $1
	GROUP BY u.id, u.upload_quota_mb`

// QuotaOf returns the quota and use of the account uid (q: the site's
// pool or a transaction). An account that does not exist has none.
func (s *Store) QuotaOf(ctx context.Context, q db.Querier, uid int64) (*Quota, error) {
	var own, roleFree *int64
	var unlimitedRole bool
	var used int64
	err := q.QueryRow(ctx, quotaSQL, uid).Scan(&own, &unlimitedRole, &roleFree, &used)
	if errors.Is(err, pgx.ErrNoRows) {
		return &Quota{Source: "default"}, nil
	}
	if err != nil {
		return nil, err
	}
	out := &Quota{UsedBytes: used}
	switch {
	case own != nil:
		out.LimitBytes, out.Source = *own<<20, "account"
	case unlimitedRole:
		out.Source = "role"
	case roleFree != nil:
		out.LimitBytes, out.Source = *roleFree<<20, "role"
	default:
		out.LimitBytes, out.Source = limits.Value(s.cfg.Get(), limits.UploadQuotaMB)<<20, "default"
	}
	return out, nil
}
