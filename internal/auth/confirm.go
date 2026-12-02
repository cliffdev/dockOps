package auth

import (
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
	revoked map[string]bool // revoked access token IDs
	refresh *RefreshStore
}

// NewSessionStore creates a session store.
func NewSessionStore(refresh *RefreshStore) *SessionStore {
	return &SessionStore{revoked: make(map[string]bool), refresh: refresh}
}

// RevokeAccess marks an access token as revoked.
func (s *SessionStore) RevokeAccess(tokenID string) {
	s.mu.Lock()
	s.revoked[tokenID] = true
	s.mu.Unlock()
}

// IsRevoked checks if an access token has been revoked.
func (s *SessionStore) IsRevoked(tokenID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.revoked[tokenID]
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
		s.RevokeAccess(claims.ID)
	}
	s.RevokeRefresh(refreshToken)
}

// Sweep 清理底层 refresh 表中的过期记录（M5 后台清理入口）。
func (s *SessionStore) Sweep(now time.Time) {
	if s.refresh != nil {
		s.refresh.Sweep(now)
	}
}

// Context is used to pass auth info through the request pipeline.
type ContextKey string

const (
	UserContextKey ContextKey = "user"
)
