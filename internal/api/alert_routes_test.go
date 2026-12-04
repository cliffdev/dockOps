package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/notify"
)

// 阶段十七 P0-2：告警规则/通知渠道 API 契约。

type fakeRuleStore struct {
	rules     []notify.Rule
	created   *notify.Rule
	updated   *notify.Rule
	deleted   int64
	createErr error
}

func (f *fakeRuleStore) ListRules(context.Context) ([]notify.Rule, error) { return f.rules, nil }
func (f *fakeRuleStore) CreateRule(_ context.Context, r *notify.Rule) error {
	if f.createErr != nil {
		return f.createErr
	}
	f.created = r
	r.ID = 99
	return nil
}
func (f *fakeRuleStore) UpdateRule(_ context.Context, r *notify.Rule) error {
	f.updated = r
	return nil
}
func (f *fakeRuleStore) DeleteRule(_ context.Context, id int64) error { f.deleted = id; return nil }

type fakeChannelStore struct {
	chans     []notify.Channel
	created   *notify.Channel
	sealedLen int // handler 在写下响应前清空 SecretCipher，需在 Create 时快照
	deleted   int64
}

func (f *fakeChannelStore) ListChannels(context.Context, bool) ([]notify.Channel, error) {
	return f.chans, nil
}
func (f *fakeChannelStore) CreateChannel(_ context.Context, ch *notify.Channel) error {
	f.created = ch
	f.sealedLen = len(ch.SecretCipher)
	ch.ID = 7
	return nil
}
func (f *fakeChannelStore) UpdateChannel(_ context.Context, ch *notify.Channel) error {
	f.created = ch
	return nil
}
func (f *fakeChannelStore) DeleteChannel(_ context.Context, id int64) error {
	f.deleted = id
	return nil
}

type fakeSender struct{ sent bool }

func (f *fakeSender) Send(context.Context, notify.Channel, notify.Notification) error {
	f.sent = true
	return nil
}

func authHeader(t *testing.T, deps Deps, role, code string) string {
	t.Helper()
	token, err := deps.JWT.IssueAccessTokenWithCode(9, "alice", role, code)
	if err != nil {
		t.Fatal(err)
	}
	return "Bearer " + token
}

func TestAlertRoutePermMapping(t *testing.T) {
	cases := []struct{ method, path string }{
		{"GET", "/api/v1/alert-rules"},
		{"POST", "/api/v1/alert-rules"},
		{"PUT", "/api/v1/alert-rules/3"},
		{"DELETE", "/api/v1/alert-rules/3"},
		{"GET", "/api/v1/notify-channels"},
		{"POST", "/api/v1/notify-channels"},
		{"PUT", "/api/v1/notify-channels/3"},
		{"DELETE", "/api/v1/notify-channels/3"},
		{"POST", "/api/v1/notify-channels/3/test"},
	}
	for _, c := range cases {
		perm, _, _, ok := routePerm(c.method, c.path)
		if !ok || perm != "notifications:manage" {
			t.Errorf("%s %s → %q ok=%v, want notifications:manage", c.method, c.path, perm, ok)
		}
	}
}

// 阶段十八：规则定向渠道 ID 去重后落库。
func TestAlertRuleChannelIDsDeduped(t *testing.T) {
	deps := testDeps()
	store := &fakeRuleStore{}
	deps.AlertRules = store
	router := NewRouter(deps)

	body := `{"name":"disk_targeted","type":"disk_watermark","threshold":80,"severity":"warning","channel_ids":[2,1,2],"enabled":true}`
	req := httptest.NewRequest("POST", "/api/v1/alert-rules", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if store.created == nil || len(store.created.ChannelIDs) != 2 ||
		store.created.ChannelIDs[0] != 2 || store.created.ChannelIDs[1] != 1 {
		t.Errorf("channel_ids = %v, want [2 1]", store.created.ChannelIDs)
	}
	if !strings.Contains(rec.Body.String(), `"channel_ids":[2,1]`) {
		t.Errorf("响应应回显去重后的 channel_ids: %s", rec.Body.String())
	}
}

// 非法渠道 ID（0/负数）→ 422。
func TestAlertRuleRejectsInvalidChannelID(t *testing.T) {
	deps := testDeps()
	deps.AlertRules = &fakeRuleStore{}
	router := NewRouter(deps)
	req := httptest.NewRequest("POST", "/api/v1/alert-rules",
		strings.NewReader(`{"name":"bad_channel","type":"disk_watermark","threshold":80,"channel_ids":[0],"enabled":true}`))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Errorf("status = %d, want 422", rec.Code)
	}
}

