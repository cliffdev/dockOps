-- 023: 节点标签（阶段十七 P1-2）
--
-- 节点只有 env + role_tag（业务备注）时，20+ 节点后筛选与批量只能逐个勾选。
-- labels 为字符串数组（如 ["web","mysql","ap-south"]），支持按标签筛选与
-- 按筛选结果批量操作；GIN 索引支撑 @> 包含查询。

ALTER TABLE ops_nodes ADD COLUMN IF NOT EXISTS labels JSONB NOT NULL DEFAULT '[]';

COMMENT ON COLUMN ops_nodes.labels IS '节点标签数组 JSONB（如 ["web","mysql"]）；按标签筛选与批量操作使用';

CREATE INDEX IF NOT EXISTS idx_ops_nodes_labels ON ops_nodes USING GIN (labels);
