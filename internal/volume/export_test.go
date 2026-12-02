package volume

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/rbac"
)

// 导出成功：流内容透传 + reader Close 触发临时容器清理（契约：handler 必须 close）。
func TestExportStreamsAndCleansUp(t *testing.T) {
	g := &fakeGateway{exportData: io.NopCloser(strings.NewReader("TARDATA"))}
	svc := NewService(g, func() []int64 { return []int64{1} })

	rc, err := svc.Export(rbac.WithEnvScope(context.Background(), "prod"), 1, "web-data")
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("ReadAll: %v", err)
	}
	if string(data) != "TARDATA" {
		t.Errorf("streamed = %q, want TARDATA", data)
	}
	if g.exportedName != "web-data" {
		t.Errorf("gateway got volume %q, want web-data", g.exportedName)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if g.exportClosed != 1 {
		t.Errorf("Close 后清理回调执行 %d 次, want 1", g.exportClosed)
	}
}

// 环境隔离：dev scope 操作 prod 节点必须被拒（5031），不触碰 gateway。
func TestExportEnvIsolated(t *testing.T) {
	g := &fakeGateway{}
	svc := NewService(g, func() []int64 { return []int64{1} })

	_, err := svc.Export(rbac.WithEnvScope(context.Background(), "dev"), 1, "web-data")
	if !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Fatalf("err = %v, want ErrEnvIsolated", err)
	}
	if g.exportedName != "" {
		t.Errorf("隔离拦截后不应触发 gateway 导出，实际导出了 %q", g.exportedName)
	}
}

// gateway 未接线时 fail-closed（不 panic）。
func TestExportWithoutGateway(t *testing.T) {
	svc := NewService(nil, nil)
	if _, err := svc.Export(context.Background(), 1, "web-data"); err == nil {
		t.Fatal("nil gateway 应返回错误")
	}
}

// gateway 错误必须冒泡（含 ErrExportNoImage sentinel，供 errToStatus 映射）。
func TestExportGatewayError(t *testing.T) {
	g := &fakeGateway{exportErr: errors.New("boom")}
	svc := NewService(g, func() []int64 { return []int64{1} })
	if _, err := svc.Export(context.Background(), 1, "web-data"); err == nil {
		t.Fatal("gateway 错误应冒泡")
	}
}
