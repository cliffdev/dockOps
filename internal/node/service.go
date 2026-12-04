package node

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Node represents a managed Docker host. Connectivity is agent-only: the
// agent dials out to the platform and carries all Docker control traffic.
// Host is the agent-reported host NIC address list (", "-joined; display
// only, never dialled).
type Node struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Host    string `json:"host,omitempty"`
	Env     string `json:"env"`
	RoleTag string `json:"role_tag"`
	Status  string `json:"status"`
	Note    string `json:"note"`
	// 阶段十七 P1-2：字符串标签数组（筛选/批量）。迁移 023。
	Labels    []string   `json:"labels"`
	CreatedAt time.Time  `json:"created_at"`
	LastHBAt  *time.Time `json:"last_heartbeat_at,omitempty"`

	// 规格快照：来自节点 Docker Engine GET /info（经 agent 隧道采集，失败
	// 则保持空值，前端按字段显示 —，不做推测填充）。
	DockerVersion  string     `json:"docker,omitempty"`
	OSName         string     `json:"os,omitempty"`
	CPUCores       int        `json:"cores,omitempty"`
	MemTotal       int64      `json:"mem_total,omitempty"`
	FactsUpdatedAt *time.Time `json:"facts_updated_at,omitempty"`
}

// Facts is the engine specification snapshot collected from a node.
type Facts struct {
	DockerVersion string
	OSName        string
	CPUCores      int
	MemTotal      int64 // bytes
}

// IsZero reports whether the collector produced no usable data (all fields
// empty), in which case nothing should be persisted.
func (f Facts) IsZero() bool {
	return f.DockerVersion == "" && f.OSName == "" && f.CPUCores == 0 && f.MemTotal == 0
}

// FactsCollector collects engine facts from a node (implemented by
// dockershim over the agent tunnel). Kept as an interface so node stays
// free of Docker deps.
type FactsCollector interface {
	NodeFacts(ctx context.Context, nodeID int64) (Facts, error)
}

// EnginePinger probes a node's Docker engine through the agent tunnel
// (implemented by dockershim). It backs the "connection test" endpoint.
type EnginePinger interface {
	PingNode(ctx context.Context, nodeID int64) error
}

// TunnelStatus reports whether a node currently has a live agent tunnel.
type TunnelStatus interface {
	Online(nodeID int64) bool
}

// ErrFactsUnavailable is returned when no collector is wired, so callers can
// treat it as "nothing to do".
var ErrFactsUnavailable = errors.New("node facts collector not configured")

// ErrPingerUnavailable is returned when no engine pinger is wired (fail
// closed instead of pretending the node is reachable).
var ErrPingerUnavailable = errors.New("node engine pinger not configured")

// ErrNodeNotFound is returned when a node doesn't exist.
var ErrNodeNotFound = errors.New("node not found")

// NodeRepo abstracts DB operations for nodes.
type NodeRepo interface {
	Create(ctx context.Context, n *Node) error
	GetByID(ctx context.Context, id int64) (*Node, error)
	GetByName(ctx context.Context, name string) (*Node, error)
	List(ctx context.Context, env, keyword string) ([]*Node, error)
	Update(ctx context.Context, n *Node) error
	Delete(ctx context.Context, id int64) error
	// SaveHost stores the agent-reported source address (display only).
	SaveHost(ctx context.Context, id int64, host string) error
	SaveAgentToken(ctx context.Context, id int64, token string) error
	AgentToken(ctx context.Context, id int64) (string, error)
	// Heartbeat marks a node online at the given time (agent report, tunnel
	// registration, or a successful docker probe).
	Heartbeat(ctx context.Context, id int64, at time.Time) error
	// MarkOffline flips one node's status to offline.
	MarkOffline(ctx context.Context, id int64) error
	// MarkOfflineStale flips every online node whose last heartbeat is older
	// than the cutoff to offline; returns the number of nodes changed.
	MarkOfflineStale(ctx context.Context, before time.Time) (int64, error)
	// SaveFacts stores the engine specification snapshot (docker/os/cpu/mem).
	SaveFacts(ctx context.Context, id int64, f Facts) error
	// NodeIDsNeedingFacts lists nodes whose snapshot is missing or older than
	// the given cutoff (background refresh loop).
	NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error)
}

