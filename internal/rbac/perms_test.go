package rbac

import (
	"testing"
)

func TestPermsCount(t *testing.T) {
	// 27 points: 详细设计 9.2's 24 + nodes:term (node-level SSH shell, C7)
	// + containers:files (容器文件上传/下载, 阶段十七)
	// + notifications:manage (告警规则与通知渠道管理, 阶段十七).
	if len(Perms) != 27 {
		t.Errorf("len(Perms) = %d, want 27", len(Perms))
	}
}

func TestSeedDefaultMatrix(t *testing.T) {
	m := NewRolePermMatrix()
	m.SeedDefaultMatrix()

	// 系统管理员 has all 27
	if len(m.GetPerms("系统管理员")) != 27 {
		t.Errorf("系统-admin should have 27 perms, got %d", len(m.GetPerms("系统管理员")))
	}

	// 运维工程师 has 26 (27 minus settings:admin)
	if len(m.GetPerms("运维工程师")) != 26 {
		t.Errorf("运维 should have 26 perms, got %d", len(m.GetPerms("运维工程师")))
	}

	// 开发工程师 has 8
	if len(m.GetPerms("开发工程师")) != 8 {
		t.Errorf("开发 should have 8 perms, got %d", len(m.GetPerms("开发工程师")))
	}

	// 只读访客 has 6
	if len(m.GetPerms("只读访客")) != 6 {
		t.Errorf("只读 should have 6 perms, got %d", len(m.GetPerms("只读访客")))
	}
}

func TestHasPermission(t *testing.T) {
	m := NewRolePermMatrix()
	m.SeedDefaultMatrix()

	if !m.Has("系统管理员", "settings:admin") {
		t.Error("系统-admin should have settings:admin")
	}
	if m.Has("运维工程师", "settings:admin") {
		t.Error("运维 should NOT have settings:admin")
	}
	if m.Has("开发工程师", "nodes:edit") {
		t.Error("开发 should NOT have nodes:edit")
	}
	if !m.Has("只读访客", "containers:view") {
		t.Error("只读 should have containers:view")
	}
	if m.Has("只读访客", "containers:start") {
		t.Error("只读 should NOT have containers:start")
	}
	// C7: node-level SSH shell is ops-only.
	if !m.Has("运维工程师", "nodes:term") {
		t.Error("运维 should have nodes:term (node shell)")
	}
	if m.Has("开发工程师", "nodes:term") {
		t.Error("开发 should NOT have nodes:term (node shell)")
	}
	if m.Has("只读访客", "nodes:term") {
		t.Error("只读 should NOT have nodes:term (node shell)")
	}
}

func TestUnknownRole(t *testing.T) {
	m := NewRolePermMatrix()
	m.SeedDefaultMatrix()
	if m.Has("nonexistent", "nodes:view") {
		t.Error("unknown role should have no permissions")
	}
}

func TestSetRolePermsOverride(t *testing.T) {
	m := NewRolePermMatrix()
	m.SetRolePerms("test", []string{"a", "b"})
	if !m.Has("test", "a") {
		t.Error("should have 'a'")
	}
	m.SetRolePerms("test", []string{"c"})
	if m.Has("test", "a") {
		t.Error("should NOT have 'a' after override")
	}
	if !m.Has("test", "c") {
		t.Error("should have 'c'")
	}
}

// T2.4 Part B: role code is a stable identifier — renaming a role must not
// invalidate existing sessions. The matrix keeps a parallel code→perms map.
func TestHasByCode(t *testing.T) {
	m := NewRolePermMatrix()
	m.SetRolePermsByCode("admin", []string{"settings:admin", "nodes:view"})
	if !m.HasByCode("admin", "settings:admin") {
		t.Error("HasByCode(admin, settings:admin) = false, want true")
	}
	if m.HasByCode("admin", "containers:delete") {
		t.Error("HasByCode(admin, containers:delete) = true, want false")
	}
	if m.HasByCode("nonexistent", "nodes:view") {
		t.Error("unknown code should have no permissions")
	}
}

func TestReplaceAllByCode(t *testing.T) {
	m := NewRolePermMatrix()
	m.SetRolePermsByCode("ops", []string{"nodes:view"})
	if !m.HasByCode("ops", "nodes:view") {
		t.Fatal("seed failed")
	}
	// ReplaceAllByCode swaps the whole code→perms map.
	m.ReplaceAllByCode(map[string][]string{
		"dev": {"containers:view"},
	})
	if m.HasByCode("ops", "nodes:view") {
		t.Error("old code should be gone after ReplaceAllByCode")
	}
	if !m.HasByCode("dev", "containers:view") {
		t.Error("new code should have containers:view")
	}
}

// H17: 开发工程师 is scoped to dev; everyone else is unrestricted.
func TestRoleEnvScope(t *testing.T) {
	m := NewRolePermMatrix()
	m.SeedDefaultMatrix()
	if got := m.RoleEnv("开发工程师"); got != "dev" {
		t.Errorf("开发工程师 env = %q, want dev", got)
	}
	if got := m.RoleEnv("系统管理员"); got != "" {
		t.Errorf("系统管理员 env = %q, want unrestricted", got)
	}
	if EnvAllowed("dev", "prod") {
		t.Error("dev scope must not allow prod nodes")
	}
	if !EnvAllowed("", "prod") || !EnvAllowed("dev", "dev") {
		t.Error("unrestricted/same-env must be allowed")
	}
}

// PermGroups 必须恰好覆盖全部注册权限点（无遗漏、无重复），且每个点都有中文名。
func TestPermGroupsCoverPerms(t *testing.T) {
	seen := map[string]bool{}
	for _, g := range PermGroups {
		for _, p := range g.Perms {
			if seen[p.Key] {
				t.Errorf("perm %q appears twice in PermGroups", p.Key)
			}
			seen[p.Key] = true
			if p.Label == "" {
				t.Errorf("perm %q has empty label", p.Key)
			}
		}
	}
	for _, k := range Perms {
		if !seen[k] {
			t.Errorf("perm %q missing from PermGroups", k)
		}
	}
	if len(seen) != len(Perms) {
		t.Errorf("PermGroups covers %d keys, want %d", len(seen), len(Perms))
	}
}
