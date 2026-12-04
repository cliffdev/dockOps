package api

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/container"
)

// 阶段十七 P0-4：容器文件上传/下载路由。
// GET  /containers/{nodeId}/{id}/files?path=/x  → tar 流（containers:files）
// POST /containers/{nodeId}/{id}/files?path=/x  → 上传 tar（containers:files）

type fileOnlyGateway struct {
	*minGateway
	downloadPath string
}

func (g *fileOnlyGateway) ContainerDownloadFile(_ context.Context, _ int64, _, path string) (io.ReadCloser, error) {
	g.downloadPath = path
	return io.NopCloser(strings.NewReader("TARDATA")), nil
}

func (g *fileOnlyGateway) ContainerUploadFile(_ context.Context, _ int64, _, _ string, content io.Reader) error {
	_, err := io.ReadAll(content)
	return err
}

func newFileTestDeps(gw container.DockerGateway) (Deps, *recordingAuditWriter) {
	deps := testDeps()
	writer := &recordingAuditWriter{ch: make(chan audit.AuditRecord, 4)}
	deps.AuditMW = audit.NewAuditMiddleware(writer)
	deps.ContainerSvc = container.NewService(gw, nil, func() []int64 { return []int64{1} })
	return deps, writer
}

func TestContainerFileDownloadRoute(t *testing.T) {
	gw := &fileOnlyGateway{minGateway: &minGateway{envs: map[int64]string{1: "prod"}}}
	deps, _ := newFileTestDeps(gw)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "alice", "系统管理员", "admin")
	req := httptest.NewRequest("GET", "/api/v1/containers/1/aaa/files?path=/etc/hosts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if rec.Body.String() != "TARDATA" {
		t.Errorf("body = %q, want TARDATA", rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "application/x-tar") {
		t.Errorf("content-type = %q", rec.Header().Get("Content-Type"))
	}
	if gw.downloadPath != "/etc/hosts" {
		t.Errorf("gateway path = %q", gw.downloadPath)
	}
}

func TestContainerFileDownloadRejectsTraversal(t *testing.T) {
	gw := &fileOnlyGateway{minGateway: &minGateway{envs: map[int64]string{1: "prod"}}}
	deps, _ := newFileTestDeps(gw)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "alice", "系统管理员", "admin")
	for _, p := range []string{"../etc/passwd", "/a/../b", ".."} {
		req := httptest.NewRequest("GET", "/api/v1/containers/1/aaa/files?path="+p, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != 422 {
			t.Errorf("path %q: status = %d, want 422", p, rec.Code)
		}
	}
}

func TestContainerFileRouteRequiresFilesPermission(t *testing.T) {
	gw := &fileOnlyGateway{minGateway: &minGateway{envs: map[int64]string{1: "dev"}}}
	deps, _ := newFileTestDeps(gw)
	router := NewRouter(deps)

	// viewer 无 containers:files → 403
	token, _ := deps.JWT.IssueAccessTokenWithCode(7, "bob", "只读访客", "viewer")
	req := httptest.NewRequest("GET", "/api/v1/containers/1/aaa/files?path=/etc/hosts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("viewer status = %d, want 403", rec.Code)
	}
}

func TestContainerFileRoutePermMapping(t *testing.T) {
	perm, _, _, ok := routePerm("GET", "/api/v1/containers/1/aaa/files")
	if !ok || perm != "containers:files" {
		t.Errorf("GET files perm = %q ok=%v, want containers:files", perm, ok)
	}
	perm, _, _, ok = routePerm("POST", "/api/v1/containers/1/aaa/files")
	if !ok || perm != "containers:files" {
		t.Errorf("POST files perm = %q ok=%v, want containers:files", perm, ok)
	}
}

func TestContainerFileUploadRoute(t *testing.T) {
	gw := &fileOnlyGateway{minGateway: &minGateway{envs: map[int64]string{1: "prod"}}}
	deps, _ := newFileTestDeps(gw)
	router := NewRouter(deps)

	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "alice", "系统管理员", "admin")
	req := httptest.NewRequest("POST", "/api/v1/containers/1/aaa/files?path=/tmp", strings.NewReader("UPLOADDATA"))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/x-tar")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("upload status = %d, body=%s", rec.Code, rec.Body.String())
	}
}

func TestContainerFileEnvIsolated(t *testing.T) {
	gw := &fileOnlyGateway{minGateway: &minGateway{envs: map[int64]string{1: "prod"}}}
	deps, _ := newFileTestDeps(gw)
	// 自定义 dev 范围角色：有 files 权限但环境为 dev → 操作 prod 节点应 503/5031
	// （不能 403：RBAC 必须放行，env 闸门在 service 层拦截）。
	deps.Matrix.ReplaceAllWithEnv(
		map[string][]string{"dev-files": {"containers:view", "containers:files"}},
		map[string]string{"dev-files": "dev"},
	)
	router := NewRouter(deps)
	token, _ := deps.JWT.IssueAccessTokenWithCode(8, "dev1", "Dev Files", "dev-files")
	req := httptest.NewRequest("GET", "/api/v1/containers/1/aaa/files?path=/etc/hosts", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 503 {
		t.Errorf("cross-env status = %d, want 503 (5031)", rec.Code)
	}
}

// multipart 上传：浏览器只需传单个文件，服务端封装为 tar 流再交给 Docker。
func TestContainerFileUploadMultipart(t *testing.T) {
	gw := &captureUploadGateway{minGateway: &minGateway{envs: map[int64]string{1: "prod"}}}
	deps, _ := newFileTestDeps(gw)
	router := NewRouter(deps)

	var buf strings.Builder
	bw := multipart.NewWriter(&buf)
	fw, _ := bw.CreateFormFile("file", "app.conf")
	_, _ = fw.Write([]byte("hello=world\n"))
	_ = bw.Close()

	token, _ := deps.JWT.IssueAccessTokenWithCode(9, "alice", "系统管理员", "admin")
	req := httptest.NewRequest("POST", "/api/v1/containers/1/aaa/files?path=/tmp", strings.NewReader(buf.String()))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", bw.FormDataContentType())
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	// 断言 body 是合法 tar 且包含 app.conf
	tr := tar.NewReader(bytes.NewReader(gw.captured))
	hdr, err := tr.Next()
	if err != nil || hdr.Name != "app.conf" {
		t.Fatalf("tar entry = %v/%v", hdr, err)
	}
	content, _ := io.ReadAll(tr)
	if string(content) != "hello=world\n" {
		t.Errorf("tar content = %q", content)
	}
}

type captureUploadGateway struct {
	*minGateway
	captured []byte
}

func (g *captureUploadGateway) ContainerUploadFile(_ context.Context, _ int64, _, _ string, content io.Reader) error {
	b, err := io.ReadAll(content)
	g.captured = b
	return err
}
