-- 025: 容器配置模板（阶段十七 P1-3）
--
-- 创建向导每次都要重走 4 步；把成功配置存为模板（单容器，payload 与草稿
-- 同构 DraftPayload），下次一键带入。不涉及编排（尊重「不做 Compose 编排」
-- 的既有裁决）。模板全局共享（团队复用），创建者可删。

CREATE TABLE IF NOT EXISTS ops_container_templates (
    id         BIGSERIAL PRIMARY KEY,
    name       VARCHAR(64) UNIQUE NOT NULL,
    payload    JSONB NOT NULL DEFAULT '{}',
    created_by BIGINT REFERENCES ops_users(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

COMMENT ON TABLE ops_container_templates IS '容器配置模板：创建向导的存量配置复用（单容器，不涉及编排）；全局共享';
COMMENT ON COLUMN ops_container_templates.name IS '模板名，唯一';
COMMENT ON COLUMN ops_container_templates.payload IS 'DraftPayload 同构 JSON（镜像/端口/env/挂载/网络/限额）';
COMMENT ON COLUMN ops_container_templates.created_by IS '创建者用户 ID（外键 ops_users.id，可空）';
