package dockershim

import (
	"testing"
	"time"
)

// M29：容器创建时间必须格式化成本地可读时间，而不是裸 Unix 秒。
func TestCreatedAtFormatsRFC3339(t *testing.T) {
	ts := int64(1735689600) // 2025-01-01T00:00:00Z
	got := createdAt(ts)
	want := time.Unix(ts, 0).Format(time.RFC3339)
	if got != want {
		t.Errorf("createdAt(%d) = %q, want %q", ts, got, want)
	}
	if _, err := time.Parse(time.RFC3339, got); err != nil {
		t.Errorf("createdAt 输出不是 RFC3339: %v", err)
	}
}

func TestCreatedAtZeroIsEmpty(t *testing.T) {
	if got := createdAt(0); got != "" {
		t.Errorf("createdAt(0) = %q, want 空串", got)
	}
}
