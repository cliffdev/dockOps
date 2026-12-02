package server

import (
	"context"
	"fmt"

	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/image"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/stats"
	"github.com/cliffdev/dockops/internal/volume"
)

// newCountsCollector builds the counters written by the stats snapshot loop.
// It reuses the same domain lists the dashboard page loads, so a snapshot can
// never disagree with what the user saw (both go through the node gateways).
// Any list error aborts the sample: recording a partial/zero count would make
// "较昨日" lie.
func newCountsCollector(
	nodeSvc *node.Service,
	containerSvc *container.Service,
	imageSvc *image.Service,
	volumeSvc *volume.Service,
	networkSvc *nw.Service,
) stats.Collector {
	return func(ctx context.Context) (stats.Counts, error) {
		var c stats.Counts

		nodes, err := nodeSvc.List(ctx, "", "")
		if err != nil {
			return c, fmt.Errorf("count nodes: %w", err)
		}
		c.NodesTotal = len(nodes)
		for _, n := range nodes {
			if n.Status == "online" {
				c.NodesOnline++
			}
		}

		// Running/Stopped 由服务端按全量统计（不受分页影响），per_page=1 只
		// 是为了不搬运数据。
		containers, err := containerSvc.List(ctx, container.ListFilter{Page: 1, PerPage: 1})
		if err != nil {
			return c, fmt.Errorf("count containers: %w", err)
		}
		c.ContainersRunning = containers.Running
		c.ContainersStopped = containers.Stopped

		images, err := imageSvc.List(ctx)
		if err != nil {
			return c, fmt.Errorf("count images: %w", err)
		}
		c.Images = len(images)

		volumes, err := volumeSvc.List(ctx)
		if err != nil {
			return c, fmt.Errorf("count volumes: %w", err)
		}
		c.Volumes = len(volumes)

		networks, err := networkSvc.List(ctx)
		if err != nil {
			return c, fmt.Errorf("count networks: %w", err)
		}
		c.Networks = len(networks)

		return c, nil
	}
}
