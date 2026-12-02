package volume

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"

	"github.com/cliffdev/dockops/internal/rbac"
)

// VolumeRow is an API-facing volume summary.
type VolumeRow struct {
	Name   string `json:"name"`
	Driver string `json:"driver"`
	NodeID int64  `json:"node_id"`
	Node   string `json:"node"`
	Env    string `json:"env"`
	SizeMB int64  `json:"size_mb"`
	Note   string `json:"note"`
	// Mountpoint 是宿主机上的数据目录，CreatedAt 为卷创建时间（RFC3339）。
	Mountpoint string `json:"mountpoint,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
	// Containers 是当前挂载该卷的容器数（含已停止）。nil 表示该节点统计
	// 失败（与「0 = 未挂载」区分开，前端显示 —）。
	Containers *int `json:"containers,omitempty"`
}

// Detail is GET /volumes/{name}/detail payload.
type Detail struct {
	Name    string         `json:"name"`
	Driver  string         `json:"driver"`
	Options map[string]any `json:"options"`
	Usage   []MountUsage   `json:"usage"` // containers currently mounting it
	Note    string         `json:"note"`
}

// MountUsage is one container mounting this volume.
type MountUsage struct {
	Name      string `json:"name"`
	Container string `json:"container"`
}

// Gateway is the subset of dockershim the volume service needs.
type Gateway interface {
	NodeName(ctx context.Context, nodeID int64) string
	NodeEnv(ctx context.Context, nodeID int64) string
	VolumeList(ctx context.Context, nodeID int64) ([]RawVolume, error)
	VolumeDetail(ctx context.Context, nodeID int64, name string) (RawVolumeDetail, error)
	VolumeCreate(ctx context.Context, nodeID int64, name, driver string, opts map[string]any) error
	VolumeRemove(ctx context.Context, nodeID int64, name string) error
	VolumeMountedBy(ctx context.Context, nodeID int64, name string) ([]MountUsage, error)
	// VolumeRefCounts returns volume name → mounting container count for a
	// whole node in one pass (list page annotation).
	VolumeRefCounts(ctx context.Context, nodeID int64) (map[string]int, error)
	// VolumeExport streams the volume's data as a tar archive via a temp
	// read-only mount container. The reader's Close removes the temp
	// container — callers must close it after streaming.
	VolumeExport(ctx context.Context, nodeID int64, name string) (io.ReadCloser, error)
}

// RawVolume is the SDK volume entry (decoupled for tests).
type RawVolume struct {
	Name       string
	Driver     string
	Mountpoint string
	Size       int64
	CreatedAt  string
}

// RawVolumeDetail is the SDK detail (with mounts).
type RawVolumeDetail struct {
	Name    string
	Driver  string
	Options map[string]any
	Mounts  []MountUsage
}

// Service is the volume domain service.
type Service struct {
	gateway Gateway
	nodes   func() []int64
}

// NewService wires deps.
func NewService(gateway Gateway, nodes func() []int64) *Service {
	return &Service{gateway: gateway, nodes: nodes}
}

// List fans out to all visible nodes.
func (s *Service) List(ctx context.Context) ([]VolumeRow, error) {
	if s.nodes == nil {
		return []VolumeRow{}, nil
	}
	type res struct {
		id      int64
		rows    []RawVolume
		refs    map[string]int
		refsErr error
		err     error
	}
	ch := make(chan res, 16)
	var wg sync.WaitGroup
	for _, id := range s.nodes() {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			rows, err := s.gateway.VolumeList(ctx, id)
			// 挂载容器数按节点一次性统计（失败不阻塞列表）。
			refs, refsErr := s.gateway.VolumeRefCounts(ctx, id)
			ch <- res{id: id, rows: rows, refs: refs, refsErr: refsErr, err: err}
		}(id)
	}
	wg.Wait()
	close(ch)

	out := make([]VolumeRow, 0)
	for r := range ch {
		if r.err != nil {
			continue // single node failure must not break the list
		}
		for _, v := range r.rows {
			env := s.gateway.NodeEnv(ctx, r.id)
			if !rbac.EnvAllowed(rbac.EnvScope(ctx), env) {
				continue
			}
			row := VolumeRow{
				Name:       v.Name,
				Driver:     v.Driver,
				NodeID:     r.id,
				Node:       s.gateway.NodeName(ctx, r.id),
				Env:        env,
				SizeMB:     v.Size / (1024 * 1024),
				Mountpoint: v.Mountpoint,
				CreatedAt:  v.CreatedAt,
			}
			// 统计失败时保持 nil（未知），不要把「不知道」写成 0。
			if r.refsErr == nil {
				n := r.refs[v.Name]
				row.Containers = &n
			}
			out = append(out, row)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Detail returns volume detail incl. mounting containers (for the "in use" refusal UX).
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

func (s *Service) Detail(ctx context.Context, nodeID int64, name string) (*Detail, error) {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return nil, err
	}
	raw, err := s.gateway.VolumeDetail(ctx, nodeID, name)
	if err != nil {
		return nil, fmt.Errorf("volume detail: %w", err)
	}
	return &Detail{
		Name:    raw.Name,
		Driver:  raw.Driver,
		Options: raw.Options,
		Usage:   raw.Mounts,
	}, nil
}

// Export streams the volume's data as a tar archive. The returned reader's
// Close removes the temporary mount container on the node — the handler must
// close it after streaming (defer), or the temp container leaks.
// Env isolation applies like every other per-node operation (H17).
func (s *Service) Export(ctx context.Context, nodeID int64, name string) (io.ReadCloser, error) {
	if s.gateway == nil {
		return nil, fmt.Errorf("volume export unavailable: gateway not wired")
	}
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return nil, err
	}
	rc, err := s.gateway.VolumeExport(ctx, nodeID, name)
	if err != nil {
		return nil, fmt.Errorf("volume export: %w", err)
	}
	return rc, nil
}

// CreateOpts is the create form payload.
type CreateOpts struct {
	NodeID  int64          `json:"node_id"`
	Name    string         `json:"name"`
	Driver  string         `json:"driver"` // local | nfs
	Options map[string]any `json:"options,omitempty"`
}

// Create creates a volume; nfs is local driver + opts{type:nfs,...} per design ﾧ2.4.
func (s *Service) Create(ctx context.Context, opts CreateOpts) error {
	if err := s.assertNodeEnv(ctx, opts.NodeID); err != nil {
		return err
	}
	if opts.Name == "" {
		return errors.New("volume name is required")
	}
	driver := opts.Driver
	options := opts.Options
	if driver == "nfs" {
		driver = "local"
		if options == nil {
			options = map[string]any{}
		}
		if _, ok := options["type"]; !ok {
			options["type"] = "nfs"
		}
		if _, ok := options["device"]; !ok {
			return errors.New("nfs volume requires a device option")
		}
	}
	if driver == "" {
		driver = "local"
	}
	if driver != "local" && driver != "nfs" {
		return fmt.Errorf("unsupported driver %q (whitelist: local, nfs)", driver)
	}
	return s.gateway.VolumeCreate(ctx, opts.NodeID, opts.Name, driver, options)
}

// Delete removes a volume; refuses when mounted (double confirmation is client-side).
func (s *Service) Delete(ctx context.Context, nodeID int64, name string) error {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	mounted, err := s.gateway.VolumeMountedBy(ctx, nodeID, name)
	if err != nil {
		return fmt.Errorf("check mounts: %w", err)
	}
	if len(mounted) > 0 {
		return fmt.Errorf("%w: mounted by %d container(s) (%s)", ErrVolumeInUse, len(mounted), joinNames(mounted))
	}
	return s.gateway.VolumeRemove(ctx, nodeID, name)
}

// ErrVolumeInUse is surfaced (409-ish) when a volume is mounted.
var ErrVolumeInUse = errors.New("volume in use")

func joinNames(mounts []MountUsage) string {
	names := make([]string, 0, len(mounts))
	for _, m := range mounts {
		names = append(names, m.Name)
	}
	return strings.Join(names, ", ")
}
