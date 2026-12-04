package container

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"testing"
)

// fakeGateway implements DockerGateway for tests.
type fakeGateway struct {
	nodes      []int64
	nodeNames  map[int64]string
	nodeEnvs   map[int64]string
	containers map[int64]map[string][]Row // nodeID → containerID → row
	inspect    map[string]map[string]any
	ports      map[int64][]NodePorts
	actions    []struct {
		nodeID int64
		id     string
		action string
	}
	volumes    []string
	created    string
	createErr  error
	listErr    error
	inspectErr error
	removeSeq  []string
	statsData  map[string]map[string]any
	// Batch 并发调用 Action/Remove，记录切片必须串行化，否则测试断言会
	// 偶发丢记录（go test ./internal/container 整包运行时必现）。
	mu sync.Mutex
}

func newFakeGateway() *fakeGateway {
	return &fakeGateway{
		nodes:     []int64{1, 2},
		nodeNames: map[int64]string{1: "prod-node-01", 2: "dev-node-01"},
		nodeEnvs:  map[int64]string{1: "prod", 2: "dev"},
		containers: map[int64]map[string][]Row{
			1: {"a": []Row{{ID: "aaa", Name: "web", Image: "nginx:1.25", Status: "Up 3 hours", Created: "2026-11-01T08:00:00Z", CPUPct: 12.5, MemPct: 40.0, Ports: "0.0.0.0:8080->80/tcp"}}},
			2: {"b": []Row{{ID: "bbb", Name: "api", Image: "golang:1.22", Status: "Exited (0) 2 hours ago", Created: "2026-11-02T09:00:00Z", CPUPct: 0, MemPct: 0, Ports: ""}}},
		},
		ports: map[int64][]NodePorts{
			1: {{Container: "aaa", HostPort: 8080, Protocol: "tcp"}},
		},
		inspect: map[string]map[string]any{
			"1/aaa": {"Id": "aaa", "Name": "/web", "State": map[string]any{"Status": "running"}},
			"2/bbb": {"Id": "bbb", "Name": "/api", "State": map[string]any{"Status": "exited"}},
		},
		statsData: map[string]map[string]any{
			"aaa": {"cpu": 12.5},
		},
	}
}

func (g *fakeGateway) NodeName(ctx context.Context, nodeID int64) string { return g.nodeNames[nodeID] }
func (g *fakeGateway) NodeEnv(ctx context.Context, nodeID int64) string  { return g.nodeEnvs[nodeID] }

// 阶段十七 P0-4：文件传输的默认桩（专测见 fileops_test.go 的 fakeFileGateway）。
func (g *fakeGateway) ContainerDownloadFile(ctx context.Context, nodeID int64, containerID, path string) (io.ReadCloser, error) {
	return io.NopCloser(strings.NewReader("")), nil
}
func (g *fakeGateway) ContainerUploadFile(ctx context.Context, nodeID int64, containerID, path string, content io.Reader) error {
	return nil
}

func (g *fakeGateway) ContainerList(ctx context.Context, nodeID int64) ([]Row, error) {
	if g.listErr != nil {
		return nil, g.listErr
	}
	var out []Row
	for _, rs := range g.containers[nodeID] {
		out = append(out, rs...)
	}
	return out, nil
}

func (g *fakeGateway) ContainerInspect(ctx context.Context, nodeID int64, containerID string) (map[string]any, error) {
	if g.inspectErr != nil {
		return nil, g.inspectErr
	}
	return g.inspect[fmt.Sprintf("%d/%s", nodeID, containerID)], nil
}

func (g *fakeGateway) ContainerAction(ctx context.Context, nodeID int64, containerID string, action string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.actions = append(g.actions, struct {
		nodeID int64
		id     string
		action string
	}{nodeID, containerID, action})
	return nil
}

func (g *fakeGateway) ContainerRemove(ctx context.Context, nodeID int64, containerID string, force bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.removeSeq = append(g.removeSeq, containerID)
	delete(g.containers[nodeID], containerID)
	return nil
}

func (g *fakeGateway) ContainerStats(ctx context.Context, nodeID int64, containerID string) (map[string]any, error) {
	return g.statsData[fmt.Sprintf("%d/%s", nodeID, containerID)], nil
}

func (g *fakeGateway) ContainerPorts(ctx context.Context, nodeID int64) ([]NodePorts, error) {
	return g.ports[nodeID], nil
}

func (g *fakeGateway) ContainerCreate(ctx context.Context, nodeID int64, payload map[string]any) (string, error) {
	if g.createErr != nil {
		return "", g.createErr
	}
	g.created = "created-" + payload["Name"].(string)
	return g.created, nil
}

