package dockershim

import (
	"testing"
	"time"
)

func TestShortID(t *testing.T) {
	if got := shortID("0123456789abcdef"); got != "0123456789ab" {
		t.Errorf("shortID = %q, want 12-char prefix", got)
	}
	if got := shortID("abc"); got != "abc" {
		t.Errorf("shortID(<8) = %q, want unchanged", got)
	}
}

func TestTrimSlash(t *testing.T) {
	if got := trimSlash([]string{"/web", "api"}); got != "web" {
		t.Errorf("trimSlash = %q, want web", got)
	}
	if got := trimSlash(nil); got != "" {
		t.Errorf("trimSlash(nil) = %q", got)
	}
}

func TestCreatedAt(t *testing.T) {
	if got := createdAt(0); got != "" {
		t.Errorf("createdAt(0) = %q, want empty", got)
	}
	// M29: 行为从「裸 Unix 秒」改为 RFC3339 本地时间。
	if _, err := time.Parse(time.RFC3339, createdAt(1730457600)); err != nil {
		t.Errorf("createdAt 应为 RFC3339: %v", err)
	}
}

func TestStripCidr(t *testing.T) {
	if got := stripCidr("172.17.0.2/16"); got != "172.17.0.2" {
		t.Errorf("stripCidr = %q", got)
	}
	if got := stripCidr("10.0.0.1"); got != "10.0.0.1" {
		t.Errorf("stripCidr(plain) = %q", got)
	}
}

func TestStrOpt(t *testing.T) {
	m := map[string]any{"subnet": "172.20.0.0/16"}
	if got := strOpt(m, "subnet"); got != "172.20.0.0/16" {
		t.Errorf("strOpt = %q", got)
	}
	if got := strOpt(m, "missing"); got != "" {
		t.Errorf("strOpt(missing) = %q, want empty", got)
	}
}

func TestExtractLoadedRef(t *testing.T) {
	body := []byte(`{"stream":"Loaded image: nginx:1.25"}
{"stream":"Loaded image: alpine:3"}
`)
	if got := extractLoadedRef(body, ""); got != "nginx:1.25" {
		t.Errorf("extractLoadedRef = %q", got)
	}
	if got := extractLoadedRef([]byte("no json"), "myimg:v1"); got != "myimg:v1" {
		t.Errorf("extractLoadedRef fallback = %q", got)
	}
}
