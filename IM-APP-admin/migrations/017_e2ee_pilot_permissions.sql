INSERT INTO admin_permissions(code, name, module, description) VALUES
    ('e2ee.pilot.read', '查看加密试点', 'config', '查看端到端加密试点名单'),
    ('e2ee.pilot.write', '管理加密试点', 'config', '启停端到端加密试点并管理账号及首台设备指纹')
ON CONFLICT (code) DO NOTHING;

INSERT INTO admin_role_permissions(role_id, permission_id)
SELECT r.id, p.id FROM admin_roles r CROSS JOIN admin_permissions p
WHERE r.code = 'super_admin' AND p.code IN ('e2ee.pilot.read', 'e2ee.pilot.write')
ON CONFLICT DO NOTHING;
