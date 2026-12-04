package auth

import (
	"context"
	"errors"
	"testing"
	"time"
)

// 阶段十七 P1-4：refresh 会话持久化（内存热路径 + 可选 PG 后端）。

type fakePersister struct {
	rows    map[string]RefreshRecord
	revoked map[string]bool
	sweeps  int
	fail    error
}

func newFakePersister() *fakePersister {
	return &fakePersister{rows: map[string]RefreshRecord{}, revoked: map[string]bool{}}
}

func (f *fakePersister) Upsert(_ context.Context, tokenID string, userID int64, expiry time.Time) error {
	if f.fail != nil {
		return f.fail
	}
	f.rows[tokenID] = RefreshRecord{TokenID: tokenID, UserID: userID, Expiry: expiry}
	f.revoked[tokenID] = false
	return nil
}

func (f *fakePersister) Revoke(_ context.Context, tokenID string) error {
	if f.fail != nil {
		return f.fail
	}
	f.revoked[tokenID] = true
	return nil
}

func (f *fakePersister) RevokeByUser(_ context.Context, userID int64) error {
	if f.fail != nil {
		return f.fail
	}
	for id, r := range f.rows {
		if r.UserID == userID {
			f.revoked[id] = true
		}
	}
	return nil
}

func (f *fakePersister) Valid(_ context.Context, tokenID string) (bool, error) {
	if f.fail != nil {
		return false, f.fail
	}
	r, ok := f.rows[tokenID]
	return ok && !f.revoked[tokenID] && r.Expiry.After(time.Now()), nil
}

func (f *fakePersister) Sweep(_ context.Context, before time.Time) error {
	f.sweeps++
	return nil
}

func (f *fakePersister) LoadActive(_ context.Context) ([]RefreshRecord, error) {
	var out []RefreshRecord
	for id, r := range f.rows {
		if !f.revoked[id] && r.Expiry.After(time.Now()) {
			out = append(out, r)
		}
	}
	return out, nil
}

func newPersistTestStore(t *testing.T) (*JWTManager, *RefreshStore, *fakePersister) {
	t.Helper()
	mgr := NewJWTManager(make([]byte, 32), 15*time.Minute, 7*24*time.Hour)
	store := NewRefreshStore(mgr)
	p := newFakePersister()
	store.SetPersister(p)
	return mgr, store, p
}

func TestRefreshSavePersists(t *testing.T) {
	mgr, store, p := newPersistTestStore(t)
	token, _ := mgr.IssueRefreshToken(7, "alice", "系统管理员")
	store.Save(token, 7)
	if len(p.rows) != 1 {
		t.Fatalf("persisted rows = %d, want 1", len(p.rows))
	}
	for _, r := range p.rows {
		if r.UserID != 7 {
			t.Errorf("user = %d, want 7", r.UserID)
		}
	}
}

func TestRefreshRevokePersists(t *testing.T) {
	mgr, store, p := newPersistTestStore(t)
	token, _ := mgr.IssueRefreshToken(7, "alice", "admin")
	store.Save(token, 7)
	store.Revoke(token)
	for id := range p.rows {
		if !p.revoked[id] {
			t.Error("Revoke 未持久化吊销标记")
		}
	}
	if store.IsValid(refreshID(t, mgr, token)) {
		t.Error("吊销后 IsValid 应为 false")
	}
}

func TestRefreshRevokeByUserPersists(t *testing.T) {
	mgr, store, p := newPersistTestStore(t)
	for i := 0; i < 2; i++ {
		token, _ := mgr.IssueRefreshToken(7, "alice", "admin")
		store.Save(token, 7)
	}
	store.RevokeByUser(7)
	for id := range p.rows {
		if !p.revoked[id] {
			t.Error("RevokeByUser 未持久化")
		}
	}
}

func TestRefreshSweepPropagates(t *testing.T) {
	_, store, p := newPersistTestStore(t)
	store.Sweep(time.Now())
	if p.sweeps != 1 {
		t.Errorf("sweeps = %d, want 1", p.sweeps)
	}
}

// IsValid 以 DB 为准：DB 已吊销（内存仍有）→ false。
func TestRefreshIsValidPrefersPersister(t *testing.T) {
	mgr, store, p := newPersistTestStore(t)
	token, _ := mgr.IssueRefreshToken(7, "alice", "admin")
	store.Save(token, 7)
	id := refreshID(t, mgr, token)
	p.revoked[id] = true // 模拟另一实例吊销
	if store.IsValid(id) {
		t.Error("DB 吊销应优先于内存（多实例共享吊销名单）")
	}
}

// DB 故障回退内存，登录链路不因持久层抖动而全断。
func TestRefreshIsValidFallsBackOnDBError(t *testing.T) {
	mgr, store, p := newPersistTestStore(t)
	token, _ := mgr.IssueRefreshToken(7, "alice", "admin")
	store.Save(token, 7)
	id := refreshID(t, mgr, token)
	p.fail = errors.New("db down")
	if !store.IsValid(id) {
		t.Error("DB 故障时应回退内存判定")
	}
}

// 重启恢复：新进程从持久层载回未过期未吊销的登记。
func TestRefreshRestoreRepopulates(t *testing.T) {
	mgr, store, _ := newPersistTestStore(t)
	token, _ := mgr.IssueRefreshToken(7, "alice", "admin")
	store.Save(token, 7)
	id := refreshID(t, mgr, token)

	// 模拟重启：同一持久层，新内存 store
	mgr2 := mgr // 同密钥即可验签
	store2 := NewRefreshStore(mgr2)
	store2.SetPersister(store.persister)
	if err := store2.Restore(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !store2.IsValid(id) {
		t.Error("重启恢复后 refresh 登记应有效")
	}
}

func refreshID(t *testing.T, mgr *JWTManager, token string) string {
	t.Helper()
	claims, err := mgr.Verify(token)
	if err != nil {
		t.Fatal(err)
	}
	return claims.ID
}
