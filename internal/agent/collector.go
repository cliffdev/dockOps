package agent

import (
	"fmt"
	"net"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"
)

// CpuSample is a raw /proc/stat snapshot used for delta computation.
type CpuSample struct {
	user    uint64
	nice    uint64
	system  uint64
	idle    uint64
	iowait  uint64
	irq     uint64
	softirq uint64
	steal   uint64
	total   uint64
}

// parseCPUStat reads /proc/stat and extracts the aggregate CPU line ("cpu ...").
func parseCPUStat(content string) CpuSample {
	var s CpuSample
	for _, line := range strings.Split(content, "\n") {
		if !strings.HasPrefix(line, "cpu ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 8 {
			return s
		}
		s.user = parseUintSafe(fields[1])
		s.nice = parseUintSafe(fields[2])
		s.system = parseUintSafe(fields[3])
		s.idle = parseUintSafe(fields[4])
		s.iowait = parseUintSafe(fields[5])
		s.irq = parseUintSafe(fields[6])
		s.softirq = parseUintSafe(fields[7])
		if len(fields) > 8 {
			s.steal = parseUintSafe(fields[8])
		}
		s.total = s.user + s.nice + s.system + s.idle + s.iowait + s.irq + s.softirq + s.steal
		break
	}
	return s
}

// cpuPercent computes CPU usage between two samples separated by interval.
// Returns 0-100. First call (prev==zero) returns 0 until the second tick.
// The interval parameter is documented for API clarity but the CPU%
// calculation relies on counter deltas, not wall-clock time.
func cpuPercent(prev, cur CpuSample, interval time.Duration) float64 {
	if prev.total == 0 || cur.total == 0 {
		return 0
	}
	var prevBusy, curBusy uint64
	prevBusy = prev.user + prev.nice + prev.system + prev.irq + prev.softirq + prev.steal
	curBusy = cur.user + cur.nice + cur.system + cur.irq + cur.softirq + cur.steal
	deltaTotal := float64(cur.total - prev.total)
	if deltaTotal <= 0 {
		return 0
	}
	deltaBusy := float64(curBusy - prevBusy)
	if deltaBusy < 0 {
		return 0
	}
	if deltaBusy > deltaTotal {
		return 100
	}
	pct := deltaBusy / deltaTotal * 100
	// keep 1 decimal precision
	return float64(int(pct*10)) / 10
}

// readDiskUsage runs `df / --output=size,used` to get root-fs totals.
// Returns (total, used) in bytes.
func readDiskUsage() (total, used uint64) {
	out, err := exec.Command("df", "/", "--output=size,used").Output()
	if err != nil {
		// fallback: parse `df /`
		out, err = exec.Command("df", "/").Output()
		if err != nil {
			return 0, 0
		}
		// df -k style: 3rd line has "  Size  Used Avail Use% Mounted on"
		lines := strings.Split(strings.TrimSpace(string(out)), "\n")
		if len(lines) < 2 {
			return 0, 0
		}
		fields := strings.Fields(lines[len(lines)-1])
		// df (non-blocks): Filesystem 1K-blocks Used Available Use% Mounted on
		// fields: [fs, size, used, avail, use%, mount]
		if len(fields) >= 4 {
			total = parseUintSafe(fields[1]) * 1024
			used = parseUintSafe(fields[2]) * 1024
		}
		return
	}
	// df --output style: header line then one data line
	// "1K-blocks    Used"
	// "  50000000 25000000"
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) < 2 {
		return 0, 0
	}
	fields := strings.Fields(lines[len(lines)-1])
	if len(fields) < 2 {
		return 0, 0
	}
	total = parseUintSafe(fields[0]) * 1024
	used = parseUintSafe(fields[1]) * 1024
	return
}

