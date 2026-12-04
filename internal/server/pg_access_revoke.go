package server

import (
	"context"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十八：access token 吊销名单的 PG 持久化实现（028 迁移）。
// 只存 jti 与过期时间，不存令牌原文；过期行由 5 分钟 Sweep 清理。

// PgAccessRevoker implements auth.AccessRevoker over ops_token_revocations.
type PgAccessRevoker struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ auth.AccessRevoker = (*PgAccessRevoker)(nil)

// Revoke upserts one jti; GREATEST keeps the later expiry if a shorter-lived
// duplicate is written (e.g. logout racing a refresh).
func (p *PgAccessRevoker) Revoke(ctx context.Context, tokenID string, expiresAt time.Time) error {
	_, err := p.Pool.Exec(ctx,
		`INSERT INTO ops_token_revocations (token_jti, expires_at)
		 VALUES ($1,$2)
		 ON CONFLICT (token_jti) DO UPDATE
		   SET expires_at = GREATEST(ops_token_revocations.expires_at, EXCLUDED.expires_at)`,
		tokenID, expiresAt)
	return err
}

// Revoked reports whether the jti is still within its revocation window.
func (p *PgAccessRevoker) Revoked(ctx context.Context, tokenID string) (bool, error) {
	var ok bool
	err := p.Pool.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM ops_token_revocations
		   WHERE token_jti=$1 AND expires_at > now())`, tokenID).Scan(&ok)
	return ok, err
}

// Sweep deletes expired revocations (called from the 5-minute token sweep).
func (p *PgAccessRevoker) Sweep(ctx context.Context, before time.Time) error {
	_, err := p.Pool.Exec(ctx, `DELETE FROM ops_token_revocations WHERE expires_at < $1`, before)
	return err
}
