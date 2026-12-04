package container

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/rbac"
)

// 阶段十七 P0-4：容器文件上传/下载。
// Service 层职责：env 隔离（H17）+ 路径白名单校验（拒绝 .. 穿越）+
// nil gateway fail-closed。传输本身在 dockershim（隧道透传）。

type fakeFileGateway struct {
	*fakeGateway
	downloadPath   string
	downloadCalled bool
	uploadPath     string
	uploadCalled   bool
}

func (g *fakeFileGateway) ContainerDownloadFile(ctx context.Context, nodeID int64, containerID, path string) (io.ReadCloser, error) {
	g.downloadCalled = true
	g.downloadPath = path
	return io.NopCloser(strings.NewReader("tar-bytes")), nil
}

func (g *fakeFileGateway) ContainerUploadFile(ctx context.Context, nodeID int64, containerID, path string, content io.Reader) error {
	g.uploadCalled = true
	g.uploadPath = path
	b, _ := io.ReadAll(content)
	if string(b) != "data" {
		return errors.New("bad content")
	}
	return nil
}

func TestDownloadFilePassesPathAndStreams(t *testing.T) {
	gw := &fakeFileGateway{fakeGateway: newFakeGateway()}
	svc := NewService(gw, nil, func() []int64 { return []int64{1} })
	rc, err := svc.DownloadFile(context.Background(), 1, "aaa", "/etc/nginx/nginx.conf")
	if err != nil {
		t.Fatalf("DownloadFile: %v", err)
	}
	defer rc.Close()
	b, _ := io.ReadAll(rc)
	if string(b) != "tar-bytes" {
		t.Errorf("content = %q", string(b))
	}
	if gw.downloadPath != "/etc/nginx/nginx.conf" {
		t.Errorf("path = %q", gw.downloadPath)
	}
}

func TestDownloadFileRejectsPathTraversal(t *testing.T) {
	gw := &fakeFileGateway{fakeGateway: newFakeGateway()}
	svc := NewService(gw, nil, func() []int64 { return []int64{1} })
	cases := []string{"../../etc/passwd", "/a/../../b", "a/../..", "/etc/../shadow", ".."}
	for _, p := range cases {
		_, err := svc.DownloadFile(context.Background(), 1, "aaa", p)
		if err == nil {
			t.Errorf("path %q 应被拒绝（.. 穿越）", p)
		}
	}
	if gw.downloadCalled {
		t.Error("非法路径不应触达 gateway")
	}
}

func TestDownloadFileEmptyPathRejected(t *testing.T) {
	svc := NewService(&fakeFileGateway{fakeGateway: newFakeGateway()}, nil, func() []int64 { return []int64{1} })
	if _, err := svc.DownloadFile(context.Background(), 1, "aaa", ""); err == nil {
		t.Error("空路径应被拒绝")
	}
}

func TestFileOpsEnvIsolation(t *testing.T) {
	// H17 复用：dev 作用域访问 prod 节点（node 1 = prod）返回 ErrEnvIsolated。
	gw := &fakeFileGateway{fakeGateway: newFakeGateway()}
	svc := NewService(gw, nil, func() []int64 { return []int64{1, 2} })
	ctx := rbac.WithEnvScope(context.Background(), "dev")
	if _, err := svc.DownloadFile(ctx, 1, "aaa", "/etc/hosts"); !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Errorf("err = %v, want ErrEnvIsolated", err)
	}
	if err := svc.UploadFile(ctx, 1, "aaa", "/tmp/x", strings.NewReader("data")); !errors.Is(err, rbac.ErrEnvIsolated) {
		t.Errorf("err = %v, want ErrEnvIsolated", err)
	}
	if gw.downloadCalled || gw.uploadCalled {
		t.Error("跨环境文件操作不应触达 gateway")
	}
	// dev 节点（node 2）放行
	if _, err := svc.DownloadFile(ctx, 2, "bbb", "/etc/hosts"); err != nil {
		t.Errorf("dev node download = %v, want nil", err)
	}
}

func TestFileOpsNilGatewayFailsClosed(t *testing.T) {
	svc := NewService(nil, nil, nil)
	if _, err := svc.DownloadFile(context.Background(), 1, "aaa", "/etc/hosts"); err == nil {
		t.Error("nil gateway 应 fail-closed")
	}
	if err := svc.UploadFile(context.Background(), 1, "aaa", "/tmp/x", strings.NewReader("d")); err == nil {
		t.Error("nil gateway 应 fail-closed")
	}
}

func TestUploadFileRejectsPathTraversal(t *testing.T) {
	gw := &fakeFileGateway{fakeGateway: newFakeGateway()}
	svc := NewService(gw, nil, func() []int64 { return []int64{1} })
	if err := svc.UploadFile(context.Background(), 1, "aaa", "../escape", strings.NewReader("data")); err == nil {
		t.Error(".. 路径应被拒绝")
	}
	if gw.uploadCalled {
		t.Error("非法路径不应触达 gateway")
	}
}