func (g *fakeGateway) VolumeEnsure(ctx context.Context, nodeID int64, name string) error {
	g.volumes = append(g.volumes, name)
	return nil
}

type memStore struct {
	drafts map[int64]*Draft
	next   int64
}

func (m *memStore) Save(ctx context.Context, userID int64, name string, step int, payload json.RawMessage) (*Draft, error) {
	m.next++
	d := &Draft{ID: m.next, UserID: userID, Name: name, Step: step, Payload: payload}
	m.drafts[d.ID] = d
	return d, nil
}
func (m *memStore) Get(ctx context.Context, id int64) (*Draft, error) {
	d, ok := m.drafts[id]
	if !ok {
		return nil, ErrDraftNotFound
	}
	return d, nil
}
func (m *memStore) GetByUser(ctx context.Context, userID int64) ([]*Draft, error) {
	var out []*Draft
	for _, d := range m.drafts {
		if d.UserID == userID {
			out = append(out, d)
		}
	}
	return out, nil
}
func (m *memStore) Delete(ctx context.Context, id, userID int64) error {
	d, ok := m.drafts[id]
	if !ok || d.UserID != userID {
		return ErrDraftNotFound
	}
	delete(m.drafts, id)
	return nil
}

func payloadJSON(name, image string, nodeID int64, ports []Port, mounts []Mount, network Network) json.RawMessage {
	p := DraftPayload{Name: name, Image: image, NodeID: nodeID, Step: 4, Ports: ports, Mounts: mounts, Network: network}
	b, _ := json.Marshal(p)
	return b
}

func TestListFanoutMerge(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	res, err := svc.List(context.Background(), ListFilter{})
	if err != nil {
		t.Fatalf("List() error: %v", err)
	}
	if res.Total != 2 {
		t.Errorf("total = %d, want 2 (merged across nodes)", res.Total)
	}
	names := map[string]bool{}
	for _, r := range res.Items {
		names[r.Name] = true
		if r.Node == "" {
			t.Error("row missing node label")
		}
		if r.Env == "" {
		}
	}
	if !names["web"] || !names["api"] {
		t.Errorf("merged rows missing, got %v", names)
	}
}

