package container

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/cliffdev/dockops/internal/rbac"
)

// NodePorts is an existing published-port binding on a node (conflict precheck input).
type NodePorts struct {
	Container  string
	HostPort   int
	Container_ int
	Protocol   string
}

// DockerGateway is the subset of dockershim.NodeClient the container service needs.
// Defined locally so tests mock only what the service touches.
type DockerGateway interface {
	NodeName(ctx context.Context, nodeID int64) string
	NodeEnv(ctx context.Context, nodeID int64) string
	ContainerList(ctx context.Context, nodeID int64) ([]Row, error)
	ContainerInspect(ctx context.Context, nodeID int64, containerID string) (map[string]any, error)
	ContainerAction(ctx context.Context, nodeID int64, containerID string, action string) error
	ContainerRemove(ctx context.Context, nodeID int64, containerID string, force bool) error
	ContainerStats(ctx context.Context, nodeID int64, containerID string) (map[string]any, error)
	ContainerPorts(ctx context.Context, nodeID int64) ([]NodePorts, error)
	ContainerCreate(ctx context.Context, nodeID int64, payload map[string]any) (string, error)
	VolumeEnsure(ctx context.Context, nodeID int64, name string) error
	// 阶段十七 P0-4：容器文件传输（Docker /containers/{id}/archive）。
	ContainerDownloadFile(ctx context.Context, nodeID int64, containerID, path string) (io.ReadCloser, error)
	ContainerUploadFile(ctx context.Context, nodeID int64, containerID, path string, content io.Reader) error
}

// Row is a platform container summary (API-facing).
type Row struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Image   string  `json:"image"`
	Status  string  `json:"status"`
	NodeID  int64   `json:"node_id"`
	Node    string  `json:"node"`
	Env     string  `json:"env"`
	CPUPct  float64 `json:"cpu_pct"`
	MemPct  float64 `json:"mem_pct"`
	Created string  `json:"created"`
	Ports   string  `json:"ports"`
}

// ListFilter mirrors GET /containers query params.
type ListFilter struct {
	Kw      string
	Node    string // node id as string
	Status  string
	Page    int
	PerPage int // 0 → service default; capped at maxContainerPerPage
}

// maxContainerPerPage 防止客户端用超大 per_page 强制全量返回。
const maxContainerPerPage = 100

// ListResult is the merged, paginated container list.
type ListResult struct {
	Items []Row `json:"items"`
	Total int   `json:"total"`
	Page  int   `json:"page"`
	Pages int   `json:"pages"`
	// Running/Stopped are computed over the whole filtered set, not just the
	// current page (H11: dashboard counters must not cap at the page size).
	Running int `json:"running"`
	Stopped int `json:"stopped"`
}

// DetailTab is one of base/stats/mount/net/ports/env.
type DetailTab struct {
	Tab  string         `json:"tab"`
	Data map[string]any `json:"data"`
}

// BatchResult reports per-item outcomes (partial failure semantics).
type BatchResult struct {
	ID     string `json:"id"`
	NodeID int64  `json:"node_id"`
	Action string `json:"action"`
	OK     bool   `json:"ok"`
	Err    string `json:"err,omitempty"`
}

// Service is the container domain service (control plane core).
type Service struct {
	gateway  DockerGateway
	store    DraftStore
	nodes    func() []int64 // node id set visible to the caller
	PageSize int
}

// NewService wires deps. nodes enumerates visible node ids (node.Service.List).
func NewService(gateway DockerGateway, store DraftStore, nodes func() []int64) *Service {
	return &Service{gateway: gateway, store: store, nodes: nodes, PageSize: 8}
}

