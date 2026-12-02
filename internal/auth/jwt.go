package auth

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const (
	TokenTypeAccess  = "access"
	TokenTypeRefresh = "refresh"
)

// ErrAccessTokenRequired rejects refresh tokens (or untyped legacy tokens)
// presented as Bearer credentials (C6).
var ErrAccessTokenRequired = errors.New("access token required")

// Claims is the JWT payload.
type Claims struct {
	UserID   int64  `json:"uid"`
	Username string `json:"usr"`
	Role     string `json:"rol"`
	RoleCode string `json:"rcode,omitempty"`
	Type     string `json:"typ"` // access | refresh
	jwt.RegisteredClaims
}

// JWTManager issues and verifies JWT tokens.
type JWTManager struct {
	secret     []byte
	accessTTL  time.Duration
	refreshTTL time.Duration
}

// NewJWTManager creates a manager with the given HMAC secret and TTLs.
func NewJWTManager(secret []byte, accessTTL, refreshTTL time.Duration) *JWTManager {
	return &JWTManager{secret: secret, accessTTL: accessTTL, refreshTTL: refreshTTL}
}

// IssueAccessToken creates a short-lived access token.
func (m *JWTManager) IssueAccessToken(userID int64, username, role string) (string, error) {
	return m.issue(userID, username, role, "", TokenTypeAccess, m.accessTTL)
}

// IssueAccessTokenWithCode includes the stable role code in claims.
func (m *JWTManager) IssueAccessTokenWithCode(userID int64, username, role, roleCode string) (string, error) {
	return m.issue(userID, username, role, roleCode, TokenTypeAccess, m.accessTTL)
}

// IssueRefreshToken creates a long-lived refresh token.
func (m *JWTManager) IssueRefreshToken(userID int64, username, role string) (string, error) {
	return m.issue(userID, username, role, "", TokenTypeRefresh, m.refreshTTL)
}

// IssueRefreshTokenWithCode includes the stable role code in claims.
func (m *JWTManager) IssueRefreshTokenWithCode(userID int64, username, role, roleCode string) (string, error) {
	return m.issue(userID, username, role, roleCode, TokenTypeRefresh, m.refreshTTL)
}

func (m *JWTManager) issue(userID int64, username, role, roleCode, typ string, ttl time.Duration) (string, error) {
	now := time.Now()
	rnd := make([]byte, 6)
	if _, err := rand.Read(rnd); err != nil {
		return "", fmt.Errorf("generate token id: %w", err)
	}
	claims := Claims{
		UserID:   userID,
		Username: username,
		Role:     role,
		RoleCode: roleCode,
		Type:     typ,
		RegisteredClaims: jwt.RegisteredClaims{
			ID:        fmt.Sprintf("%d-%d-%s", userID, now.UnixNano(), hex.EncodeToString(rnd)),
			Subject:   username,
			IssuedAt:  jwt.NewNumericDate(now),
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(m.secret)
}

// Verify parses and validates a JWT, returning claims.
func (m *JWTManager) Verify(tokenStr string) (*Claims, error) {
	claims := &Claims{}
	_, err := jwt.ParseWithClaims(tokenStr, claims, func(t *jwt.Token) (interface{}, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, errors.New("unexpected signing method")
		}
		return m.secret, nil
	})
	if err != nil {
		return nil, fmt.Errorf("verify token: %w", err)
	}
	return claims, nil
}

// defaultTokenCapacity 是内存令牌表的默认容量上限（M5）。
// 超过后按过期时间淘汰最旧条目，防止长期运行内存无界增长。
const defaultTokenCapacity = 10000

// RefreshStore tracks refresh token IDs that are still valid (rotation: revoke old on use).
type RefreshStore struct {
	mu       sync.RWMutex
	valid    map[string]*refreshEntry
	mgr      *JWTManager
	capacity int
}

type refreshEntry struct {
	userID int64
	expiry time.Time
}

// NewRefreshStore creates a store linked to a JWT manager for token parsing.
func NewRefreshStore(mgr *JWTManager) *RefreshStore {
	return NewRefreshStoreWithCapacity(mgr, defaultTokenCapacity)
}

// NewRefreshStoreWithCapacity creates a store with an explicit capacity bound.
func NewRefreshStoreWithCapacity(mgr *JWTManager, capacity int) *RefreshStore {
	if capacity <= 0 {
		capacity = defaultTokenCapacity
	}
	return &RefreshStore{valid: make(map[string]*refreshEntry), mgr: mgr, capacity: capacity}
}

func (s *RefreshStore) Save(token string, userID int64) {
	claims, err := s.mgr.Verify(token)
	if err != nil {
		return
	}
	expiry := time.Now().Add(s.mgr.refreshTTL)
	if claims.ExpiresAt != nil {
		expiry = claims.ExpiresAt.Time
	}
	s.mu.Lock()
	s.valid[claims.ID] = &refreshEntry{userID: userID, expiry: expiry}
	s.enforceCapacityLocked()
	s.mu.Unlock()
}

// Sweep 清理已过期的 refresh 记录。
func (s *RefreshStore) Sweep(now time.Time) {
	s.mu.Lock()
	for id, e := range s.valid {
		if !e.expiry.IsZero() && now.After(e.expiry) {
			delete(s.valid, id)
		}
	}
	s.mu.Unlock()
}

// Len 返回当前登记数量（用于测试与容量观测）。
func (s *RefreshStore) Len() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.valid)
}

func (s *RefreshStore) enforceCapacity() {
	s.mu.Lock()
	s.enforceCapacityLocked()
	s.mu.Unlock()
}

// enforceCapacityLocked 在持锁状态下按过期时间淘汰最旧条目。
func (s *RefreshStore) enforceCapacityLocked() {
	for len(s.valid) > s.capacity {
		var oldestID string
		var oldest time.Time
		for id, e := range s.valid {
			if oldestID == "" || e.expiry.Before(oldest) {
				oldestID, oldest = id, e.expiry
			}
		}
		delete(s.valid, oldestID)
	}
}

func (s *RefreshStore) IsValid(tokenID string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.valid[tokenID] != nil
}

func (s *RefreshStore) Revoke(token string) {
	claims, err := s.mgr.Verify(token)
	if err != nil {
		return
	}
	s.mu.Lock()
	delete(s.valid, claims.ID)
	s.mu.Unlock()
}

// RevokeByUser revokes all refresh tokens belonging to userID.
func (s *RefreshStore) RevokeByUser(userID int64) {
	s.mu.Lock()
	for id, e := range s.valid {
		if e.userID == userID {
			delete(s.valid, id)
		}
	}
	s.mu.Unlock()
}
