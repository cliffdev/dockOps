-- 024: 对齐 ops_nodes.host 可空性（阶段十七）
--
-- 合并后的 001 基线定义 host 可空（由 agent 连接时上报，接入前为空），但
-- 早期库仍是旧形态的 NOT NULL，导致 agent 未上线前创建节点失败、集成测试
-- 与实现语义不一致。DROP NOT NULL 幂等（已可空时无操作）。

ALTER TABLE ops_nodes ALTER COLUMN host DROP NOT NULL;