// List fans out to every node in parallel, merges, filters, paginates (page size 8).
func (s *Service) List(ctx context.Context, f ListFilter) (*ListResult, error) {
	nodes := s.visibleNodes(ctx)
	type nodeRes struct {
		id   int64
		rows []Row
		err  error
	}
	resCh := make(chan nodeRes, len(nodes))
	var wg sync.WaitGroup
	for _, n := range nodes {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			rows, err := s.gateway.ContainerList(ctx, id)
			resCh <- nodeRes{id: id, rows: rows, err: err}
		}(n)
	}
	wg.Wait()
	close(resCh)

	all := make([]Row, 0)
	for r := range resCh {
		if r.err != nil {
			continue // single-node failure does not break the list
		}
		for i := range r.rows {
			r.rows[i].NodeID = r.id
			r.rows[i].Node = s.gateway.NodeName(ctx, r.id)
			r.rows[i].Env = s.gateway.NodeEnv(ctx, r.id)
			// H17: env-scoped roles only see their environment.
			if !rbac.EnvAllowed(rbac.EnvScope(ctx), r.rows[i].Env) {
				continue
			}
			all = append(all, r.rows[i])
		}
	}

	// Filter
	filtered := make([]Row, 0, len(all))
	for _, row := range all {
		if f.Kw != "" && !strings.Contains(strings.ToLower(row.Name+" "+row.ID+" "+row.Image), strings.ToLower(f.Kw)) {
			continue
		}
		if f.Node != "" && fmt.Sprintf("%d", row.NodeID) != f.Node {
			continue
		}
		statusOK := true
		switch f.Status {
		case "running":
			statusOK = strings.HasPrefix(row.Status, "Up")
		case "exited":
			statusOK = strings.HasPrefix(row.Status, "Exited")
		case "abnormal":
			// exited with a non-zero exit code
			statusOK = strings.HasPrefix(row.Status, "Exited") && exitCode(row.Status) != "0"
		}
		if !statusOK {
			continue
		}
		filtered = append(filtered, row)
	}

	sort.SliceStable(filtered, func(i, j int) bool { return filtered[i].Created > filtered[j].Created })

	total := len(filtered)
	running, stopped := 0, 0
	for _, row := range filtered {
		if strings.HasPrefix(row.Status, "Up") {
			running++
		}
		if strings.HasPrefix(row.Status, "Exited") {
			stopped++
		}
	}
	// Negative page signals "export all" — skip pagination entirely.
	if f.Page < 0 {
		return &ListResult{Items: filtered, Total: total, Page: -1, Pages: 1, Running: running, Stopped: stopped}, nil
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	perPage := f.PerPage
	if perPage <= 0 {
		perPage = s.PageSize
	}
	if perPage > maxContainerPerPage {
		perPage = maxContainerPerPage
	}
	pages := (total + perPage - 1) / perPage
	if pages == 0 {
		pages = 1
	}
	if page > pages {
		page = pages
	}
	start := (page - 1) * perPage
	end := start + perPage
	if end > total {
		end = total
	}
	return &ListResult{Items: filtered[start:end], Total: total, Page: page, Pages: pages, Running: running, Stopped: stopped}, nil
}

// visibleNodes returns node ids the caller may see (env-visibility enforced
// upstream by node.Service.List env filtering).
func (s *Service) visibleNodes(ctx context.Context) []int64 {
	if s.nodes == nil {
		return nil
	}
	return s.nodes()
}

// assertNodeEnv rejects cross-environment operations (H17 -> 5031).
func (s *Service) assertNodeEnv(ctx context.Context, nodeID int64) error {
	scope := rbac.EnvScope(ctx)
	if scope == "" || s.gateway == nil {
		return nil
	}
	if env := s.gateway.NodeEnv(ctx, nodeID); !rbac.EnvAllowed(scope, env) {
		return fmt.Errorf("%w: node %d is %s", rbac.ErrEnvIsolated, nodeID, env)
	}
	return nil
}

