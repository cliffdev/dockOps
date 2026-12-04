package notify

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/smtp"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P0-2：告警规则扩展与通知渠道分发。

func TestRuleMatchesOpDirection(t *testing.T) {
	gt := Rule{Type: "cpu_high", Op: ">=", Threshold: 80, Severity: "warning", Enabled: true}
	lt := Rule{Type: "mem_high", Op: "<=", Threshold: 10, Severity: "warning", Enabled: true}

	if n := EvaluateInput(gt, "n1", RuleInput{CPUPct: 85}); n == nil || n.Type != "cpu_high" {
		t.Errorf("cpu 85%% with >=80 should fire, got %+v", n)
	}
	if n := EvaluateInput(gt, "n1", RuleInput{CPUPct: 79}); n != nil {
		t.Errorf("cpu 79%% should not fire, got %+v", n)
	}
	if n := EvaluateInput(lt, "n1", RuleInput{MemPct: 5}); n == nil || n.Type != "mem_high" {
		t.Errorf("mem 5%% with <=10 should fire, got %+v", n)
	}
	if n := EvaluateInput(lt, "n1", RuleInput{MemPct: 50}); n != nil {
		t.Errorf("mem 50%% should not fire, got %+v", n)
	}
}

func TestRuleSeverityFromDefinition(t *testing.T) {
	r := Rule{Type: "disk_watermark", Op: ">=", Threshold: 80, Severity: "critical", Enabled: true}
	n := EvaluateInput(r, "n1", RuleInput{DiskPct: 90})
	if n == nil || n.Severity != "critical" {
		t.Fatalf("severity = %+v, want critical", n)
	}
}

// duration_minutes：首次命中只记起点，未满时长不触发；满时长后触发一次。
func TestEvaluateAndFireDuration(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	rule := Rule{Name: "cpu_keep_high", Type: "cpu_high", Op: ">=", Threshold: 80,
		DurationMinutes: 5, Severity: "warning", SilenceMinutes: 0, Enabled: true}
	ctx := context.Background()

	if n := svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{CPUPct: 90}); n != nil {
		t.Fatal("首次命中不应触发（duration 未满）")
	}
	// 模拟 5 分钟前开始命中
	svc.mu.Lock()
	svc.hits["cpu_keep_high:n1"] = time.Now().Add(-6 * time.Minute)
	svc.mu.Unlock()
	if n := svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{CPUPct: 90}); n == nil {
		t.Fatal("持续 6 分钟应触发")
	}
	// 条件恢复后状态清空
	_ = svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{CPUPct: 10})
	svc.mu.Lock()
	_, seen := svc.hits["cpu_keep_high:n1"]
	svc.mu.Unlock()
	if seen {
		t.Error("条件恢复后命中状态应清空")
	}
}

// silence_minutes：触发后窗口内不再重复，窗口过后可再次触发。
func TestEvaluateAndFireSilence(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	rule := Rule{Name: "disk_high", Type: "disk_watermark", Op: ">=", Threshold: 80,
		Severity: "warning", SilenceMinutes: 60, Enabled: true}
	ctx := context.Background()

	if n := svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{DiskPct: 90}); n == nil {
		t.Fatal("首次应触发")
	}
	if n := svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{DiskPct: 90}); n != nil {
		t.Fatal("静默窗口内不应重复触发")
	}
	// 静默窗口已过
	svc.mu.Lock()
	svc.lastFired["disk_high:n1"] = time.Now().Add(-61 * time.Minute)
	svc.mu.Unlock()
	if n := svc.EvaluateAndFire(ctx, rule, nil, "n1", RuleInput{DiskPct: 90}); n == nil {
		t.Fatal("静默窗口过后应再次触发")
	}
}

func TestEvaluateAndFireDisabledRule(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	rule := Rule{Name: "off", Type: "disk_watermark", Op: ">=", Threshold: 1, Enabled: false}
	if n := svc.EvaluateAndFire(context.Background(), rule, nil, "n1", RuleInput{DiskPct: 99}); n != nil {
		t.Error("停用规则不应触发")
	}
}

