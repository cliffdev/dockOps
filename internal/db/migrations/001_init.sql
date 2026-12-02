-- DockOps v1.0.0 基线 schema（001–017 历史增量合并后的净效果）
-- 所有表前缀 ops_，避开 SQL 保留字（descr、occurred_at、ops_users）
--
-- 版本说明：
--   本文件是 1.0.0 的结构基线：直接建出历史增量（加列、删列、删 SSH 链路）
--   之后的最终表结构，不保留中间形态。后续变更按 003 起续号新增增量文件。
--   已存在的旧库（跑过历史 001–017）版本号 1/2 已记录在 schema_migrations，
--   会被跳过，不受影响。
--
-- 执行顺序注意：
--   1) 外键依赖决定建表顺序（被引用表先建）：
--        ops_roles → ops_users (role_id)、ops_nodes → ops_container_drafts、
--        ops_nodes → ops_notifications
--   2) 若手工一次性执行本文件，必须整体执行，不可拆分；
--      若分批执行，请按文件内分节顺序逐节执行。
--
-- 表清单与字段说明：
--   ops_roles / ops_role_perm   RBAC 角色与权限点（25 个权限点）
--   ops_users                   平台用户（role_id 可空，NULL 按只读访客处理）
--   ops_nodes                   Agent 接入的 Docker 节点（host 由 agent 上报，可为空）
--   ops_container_drafts        创建容器向导的保存草稿（PUT /drafts，步骤 1-3）
--   ops_audit_records           审计日志（按月分区，180 天滚删，含 duration_ms）
--   ops_notifications           通知中心队列（规则引擎产出）
--   ops_alert_rules             告警规则（规则引擎评估）
--   ops_registries              镜像仓库凭证（AES-256-GCM 加密）
--   ops_stat_snapshots          资源计数快照（仪表盘「较昨日」趋势）

-- ──────────────────────────────────────────────
-- 1. Roles / role_perm（RBAC 角色，先于 users 建：users.role_id 引用）
--    说明：code 唯一且内置角色代码不可修改（is_builtin 锁定）；
--    env_scope 为环境级 RBAC 范围（R-IAM-08），持久化避免重启丢失
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_roles (
    id         BIGSERIAL PRIMARY KEY,
    name       VARCHAR(64) UNIQUE NOT NULL,              -- 系统管理员/运维工程师/开发工程师/只读访客
    code       VARCHAR(64) NOT NULL UNIQUE,              -- 角色代码（唯一；内置角色代码不可修改）
    descr      TEXT,                                     -- 角色说明（避开保留字 desc）
    color      VARCHAR(16),                              -- 前端标签色
    is_builtin BOOLEAN NOT NULL DEFAULT false,            -- 内置角色（代码锁定）
    env_scope  VARCHAR(16) NOT NULL DEFAULT 'all',        -- all|prod|staging|dev（环境级 RBAC 范围）
    CONSTRAINT chk_ops_roles_code CHECK (char_length(code) >= 2 AND char_length(code) <= 32),
    CONSTRAINT ops_roles_env_scope_check CHECK (env_scope IN ('all','prod','staging','dev'))
);

COMMENT ON TABLE ops_roles IS 'RBAC 角色：内置 4 角色 + 自定义角色；code 唯一且内置角色代码不可修改；env_scope 为环境级 RBAC 范围';
COMMENT ON COLUMN ops_roles.id IS '角色 ID，自增主键';
COMMENT ON COLUMN ops_roles.name IS '角色展示名，唯一（系统管理员/运维工程师/开发工程师/只读访客）';
COMMENT ON COLUMN ops_roles.code IS '角色代码，唯一，长度 2-32；内置角色代码不可修改';
COMMENT ON COLUMN ops_roles.descr IS '角色说明（列名避开保留字 desc）';
COMMENT ON COLUMN ops_roles.color IS '前端标签色，如 #722ed1';
COMMENT ON COLUMN ops_roles.is_builtin IS '是否内置角色：内置角色代码锁定、不可删除';
COMMENT ON COLUMN ops_roles.env_scope IS '环境级 RBAC 范围：all|prod|staging|dev；开发工程师=dev，其余=all';

