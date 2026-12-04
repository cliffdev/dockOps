package container

import (
	"encoding/json"
	"math"
	"testing"
)

// 阶段十七 P0-3：创建向导支持 CPU/内存限额。
// 限额随草稿 payload 落库，组装进 Docker HostConfig（NanoCpus/Memory）；
// 未填写时保持原行为（不限额，字段不出现），旧草稿兼容。

func TestAssembleDockerPayloadAppliesResourceLimits(t *testing.T) {
	p := &DraftPayload{
		Name:     "web-01",
		Image:    "nginx:1.25",
		CPULimit: 1.5, // 1.5 核
		MemLimit: 512, // MiB
	}
	body := AssembleDockerPayload(p)
	hc := body["HostConfig"].(map[string]any)

	if nano, ok := hc["NanoCpus"].(int64); !ok || nano != 1_500_000_000 {
		t.Errorf("NanoCpus = %v (%T), want 1500000000", hc["NanoCpus"], hc["NanoCpus"])
	}
	if mem, ok := hc["Memory"].(int64); !ok || mem != 512*1024*1024 {
		t.Errorf("Memory = %v (%T), want %d", hc["Memory"], hc["Memory"], 512*1024*1024)
	}
}

// 未填写限额时不得出现零值限额字段——零会让 Docker 拒绝创建或语义错误。
func TestAssembleDockerPayloadOmitsZeroLimits(t *testing.T) {
	p := &DraftPayload{Name: "web-02", Image: "nginx:1.25"}
	hc := AssembleDockerPayload(p)["HostConfig"].(map[string]any)
	if _, ok := hc["NanoCpus"]; ok {
		t.Error("未填 CPU 限额不应输出 NanoCpus=0")
	}
	if _, ok := hc["Memory"]; ok {
		t.Error("未填内存限额不应输出 Memory=0")
	}
}

// 只填一项限额时另一项不出现。
func TestAssembleDockerPayloadPartialLimits(t *testing.T) {
	p := &DraftPayload{Name: "web-03", Image: "nginx:1.25", MemLimit: 256}
	hc := AssembleDockerPayload(p)["HostConfig"].(map[string]any)
	if _, ok := hc["NanoCpus"]; ok {
		t.Error("仅内存限额时不应输出 NanoCpus")
	}
	if mem, ok := hc["Memory"].(int64); !ok || mem != 256*1024*1024 {
		t.Errorf("Memory = %v, want %d", hc["Memory"], 256*1024*1024)
	}
}

// 负值/非有限值限额直接忽略（防御前端提交异常值）。
func TestAssembleDockerPayloadIgnoresInvalidLimits(t *testing.T) {
	cases := []struct {
		name string
		cpu  float64
		mem  int
	}{
		{"负CPU", -1, 0},
		{"NaN CPU", math.NaN(), 0},
		{"负内存", 0, -100},
	}
	for _, c := range cases {
		p := &DraftPayload{Name: "x", Image: "nginx", CPULimit: c.cpu, MemLimit: c.mem}
		hc := AssembleDockerPayload(p)["HostConfig"].(map[string]any)
		if _, ok := hc["NanoCpus"]; ok {
			t.Errorf("%s: 不应输出 NanoCpus", c.name)
		}
		if _, ok := hc["Memory"]; ok {
			t.Errorf("%s: 不应输出 Memory", c.name)
		}
	}
}

// JSON 往返：前端提交的限额字段不能被解码丢弃。
func TestParsePayloadKeepsResourceLimits(t *testing.T) {
	p, err := ParsePayload(json.RawMessage(`{"name":"web-01","image":"nginx:1.25","node_id":1,"step":2,"cpu_limit":2,"mem_limit_mb":1024}`))
	if err != nil {
		t.Fatalf("ParsePayload 失败: %v", err)
	}
	if p.CPULimit != 2 {
		t.Errorf("CPULimit = %v, want 2（草稿字段丢失）", p.CPULimit)
	}
	if p.MemLimit != 1024 {
		t.Errorf("MemLimit = %v, want 1024（草稿字段丢失）", p.MemLimit)
	}
}
