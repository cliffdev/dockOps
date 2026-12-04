package rbac

import (
	"context"
	"errors"
	"sync"
)

// Permission point registry — 27 points (详细设计 §9.2 + nodes:term for the
// node-level SSH shell introduced by C7 + containers:files for container file
// upload/download + notifications:manage for alert rule / channel management,
// all added in 阶段十七).
var Perms = []string{
	"nodes:view", "nodes:edit", "nodes:delete", "nodes:test", "nodes:term",
	"containers:view", "containers:start", "containers:restart", "containers:delete", "containers:create", "containers:term", "containers:files",
	"images:view", "images:pull", "images:delete", "images:upload",
	"volumes:view", "volumes:create", "volumes:delete",
	"networks:view", "networks:create", "networks:delete",
	"monitor:view", "notifications:manage", "audit:view", "audit:export", "settings:admin",
}

// PermInfo is one permission point with its Chinese display label.
type PermInfo struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// PermGroup groups permission points by functional module for the settings
// permission matrix (模块分组 + 中文名称，单一来源：与 Perms 一同维护).
type PermGroup struct {
	Module string     `json:"module"` // 稳定模块标识（= 权限点前缀或 settings）
	Title  string     `json:"title"`  // 模块中文名
	Perms  []PermInfo `json:"perms"`
}

// PermGroups renders all 25 permission points grouped by module. Every key in
// Perms must appear exactly once (enforced by TestPermGroupsCoverPerms).
var PermGroups = []PermGroup{
	{"nodes", "节点管理", []PermInfo{
		{"nodes:view", "查看节点"}, {"nodes:edit", "新增/编辑节点"}, {"nodes:delete", "删除节点"},
		{"nodes:test", "测试节点连接"}, {"nodes:term", "节点终端"},
	}},
	{"containers", "容器管理", []PermInfo{
		{"containers:view", "查看容器"}, {"containers:start", "启动/停止容器"}, {"containers:restart", "重启容器"},
		{"containers:create", "创建容器"}, {"containers:delete", "删除容器"}, {"containers:term", "容器终端"},
		{"containers:files", "容器文件上传/下载"},
	}},
	{"images", "镜像管理", []PermInfo{
		{"images:view", "查看镜像"}, {"images:pull", "拉取镜像"}, {"images:upload", "上传/导入镜像"}, {"images:delete", "删除镜像"},
	}},
	{"volumes", "数据卷管理", []PermInfo{
		{"volumes:view", "查看数据卷"}, {"volumes:create", "创建数据卷"}, {"volumes:delete", "删除数据卷"},
	}},
	{"networks", "网络管理", []PermInfo{
		{"networks:view", "查看网络"}, {"networks:create", "创建网络"}, {"networks:delete", "删除网络"},
	}},
	{"monitor", "监控中心", []PermInfo{
		{"monitor:view", "查看监控"}, {"notifications:manage", "告警规则与通知渠道管理"},
	}},
	{"audit", "审计日志", []PermInfo{
		{"audit:view", "查看审计日志"}, {"audit:export", "导出审计日志"},
	}},
	{"settings", "系统设置", []PermInfo{
		{"settings:admin", "用户/角色/仓库管理"},
	}},
}

// RolePermMatrix maps role name → set of permission points.
// A parallel code→perms map (T2.4 Part B) keeps authorization stable when a
// role is renamed: the JWT carries the immutable role code, so existing
// sessions stay valid after a name change.
type RolePermMatrix struct {
	mu          sync.RWMutex
	perms       map[string]map[string]bool // role name → permKey → true
	permsByCode map[string]map[string]bool // role code → permKey → true
	envs        map[string]string          // role name → env scope ("" = all environments)
	envsByCode  map[string]string          // role code → env scope ("" = all environments)
}

func NewRolePermMatrix() *RolePermMatrix {
	return &RolePermMatrix{
		perms:       make(map[string]map[string]bool),
		permsByCode: make(map[string]map[string]bool),
		envs:        make(map[string]string),
		envsByCode:  make(map[string]string),
	}
}

// SetRoleEnv sets the environment scope for a role ("" = all). H17.
func (m *RolePermMatrix) SetRoleEnv(role, env string) {
	m.mu.Lock()
	m.envs[role] = env
	m.mu.Unlock()
}

// RoleEnv returns the environment scope for a role ("" = all).
func (m *RolePermMatrix) RoleEnv(role string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.envs[role]
}

// RoleEnvByCode returns the environment scope for a role identified by code
// ("" = all). T4.3.
func (m *RolePermMatrix) RoleEnvByCode(code string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.envsByCode[code]
}

// ReplaceAllWithEnv swaps the whole code→perms map and code→env map in one
// shot (used after reloadMatrix loads env_scope from the DB). T4.3.
func (m *RolePermMatrix) ReplaceAllWithEnv(permsByCode map[string][]string, envsByCode map[string]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newPerms := make(map[string]map[string]bool, len(permsByCode))
	for code, keys := range permsByCode {
		pt := make(map[string]bool, len(keys))
		for _, k := range keys {
			pt[k] = true
		}
		newPerms[code] = pt
	}
	m.permsByCode = newPerms
	newEnvs := make(map[string]string, len(envsByCode))
	for code, env := range envsByCode {
		newEnvs[code] = env
	}
	m.envsByCode = newEnvs
}

