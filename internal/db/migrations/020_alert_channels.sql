-- 020: 告警规则自定义 + 外部通知渠道（阶段十七 P0-2）
--
-- 1) ops_alert_rules 扩展：比较符/持续时间/严重级别/静默窗口；
--    规则类型扩为 node_offline|disk_watermark|cpu_high|mem_high|container_exit。
-- 2) ops_notify_channels：邮件/webhook 渠道（敏感凭证 AES-256-GCM 密文单列）。
-- 3) 新权限点 notifications:manage（告警规则与通知渠道管理）授予
--    系统管理员 / 运维工程师（幂等）。

ALTER TABLE ops_alert_rules ADD COLUMN IF NOT EXISTS op VARCHAR(8) NOT NULL DEFAULT '>=';
ALTER TABLE ops_alert_rules ADD COLUMN IF NOT EXISTS duration_minutes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE ops_alert_rules ADD COLUMN IF NOT EXISTS severity VARCHAR(16) NOT NULL DEFAULT 'warning';
ALTER TABLE ops_alert_rules ADD COLUMN IF NOT EXISTS silence_minutes INTEGER NOT NULL DEFAULT 60;

COMMENT ON COLUMN ops_alert_rules.type IS '规则类型：node_offline|disk_watermark|cpu_high|mem_high|container_exit';
COMMENT ON COLUMN ops_alert_rules.op IS '比较符：>= 或 <=（阈值比较方向）';
COMMENT ON COLUMN ops_alert_rules.duration_minutes IS '持续命中分钟数（0=立即触发；连续满足才告警）';
COMMENT ON COLUMN ops_alert_rules.severity IS '触发通知的严重级别：info|warning|critical';
COMMENT ON COLUMN ops_alert_rules.silence_minutes IS '同一规则+节点再次触发的静默窗口（分钟）';

CREATE TABLE IF NOT EXISTS ops_notify_channels (
    id            BIGSERIAL PRIMARY KEY,
    name          VARCHAR(64) UNIQUE NOT NULL,
    type          VARCHAR(16) NOT NULL,              -- email | webhook
    config        JSONB NOT NULL DEFAULT '{}',       -- 非敏感配置（host/port/from/to/url）
    secret_cipher BYTEA,                             -- AES-256-GCM 密文（SMTP 密码 / webhook Bearer）
    enabled       BOOLEAN NOT NULL DEFAULT true,
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    CONSTRAINT chk_ops_notify_channels_type CHECK (type IN ('email','webhook'))
);

COMMENT ON TABLE ops_notify_channels IS '外部通知渠道：规则命中后除站内通知外分发到邮件/webhook；凭证 AES-256-GCM 加密单列存储';
COMMENT ON COLUMN ops_notify_channels.name IS '渠道名，唯一';
COMMENT ON COLUMN ops_notify_channels.type IS '渠道类型：email|webhook';
COMMENT ON COLUMN ops_notify_channels.config IS '非敏感配置 JSONB：email={host,port,from,to,username}；webhook={url}';
COMMENT ON COLUMN ops_notify_channels.secret_cipher IS '敏感凭证密文：SMTP 密码 / webhook Bearer token；主密钥来自 DOCKOPS_MASTER_KEY';
COMMENT ON COLUMN ops_notify_channels.enabled IS '是否启用（停用后不再分发）';

CREATE INDEX IF NOT EXISTS idx_ops_notify_channels_enabled ON ops_notify_channels (enabled);

-- notifications:manage 授予系统管理员与运维工程师（幂等；全新库由本迁移补齐，
-- 旧库同样生效——002 种子保持 25 点基线不动）。
INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, 'notifications:manage' FROM ops_roles r
WHERE r.code IN ('admin','ops')
ON CONFLICT (role_id, perm_key) DO NOTHING;