-- role → 权限点对照表（主键 role_id+perm_key，角色删则级联清映射）
CREATE TABLE IF NOT EXISTS ops_role_perm (
    role_id   BIGINT NOT NULL REFERENCES ops_roles(id) ON DELETE CASCADE,
    perm_key  VARCHAR(64) NOT NULL,                       -- 权限点，如 nodes:edit
    PRIMARY KEY (role_id, perm_key)
);

COMMENT ON TABLE ops_role_perm IS '角色→权限点对照表：主键 (role_id, perm_key)，角色删除时级联清理授权';
COMMENT ON COLUMN ops_role_perm.role_id IS '角色 ID（外键 ops_roles.id，ON DELETE CASCADE）';
COMMENT ON COLUMN ops_role_perm.perm_key IS '权限点标识（与 internal/rbac/perms.go 注册表保持一致，共 25 点）';

-- ──────────────────────────────────────────────
-- 2. Users
--    说明：pluralized 避免保留字 user；password_hash 为 bcrypt cost=10；
--    totp_secret 为 AES-256-GCM 密文（主密钥来自 DOCKOPS_MASTER_KEY）；
--    role_id 可空：登录与设置查询把 NULL 按只读访客处理（LEFT JOIN + COALESCE）
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_users (
    id            BIGSERIAL PRIMARY KEY,
    name          VARCHAR(64) NOT NULL,                 -- 展示名
    email         VARCHAR(128) UNIQUE NOT NULL,         -- 登录账号
    password_hash TEXT NOT NULL,                        -- bcrypt($2a$10$…)
    totp_secret   BYTEA,                                -- AES-256-GCM 密文，无 2FA 则为 NULL
    role_id       BIGINT REFERENCES ops_roles(id),      -- 角色赋值；NULL 视为只读访客
    enabled       BOOLEAN NOT NULL DEFAULT true,        -- 停用账号不可登录
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_users IS '平台用户：登录账号为 email；role_id 为空时按只读访客处理（LEFT JOIN + COALESCE）';
COMMENT ON COLUMN ops_users.id IS '用户 ID，自增主键';
COMMENT ON COLUMN ops_users.name IS '展示名';
COMMENT ON COLUMN ops_users.email IS '登录账号，唯一';
COMMENT ON COLUMN ops_users.password_hash IS '密码哈希，bcrypt cost=10（$2a$10$…）';
COMMENT ON COLUMN ops_users.totp_secret IS 'TOTP 密钥，AES-256-GCM 密文（主密钥来自 DOCKOPS_MASTER_KEY）；未启用 2FA 为 NULL';
COMMENT ON COLUMN ops_users.role_id IS '角色 ID（外键 ops_roles.id）；NULL 视为只读访客';
COMMENT ON COLUMN ops_users.enabled IS '账号启用状态：false 停用不可登录';
COMMENT ON COLUMN ops_users.created_at IS '创建时间';

-- ──────────────────────────────────────────────
-- 3. Nodes（Agent 出站 WS 接入，无 SSH 链路）
--    说明：host 由 agent 连接时上报来源地址，接入前为空；
--    agent_token 为节点接入凭证（POST /nodes/{id}/rotate-token 可重置）；
--    host 规格 4 列 + facts_updated_at 来自 Docker Engine GET /info 采集，
--    采集失败不影响节点可用性；status 由心跳任务维护，不接受用户写入；
--    env 是环境级 RBAC 落点
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_nodes (
    id                BIGSERIAL PRIMARY KEY,
    name              VARCHAR(64) UNIQUE NOT NULL,       -- 节点名（前端展示）
    host              VARCHAR(255),                      -- agent 上报的来源地址；接入前为空
    env               VARCHAR(16) NOT NULL DEFAULT 'prod', -- prod|staging|dev（环境级 RBAC 落点）
    role_tag          VARCHAR(64),                       -- 业务标签，如 db/web/gateway
    status            VARCHAR(16) NOT NULL DEFAULT 'offline', -- online|offline（由心跳维护）
    agent_token       TEXT,                              -- 节点接入 Bearer token
    docker_version    TEXT NOT NULL DEFAULT '',          -- 节点规格快照（Docker 版本）
    os_name           TEXT NOT NULL DEFAULT '',          -- 节点规格快照（操作系统）
    cpu_cores         INTEGER NOT NULL DEFAULT 0,        -- 节点规格快照（CPU 核数）
    mem_total         BIGINT NOT NULL DEFAULT 0,         -- 节点规格快照（内存总量）
    facts_updated_at  TIMESTAMPTZ,                       -- 规格补采时间戳
    note              TEXT,
    created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
    last_heartbeat_at TIMESTAMPTZ,                       -- 最近心跳时间
    CONSTRAINT chk_env CHECK (env IN ('prod','staging','dev')),
    CONSTRAINT chk_status CHECK (status IN ('online','offline'))
);

COMMENT ON TABLE ops_nodes IS 'Docker 节点（Agent 出站 WS 接入，无 SSH 链路）：host 由 agent 上报、接入前为空；status 由心跳维护，不接受用户写入';
COMMENT ON COLUMN ops_nodes.id IS '节点 ID，自增主键';
COMMENT ON COLUMN ops_nodes.name IS '节点名，唯一（前端展示）';
COMMENT ON COLUMN ops_nodes.host IS 'agent 连接时上报的来源地址（IP/域名）；接入前为 NULL';
COMMENT ON COLUMN ops_nodes.env IS '环境标签：prod|staging|dev（环境级 RBAC 落点）';
COMMENT ON COLUMN ops_nodes.role_tag IS '业务标签，如 db/web/gateway';
COMMENT ON COLUMN ops_nodes.status IS '连接状态：online|offline，由心跳任务维护';
COMMENT ON COLUMN ops_nodes.agent_token IS '节点接入 Bearer token（指标上报比对）；POST /nodes/{id}/rotate-token 可重置';
COMMENT ON COLUMN ops_nodes.docker_version IS '节点规格快照：Docker 版本（来自 Engine GET /info，采集失败不影响节点可用性）';
COMMENT ON COLUMN ops_nodes.os_name IS '节点规格快照：操作系统';
COMMENT ON COLUMN ops_nodes.cpu_cores IS '节点规格快照：CPU 核数';
COMMENT ON COLUMN ops_nodes.mem_total IS '节点规格快照：内存总量';
COMMENT ON COLUMN ops_nodes.facts_updated_at IS '规格最近补采时间；补采循环按此挑选过期节点，避免全表扫描';
COMMENT ON COLUMN ops_nodes.note IS '备注';
COMMENT ON COLUMN ops_nodes.created_at IS '创建时间';
COMMENT ON COLUMN ops_nodes.last_heartbeat_at IS '最近心跳时间';

-- ──────────────────────────────────────────────
-- 4. Container drafts（创建向导 4 步的 1~3 步落库）
--    说明：依赖 ops_users(id)、ops_nodes(id)，故必须在两表之后；
--    UNIQUE(user_id,name,node_id) 限制同一用户对同节点同名仅一份草稿；
--    payload 存步骤 2/3 的端口/环境变量/挂载/网络等配置
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_container_drafts (
    id         BIGSERIAL PRIMARY KEY,
    user_id    BIGINT NOT NULL REFERENCES ops_users(id),
    name       VARCHAR(128) NOT NULL,
    node_id    BIGINT NOT NULL REFERENCES ops_nodes(id),
    image      VARCHAR(255) NOT NULL,
    step       SMALLINT NOT NULL DEFAULT 1,              -- 当前步骤 1..4
    payload    JSONB NOT NULL DEFAULT '{}',                -- {ports,envs,vols,binds,net,alias,restart,workdir,cmd}
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (user_id, name, node_id)
);

COMMENT ON TABLE ops_container_drafts IS '创建容器向导草稿（PUT /drafts，步骤 1-3 落库）；UNIQUE(user_id,name,node_id) 保证同一用户对同节点同名仅一份';
COMMENT ON COLUMN ops_container_drafts.id IS '草稿 ID，自增主键';
COMMENT ON COLUMN ops_container_drafts.user_id IS '所属用户（外键 ops_users.id）';
COMMENT ON COLUMN ops_container_drafts.name IS '草稿名（即容器名）；与 user_id、node_id 联合唯一';
COMMENT ON COLUMN ops_container_drafts.node_id IS '目标节点（外键 ops_nodes.id）';
COMMENT ON COLUMN ops_container_drafts.image IS '镜像名';
COMMENT ON COLUMN ops_container_drafts.step IS '向导当前步骤 1..4';
COMMENT ON COLUMN ops_container_drafts.payload IS '步骤 2/3 配置（JSONB）：ports/envs/vols/binds/net/alias/restart/workdir/cmd';
COMMENT ON COLUMN ops_container_drafts.created_at IS '创建时间';
COMMENT ON COLUMN ops_container_drafts.updated_at IS '最近保存时间';

-- ──────────────────────────────────────────────
-- 5. Audit records (partitioned by month)
--    说明：PG >= 10 分区表。id 主键参与分区键约束 —— 分区表主键必须包含
--    分区键，故 PK 为 (id, occurred_at)；duration_ms 由中间件测量落库
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_audit_records (
    id           BIGSERIAL,
    occurred_at  TIMESTAMPTZ NOT NULL DEFAULT now(),     -- 分区键（规避保留字 at）
    user_id      BIGINT,                                 -- 可空：系统动作（如心跳告警）
    actor_name   VARCHAR(64),                             -- 冗余操作者名，供导出报表
    node_name    VARCHAR(64),                             -- 冗余目标节点名
    object_type  VARCHAR(16),                             -- 容器|镜像|节点|数据卷|网络|登录
    action       TEXT,                                   -- 操作描述（审计模板填充）
    result       VARCHAR(8),                             -- success|error
    duration_ms  BIGINT,                                 -- 处理耗时（中间件测量）
    params       JSONB,                                  -- 操作参数（脱敏后）
    client_ip    INET,
    PRIMARY KEY (id, occurred_at)
) PARTITION BY RANGE (occurred_at);

-- Create partitions for the next 12 months starting from current month
DO $$
DECLARE
    m DATE;
    part_name TEXT;
BEGIN
    FOR i IN 0..11 LOOP
        m := DATE_TRUNC('month', now()) + (i || ' month')::interval;
        part_name := 'ops_audit_records_' || to_char(m, 'YYYY_MM');
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF ops_audit_records FOR VALUES FROM (%L) TO (%L)', part_name, m, (m + INTERVAL '1 month')::date);
    END LOOP;
END $$;

COMMENT ON TABLE ops_audit_records IS '审计日志：按月 RANGE 分区（自动预建未来 12 个月），180 天滚删；分区表主键必须含分区键，故为 (id, occurred_at)；COMMENT 覆盖父表，分区子表不继承';
COMMENT ON COLUMN ops_audit_records.id IS '记录 ID；与 occurred_at 组成主键';
COMMENT ON COLUMN ops_audit_records.occurred_at IS '操作发生时间（分区键）';
COMMENT ON COLUMN ops_audit_records.user_id IS '操作者 ID（外键语义指向 ops_users.id）；NULL 表示系统动作（如心跳告警）';
COMMENT ON COLUMN ops_audit_records.actor_name IS '操作者展示名（冗余，供导出报表）';
COMMENT ON COLUMN ops_audit_records.node_name IS '目标节点名（冗余）';
COMMENT ON COLUMN ops_audit_records.object_type IS '对象类型：容器|镜像|节点|数据卷|网络|登录';
COMMENT ON COLUMN ops_audit_records.action IS '操作描述（审计模板填充）';
COMMENT ON COLUMN ops_audit_records.result IS '操作结果：success|error';
COMMENT ON COLUMN ops_audit_records.duration_ms IS '处理耗时毫秒（中间件测量）';
COMMENT ON COLUMN ops_audit_records.params IS '操作参数（JSONB，落库前脱敏）';
COMMENT ON COLUMN ops_audit_records.client_ip IS '客户端 IP';

-- ──────────────────────────────────────────────
-- 6. Notifications / Alert rules（P3 §2.5 / 架构 §6.4）
--    说明：notifications 是规则引擎产出的消费队列；
--    type: node_offline | disk_watermark | image_pulled | container_error
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_notifications (
    id          BIGSERIAL PRIMARY KEY,
    type        VARCHAR(32) NOT NULL,           -- node_offline|disk_watermark|image_pulled|container_error
    node_id     BIGINT REFERENCES ops_nodes(id) ON DELETE CASCADE,
    node_name   VARCHAR(64),
    title       VARCHAR(255) NOT NULL,          -- "prod-node-01 离线超过 24 小时"
    body        TEXT,                           -- detail message
    severity    VARCHAR(16) NOT NULL DEFAULT 'warning', -- info|warning|critical
    read        BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
    read_at     TIMESTAMPTZ
);

COMMENT ON TABLE ops_notifications IS '通知中心队列：规则引擎产出、通知中心消费；type: node_offline|disk_watermark|image_pulled|container_error';
COMMENT ON COLUMN ops_notifications.id IS '通知 ID，自增主键';
COMMENT ON COLUMN ops_notifications.type IS '通知类型：node_offline|disk_watermark|image_pulled|container_error';
COMMENT ON COLUMN ops_notifications.node_id IS '关联节点（外键 ops_nodes.id，节点删除级联清理）；无关联节点时为 NULL';
COMMENT ON COLUMN ops_notifications.node_name IS '节点名快照';
COMMENT ON COLUMN ops_notifications.title IS '通知标题，如「prod-node-01 离线超过 24 小时」';
COMMENT ON COLUMN ops_notifications.body IS '详情正文';
COMMENT ON COLUMN ops_notifications.severity IS '严重级别：info|warning|critical';
COMMENT ON COLUMN ops_notifications.read IS '已读标记；read_at 记录已读时间';
COMMENT ON COLUMN ops_notifications.created_at IS '产生时间';
COMMENT ON COLUMN ops_notifications.read_at IS '已读时间；未读为 NULL';

CREATE TABLE IF NOT EXISTS ops_alert_rules (
    id          BIGSERIAL PRIMARY KEY,
    name        VARCHAR(64) UNIQUE NOT NULL,    -- "node_offline_24h", "disk_watermark_80"
    type        VARCHAR(32) NOT NULL,           -- node_offline|disk_watermark
    threshold   NUMERIC NOT NULL DEFAULT 0,     -- e.g. 24 (hours) or 80 (percent)
    enabled     BOOLEAN NOT NULL DEFAULT true,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_alert_rules IS '告警规则：规则引擎对指标流评估，命中则产出 ops_notifications；v1 出厂两条内置规则（见 002_seed）';
COMMENT ON COLUMN ops_alert_rules.id IS '规则 ID，自增主键';
COMMENT ON COLUMN ops_alert_rules.name IS '规则名，唯一，如 node_offline_24h / disk_watermark_80';
COMMENT ON COLUMN ops_alert_rules.type IS '规则类型：node_offline|disk_watermark';
COMMENT ON COLUMN ops_alert_rules.threshold IS '触发阈值：node_offline 为小时数，disk_watermark 为百分比';
COMMENT ON COLUMN ops_alert_rules.enabled IS '是否启用';
COMMENT ON COLUMN ops_alert_rules.created_at IS '创建时间';

-- ──────────────────────────────────────────────
-- 7. Registries
--    说明：token_cipher 为 AES-256-GCM 密文；account 为展示名；
--    url 唯一（一个仓库一条凭证）
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_registries (
    id           BIGSERIAL PRIMARY KEY,
    url          VARCHAR(255) UNIQUE NOT NULL,
    name         VARCHAR(64) NOT NULL,
    account      VARCHAR(64),
    token_cipher BYTEA,                         -- AES-256-GCM
    enabled      BOOLEAN NOT NULL DEFAULT true,
    created_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_registries IS '镜像仓库凭证：一个仓库一条凭证（url 唯一）；token 加密落库';
COMMENT ON COLUMN ops_registries.id IS '仓库 ID，自增主键';
COMMENT ON COLUMN ops_registries.url IS '仓库地址，唯一';
COMMENT ON COLUMN ops_registries.name IS '展示名';
COMMENT ON COLUMN ops_registries.account IS '账号（展示用）';
COMMENT ON COLUMN ops_registries.token_cipher IS '访问令牌，AES-256-GCM 密文（主密钥来自 DOCKOPS_MASTER_KEY）';
COMMENT ON COLUMN ops_registries.enabled IS '是否启用';
COMMENT ON COLUMN ops_registries.created_at IS '创建时间';

-- ──────────────────────────────────────────────
-- 8. Stat snapshots（仪表盘「较昨日」趋势的数据来源）
--    说明：容器/镜像/卷/网络的数量只在节点上，平台不落库；本表按固定周期
--    （默认 15 分钟）落一行计数，dashboard 取「24 小时前最近的一条」做对照，
--    取不到就返回 null，前端不渲染趋势行（不伪造持平）。
--    保留 7 天由写入方巡检清理；同一时刻重复写入用主键去重
-- ──────────────────────────────────────────────
CREATE TABLE IF NOT EXISTS ops_stat_snapshots (
    metric   TEXT NOT NULL,
    taken_at TIMESTAMPTZ NOT NULL,
    value    BIGINT NOT NULL,
    PRIMARY KEY (metric, taken_at)
);

COMMENT ON TABLE ops_stat_snapshots IS '资源计数快照：仪表盘「较昨日」趋势数据源；按固定周期（默认 15 分钟）落行，主键去重，保留 7 天由写入方巡检清理；取不到对照值前端不渲染趋势行（不伪造持平）';
COMMENT ON COLUMN ops_stat_snapshots.metric IS '指标名（容器/镜像/卷/网络数量）';
COMMENT ON COLUMN ops_stat_snapshots.taken_at IS '采样时刻（与 metric 组成主键）';
COMMENT ON COLUMN ops_stat_snapshots.value IS '计数值';

-- ──────────────────────────────────────────────
-- Indexes
-- ──────────────────────────────────────────────
CREATE INDEX IF NOT EXISTS idx_ops_users_role ON ops_users (role_id);
CREATE INDEX IF NOT EXISTS idx_ops_nodes_env ON ops_nodes (env);
CREATE INDEX IF NOT EXISTS idx_ops_nodes_status ON ops_nodes (status);
CREATE INDEX IF NOT EXISTS idx_ops_nodes_facts ON ops_nodes (facts_updated_at);
CREATE INDEX IF NOT EXISTS idx_ops_container_drafts_user_id ON ops_container_drafts (user_id);
CREATE INDEX IF NOT EXISTS idx_ops_audit_records_occurred_at ON ops_audit_records (occurred_at);
CREATE INDEX IF NOT EXISTS idx_ops_audit_records_user_id ON ops_audit_records (user_id);
CREATE INDEX IF NOT EXISTS idx_ops_audit_records_object_type ON ops_audit_records (object_type);
CREATE INDEX IF NOT EXISTS idx_ops_audit_records_result ON ops_audit_records (result);
CREATE INDEX IF NOT EXISTS idx_ops_notifications_read ON ops_notifications (read);
CREATE INDEX IF NOT EXISTS idx_ops_notifications_created ON ops_notifications (created_at DESC);
CREATE INDEX IF NOT EXISTS idx_ops_notifications_type ON ops_notifications (type);
CREATE INDEX IF NOT EXISTS idx_ops_stat_snapshots_taken ON ops_stat_snapshots (taken_at);
