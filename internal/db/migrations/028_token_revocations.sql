-- 028: access token 吊销落库（阶段十八）
--
-- 背景：SessionStore 的 revoked 是进程内 map，平台重启后登出状态丢失——
-- 用户登出前签发的 access token 在剩余 TTL（15 分钟）内仍可使用；多实例
-- 部署时各实例也无法共享吊销名单。refresh 令牌已在 022 持久化，本表补齐
-- access token 这一半。
--
-- 设计：
--   • 只存 jti（JWT ID）与过期时间，不存令牌原文；access token 生命周期
--     短，过期行由既有 5 分钟 Sweep 循环删除，无需分区。
--   • IsRevoked 优先查内存，再查本表（多实例/重启生效）；DB 故障回退内存，
--     令牌本身仍经 JWT 验签，不因吊销表不可用而放开所有请求。
--   • 登出、改密、停用/删除账号时写入；权限校验在 HTTP 中间件与 WS 鉴权
--     两条入口都覆盖。

CREATE TABLE IF NOT EXISTS ops_token_revocations (
    token_jti  TEXT PRIMARY KEY,
    expires_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_token_revocations IS 'access token 吊销名单：只存 jti 与过期时间；重启/多实例共享；过期行由 TokenSweep 清理';
COMMENT ON COLUMN ops_token_revocations.token_jti IS 'JWT ID（jti），不存令牌原文';
COMMENT ON COLUMN ops_token_revocations.expires_at IS 'access token 过期时间（无效期后即可清理）';
COMMENT ON COLUMN ops_token_revocations.created_at IS '吊销时间（审计语义）';

CREATE INDEX IF NOT EXISTS idx_ops_token_revocations_expires ON ops_token_revocations (expires_at);
