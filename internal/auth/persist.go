package auth

import (
	"context"
	"log"
	"time"
)

// 阶段十七 P1-4：refresh 会话持久化。
// RefreshStore 内存表是热路径；Persister 是可选的 PG 后端：
//   • Save/Revoke 双写（内存 + PG）；
//   • IsValid 优先查 PG（多实例共享吊销名单），DB 故障回退内存；
//   • 启动 Restore 把未过期未吊销的登记载回内存；
//   • Sweep 同步清理 PG 过期行。

// RefreshRecord is one persisted refresh-token registration.
type RefreshRecord struct {
	TokenID string
	UserID  int64
	Expiry  time.Time
}

// RefreshPersister persists refresh-token registrations and revocations.
// Implemented by server.PgRefreshPersister (pgx); nil persister keeps the
// original memory-only behavior.
type RefreshPersister interface {
	Upsert(ctx context.Context, tokenID string, userID int64, expiry time.Time) error
	Revoke(ctx context.Context, tokenID string) error
	RevokeByUser(ctx context.Context, userID int64) error
	Valid(ctx context.Context, tokenID string) (bool, error)
	Sweep(ctx context.Context, before time.Time) error
	LoadActive(ctx context.Context) ([]RefreshRecord, error)
}

// SetPersister wires the optional persistence backend (call before serving).
func (s *RefreshStore) SetPersister(p RefreshPersister) {
	s.mu.Lock()
	s.persister = p
	s.mu.Unlock()
}

// AccessRevoker persists access-token revocations (阶段十八，028 迁移).
// Implemented by server.PgAccessRevoker; nil keeps the original memory-only
// behavior. Access tokens are short-lived, so expired rows are swept rather
// than kept for audit.
type AccessRevoker interface {
	Revoke(ctx context.Context, tokenID string, expiresAt time.Time) error
	Revoked(ctx context.Context, tokenID string) (bool, error)
	Sweep(ctx context.Context, before time.Time) error
}

// Restore loads unexpired, non-revoked registrations back into memory so a
// platform restart does not log every user out.
func (s *RefreshStore) Restore(ctx context.Context) error {
	s.mu.RLock()
	p := s.persister
	s.mu.RUnlock()
	if p == nil {
		return nil
	}
	records, err := p.LoadActive(ctx)
	if err != nil {
		return err
	}
	s.mu.Lock()
	for _, r := range records {
		s.valid[r.TokenID] = &refreshEntry{userID: r.UserID, expiry: r.Expiry}
	}
	s.enforceCapacityLocked()
	s.mu.Unlock()
	return nil
}

// persist writes one registration through the persister (errors are logged,
// never blocking login: the in-memory entry still works for this process).
func (s *RefreshStore) persist(tokenID string, userID int64, expiry time.Time) {
	s.mu.RLock()
	p := s.persister
	s.mu.RUnlock()
	if p == nil {
		return
	}
	if err := p.Upsert(context.Background(), tokenID, userID, expiry); err != nil {
		log.Printf("refresh persist %s: %v", tokenID, err)
	}
}

func (s *RefreshStore) persistRevoke(tokenID string) {
	s.mu.RLock()
	p := s.persister
	s.mu.RUnlock()
	if p == nil {
		return
	}
	if err := p.Revoke(context.Background(), tokenID); err != nil {
		log.Printf("refresh revoke persist %s: %v", tokenID, err)
	}
}

func (s *RefreshStore) persistRevokeByUser(userID int64) {
	s.mu.RLock()
	p := s.persister
	s.mu.RUnlock()
	if p == nil {
		return
	}
	if err := p.RevokeByUser(context.Background(), userID); err != nil {
		log.Printf("refresh revoke-by-user persist %d: %v", userID, err)
	}
}
