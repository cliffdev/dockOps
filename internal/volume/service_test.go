package volume

import (
	"context"
	"errors"
	"io"
	"testing"
)

type fakeGateway struct {
	volumes   map[int64][]RawVolume
	details   map[string]RawVolumeDetail
	created   []string
	removed   []string
	mounts    map[string][]MountUsage
	refCounts map[int64]map[string]int
	// refCountsErr simulates a node where the container list (used for the
	// mounted-by annotation) fails.
	refCountsErr error
	createErr    error
	// export fake state（VolumeExport 测试用）
	exportData   io.ReadCloser
	exportErr    error
	exportedName string
	exportClosed int
}

// fakeExportReader 关闭时通知 fakeGateway（对齐 AgentNodeClient exportStream
// 的契约：Close 删除临时容器，handler 必须 close）。
type fakeExportReader struct {
	data    io.ReadCloser
	onClose func()
}

func (r *fakeExportReader) Read(p []byte) (int, error) {
	if r.data == nil {
		return 0, io.EOF
	}
	return r.data.Read(p)
}

func (r *fakeExportReader) Close() error {
	if r.data != nil {
		_ = r.data.Close()
	}
	r.onClose()
	return nil
}

func (g *fakeGateway) NodeName(ctx context.Context, nodeID int64) string { return "n" + itoa(nodeID) }
func (g *fakeGateway) NodeEnv(ctx context.Context, nodeID int64) string  { return "prod" }
func (g *fakeGateway) VolumeList(ctx context.Context, nodeID int64) ([]RawVolume, error) {
	return g.volumes[nodeID], nil
}
func (g *fakeGateway) VolumeDetail(ctx context.Context, nodeID int64, name string) (RawVolumeDetail, error) {
	return g.details[name], nil
}
func (g *fakeGateway) VolumeCreate(ctx context.Context, nodeID int64, name, driver string, opts map[string]any) error {
	if g.createErr != nil {
		return g.createErr
	}
	g.created = append(g.created, driver+"/"+name)
	return nil
}
func (g *fakeGateway) VolumeRemove(ctx context.Context, nodeID int64, name string) error {
	g.removed = append(g.removed, name)
	return nil
}
func (g *fakeGateway) VolumeMountedBy(ctx context.Context, nodeID int64, name string) ([]MountUsage, error) {
	return g.mounts[name], nil
}
func (g *fakeGateway) VolumeRefCounts(ctx context.Context, nodeID int64) (map[string]int, error) {
	if g.refCountsErr != nil {
		return nil, g.refCountsErr
	}
	return g.refCounts[nodeID], nil
}

func (g *fakeGateway) VolumeExport(ctx context.Context, nodeID int64, name string) (io.ReadCloser, error) {
	if g.exportErr != nil {
		return nil, g.exportErr
	}
	g.exportedName = name
	return &fakeExportReader{data: g.exportData, onClose: func() { g.exportClosed++ }}, nil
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

func TestListFanout(t *testing.T) {
	gw := &fakeGateway{volumes: map[int64][]RawVolume{
		1: {{Name: "web-data", Driver: "local", Size: 10 * 1024 * 1024}},
		2: {{Name: "logs", Driver: "local", Size: 5 * 1024 * 1024 * 1024}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1, 2} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows = %d, want 2", len(rows))
	}
	var found bool
	for _, r := range rows {
		if r.Name == "web-data" && r.SizeMB == 10 {
			found = true
		}
	}
	if !found {
		t.Errorf("web-data row missing: %+v", rows)
	}
}

// 列表需带挂载点、创建时间与挂载容器数：原型这三列在数据卷页直接展示，
// 挂载容器数按节点一次统计（含已停止容器）。
func TestListAnnotatesMountpointCreatedAndRefCounts(t *testing.T) {
	gw := &fakeGateway{
		volumes: map[int64][]RawVolume{
			1: {
				{Name: "web-data", Driver: "local", Size: 10 * 1024 * 1024, Mountpoint: "/var/lib/docker/volumes/web-data/_data", CreatedAt: "2026-11-20T10:00:00Z"},
				{Name: "unused", Driver: "local", Size: 0, Mountpoint: "/var/lib/docker/volumes/unused/_data"},
			},
		},
		refCounts: map[int64]map[string]int{1: {"web-data": 2}},
	}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]VolumeRow{}
	for _, r := range rows {
		byName[r.Name] = r
	}
	if got := byName["web-data"]; got.Containers == nil || *got.Containers != 2 || got.Mountpoint != "/var/lib/docker/volumes/web-data/_data" || got.CreatedAt != "2026-11-20T10:00:00Z" {
		t.Errorf("web-data = %+v, want 2 containers + mountpoint + created_at", got)
	}
	if got := byName["unused"]; got.Containers == nil || *got.Containers != 0 {
		t.Errorf("unused containers = %v, want 0 (明确未挂载)", got.Containers)
	}
}

// 挂载容器数统计失败时必须是「未知」(nil)，不能伪装成 0 个容器挂载。
func TestListLeavesContainersUnknownWhenRefCountsFail(t *testing.T) {
	gw := &fakeGateway{
		volumes:      map[int64][]RawVolume{1: {{Name: "web-data", Driver: "local"}}},
		refCountsErr: errors.New("container list failed"),
	}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1 (volume list must survive a counting failure)", len(rows))
	}
	if rows[0].Containers != nil {
		t.Errorf("containers = %d, want nil (unknown) when counting fails", *rows[0].Containers)
	}
}