// OfflineAfter is the heartbeat silence after which a node is declared
// offline (design: 90s without heartbeat → offline).
const OfflineAfter = 90 * time.Second

// Service handles node operations.
type Service struct {
	repo    NodeRepo
	tunnels TunnelStatus   // live agent tunnels; nil = unknown (never trusted alone)
	pinger  EnginePinger   // docker probe over the agent tunnel
	facts   FactsCollector // engine spec collection; nil = 不采集
}

// NewService creates a node service.
func NewService(repo NodeRepo) *Service {
	return &Service{repo: repo}
}

// SetTunnelStatus wires the live tunnel pool (online display + Ping fast path).
func (s *Service) SetTunnelStatus(t TunnelStatus) { s.tunnels = t }

// SetEnginePinger wires the docker probe over the agent tunnel (production).
func (s *Service) SetEnginePinger(p EnginePinger) { s.pinger = p }

// SetFactsCollector wires engine specification collection (production).
func (s *Service) SetFactsCollector(c FactsCollector) { s.facts = c }

// RefreshFacts collects and persists a node's engine specification. It is
// best-effort: a missing collector or an unreachable node returns an error
// without touching stored data, so callers may ignore the result.
func (s *Service) RefreshFacts(ctx context.Context, id int64) error {
	if s.facts == nil {
		return ErrFactsUnavailable
	}
	f, err := s.facts.NodeFacts(ctx, id)
	if err != nil {
		return err
	}
	if f.IsZero() {
		return nil
	}
	return s.repo.SaveFacts(ctx, id, f)
}

// NodeIDsNeedingFacts proxies the repo query for the refresh loop.
func (s *Service) NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error) {
	return s.repo.NodeIDsNeedingFacts(ctx, staleBefore)
}

// Onboard validates and persists a new node, returning its per-node agent
// token (Bearer credential for the agent's metric reports and control
// tunnel — P0-7: stored server-side, never client-forgeable).
func (s *Service) Onboard(ctx context.Context, n *Node) (string, error) {
	if n == nil || n.Name == "" {
		return "", fmt.Errorf("node name is required")
	}
	if existing, _ := s.repo.GetByName(ctx, n.Name); existing != nil {
		return "", fmt.Errorf("node name %q already exists", n.Name)
	}
	if err := s.repo.Create(ctx, n); err != nil {
		return "", fmt.Errorf("create node: %w", err)
	}
	token, err := generateAgentToken()
	if err != nil {
		return "", err
	}
	if err := s.repo.SaveAgentToken(ctx, n.ID, token); err != nil {
		return "", fmt.Errorf("save agent token: %w", err)
	}
	return token, nil
}

// generateAgentToken returns 32 random bytes hex-encoded (256-bit).
func generateAgentToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate agent token: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// RotateAgentToken regenerates the node's agent token. The previous token
// stays valid in running agents until they reconnect, so rotation must be
// followed by redeploying the agent container with the new token.
func (s *Service) RotateAgentToken(ctx context.Context, id int64) (string, error) {
	token, err := generateAgentToken()
	if err != nil {
		return "", err
	}
	if _, err := s.repo.GetByID(ctx, id); err != nil {
		return "", err
	}
	if err := s.repo.SaveAgentToken(ctx, id, token); err != nil {
		return "", fmt.Errorf("rotate agent token: %w", err)
	}
	return token, nil
}

// AgentToken returns the stored agent token for a node (agent endpoint auth).
func (s *Service) AgentToken(ctx context.Context, id int64) (string, error) {
	return s.repo.AgentToken(ctx, id)
}

