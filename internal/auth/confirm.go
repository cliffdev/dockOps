package auth

import (
	"context"
	"log"
	"sync"
	"time"
)

// ConfirmService issues short-lived confirmation tokens for sensitive operations.
type ConfirmService struct {
	mu       sync.Mutex
	tokens   map[string]confirmToken
	ttl      time.Duration
	capacity int
}

type confirmToken struct {
	UserID int64
	Expiry time.Time
}

// NewConfirmService creates a confirm service with the given TTL.
func NewConfirmService(ttl time.Duration) *ConfirmService {
	return NewConfirmServiceWithCapacity(ttl, defaultTokenCapacity)
}

// NewConfirmServiceWithCapacity creates a confirm service with a capacity bound.
func NewConfirmServiceWithCapacity(ttl time.Duration, capacity int) *ConfirmService {
	if capacity <= 0 {
		capacity = defaultTokenCapacity
	}
	return &ConfirmService{tokens: make(map[string]confirmToken), ttl: ttl, capacity: capacity}
}

// Issue generates a confirm token for a user.
func (s *ConfirmService) Issue(userID int64) (string, error) {
	tok, err := generateChallengeID()
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.tokens[tok] = confirmToken{UserID: userID, Expiry: time.Now().Add(s.ttl)}
	s.enforceCapacityLocked()
	s.mu.Unlock()
	return tok, nil
}

// Sweep 清理已过期的确认令牌。
func (s *ConfirmService) Sweep(now time.Time) {
	s.mu.Lock()
	for tok, t := range s.tokens {
		if now.After(t.Expiry) {
			delete(s.tokens, tok)
		}
	}
	s.mu.Unlock()
}

func (s *ConfirmService) enforceCapacity() {
	s.mu.Lock()
	s.enforceCapacityLocked()
	s.mu.Unlock()
}

func (s *ConfirmService) enforceCapacityLocked() {
	for len(s.tokens) > s.capacity {
		var oldestTok string
		var oldest time.Time
		for tok, t := range s.tokens {
			if oldestTok == "" || t.Expiry.Before(oldest) {
				oldestTok, oldest = tok, t.Expiry
			}
		}
		delete(s.tokens, oldestTok)
	}
}

// Verify checks if a confirm token is valid for a user.
func (s *ConfirmService) Verify(token string, userID int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tokens[token]
	if !ok {
		return false
	}
	if time.Now().After(t.Expiry) {
		delete(s.tokens, token)
		return false
	}
	if t.UserID != userID {
		return false
	}
	delete(s.tokens, token) // one-time use
	return true
}

// Revoke removes a confirm token.
func (s *ConfirmService) Revoke(token string) {
	s.mu.Lock()
	delete(s.tokens, token)
	s.mu.Unlock()
}

// SessionStore tracks active sessions for logout.
type SessionStore struct {
	mu      sync.RWMutex
	revoked map[string]time.Time // revoked access token IDs → expiry（阶段十八：带过期时间）
	// checked 缓存“已查库且未吊销”的 jti → 缓存到期时间。access token 默认
	// 15 分钟，缓存到过期即可，避免每个 API 请求都走一次吊销表查询。
	checked map[string]time.Time
	refresh *RefreshStore
	// accessRevoker 是 access 吊销名单的可选持久化后端（028）。nil = 纯内存。
	accessRevoker AccessRevoker
}

// accessRevocationCacheTTL 是未吊销结果的内存缓存时长（与默认 access TTL
// 一致；token 过期后本就需要重新登录，缓存随之失效）。
const accessRevocationCacheTTL = 15 * time.Minute

// NewSessionStore creates a session store.
func NewSessionStore(refresh *RefreshStore) *SessionStore {
	return &SessionStore{
		revoked: make(map[string]time.Time),
		checked: make(map[string]time.Time),
		refresh: refresh,
	}
}

// SetAccessRevoker wires the optional access-revocation persistence backend.
func (s *SessionStore) SetAccessRevoker(p AccessRevoker) {
	s.mu.Lock()
	s.accessRevoker = p
	s.mu.Unlock()
}

// SetRefreshPersister wires the optional persistence backend (P1-4).
func (s *SessionStore) SetRefreshPersister(p RefreshPersister) {
	s.refresh.SetPersister(p)
}

// RestoreRefresh reloads unexpired refresh registrations after a restart.
func (s *SessionStore) RestoreRefresh(ctx context.Context) error {
	return s.refresh.Restore(ctx)
}

