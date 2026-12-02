package ws

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"
)

// M27：WS 升级必须校验 Origin，避免任意站点借用用户浏览器里的
// access token 建立终端会话（CSWSH）。非浏览器客户端不带 Origin，放行。
func TestOriginAllowed(t *testing.T) {
	cases := []struct {
		name    string
		origin  string
		host    string
		allowed []string
		want    bool
	}{
		{"无 Origin（CLI/Agent）", "", "dockops.local", nil, true},
		{"同源", "https://dockops.local", "dockops.local", nil, true},
		{"同源带端口", "http://dockops.local:8080", "dockops.local:8080", nil, true},
		{"异源默认拒绝", "https://evil.example", "dockops.local", nil, false},
		{"白名单主机", "https://ops.example", "dockops.local", []string{"ops.example"}, true},
		{"白名单完整 origin", "https://ops.example", "dockops.local", []string{"https://ops.example"}, true},
		{"显式放开全部", "https://any.example", "dockops.local", []string{"*"}, true},
	}
	for _, c := range cases {
		req := httptest.NewRequest("GET", "http://"+c.host+"/ws?token=x", nil)
		if c.origin != "" {
			req.Header.Set("Origin", c.origin)
		}
		if got := originAllowed(req, c.allowed); got != c.want {
			t.Errorf("%s: originAllowed(%q, host=%q, allowed=%v) = %v, want %v",
				c.name, c.origin, c.host, c.allowed, got, c.want)
		}
	}
}

// deadlineConn 记录 read deadline 是否被设置；第一次读直接返回 EOF。
type deadlineConn struct {
	deadlineSet bool
}

func (c *deadlineConn) ReadMessage() (int, []byte, error) { return 0, nil, io.EOF }
func (c *deadlineConn) WriteMessage(int, []byte) error    { return nil }
func (c *deadlineConn) Close() error                      { return nil }
func (c *deadlineConn) SetReadDeadline(time.Time) error   { c.deadlineSet = true; return nil }

// M27：WS 读循环必须设置读超时，防止半开连接永久占用 goroutine。
func TestServeSetsReadDeadline(t *testing.T) {
	conn := &deadlineConn{}
	hub := NewHub(func(token string) (int64, string, error) { return 1, "系统管理员", nil }, nil, nil, nil)
	if err := hub.Serve(context.Background(), conn, "tok"); err == nil {
		t.Fatal("读到 EOF 应返回错误")
	}
	if !conn.deadlineSet {
		t.Error("Serve 未设置读超时（SetReadDeadline）")
	}
}
