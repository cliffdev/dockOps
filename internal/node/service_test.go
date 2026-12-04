package node

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"
)

type mockNodeRepo struct {
	nodes       map[int64]*Node
	agentTokens map[int64]string
	heartbeats  map[int64]time.Time
	facts       map[int64]Facts
	savedFacts  []int64
	savedHosts  map[int64]string
	nextID      int64
}

func newMockNodeRepo() *mockNodeRepo {
	return &mockNodeRepo{nodes: make(map[int64]*Node), savedHosts: make(map[int64]string)}
}

func (r *mockNodeRepo) Create(ctx context.Context, n *Node) error {
	r.nextID++
	n.ID = r.nextID
	r.nodes[n.ID] = n
	return nil
}

func (r *mockNodeRepo) GetByID(ctx context.Context, id int64) (*Node, error) {
	n, ok := r.nodes[id]
	if !ok {
		return nil, ErrNodeNotFound
	}
	return n, nil
}

func (r *mockNodeRepo) GetByName(ctx context.Context, name string) (*Node, error) {
	for _, n := range r.nodes {
		if n.Name == name {
			return n, nil
		}
	}
	return nil, nil
}

func (r *mockNodeRepo) List(ctx context.Context, env, keyword string) ([]*Node, error) {
	var out []*Node
	for _, n := range r.nodes {
		if (env == "" || n.Env == env) && (keyword == "" || contains(n.Name, keyword) || contains(n.Host, keyword)) {
			out = append(out, n)
		}
	}
	return out, nil
}

func (r *mockNodeRepo) Update(ctx context.Context, n *Node) error {
	if _, ok := r.nodes[n.ID]; !ok {
		return ErrNodeNotFound
	}
	r.nodes[n.ID] = n
	return nil
}

func (r *mockNodeRepo) Delete(ctx context.Context, id int64) error {
	if _, ok := r.nodes[id]; !ok {
		return ErrNodeNotFound
	}
	delete(r.nodes, id)
	return nil
}

func (r *mockNodeRepo) SaveHost(ctx context.Context, id int64, host string) error {
	if _, ok := r.nodes[id]; !ok {
		return ErrNodeNotFound
	}
	r.savedHosts[id] = host
	r.nodes[id].Host = host
	return nil
}

func (r *mockNodeRepo) SaveAgentToken(ctx context.Context, id int64, token string) error {
	if r.agentTokens == nil {
		r.agentTokens = map[int64]string{}
	}
	r.agentTokens[id] = token
	return nil
}

func (r *mockNodeRepo) AgentToken(ctx context.Context, id int64) (string, error) {
	if t, ok := r.agentTokens[id]; ok {
		return t, nil
	}
	return "", nil
}

func (r *mockNodeRepo) SaveFacts(ctx context.Context, id int64, f Facts) error {
	n, ok := r.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	if r.facts == nil {
		r.facts = map[int64]Facts{}
	}
	r.facts[id] = f
	r.savedFacts = append(r.savedFacts, id)
	n.DockerVersion, n.OSName, n.CPUCores, n.MemTotal = f.DockerVersion, f.OSName, f.CPUCores, f.MemTotal
	return nil
}

func (r *mockNodeRepo) NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error) {
	var out []int64
	for id, n := range r.nodes {
		if n.FactsUpdatedAt == nil || n.FactsUpdatedAt.Before(staleBefore) {
			out = append(out, id)
		}
	}
	return out, nil
}

func (r *mockNodeRepo) Heartbeat(ctx context.Context, id int64, at time.Time) error {
	n, ok := r.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	n.Status = "online"
	n.LastHBAt = &at
	if r.heartbeats == nil {
		r.heartbeats = map[int64]time.Time{}
	}
	r.heartbeats[id] = at
	return nil
}

func (r *mockNodeRepo) MarkOffline(ctx context.Context, id int64) error {
	n, ok := r.nodes[id]
	if !ok {
		return ErrNodeNotFound
	}
	n.Status = "offline"
	return nil
}

func (r *mockNodeRepo) MarkOfflineStale(ctx context.Context, before time.Time) (int64, error) {
	var changed int64
	for _, n := range r.nodes {
		if n.Status != "online" {
			continue
		}
		if n.LastHBAt == nil || n.LastHBAt.Before(before) {
			n.Status = "offline"
			changed++
		}
	}
	return changed, nil
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (s == sub || (len(sub) > 0 && indexOf(s, sub) >= 0))
}

