package agent

import (
	"encoding/json"
	"reflect"
	"testing"
)

// ─── parseMemLine ────────────────────────────────────────────

func TestParseMemLine(t *testing.T) {
	const meminfo = `MemTotal:       16384244 kB
MemFree:         8123456 kB
MemAvailable:    9876543 kB
Buffers:          512345 kB
`
	if got := parseMemLine(meminfo, "MemTotal"); got != 16384244*1024 {
		t.Errorf("MemTotal = %d, want %d", got, 16384244*1024)
	}
	if got := parseMemLine(meminfo, "MemAvailable"); got != 9876543*1024 {
		t.Errorf("MemAvailable = %d, want %d", got, 9876543*1024)
	}
	if got := parseMemLine(meminfo, "MemFree"); got != 8123456*1024 {
		t.Errorf("MemFree = %d, want %d", got, 8123456*1024)
	}
	// missing key returns 0
	if got := parseMemLine(meminfo, "Cached"); got != 0 {
		t.Errorf("missing key should be 0, got %d", got)
	}
}

// ─── parseDiskstats ───────────────────────────────────────────

func TestParseDiskstats(t *testing.T) {
	const ds = `   8       0 sda 12345 678 9012345 67890 23456 789 12345678 56789 0 12345 45678
   8       1 sda1 100 200 300 400 500 600 700 800 900 1000
   0       2 loop0 1 2 3 4 5 6 7 8 9 10
 259       0 nvme0n1 999 888 777666 555 444 333 222111 000 111 222
`
	r, w := parseDiskstats(ds)
	if r != 9012345*512 {
		t.Errorf("read bytes = %d, want %d", r, 9012345*512)
	}
	if w != 12345678*512 {
		t.Errorf("write bytes = %d, want %d", w, 12345678*512)
	}
}

func TestParseDiskstatsEmpty(t *testing.T) {
	r, w := parseDiskstats("")
	if r != 0 || w != 0 {
		t.Errorf("empty input should yield 0, got %d/%d", r, w)
	}
}

// ─── parseNetDev ──────────────────────────────────────────────

func TestParseNetDev(t *testing.T) {
	const nd = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier colls
    lo: 1000000 5000 0 0 0 0 0 0         1000000 5000 0 0 0 0 0 0
  eth0: 123456789 1000000 0 0 0 0 0 0   98765432 500000 0 0 0 0 0 0
  eth1: 11111111 200000 0 0 0 0 0 0     22222222 100000 0 0 0 0 0 0
`
	rx, tx := parseNetDev(nd)
	// lo excluded; eth0+eth1
	if rx != 123456789+11111111 {
		t.Errorf("rx = %d, want %d", rx, 123456789+11111111)
	}
	if tx != 98765432+22222222 {
		t.Errorf("tx = %d, want %d", tx, 98765432+22222222)
	}
}

func TestParseNetDevLoopbackOnly(t *testing.T) {
	const nd = `Inter-|   Receive
    lo: 100 0 0 0 0 0 0 0           200 0 0 0 0 0 0 0
`
	rx, tx := parseNetDev(nd)
	if rx != 0 || tx != 0 {
		t.Errorf("loopback only should yield 0, got %d/%d", rx, tx)
	}
}

// Virtual interfaces double-count container traffic: bytes forwarded to a
// container leave through the physical NIC *and* through veth/docker0/br-*.
// Counting them inflates host network throughput several times over.
func TestParseNetDevExcludesVirtualInterfaces(t *testing.T) {
	const nd = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier colls
    lo: 1000 10 0 0 0 0 0 0       1000 10 0 0 0 0 0 0
  eth0: 5000 10 0 0 0 0 0 0       6000 10 0 0 0 0 0 0
  ens5: 700 10 0 0 0 0 0 0         800 10 0 0 0 0 0 0
veth12ab: 9000 10 0 0 0 0 0 0     9000 10 0 0 0 0 0 0
docker0: 8000 10 0 0 0 0 0 0      8000 10 0 0 0 0 0 0
br-9f8e7d: 7000 10 0 0 0 0 0 0    7000 10 0 0 0 0 0 0
virbr0: 6000 10 0 0 0 0 0 0       6000 10 0 0 0 0 0 0
 vnet3: 5000 10 0 0 0 0 0 0       5000 10 0 0 0 0 0 0
cali1234: 4000 10 0 0 0 0 0 0     4000 10 0 0 0 0 0 0
flannel.1: 3000 10 0 0 0 0 0 0    3000 10 0 0 0 0 0 0
   tun0: 2000 10 0 0 0 0 0 0       2000 10 0 0 0 0 0 0
  bond0: 100 10 0 0 0 0 0 0         200 10 0 0 0 0 0 0
`
	rx, tx := parseNetDev(nd)
	if want := uint64(5000 + 700 + 100); rx != want {
		t.Errorf("rx = %d, want %d (only physical interfaces)", rx, want)
	}
	if want := uint64(6000 + 800 + 200); tx != want {
		t.Errorf("tx = %d, want %d (only physical interfaces)", tx, want)
	}
}

// ─── Snapshot validate + marshal round-trip ─────────────────

func TestSnapshotValidate(t *testing.T) {
	cases := []struct {
		name    string
		snap    MetricsSnapshot
		wantErr bool
	}{
		{"valid", MetricsSnapshot{Version: "1.0.0", CPU: 42, MemTotal: 8 << 30}, false},
		{"missing version", MetricsSnapshot{CPU: 42, MemTotal: 8 << 30}, true},
		{"cpu high", MetricsSnapshot{Version: "1.0.0", CPU: 150, MemTotal: 8 << 30}, true},
		{"cpu negative", MetricsSnapshot{Version: "1.0.0", CPU: -1, MemTotal: 8 << 30}, true},
		{"mem zero", MetricsSnapshot{Version: "1.0.0", CPU: 42, MemTotal: 0}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.snap.Validate()
			if (err != nil) != tc.wantErr {
				t.Errorf("Validate() err = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

func TestSnapshotMarshalRoundTrip(t *testing.T) {
	snap := MetricsSnapshot{
		Version: "1.0.0", CPU: 42.5,
		MemTotal: 17179869184, MemUsed: 8589934592, MemAvail: 8589934592,
		DiskTotal: 500000000000, DiskUsed: 250000000000,
		DiskRead: 1048576, DiskWrite: 524288, NetRX: 2097152, NetTX: 1048576,
		Timestamp: 1700000000000,
	}
	b, err := snap.Marshal()
	if err != nil {
		t.Fatalf("Marshal() error: %v", err)
	}
	var back MetricsSnapshot
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("Unmarshal() error: %v", err)
	}
	if !reflect.DeepEqual(back, snap) {
		t.Errorf("round-trip mismatch:\n got %+v\nwant %+v", back, snap)
	}
}
