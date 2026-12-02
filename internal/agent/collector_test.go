package agent

import (
	"os"
	"testing"
	"time"
)

// ─── parseCPUStat ─────────────────────────────────────────────

func TestParseCPUStat(t *testing.T) {
	const stat = `cpu  225 25 355 7601234 2345 0 12 3 0 0
cpu0 100 10 100 1000000 0 0 0 0 0 0
intr 123456
ctxt 7890123
btime 1700000000
`
	s := parseCPUStat(stat)
	if s.user != 225 {
		t.Errorf("user = %d, want 225", s.user)
	}
	if s.system != 355 {
		t.Errorf("system = %d, want 355", s.system)
	}
	if s.idle != 7601234 {
		t.Errorf("idle = %d, want 7601234", s.idle)
	}
	if s.total != 7601234+225+25+355+2345+0+12+3 {
		t.Errorf("total = %d, want sum", s.total)
	}
}

func TestParseCPUStatNoLine(t *testing.T) {
	const stat = `intr 123
ctxt 789
`
	s := parseCPUStat(stat)
	if s.total != 0 {
		t.Errorf("missing cpu line should yield zero sample, got %+v", s)
	}
}

// ─── cpuPercent ───────────────────────────────────────────────

func TestCPUPercent(t *testing.T) {
	prev := CpuSample{user: 100, system: 200, idle: 900, total: 1200}
	cur := CpuSample{user: 150, system: 250, idle: 900, total: 1300}
	// delta total=100, delta busy=100 → 100%
	pct := cpuPercent(prev, cur, 5*time.Second)
	if pct != 100 {
		t.Errorf("100%% busy → got %.1f", pct)
	}

	// 20% busy: deltaBusy=100, deltaTotal=500
	prev2 := CpuSample{user: 100, system: 100, idle: 1800, total: 2000}
	cur2 := CpuSample{user: 150, system: 150, idle: 2200, total: 2500}
	pct2 := cpuPercent(prev2, cur2, 5*time.Second)
	if pct2 != 20 {
		t.Errorf("20%% expected, got %.1f", pct2)
	}
}

func TestCPUPercentFirstCall(t *testing.T) {
	// zero prev → 0
	cur := CpuSample{total: 1000, idle: 900}
	pct := cpuPercent(CpuSample{}, cur, 5*time.Second)
	if pct != 0 {
		t.Errorf("first call should return 0, got %.1f", pct)
	}
}

func TestCPUPercentOverflow(t *testing.T) {
	// deltaBusy (100) > deltaTotal (50) → clamp to 100
	prev := CpuSample{user: 50, system: 0, idle: 50, total: 100}
	cur := CpuSample{user: 150, system: 0, idle: 0, total: 150}
	pct := cpuPercent(prev, cur, 5*time.Second)
	if pct != 100 {
		t.Errorf("overflow should clamp to 100, got %.1f", pct)
	}
}

// ─── readDiskUsage (df parsing) ───────────────────────────────

func TestReadDiskUsage(t *testing.T) {
	// real df call — just verify it returns non-zero on a real system
	total, used := readDiskUsage()
	if total == 0 {
		t.Skip("df returned 0 — likely running on a system without df")
	}
	if used > total {
		t.Errorf("used (%d) > total (%d)", used, total)
	}
	if used == 0 {
		t.Error("used should be > 0 on a non-empty root fs")
	}
}

// ─── Collect end-to-end (real /proc if available) ─────────────

func TestCollectRealProc(t *testing.T) {
	// Skip on non-Linux (no /proc)
	if _, err := os.Stat("/proc/meminfo"); err != nil {
		t.Skip("no /proc/meminfo — skipping real-collect test (non-Linux)")
	}

	// First call: prev=nil → CPU=0
	snap1, prev1, err := Collect(nil)
	if err != nil {
		t.Fatalf("Collect() error: %v", err)
	}
	if snap1.Version != AgentVersion {
		t.Errorf("version = %q, want %q", snap1.Version, AgentVersion)
	}
	if snap1.MemTotal == 0 {
		t.Error("MemTotal should be > 0 on a real system")
	}
	if snap1.MemAvail == 0 {
		t.Error("MemAvail should be > 0")
	}
	if snap1.CPU != 0 {
		t.Errorf("first call CPU should be 0, got %.1f", snap1.CPU)
	}

	// Second call: prev set → CPU non-zero or 0 (if system idle)
	snap2, _, err := Collect(&prev1)
	if err != nil {
		t.Fatal(err)
	}
	if snap2.CPU < 0 || snap2.CPU > 100 {
		t.Errorf("CPU out of range: %.1f", snap2.CPU)
	}
	if snap2.MemTotal != snap1.MemTotal {
		t.Errorf("MemTotal changed between calls: %d → %d", snap1.MemTotal, snap2.MemTotal)
	}
	if snap2.Timestamp <= snap1.Timestamp {
		t.Error("timestamp should advance")
	}
}