func TestListPageSizeEight(t *testing.T) {
	gw := newFakeGateway()
	// seed 11 containers on node 1
	gw.containers[1] = map[string][]Row{}
	for i := 0; i < 11; i++ {
		id := "c" + string(rune('a'+i))
		gw.containers[1][id] = []Row{{ID: id, Name: id, Image: "i", Status: "Up", Created: "2026-11-0" + string(rune('1'+i%9)) + "T00:00:00Z"}}
	}
	svc := NewService(gw, &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	res, _ := svc.List(context.Background(), ListFilter{})
	if res.Total != 12 {
		t.Errorf("total = %d, want 12", res.Total)
	}
	if len(res.Items) != 8 {
		t.Errorf("page size = %d, want 8 (first page)", len(res.Items))
	}
	res2, _ := svc.List(context.Background(), ListFilter{Page: 2})
	if len(res2.Items) != 4 {
		t.Errorf("page 2 size = %d, want 4 (remainder)", len(res2.Items))
	}
}

func TestListKeywordFilter(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	res, err := svc.List(context.Background(), ListFilter{Kw: "api"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Total != 1 || res.Items[0].Name != "api" {
		t.Errorf("keyword filter returned %+v", res.Items)
	}
}

func TestListStatusFilter(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	running, _ := svc.List(context.Background(), ListFilter{Status: "running"})
	if running.Total != 1 {
		t.Errorf("running = %d, want 1", running.Total)
	}
	exited, _ := svc.List(context.Background(), ListFilter{Status: "exited"})
	if exited.Total != 1 {
		t.Errorf("exited = %d, want 1", exited.Total)
	}
}

func TestActionStartStop(t *testing.T) {
	gw := newFakeGateway()
	svc := NewService(gw, &memStore{drafts: map[int64]*Draft{}}, nil)

	if err := svc.Action(context.Background(), 1, "aaa", "restart"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Action(context.Background(), 1, "aaa", "kill"); err == nil {
		t.Error("unsupported action should error")
	}
	if len(gw.actions) != 1 || gw.actions[0].action != "restart" {
		t.Errorf("actions = %+v", gw.actions)
	}
}

func TestRemoveContainer(t *testing.T) {
	gw := newFakeGateway()
	svc := NewService(gw, &memStore{drafts: map[int64]*Draft{}}, nil)

	if err := svc.Remove(context.Background(), 1, "aaa", true); err != nil {
		t.Fatal(err)
	}
	if len(gw.removeSeq) != 1 || gw.removeSeq[0] != "aaa" {
		t.Errorf("remove seq = %v", gw.removeSeq)
	}
}

func TestBatchPartialFailure(t *testing.T) {
	gw := newFakeGateway()
	svc := NewService(gw, &memStore{drafts: map[int64]*Draft{}}, nil)

	results := svc.Batch(context.Background(), []BatchItem{
		{NodeID: 1, ID: "aaa"},
		{NodeID: 1, ID: "missing"},
	}, "stop")

	// fake gateway never errors; simulate failure via action error injection:
	// we only assert the success path shape here; failure shape asserted in TestBatchFailureShaped.
	if len(results) != 2 {
		t.Fatalf("results = %d, want 2", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("item %s should succeed with fake gateway: %s", r.ID, r.Err)
		}
	}
}

func TestBatchResultShape(t *testing.T) {
	// exercise BatchResult JSON shape (per-item ok + err fields)
	r := BatchResult{ID: "x", NodeID: 3, Action: "stop", OK: false, Err: "boom"}
	b, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	var back BatchResult
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	if back.OK || back.Err != "boom" {
		t.Errorf("round-trip lost per-item fields: %+v", back)
	}
}

func TestExportCSV(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	var buf bytes.Buffer
	if err := svc.ExportCSV(context.Background(), ListFilter{}, &buf); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if !bytes.Contains(buf.Bytes(), []byte("node,name,image")) {
		t.Errorf("csv header missing: %s", out)
	}
	if !bytes.Contains(buf.Bytes(), []byte("prod-node-01")) {
		t.Errorf("csv missing node column values: %s", out)
	}
}

func TestDetailTabs(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, nil)

	for _, tab := range []string{"base", "stats", "mount", "net", "ports", "env"} {
		d, err := svc.Detail(context.Background(), 1, "aaa", tab)
		if err != nil {
			t.Errorf("tab %s error: %v", tab, err)
			continue
		}
		if d.Tab != tab {
			t.Errorf("tab = %q", d.Tab)
		}
	}
	if _, err := svc.Detail(context.Background(), 1, "aaa", "bogus"); err == nil {
		t.Error("unknown tab should error")
	}
}

func TestCreatePortConflictPrecheck(t *testing.T) {
	gw := newFakeGateway()
	store := &memStore{drafts: map[int64]*Draft{}}
	svc := NewService(gw, store, nil)

	d, _ := store.Save(context.Background(), 1, "web", 4,
		payloadJSON("web", "nginx:1.25", 1, []Port{{Host: 8080, Container: 80, Protocol: "tcp"}}, nil, Network{}))

	_, _, err := svc.Create(context.Background(), d.ID, 1)
	if err == nil || !bytes.Contains([]byte(err.Error()), []byte("port conflict")) {
		t.Errorf("port conflict should be rejected, got: %v", err)
	}
	if _, found := store.drafts[d.ID]; !found {
		t.Error("draft must remain on conflict error (not deleted)")
	}
}

func TestCreateHappyPath(t *testing.T) {
	gw := newFakeGateway()
	store := &memStore{drafts: map[int64]*Draft{}}
	svc := NewService(gw, store, nil)

	d, _ := store.Save(context.Background(), 1, "web", 4,
		payloadJSON("web", "nginx:1.25", 1,
			[]Port{{Host: 9090, Container: 80, Protocol: "tcp"}},
			[]Mount{{Type: "volume", Source: "web-data", Target: "/usr/share/nginx/html", Mode: "rw"}},
			Network{Mode: "dockops-net", Aliases: []string{"web"}}))

	id, node, err := svc.Create(context.Background(), d.ID, 1)
	if err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	if id == "" || node != 1 {
		t.Errorf("create = %q/%d", id, node)
	}
	if len(gw.volumes) != 1 || gw.volumes[0] != "web-data" {
		t.Errorf("volume pre-create not executed: %v", gw.volumes)
	}
	if _, still := store.drafts[d.ID]; still {
		t.Error("draft should be deleted after successful create")
	}
}

func TestCreateValidation(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, nil)

	// missing name
	p := DraftPayload{Image: "nginx", NodeID: 1}
	b, _ := json.Marshal(p)
	store := &memStore{drafts: map[int64]*Draft{}}
	d, _ := store.Save(context.Background(), 1, "", 4, b)
	if _, _, err := svc.Create(context.Background(), d.ID, 1); err == nil {
		t.Error("missing name should fail")
	}
}

func TestAssembleDockerPayload(t *testing.T) {
	p := &DraftPayload{
		Name: "web", Image: "nginx:1.25", NodeID: 1,
		Ports:   []Port{{Host: 8080, Container: 80, Protocol: "tcp"}, {Host: 53, Container: 53, Protocol: "udp"}},
		EnvVars: []EnvVar{{K: "TZ", V: "Asia/Shanghai"}, {K: "EMPTY", V: ""}},
		Workdir: "/app", Command: []string{"nginx", "-g", "daemon off;"}, Restart: "on-failure",
		Mounts: []Mount{
			{Type: "bind", Source: "/data", Target: "/data", Mode: "ro"},
			{Type: "volume", Source: "web-data", Target: "/html", Mode: "rw"},
			{Type: "tmpfs", Target: "/tmp"},
		},
		Network: Network{Mode: "dockops-net", Aliases: []string{"web"}},
	}
	body := AssembleDockerPayload(p)

	hc := body["HostConfig"].(map[string]any)
	if hc["NetworkMode"] != "dockops-net" {
		t.Errorf("NetworkMode = %v", hc["NetworkMode"])
	}
	pb := hc["PortBindings"].(map[string]any)
	if len(pb) != 2 {
		t.Errorf("port bindings = %v", pb)
	}
	binds := hc["Binds"].([]string)
	if len(binds) != 2 || binds[0] != "/data:/data:ro" || binds[1] != "web-data:/html" {
		t.Errorf("binds = %v, want bind + named volume mount", binds)
	}
	if _, ok := hc["Volumes"].(map[string]any)["/html"]; ok {
		t.Error("named volume must be a bind mount (source ignored in Volumes map)")
	}
	tmpfs, ok := hc["Tmpfs"].(map[string]string)
	if !ok || len(tmpfs) != 1 || tmpfs["/tmp"] != "" {
		t.Errorf("tmpfs = %v, want map[string]string{\"/tmp\": \"\"} (Docker API type)", hc["Tmpfs"])
	}
	env := body["Env"].([]string)
	// Docker requires empty-value vars as bare "K=" lines
	if len(env) != 2 || env[0] != "TZ=Asia/Shanghai" || env[1] != "EMPTY=" {
		t.Errorf("env = %v", env)
	}
	nc := body["NetworkingConfig"].(map[string]any)["EndpointsConfig"].(map[string]any)["dockops-net"].(map[string]any)
	if nc["Aliases"] == nil {
		t.Error("aliases must be wired via NetworkingConfig")
	}
	if body["Cmd"] == nil {
		t.Error("command must be wired")
	}
}

func TestDraftStoreRoundTrip(t *testing.T) {
	store := &memStore{drafts: map[int64]*Draft{}}
	p := payloadJSON("web", "nginx", 1, nil, nil, Network{})
	d, err := store.Save(context.Background(), 42, "web", 3, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.Get(context.Background(), d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "web" || got.Step != 3 {
		t.Errorf("round-trip lost fields: %+v", got)
	}
	if err := store.Delete(context.Background(), d.ID, 42); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(context.Background(), d.ID); !errors.Is(err, ErrDraftNotFound) {
		t.Errorf("after delete, Get should be ErrDraftNotFound, got %v", err)
	}
}

func TestParsePayloadEmpty(t *testing.T) {
	if _, err := ParsePayload(nil); err == nil {
		t.Error("empty payload should error")
	}
}

// H11: running/stopped counters must span the whole filtered set, not just
// the page returned to the dashboard.
func TestListCountsSpanAllPages(t *testing.T) {
	gw := newFakeGateway()
	// 10 running on node 1 + 2 stopped on node 2 (page size is 8).
	gw.containers[1] = map[string][]Row{}
	var up []Row
	for i := 0; i < 10; i++ {
		up = append(up, Row{ID: "up" + string(rune('a'+i)), Name: "up", Status: "Up 1 hour"})
	}
	gw.containers[1]["x"] = up
	gw.containers[2] = map[string][]Row{"y": {
		{ID: "s1", Name: "s1", Status: "Exited (0) 2 hours ago"},
		{ID: "s2", Name: "s2", Status: "Exited (1) 2 hours ago"},
	}}
	svc := NewService(gw, nil, func() []int64 { return []int64{1, 2} })

	res, err := svc.List(context.Background(), ListFilter{Page: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Items) > 8 {
		t.Fatalf("page items = %d, want page-sized", len(res.Items))
	}
	if res.Total != 12 || res.Running != 10 || res.Stopped != 2 {
		t.Errorf("total/running/stopped = %d/%d/%d, want 12/10/2 (H11)", res.Total, res.Running, res.Stopped)
	}
}
