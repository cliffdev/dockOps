package notify

import (
	"context"
	"testing"
	"time"
)

// 阶段十八：规则×渠道定向路由（027 迁移）。
// channel_ids 为空 = 全部启用渠道（向后兼容）；非空 = 只投递所选渠道。

type fakeRuleStore struct{ rules []Rule }

func (f *fakeRuleStore) ListEnabled(context.Context) ([]Rule, error) { return f.rules, nil }

// 定向规则只向指定渠道投递，未选中的启用渠道不应收到。
func TestEvaluateAndFireRoutesToSelectedChannels(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	store := &fakeChannelStore{chans: []Channel{
		{ID: 1, Name: "hook-a", Type: "webhook", Enabled: true},
		{ID: 2, Name: "hook-b", Type: "webhook", Enabled: true},
		{ID: 3, Name: "off", Type: "webhook", Enabled: false},
	}}
	sender := &recordingSender{ch: make(chan string, 4)}
	svc.SetChannelStore(store)
	svc.SetChannelSender(sender)

	rule := Rule{
		Name: "disk_targeted", Type: "disk_watermark", Op: ">=", Threshold: 80,
		Severity: "warning", SilenceMinutes: 0, Enabled: true, ChannelIDs: []int64{2},
	}
	if n := svc.EvaluateAndFire(context.Background(), rule, nil, "n1", RuleInput{DiskPct: 90}); n == nil {
		t.Fatal("规则应触发")
	}

	select {
	case name := <-sender.ch:
		if name != "hook-b" {
			t.Errorf("sent to %q, want hook-b", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("定向渠道未收到通知")
	}
	// 未选中的 hook-a 不应再收到第二条。
	select {
	case name := <-sender.ch:
		t.Errorf("unexpected extra dispatch to %q", name)
	case <-time.After(150 * time.Millisecond):
	}
}

// channel_ids 为空 → 全部启用渠道（旧行为）。
func TestEvaluateAndFireEmptyChannelIDsBroadcasts(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	store := &fakeChannelStore{chans: []Channel{
		{ID: 1, Name: "hook-a", Type: "webhook", Enabled: true},
		{ID: 2, Name: "hook-b", Type: "webhook", Enabled: true},
	}}
	sender := &recordingSender{ch: make(chan string, 4)}
	svc.SetChannelStore(store)
	svc.SetChannelSender(sender)

	rule := Rule{Name: "disk_all", Type: "disk_watermark", Op: ">=", Threshold: 80, Enabled: true}
	svc.EvaluateAndFire(context.Background(), rule, nil, "n1", RuleInput{DiskPct: 90})

	got := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case name := <-sender.ch:
			got[name] = true
		case <-time.After(2 * time.Second):
			t.Fatalf("只收到 %v，期望两个启用渠道", got)
		}
	}
	if !got["hook-a"] || !got["hook-b"] {
		t.Errorf("got = %v, want hook-a+hook-b", got)
	}
}

// 定向到已停用渠道 → 不投递（定向语义优先，不回退广播）。
func TestEvaluateAndFireSelectedDisabledChannelSkipped(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	store := &fakeChannelStore{chans: []Channel{
		{ID: 1, Name: "hook-a", Type: "webhook", Enabled: true},
		{ID: 2, Name: "off", Type: "webhook", Enabled: false},
	}}
	sender := &recordingSender{ch: make(chan string, 4)}
	svc.SetChannelStore(store)
	svc.SetChannelSender(sender)

	rule := Rule{Name: "disk_off", Type: "disk_watermark", Op: ">=", Threshold: 80, Enabled: true, ChannelIDs: []int64{2}}
	svc.EvaluateAndFire(context.Background(), rule, nil, "n1", RuleInput{DiskPct: 90})

	select {
	case name := <-sender.ch:
		t.Errorf("停用渠道不应收到通知，got %q", name)
	case <-time.After(150 * time.Millisecond):
	}
}

// 容器退出等 Emit 路径：按类型找到启用规则的渠道列表。
func TestChannelIDsForRuleTypeAndEmitRouted(t *testing.T) {
	svc := NewService(newMemRepo(), nil)
	svc.SetRuleStore(&fakeRuleStore{rules: []Rule{
		{Name: "exit_rule", Type: "container_exit", Enabled: true, ChannelIDs: []int64{2}},
	}})
	ids := svc.ChannelIDsForRuleType(context.Background(), "container_exit")
	if len(ids) != 1 || ids[0] != 2 {
		t.Errorf("ids = %v, want [2]", ids)
	}
	if ids := svc.ChannelIDsForRuleType(context.Background(), "disk_watermark"); ids != nil {
		t.Errorf("无匹配规则应返回 nil，got %v", ids)
	}

	store := &fakeChannelStore{chans: []Channel{
		{ID: 1, Name: "hook-a", Type: "webhook", Enabled: true},
		{ID: 2, Name: "hook-b", Type: "webhook", Enabled: true},
	}}
	sender := &recordingSender{ch: make(chan string, 4)}
	svc.SetChannelStore(store)
	svc.SetChannelSender(sender)
	if err := svc.EmitRouted(context.Background(), &Notification{
		Type: "container_error", NodeName: "n1", Title: "容器退出", Severity: "critical",
	}, ids); err != nil {
		t.Fatal(err)
	}
	select {
	case name := <-sender.ch:
		if name != "hook-b" {
			t.Errorf("sent to %q, want hook-b", name)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("定向渠道未收到 EmitRouted 通知")
	}
}
