package container

import (
	"encoding/json"
	"testing"
)

// M18：向导的 hostname 必须落进草稿 payload，并用于 docker create 的
// Hostname 字段；未填写时回退到容器名。
func TestAssembleDockerPayloadUsesHostname(t *testing.T) {
	p := &DraftPayload{Name: "web-01", Image: "nginx:1.25", Hostname: "web.internal"}
	body := AssembleDockerPayload(p)
	if got := body["Hostname"]; got != "web.internal" {
		t.Errorf("Hostname = %v, want web.internal", got)
	}

	p2 := &DraftPayload{Name: "web-02", Image: "nginx:1.25"}
	if got := AssembleDockerPayload(p2)["Hostname"]; got != "web-02" {
		t.Errorf("空 hostname 应回退到容器名，实际 %v", got)
	}
}

// JSON 往返：前端提交的 hostname 不能被解码丢弃。
func TestParsePayloadKeepsHostname(t *testing.T) {
	p, err := ParsePayload(json.RawMessage(`{"name":"web-01","image":"nginx:1.25","node_id":1,"hostname":"web.internal","step":4}`))
	if err != nil {
		t.Fatalf("ParsePayload 失败: %v", err)
	}
	if p.Hostname != "web.internal" {
		t.Errorf("Hostname = %q, want web.internal（草稿字段丢失）", p.Hostname)
	}
}
