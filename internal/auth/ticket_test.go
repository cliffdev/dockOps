package auth

import (
	"testing"
	"time"
)

// M27：WS 一次性 ticket —— 浏览器不再把长期 access token 放进 URL。
func TestWSTicketRedeemIsOneTime(t *testing.T) {
	s := NewWSTicketStore(time.Minute)
	tok, err := s.Issue(42, "系统管理员")
	if err != nil {
		t.Fatalf("签发 ticket 失败: %v", err)
	}
	if tok == "" {
		t.Fatal("ticket 为空")
	}
	uid, role, ok := s.Redeem(tok)
	if !ok || uid != 42 || role != "系统管理员" {
		t.Fatalf("首次兑换失败: uid=%d role=%q ok=%v", uid, role, ok)
	}
	if _, _, ok := s.Redeem(tok); ok {
		t.Fatal("ticket 必须一次性，第二次兑换应失败")
	}
}

func TestWSTicketExpires(t *testing.T) {
	s := NewWSTicketStore(time.Minute)
	tok, err := s.Issue(1, "只读访客")
	if err != nil {
		t.Fatalf("签发失败: %v", err)
	}
	s.mu.Lock()
	e := s.tickets[tok]
	e.Expiry = time.Now().Add(-time.Second)
	s.tickets[tok] = e
	s.mu.Unlock()

	if _, _, ok := s.Redeem(tok); ok {
		t.Fatal("过期 ticket 不应兑换成功")
	}
}

func TestWSTicketCapacityBounds(t *testing.T) {
	s := NewWSTicketStoreWithCapacity(time.Minute, 2)
	now := time.Now()
	s.tickets["old"] = wsTicket{UserID: 1, Expiry: now.Add(time.Minute)}
	s.tickets["new"] = wsTicket{UserID: 2, Expiry: now.Add(2 * time.Minute)}
	s.tickets["newer"] = wsTicket{UserID: 3, Expiry: now.Add(3 * time.Minute)}
	s.enforceCapacity()
	if len(s.tickets) != 2 {
		t.Fatalf("容量上限 2，实际 %d", len(s.tickets))
	}
	if _, ok := s.tickets["old"]; ok {
		t.Fatal("最早过期的 ticket 应被淘汰")
	}
}
