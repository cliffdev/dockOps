package container

import (
	"context"
	"fmt"
	"testing"
)

// M16：容器列表必须支持 per_page，否则前端的每页条数选择与上下页都无效。
func TestListHonorsPerPage(t *testing.T) {
	gw := newFakeGateway()
	gw.nodes = []int64{1}
	gw.containers = map[int64]map[string][]Row{1: {}}
	for i := 0; i < 20; i++ {
		id := fmt.Sprintf("c%02d", i)
		// 用不同 Created 保证排序稳定，最新在前。
		gw.containers[1][id] = []Row{{ID: id, Name: id, Status: "Up 1 hour", Created: fmt.Sprintf("2026-11-%02dT08:00:00Z", i+1)}}
	}
	svc := NewService(gw, &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1} })

	res, err := svc.List(context.Background(), ListFilter{Page: 1, PerPage: 5})
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(res.Items) != 5 {
		t.Errorf("每页条数 = %d, want 5（per_page 未生效）", len(res.Items))
	}
	if res.Pages != 4 {
		t.Errorf("总页数 = %d, want 4（20 条 / 每页 5）", res.Pages)
	}
}

// 默认值：未传 per_page 时沿用服务默认页大小，非法值不应放大到无界。
func TestListPerPageDefaultsAndCaps(t *testing.T) {
	svc := NewService(newFakeGateway(), &memStore{drafts: map[int64]*Draft{}}, func() []int64 { return []int64{1, 2} })

	res, err := svc.List(context.Background(), ListFilter{Page: 1})
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if len(res.Items) > svc.PageSize {
		t.Errorf("默认页大小 = %d, 超过服务默认 %d", len(res.Items), svc.PageSize)
	}

	res, err = svc.List(context.Background(), ListFilter{Page: 1, PerPage: 10000})
	if err != nil {
		t.Fatalf("List 失败: %v", err)
	}
	if res.Pages > 1 && len(res.Items) > 100 {
		t.Errorf("per_page 上限失效：返回 %d 条", len(res.Items))
	}
}
