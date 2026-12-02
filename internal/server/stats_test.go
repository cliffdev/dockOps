package server

import (
	"testing"
)

// H2: Docker /containers/{id}/stats nests the numbers under cpu_stats,
// precpu_stats, memory_stats and networks. The old loop read top-level
// cpu_percent/usage/limit/rx/tx, which never exist → every value was 0.
func TestParseContainerUsage(t *testing.T) {
	cases := []struct {
		name  string
		stats map[string]any
		cpu   float64
		mem   uint64
		limit uint64
		rx    uint64
		tx    uint64
	}{
		{
			name: "full docker stats structure",
			stats: map[string]any{
				"cpu_stats": map[string]any{
					"cpu_usage":        map[string]any{"total_usage": float64(200)},
					"system_cpu_usage": float64(2000),
					"online_cpus":      float64(2),
				},
				"precpu_stats": map[string]any{
					"cpu_usage":        map[string]any{"total_usage": float64(100)},
					"system_cpu_usage": float64(1000),
				},
				"memory_stats": map[string]any{
					"usage": float64(300),
					"limit": float64(1000),
				},
				"networks": map[string]any{
					"eth0": map[string]any{"rx_bytes": float64(100), "tx_bytes": float64(200)},
					"eth1": map[string]any{"rx_bytes": float64(10), "tx_bytes": float64(20)},
				},
			},
			cpu:   20, // (200-100)/(2000-1000) * 2 cpus * 100
			mem:   300,
			limit: 1000,
			rx:    110,
			tx:    220,
		},
		{
			name: "online_cpus fallback to per-cpu array",
			stats: map[string]any{
				"cpu_stats": map[string]any{
					"cpu_usage": map[string]any{
						"total_usage":  float64(50),
						"percpu_usage": []any{float64(1), float64(2), float64(3), float64(4)},
					},
					"system_cpu_usage": float64(100),
				},
				"precpu_stats": map[string]any{
					"cpu_usage":        map[string]any{"total_usage": float64(0)},
					"system_cpu_usage": float64(0),
				},
			},
			cpu: 200, // 50/100 * 4 cpus * 100
		},
		{
			name:  "empty stats never panic",
			stats: map[string]any{},
		},
		{
			name: "missing system delta yields zero cpu",
			stats: map[string]any{
				"cpu_stats":    map[string]any{"cpu_usage": map[string]any{"total_usage": float64(42)}},
				"precpu_stats": map[string]any{"cpu_usage": map[string]any{"total_usage": float64(1)}},
			},
		},
	}

	for _, c := range cases {
		got := parseContainerUsage(c.stats)
		if got.CPU != c.cpu {
			t.Errorf("%s: CPU = %v, want %v", c.name, got.CPU, c.cpu)
		}
		if got.MemUsage != c.mem || got.MemLimit != c.limit {
			t.Errorf("%s: mem = %d/%d, want %d/%d", c.name, got.MemUsage, got.MemLimit, c.mem, c.limit)
		}
		if got.NetRX != c.rx || got.NetTX != c.tx {
			t.Errorf("%s: net = %d/%d, want %d/%d", c.name, got.NetRX, got.NetTX, c.rx, c.tx)
		}
	}
}
