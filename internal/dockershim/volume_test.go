package dockershim

import (
	"testing"

	containerapi "github.com/moby/moby/api/types/container"
)

// The volume delete pre-check must read container mount points. Bulk object
// inspect exposes them under Mounts; an earlier version looked for Binds at
// the top level (they live under HostConfig), so every volume looked unused
// and deletion was attempted (500 from Docker instead of 409/4091).
func TestContainersMountingVolume(t *testing.T) {
	items := []containerapi.Summary{
		{ID: "aaa111", Names: []string{"/web"}, Mounts: []containerapi.MountPoint{
			{Type: "volume", Name: "data", Source: "/var/lib/docker/volumes/data/_data"},
			{Type: "bind", Source: "/host/cfg", Destination: "/etc/app"},
		}},
		{ID: "bbb222", Names: []string{"/db"}, Mounts: []containerapi.MountPoint{
			{Type: "volume", Name: "other"},
		}},
		{ID: "ccc333", Mounts: []containerapi.MountPoint{
			{Type: "volume", Name: "data"},
		}},
	}
	got := containersMountingVolume("data", items)
	if len(got) != 2 || got[0].ID != "aaa111" || got[1].ID != "ccc333" {
		t.Errorf("containersMountingVolume ids = %v, want [aaa111 ccc333]", got)
	}
	if got := containersMountingVolume("unused", items); len(got) != 0 {
		t.Errorf("unused volume matched: %v", got)
	}
}
