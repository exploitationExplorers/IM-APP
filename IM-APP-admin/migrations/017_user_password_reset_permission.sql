INSERT INTO admin_permissions(code, name, module, description) VALUES
    ('users.password.reset', '重置用户登录密码', 'user', '重置 App 用户登录密码并撤销已有会话')
ON CONFLICT (code) DO NOTHING;

INSERT INTO admin_role_permissions(role_id, permission_id)
SELECT r.id, p.id FROM admin_roles r CROSS JOIN admin_permissions p
WHERE r.code = 'super_admin' AND p.code = 'users.password.reset'
ON CONFLICT DO NOTHING;
