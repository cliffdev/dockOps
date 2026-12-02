package image

import "testing"

// M21：Docker 的拉取 status 是自由文本（Pulling fs layer / Downloading /
// Extracting / Pull complete / Status: Downloaded …），UI 的阶段条只认四个
// 规范名，必须在这里归一化，否则阶段条永远不亮。
func TestNormalizeStage(t *testing.T) {
	cases := []struct {
		status string
		want   string
	}{
		{"Pulling from library/nginx", "Pulling"},
		{"Pulling fs layer", "Pulling"},
		{"Waiting", "Pulling"},
		{"Downloading", "Downloading"},
		{"Verifying Checksum", "Verifying"},
		{"Download complete", "Verifying"},
		{"Extracting", "Verifying"},
		{"Pull complete", "Verifying"},
		{"Digest: sha256:abc", "Complete"},
		{"Status: Downloaded newer image for nginx:1.25", "Complete"},
		{"Status: Image is up to date for nginx:1.25", "Complete"},
		{"", ""},
	}
	for _, c := range cases {
		if got := normalizeStage(c.status); got != c.want {
			t.Errorf("normalizeStage(%q) = %q, want %q", c.status, got, c.want)
		}
	}
}

// 错误帧必须能被前端识别（stage=Error），并保留 Docker 的原始错误文本。
func TestFrameFromMarksError(t *testing.T) {
	got := frameFrom(map[string]any{"error": "manifest unknown"})
	if got.Stage != "Error" {
		t.Errorf("error 帧 Stage = %q, want Error", got.Stage)
	}
	if got.Message != "manifest unknown" {
		t.Errorf("Message = %q, want 原始错误文本", got.Message)
	}
}

// 原始 status 保留在 Detail 里，供进度列表展示细节。
func TestFrameFromKeepsRawStatus(t *testing.T) {
	got := frameFrom(map[string]any{"status": "Pulling fs layer"})
	if got.Stage != "Pulling" {
		t.Errorf("Stage = %q, want Pulling", got.Stage)
	}
	if got.Detail != "Pulling fs layer" {
		t.Errorf("Detail = %q, want 原始 status", got.Detail)
	}
}