func TestCreateLocal(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	if err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "web-data", Driver: "local"}); err != nil {
		t.Fatal(err)
	}
	if len(gw.created) != 1 || gw.created[0] != "local/web-data" {
		t.Errorf("created = %v", gw.created)
	}
}

func TestCreateNfsTranslatesToLocalWithOpts(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{
		NodeID: 1, Name: "nfs-vol", Driver: "nfs",
		Options: map[string]any{"device": "nfs://host:/export"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gw.created) != 1 {
		t.Fatalf("created = %v", gw.created)
	}
	// gateway receives driver=local, opts carry type:nfs
	if !contains(gw.created, "local/nfs-vol") {
		t.Errorf("nfs must be translated to local driver: %v", gw.created)
	}
}

func TestCreateNfsWithoutDeviceFails(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "v", Driver: "nfs", Options: nil})
	if err == nil {
		t.Error("nfs without device must fail validation")
	}
}

func TestCreateRejectsUnsupportedDriver(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "v", Driver: "tmpfs"})
	if err == nil {
		t.Error("tmpfs must be rejected in volume domain (tmpfs only as container mount type)")
	}
}

func TestDeleteRefusesWhenMounted(t *testing.T) {
	gw := &fakeGateway{mounts: map[string][]MountUsage{
		"web-data": {{Name: "web", Container: "aaa"}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Delete(context.Background(), 1, "web-data")
	if !errors.Is(err, ErrVolumeInUse) {
		t.Errorf("delete mounted volume should be ErrVolumeInUse (409 upstream), got %v", err)
	}
	if len(gw.removed) != 0 {
		t.Errorf("must not call gateway remove when mounted: %v", gw.removed)
	}
}

func TestDeleteOK(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	if err := svc.Delete(context.Background(), 1, "web-data"); err != nil {
		t.Fatal(err)
	}
	if len(gw.removed) != 1 || gw.removed[0] != "web-data" {
		t.Errorf("removed = %v", gw.removed)
	}
}

func TestDetailIncludesUsage(t *testing.T) {
	gw := &fakeGateway{details: map[string]RawVolumeDetail{
		"web-data": {Name: "web-data", Driver: "local", Options: map[string]any{"device": "/d"}, Mounts: []MountUsage{{Name: "web", Container: "aaa"}}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	d, err := svc.Detail(context.Background(), 1, "web-data")
	if err != nil {
		t.Fatal(err)
	}
	if d.Driver != "local" || len(d.Usage) != 1 || d.Usage[0].Name != "web" {
		t.Errorf("detail = %+v", d)
	}
}

func contains(s []string, v string) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}
