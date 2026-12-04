-- 027: 告警规则 × 通知渠道路由（阶段十八）
--
-- 背景：020 的渠道为全局广播（所有启用渠道接收所有告警）。企业场景需要
-- 按规则定向投递（例：磁盘告警发运维群，容器退出发值班邮件），否则告警
-- 噪音会淹没真正需要的人。
--
-- 语义：
--   • channel_ids 为空数组 = 继承原行为（分发到全部启用渠道），保证旧数据
--     与旧请求完全兼容；
--   • 非空 = 只投递给列表中“存在且启用”的渠道；被停用/删除的 ID 静默跳过，
--     不因单条渠道失效阻断其它渠道；
--   • 站内通知不受影响（始终创建）；规则×渠道只影响外部投递。

ALTER TABLE ops_alert_rules
    ADD COLUMN IF NOT EXISTS channel_ids BIGINT[] NOT NULL DEFAULT '{}';

COMMENT ON COLUMN ops_alert_rules.channel_ids IS '定向通知渠道 ID 列表（ops_notify_channels.id）；空数组=全部启用渠道；停用/删除的渠道在投递时跳过';
