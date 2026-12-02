package server

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
)

// M5：后台清理循环必须真的把过期 refresh 记录从内存表里移除，
// 而不是仅依赖读取时的惰性判断。
func TestStartTokenSweepLoopClearsExpiredTokens(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// JWT 的 exp 精度为秒，TTL 必须 ≥1s 才能在 Save 时仍有效。
	mgr := auth.NewJWTManager([]byte("0123456789abcdef0123456789abcdef"), time.Minute, time.Second)
	refresh := auth.NewRefreshStore(mgr)
	sessions := auth.NewSessionStore(refresh)

	tok, err := mgr.IssueRefreshToken(1, "tester", "只读访客")
	if err != nil {
		t.Fatalf("签发 refresh token 失败: %v", err)
	}
	refresh.Save(tok, 1)
	if refresh.Len() != 1 {
		t.Fatalf("保存后应有 1 条记录，实际 %d", refresh.Len())
	}

	go startTokenSweepLoop(ctx, 5*time.Millisecond, sessions, nil, nil, nil)

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if refresh.Len() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("清理循环未移除过期 refresh 记录，剩余 %d 条", refresh.Len())
}