func indexOf(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func TestNodeOnboard(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n := &Node{Name: "prod-node-01", Env: "prod"}
	token, err := svc.Onboard(context.Background(), n)
	if err != nil {
		t.Fatalf("Onboard() error: %v", err)
	}
	if n.ID == 0 {
		t.Error("node ID should be set")
	}
	if len(token) < 32 {
		t.Errorf("agent token too short: %q", token)
	}
}

// P0-7: onboarding generates a per-node agent token, stored and retrievable.
func TestNodeOnboardGeneratesAgentToken(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n := &Node{Name: "agent-tok", Env: "dev"}
	token, err := svc.Onboard(context.Background(), n)
	if err != nil {
		t.Fatalf("Onboard() error: %v", err)
	}
	if len(token) < 32 {
		t.Errorf("agent token too short: %q", token)
	}

	stored, err := svc.AgentToken(context.Background(), n.ID)
	if err != nil {
		t.Fatalf("AgentToken() error: %v", err)
	}
	if stored != token {
		t.Error("stored agent token must match the issued one")
	}
}

func TestNodeOnboardDuplicateName(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n1 := &Node{Name: "dup", Env: "prod"}
	if _, err := svc.Onboard(context.Background(), n1); err != nil {
		t.Fatalf("first onboarding: %v", err)
	}

	n2 := &Node{Name: "dup", Env: "dev"}
	_, err := svc.Onboard(context.Background(), n2)
	if err == nil {
		t.Error("Onboard() should fail on duplicate name")
	}
}

// RotateAgentToken invalidates the previous credential.
func TestRotateAgentToken(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n := &Node{Name: "rotate-me", Env: "prod"}
	old, err := svc.Onboard(context.Background(), n)
	if err != nil {
		t.Fatalf("Onboard: %v", err)
	}
	fresh, err := svc.RotateAgentToken(context.Background(), n.ID)
	if err != nil {
		t.Fatalf("RotateAgentToken: %v", err)
	}
	if fresh == old {
		t.Fatal("rotated token must differ")
	}
	if len(fresh) < 32 {
		t.Errorf("rotated token too short: %q", fresh)
	}
	stored, _ := svc.AgentToken(context.Background(), n.ID)
	if stored != fresh {
		t.Error("stored token must be the rotated one")
	}
	if _, err := svc.RotateAgentToken(context.Background(), 999); err == nil {
		t.Error("rotating an unknown node must fail")
	}
}

func TestNodeListFilter(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	svc.Onboard(context.Background(), &Node{Name: "prod-01", Env: "prod"})
	svc.Onboard(context.Background(), &Node{Name: "dev-01", Env: "dev"})

	prodNodes, _ := svc.List(context.Background(), "prod", "")
	if len(prodNodes) != 1 {
		t.Errorf("prod nodes = %d, want 1", len(prodNodes))
	}

	allNodes, _ := svc.List(context.Background(), "", "")
	if len(allNodes) != 2 {
		t.Errorf("all nodes = %d, want 2", len(allNodes))
	}

	keywordNodes, _ := svc.List(context.Background(), "", "dev")
	if len(keywordNodes) != 1 {
		t.Errorf("keyword-filtered nodes = %d, want 1", len(keywordNodes))
	}
}

func TestNodeRemove(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n := &Node{Name: "to-delete", Env: "prod"}
	svc.Onboard(context.Background(), n)

	if err := svc.Remove(context.Background(), n.ID); err != nil {
		t.Fatalf("Remove() error: %v", err)
	}

	_, err := svc.Get(context.Background(), n.ID)
	if err != ErrNodeNotFound {
		t.Errorf("after delete, get should return ErrNodeNotFound, got %v", err)
	}
}

func TestNodeEditMetadata(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)

	n := &Node{Name: "edit-me", Env: "prod"}
	svc.Onboard(context.Background(), n)

	n.Note = "updated"
	n.Env = "staging"
	if err := svc.EditNode(context.Background(), n.ID, n); err != nil {
		t.Fatalf("EditNode() error: %v", err)
	}
	got, _ := svc.Get(context.Background(), n.ID)
	if got.Note != "updated" || got.Env != "staging" {
		t.Errorf("edit not persisted: %+v", got)
	}
}

// Ping fails closed when the node has no live agent tunnel.
func TestPingRequiresTunnel(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)
	svc.Onboard(context.Background(), &Node{Name: "p1", Env: "prod"})

	err := svc.Ping(context.Background(), 1)
	if err != ErrAgentNotConnected {
		t.Fatalf("Ping without tunnels wired = %v, want ErrAgentNotConnected", err)
	}

	svc.SetTunnelStatus(fakeTunnelStatus{online: false})
	if err := svc.Ping(context.Background(), 1); err != ErrAgentNotConnected {
		t.Fatalf("Ping with offline tunnel = %v, want ErrAgentNotConnected", err)
	}
}

