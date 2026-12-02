package auth

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// wsTicketTTL 是一次性 WebSocket ticket 的默认有效期。浏览器拿到后立即
// 发起升级，30 秒足够覆盖网络抖动，同时把泄漏窗口压到最小。
const wsTicketTTL = 30 * time.Second

// WSTicketStore 管理一次性 WS 握手票据（M27）。
//
// 背景：浏览器无法给 WebSocket 设置 Authorization 头，旧实现把长期
// access token 放进 ?token=，会进入代理/浏览器历史日志。改为先通过
// 普通 HTTP（带 Authorization）换一张短时、一次性的 ticket，再升级 WS。
type WSTicketStore struct {
	mu       sync.Mutex
	tickets  map[string]wsTicket
	ttl      time.Duration
	capacity int
}

type wsTicket struct {
	UserID int64
	Role   string
	Expiry time.Time
}

// NewWSTicketStore creates a ticket store with the default TTL.
func NewWSTicketStore(ttl time.Duration) *WSTicketStore {
	return NewWSTicketStoreWithCapacity(ttl, defaultTokenCapacity)
}

// NewWSTicketStoreWithCapacity creates a ticket store with explicit bounds.
func NewWSTicketStoreWithCapacity(ttl time.Duration, capacity int) *WSTicketStore {
	if ttl <= 0 {
		ttl = wsTicketTTL
	}
	if capacity <= 0 {
		capacity = defaultTokenCapacity
	}
	return &WSTicketStore{tickets: make(map[string]wsTicket), ttl: ttl, capacity: capacity}
}

// Issue 生成一次性 ticket，绑定用户与角色。
func (s *WSTicketStore) Issue(userID int64, role string) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	tok := hex.EncodeToString(raw)
	s.mu.Lock()
	s.tickets[tok] = wsTicket{UserID: userID, Role: role, Expiry: time.Now().Add(s.ttl)}
	s.enforceCapacityLocked()
	s.mu.Unlock()
	return tok, nil
}

// Redeem 兑换 ticket（一次性）：成功即删除。
func (s *WSTicketStore) Redeem(tok string) (int64, string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[tok]
	if !ok {
		return 0, "", false
	}
	delete(s.tickets, tok)
	if time.Now().After(t.Expiry) {
		return 0, "", false
	}
	return t.UserID, t.Role, true
}

// Sweep 清理过期 ticket（后台清理循环调用）。
func (s *WSTicketStore) Sweep(now time.Time) {
	s.mu.Lock()
	for tok, t := range s.tickets {
		if now.After(t.Expiry) {
			delete(s.tickets, tok)
		}
	}
	s.mu.Unlock()
}

func (s *WSTicketStore) enforceCapacity() {
	s.mu.Lock()
	s.enforceCapacityLocked()
	s.mu.Unlock()
}

func (s *WSTicketStore) enforceCapacityLocked() {
	for len(s.tickets) > s.capacity {
		var oldestTok string
		var oldest time.Time
		for tok, t := range s.tickets {
			if oldestTok == "" || t.Expiry.Before(oldest) {
				oldestTok, oldest = tok, t.Expiry
			}
		}
		delete(s.tickets, oldestTok)
	}
}
