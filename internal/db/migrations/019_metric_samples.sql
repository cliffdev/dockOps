-- 019: 监控指标样本落库（阶段十七 P0-1）
--
-- 背景：v1 指标只存内存环形缓冲（每节点 960 点 = 4h @ 15s），平台重启丢
-- 历史，监控中心 >4h 的时间范围永远为空。本表按 15s 粒度落宿主机样本，
-- 保留 30 天（可由 RetentionService 扩展滚删）。
--
-- 设计：
--   • 只落宿主机（Agent 上报）样本；容器指标量大且波动无复盘价值，
--     TOP N 仍走内存实时缓存。
--   • 按月 RANGE 分区（复用审计表的分区机械）；写入方为每 15s 一批的
--     异步 goroutine，失败记日志不阻塞采集。
--   • 主键 (node_id, ts) 供按节点+时间范围扫描；分区键 ts 必须含在主键内。

CREATE TABLE IF NOT EXISTS ops_metric_samples (
    node_id    BIGINT       NOT NULL,
    ts         TIMESTAMPTZ  NOT NULL,
    cpu        REAL         NOT NULL DEFAULT 0,
    mem_used   BIGINT       NOT NULL DEFAULT 0,
    mem_total  BIGINT       NOT NULL DEFAULT 0,
    disk_used  BIGINT       NOT NULL DEFAULT 0,
    disk_total BIGINT       NOT NULL DEFAULT 0,
    disk_read  BIGINT       NOT NULL DEFAULT 0,   -- B/s（平台已换算速率）
    disk_write BIGINT       NOT NULL DEFAULT 0,
    net_rx     BIGINT       NOT NULL DEFAULT 0,   -- B/s
    net_tx     BIGINT       NOT NULL DEFAULT 0,
    PRIMARY KEY (node_id, ts)
) PARTITION BY RANGE (ts);

-- 预建当月起 3 个月分区（与审计 RetentionService 的滚动续建对齐）
DO $$
DECLARE
    m DATE;
    part_name TEXT;
BEGIN
    FOR i IN 0..3 LOOP
        m := DATE_TRUNC('month', now()) + (i || ' month')::interval;
        part_name := 'ops_metric_samples_' || to_char(m, 'YYYY_MM');
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF ops_metric_samples FOR VALUES FROM (%L) TO (%L)', part_name, m, (m + INTERVAL '1 month')::date);
    END LOOP;
END $$;

COMMENT ON TABLE ops_metric_samples IS '宿主机指标样本（15s 粒度，Agent 上报换算速率后落库）；按月分区、保留 30 天；重启不丢历史';
COMMENT ON COLUMN ops_metric_samples.node_id IS '节点 ID（外键语义指向 ops_nodes.id；节点删除时由清理任务滚删样本）';
COMMENT ON COLUMN ops_metric_samples.ts IS '采样时刻（分区键；unix 毫秒时间戳转换）';
COMMENT ON COLUMN ops_metric_samples.cpu IS 'CPU 使用率 0-100';
COMMENT ON COLUMN ops_metric_samples.mem_used IS '内存已用字节';
COMMENT ON COLUMN ops_metric_samples.mem_total IS '内存总量字节';
COMMENT ON COLUMN ops_metric_samples.disk_used IS '根分区已用字节';
COMMENT ON COLUMN ops_metric_samples.disk_total IS '根分区总量字节';
COMMENT ON COLUMN ops_metric_samples.disk_read IS '磁盘读速率 B/s';
COMMENT ON COLUMN ops_metric_samples.disk_write IS '磁盘写速率 B/s';
COMMENT ON COLUMN ops_metric_samples.net_rx IS '网络入速率 B/s（物理网卡聚合）';
COMMENT ON COLUMN ops_metric_samples.net_tx IS '网络出速率 B/s';
