package notify

import (
	"context"
	"fmt"
	"log"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/db"
)

// Notification is one alert/notification record.
type Notification struct {
	ID        int64      `json:"id"`
	Type      string     `json:"type"` // node_offline|disk_watermark|image_pulled|container_error
	NodeID    *int64     `json:"node_id,omitempty"`
	NodeName  string     `json:"node_name,omitempty"`
	Title     string     `json:"title"`
	Body      string     `json:"body,omitempty"`
	Severity  string     `json:"severity"` // info|warning|critical
	Read      bool       `json:"read"`
	CreatedAt time.Time  `json:"created_at"`
	ReadAt    *time.Time `json:"read_at,omitempty"`
}

// Rule is an alert rule evaluated against the metric stream / node state.
// 阶段十七 P0-2：新增比较符、持续时间、严重级别与静默窗口；规则可由
// 设置页管理（ops_alert_rules，020 迁移）。
type Rule struct {
	ID              int64   `json:"id"`
	Name            string  `json:"name"`
	Type            string  `json:"type"` // node_offline|disk_watermark|cpu_high|mem_high|container_exit
	Op              string  `json:"op"`   // ">=" (default) | "<="
	Threshold       float64 `json:"threshold"`
	DurationMinutes int     `json:"duration_minutes"` // 0 = 立即触发
	Severity        string  `json:"severity"`         // info|warning|critical
	SilenceMinutes  int     `json:"silence_minutes"`  // 再次触发前静默窗口
	// ChannelIDs 定向通知渠道（027）；空数组 = 全部启用渠道（向后兼容）。
	ChannelIDs []int64 `json:"channel_ids"`
	Enabled    bool    `json:"enabled"`
}

// Built-in rules (v1 出厂两条；可由设置页增删改，这里作为无 DB 测试与
// 数据库不可用时的兜底).
var BuiltinRules = []Rule{
	{Name: "node_offline_24h", Type: "node_offline", Op: ">=", Threshold: 24, Severity: "critical", SilenceMinutes: 60, Enabled: true},
	{Name: "disk_watermark_80", Type: "disk_watermark", Op: ">=", Threshold: 80, Severity: "warning", SilenceMinutes: 60, Enabled: true},
}

// RuleInput carries the current per-node measurements for rule evaluation.
type RuleInput struct {
	OfflineHours float64
	DiskPct      float64
	CPUPct       float64
	MemPct       float64
}

// matches applies the rule's comparison direction to a measured value.
func (r Rule) matches(v float64) bool {
	if r.Op == "<=" {
		return v <= r.Threshold
	}
	return v >= r.Threshold
}

// ruleValue extracts the measured value the rule type evaluates. ok=false
// means the type is not metric-evaluated here (container_exit is produced by
// the container state watcher, P1-5).
func ruleValue(typ string, in RuleInput) (float64, bool) {
	switch typ {
	case "node_offline":
		return in.OfflineHours, true
	case "disk_watermark":
		return in.DiskPct, true
	case "cpu_high":
		return in.CPUPct, true
	case "mem_high":
		return in.MemPct, true
	}
	return 0, false
}

// EvaluateRule checks whether a rule fires given the current node state.
// Kept for compatibility with callers that only have offline/disk inputs.
func EvaluateRule(rule Rule, nodeName string, nodeOfflineHours, diskUsedPercent float64) *Notification {
	return EvaluateInput(rule, nodeName, RuleInput{OfflineHours: nodeOfflineHours, DiskPct: diskUsedPercent})
}

