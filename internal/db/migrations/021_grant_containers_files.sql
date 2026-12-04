-- 021: 补齐 containers:files 授权（阶段十七 P0-4 容器文件传输）
--
-- 019 之前的库由 018 重放的是 25 点矩阵；020 只补了 notifications:manage。
-- containers:files 需要单独授予系统管理员与运维工程师，否则角色矩阵从 DB
-- 热加载后覆盖代码种子，管理员调用文件上传/下载会被 403。

INSERT INTO ops_role_perm (role_id, perm_key)
SELECT r.id, 'containers:files' FROM ops_roles r
WHERE r.code IN ('admin','ops')
ON CONFLICT (role_id, perm_key) DO NOTHING;
