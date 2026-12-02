package api

import (
	"errors"
	"fmt"
	"testing"

	"github.com/cliffdev/dockops/internal/image"
	"github.com/cliffdev/dockops/internal/user"
)

// P1: PUT /api/v1/nodes/{id} must be gated by nodes:edit (routePerm gap).
func TestRoutePermGatesNodeUpdate(t *testing.T) {
	perm, _, _, ok := routePerm("PUT", "/api/v1/nodes/5")
	if !ok {
		t.Fatal("routePerm should match PUT /api/v1/nodes/{id}")
	}
	if perm != "nodes:edit" {
		t.Errorf("routePerm(PUT /api/v1/nodes/5) = %q, want nodes:edit (P1: node edit must be RBAC-gated)", perm)
	}
}

// 仪表盘同比数据属于监控视图，必须挂 monitor:view（新路由默认 fail-open 风险）。
func TestRoutePermGatesStatsOverview(t *testing.T) {
	perm, _, _, ok := routePerm("GET", "/api/v1/stats/overview")
	if !ok {
		t.Fatal("routePerm should match GET /api/v1/stats/overview")
	}
	if perm != "monitor:view" {
		t.Errorf("routePerm(GET /api/v1/stats/overview) = %q, want monitor:view", perm)
	}
}

// 仓库编辑（启用/停用开关、改名称与凭证）必须同样只对 settings:admin 开放。
func TestRoutePermGatesRegistryUpdate(t *testing.T) {
	perm, _, _, ok := routePerm("PUT", "/api/v1/registries/5")
	if !ok {
		t.Fatal("routePerm should match PUT /api/v1/registries/{id}")
	}
	if perm != "settings:admin" {
		t.Errorf("routePerm(PUT /api/v1/registries/5) = %q, want settings:admin", perm)
	}
}

// P1: errToStatus must map user-domain sentinels to proper HTTP codes.
func TestErrToStatusMapsUserSentinels(t *testing.T) {
	cases := []struct {
		err      error
		wantHTTP int
		wantCode int
	}{
		{user.ErrEmailExists, 409, 4094},
		{user.ErrPasswordWeak, 422, 4227},
		{user.ErrUserNotFound, 404, 4004},
	}
	for _, c := range cases {
		httpStatus, code := errToStatus(c.err)
		if httpStatus != c.wantHTTP {
			t.Errorf("errToStatus(%v) http = %d, want %d", c.err, httpStatus, c.wantHTTP)
		}
		if code != c.wantCode {
			t.Errorf("errToStatus(%v) code = %d, want %d", c.err, code, c.wantCode)
		}
	}
}

// P1: verify the default branch still returns 500 for unknown errors.
func TestErrToStatusDefaultIs500(t *testing.T) {
	httpStatus, _ := errToStatus(errors.New("something unexpected"))
	if httpStatus != 500 {
		t.Errorf("default errToStatus = %d, want 500", httpStatus)
	}
}

// M11: 删除被容器引用的镜像必须稳定返回 409/4090。
// image.Service 会把底层 gateway 错误再包一层，因此映射不能只看最外层类型名。
func TestErrToStatusMapsImageInUseRegardlessOfWrapping(t *testing.T) {
	wrapped := fmt.Errorf("remove image nginx:latest: %w", image.ErrImageInUse)
	httpStatus, code := errToStatus(wrapped)
	if httpStatus != 409 || code != 4090 {
		t.Errorf("errToStatus(wrapped image in use) = %d/%d, want 409/4090", httpStatus, code)
	}
}