// EvaluateInput evaluates a rule against a full measurement set.
func EvaluateInput(rule Rule, nodeName string, in RuleInput) *Notification {
	v, ok := ruleValue(rule.Type, in)
	if !ok || !rule.matches(v) {
		return nil
	}
	sev := rule.Severity
	if sev == "" {
		// 兼容旧行为：node_offline 默认 critical，其余默认 warning。
		if rule.Type == "node_offline" {
			sev = "critical"
		} else {
			sev = "warning"
		}
	}
	switch rule.Type {
	case "node_offline":
		return &Notification{
			Type: "node_offline", NodeName: nodeName,
			Title:    fmt.Sprintf("%s 离线超过 %.0f 小时", nodeName, rule.Threshold),
			Body:     fmt.Sprintf("节点 %s 已离线 %.1f 小时，超过阈值 %.0f 小时", nodeName, v, rule.Threshold),
			Severity: sev,
		}
	case "disk_watermark":
		return &Notification{
			Type: "disk_watermark", NodeName: nodeName,
			Title:    fmt.Sprintf("%s 磁盘使用率 %.0f%%", nodeName, v),
			Body:     fmt.Sprintf("节点 %s 磁盘使用率 %.1f%%，超过阈值 %.0f%%", nodeName, v, rule.Threshold),
			Severity: sev,
		}
	case "cpu_high":
		return &Notification{
			Type: "cpu_high", NodeName: nodeName,
			Title:    fmt.Sprintf("%s CPU 使用率 %.0f%%", nodeName, v),
			Body:     fmt.Sprintf("节点 %s CPU 使用率 %.1f%%，超过阈值 %.0f%%", nodeName, v, rule.Threshold),
			Severity: sev,
		}
	case "mem_high":
		return &Notification{
			Type: "mem_high", NodeName: nodeName,
			Title:    fmt.Sprintf("%s 内存使用率 %.0f%%", nodeName, v),
			Body:     fmt.Sprintf("节点 %s 内存使用率 %.1f%%，超过阈值 %.0f%%", nodeName, v, rule.Threshold),
			Severity: sev,
		}
	}
	return nil
}

// Auditor is the interface for writing audit records when rules fire.
type Auditor interface {
	WriteNotifyAudit(ctx context.Context, rec audit.AuditRecord) error
}

// Service is the notification domain service.
type Service struct {
	repo      NotificationRepo
	auditor   Auditor
	rules     RuleStore     // 可选：启用中的规则（DB）
	channels  ChannelStore  // 可选：外部通知渠道（DB）
	sender    ChannelSender // 可选：渠道发送器
	mu        sync.Mutex
	fired     map[string]bool      // 兼容旧 Fire：rule-name+node → 本周期已触发
	lastFired map[string]time.Time // 阶段十七：动态规则静默窗口
	hits      map[string]time.Time // 阶段十七：持续命中起始时间
}

// NotificationRepo abstracts DB operations for notifications.
type NotificationRepo interface {
	Create(ctx context.Context, n *Notification) error
	List(ctx context.Context, unreadOnly bool, limit int) ([]*Notification, error)
	MarkRead(ctx context.Context, id int64) error
	MarkAllRead(ctx context.Context) error
	CountUnread(ctx context.Context) (int, error)
	LastTrigger(ctx context.Context, ruleName string) (*Notification, error)
}

// NewService creates a notify service.
func NewService(repo NotificationRepo, auditor Auditor) *Service {
	return &Service{
		repo:      repo,
		auditor:   auditor,
		fired:     make(map[string]bool),
		lastFired: make(map[string]time.Time),
		hits:      make(map[string]time.Time),
	}
}

// SetRuleStore wires the persisted rule list (settings page managed). When
// unset, ActiveRules falls back to BuiltinRules.
func (s *Service) SetRuleStore(r RuleStore) {
	s.mu.Lock()
	s.rules = r
	s.mu.Unlock()
}

// SetChannelStore wires external notification channels.
func (s *Service) SetChannelStore(c ChannelStore) {
	s.mu.Lock()
	s.channels = c
	s.mu.Unlock()
}

// SetChannelSender wires the channel sender implementation.
func (s *Service) SetChannelSender(sender ChannelSender) {
	s.mu.Lock()
	s.sender = sender
	s.mu.Unlock()
}

// ActiveRules returns the enabled rules from the store, or BuiltinRules when
// no store is wired (tests) or the query fails (better to use shipped rules
// than to go silent).
func (s *Service) ActiveRules(ctx context.Context) []Rule {
	s.mu.Lock()
	store := s.rules
	s.mu.Unlock()
	if store == nil {
		return BuiltinRules
	}
	rules, err := store.ListEnabled(ctx)
	if err != nil || len(rules) == 0 {
		return BuiltinRules
	}
	return rules
}

