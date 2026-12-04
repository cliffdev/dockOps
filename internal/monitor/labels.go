package monitor

import (
	"os"
	"sync"
	"time"
)

// 图表 x 轴时间的显示时区。容器默认 UTC，若直接用 time.Local 格式化
// "15:04"，用户看到的图表时间会比本地时钟少 8 小时（TZ 未设置的容器）。
// DOCKOPS_TZ 显式指定显示时区；未设置时默认 Asia/Shanghai（本项目部署
// 基线时区），非法值回退默认，保证 labels 永远有确定的输出。
const defaultTZ = "Asia/Shanghai"

var (
	locMu     sync.RWMutex
	displayLoc *time.Location
)

// displayTZ resolves DOCKOPS_TZ once per call chain; LoadLocation 结果缓存，
// 避免每帧 labels 都读 env + 查 tzdata。
func displayTZ() *time.Location {
	locMu.RLock()
	if displayLoc != nil {
		defer locMu.RUnlock()
		return displayLoc
	}
	locMu.RUnlock()

	name := os.Getenv("DOCKOPS_TZ")
	if name == "" {
		name = defaultTZ
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		loc, _ = time.LoadLocation(defaultTZ)
		if loc == nil {
			loc = time.UTC // tzdata 不可用的最后防线
		}
	}
	locMu.Lock()
	displayLoc = loc
	locMu.Unlock()
	return loc
}

// ResetDisplayTZ 测试钩子：env 变更后清缓存（displayLoc 重新解析）。
func ResetDisplayTZ() {
	locMu.Lock()
	displayLoc = nil
	locMu.Unlock()
}

// FormatClock 把 Unix 毫秒格式化为 "15:04" 图表标签（显示时区）。
func FormatClock(ms int64) string {
	return time.UnixMilli(ms).In(displayTZ()).Format("15:04")
}

// ExtractLabels formats HH:MM timestamps for chart x-axis.
func ExtractLabels(points []Point) []string {
	out := make([]string, len(points))
	for i, p := range points {
		out[i] = FormatClock(p.Timestamp)
	}
	return out
}
