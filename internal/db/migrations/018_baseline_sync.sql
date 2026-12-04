-- 基线同步（2026-12-04）：迁移目录已合并为 001/002 结构基线，但更早部署的库
-- 在 schema_migrations 里已记录版本 1..11（历史增量编号），合并后的 001/002
-- 会被跳过，导致 schema 停留在旧形态（缺 env_scope、节点规格列、ops_stat_snapshots 等）。
-- 本迁移用幂等 DO 块把旧库补齐到与 001/002 等价的最终形态；全新库执行时全部
-- 条件不成立，等价于 no-op。后续新变更从 019 起续号；018 号避开旧库已记录的 3..11 号（见 395d153 合并说明）。

-- ──────────────────────────────────────────────
-- 1. ops_roles：code / is_builtin / env_scope（历史 006/008/012 净效果）
-- ──────────────────────────────────────────────
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                   WHERE table_name='ops_roles' AND column_name='code') THEN
        ALTER TABLE ops_roles ADD COLUMN code VARCHAR(64);
    END IF;
END $$;

DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                   WHERE table_name='ops_roles' AND column_name='is_builtin') THEN
        ALTER TABLE ops_roles ADD COLUMN is_builtin BOOLEAN DEFAULT false;
    END IF;
END $$;

-- 回填角色代码（仅空值；已迁移过 008 的库不受影响）
UPDATE ops_roles SET code = CASE name
    WHEN '系统管理员' THEN 'admin'
    WHEN '运维工程师' THEN 'ops'
    WHEN '开发工程师' THEN 'dev'
    WHEN '只读访客'   THEN 'viewer'
    ELSE 'role-' || id END
WHERE code IS NULL OR code = '';

UPDATE ops_roles SET is_builtin = true
WHERE name IN ('系统管理员','运维工程师','开发工程师','只读访客') AND (is_builtin IS DISTINCT FROM true);

DO $$
BEGIN
    -- 长度约束（历史 008 净效果；约束已存在则跳过）
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'chk_ops_roles_code') THEN
        ALTER TABLE ops_roles ADD CONSTRAINT chk_ops_roles_code
            CHECK (code IS NOT NULL AND char_length(code) >= 2 AND char_length(code) <= 32);
    END IF;
    -- code 唯一（历史 008 净效果）
    IF NOT EXISTS (SELECT 1 FROM pg_indexes WHERE indexname = 'ops_roles_code_key') THEN
        -- 可能存在历史重复码，先兜底去重再建唯一索引
        UPDATE ops_roles SET code = 'role-' || id
        WHERE id IN (
            SELECT id FROM (
                SELECT id, ROW_NUMBER() OVER (PARTITION BY code ORDER BY id) AS rn
                FROM ops_roles WHERE code IS NOT NULL
            ) d WHERE d.rn > 1
        );
        CREATE UNIQUE INDEX IF NOT EXISTS ops_roles_code_key ON ops_roles (code);
    END IF;
    -- code 不可空
    IF EXISTS (SELECT 1 FROM information_schema.columns
               WHERE table_name='ops_roles' AND column_name='code' AND is_nullable='YES') THEN
        ALTER TABLE ops_roles ALTER COLUMN code SET NOT NULL;
    END IF;
END $$;

-- env_scope（历史 012 净效果）
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns
                   WHERE table_name='ops_roles' AND column_name='env_scope') THEN
        ALTER TABLE ops_roles ADD COLUMN env_scope VARCHAR(16) NOT NULL DEFAULT 'all';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ops_roles_env_scope_check') THEN
        ALTER TABLE ops_roles ADD CONSTRAINT ops_roles_env_scope_check
            CHECK (env_scope IN ('all','prod','staging','dev'));
    END IF;
END $$;

UPDATE ops_roles SET env_scope = 'dev' WHERE code = 'dev' AND env_scope = 'all';

-- ──────────────────────────────────────────────
-- 2. ops_nodes：Agent 单轨改造（历史 009/015/017 净效果）
--    规格四列 + facts_updated_at 新增；SSH 三列（ssh_port/auth_type/ssh_secret/ssh_user/host_key）删除
-- ──────────────────────────────────────────────
DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='docker_version') THEN
        ALTER TABLE ops_nodes ADD COLUMN docker_version TEXT NOT NULL DEFAULT '';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='os_name') THEN
        ALTER TABLE ops_nodes ADD COLUMN os_name TEXT NOT NULL DEFAULT '';
    END IF;
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='cpu_cores') THEN
        ALTER TABLE ops_nodes ADD COLUMN cpu_cores INTEGER NOT NULL DEFAULT 0;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='mem_total') THEN
        ALTER TABLE ops_nodes ADD COLUMN mem_total BIGINT NOT NULL DEFAULT 0;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='facts_updated_at') THEN
        ALTER TABLE ops_nodes ADD COLUMN facts_updated_at TIMESTAMPTZ;
    END IF;
    IF NOT EXISTS (SELECT 1 FROM information_schema.columns WHERE table_name='ops_nodes' AND column_name='agent_token') THEN
        ALTER TABLE ops_nodes ADD COLUMN agent_token TEXT;
    END IF;
END $$;

-- SSH 链路遗留列删除（历史 017 净效果；列不存在时跳过）
ALTER TABLE ops_nodes DROP COLUMN IF EXISTS ssh_port;
ALTER TABLE ops_nodes DROP COLUMN IF EXISTS auth_type;
ALTER TABLE ops_nodes DROP COLUMN IF EXISTS ssh_secret;
ALTER TABLE ops_nodes DROP COLUMN IF EXISTS ssh_user;
ALTER TABLE ops_nodes DROP COLUMN IF EXISTS host_key;

CREATE INDEX IF NOT EXISTS idx_ops_nodes_facts ON ops_nodes (facts_updated_at);

-- ──────────────────────────────────────────────
-- 3. ops_stat_snapshots（历史增量净效果：仪表盘「较昨日」趋势数据源）
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_stat_snapshots (
    metric   TEXT NOT NULL,
    taken_at TIMESTAMPTZ NOT NULL,
    value    BIGINT NOT NULL,
    PRIMARY KEY (metric, taken_at)
);
CREATE INDEX IF NOT EXISTS idx_ops_stat_snapshots_taken ON ops_stat_snapshots (taken_at);

-- ──────────────────────────────────────────────
-- 4. 权限点种子重放（25 点矩阵；幂等 ON CONFLICT）
--    历史上 014 只补了 nodes:term；这里整体重放确保矩阵与注册表一致
-- ──────────────────────────────────────────────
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

INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('containers:view'),('containers:start'),('containers:restart'),('containers:create'),('containers:term'),
  ('images:view'),('images:pull'),
  ('monitor:view')
) AS p(perm)
WHERE r.name = '开发工程师'
ON CONFLICT (role_id, perm_key) DO NOTHING;

INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, p.perm FROM ops_roles r
CROSS JOIN (VALUES
  ('nodes:view'),('containers:view'),('images:view'),('volumes:view'),('networks:view'),('monitor:view')
) AS p(perm)
WHERE r.name = '只读访客'
ON CONFLICT (role_id, perm_key) DO NOTHING;