// EvaluateAndFire evaluates one rule for one node, applying duration and
// silence semantics (阶段十七 P0-2):
//   - duration_minutes > 0: the condition must hold continuously for that
//     long before firing (state resets as soon as the condition clears);
//   - silence_minutes: after firing, the same rule+node is muted for the
//     window, then may fire again while the condition persists.
//
// Returns the created notification, or nil when nothing fired.
func (s *Service) EvaluateAndFire(ctx context.Context, rule Rule, nodeID *int64, nodeName string, in RuleInput) *Notification {
	if !rule.Enabled {
		return nil
	}
	v, ok := ruleValue(rule.Type, in)
	if !ok {
		return nil // container_exit 由容器状态侦测产生（P1-5）
	}
	key := rule.Name + ":" + nodeName
	if !rule.matches(v) {
		s.mu.Lock()
		delete(s.hits, key)
		s.mu.Unlock()
		return nil
	}
	now := time.Now()
	if rule.DurationMinutes > 0 {
		s.mu.Lock()
		since, seen := s.hits[key]
		if !seen {
			s.hits[key] = now
			s.mu.Unlock()
			return nil
		}
		if now.Sub(since) < time.Duration(rule.DurationMinutes)*time.Minute {
			s.mu.Unlock()
			return nil
		}
		s.mu.Unlock()
	}
	if rule.SilenceMinutes > 0 {
		s.mu.Lock()
		last, seen := s.lastFired[key]
		s.mu.Unlock()
		if seen && now.Sub(last) < time.Duration(rule.SilenceMinutes)*time.Minute {
			return nil
		}
	}
	notif := EvaluateInput(rule, nodeName, in)
	if notif == nil {
		return nil
	}
	notif.NodeID = nodeID
	if err := s.createAndDispatch(ctx, notif, rule.ChannelIDs); err != nil {
		return nil
	}
	s.mu.Lock()
	s.lastFired[key] = now
	s.mu.Unlock()
	return notif
}

// Emit persists and dispatches a notification without the per-cycle dedup
// map. Callers that already de-duplicate (e.g. the container exit watcher's
// running→exited transition detection) must use this instead of Fire.
// Dispatches to all enabled channels.
func (s *Service) Emit(ctx context.Context, n *Notification) error {
	return s.createAndDispatch(ctx, n, nil)
}

// EmitRouted is Emit with explicit channel routing (027): an empty list keeps
// the broadcast behavior, a non-empty list targets only those channel IDs.
func (s *Service) EmitRouted(ctx context.Context, n *Notification, channelIDs []int64) error {
	return s.createAndDispatch(ctx, n, channelIDs)
}

// ChannelIDsForRuleType returns the configured channel routing of the first
// enabled rule with the given type. nil = no matching rule → broadcast.
// Used by event-driven notifications (container exit) whose rule is only a
// configuration carrier for severity/channels.
func (s *Service) ChannelIDsForRuleType(ctx context.Context, typ string) []int64 {
	for _, r := range s.ActiveRules(ctx) {
		if r.Type == typ {
			return r.ChannelIDs
		}
	}
	return nil
}

// Fire creates a notification and writes an audit record (event type = 通知).
// Once-per-cycle semantics: the same rule+node combination only fires once
// until the node recovers (cleared via ClearFired).
func (s *Service) Fire(ctx context.Context, n *Notification) error {
	s.mu.Lock()
	key := n.Type + ":" + n.NodeName
	if s.fired[key] {
		s.mu.Unlock()
		return nil // already fired this cycle
	}
	s.fired[key] = true
	s.mu.Unlock()
	return s.createAndDispatch(ctx, n, nil)
}

// createAndDispatch persists the notification, writes the audit record and
// fans out to external channels (阶段十七 P0-2). Dispatch is asynchronous:
// a broken webhook or SMTP server must never delay the metrics ingest path.
// channelIDs filters the enabled channels (阶段十八)：空 = 全部启用渠道，
// 非空 = 只投递所选 ID；站内通知始终创建。
func (s *Service) createAndDispatch(ctx context.Context, n *Notification, channelIDs []int64) error {
	if err := s.repo.Create(ctx, n); err != nil {
		return fmt.Errorf("create notification: %w", err)
	}

	// audit record — event type = 通知
	if s.auditor != nil {
		_ = s.auditor.WriteNotifyAudit(ctx, audit.AuditRecord{
			OccurredAt: time.Now(),
			NodeName:   n.NodeName,
			ObjectType: "通知",
			Action:     n.Title,
			Result:     "success",
			Params:     nil,
		})
	}

	// 外部渠道分发（邮件/webhook）：失败只记日志，不影响站内通知。
	s.mu.Lock()
	channels, sender := s.channels, s.sender
	s.mu.Unlock()
	if channels != nil && sender != nil {
		msg := *n
		go func() {
			list, err := channels.ChannelListEnabled(context.Background())
			if err != nil {
				log.Printf("notify channels list failed: %v", err)
				return
			}
			if len(channelIDs) > 0 {
				wanted := make(map[int64]struct{}, len(channelIDs))
				for _, id := range channelIDs {
					wanted[id] = struct{}{}
				}
				filtered := make([]Channel, 0, len(list))
				for _, ch := range list {
					if _, ok := wanted[ch.ID]; ok {
						filtered = append(filtered, ch)
					}
				}
				list = filtered
			}
			for _, ch := range list {
				cctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
				if err := sender.Send(cctx, ch, msg); err != nil {
					log.Printf("notify channel %q send failed: %v", ch.Name, err)
				}
				cancel()
			}
		}()
	}
	return nil
}

