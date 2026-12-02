package dockershim

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	containerapi "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// fakeExportEngine serves the minimal Docker API surface VolumeExport needs
// (ImageList / ContainerCreate / CopyFromContainer / ContainerRemove) over
// httptest, and records what the shim did.
type fakeExportEngine struct {
	srv      *httptest.Server
	images   []map[string]any // GET /images/json payload
	tarData  []byte           // GET /containers/{id}/archive payload
	createBd string           // HostConfig.Binds captured from the create call
	createIm string           // Image captured from the create call
	removed  []string         // container ids the shim cleaned up
}

func newFakeExportEngine(t *testing.T, images []map[string]any, tar []byte) *fakeExportEngine {
	t.Helper()
	e := &fakeExportEngine{images: images, tarData: tar}
	mux := http.NewServeMux()
	// SDK paths carry a /v1.x version prefix; match on suffix.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/images/json"):
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(e.images)
		case strings.HasSuffix(path, "/containers/create"):
			var body struct {
				Image      string `json:"Image"`
				HostConfig struct {
					Binds []string `json:"Binds"`
				} `json:"HostConfig"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			e.createIm = body.Image
			if len(body.HostConfig.Binds) > 0 {
				e.createBd = body.HostConfig.Binds[0]
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"Id": "tmp-export-1", "Warnings": []string{}})
		case strings.HasSuffix(path, "/archive"):
			stat, _ := json.Marshal(containerapi.PathStat{Name: "export-src", Mode: 0, Size: int64(len(e.tarData))})
			w.Header().Set("X-Docker-Container-Path-Stat", base64.StdEncoding.EncodeToString(stat))
			w.Header().Set("Content-Type", "application/x-tar")
			_, _ = w.Write(e.tarData)
		case r.Method == http.MethodDelete && strings.Contains(path, "/containers/"):
			e.removed = append(e.removed, path)
			w.WriteHeader(http.StatusNoContent)
		default:
			http.Error(w, "unexpected: "+path, http.StatusNotFound)
		}
	})
	e.srv = httptest.NewServer(mux)
	t.Cleanup(e.srv.Close)
	return e
}

func (e *fakeExportEngine) client(t *testing.T) *client.Client {
	t.Helper()
	dc, err := client.NewClientWithOpts(
		client.WithHost("http://"+e.srv.Listener.Addr().String()),
		client.WithHTTPClient(e.srv.Client()),
	)
	if err != nil {
		t.Fatalf("docker client: %v", err)
	}
	return dc
}

// 最小合法 tar（一个文件），CopyFromContainer 返回的就是这种流。
func makeTar(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	data := []byte("hello-volume")
	if err := tw.WriteHeader(&tar.Header{Name: "export-src/data.txt", Mode: 0o644, Size: int64(len(data))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func imageEntry(tags ...string) map[string]any {
	return map[string]any{"Id": "sha256:" + tags[0], "RepoTags": tags}
}

// 全链路：busybox 优先被选为临时容器基础镜像；卷只读挂载；tar 流透传；
// reader Close 触发临时容器删除（延迟到流结束，中途删除会截断 daemon 流）。
func TestVolumeExportStreamsTarAndCleansUp(t *testing.T) {
	tarBytes := makeTar(t)
	e := newFakeExportEngine(t, []map[string]any{
		imageEntry("nginx:1.25"),
		imageEntry("busybox:latest"),
	}, tarBytes)

	rc, err := volumeExportStream(context.Background(), e.client(t), "web-data")
	if err != nil {
		t.Fatalf("volumeExportStream: %v", err)
	}
	if e.createIm != "busybox:latest" {
		t.Errorf("base image = %q, want busybox:latest（优先小镜像）", e.createIm)
	}
	if e.createBd != "web-data:/export-src:ro" {
		t.Errorf("binds = %q, want web-data:/export-src:ro（只读挂载）", e.createBd)
	}
	got, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read stream: %v", err)
	}
	if !bytes.Equal(got, tarBytes) {
		t.Errorf("streamed %d bytes, want %d (内容不一致)", len(got), len(tarBytes))
	}
	if len(e.removed) != 0 {
		t.Errorf("流未关闭就删除了临时容器: %v", e.removed)
	}
	if err := rc.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if len(e.removed) != 1 {
		t.Errorf("Close 后应删除临时容器，实际删除 %d 个", len(e.removed))
	}
}

// 节点上没有任何本地镜像 → ErrExportNoImage（sentinel，errToStatus 映射 503）。
func TestVolumeExportNoImage(t *testing.T) {
	e := newFakeExportEngine(t, []map[string]any{}, makeTar(t))
	_, err := volumeExportStream(context.Background(), e.client(t), "web-data")
	if !errors.Is(err, ErrExportNoImage) {
		t.Fatalf("err = %v, want ErrExportNoImage", err)
	}
	if e.createIm != "" {
		t.Errorf("无镜像不应创建容器，实际用了 %q", e.createIm)
	}
}

// 没有 busybox/alpine 时退回任意本地镜像（容器不启动，任何镜像可用）。
func TestVolumeExportFallsBackToLocalImage(t *testing.T) {
	e := newFakeExportEngine(t, []map[string]any{
		imageEntry("registry.local/team/app:v1"),
	}, makeTar(t))
	rc, err := volumeExportStream(context.Background(), e.client(t), "web-data")
	if err != nil {
		t.Fatalf("volumeExportStream: %v", err)
	}
	if e.createIm != "registry.local/team/app:v1" {
		t.Errorf("base image = %q, want 第一个本地镜像", e.createIm)
	}
	_ = rc.Close()
}

// 空卷名 fail-fast。
func TestVolumeExportEmptyName(t *testing.T) {
	e := newFakeExportEngine(t, []map[string]any{imageEntry("busybox:latest")}, makeTar(t))
	if _, err := volumeExportStream(context.Background(), e.client(t), ""); err == nil {
		t.Fatal("空卷名应报错")
	}
}
