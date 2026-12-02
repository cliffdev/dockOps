package network

import (
	"context"
	"errors"
	"testing"
)

type fakeGateway struct {
	networks map[int64][]RawNetwork
	details  map[string]RawNetworkDetail
	created  []string
	removed  []string
	attached map[string][]ContainerRef
	lastOpts map[string]any
}

func (g *fakeGateway) NodeName(ctx context.Context, nodeID int64) string { return "n" }
func (g *fakeGateway) NodeEnv(ctx context.Context, nodeID int64) string  { return "prod" }
func (g *fakeGateway) NetworkList(ctx context.Context, nodeID int64) ([]RawNetwork, error) {
	return g.networks[nodeID], nil
}
func (g *fakeGateway) NetworkCreate(ctx context.Context, nodeID int64, name, driver string, opts map[string]any) error {
	g.created = append(g.created, driver+"/"+name)
	g.lastOpts = opts
	return nil
}
func (g *fakeGateway) NetworkDetail(ctx context.Context, nodeID int64, name string) (RawNetworkDetail, error) {
	return g.details[name], nil
}
func (g *fakeGateway) NetworkRemove(ctx context.Context, nodeID int64, name string) error {
	g.removed = append(g.removed, name)
	return nil
}
func (g *fakeGateway) NetworkAttached(ctx context.Context, nodeID int64, name string) ([]ContainerRef, error) {
	return g.attached[name], nil
}

// 原型网络页展示网络 ID 与创建时间，均来自 docker GET /networks。
func TestListFillsIDAndCreatedAt(t *testing.T) {
	gw := &fakeGateway{networks: map[int64][]RawNetwork{
		1: {{ID: "a1b2c3d4e5f6", Name: "app-net", Driver: "bridge", Scope: "local", CreatedAt: "2026-11-20T10:00:00Z"}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	rows, err := svc.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}
	if rows[0].ID != "a1b2c3d4e5f6" || rows[0].CreatedAt != "2026-11-20T10:00:00Z" {
		t.Errorf("row = %+v, want id + created_at", rows[0])
	}
}

func TestListFanout(t *testing.T) {
	gw := &fakeGateway{networks: map[int64][]RawNetwork{
		1: {{Name: "bridge", Driver: "bridge", Scope: "local", Subnet: "172.17.0.0/16"}},
		2: {{Name: "dockops-net", Driver: "bridge", Scope: "local", Subnet: "172.18.0.0/16"}},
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
		if r.Name == "dockops-net" && r.Subnet == "172.18.0.0/16" {
			found = true
		}
	}
	if !found {
		t.Errorf("dockops-net row missing: %+v", rows)
	}
}

func TestCreateWhitelistAcceptsBridgeMacvlanIpvlan(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })
	for _, d := range AllowedDrivers {
		if err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "net-" + d, Driver: d}); err != nil {
			t.Errorf("driver %q should be accepted: %v", d, err)
		}
	}
}

func TestCreateRejectsOverlay(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "ov", Driver: "overlay"})
	if err == nil {
		t.Error("overlay must be rejected (architecture adjudication: no overlay on standalone host)")
	}
}

func TestCreateRejectsUnknownDriver(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{NodeID: 1, Name: "x", Driver: "weave"})
	if err == nil {
		t.Error("unknown driver must be rejected")
	}
}

func TestCreateIPAMGatewayDNSInternal(t *testing.T) {
	gw := new(fakeGateway)
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{
		NodeID: 1, Name: "app-net", Driver: "bridge",
		Subnet: "172.20.0.0/16", Gateway: "172.20.0.1", DNS: true, Internal: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gw.created) != 1 || gw.created[0] != "bridge/app-net" {
		t.Errorf("created = %v", gw.created)
	}
}

func TestDeleteRefusesWhenAttached(t *testing.T) {
	gw := &fakeGateway{attached: map[string][]ContainerRef{
		"app-net": {{Name: "web", IPv4: "172.20.0.2"}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Delete(context.Background(), 1, "app-net")
	if !errors.Is(err, ErrNetworkInUse) {
		t.Errorf("delete attached network should be ErrNetworkInUse, got %v", err)
	}
	if len(gw.removed) != 0 {
		t.Errorf("must not remove when attached: %v", gw.removed)
	}
}

func TestDeleteOK(t *testing.T) {
	svc := NewService(new(fakeGateway), func() []int64 { return []int64{1} })

	if err := svc.Delete(context.Background(), 1, "app-net"); err != nil {
		t.Fatal(err)
	}
}

func TestDetailIncludesContainers(t *testing.T) {
	gw := &fakeGateway{details: map[string]RawNetworkDetail{
		"app-net": {Name: "app-net", Driver: "bridge", IPAM: IPAMConfig{Subnet: "172.20.0.0/16", Gateway: "172.20.0.1"},
			Containers: []ContainerRef{{Name: "web", IPv4: "172.20.0.2", Aliases: []string{"w"}}}},
	}}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	d, err := svc.Detail(context.Background(), 1, "app-net")
	if err != nil {
		t.Fatal(err)
	}
	if d.IPAM.Subnet != "172.20.0.0/16" || len(d.Containers) != 1 || d.Containers[0].Aliases[0] != "w" {
		t.Errorf("detail = %+v", d)
	}
}

// H6: subnet/gateway/internal/dns must reach the gateway as a complete Docker
// network-create body. The old code passed only submit["options"], silently
// dropping IPAM and internal.
func TestCreatePassesFullNetworkSpec(t *testing.T) {
	gw := &fakeGateway{}
	svc := NewService(gw, func() []int64 { return []int64{1} })

	err := svc.Create(context.Background(), CreateOpts{
		NodeID: 1, Name: "app-net", Driver: "macvlan",
		Subnet: "10.10.0.0/24", Gateway: "10.10.0.1", DNS: true, Internal: true,
	})
	if err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	ipam, ok := gw.lastOpts["ipam"].(map[string]any)
	if !ok {
		t.Fatalf("gateway opts = %v, want top-level ipam (H6)", gw.lastOpts)
	}
	cfgs, ok := ipam["config"].([]any)
	if !ok || len(cfgs) == 0 {
		t.Fatalf("ipam config missing: %v", ipam)
	}
	cfg := cfgs[0].(map[string]any)
	if cfg["subnet"] != "10.10.0.0/24" || cfg["gateway"] != "10.10.0.1" {
		t.Errorf("ipam config = %v, want subnet/gateway", cfg)
	}
	if gw.lastOpts["internal"] != true {
		t.Errorf("internal = %v, want true", gw.lastOpts["internal"])
	}
	opts, _ := gw.lastOpts["options"].(map[string]any)
	if opts == nil || opts["dns"] != "true" {
		t.Errorf("options = %v, want dns=true", gw.lastOpts["options"])
	}
}
