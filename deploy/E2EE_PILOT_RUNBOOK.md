# E2EE 试点部署与验收手册

这份手册用于 `codex/e2ee` 分支的封闭试点。目标是只让后台名单中的测试账号进入端到端加密链路，普通用户继续走现有明文兼容链路。以下命令中的目录和数据库连接必须替换为服务器上核实过的路径与私有连接参数。

## 按这个顺序测

加密接口在业务 API 上。线上业务 API 放到最后，并且保持可回滚。前面的步骤不替换正在服务用户的 API 容器。

1. **先部署管理后台。** 只更新管理 API 和管理前端，执行管理库权限迁移。不重建业务 API，不改 OpenIM，不跑 `076`–`078`。线上聊天不变。部署后打开「功能开关 → 端到端加密试点」，确认开关是关的、名单是空的。
2. **你添加测试账号。** 填两个互为好友的专用账号的内部 UUID，不要填手机号。这一步先不要打开「允许名单内的账号试点」。名单写在业务库配置里，但当前线上 API 还没有加密路由，普通用户不会进入加密。
3. **用这两个账号在隔离环境测加密。** 隔离环境使用独立的业务 API、数据库和 OpenIM，不要把这一步的容器切到线上流量。测设备指纹、登记、Welcome、双向密文、离线历史、杀进程恢复和重复消息。同时用一个普通账号确认单聊和群聊仍是明文。
4. **隔离测试通过后，再部署线上业务 API。** 用 `redeploy.sh --require-e2ee-off` 只替换业务 API，保持 `E2EE_PILOT_ENABLED` 未开启。健康检查失败时脚本自动恢复上一镜像。业务测试失败时，用同一套参数执行 `--rollback`。这一步不重启 PostgreSQL、Redis 或 OpenIM，普通用户仍走明文。回滚只切镜像，不拿旧库快照覆盖新数据。
5. **确认线上普通聊天正常后，才单独打开试点路由。** 仍先保持后台开关关闭。还没有加密会话时，可以回到第 4 步的兼容镜像。一旦已经有加密会话，就不能退回不认识密文的旧版本；那时只能关掉后台开关，让已有加密会话暂停发送，不能退回明文。

## 运行边界

- 生产默认关闭：`E2EE_PILOT_ENABLED=false`。
- 只有总开关和三个阶段开关同时开启时，设备、密钥包和单聊会话接口才注册。
- 后台名单填写业务库里的**内部用户 UUID**，不要填写手机号。
- 启用名单至少 2 个、最多 20 个账号；建议使用两个互为好友的专用测试账号。
- 首次试点只验证单聊。群聊、普通账号和未登记设备继续保持原链路。
- 本手册不包含线上发布动作。先在低峰期完成备份、迁移和候选验证，再由负责人执行切换。

## 0. 发布前检查

在后端服务器执行，使用服务器上真实的 Compose 目录和私有环境文件，不要把密码、JWT 密钥或 OSS 密钥写进命令行或聊天：

```bash
cd /www/wwwroot/deploy
bash deploy/redeploy.sh --check --require-e2ee-off
```

检查失败时先停止，不要强行重建。重点确认：

1. 当前 API 容器健康，登录、普通私聊、群聊、图片和 WebSocket 正常。
2. 已备份业务数据库、当前 `.env`、Compose 文件、API 镜像 ID 和管理后台数据库。
3. `JWT_SECRET` 长度至少 32 字节。
4. 业务 API 运行在 `MIGRATIONS_MODE=verify`，`SEED_DEMO=false`。
5. 管理后台 API 与前端可以正常打开，且当前试点开关为关闭、名单为空。

如果线上使用额外的环境文件或 Compose 覆盖层，后续每次 `--check`、发布和回滚都必须带同样的参数，例如：

```bash
bash deploy/redeploy.sh --check --require-e2ee-off \
  --env-file /path/to/private.env \
  --compose-override /path/to/private.compose.yml
```

## 1. 部署管理后台

这一步对应上面的第 1 步。先部署管理 API 和管理前端，试点开关保持关闭。不要在这一步重建业务 API。

1. 在管理 API 数据库执行一次权限迁移：

```bash
psql -X --single-transaction -v ON_ERROR_STOP=1 \
  -f IM-APP-admin/migrations/017_e2ee_pilot_permissions.sql
```

2. 构建管理前端：

```bash
cd IM-APP-system
npm run type-check
npm run build
```

3. 把构建输出上传到后台站点实际根目录，保留旧资源，最后替换入口 HTML。刷新后台后，在「功能开关 → 端到端加密试点」确认页面能打开。

## 2. 发布关闭试点的线上兼容版本

隔离加密测试通过之后才做这一步。它对应上面的第 4 步，是线上业务 API 的可回滚发布。

从包含 `deploy/` 的仓库根目录运行，沿用现网 Compose 项目、环境文件和覆盖层，保持 `E2EE_PILOT_ENABLED=false`（或未设置）。本步骤不修改 OpenIM 回调、不启用名单，也不需要以下三条试点迁移。

```bash
bash deploy/redeploy.sh --check --require-e2ee-off
bash deploy/redeploy.sh --require-e2ee-off
```

检查登录、普通单聊、群聊、图片、转发和断线重连。兼容部署出现回归时，继续使用原配置执行 `bash deploy/redeploy.sh --rollback --require-e2ee-off`。脚本会检查当前运行配置和回滚记录是否一致。

## 3. 执行业务库增量迁移

