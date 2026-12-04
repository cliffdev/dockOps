package notify

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"strings"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/jackc/pgx/v5/pgconn"
)

// 阶段十七 P0-2：外部通知渠道（邮件 / webhook）。
// 规则命中 → 站内通知（ops_notifications）+ 分发到全部启用渠道。
// 凭证（SMTP 密码 / webhook Bearer）AES-256-GCM 密文落库，只在发送时解密。

// Channel is one external notification target.
type Channel struct {
	ID           int64             `json:"id"`
	Name         string            `json:"name"`
	Type         string            `json:"type"` // email | webhook
	Config       map[string]string `json:"config"`
	Enabled      bool              `json:"enabled"`
	SecretCipher []byte            `json:"-"` // 不序列化到 API 响应
	CreatedAt    time.Time         `json:"created_at"`
}

// RuleStore lists alert rules persisted in ops_alert_rules.
type RuleStore interface {
	ListEnabled(ctx context.Context) ([]Rule, error)
}

// ChannelStore lists notification channels for dispatch.
type ChannelStore interface {
	ChannelListEnabled(ctx context.Context) ([]Channel, error)
}

// ChannelSender delivers one notification over one channel.
type ChannelSender interface {
	Send(ctx context.Context, ch Channel, n Notification) error
}

// ErrNameExists 名称冲突（规则/渠道唯一约束，sentinel 供 API 映射 409）。
var ErrNameExists = errors.New("notify: name already exists")

// MultiSender dispatches by channel type (email/webhook).
type MultiSender struct {
	Webhook *WebhookSender
	Email   *EmailSender
}

// Send implements ChannelSender.
func (m *MultiSender) Send(ctx context.Context, ch Channel, n Notification) error {
	switch ch.Type {
	case "webhook":
		if m.Webhook == nil {
			return fmt.Errorf("webhook sender not configured")
		}
		return m.Webhook.Send(ctx, ch, n)
	case "email":
		if m.Email == nil {
			return fmt.Errorf("email sender not configured")
		}
		return m.Email.Send(ctx, ch, n)
	}
	return fmt.Errorf("notify: unsupported channel type %q", ch.Type)
}

// ─── senders ───────────────────────────────────────────────

// WebhookSender POSTs a JSON payload to the configured URL. Optional secret
// is sent as "Authorization: Bearer <secret>".
type WebhookSender struct {
	Client *http.Client
	Cipher *crypto.Cipher
}

// Send implements ChannelSender for type=webhook.
func (w *WebhookSender) Send(ctx context.Context, ch Channel, n Notification) error {
	if ch.Type != "webhook" {
		return fmt.Errorf("webhook sender: unsupported channel type %q", ch.Type)
	}
	url := ch.Config["url"]
	if url == "" {
		return fmt.Errorf("webhook sender: channel %q has no url", ch.Name)
	}
	payload := map[string]any{
		"type":        n.Type,
		"node":        n.NodeName,
		"title":       n.Title,
		"body":        n.Body,
		"severity":    n.Severity,
		"occurred_at": n.CreatedAt.UTC().Format(time.RFC3339),
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if secret, err := w.decrypt(ch); err == nil && secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	client := w.Client
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("webhook sender: HTTP %d", resp.StatusCode)
	}
	return nil
}

