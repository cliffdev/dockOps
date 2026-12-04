-- 026: 容器级指标样本落库（阶段十八）
--
-- 背景：019 只落宿主机样本，容器指标仅保留每节点 200 条的实时快照，
-- 容器详情的“资源监控”Tab 只能显示当前值，无法复盘历史（15s 漂移、尖峰、
-- 退出前的资源爬升）。本表按 15s 粒度落容器样本，供容器详情曲线查询。
--
-- 设计：
--   • 主键 (node_id, container_id, ts)：按节点 + 容器 + 时间范围扫描；
--     container_id 为 Docker 短 ID（12 位），容存后同 ID 可能复用（重建），
--     曲线以“当前容器生命周期”语义展示；container_name 记录采样时名称。
--   • 按月 RANGE 分区（与 019 同一套机械），保留 7 天（容器样本量约为
--     宿主机样本的 10-200 倍）；过期分区由运维按 DDL 白名单 DROP。
--   • 写入方为 15s 一次的批量 sink，失败记日志不阻塞采集循环。
--   • cpu 为 Docker 口径百分比（0-100），net_rx/net_tx 为每秒速率（B/s），
--     与宿主机样本口径一致。

CREATE TABLE IF NOT EXISTS ops_container_metric_samples (
    node_id        BIGINT       NOT NULL,
    container_id   VARCHAR(64)  NOT NULL,
    container_name VARCHAR(128) NOT NULL DEFAULT '',
    ts             TIMESTAMPTZ  NOT NULL,
    cpu            REAL         NOT NULL DEFAULT 0,
    mem_usage      BIGINT       NOT NULL DEFAULT 0,
    mem_limit      BIGINT       NOT NULL DEFAULT 0,
    net_rx         BIGINT       NOT NULL DEFAULT 0,   -- B/s
    net_tx         BIGINT       NOT NULL DEFAULT 0,   -- B/s
    PRIMARY KEY (node_id, container_id, ts)
) PARTITION BY RANGE (ts);

-- 预建当月起 2 个月分区（容器样本保留期短，2 个月足够滚动）
DO $$
DECLARE
    m DATE;
    part_name TEXT;
BEGIN
    FOR i IN 0..2 LOOP
        m := DATE_TRUNC('month', now()) + (i || ' month')::interval;
        part_name := 'ops_container_metric_samples_' || to_char(m, 'YYYY_MM');
        EXECUTE format('CREATE TABLE IF NOT EXISTS %I PARTITION OF ops_container_metric_samples FOR VALUES FROM (%L) TO (%L)', part_name, m, (m + INTERVAL '1 month')::date);
    END LOOP;
END $$;

COMMENT ON TABLE ops_container_metric_samples IS '容器指标样本（15s 粒度）；按月分区、保留 7 天；供容器详情历史曲线查询';
COMMENT ON COLUMN ops_container_metric_samples.node_id IS '节点 ID（外键语义指向 ops_nodes.id）';
COMMENT ON COLUMN ops_container_metric_samples.container_id IS 'Docker 容器 ID（短 ID，64 长度兼容全 ID）';
COMMENT ON COLUMN ops_container_metric_samples.container_name IS '采样时的容器名（容器可能被改名）';
COMMENT ON COLUMN ops_container_metric_samples.ts IS '采样时刻（分区键）';
COMMENT ON COLUMN ops_container_metric_samples.cpu IS 'CPU 使用率 0-100（Docker stats 口径）';
COMMENT ON COLUMN ops_container_metric_samples.mem_usage IS '内存已用字节';
COMMENT ON COLUMN ops_container_metric_samples.mem_limit IS '内存限额字节（未设置限额时为宿主机总量）';
COMMENT ON COLUMN ops_container_metric_samples.net_rx IS '网络入速率 B/s';
COMMENT ON COLUMN ops_container_metric_samples.net_tx IS '网络出速率 B/s';
