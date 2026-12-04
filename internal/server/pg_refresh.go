package server

import (
	"context"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P1-4：refresh 会话的 PG 持久化实现（022 迁移）。
// 表 ops_sessions 只存 jti，不存令牌原文；轮换/登出/改密/停用即置 revoked。

// PgRefreshPersister implements auth.RefreshPersister over ops_sessions.
type PgRefreshPersister struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ auth.RefreshPersister = (*PgRefreshPersister)(nil)

// Upsert registers a refresh token id (idempotent on rotation replay).
func (p *PgRefreshPersister) Upsert(ctx context.Context, tokenID string, userID int64, expiry time.Time) error {
	_, err := p.Pool.Exec(ctx,
		`INSERT INTO ops_sessions (refresh_jti, user_id, expires_at, revoked)
		 VALUES ($1,$2,$3,false)
		 ON CONFLICT (refresh_jti) DO UPDATE
		   SET user_id = EXCLUDED.user_id, expires_at = EXCLUDED.expires_at, revoked = false`,
		tokenID, userID, expiry)
	return err
}

// Revoke marks a registration revoked (kept for audit semantics).
func (p *PgRefreshPersister) Revoke(ctx context.Context, tokenID string) error {
	_, err := p.Pool.Exec(ctx, `UPDATE ops_sessions SET revoked=true WHERE refresh_jti=$1`, tokenID)
	return err
}

// RevokeByUser revokes every registration of one user (改密/停用/删号).
func (p *PgRefreshPersister) RevokeByUser(ctx context.Context, userID int64) error {
	_, err := p.Pool.Exec(ctx,
		`UPDATE ops_sessions SET revoked=true WHERE user_id=$1 AND NOT revoked`, userID)
	return err
}

// Valid reports whether the registration exists, is unexpired and unrevoked.
func (p *PgRefreshPersister) Valid(ctx context.Context, tokenID string) (bool, error) {
	var ok bool
	err := p.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM ops_sessions
		   WHERE refresh_jti=$1 AND NOT revoked AND expires_at > now())`, tokenID).Scan(&ok)
	return ok, err
}

// Sweep deletes expired rows (called from the 5-minute token sweep loop).
func (p *PgRefreshPersister) Sweep(ctx context.Context, before time.Time) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM ops_sessions WHERE expires_at < $1`, before)
	return err
}

// LoadActive returns unexpired, unrevoked registrations for startup restore.
func (p *PgRefreshPersister) LoadActive(ctx context.Context) ([]auth.RefreshRecord, error) {
	rows, err := p.Pool.Query(ctx,
		`SELECT refresh_jti, user_id, expires_at FROM ops_sessions
		  WHERE NOT revoked AND expires_at > now()`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.RefreshRecord
	for rows.Next() {
		var r auth.RefreshRecord
		if err := rows.Scan(&r.TokenID, &r.UserID, &r.Expiry); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