先在隔离库演练。线上要等第 2 节的兼容版本已经健康、并且普通聊天没有回归，才在低峰窗口执行。迁移只加表，不删除旧数据。

先备份业务库，再按顺序执行。每条迁移都使用短锁等待和单事务，锁冲突时退出，换低峰窗口重试：

```bash
PGOPTIONS='-c lock_timeout=2s -c statement_timeout=15s' \
  psql -X --single-transaction -v ON_ERROR_STOP=1 \
  -f IM-APP-server/migrations/076_e2ee_devices.sql

PGOPTIONS='-c lock_timeout=2s -c statement_timeout=15s' \
  psql -X --single-transaction -v ON_ERROR_STOP=1 \
  -f IM-APP-server/migrations/077_e2ee_key_packages.sql

PGOPTIONS='-c lock_timeout=2s -c statement_timeout=15s' \
  psql -X --single-transaction -v ON_ERROR_STOP=1 \
  -f IM-APP-server/migrations/078_e2ee_conversation_policies.sql
```

迁移只新增试点表和索引，不删除旧数据。不要清库，也不要用旧数据库快照覆盖迁移后的数据库。

## 4. 注册试点路由，保持后台名单关闭

确认后端源码和迁移已上传后，先以“路由已注册、后台名单仍关闭”的配置发布兼容版本。这样后续后台切换不需要再次重启 API；没有后台名单时，所有 E2EE 请求仍会被拒绝：

```env
E2EE_PILOT_ENABLED=true
E2EE_DEVICES_ENABLED=true
E2EE_KEY_PACKAGES_ENABLED=true
E2EE_CONVERSATIONS_ENABLED=true
E2EE_PILOT_DEVICE_KEYS=
```

这一步会改变 API 容器的环境配置。`redeploy.sh` 只接受与运行容器匹配的 Compose 配置，不能用它切换启动开关。先记录当前镜像 ID、完整 Compose 参数和配置文件备份；在低峰窗口通过现有 Compose 流程，把上述变量显式注入 `api` 服务的私有覆盖层并仅重建 `api`。仓库里的 `deploy/e2ee-pilot.compose.overlay.yml` 是一份可叠加的样例；现网如果已有私有覆盖层，把其中的 `environment` 合并进去，不要单独 `up` 这份文件。仅改 `.env` 而未把变量传入容器，不会注册路由。不要修改 OpenIM 回调地址或重启其它容器。

新 API 健康后，后台仍应关闭且名单为空。先验证普通聊天、图片和重连，再从关闭名单的状态查询试点状态，确认已注册的接口没有将普通账号判为试点。用本次实际 Compose 参数执行 `redeploy.sh --check`，确认脚本对变更后的配置读到了同一项目和容器。

## 5. 打开线上试点名单

测试账号在第 1 步部署管理后台后就可以添加，但先保持开关关闭，并先在隔离环境测完加密。线上业务 API 已经按第 2 节以可回滚的关闭状态发布，并且第 4 节的路由已经注册之后，才在这里打开开关。

在管理后台的 E2EE 试点页面：

1. 添加两个互为好友的专用测试账号的内部 UUID。
2. 首次保存时设备指纹可以留空。
3. 打开“允许名单内的账号试点”，填写操作原因并保存。
4. 不要把手机号填进名单；后端会拒绝非 UUID。

名单由业务 API 动态读取，保存名单不需要重启服务。没有设备指纹的账号只能看到生成指纹入口，不能建立加密会话。

两个测试账号分别登录已部署的 H5 或带试点能力的原生测试包，进入「我的 → 安全 → 加密设备」：

1. 生成设备指纹，并复制回后台对应账号行后保存。
2. 回到客户端重新进入安全页，点击登记设备。
3. 确认设备状态为 `active`，再新建两账号之间的单聊。
4. 验收 Welcome、密文发送、刷新恢复、杀进程重启、离线重连、历史读取和重复消息去重。
5. 用普通账号做回归：登录、普通单聊、群聊、媒体和转发都应保持原行为。

原生构建需要使用 MLS 引擎开关；普通 Debug/Release 构建默认关闭数据面。当前已完成隔离构建和 Android instrumentation 验证，但没有把本地 Debug APK 或 iOS 模拟器构建当作正式发布包。

## 6. 关闭试点与回滚

发现异常时，先关闭后台试点开关，保留 API 启动开关、密文门禁、迁移表和设备数据。已有加密会话应暂停发送，不能退回明文。

尚未建立加密会话时，单台宝塔用 `deploy/rollback-e2ee-to-plaintext.sh`：先关掉后台试点开关，再执行该脚本。它会去掉试点 Compose 覆盖层，并把 `im-app-api` 指回加密发布前钉死的镜像。不要用数据库 dump 覆盖白天的新数据，也不要删 076–078 表。跨 Compose 配置不能依赖 `redeploy.sh --rollback`。恢复后检查健康接口、普通聊天和试点关闭状态。

已有加密会话时，只能切到同样保留密文门禁和会话策略的版本。不能关闭 API 启动开关，也不能切回不识别加密策略的旧镜像。

## 7. 试点完成标准

以下条件全部满足后，才算达到试点门槛：

- 生产默认关闭，普通账号行为无回归。
- 两个测试账号均完成设备登记并能建立单聊加密会话。
- Welcome、密文收发、重启恢复、离线重连、历史读取和重放保护通过。
- 管理后台可读写名单和开关，审计原因可追溯。
- 候选 API 可健康启动，失败时自动恢复旧镜像，人工回滚命令可用。
- 没有在高峰期执行迁移、重建或回滚。