func TestAlertRuleCreateValidatesAndPersists(t *testing.T) {	deps := testDeps()
	store := &fakeRuleStore{}
	deps.AlertRules = store
	router := NewRouter(deps)

	body := `{"name":"cpu_high_90","type":"cpu_high","op":">=","threshold":90,"duration_minutes":5,"severity":"critical","silence_minutes":30,"enabled":true}`
	req := httptest.NewRequest("POST", "/api/v1/alert-rules", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if store.created == nil || store.created.Type != "cpu_high" || store.created.DurationMinutes != 5 {
		t.Errorf("created = %+v", store.created)
	}
}

func TestAlertRuleRejectsUnknownType(t *testing.T) {
	deps := testDeps()
	deps.AlertRules = &fakeRuleStore{}
	router := NewRouter(deps)
	req := httptest.NewRequest("POST", "/api/v1/alert-rules", strings.NewReader(`{"name":"bad","type":"nope","threshold":1,"enabled":true}`))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Errorf("status = %d, want 422", rec.Code)
	}
}

func TestAlertRuleNameConflictMaps409(t *testing.T) {
	deps := testDeps()
	deps.AlertRules = &fakeRuleStore{createErr: notify.ErrNameExists}
	router := NewRouter(deps)
	req := httptest.NewRequest("POST", "/api/v1/alert-rules", strings.NewReader(`{"name":"dup","type":"disk_watermark","threshold":80,"enabled":true}`))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 409 {
		t.Errorf("status = %d, want 409", rec.Code)
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if code, _ := resp["code"].(float64); int(code) != 4095 {
		t.Errorf("code = %v, want 4095", resp["code"])
	}
}

func TestAlertRuleDeleteRequiresConfirm(t *testing.T) {
	deps := testDeps()
	store := &fakeRuleStore{}
	deps.AlertRules = store
	router := NewRouter(deps)
	req := httptest.NewRequest("DELETE", "/api/v1/alert-rules/3", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("status = %d, want 403 (确认令牌缺失)", rec.Code)
	}
	if store.deleted != 0 {
		t.Error("无确认令牌时不应删除")
	}
}

func TestNotifyChannelCreateSealsSecretAndHidesIt(t *testing.T) {
	deps := testDeps()
	// 测试用可逆的 fake seal：记录调用并返回可识别密文
	deps.Cipher = nil
	store := &fakeChannelStore{}
	deps.NotifyChannels = store
	router := NewRouter(deps)

	// deps.Cipher 为 nil 时带 secret 必须 500 而不是 panic
	body := `{"name":"hook","type":"webhook","config":{"url":"https://example.com/hook"},"secret":"tok","enabled":true}`
	req := httptest.NewRequest("POST", "/api/v1/notify-channels", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 500 {
		t.Fatalf("nil cipher status = %d, want 500", rec.Code)
	}
	if store.created != nil {
		t.Error("加密失败不应落库")
	}

	// 注入真实 cipher 后成功，响应不含密文
	deps.Cipher = testCipher(t)
	router = NewRouter(deps)
	req = httptest.NewRequest("POST", "/api/v1/notify-channels", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if store.created == nil || store.sealedLen == 0 {
		t.Error("secret 未加密落库")
	}
	if strings.Contains(rec.Body.String(), "tok") {
		t.Error("响应回显了明文 secret")
	}
}

func TestNotifyChannelValidation(t *testing.T) {
	deps := testDeps()
	deps.Cipher = testCipher(t)
	deps.NotifyChannels = &fakeChannelStore{}
	router := NewRouter(deps)
	// 邮件渠道缺少 to → 422
	body := `{"name":"mail","type":"email","config":{"host":"smtp","port":"587","from":"a@b.c"},"enabled":true}`
	req := httptest.NewRequest("POST", "/api/v1/notify-channels", strings.NewReader(body))
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 422 {
		t.Errorf("status = %d, want 422", rec.Code)
	}
}

func TestNotifyAdminRoutesForbiddenForViewer(t *testing.T) {
	deps := testDeps()
	deps.AlertRules = &fakeRuleStore{}
	deps.NotifyChannels = &fakeChannelStore{}
	router := NewRouter(deps)
	req := httptest.NewRequest("GET", "/api/v1/alert-rules", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "只读访客", "viewer"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 403 {
		t.Errorf("viewer status = %d, want 403", rec.Code)
	}
}

func TestNotifyChannelTestSends(t *testing.T) {
	deps := testDeps()
	sender := &fakeSender{}
	deps.NotifySender = sender
	deps.NotifyChannels = &fakeChannelStore{chans: []notify.Channel{
		{ID: 5, Name: "hook", Type: "webhook", Config: map[string]string{"url": "https://x"}, Enabled: true},
	}}
	router := NewRouter(deps)
	req := httptest.NewRequest("POST", "/api/v1/notify-channels/5/test", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 200 || !sender.sent {
		t.Errorf("status=%d sent=%v, want 200/true", rec.Code, sender.sent)
	}

	// 不存在的渠道 → 404
	req = httptest.NewRequest("POST", "/api/v1/notify-channels/99/test", nil)
	req.Header.Set("Authorization", authHeader(t, deps, "系统管理员", "admin"))
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != 404 {
		t.Errorf("missing channel status = %d, want 404", rec.Code)
	}
}

// testCipher builds a valid AES-256-GCM cipher for handler tests.
func testCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	c, err := crypto.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

var _ = errors.Is