// RevokeAccess marks an access token as revoked until expiresAt, writing
// through to the persistence backend when configured.
func (s *SessionStore) RevokeAccess(tokenID string, expiresAt time.Time) {
	s.mu.Lock()
	s.revoked[tokenID] = expiresAt
	delete(s.checked, tokenID)
	p := s.accessRevoker
	s.mu.Unlock()
	if p != nil {
		if err := p.Revoke(context.Background(), tokenID, expiresAt); err != nil {
			log.Printf("access revoke persist %s: %v", tokenID, err)
		}
	}
}

// IsRevoked checks whether an access token has been revoked. Memory is the
// hot path; on a miss the persistent list is consulted so restarts and other
// instances share the revocation state. 未吊销结果按 access TTL 缓存，避免
// 每个 API 请求都访问数据库；DB 错误回退内存。
func (s *SessionStore) IsRevoked(tokenID string) bool {
	now := time.Now()
	s.mu.RLock()
	if exp, ok := s.revoked[tokenID]; ok && (exp.IsZero() || now.Before(exp)) {
		s.mu.RUnlock()
		return true
	}
	if exp, ok := s.checked[tokenID]; ok && now.Before(exp) {
		s.mu.RUnlock()
		return false
	}
	p := s.accessRevoker
	s.mu.RUnlock()
	if p == nil {
		return false
	}
	revoked, err := p.Revoked(context.Background(), tokenID)
	if err != nil {
		log.Printf("access revocation lookup: %v (fallback to memory)", err)
		return false
	}
	s.mu.Lock()
	if revoked {
		// 不知道 DB 中该行的精确过期时间，按 access TTL 保守缓存；过期后
		// 若 token 仍在有效期内会再次查库（最后 15 分钟最多多查几次）。
		s.revoked[tokenID] = now.Add(accessRevocationCacheTTL)
		delete(s.checked, tokenID)
	} else {
		s.checked[tokenID] = now.Add(accessRevocationCacheTTL)
	}
	s.mu.Unlock()
	return revoked
}

// RevokeRefresh revokes a refresh token via the RefreshStore.
func (s *SessionStore) RevokeRefresh(token string) {
	if s.refresh != nil {
		s.refresh.Revoke(token)
	}
}

// SaveRefresh registers a newly issued refresh token (rotation flow). 登录
// 路径在 LoginService.issueTokens 内登记；轮换路径签发新对后必须同样登记，
// 否则 RefreshStore 没有新令牌的 jti，下一次轮换必 401，把用户踢回登录页。
func (s *SessionStore) SaveRefresh(token string, userID int64) {
	if s.refresh != nil {
		s.refresh.Save(token, userID)
	}
}

// RevokeRefreshByUser revokes all refresh tokens for a user (disable / role change / delete).
func (s *SessionStore) RevokeRefreshByUser(userID int64) {
	if s.refresh != nil {
		s.refresh.RevokeByUser(userID)
	}
}

// IsRefreshValid reports whether a refresh token is still accepted
// (used by /auth/rotation: single-use refresh tokens).
func (s *SessionStore) IsRefreshValid(token string) bool {
	if s.refresh == nil {
		return false
	}
	claims, err := s.refresh.mgr.Verify(token)
	if err != nil || claims.Type != TokenTypeRefresh {
		return false
	}
	return s.refresh.IsValid(claims.ID)
}

// Logout revokes both access and refresh tokens.
func (s *SessionStore) Logout(accessToken, refreshToken string, mgr *JWTManager) {
	if claims, err := mgr.Verify(accessToken); err == nil {
		expiry := time.Now().Add(15 * time.Minute)
		if claims.ExpiresAt != nil {
			expiry = claims.ExpiresAt.Time
		}
		s.RevokeAccess(claims.ID, expiry)
	}
	s.RevokeRefresh(refreshToken)
}

// Sweep 清理过期记录：内存 access 吊销表、refresh 表、持久化 access 名单。
func (s *SessionStore) Sweep(now time.Time) {
	s.mu.Lock()
	for id, exp := range s.revoked {
		if !exp.IsZero() && now.After(exp) {
			delete(s.revoked, id)
		}
	}
	for id, exp := range s.checked {
		if now.After(exp) {
			delete(s.checked, id)
		}
	}
	p := s.accessRevoker
	s.mu.Unlock()
	if p != nil {
		if err := p.Sweep(context.Background(), now); err != nil {
			log.Printf("access revoke sweep persist: %v", err)
		}
	}
	if s.refresh != nil {
		s.refresh.Sweep(now)
	}
}

// Context is used to pass auth info through the request pipeline.
type ContextKey string

const (
	UserContextKey ContextKey = "user"
)