// ResetRule clears duration/silence bookkeeping for a rule+node (node
// recovered). Keys are rule-name based (EvaluateAndFire), unlike the legacy
// ClearFired type-based key.
func (s *Service) ResetRule(ruleName, nodeName string) {
	key := ruleName + ":" + nodeName
	s.mu.Lock()
	delete(s.lastFired, key)
	delete(s.hits, key)
	s.mu.Unlock()
}

// ClearFired resets the fired state for a rule+node (called when node recovers).
func (s *Service) ClearFired(ruleType, nodeName string) {
	key := ruleType + ":" + nodeName
	s.mu.Lock()
	delete(s.fired, key)
	// 恢复后允许立即再次触发（清空静默与持续命中状态）。
	delete(s.lastFired, key)
	s.mu.Unlock()
}

// List returns notifications, optionally unread-only.
func (s *Service) List(ctx context.Context, unreadOnly bool, limit int) ([]*Notification, error) {
	if limit <= 0 {
		limit = 50
	}
	return s.repo.List(ctx, unreadOnly, limit)
}

// MarkRead marks one notification as read.
func (s *Service) MarkRead(ctx context.Context, id int64) error {
	return s.repo.MarkRead(ctx, id)
}

// MarkAllRead marks all unread notifications as read.
func (s *Service) MarkAllRead(ctx context.Context) error {
	return s.repo.MarkAllRead(ctx)
}

// CountUnread returns the unread count (for badge).
func (s *Service) CountUnread(ctx context.Context) (int, error) {
	return s.repo.CountUnread(ctx)
}

// ─── SQL repo (pgx pool) ───────────────────────────────────

// SQLRepo implements NotificationRepo over db.Pool (pgxpool).
type SQLRepo struct {
	Pool *db.Pool
}

func (r *SQLRepo) Create(ctx context.Context, n *Notification) error {
	return r.Pool.QueryRow(ctx,
		`INSERT INTO ops_notifications (type, node_id, node_name, title, body, severity, read)
		 VALUES ($1,$2,$3,$4,$5,$6,false) RETURNING id, created_at`,
		n.Type, n.NodeID, n.NodeName, n.Title, n.Body, n.Severity,
	).Scan(&n.ID, &n.CreatedAt)
}

func (r *SQLRepo) List(ctx context.Context, unreadOnly bool, limit int) ([]*Notification, error) {
	q := `SELECT id, type, node_id, node_name, title, body, severity, read, created_at, read_at
	      FROM ops_notifications`
	args := []interface{}{}
	if unreadOnly {
		q += " WHERE read = false"
	}
	q += " ORDER BY created_at DESC LIMIT $1"
	args = append(args, limit)
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Notification
	for rows.Next() {
		n := &Notification{}
		if err := rows.Scan(&n.ID, &n.Type, &n.NodeID, &n.NodeName, &n.Title, &n.Body, &n.Severity, &n.Read, &n.CreatedAt, &n.ReadAt); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, nil
}

func (r *SQLRepo) MarkRead(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_notifications SET read=true, read_at=now() WHERE id=$1`, id)
	return err
}

func (r *SQLRepo) MarkAllRead(ctx context.Context) error {
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_notifications SET read=true, read_at=now() WHERE read=false`)
	return err
}

func (r *SQLRepo) CountUnread(ctx context.Context) (int, error) {
	var n int
	err := r.Pool.QueryRow(ctx,
		`SELECT count(*) FROM ops_notifications WHERE read=false`).Scan(&n)
	return n, err
}

func (r *SQLRepo) LastTrigger(ctx context.Context, ruleName string) (*Notification, error) {
	n := &Notification{}
	err := r.Pool.QueryRow(ctx,
		`SELECT id, type, node_name, title, severity, created_at
		 FROM ops_notifications WHERE title LIKE $1
		 ORDER BY created_at DESC LIMIT 1`, "%"+ruleName+"%").
		Scan(&n.ID, &n.Type, &n.NodeName, &n.Title, &n.Severity, &n.CreatedAt)
	if err != nil {
		return nil, nil
	}
	return n, nil
}
