-- DockOps v1.0.0 基线 seed：4 内置角色、25 权限点矩阵、初始管理员、内置告警规则
-- 权限点清单与 internal/rbac/perms.go 注册表保持一致，详见 architecture.md §5

-- ──────────────────────────────────────────────
-- Roles（code 唯一，内置角色代码不可修改；env_scope 为环境级 RBAC 范围）
-- 幂等：ON CONFLICT 跳过已存在种子，重放不报错（与迁移硬约束一致）
-- ──────────────────────────────────────────────
INSERT INTO ops_roles (name, code, descr, color, is_builtin, env_scope) VALUES
('系统管理员', 'admin',  '拥有平台全部模块的管理与审批权限', '#722ed1', true, 'all'),
('运维工程师', 'ops',    '节点/容器/镜像/网络的完整操作权限', '#1677ff', true, 'all'),
('开发工程师', 'dev',    '容器与镜像操作，仅限开发环境节点', '#13c2c2', true, 'dev'),
('只读访客',   'viewer', '仅可查看各资源列表与监控图表',     '#8c8c8c', true, 'all')
ON CONFLICT (name) DO NOTHING;

-- 历史增量 012 的净效果：开发工程师范围为 dev（仅当仍在默认值时补写）
UPDATE ops_roles SET env_scope = 'dev' WHERE code = 'dev' AND env_scope = 'all';

-- ──────────────────────────────────────────────
-- Permission point registry（25 points）
-- ──────────────────────────────────────────────
-- 系统管理员: 全部 25 个权限点
INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('nodes:view'),('nodes:edit'),('nodes:delete'),('nodes:test'),('nodes:term'),
  ('containers:view'),('containers:start'),('containers:restart'),('containers:delete'),('containers:create'),('containers:term'),
  ('images:view'),('images:pull'),('images:delete'),('images:upload'),
  ('volumes:view'),('volumes:create'),('volumes:delete'),
  ('networks:view'),('networks:create'),('networks:delete'),
  ('monitor:view'),('audit:view'),('audit:export'),('settings:admin')
) AS p(perm)
WHERE r.name = '系统管理员'
ON CONFLICT (role_id, perm_key) DO NOTHING;

-- 运维工程师: all except settings:admin（24 点）
INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('nodes:view'),('nodes:edit'),('nodes:delete'),('nodes:test'),('nodes:term'),
  ('containers:view'),('containers:start'),('containers:restart'),('containers:delete'),('containers:create'),('containers:term'),
  ('images:view'),('images:pull'),('images:delete'),('images:upload'),
  ('volumes:view'),('volumes:create'),('volumes:delete'),
  ('networks:view'),('networks:create'),('networks:delete'),
  ('monitor:view'),('audit:view'),('audit:export')
) AS p(perm)
WHERE r.name = '运维工程师'
ON CONFLICT (role_id, perm_key) DO NOTHING;

-- 开发工程师: containers/view/start/restart/create/term + images/view/pull + monitor:view (dev env only)
INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('containers:view'),('containers:start'),('containers:restart'),('containers:create'),('containers:term'),
  ('images:view'),('images:pull'),
  ('monitor:view')
) AS p(perm)
WHERE r.name = '开发工程师'
ON CONFLICT (role_id, perm_key) DO NOTHING;

-- 只读访客: view-only points
INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('nodes:view'),('containers:view'),('images:view'),('volumes:view'),('networks:view'),('monitor:view')
) AS p(perm)
WHERE r.name = '只读访客'
ON CONFLICT (role_id, perm_key) DO NOTHING;

-- ──────────────────────────────────────────────
-- Admin user（初始密码由部署方经改密流程重置；role_id 直接挂系统管理员）
-- 历史增量 010 的净效果：已存在的旧 admin 补挂系统管理员（仅当 role_id 为空）
-- ──────────────────────────────────────────────
INSERT INTO ops_users (name, email, password_hash, role_id, enabled)
VALUES ('管理员', 'admin@dockops.local',
        '$2a$10$dMgl48XHHvYyzXBKgDM5LeFwFefsyqkXdcBJmdD/Fk9qssp7bDW9m',
        (SELECT id FROM ops_roles WHERE code = 'admin'), true)
ON CONFLICT (email) DO NOTHING;

UPDATE ops_users SET role_id = (SELECT id FROM ops_roles WHERE code = 'admin')
 WHERE email = 'admin@dockops.local' AND role_id IS NULL;

-- ──────────────────────────────────────────────
-- Built-in alert rules（规则引擎 v1 出厂两条；更多经管理页添加）
-- ──────────────────────────────────────────────
INSERT INTO ops_alert_rules (name, type, threshold, enabled) VALUES
('node_offline_24h', 'node_offline', 24, true),
('disk_watermark_80', 'disk_watermark', 80, true)
ON CONFLICT (name) DO NOTHING;
