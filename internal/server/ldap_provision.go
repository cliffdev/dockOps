package server

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/db"
	"golang.org/x/crypto/bcrypt"
)

// 阶段十七 P1-1：LDAP 首次登录建本地用户。
// 本地密码写入 32 字节随机值的 bcrypt 哈希——该账号只能经目录认证登录，
// 本地密码不可知；角色按配置默认（默认 viewer，最小权限），管理员可在
// 设置页调整。

type pgxLDAPProvisioner struct {
	Pool *db.Pool
	repo auth.UserRepository
}

// EnsureLDAPUser returns the existing local user or creates one.
func (p *pgxLDAPProvisioner) EnsureLDAPUser(ctx context.Context, email, name, roleCode string) (*auth.UserRecord, error) {
	if u, err := p.repo.GetByEmail(ctx, email); err == nil && u != nil {
		return u, nil
	}
	random := make([]byte, 32)
	if _, err := rand.Read(random); err != nil {
		return nil, fmt.Errorf("random local password: %w", err)
	}
	hash, err := bcrypt.GenerateFromPassword(random, bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}
	if roleCode == "" {
		roleCode = "viewer"
	}
	_, err = p.Pool.Exec(ctx,
		`INSERT INTO ops_users (name, email, password_hash, enabled, role_id)
		 VALUES ($1,$2,$3,true,(SELECT id FROM ops_roles WHERE code=$4))
		 ON CONFLICT (email) DO NOTHING`,
		name, email, string(hash), roleCode)
	if err != nil {
		return nil, fmt.Errorf("create ldap user: %w", err)
	}
	return p.repo.GetByEmail(ctx, email)
}
