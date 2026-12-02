package auth

import (
	"testing"
	"time"
)

// M5：三张内存表（refresh token / 确认令牌 / 2FA 挑战）必须能清理过期项，
// 并在达到容量上限时淘汰最旧条目，避免长期运行内存无界增长。

func TestRefreshStoreSweepDropsExpired(t *testing.T) {
	mgr := NewJWTManager([]byte("0123456789abcdef0123456789abcdef"), time.Minute, time.Minute)
	store := NewRefreshStore(mgr)

	// 直接构造一条已过期记录（Save 会按 claims 的过期时间登记）。
	store.mu.Lock()
	store.valid["expired-1"] = &refreshEntry{userID: 1, expiry: time.Now().Add(-time.Second)}
	store.valid["alive-1"] = &refreshEntry{userID: 2, expiry: time.Now().Add(time.Hour)}
	store.mu.Unlock()

	store.Sweep(time.Now())

	if store.IsValid("expired-1") {
		t.Fatalf("过期 refresh token 清理后仍有效")
	}
	if !store.IsValid("alive-1") {
		t.Fatalf("未过期 refresh token 被误删")
	}
}

func TestRefreshStoreCapacityEvictsOldest(t *testing.T) {
	mgr := NewJWTManager([]byte("0123456789abcdef0123456789abcdef"), time.Minute, time.Minute)
	store := NewRefreshStoreWithCapacity(mgr, 2)

	now := time.Now()
	store.valid["old"] = &refreshEntry{userID: 1, expiry: now.Add(time.Minute)}
	store.valid["mid"] = &refreshEntry{userID: 2, expiry: now.Add(2 * time.Minute)}
	store.valid["new"] = &refreshEntry{userID: 3, expiry: now.Add(3 * time.Minute)}

	store.enforceCapacity()

	if got := store.Len(); got != 2 {
		t.Fatalf("容量上限 2，实际保留 %d 条", got)
	}
	if store.IsValid("old") {
		t.Fatalf("最早过期的条目应被淘汰")
	}
	if !store.IsValid("new") {
		t.Fatalf("最新条目不应被淘汰")
	}
}

func TestConfirmServiceSweepAndCapacity(t *testing.T) {
	svc := NewConfirmServiceWithCapacity(time.Minute, 2)
	now := time.Now()

	svc.tokens["expired"] = confirmToken{UserID: 1, Expiry: now.Add(-time.Second)}
	svc.tokens["a"] = confirmToken{UserID: 2, Expiry: now.Add(time.Minute)}
	svc.tokens["b"] = confirmToken{UserID: 3, Expiry: now.Add(2 * time.Minute)}

	svc.Sweep(now)
	if _, ok := svc.tokens["expired"]; ok {
		t.Fatalf("过期确认令牌未被清理")
	}

	svc.tokens["c"] = confirmToken{UserID: 4, Expiry: now.Add(3 * time.Minute)}
	svc.enforceCapacity()
	if got := len(svc.tokens); got != 2 {
		t.Fatalf("容量上限 2，实际保留 %d 条", got)
	}
	if _, ok := svc.tokens["a"]; ok {
		t.Fatalf("最早过期的确认令牌应被淘汰")
	}
}

func TestLoginChallengesSweepAndCapacity(t *testing.T) {
	svc := NewLoginService(nil, nil, nil)
	svc.SetChallengeCapacity(2)
	now := time.Now()

	svc.challenges["expired"] = &LoginChallenge{ChallengeID: "expired", UserID: 1, Expiry: now.Add(-time.Second)}
	svc.challenges["a"] = &LoginChallenge{ChallengeID: "a", UserID: 2, Expiry: now.Add(time.Minute)}
	svc.challenges["b"] = &LoginChallenge{ChallengeID: "b", UserID: 3, Expiry: now.Add(2 * time.Minute)}

	svc.sweepChallenges(now)
	if _, ok := svc.challenges["expired"]; ok {
		t.Fatalf("过期 2FA 挑战未被清理")
	}

	svc.challenges["c"] = &LoginChallenge{ChallengeID: "c", UserID: 4, Expiry: now.Add(3 * time.Minute)}
	svc.enforceChallengeCapacity()
	if got := len(svc.challenges); got != 2 {
		t.Fatalf("容量上限 2，实际保留 %d 条", got)
	}
	if _, ok := svc.challenges["a"]; ok {
		t.Fatalf("最早过期的 2FA 挑战应被淘汰")
	}
}