// Ping runs the docker probe over the tunnel and heartbeats on success.
func TestPingProbesAndHeartbeats(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Name: "p1", Status: "offline"}
	svc := NewService(repo)
	svc.SetTunnelStatus(fakeTunnelStatus{online: true})

	boom := &probeError{}
	svc.SetEnginePinger(boom)
	if err := svc.Ping(context.Background(), 1); err != boom {
		t.Fatalf("Ping error = %v, want probe error", err)
	}
	if repo.nodes[1].Status == "online" {
		t.Error("failed probe must not heartbeat")
	}

	svc.SetEnginePinger(okPinger{})
	if err := svc.Ping(context.Background(), 1); err != nil {
		t.Fatalf("Ping: %v", err)
	}
	if repo.nodes[1].Status != "online" {
		t.Error("successful probe must mark the node online")
	}
}

type fakeTunnelStatus struct{ online bool }

func (f fakeTunnelStatus) Online(int64) bool { return f.online }

type okPinger struct{}

func (okPinger) PingNode(ctx context.Context, nodeID int64) error { return nil }

type probeError struct{}

func (*probeError) Error() string                         { return "probe failed" }
func (*probeError) PingNode(context.Context, int64) error { return &probeError{} }

// H1: a successful probe/agent report marks the node online and records the
// heartbeat timestamp.
func TestHeartbeatMarksNodeOnline(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[7] = &Node{ID: 7, Name: "n7", Status: "offline"}
	svc := NewService(repo)

	if err := svc.Heartbeat(context.Background(), 7); err != nil {
		t.Fatalf("Heartbeat() error = %v", err)
	}
	if repo.nodes[7].Status != "online" {
		t.Errorf("status = %q, want online", repo.nodes[7].Status)
	}
	if repo.nodes[7].LastHBAt == nil || time.Since(*repo.nodes[7].LastHBAt) > 5*time.Second {
		t.Errorf("last heartbeat not recorded: %v", repo.nodes[7].LastHBAt)
	}

	if err := svc.Heartbeat(context.Background(), 999); err != ErrNodeNotFound {
		t.Errorf("unknown node heartbeat error = %v, want ErrNodeNotFound", err)
	}
}

// H1: the offline scan only flips online nodes whose heartbeat is stale.
func TestMarkOfflineStaleFlipsOnlyStaleNodes(t *testing.T) {
	old := time.Now().Add(-5 * time.Minute)
	fresh := time.Now()
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Status: "online", LastHBAt: &old}
	repo.nodes[2] = &Node{ID: 2, Status: "online", LastHBAt: &fresh}
	repo.nodes[3] = &Node{ID: 3, Status: "offline"}

	svc := NewService(repo)
	changed, err := svc.MarkOfflineStale(context.Background(), time.Now().Add(-OfflineAfter))
	if err != nil {
		t.Fatalf("MarkOfflineStale() error = %v", err)
	}
	if changed != 1 {
		t.Errorf("changed = %d, want 1", changed)
	}
	if repo.nodes[1].Status != "offline" {
		t.Errorf("stale node status = %q, want offline", repo.nodes[1].Status)
	}
	if repo.nodes[2].Status != "online" {
		t.Errorf("fresh node status = %q, want online", repo.nodes[2].Status)
	}
}

// The agent-reported source address is stored as display metadata.
func TestReportSourceAddress(t *testing.T) {
	repo := newMockNodeRepo()
	repo.nodes[1] = &Node{ID: 1, Name: "p1"}
	svc := NewService(repo)

	svc.ReportSourceAddress(context.Background(), 1, "10.1.2.3:51234")
	if repo.savedHosts[1] != "10.1.2.3:51234" {
		t.Errorf("saved host = %q", repo.savedHosts[1])
	}
	// unknown node: must not panic (best effort)
	svc.ReportSourceAddress(context.Background(), 42, "1.2.3.4:9")
}

// 多网卡主机地址：去重、校验、按 ", " 拼接后落库，供节点管理展示多 IP。
func TestReportHostIPs(t *testing.T) {
	repo := newMockNodeRepo()
	svc := NewService(repo)
	repo.nodes[1] = &Node{ID: 1, Name: "n1"}

	svc.ReportHostIPs(context.Background(), 1,
		[]string{"10.0.0.5", "192.168.1.8", "10.0.0.5", " ", "not-an-ip", "::1"})
	if got, want := repo.savedHosts[1], "10.0.0.5, 192.168.1.8"; got != want {
		t.Fatalf("host = %q, want %q", got, want)
	}

	// 上限 12 条：host 列为 VARCHAR(255)，不能因超长导致写入失败。
	ips := make([]string, 0, 13)
	for i := 1; i <= 13; i++ {
		ips = append(ips, "10.1.0."+strconv.Itoa(i))
	}
	svc.ReportHostIPs(context.Background(), 1, ips)
	if got := len(strings.Split(repo.savedHosts[1], ", ")); got != 12 {
		t.Fatalf("capped host count = %d, want 12", got)
	}

	// 全部非法时不得覆盖已有值。
	svc.ReportHostIPs(context.Background(), 1, []string{"bad"})
	if got := repo.savedHosts[1]; got == "bad" || got == "" {
		t.Fatalf("invalid report overwrote host: %q", got)
	}
}