// Collect reads /proc for CPU, memory, disk IO, network + df for disk capacity.
// prev is the previous sample (nil on first call → CPU=0).
func Collect(prev *CpuSample) (*MetricsSnapshot, CpuSample, error) {
	snap := &MetricsSnapshot{Version: AgentVersion}

	// CPU
	curStat, err := readProc("/proc/stat")
	if err != nil {
		return nil, CpuSample{}, fmt.Errorf("read /proc/stat: %w", err)
	}
	cur := parseCPUStat(curStat)
	if prev != nil {
		snap.CPU = cpuPercent(*prev, cur, 5*time.Second)
	}
	prevOut := cur

	// Memory
	memInfo, err := readProc("/proc/meminfo")
	if err != nil {
		return nil, prevOut, fmt.Errorf("read /proc/meminfo: %w", err)
	}
	snap.MemTotal = parseMemLine(memInfo, "MemTotal")
	snap.MemAvail = parseMemLine(memInfo, "MemAvailable")
	if snap.MemTotal > 0 {
		snap.MemUsed = snap.MemTotal - snap.MemAvail
	}

	// Disk capacity (root fs)
	snap.DiskTotal, snap.DiskUsed = readDiskUsage()

	// Disk IO (bytes since boot — caller computes delta)
	ds, err := readProc("/proc/diskstats")
	if err != nil {
		return nil, prevOut, fmt.Errorf("read /proc/diskstats: %w", err)
	}
	snap.DiskRead, snap.DiskWrite = parseDiskstats(ds)

	// Network
	nd, err := readProc("/proc/net/dev")
	if err != nil {
		return nil, prevOut, fmt.Errorf("read /proc/net/dev: %w", err)
	}
	snap.NetRX, snap.NetTX = parseNetDev(nd)

	// 宿主机网卡地址（节点管理「主机 IP」展示；多网卡逐条上报）。
	// 注意：/proc/net/dev 与网卡枚举都受网络命名空间限制，agent 需以
	// host 网络模式运行才能看到宿主机的网卡与流量（见接入命令）。
	snap.HostIPs = collectHostIPs()

	snap.Timestamp = time.Now().UnixMilli()
	return snap, prevOut, nil
}

// ifaceAddr is a testable snapshot of one network interface.
type ifaceAddr struct {
	Name  string
	Flags net.Flags
	MAC   net.HardwareAddr
	Addrs []net.Addr
}

// hostIPsFrom filters interfaces down to the host's routable IPv4 addresses.
// Skipped: down/loopback NICs, virtual NICs (veth/docker/bridge/CNI…), Docker
// bridge MACs (02:42:… — 说明 agent 跑在 bridge 网络命名空间里，看到的是
// 容器地址而非宿主机地址), IPv6/link-local/unspecified addresses. Output is
// de-duplicated and sorted so the platform's stored value stays stable.
func hostIPsFrom(ifaces []ifaceAddr) []string {
	seen := make(map[string]bool)
	out := make([]string, 0, len(ifaces))
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		if ifc.Name == "lo" || isVirtualInterface(ifc.Name) {
			continue
		}
		if len(ifc.MAC) >= 2 && ifc.MAC[0] == 0x02 && ifc.MAC[1] == 0x42 {
			continue // Docker bridge veth: agent is in a container netns
		}
		for _, a := range ifc.Addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				continue
			}
			s := ip.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out
}

// collectHostIPs enumerates the interfaces visible to the agent process.
func collectHostIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	snap := make([]ifaceAddr, 0, len(ifaces))
	for _, ifc := range ifaces {
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		snap = append(snap, ifaceAddr{Name: ifc.Name, Flags: ifc.Flags, MAC: ifc.HardwareAddr, Addrs: addrs})
	}
	return hostIPsFrom(snap)
}

// AgentVersion is the agent's semver — the platform compares this on first
// frame to decide the served capability mode (currently "metrics-only";
// control traffic rides the dedicated agentmux tunnel).
const AgentVersion = "1.0.0"

// readProc exists for testability — production reads real /proc paths.
var _ = os.Getpagesize // keep os import alive for Windows compatibility
