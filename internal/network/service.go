package network

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/cliffdev/dockops/internal/rbac"
)

// NetworkRow is an API-facing network summary.
type NetworkRow struct {
	Name       string `json:"name"`
	ID         string `json:"id,omitempty"`
	Driver     string `json:"driver"`
	Scope      string `json:"scope"`
	NodeID     int64  `json:"node_id"`
	Node       string `json:"node"`
	Env        string `json:"env"`
	Subnet     string `json:"subnet"`
	Gateway    string `json:"gateway,omitempty"`
	Internal   bool   `json:"internal,omitempty"`
	Containers int    `json:"containers,omitempty"`
	CreatedAt  string `json:"created_at,omitempty"`
}

// Detail is GET /networks/{name} payload.
type Detail struct {
	Name       string         `json:"name"`
	Driver     string         `json:"driver"`
	Options    map[string]any `json:"options"`
	IPAM       IPAMConfig     `json:"ipam"`
	Containers []ContainerRef `json:"containers"`
}

// ContainerRef is one attached container.
type ContainerRef struct {
	Name    string   `json:"name"`
	IPv4    string   `json:"ipv4"`
	Aliases []string `json:"aliases"`
}

// IPAMConfig is subnet/gateway config from inspect.
type IPAMConfig struct {
	Subnet  string `json:"subnet"`
	Gateway string `json:"gateway"`
}

// Gateway is the subset of dockershim the network service needs.
type Gateway interface {
	NodeName(ctx context.Context, nodeID int64) string
	NodeEnv(ctx context.Context, nodeID int64) string
	NetworkList(ctx context.Context, nodeID int64) ([]RawNetwork, error)
	NetworkCreate(ctx context.Context, nodeID int64, name string, driver string, opts map[string]any) error
	NetworkDetail(ctx context.Context, nodeID int64, name string) (RawNetworkDetail, error)
	NetworkRemove(ctx context.Context, nodeID int64, name string) error
	NetworkAttached(ctx context.Context, nodeID int64, name string) ([]ContainerRef, error)
}

// RawNetwork is the SDK network entry (decoupled for tests).
type RawNetwork struct {
	ID         string
	Name       string
	Driver     string
	Scope      string
	Subnet     string
	Gateway    string
	Internal   bool
	Containers int
	CreatedAt  string
}

// RawNetworkDetail is the SDK detail with attached containers.
type RawNetworkDetail struct {
	Name       string
	Driver     string
	Options    map[string]any
	IPAM       IPAMConfig
	Containers []ContainerRef
}

// Service is the network domain service.
type Service struct {
	gateway Gateway
	nodes   func() []int64
}

// NewService wires deps.
func NewService(gateway Gateway, nodes func() []int64) *Service {
	return &Service{gateway: gateway, nodes: nodes}
}

// AllowedDrivers is the architecture-adjudicated whitelist (no overlay).
var AllowedDrivers = []string{"bridge", "macvlan", "ipvlan"}

// List fans out to all visible nodes.
func (s *Service) List(ctx context.Context) ([]NetworkRow, error) {
	if s.nodes == nil {
		return []NetworkRow{}, nil
	}
	type res struct {
		id   int64
		rows []RawNetwork
		err  error
	}
	ch := make(chan res, 16)
	var wg sync.WaitGroup
	for _, id := range s.nodes() {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			rows, err := s.gateway.NetworkList(ctx, id)
			ch <- res{id: id, rows: rows, err: err}
		}(id)
	}
	wg.Wait()
	close(ch)

	out := make([]NetworkRow, 0)
	for r := range ch {
		if r.err != nil {
			continue // single node failure must not break the list
		}
		for _, n := range r.rows {
			env := s.gateway.NodeEnv(ctx, r.id)
			if !rbac.EnvAllowed(rbac.EnvScope(ctx), env) {
				continue
			}
			out = append(out, NetworkRow{
				Name:    n.Name,
				ID:      n.ID,
				Gateway: n.Gateway, Internal: n.Internal, Containers: n.Containers,
				Driver: n.Driver,
				Scope:  n.Scope,
				NodeID: r.id,
				Node:   s.gateway.NodeName(ctx, r.id),
				Env:    env,
				Subnet: n.Subnet,

				CreatedAt: n.CreatedAt,
			})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Detail returns network detail incl. attached containers.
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
	raw, err := s.gateway.NetworkDetail(ctx, nodeID, name)
	if err != nil {
		return nil, fmt.Errorf("network detail: %w", err)
	}
	return &Detail{
		Name:       raw.Name,
		Driver:     raw.Driver,
		Options:    raw.Options,
		IPAM:       raw.IPAM,
		Containers: raw.Containers,
	}, nil
}

// CreateOpts is the create form payload.
type CreateOpts struct {
	NodeID   int64  `json:"node_id"`
	Name     string `json:"name"`
	Driver   string `json:"driver"`
	Subnet   string `json:"subnet"` // CIDR
	Gateway  string `json:"gateway"`
	DNS      bool   `json:"dns"`      // embedded DNS switch
	Internal bool   `json:"internal"` // internal network switch
}

// Create validates the driver whitelist (overlay excluded per architecture ﾧ7.1)
// then creates the network.
func (s *Service) Create(ctx context.Context, opts CreateOpts) error {
	if err := s.assertNodeEnv(ctx, opts.NodeID); err != nil {
		return err
	}
	if opts.Name == "" {
		return errors.New("network name is required")
	}
	if !containsDriver(AllowedDrivers, opts.Driver) {
		return fmt.Errorf("unsupported driver %q (whitelist: %s)", opts.Driver, strings.Join(AllowedDrivers, "/"))
	}
	submit := map[string]any{"driver": opts.Driver, "options": map[string]any{}}
	if opts.Subnet != "" {
		submit["ipam"] = map[string]any{"config": []any{map[string]any{
			"subnet": opts.Subnet, "gateway": defaultStr(opts.Gateway, ""),
		}}}
	}
	if opts.DNS {
		submit["options"].(map[string]any)["dns"] = "true"
	}
	if opts.Internal {
		submit["internal"] = true
	}
	// H6: hand the gateway the complete create body (ipam/internal/options).
	// Passing only submit["options"] silently dropped subnet/gateway/internal.
	return s.gateway.NetworkCreate(ctx, opts.NodeID, opts.Name, opts.Driver, submit)
}

// Delete refuses when containers are attached.
func (s *Service) Delete(ctx context.Context, nodeID int64, name string) error {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	attached, err := s.gateway.NetworkAttached(ctx, nodeID, name)
	if err != nil {
		return fmt.Errorf("check attached: %w", err)
	}
	if len(attached) > 0 {
		return fmt.Errorf("%w: %d container(s) attached (%s)", ErrNetworkInUse, len(attached), joinContainerNames(attached))
	}
	return s.gateway.NetworkRemove(ctx, nodeID, name)
}

// ErrNetworkInUse is surfaced when containers are attached.
var ErrNetworkInUse = errors.New("network in use")

func containsDriver(allowed []string, d string) bool {
	for _, a := range allowed {
		if a == d {
			return true
		}
	}
	return false
}

func joinContainerNames(cs []ContainerRef) string {
	names := make([]string, 0, len(cs))
	for _, c := range cs {
		names = append(names, c.Name)
	}
	return strings.Join(names, ", ")
}

func defaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