// Heartbeat records a liveness signal (agent report, tunnel registration or
// docker probe success) and marks the node online (H1).
func (s *Service) Heartbeat(ctx context.Context, id int64) error {
	return s.repo.Heartbeat(ctx, id, time.Now())
}

// MarkOfflineStale flips online nodes whose last heartbeat is older than
// cutoff to offline (offline scan, H1).
func (s *Service) MarkOfflineStale(ctx context.Context, before time.Time) (int64, error) {
	return s.repo.MarkOfflineStale(ctx, before)
}

// List returns nodes filtered by env and keyword.
func (s *Service) List(ctx context.Context, env, keyword string) ([]*Node, error) {
	return s.repo.List(ctx, env, keyword)
}

// Get returns a single node by ID.
func (s *Service) Get(ctx context.Context, id int64) (*Node, error) {
	return s.repo.GetByID(ctx, id)
}

// Ping tests node reachability. A live agent tunnel is required; the docker
// probe itself runs over the tunnel (connection test distinguishes an
// agent-connected node from one with a working Docker engine).
func (s *Service) Ping(ctx context.Context, id int64) error {
	// Fail closed: without a wired tunnel status we cannot confirm the agent
	// is connected, so the probe must not pretend success.
	if s.tunnels == nil || !s.tunnels.Online(id) {
		return ErrAgentNotConnected
	}
	if s.pinger == nil {
		return ErrPingerUnavailable
	}
	if err := s.pinger.PingNode(ctx, id); err != nil {
		return err
	}
	// A successful docker probe doubles as a liveness signal (H1).
	return s.repo.Heartbeat(ctx, id, time.Now())
}

// ErrAgentNotConnected is returned when the node has no live agent tunnel.
var ErrAgentNotConnected = errors.New("agent not connected; run the agent container on the node")

// ReportSourceAddress stores the agent's dial-in address (best effort; the
// address is display metadata only).
func (s *Service) ReportSourceAddress(ctx context.Context, id int64, addr string) {
	if addr == "" {
		return
	}
	if err := s.repo.SaveHost(ctx, id, addr); err != nil {
		// display metadata only; a failure must not break the tunnel
		return
	}
}

// maxHostIPs caps the stored address list: ops_nodes.host is VARCHAR(255),
// and 12 IPv4 addresses plus separators stay well within that bound.
const maxHostIPs = 12

// ReportHostIPs stores the host NIC addresses reported by the agent (display
// metadata only). Multiple NICs are joined with ", " so the node list can
// render one IP per line. Invalid/duplicate entries are dropped; an entirely
// invalid report leaves the previous value untouched. An error is returned
// only for a failed write so callers can log it; ingestion must not depend
// on it.
func (s *Service) ReportHostIPs(ctx context.Context, id int64, ips []string) error {
	clean := make([]string, 0, len(ips))
	seen := make(map[string]bool, len(ips))
	for _, raw := range ips {
		ip := strings.TrimSpace(raw)
		if ip == "" || seen[ip] {
			continue
		}
		// 只保留 IPv4：Agent 上报的也是 IPv4；IPv6 地址长且一列放不下，
		// 混排会让「主机 IP」列无法阅读。
		parsed := net.ParseIP(ip)
		if parsed == nil || parsed.To4() == nil {
			continue
		}
		seen[ip] = true
		clean = append(clean, ip)
		if len(clean) >= maxHostIPs {
			break
		}
	}
	if len(clean) == 0 {
		return nil
	}
	return s.repo.SaveHost(ctx, id, strings.Join(clean, ", "))
}

// Remove deletes a node (with confirm token check by caller).
func (s *Service) Remove(ctx context.Context, id int64) error {
	return s.repo.Delete(ctx, id)
}

// EditNode updates a node's metadata (name/env/role/note).
func (s *Service) EditNode(ctx context.Context, id int64, n *Node) error {
	n.ID = id
	if err := s.repo.Update(ctx, n); err != nil {
		return fmt.Errorf("update node: %w", err)
	}
	return nil
}