// Action starts/stops/restarts one container on its node.
func (s *Service) Action(ctx context.Context, nodeID int64, containerID, action string) error {
	if s.gateway == nil {
		return fmt.Errorf("docker gateway unavailable")
	}
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	if action == "remove" {
		return s.Remove(ctx, nodeID, containerID, true)
	}
	switch action {
	case "start", "stop", "restart":
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
	return s.gateway.ContainerAction(ctx, nodeID, containerID, action)
}

// Remove deletes one container (force semantics per API).
func (s *Service) Remove(ctx context.Context, nodeID int64, containerID string, force bool) error {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	return s.gateway.ContainerRemove(ctx, nodeID, containerID, force)
}

// Batch applies an action to many (node, container) pairs in parallel,
// reporting per-item results.
func (s *Service) Batch(ctx context.Context, items []BatchItem, action string) []BatchResult {
	results := make([]BatchResult, len(items))
	if s.gateway == nil {
		for i := range results {
			results[i] = BatchResult{ID: items[i].ID, NodeID: items[i].NodeID, Action: action, OK: false, Err: "docker gateway unavailable"}
		}
		return results
	}
	var wg sync.WaitGroup
	for i, it := range items {
		wg.Add(1)
		go func(i int, it BatchItem) {
			defer wg.Done()
			err := s.Action(ctx, it.NodeID, it.ID, action)
			results[i] = BatchResult{ID: it.ID, NodeID: it.NodeID, Action: action, OK: err == nil}
			if err != nil {
				results[i].Err = err.Error()
			}
		}(i, it)
	}
	wg.Wait()
	return results
}

// BatchItem identifies one target of a batch operation.
type BatchItem struct {
	NodeID       int64  `json:"node_id"`
	ID           string `json:"id"`
	ConfirmToken string `json:"confirm_token,omitempty"`
}

// ExportCSV writes the filtered list as CSV (streaming).
func (s *Service) ExportCSV(ctx context.Context, f ListFilter, w io.Writer) error {
	res, err := s.List(ctx, f)
	if err != nil {
		return err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"node", "name", "image", "status", "cpu%", "mem%", "created", "ports"}); err != nil {
		return err
	}
	for _, r := range res.Items {
		if err := cw.Write([]string{r.Node, r.Name, r.Image, r.Status, fmt.Sprintf("%.1f", r.CPUPct), fmt.Sprintf("%.1f", r.MemPct), r.Created, r.Ports}); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}

// Detail returns one detail tab for a container.
func (s *Service) Detail(ctx context.Context, nodeID int64, containerID, tab string) (*DetailTab, error) {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return nil, err
	}
	switch tab {
	case "base", "stats", "mount", "net", "ports", "env":
	default:
		return nil, fmt.Errorf("unknown tab %q", tab)
	}
	data, err := s.gateway.ContainerInspect(ctx, nodeID, containerID)
	if err != nil {
		return nil, err
	}
	if tab == "stats" {
		stats, err := s.gateway.ContainerStats(ctx, nodeID, containerID)
		if err != nil {
			return nil, err
		}
		data = stats
	}
	return &DetailTab{Tab: tab, Data: data}, nil
}

// Create validates a draft, pre-checks port conflicts, creates volumes, deploys.
func (s *Service) Create(ctx context.Context, draftID int64, userID int64) (string, int64, error) {
	d, err := s.store.Get(ctx, draftID)
	if err != nil {
		return "", 0, fmt.Errorf("load draft: %w", err)
	}
	// H4 (IDOR): draft ids are enumerable — only the owner may deploy.
	if d.UserID != userID {
		return "", 0, ErrDraftForbidden
	}
	p, err := ParsePayload(d.Payload)
	if err != nil {
		return "", 0, err
	}
	if err := validatePayload(p); err != nil {
		return "", 0, err
	}

	nodeID := p.NodeID
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return "", 0, err
	}
	if err := s.precheckPorts(ctx, nodeID, p); err != nil {
		return "", 0, err
	}
	for _, m := range p.Mounts {
		if m.Type == "volume" && needVolume(m) {
			if err := s.gateway.VolumeEnsure(ctx, nodeID, m.Source); err != nil {
				return "", 0, fmt.Errorf("create volume %s: %w", m.Source, err)
			}
		}
	}
	payload := AssembleDockerPayload(p)
	id, err := s.gateway.ContainerCreate(ctx, nodeID, payload)
	if err != nil {
		return "", 0, err
	}
	_ = s.store.Delete(ctx, draftID, userID)
	return id, nodeID, nil
}

var (
	// ErrDraftForbidden is returned when a user tries to deploy another
	// user's draft (H4 IDOR).
	ErrDraftForbidden = errors.New("forbidden: draft belongs to another user")

	nameRe     = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{1,31}$`)
	exitCodeRe = regexp.MustCompile(`Exited\s*\((-?\d+)\)`)
)

// exitCode extracts docker's exit code from a status string like
// "Exited (1) 3 minutes ago".
func exitCode(status string) string {
	m := exitCodeRe.FindStringSubmatch(status)
	if m == nil {
		return ""
	}
	return m[1]
}

// precheckPorts rejects host-port collisions with existing containers.
func (s *Service) precheckPorts(ctx context.Context, nodeID int64, p *DraftPayload) error {
	if len(p.Ports) == 0 {
		return nil
	}
	existing, err := s.gateway.ContainerPorts(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("read existing ports: %w", err)
	}
	taken := map[int64]bool{}
	for _, e := range existing {
		taken[int64(e.HostPort)] = true
	}
	for _, pt := range p.Ports {
		if taken[int64(pt.Host)] {
			return fmt.Errorf("port conflict: host port %d already published", pt.Host)
		}
	}
	return nil
}

func validatePayload(p *DraftPayload) error {
	if p.Name == "" {
		return errors.New("name is required")
	}
	if p.Image == "" {
		return errors.New("image is required")
	}
	if p.NodeID == 0 {
		return errors.New("node is required")
	}
	return nil
}

func needVolume(m Mount) bool { return m.Source != "" }
