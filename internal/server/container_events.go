package server

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"

	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/notify"
)

// 阶段十七 P1-5：容器异常退出告警。
// 容器 stats 循环每 15s 已拉取各节点容器列表；这里对比上一轮的"运行中"
// 集合，发现 running → exited/died 且退出码非 0（含 OOM kill 的 137）时
// 产生 container_error 通知（ops_notifications 的类型枚举里早有该类型，
// 但此前没有任何生产者）。完全从列表消失的容器视为被删除，不告警。

var exitStatusRe = regexp.MustCompile(`^Exited \((\d+)\)`)

// parseExitCode extracts the exit code from Docker's status string
// ("Exited (137) 2 minutes ago"). ok=false for non-exited statuses.
func parseExitCode(status string) (int, bool) {
	m := exitStatusRe.FindStringSubmatch(strings.TrimSpace(status))
	if m == nil {
		return 0, false
	}
	code, err := strconv.Atoi(m[1])
	if err != nil {
		return 0, false
	}
	return code, true
}

// containerExitWatcher tracks the previous running set per node and emits
// container_error notifications on abnormal exits.
type containerExitWatcher struct {
	mu      sync.Mutex
	running map[int64]map[string]container.Row // nodeID → containerID → last Up row
	notify  *notify.Service
}

func newContainerExitWatcher(n *notify.Service) *containerExitWatcher {
	return &containerExitWatcher{running: make(map[int64]map[string]container.Row), notify: n}
}

// observe compares the current container list against the previous poll.
// First poll for a node only establishes the baseline (no alerts for
// containers that were already stopped before the platform started).
func (w *containerExitWatcher) observe(ctx context.Context, nodeID int64, nodeName string, rows []container.Row) {
	if w == nil {
		return
	}
	cur := make(map[string]container.Row)
	for _, r := range rows {
		if strings.HasPrefix(r.Status, "Up") {
			cur[r.ID] = r
		}
	}

	w.mu.Lock()
	prev, seen := w.running[nodeID]
	w.running[nodeID] = cur
	w.mu.Unlock()
	if !seen {
		return // 基线轮
	}

	for id, old := range prev {
		if _, up := cur[id]; up {
			continue
		}
		// 仍出现在列表 = 已停止；完全消失 = 已删除（跳过，避免与手工删除重复）。
		var stopped *container.Row
		for i := range rows {
			if rows[i].ID == id {
				stopped = &rows[i]
				break
			}
		}
		if stopped == nil {
			continue
		}
		code, ok := parseExitCode(stopped.Status)
		if !ok || code == 0 {
			continue
		}
		severity := "warning"
		reason := fmt.Sprintf("退出码 %d", code)
		if code == 137 {
			severity = "critical"
			reason = "退出码 137（可能被 OOM 杀死或强制终止）"
		}
		n := &notify.Notification{
			Type:     "container_error",
			NodeID:   &nodeID,
			NodeName: nodeName,
			Title:    fmt.Sprintf("容器 %s 异常退出", old.Name),
			Body:     fmt.Sprintf("节点 %s 上的容器 %s 已停止，%s。", nodeName, old.Name, reason),
			Severity: severity,
		}
		if w.notify != nil {
			// 阶段十八：按 container_exit 规则的 channel_ids 定向投递；
			// 无启用规则时返回 nil → 全部启用渠道（旧行为）。
			ids := w.notify.ChannelIDsForRuleType(ctx, "container_exit")
			_ = w.notify.EmitRouted(ctx, n, ids)
		}
	}
}
