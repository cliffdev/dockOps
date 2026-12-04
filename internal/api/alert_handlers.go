package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/notify"
	"github.com/go-chi/chi/v5"
)

// 阶段十七 P0-2：告警规则与通知渠道管理 API。
// 规则/渠道随设置页维护；渠道凭证 AES-256-GCM 加密后落库，响应永不回显。
// 写操作全部挂 routePerm + audit.Route；删除类操作要求确认令牌（安全红线）。

// AlertRuleStore is the persisted rule CRUD surface (notify.SQLRepo).
type AlertRuleStore interface {
	ListRules(ctx context.Context) ([]notify.Rule, error)
	CreateRule(ctx context.Context, r *notify.Rule) error
	UpdateRule(ctx context.Context, r *notify.Rule) error
	DeleteRule(ctx context.Context, id int64) error
}

// NotifyChannelStore is the persisted channel CRUD surface (notify.SQLRepo).
type NotifyChannelStore interface {
	ListChannels(ctx context.Context, enabledOnly bool) ([]notify.Channel, error)
	CreateChannel(ctx context.Context, ch *notify.Channel) error
	UpdateChannel(ctx context.Context, ch *notify.Channel) error
	DeleteChannel(ctx context.Context, id int64) error
}

var validRuleTypes = map[string]bool{
	"node_offline": true, "disk_watermark": true,
	"cpu_high": true, "mem_high": true, "container_exit": true,
}

var validSeverities = map[string]bool{"info": true, "warning": true, "critical": true}

// validateRule rejects malformed rule payloads (422/4220 at the handler).
func validateRule(r *notify.Rule) error {
	name := strings.TrimSpace(r.Name)
	if len(name) < 2 || len(name) > 64 {
		return fmt.Errorf("规则名长度必须为 2-64 个字符")
	}
	if !validRuleTypes[r.Type] {
		return fmt.Errorf("不支持的规则类型 %q", r.Type)
	}
	if r.Op == "" {
		r.Op = ">="
	}
	if r.Op != ">=" && r.Op != "<=" {
		return fmt.Errorf("比较符只能是 >= 或 <=")
	}
	if r.Threshold < 0 {
		return fmt.Errorf("阈值不能为负数")
	}
	if r.DurationMinutes < 0 || r.SilenceMinutes < 0 {
		return fmt.Errorf("持续时间/静默窗口不能为负数")
	}
	if r.Severity == "" {
		r.Severity = "warning"
	}
	if !validSeverities[r.Severity] {
		return fmt.Errorf("严重级别只能是 info/warning/critical")
	}
	// 阶段十八：定向渠道去重、拒绝非法 ID；空列表 = 全部启用渠道。
	if len(r.ChannelIDs) > 50 {
		return fmt.Errorf("定向通知渠道最多 50 个")
	}
	seen := make(map[int64]struct{}, len(r.ChannelIDs))
	ids := make([]int64, 0, len(r.ChannelIDs))
	for _, id := range r.ChannelIDs {
		if id <= 0 {
			return fmt.Errorf("通知渠道 ID 必须为正整数")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	r.ChannelIDs = ids
	r.Name = name
	return nil
}

// validateChannel checks type-specific config requirements.
func validateChannel(ch *notify.Channel) error {
	name := strings.TrimSpace(ch.Name)
	if len(name) < 2 || len(name) > 64 {
		return fmt.Errorf("渠道名长度必须为 2-64 个字符")
	}
	ch.Name = name
	switch ch.Type {
	case "webhook":
		url := strings.TrimSpace(ch.Config["url"])
		if url == "" {
			return fmt.Errorf("webhook 渠道必须提供 url")
		}
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			return fmt.Errorf("webhook url 必须以 http:// 或 https:// 开头")
		}
	case "email":
		for _, k := range []string{"host", "port", "from", "to"} {
			if strings.TrimSpace(ch.Config[k]) == "" {
				return fmt.Errorf("邮件渠道缺少必填配置 %s", k)
			}
		}
	default:
		return fmt.Errorf("不支持的渠道类型 %q", ch.Type)
	}
	return nil
}

func alertRuleListHandler(store AlertRuleStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "alert rules store not configured")
			return
		}
		rules, err := store.ListRules(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, rules)
	}
}

func alertRuleCreateHandler(store AlertRuleStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "alert rules store not configured")
			return
		}
		var rule notify.Rule
		if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
			writeErr(w, 400, 4000, "invalid JSON body")
			return
		}
		if err := validateRule(&rule); err != nil {
			writeErr(w, 422, 4220, err.Error())
			return
		}
		if err := store.CreateRule(r.Context(), &rule); err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 201, rule)
	}
}

