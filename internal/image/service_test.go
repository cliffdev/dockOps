package image

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
)

type fakeGateway struct {
	images    map[int64][]RawImage
	pulls     []string
	emitted   []map[string]any
	loads     int
	removed   []string
	removeErr error
	nameErr   error
}

func (g *fakeGateway) NodeName(ctx context.Context, nodeID int64) string {
	return "node-" + itoa(nodeID)
}
func (g *fakeGateway) NodeEnv(ctx context.Context, nodeID int64) string { return "prod" }

func (g *fakeGateway) ImageList(ctx context.Context, nodeID int64) ([]RawImage, error) {
	return g.images[nodeID], nil
}

func (g *fakeGateway) ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(map[string]any)) error {
	g.pulls = append(g.pulls, ref)
	emit(map[string]any{"status": "Pulling", "id": "layer1"})
	emit(map[string]any{"status": "Verifying", "progressDetail": map[string]any{"current": float64(1), "total": float64(2)}})
	return nil
}

func (g *fakeGateway) ImageLoad(ctx context.Context, nodeID int64, tar io.Reader, tag string) (string, error) {
	g.loads++
	return "loaded:" + tag, nil
}

func (g *fakeGateway) ImageRemove(ctx context.Context, nodeID int64, ref string) error {
	if g.removeErr != nil {
		return g.removeErr
	}
	g.removed = append(g.removed, ref)
	return nil
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestListFanoutAndRefCount(t *testing.T) {
	gw := &fakeGateway{images: map[int64][]RawImage{
		1: {{ID: "sha256:a", RepoTags: []string{"nginx:1.25", "nginx:latest"}, Digest: "sha256:a1", Size: 100 * 1024 * 1024}},
		2: {{ID: "sha256:b", RepoTags: []string{"nginx:latest"}, Digest: "sha256:b1", Size: 100 * 1024 * 1024}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1, 2} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	// nginx:latest is referenced once on node 1 + once on node 2 → count 2
	var latest, stable int
	for _, r := range rows {
		if r.Ref == "nginx:latest" {
			latest = r.Referenced
		}
		if r.Ref == "nginx:1.25" {
			stable = r.Referenced
		}
	}
	if latest != 2 {
		t.Errorf("nginx:latest referenced = %d, want 2 (aggregated across nodes)", latest)
	}
	if stable != 1 {
		t.Errorf("nginx:1.25 referenced = %d, want 1", stable)
	}
	if rows[0].SizeMB != 100 {
		t.Errorf("size_mb = %d, want 100", rows[0].SizeMB)
	}
}

// 镜像创建时间来自 docker 的 Created（unix 秒）；0 表示未知，必须留空，
// 前端据此显示 —，不能落成 1970。
func TestListFillsCreatedAt(t *testing.T) {
	gw := &fakeGateway{images: map[int64][]RawImage{
		1: {
			{ID: "sha256:a", RepoTags: []string{"nginx:1.25"}, Size: 10, Created: 1700000000},
			{ID: "sha256:b", RepoTags: []string{"redis:7"}, Size: 10},
		},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byRef := map[string]string{}
	for _, r := range rows {
		byRef[r.Ref] = r.CreatedAt
	}
	if got := byRef["nginx:1.25"]; got != "2023-11-14T22:13:20Z" {
		t.Errorf("nginx created_at = %q, want 2023-11-14T22:13:20Z", got)
	}
	if got := byRef["redis:7"]; got != "" {
		t.Errorf("unknown created_at = %q, want empty", got)
	}
}

func TestListSingleNodeFailureDoesNotBreak(t *testing.T) {
	gw := &fakeGateway{images: map[int64][]RawImage{
		1: {{ID: "a", RepoTags: []string{"x:1"}, Digest: "d", Size: 0}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1, 2} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Errorf("node failure must not break the list, got %d rows", len(rows))
	}
}

func TestPullProgressFrames(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	var frames []PullResult
	err := svc.Pull(context.Background(), 1, "nginx:1.25", func(f PullResult) { frames = append(frames, f) })
	if err != nil {
		t.Fatal(err)
	}
	if len(gw.pulls) != 1 || gw.pulls[0] != "nginx:1.25" {
		t.Errorf("pulls = %v", gw.pulls)
	}
	if len(frames) != 2 {
		t.Fatalf("frames = %d, want 2", len(frames))
	}
	if frames[0].Stage != "Pulling" {
		t.Errorf("frame0 stage = %q", frames[0].Stage)
	}
	if frames[1].Stage != "Verifying" || frames[1].Progress != 50 {
		t.Errorf("frame1 = %+v (progress should map to percent)", frames[1])
	}
}

func TestLoad(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	res, err := svc.Load(context.Background(), 1, strings.NewReader("fake-tar"), "myimg:v1")
	if err != nil {
		t.Fatal(err)
	}
	if res.Ref != "loaded:myimg:v1" {
		t.Errorf("ref = %q", res.Ref)
	}
	if gw.loads != 1 {
		t.Errorf("loads = %d", gw.loads)
	}
}

func TestRemoveInUse(t *testing.T) {
	gw := new(fakeGateway)
	gw.removeErr = ErrImageInUse
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Remove(context.Background(), 1, "nginx:1.25")
	if !errors.Is(err, ErrImageInUse) {
		t.Errorf("remove in use should surface ErrImageInUse (4090 upstream), got %v", err)
	}
}

func TestRemoveOK(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	if err := svc.Remove(context.Background(), 1, "nginx:1.25"); err != nil {
		t.Fatal(err)
	}
	if len(gw.removed) != 1 {
		t.Errorf("removed = %v", gw.removed)
	}
}

func TestSplitTag(t *testing.T) {
	cases := []struct{ in, repo, tag string }{
		{"nginx:1.25", "nginx", "1.25"},
		{"registry.io/app:latest", "registry.io/app", "latest"},
		{"localhost:5000/x", "localhost:5000/x", ""},
	}
	for _, c := range cases {
		repo, tag := splitTag(c.in)
		if repo != c.repo || tag != c.tag {
			t.Errorf("splitTag(%q) = %q/%q, want %q/%q", c.in, repo, tag, c.repo, c.tag)
		}
	}
}
