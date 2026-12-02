package ws

import (
	"net/http"
	"net/url"
	"strings"
)

// originAllowed 判断 WebSocket 升级请求的来源是否可信（M27）。
//
// 浏览器在跨站发起 WS 时会带 Origin 头；若不加校验，任意站点都能借用
// 用户浏览器中已登录的 access token 打开终端（CSWSH）。
//
// 规则：
//  1. 无 Origin（CLI / Agent / 同源老客户端）→ 放行，token 仍由 JWT 校验；
//  2. Origin 的 host 与请求 Host 相同 → 同源，放行（兼容反向代理）；
//  3. 白名单显式包含 "*" / 完整 origin / host → 放行；
//  4. 其余拒绝。
func originAllowed(r *http.Request, allowed []string) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	if strings.EqualFold(u.Host, r.Host) {
		return true
	}
	for _, a := range allowed {
		a = strings.TrimSpace(a)
		if a == "" {
			continue
		}
		if a == "*" || strings.EqualFold(a, origin) || strings.EqualFold(a, u.Host) {
			return true
		}
	}
	return false
}
