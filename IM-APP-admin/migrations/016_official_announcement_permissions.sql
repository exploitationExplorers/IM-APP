INSERT INTO admin_permissions(code, name, module, description) VALUES
    ('official-announcements.read', '查看官方公告', 'config', '查看全体用户公告及撤回状态'),
    ('official-announcements.write', '发布及撤回官方公告', 'config', '向全体用户发布或撤回官方公告')
ON CONFLICT (code) DO NOTHING;

INSERT INTO admin_role_permissions(role_id, permission_id)
SELECT r.id, p.id FROM admin_roles r CROSS JOIN admin_permissions p
WHERE r.code = 'super_admin' AND p.code IN ('official-announcements.read', 'official-announcements.write')
ON CONFLICT DO NOTHING;
