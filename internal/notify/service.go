package notify

import (
	"context"
	"fmt"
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

// Rule is a built-in alert rule evaluated against the metric stream.
type Rule struct {
	Name      string
	Type      string // node_offline | disk_watermark
	Threshold float64
}

// Built-in rules (v1 ships exactly these two — 详细设计 §2.5).
var BuiltinRules = []Rule{
	{Name: "node_offline_24h", Type: "node_offline", Threshold: 24},
	{Name: "disk_watermark_80", Type: "disk_watermark", Threshold: 80},
}

// Auditor is the interface for writing audit records when rules fire.
type Auditor interface {
	WriteNotifyAudit(ctx context.Context, rec audit.AuditRecord) error
}

// Service is the notification domain service.
type Service struct {
	repo    NotificationRepo
	auditor Auditor
	mu      sync.Mutex
	fired   map[string]bool // rule-name → already fired (once per rule per alert cycle)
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
	return &Service{repo: repo, fired: make(map[string]bool)}
}

// EvaluateRule checks whether a rule fires given the current node state.
// nodeOfflineHours: how long the node has been offline (0 if online).
// diskUsedPercent: current disk usage percentage.
// Returns a notification to create, or nil if the rule did not fire.
func EvaluateRule(rule Rule, nodeName string, nodeOfflineHours float64, diskUsedPercent float64) *Notification {
	switch rule.Type {
	case "node_offline":
		if nodeOfflineHours >= rule.Threshold {
			return &Notification{
				Type: "node_offline", NodeName: nodeName,
				Title:    fmt.Sprintf("%s 离线超过 %.0f 小时", nodeName, rule.Threshold),
				Body:     fmt.Sprintf("节点 %s 已离线 %.1f 小时，超过阈值 %.0f 小时", nodeName, nodeOfflineHours, rule.Threshold),
				Severity: "critical",
			}
		}
	case "disk_watermark":
		if diskUsedPercent >= rule.Threshold {
			return &Notification{
				Type: "disk_watermark", NodeName: nodeName,
				Title:    fmt.Sprintf("%s 磁盘使用率 %.0f%%", nodeName, diskUsedPercent),
				Body:     fmt.Sprintf("节点 %s 磁盘使用率 %.1f%%，超过阈值 %.0f%%", nodeName, diskUsedPercent, rule.Threshold),
				Severity: "warning",
			}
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
	return nil
}

// ClearFired resets the fired state for a rule+node (called when node recovers).
func (s *Service) ClearFired(ruleType, nodeName string) {
	s.mu.Lock()
	delete(s.fired, ruleType+":"+nodeName)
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