// SetRolePerms replaces all permission points for a role.
func (m *RolePermMatrix) SetRolePerms(role string, keys []string) {
	pt := make(map[string]bool)
	for _, k := range keys {
		pt[k] = true
	}
	m.mu.Lock()
	m.perms[role] = pt
	m.mu.Unlock()
}

// ReplaceAll swaps the whole matrix (used after settings-page permission
// edits so changes take effect without a restart — phase 4.3).
func (m *RolePermMatrix) ReplaceAll(role map[string][]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newPerms := make(map[string]map[string]bool, len(role))
	for rname, keys := range role {
		pt := make(map[string]bool, len(keys))
		for _, k := range keys {
			pt[k] = true
		}
		newPerms[rname] = pt
	}
	m.perms = newPerms
}

// SetRolePermsByCode replaces all permission points for a role identified by
// its stable code (T2.4 Part B).
func (m *RolePermMatrix) SetRolePermsByCode(code string, keys []string) {
	pt := make(map[string]bool)
	for _, k := range keys {
		pt[k] = true
	}
	m.mu.Lock()
	m.permsByCode[code] = pt
	m.mu.Unlock()
}

// ReplaceAllByCode swaps the whole code→perms map (used after reloadMatrix).
func (m *RolePermMatrix) ReplaceAllByCode(code map[string][]string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	newPerms := make(map[string]map[string]bool, len(code))
	for code, keys := range code {
		pt := make(map[string]bool, len(keys))
		for _, k := range keys {
			pt[k] = true
		}
		newPerms[code] = pt
	}
	m.permsByCode = newPerms
}

// HasByCode returns true if the role identified by code has the permission.
func (m *RolePermMatrix) HasByCode(code, perm string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, ok := m.permsByCode[code]
	if !ok {
		return false
	}
	return pt[perm]
}

// GetPermsByCode returns all permission keys for a role identified by code.
func (m *RolePermMatrix) GetPermsByCode(code string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, ok := m.permsByCode[code]
	if !ok {
		return nil
	}
	var out []string
	for k := range pt {
		out = append(out, k)
	}
	return out
}

// Has returns true if the role has the given permission.
func (m *RolePermMatrix) Has(role, perm string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, ok := m.perms[role]
	if !ok {
		return false
	}
	return pt[perm]
}

// GetPerms returns all permission keys for a role.
func (m *RolePermMatrix) GetPerms(role string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	pt, ok := m.perms[role]
	if !ok {
		return nil
	}
	var out []string
	for k := range pt {
		out = append(out, k)
	}
	return out
}

// SeedDefaultMatrix populates the 4-role matrix as per seed data.
func (m *RolePermMatrix) SeedDefaultMatrix() {
	m.SetRolePerms("系统管理员", Perms) // 全部注册权限点

	m.SetRolePerms("运维工程师", []string{
		"nodes:view", "nodes:edit", "nodes:delete", "nodes:test", "nodes:term",
		"containers:view", "containers:start", "containers:restart", "containers:delete", "containers:create", "containers:term", "containers:files",
		"images:view", "images:pull", "images:delete", "images:upload",
		"volumes:view", "volumes:create", "volumes:delete",
		"networks:view", "networks:create", "networks:delete",
		"monitor:view", "notifications:manage", "audit:view", "audit:export",
	})

	m.SetRolePerms("开发工程师", []string{
		"containers:view", "containers:start", "containers:restart", "containers:create", "containers:term",
		"images:view", "images:pull",
		"monitor:view",
	})
	// H17: dev engineers are confined to the dev environment (5031 otherwise).
	m.SetRoleEnv("开发工程师", "dev")

	m.SetRolePerms("只读访客", []string{
		"nodes:view", "containers:view", "images:view", "volumes:view", "networks:view", "monitor:view",
	})
}

// ErrForbidden is returned when a permission check fails.
var ErrForbidden = errors.New("forbidden: insufficient permissions")

// ErrEnvIsolated is returned when a user tries to access a node in a different env.
var ErrEnvIsolated = errors.New("env isolated: this node belongs to a different environment")

type envScopeKey struct{}

// WithEnvScope publishes the caller's environment scope ("": all) into ctx.
func WithEnvScope(ctx context.Context, env string) context.Context {
	if env == "" {
		return ctx
	}
	return context.WithValue(ctx, envScopeKey{}, env)
}

// EnvScope returns the caller's environment scope; "" means unrestricted.
func EnvScope(ctx context.Context) string {
	env, _ := ctx.Value(envScopeKey{}).(string)
	return env
}

// EnvAllowed reports whether a caller scope may touch a node env.
func EnvAllowed(scope, nodeEnv string) bool {
	return scope == "" || nodeEnv == "" || scope == nodeEnv
}
