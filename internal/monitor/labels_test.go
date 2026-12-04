package monitor

import (
	"testing"
	"time"
)

// 图表 x 轴标签必须用显式时区（DOCKOPS_TZ，默认 Asia/Shanghai）格式化，
// 不能依赖进程本地时区：容器默认 UTC，用户看到的图表时间会少 8 小时。
func TestFormatClockDefaultShanghai(t *testing.T) {
	// 2026-12-04 12:00:00 UTC == 20:00 上海
	ms := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).UnixMilli()
	if got := FormatClock(ms); got != "20:00" {
		t.Errorf("FormatClock = %q, want 20:00 (default Asia/Shanghai)", got)
	}
}

func TestFormatClockOverridesViaEnv(t *testing.T) {
	t.Setenv("DOCKOPS_TZ", "UTC")
	ResetDisplayTZ() // env 变更后清显示时区缓存
	defer ResetDisplayTZ()
	ms := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).UnixMilli()
	if got := FormatClock(ms); got != "12:00" {
		t.Errorf("FormatClock with DOCKOPS_TZ=UTC = %q, want 12:00", got)
	}
}

func TestFormatClockInvalidTzFallsBackToShanghai(t *testing.T) {
	t.Setenv("DOCKOPS_TZ", "Not/AZone")
	ResetDisplayTZ()
	defer ResetDisplayTZ()
	ms := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC).UnixMilli()
	if got := FormatClock(ms); got != "20:00" {
		t.Errorf("FormatClock with invalid TZ = %q, want fallback 20:00", got)
	}
}