func alertRuleUpdateHandler(store AlertRuleStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "alert rules store not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid rule id")
			return
		}
		var rule notify.Rule
		if err := json.NewDecoder(r.Body).Decode(&rule); err != nil {
			writeErr(w, 400, 4000, "invalid JSON body")
			return
		}
		rule.ID = id
		if err := validateRule(&rule); err != nil {
			writeErr(w, 422, 4220, err.Error())
			return
		}
		if err := store.UpdateRule(r.Context(), &rule); err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, rule)
	}
}

func alertRuleDeleteHandler(store AlertRuleStore, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		if store == nil {
			writeErr(w, 501, 5000, "alert rules store not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid rule id")
			return
		}
		if err := store.DeleteRule(r.Context(), id); err != nil {
			writeDomainErr(w, err)
			return
		}
		w.WriteHeader(204)
	}
}

func notifyChannelListHandler(store NotifyChannelStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "notify channel store not configured")
			return
		}
		chans, err := store.ListChannels(r.Context(), false)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, chans)
	}
}

// channelRequest is the create/update payload; secret travels as plaintext
// over TLS and is sealed before storage (never echoed back).
type channelRequest struct {
	Name    string            `json:"name"`
	Type    string            `json:"type"`
	Config  map[string]string `json:"config"`
	Secret  string            `json:"secret"`
	Enabled bool              `json:"enabled"`
}

func notifyChannelCreateHandler(store NotifyChannelStore, seal sealFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "notify channel store not configured")
			return
		}
		var req channelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, 4000, "invalid JSON body")
			return
		}
		ch := &notify.Channel{Name: req.Name, Type: req.Type, Config: req.Config, Enabled: req.Enabled}
		if ch.Config == nil {
			ch.Config = map[string]string{}
		}
		if err := validateChannel(ch); err != nil {
			writeErr(w, 422, 4220, err.Error())
			return
		}
		if req.Secret != "" {
			sealed, err := seal(req.Secret)
			if err != nil {
				writeErr(w, 500, 5000, "encrypt secret failed: "+err.Error())
				return
			}
			ch.SecretCipher = sealed
		}
		if err := store.CreateChannel(r.Context(), ch); err != nil {
			writeDomainErr(w, err)
			return
		}
		ch.SecretCipher = nil // 响应不回显密文
		writeJSON(w, 201, ch)
	}
}

func notifyChannelUpdateHandler(store NotifyChannelStore, seal sealFn) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5000, "notify channel store not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid channel id")
			return
		}
		var req channelRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, 4000, "invalid JSON body")
			return
		}
		ch := &notify.Channel{ID: id, Name: req.Name, Type: req.Type, Config: req.Config, Enabled: req.Enabled}
		if ch.Config == nil {
			ch.Config = map[string]string{}
		}
		if err := validateChannel(ch); err != nil {
			writeErr(w, 422, 4220, err.Error())
			return
		}
		// 空 secret = 保持原凭证（编辑其他字段时不必重输密码）。
		if req.Secret != "" {
			sealed, err := seal(req.Secret)
			if err != nil {
				writeErr(w, 500, 5000, "encrypt secret failed: "+err.Error())
				return
			}
			ch.SecretCipher = sealed
		}
		if err := store.UpdateChannel(r.Context(), ch); err != nil {
			writeDomainErr(w, err)
			return
		}
		ch.SecretCipher = nil
		writeJSON(w, 200, ch)
	}
}

func notifyChannelDeleteHandler(store NotifyChannelStore, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		if store == nil {
			writeErr(w, 501, 5000, "notify channel store not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid channel id")
			return
		}
		if err := store.DeleteChannel(r.Context(), id); err != nil {
			writeDomainErr(w, err)
			return
		}
		w.WriteHeader(204)
	}
}

func notifyChannelTestHandler(store NotifyChannelStore, sender notify.ChannelSender) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil || sender == nil {
			writeErr(w, 501, 5000, "notify channels not configured")
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid channel id")
			return
		}
		chans, err := store.ListChannels(r.Context(), false)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		var target *notify.Channel
		for i := range chans {
			if chans[i].ID == id {
				target = &chans[i]
				break
			}
		}
		if target == nil {
			writeErr(w, 404, 4004, "channel not found")
			return
		}
		// ListChannels 不回传 secret：测试发送时凭证缺失，邮件渠道会以匿名
		// 方式尝试；完整凭证路径由规则命中时的分发覆盖（ChannelListEnabled）。
		msg := notify.Notification{
			Type: "test", NodeName: "-", Title: "DockOps 测试通知",
			Body: "这是一条来自 DockOps 通知渠道连通性测试的消息。", Severity: "info",
		}
		if err := sender.Send(r.Context(), *target, msg); err != nil {
			writeErr(w, 502, 5001, "channel test failed: "+err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "sent"})
	}
}

// sealFn seals a plaintext secret; nil cipher yields an error (501-style
// misconfiguration must not panic).
type sealFn func(plain string) ([]byte, error)