func (w *WebhookSender) decrypt(ch Channel) (string, error) {
	if len(ch.SecretCipher) == 0 || w.Cipher == nil {
		return "", nil
	}
	plain, err := w.Cipher.Open(ch.SecretCipher)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// EmailSender sends via SMTP (net/smtp; STARTTLS negotiated when the server
// offers it — typically port 587).
type EmailSender struct {
	Cipher *crypto.Cipher
	// SendMail is injectable for tests; nil → smtp.SendMail.
	SendMail func(addr string, a smtp.Auth, from string, to []string, msg []byte) error
}

// Send implements ChannelSender for type=email.
// config: host, port, from, to (comma separated), username (optional).
// secret: SMTP password.
func (e *EmailSender) Send(_ context.Context, ch Channel, n Notification) error {
	if ch.Type != "email" {
		return fmt.Errorf("email sender: unsupported channel type %q", ch.Type)
	}
	host := ch.Config["host"]
	port := ch.Config["port"]
	from := ch.Config["from"]
	toRaw := ch.Config["to"]
	if host == "" || port == "" || from == "" || toRaw == "" {
		return fmt.Errorf("email sender: channel %q needs host/port/from/to", ch.Name)
	}
	to := splitCSV(toRaw)
	if len(to) == 0 {
		return fmt.Errorf("email sender: channel %q has no recipients", ch.Name)
	}
	var auth smtp.Auth
	if user := ch.Config["username"]; user != "" {
		pass, err := e.decrypt(ch)
		if err != nil {
			return fmt.Errorf("email sender: decrypt secret: %w", err)
		}
		auth = smtp.PlainAuth("", user, pass, host)
	}
	msg := buildEmail(from, to, n)
	send := e.SendMail
	if send == nil {
		send = smtp.SendMail
	}
	return send(host+":"+port, auth, from, to, msg)
}

func (e *EmailSender) decrypt(ch Channel) (string, error) {
	if len(ch.SecretCipher) == 0 || e.Cipher == nil {
		return "", nil
	}
	plain, err := e.Cipher.Open(ch.SecretCipher)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func b64(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

func buildEmail(from string, to []string, n Notification) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	// 标题可能是中文：RFC 2047 编码由 net/smtp 不处理，MIME 头用 UTF-8 原文在
	// 多数企业邮箱可读；为兼容严格客户端做 base64 编码。
	b.WriteString("Subject: =?UTF-8?B?" + b64(n.Title) + "?=\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(n.Title + "\r\n\r\n" + n.Body + "\r\n")
	return []byte(b.String())
}

func splitCSV(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if v := strings.TrimSpace(p); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// ─── SQL repos ─────────────────────────────────────────────

// ListEnabled implements RuleStore.
func (r *SQLRepo) ListEnabled(ctx context.Context) ([]Rule, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT id, name, type, op, threshold, duration_minutes, severity, silence_minutes, channel_ids, enabled
		   FROM ops_alert_rules WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var rule Rule
		if err := rows.Scan(&rule.ID, &rule.Name, &rule.Type, &rule.Op, &rule.Threshold,
			&rule.DurationMinutes, &rule.Severity, &rule.SilenceMinutes, &rule.ChannelIDs, &rule.Enabled); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

// ListChannels returns all channels (settings page; secret not loaded).
func (r *SQLRepo) ListChannels(ctx context.Context, enabledOnly bool) ([]Channel, error) {
	q := `SELECT id, name, type, config, enabled, created_at FROM ops_notify_channels`
	if enabledOnly {
		q += " WHERE enabled"
	}
	q += " ORDER BY id"
	rows, err := r.Pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var ch Channel
		var cfg []byte
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Type, &cfg, &ch.Enabled, &ch.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(cfg, &ch.Config)
		out = append(out, ch)
	}
	return out, rows.Err()
}

// ChannelListEnabled implements ChannelStore (dispatch path; includes
// secret cipher).
func (r *SQLRepo) ChannelListEnabled(ctx context.Context) ([]Channel, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT id, name, type, config, secret_cipher, enabled, created_at
		   FROM ops_notify_channels WHERE enabled ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		var ch Channel
		var cfg []byte
		if err := rows.Scan(&ch.ID, &ch.Name, &ch.Type, &cfg, &ch.SecretCipher, &ch.Enabled, &ch.CreatedAt); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(cfg, &ch.Config)
		out = append(out, ch)
	}
	return out, rows.Err()
}

// CreateChannel inserts a channel and returns its id.
func (r *SQLRepo) CreateChannel(ctx context.Context, ch *Channel) error {
	cfg, _ := json.Marshal(ch.Config)
	err := r.Pool.QueryRow(ctx,
		`INSERT INTO ops_notify_channels (name, type, config, secret_cipher, enabled)
		 VALUES ($1,$2,$3,$4,$5) RETURNING id, created_at`,
		ch.Name, ch.Type, cfg, ch.SecretCipher, ch.Enabled).Scan(&ch.ID, &ch.CreatedAt)
	if isUniqueViolation(err) {
		return ErrNameExists
	}
	return err
}

// isUniqueViolation reports whether err is a PostgreSQL 23505 unique violation.
func isUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// UpdateChannel rewrites one channel. secret_cipher is only updated when a
// new secret is provided (len > 0), preserving the old one otherwise.
func (r *SQLRepo) UpdateChannel(ctx context.Context, ch *Channel) error {
	cfg, _ := json.Marshal(ch.Config)
	if len(ch.SecretCipher) > 0 {
		_, err := r.Pool.Exec(ctx,
			`UPDATE ops_notify_channels SET name=$2, type=$3, config=$4, secret_cipher=$5, enabled=$6 WHERE id=$1`,
			ch.ID, ch.Name, ch.Type, cfg, ch.SecretCipher, ch.Enabled)
		return err
	}
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_notify_channels SET name=$2, type=$3, config=$4, enabled=$5 WHERE id=$1`,
		ch.ID, ch.Name, ch.Type, cfg, ch.Enabled)
	if isUniqueViolation(err) {
		return ErrNameExists
	}
	return err
}

// DeleteChannel removes one channel.
func (r *SQLRepo) DeleteChannel(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx, `DELETE FROM ops_notify_channels WHERE id=$1`, id)
	return err
}

// ─── rules CRUD (settings page) ────────────────────────────

// ListRules returns all rules including disabled ones.
func (r *SQLRepo) ListRules(ctx context.Context) ([]Rule, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT id, name, type, op, threshold, duration_minutes, severity, silence_minutes, channel_ids, enabled
		   FROM ops_alert_rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Rule
	for rows.Next() {
		var rule Rule
		if err := rows.Scan(&rule.ID, &rule.Name, &rule.Type, &rule.Op, &rule.Threshold,
			&rule.DurationMinutes, &rule.Severity, &rule.SilenceMinutes, &rule.ChannelIDs, &rule.Enabled); err != nil {
			return nil, err
		}
		out = append(out, rule)
	}
	return out, rows.Err()
}

// CreateRule inserts a rule and returns its id.
func (r *SQLRepo) CreateRule(ctx context.Context, rule *Rule) error {
	if rule.ChannelIDs == nil {
		rule.ChannelIDs = []int64{}
	}
	err := r.Pool.QueryRow(ctx,
		`INSERT INTO ops_alert_rules (name, type, op, threshold, duration_minutes, severity, silence_minutes, channel_ids, enabled)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9) RETURNING id`,
		rule.Name, rule.Type, rule.Op, rule.Threshold, rule.DurationMinutes,
		rule.Severity, rule.SilenceMinutes, rule.ChannelIDs, rule.Enabled).Scan(&rule.ID)
	if isUniqueViolation(err) {
		return ErrNameExists
	}
	return err
}

// UpdateRule rewrites one rule.
func (r *SQLRepo) UpdateRule(ctx context.Context, rule *Rule) error {
	if rule.ChannelIDs == nil {
		rule.ChannelIDs = []int64{}
	}
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_alert_rules
		    SET name=$2, type=$3, op=$4, threshold=$5, duration_minutes=$6,
		        severity=$7, silence_minutes=$8, channel_ids=$9, enabled=$10
		  WHERE id=$1`,
		rule.ID, rule.Name, rule.Type, rule.Op, rule.Threshold, rule.DurationMinutes,
		rule.Severity, rule.SilenceMinutes, rule.ChannelIDs, rule.Enabled)
	if isUniqueViolation(err) {
		return ErrNameExists
	}
	return err
}

// DeleteRule removes one rule.
func (r *SQLRepo) DeleteRule(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx, `DELETE FROM ops_alert_rules WHERE id=$1`, id)
	return err
}
