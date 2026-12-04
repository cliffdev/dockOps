-- 022: refresh 会话持久化（阶段十七 P1-4）
--
-- 背景：RefreshStore 是进程内 map，后端重启后所有会话失效（全员被登出），
-- 平台升级/重启在企业环境是常态，体验不可接受。本表持久化 refresh 令牌
-- 登记与吊销状态；启动时把未过期且未吊销的记录载回内存，轮换与吊销双写。
--
-- 说明：
--   • 只存 jti（JWT ID），不存令牌原文；撤销即删除/标记行。
--   • 过期行由既有 5 分钟 Sweep 循环清理（DELETE），无需分区。
--   • 多实例部署时本表同时充当共享吊销名单（IsValid 优先查库）。

CREATE TABLE IF NOT EXISTS ops_sessions (
    refresh_jti TEXT PRIMARY KEY,
    user_id     BIGINT NOT NULL,
    expires_at  TIMESTAMPTZ NOT NULL,
    revoked     BOOLEAN NOT NULL DEFAULT false,
    created_at  TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_sessions IS 'refresh 令牌登记表：持久化登录会话，重启不丢；过期行由 Sweep 清理；多实例时充当共享吊销名单';
COMMENT ON COLUMN ops_sessions.refresh_jti IS 'JWT ID（jti），不存令牌原文';
COMMENT ON COLUMN ops_sessions.user_id IS '所属用户 ID（外键语义指向 ops_users.id）';
COMMENT ON COLUMN ops_sessions.expires_at IS '令牌过期时间；过期后由清理循环删除';
COMMENT ON COLUMN ops_sessions.revoked IS '吊销标记：登出/轮换/改密/停用账号时置 true（保留审计语义行）';
COMMENT ON COLUMN ops_sessions.created_at IS '登记时间';

CREATE INDEX IF NOT EXISTS idx_ops_sessions_user ON ops_sessions (user_id);
CREATE INDEX IF NOT EXISTS idx_ops_sessions_expires ON ops_sessions (expires_at);
