package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
)

// MetricsSnapshot is the JSON payload sent by the agent to the platform
// on every heartbeat (15s). This is the contract both sides agree on —
// changing a field is a breaking-change event requiring version negotiation.
type MetricsSnapshot struct {
	Version   string  `json:"version"`    // agent semver, e.g. "1.0.0"
	CPU       float64 `json:"cpu"`        // percent 0-100
	MemTotal  uint64  `json:"mem_total"`  // bytes
	MemUsed   uint64  `json:"mem_used"`   // bytes
	MemAvail  uint64  `json:"mem_avail"`  // bytes (MemAvailable)
	DiskTotal uint64  `json:"disk_total"` // bytes (root fs)
	DiskUsed  uint64  `json:"disk_used"`  // bytes
	DiskRead  uint64  `json:"disk_read"`  // bytes since boot (cumulative; platform derives rate)
	DiskWrite uint64  `json:"disk_write"` // bytes since boot
	NetRX     uint64  `json:"net_rx"`     // bytes since boot (cumulative; platform derives rate)
	NetTX     uint64  `json:"net_tx"`     // bytes since boot
	// HostIPs lists the host's routable IPv4 addresses, one per NIC. Older
	// agents omit the field; the platform then falls back to the connection's
	// source address. Empty/omitted is always safe.
	HostIPs   []string `json:"host_ips,omitempty"`
	Timestamp int64    `json:"timestamp"` // unix ms
}

// ErrFileRead is returned when a /proc file cannot be read.
var ErrFileRead = errors.New("agent: cannot read proc file")

// readProc reads a file under /proc/ and returns trimmed content.
func readProc(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", errors.Join(ErrFileRead, err)
	}
	return strings.TrimSpace(string(b)), nil
}

// parseMemLine reads MemTotal/MemAvailable from /proc/meminfo.
func parseMemLine(content, key string) uint64 {
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, key+":") {
			continue
		}
		var val uint64
		if _, err := fmt.Sscanf(line[len(key)+1:], "%d", &val); err != nil {
			continue
		}
		return val * 1024 // meminfo values are in kB
	}
	return 0
}

// parseDiskstats reads /proc/diskstats for the first major block device
// (sda/vda/nvme0n1...). Fields: ... sectors read = fields[5], sectors written
// = fields[11]. Each sector is 512 bytes.
func parseDiskstats(content string) (readBytes, writeBytes uint64) {
	const SECTOR = 512
	for _, line := range strings.Split(content, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 14 {
			continue
		}
		dev := fields[2]
		// Accept sda/vda/nvme0n1/xvda style device names
		if len(dev) < 3 {
			continue
		}
		if !strings.HasPrefix(dev, "s") && !strings.HasPrefix(dev, "v") &&
			!strings.HasPrefix(dev, "n") && !strings.HasPrefix(dev, "x") {
			continue
		}
		if !isMajorBlockDev(dev) {
			continue
		}
		readBytes = parseUintSafe(fields[5]) * SECTOR
		writeBytes = parseUintSafe(fields[9]) * SECTOR
		return
	}
	return
}

func isMajorBlockDev(dev string) bool {
	// Major block devices: sda, vda, xvda, nvme0n1 — NOT partitions (sda1, sda2)
	if strings.HasPrefix(dev, "nvme") {
		// nvme0n1, nvme1n1 — ends in digit, preceded by 'n'
		if len(dev) < 7 {
			return false
		}
		return dev[len(dev)-2] == 'n' && dev[len(dev)-1] >= '0' && dev[len(dev)-1] <= '9'
	}
	// sda, vda, xvda — prefix s/v/x + single letter
	if (dev[0] == 's' || dev[0] == 'v' || dev[0] == 'x') && len(dev) == 3 {
		// exclude partitions: sda1 has length 4
		return true
	}
	return false
}

func parseUintSafe(s string) uint64 {
	var v uint64
	_, _ = fmt.Sscanf(s, "%d", &v)
	return v
}

// virtualIfacePrefixes lists interface names that must not be counted as host
// NIC traffic. Container/KVM/overlay traffic leaves through the physical NIC
// *and* through one of these virtual devices, so counting both doubles the
// reported throughput (lo is handled separately).
var virtualIfacePrefixes = []string{
	"veth", "docker", "br-", "virbr", "vnet", "tap", "tun",
	"cali", "flannel", "cni", "weave", "podman", "ifb", "dummy",
}

func isVirtualInterface(name string) bool {
	for _, p := range virtualIfacePrefixes {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

// parseNetDev reads /proc/net/dev for total RX/TX bytes across physical
// interfaces. Second call within an interval yields delta/s.
func parseNetDev(content string) (rx, tx uint64) {
	lines := strings.Split(content, "\n")
	for i, line := range lines {
		if i == 0 || !strings.Contains(line, ":") {
			continue
		}
		parts := strings.SplitN(line, ":", 2)
		if len(parts) < 2 {
			continue
		}
		dev := strings.TrimSpace(parts[0])
		if dev == "lo" || isVirtualInterface(dev) {
			continue
		}
		fields := strings.Fields(parts[1])
		if len(fields) < 10 {
			continue
		}
		rx += parseUintSafe(fields[0])
		tx += parseUintSafe(fields[8])
	}
	return
}

// Validate checks the snapshot is well-formed before sending.
func (m *MetricsSnapshot) Validate() error {
	if m.Version == "" {
		return errors.New("version required")
	}
	if m.CPU < 0 || m.CPU > 100 {
		return errors.New("cpu out of range")
	}
	if m.MemTotal == 0 {
		return errors.New("mem_total required")
	}
	return nil
}

// Marshal returns the JSON bytes for the HTTP body.
func (m *MetricsSnapshot) Marshal() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(m)
}
