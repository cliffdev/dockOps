package server

// H2: Docker stats parsing. The engine returns nested structures:
//
//	cpu_stats.cpu_usage.total_usage / cpu_stats.system_cpu_usage
//	precpu_stats.* (previous sample, for the delta)
//	memory_stats.usage / memory_stats.limit
//	networks.<if>.rx_bytes / .tx_bytes
//
// Reading top-level cpu_percent/usage/limit/rx/tx (the old code) always
// produced zeros.
type containerUsage struct {
	CPU      float64
	MemUsage uint64
	MemLimit uint64
	NetRX    uint64
	NetTX    uint64
}

func parseContainerUsage(stats map[string]any) containerUsage {
	var u containerUsage
	if stats == nil {
		return u
	}

	cpuStats := object(stats["cpu_stats"])
	preCPU := object(stats["precpu_stats"])
	cpuUsage := object(cpuStats["cpu_usage"])
	preUsage := object(preCPU["cpu_usage"])

	cpuDelta := num(cpuUsage["total_usage"]) - num(preUsage["total_usage"])
	sysDelta := num(cpuStats["system_cpu_usage"]) - num(preCPU["system_cpu_usage"])
	cpus := num(cpuStats["online_cpus"])
	if cpus <= 0 {
		if perCPU, ok := cpuUsage["percpu_usage"].([]any); ok && len(perCPU) > 0 {
			cpus = float64(len(perCPU))
		}
	}
	if cpus <= 0 {
		cpus = 1
	}
	if sysDelta > 0 && cpuDelta > 0 {
		u.CPU = cpuDelta / sysDelta * cpus * 100
	}

	mem := object(stats["memory_stats"])
	u.MemUsage = uint64(num(mem["usage"]))
	u.MemLimit = uint64(num(mem["limit"]))

	for _, iface := range object(stats["networks"]) {
		n := object(iface)
		u.NetRX += uint64(num(n["rx_bytes"]))
		u.NetTX += uint64(num(n["tx_bytes"]))
	}
	return u
}

// object returns v as a JSON object, or nil.
func object(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// num converts a JSON number (float64), integer or uint64 to float64.
func num(v any) float64 {
	switch n := v.(type) {
	case float64:
		return n
	case float32:
		return float64(n)
	case int:
		return float64(n)
	case int64:
		return float64(n)
	case uint64:
		return float64(n)
	}
	return 0
}
