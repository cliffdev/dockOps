package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 阶段十八：access token 吊销持久化（028 迁移）。
// SessionStore 内存表是热路径；AccessRevoker 是可选 PG 后端：
//   • RevokeAccess 双写（内存 + PG）；
//   • IsRevoked 先查内存，未命中再查 PG（重启/多实例共享吊销名单）；
//   • DB 故障回退内存，不因吊销表不可用放开请求；
//   • Sweep 清理过期内存条目与 PG 行。

type fakeAccessRevoker struct {
	revoked map[string]time.Time
	err     error

	revokeCalls int
	lookupCalls int
	sweepCalls  int
}

func newFakeAccessRevoker() *fakeAccessRevoker {
	return &fakeAccessRevoker{revoked: make(map[string]time.Time)}
}

func (f *fakeAccessRevoker) Revoke(_ context.Context, tokenID string, expiresAt time.Time) error {
	f.revokeCalls++
	if f.err != nil {
		return f.err
	}
	f.revoked[tokenID] = expiresAt
	return nil
}

func (f *fakeAccessRevoker) Revoked(_ context.Context, tokenID string) (bool, error) {
	f.lookupCalls++
	if f.err != nil {
		return false, f.err
	}
	exp, ok := f.revoked[tokenID]
	return ok && time.Now().Before(exp), nil
}

func (f *fakeAccessRevoker) Sweep(_ context.Context, before time.Time) error {
	f.sweepCalls++
	for id, exp := range f.revoked {
		if exp.Before(before) {
			delete(f.revoked, id)
		}
	}
	return f.err
}

func accessTokenID(t *testing.T, mgr *JWTManager) (string, time.Time) {
	t.Helper()
	tok, err := mgr.IssueAccessToken(1, "u", "r")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := mgr.Verify(tok)
	if err != nil {
		t.Fatal(err)
	}
	return claims.ID, claims.ExpiresAt.Time
}

// 吊销写入持久化后端；新 SessionStore（模拟重启）只查 DB 也能拒绝。
func TestSessionAccessRevocationPersistsAcrossRestart(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	id, exp := accessTokenID(t, mgr)

	revoker := newFakeAccessRevoker()
	store := NewSessionStore(NewRefreshStore(mgr))
	store.SetAccessRevoker(revoker)
	store.RevokeAccess(id, exp)

	if revoker.revokeCalls != 1 {
		t.Fatalf("persist revoke calls = %d, want 1", revoker.revokeCalls)
	}
	if !store.IsRevoked(id) {
		t.Error("吊销后当前进程应拒绝")
	}

	// 重启：内存为空，IsRevoked 必须查持久化后端。
	restarted := NewSessionStore(NewRefreshStore(mgr))
	restarted.SetAccessRevoker(revoker)
	if !restarted.IsRevoked(id) {
		t.Error("重启后仍应从持久化吊销名单拒绝")
	}
}

// DB 故障：回退内存判断；内存未命中时返回 false（不放开已确认的内存吊销）。
func TestSessionAccessRevokedFallsBackOnDBError(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	id, exp := accessTokenID(t, mgr)

	store := NewSessionStore(NewRefreshStore(mgr))
	store.RevokeAccess(id, exp) // 无持久化后端，仅内存

	revoker := newFakeAccessRevoker()
	revoker.err = errors.New("db down")
	store.SetAccessRevoker(revoker)

	if !store.IsRevoked(id) {
		t.Error("DB 故障时应回退内存并拒绝")
	}
	// 内存未命中 + DB 故障 → 不误判为已吊销（JWT 验签仍是边界）。
	if store.IsRevoked("unknown-jti") {
		t.Error("未知 jti 且 DB 故障时不应报告已吊销")
	}
}

// 未吊销结果按 access TTL 缓存：同一 jti 的重复请求只查一次库。
func TestSessionAccessRevokedCachesDBMiss(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	id, _ := accessTokenID(t, mgr)
	revoker := newFakeAccessRevoker()
	store := NewSessionStore(NewRefreshStore(mgr))
	store.SetAccessRevoker(revoker)

	if store.IsRevoked(id) {
		t.Fatal("新令牌不应被吊销")
	}
	if store.IsRevoked(id) {
		t.Fatal("新令牌不应被吊销")
	}
	if revoker.lookupCalls != 1 {
		t.Errorf("DB lookup calls = %d, want 1（第二次命中负缓存）", revoker.lookupCalls)
	}
}

// 过期条目：内存判断按 expires_at 失效，Sweep 同时清理内存与 DB。
func TestSessionAccessRevocationExpiryAndSweep(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	store := NewSessionStore(NewRefreshStore(mgr))
	revoker := newFakeAccessRevoker()
	store.SetAccessRevoker(revoker)

	store.RevokeAccess("expired-jti", time.Now().Add(-time.Minute))
	if store.IsRevoked("expired-jti") {
		t.Error("已过期的吊销记录不应生效")
	}

	store.RevokeAccess("live-jti", time.Now().Add(time.Hour))
	if !store.IsRevoked("live-jti") {
		t.Error("未过期的吊销记录应生效")
	}

	store.Sweep(time.Now())
	if revoker.sweepCalls != 1 {
		t.Errorf("persist sweep calls = %d, want 1", revoker.sweepCalls)
	}
	if _, ok := revoker.revoked["expired-jti"]; ok {
		t.Error("Sweep 应删除过期持久化记录")
	}
	if _, ok := revoker.revoked["live-jti"]; !ok {
		t.Error("Sweep 不应删除未过期记录")
	}
	// 内存 live 条目仍在：仍应拒绝。
	if !store.IsRevoked("live-jti") {
		t.Error("live jti 在 sweep 后仍应拒绝")
	}
}