// 渠道分发：规则触发后，启用的渠道收到同一通知（站内 + 外部）。
func TestFireDispatchesToEnabledChannels(t *testing.T) {
	repo := newMemRepo()
	svc := NewService(repo, nil)
	store := &fakeChannelStore{chans: []Channel{
		{ID: 1, Name: "hook", Type: "webhook", Enabled: true},
		{ID: 2, Name: "off", Type: "webhook", Enabled: false},
	}}
	sender := &recordingSender{ch: make(chan string, 4)}
	svc.SetChannelStore(store)
	svc.SetChannelSender(sender)

	svc.createAndDispatch(context.Background(), &Notification{Type: "disk_watermark", NodeName: "n1", Title: "t", Severity: "warning"}, nil)

	select {
	case name := <-sender.ch:
		if name != "hook" {
			t.Errorf("sent to %q, want only enabled hook", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("channel was not dispatched")
	}
	if len(repo.items) != 1 {
		t.Errorf("in-site notifications = %d, want 1", len(repo.items))
	}
}

type fakeChannelStore struct{ chans []Channel }

func (f *fakeChannelStore) ChannelListEnabled(context.Context) ([]Channel, error) {
	var out []Channel
	for _, c := range f.chans {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

type recordingSender struct {
	mu sync.Mutex
	ch chan string
}

func (r *recordingSender) Send(_ context.Context, ch Channel, _ Notification) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case r.ch <- ch.Name:
	default:
	}
	return nil
}

// Webhook：POST JSON 字段齐全；Bearer secret 从密文解密后发送。
func TestWebhookSenderPostsJSONWithBearer(t *testing.T) {
	cipher, err := crypto.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := cipher.Seal([]byte("s3cret"))

	var gotAuth string
	var gotPayload map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	sender := &WebhookSender{Cipher: cipher}
	err = sender.Send(context.Background(), Channel{
		Name: "hook", Type: "webhook",
		Config:       map[string]string{"url": srv.URL},
		SecretCipher: sealed,
	}, Notification{Type: "disk_watermark", NodeName: "n1", Title: "磁盘告警", Body: "85%", Severity: "warning"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotAuth != "Bearer s3cret" {
		t.Errorf("auth = %q, want Bearer s3cret", gotAuth)
	}
	if gotPayload["title"] != "磁盘告警" || gotPayload["node"] != "n1" || gotPayload["severity"] != "warning" {
		t.Errorf("payload = %v", gotPayload)
	}
}

// Email：SMTP 消息头含收件人与 UTF-8 主题；PlainAuth 使用解密后的密码。
func TestEmailSenderBuildsMessage(t *testing.T) {
	cipher, _ := crypto.New(make([]byte, 32))
	sealed, _ := cipher.Seal([]byte("mailpass"))

	var gotAddr, gotFrom string
	var gotTo []string
	var gotMsg []byte
	var gotAuth smtp.Auth
	sender := &EmailSender{Cipher: cipher, SendMail: func(addr string, a smtp.Auth, from string, to []string, msg []byte) error {
		gotAddr, gotAuth, gotFrom, gotTo, gotMsg = addr, a, from, to, msg
		return nil
	}}
	err := sender.Send(context.Background(), Channel{
		Name: "mail", Type: "email",
		Config: map[string]string{
			"host": "smtp.example.com", "port": "587",
			"from": "dockops@example.com", "to": "ops@example.com, sre@example.com",
			"username": "dockops",
		},
		SecretCipher: sealed,
	}, Notification{Type: "disk_watermark", NodeName: "n1", Title: "磁盘告警", Body: "85%", Severity: "warning"})
	if err != nil {
		t.Fatalf("send: %v", err)
	}
	if gotAddr != "smtp.example.com:587" {
		t.Errorf("addr = %q", gotAddr)
	}
	if gotFrom != "dockops@example.com" || len(gotTo) != 2 {
		t.Errorf("from/to = %q/%v", gotFrom, gotTo)
	}
	if gotAuth == nil {
		t.Error("缺少 PlainAuth（username 已配置）")
	}
	msg := string(gotMsg)
	if !strings.Contains(msg, "To: ops@example.com, sre@example.com") {
		t.Errorf("邮件头缺收件人: %s", msg)
	}
	if !strings.Contains(msg, "Subject: =?UTF-8?B?") {
		t.Errorf("主题未做 RFC2047 编码: %s", msg)
	}
}

// 真实 PG：规则/渠道 CRUD 与启用列表。无 DSN 时跳过。
func TestAlertRulesAndChannelsPG(t *testing.T) {
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		t.Skip("DOCKOPS_DB_DSN not set; PG integration test")
	}
	ctx := context.Background()
	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	repo := &SQLRepo{Pool: pool}

	rule := &Rule{Name: "test_cpu_rule_十七", Type: "cpu_high", Op: ">=", Threshold: 85,
		DurationMinutes: 3, Severity: "critical", SilenceMinutes: 30, Enabled: true}
	if err := repo.CreateRule(ctx, rule); err != nil {
		t.Fatal(err)
	}
	defer repo.DeleteRule(ctx, rule.ID)
	if rule.ID == 0 {
		t.Fatal("CreateRule 未回填 ID")
	}
	rules, err := repo.ListEnabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, r := range rules {
		if r.ID == rule.ID && r.DurationMinutes == 3 && r.Severity == "critical" {
			found = true
		}
	}
	if !found {
		t.Error("ListEnabled 未返回新建规则")
	}

	ch := &Channel{Name: "test-hook-十七", Type: "webhook",
		Config: map[string]string{"url": "https://example.invalid/hook"}, Enabled: true}
	if err := repo.CreateChannel(ctx, ch); err != nil {
		t.Fatal(err)
	}
	defer repo.DeleteChannel(ctx, ch.ID)
	enabled, err := repo.ChannelListEnabled(ctx)
	if err != nil {
		t.Fatal(err)
	}
	ok := false
	for _, c := range enabled {
		if c.ID == ch.ID && c.Config["url"] == "https://example.invalid/hook" {
			ok = true
		}
	}
	if !ok {
		t.Error("ChannelListEnabled 未返回新建渠道")
	}
	// 名称冲突 → sentinel
	if err := repo.CreateChannel(ctx, &Channel{Name: ch.Name, Type: "webhook", Config: map[string]string{"url": "https://x"}, Enabled: true}); err != ErrNameExists {
		t.Errorf("重复名称 = %v, want ErrNameExists", err)
	}
}
