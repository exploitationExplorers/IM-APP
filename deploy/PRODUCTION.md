# 现有线上 OSS 服务：新版宝塔发布

适用分支 `feat/chat-image-speed`，后端 `8.154.44.197`、前端 `8.217.171.178`。

## 本次后端最短流程

完整说明在源码仓库 `deploy/openim-retention/OBJECT-GC.md`；增量包内为 `OBJECT-GC.md`。

1. 按 `ram-chat-gc-policy.json` 给现有 RAM 用户追加新聊天 managed-v1 前缀删除权限和只读版本查询权限。保留旧授权和 AK/SK，业务桶不授权删除，聊天桶须从未开启版本控制。
2. 本地完成测试，执行 `node deploy/openim-retention/build-release.cjs`，上传生成的新 `media-gc-release-*` 包到后端宝塔 `/root/im-app-retention/` 并解压。
3. 若新版本包含官方公告，先执行下文「官方公告上线顺序」中的业务库迁移，再在解压的新包目录执行：

```bash
sha256sum -c SHA256SUMS && python3 cleanup-production.py deploy
python3 cleanup-production.py status
```

默认打开全群“最近 72 小时 ∪ 最近 3000 条”并集逻辑策略（可由管理后台 system.limits / 单群覆盖调整），**可能立即处理当日旧任务**；受控 OSS GC 在全部运行进程 SHA/健康/私网/RAM/版本探针通过后自动激活，每日北京时间 03:30。头像、收藏、转发副本、单聊及永久保护保留；仅回收新 managed-v1 文件，旧对象不扫，Mongo 正文清理不启用。

脚本保留基础 Compose → 原 OSS 私密 override → 新版本覆盖层的顺序；以当前镜像叠加二进制，不回退原 OSS 配置。复用现有私有桥 key；不重新生成媒体签名 key。只重启两个应用容器，有短暂重连；不重启数据库/Redis/Kafka，不删卷，不导出/恢复数据库。不执行裸 `docker compose up -d --build`、整栈 down 或 prune。

日常管理：

```bash
python3 cleanup-production.py preview # 只读一批
python3 cleanup-production.py run     # 手动一批，最多50个
python3 cleanup-production.py disable
python3 cleanup-production.py enable
```

没有成功标记且状态 `active=true`，不能说线上已经开启。首次删除须等上传缓冲/引用过期/隔离期，不会立即清掉全部历史存储。失败时保留 private 及安全输出；不要覆盖已安装旧包，不要绕过二进制校验或恢复数据库。

## 前端与手机

此次 GC 改动不涉及前端缓存或原生插件，无须为它单独发 WGT。若之前的群水位同步尚未发布到客户端，仍需发布相应前端并做三端验收，不能把后端升级视作旧 App UI 已同步。以下构建/发布说明继续有效：

## 7. 前端服务器：更新 H5

本轮仅改部署配置不需要额外前端修改；但如果现网仍未包含之前的群水位同步代码，必须同步发布当前分支 H5 和 App 资源，不能只上后端便开启清理。

在本机 `IM-APP-fronend`：

```powershell
npm run type-check
npm run test:unit
npm run build:h5
```

1. 在前端 `8.217.171.178` 宝塔「网站 → 正式域名 → 设置」确认真实站点根目录，保留旧 `index.html` 和资源。
2. 上传本次 `dist/build/h5/` 的内容：先传新增资源，最后替换 `index.html`。不要再套一层 `h5` 目录。
3. 不清空整个站点，不删除旧哈希资源、`/testapp/`、安装包、下载页、证书和原 Nginx 代理。
4. 浏览器强制刷新，确认登录、收发、媒体、收藏、转发正常。H5 使用同源 `/api/v1`，不要把后端 HTTP IP 写进 HTTPS 页面的请求地址。

## 8. iPhone / Android：WGT 内部验收，再发布目标渠道

- 本轮不换原生插件/权限，不重新签名 APK/IPA。先核对目标壳 appid、实际原生版本、当前资源版本和更新渠道。
- 保留目前已经验证可登录的 App API 地址；不要顺便变更域名或代理。内部资源用 `VITE_UPDATE_CHANNEL=canary`，客户版本按实际 `test/prod`；WGT 也能改变渠道，不能混发。
- 纯构建可用 `npm run pack:wgt -- --build --channel=canary`；会提升资源版本，但不上传、不发布。`pack:wgt:canary/customer` 自带 `--publish`，不是纯构建。
- 发布前参考前端 WGT 文档核对 `min-native` 与实际目标壳。内部渠道验收通过后才用明确客户渠道发布；不能因历史文档写了 100 就假设两端壳都为 100。
- 发布接口使用已验证可达的 **HTTPS** 网站入口和本机 Git 忽略的内部发布密钥文件，不把 key 放命令行/聊天，不通过公网 HTTP 传发布密钥。
- 真机两端都检查更新后的关于页版本，完成文字/图片/视频/语音/文件、收藏、转发、冷启动、离线重连、切账号和水位同步。H5 测试不能替代原生验收。

如果没有可接收 canary 的内部壳，先确认可用的内部测试分发方式，不能把未验收版本直接推给现有客户。WGT 不等于新 APK/IPA 下载包；本轮不替换现有下载页里的原生整包。


## 验收与暂停

以新包 `ACCEPTANCE.md` 和 `OBJECT-GC.md` 的真实状态为准，完整 OpenIM/Kafka、自然时间回收和真机验收仍需执行。不要在正式群灌 501 条、改线上时钟或手改账本加速测试。

关闭任务不会恢复已经过期的消息或已经删除的文件。保留新引用保护程序，禁止回滚到未实现 managed-v1 围栏的旧写入进程；禁止清空账本、降低 min_seq、删除映射或 tombstone。出现问题先 `disable`，再依据安全输出诊断。


## 官方公告上线顺序

业务 API 使用 `MIGRATIONS_MODE=verify` 的环境，在切换新 API 镜像前，通过现有增量 SQL 流程在业务库执行 `IM-APP-server/migrations/074_official_announcements.sql`。保留模式发布包已包含该 SQL，保留模式的清理脚本只应用消息保留所需的迁移。先确认 `official_announcements` 和 `official_announcement_reads` 已建表，再切换业务 API。

管理 API 连接同一业务库，通过现有管理端迁移流程执行 `IM-APP-admin/migrations/016_official_announcement_permissions.sql`，随后更新管理前端。超级管理员可在「APP配置 → 官方公告」发布和撤回公告，也可以把查看或写入权限授权给其他角色。原生客户端首次连接公告 API 后显示入口。

## 端到端加密后端的发布与恢复

`codex/e2ee` 目前包含 MLS 原型、OpenIM 历史传输探针、业务 API 的候选实例模式，以及单容器发布与恢复脚本。生产应用还没有启用端到端加密。后续加密 API 以默认关闭的方式引入，先在独立测试环境验证，再按账号和新建会话试点。

### 保留旧实例的上线顺序

1. 先在隔离环境验证旧版和候选版共享兼容的数据库结构。覆盖登录、普通消息、图片、转发、推送注册和客户端重连。另行验证密文投递、离线同步、历史读取和密钥状态恢复。演练切回并记录实际耗时。记录通过验收的候选镜像摘要，生产环境按该摘要部署。
2. 生产候选 API 使用单独的容器和仅回环可达的端口。在它自己的私有 Compose 覆盖层设置 `API_PROCESS_MODE=http-only`、`MIGRATIONS_MODE=verify` 和 `SEED_DEMO=false`。该模式仍提供 HTTP 接口，APNs 队列消费者、收藏归档、群保留、IM 同步和转发任务继续由旧实例处理。生产 Worker、OpenIM 回调入口和 WebSocket 继续指向原实例或原上游。保留旧实例的镜像、端口和代理配置。
3. 先验证候选本机就绪，再给受控测试流量开放，默认保持加密关闭。通过业务回归后，使用已核对的上游配置切换业务 API 流量。先执行 `nginx -t` 再平滑重载。候选健康异常或业务回归失败时恢复上一版上游配置，再次校验并重载，随后确认登录和消息路径已经恢复。开通加密会话后，切回目标必须能保持加密读取和会话策略。
4. 另行演练后台任务接管，再安排旧实例下线。只要旧实例仍负责后台任务，就要持续检查任务积压和失败率。WebSocket 和 OpenIM 服务的升级单独处理。

`http-only` 不代表 API 只读。候选处理的测试请求可能产生业务写入，只使用约定的测试账号和会话。真实容器并行运行、流量切回和后台任务接管均需实测，通过后再采用上述发布步骤。

### 单台宝塔：关闭加密的兼容性验证

原生 iOS 和 Android 已接入试点版 MLS 会话握手、设备登记和消息收发链路。单台生产服务器仍应先做关闭名单的兼容性验证：部署时保持管理后台开关关闭、名单为空，不导入试点账号或设备指纹。完整试点步骤见 [`E2EE_PILOT_RUNBOOK.md`](E2EE_PILOT_RUNBOOK.md)。

`E2EE_PILOT_ENABLED` 是业务 API 的启动配置，未设置时默认关闭；它决定试点 API 路由及 OpenIM 密文门禁是否注册。后台名单开关是另一层动态策略，必须保持关闭、名单为空，普通用户才不会进入试点。首次兼容性验证保持现网 Compose 输入不变，不执行 `076` 至 `078`，不改 OpenIM 回调。开启试点路由需要重启 API；现有 `redeploy.sh --require-e2ee-off` 只用于关闭试点的兼容版本，不能用它切换到开启状态。

1. 从宝塔终端核对当前运行的 API、镜像和业务库，记录现网使用的 `.env`、Compose 文件与私有覆盖参数。先在私有备份目录保留当前 `IM-APP-server`、部署脚本、上述配置和相关代理及回调配置，另记录正在运行的 API 镜像 ID，保留该镜像。核对最近的业务数据库备份可读；执行增量 SQL 前另做一份数据库备份并验证。备份放在网站根目录之外，检查剩余磁盘空间，不在切换窗口清理旧镜像。
2. 把待验证的完整 `IM-APP-server` 源码和本版 `deploy/redeploy.sh` 上传到不对外开放的新目录。源码必须包含当前分支新增文件；不要覆盖线上源码、`.env` 或 Compose 文件。下例假定候选放在 `/root/im-app-e2ee-candidate`，且线上 Compose 位于 `/www/wwwroot/deploy`。路径按实况核对。

```bash
export REDEPLOY_COMPOSE_DIR=/www/wwwroot/deploy
export REDEPLOY_SOURCE=/root/im-app-e2ee-candidate/IM-APP-server
script=/root/im-app-e2ee-candidate/redeploy.sh
# 如现网另有私有配置，在下列每条命令末尾按原顺序附上实际的
# --env-file FILE 和 --compose-override FILE；也保留实际的 REDEPLOY_OVERLAY。
bash "$script" --check --require-e2ee-off
```

3. 只有只读检查通过、现网与候选的基础数据库结构兼容、且接受 API 重建可能造成的短暂请求失败或重连时，才在白天低峰运行 `bash "$script" --require-e2ee-off`。本操作只替换业务 API，不重启 PostgreSQL、Redis 或 OpenIM。检查登录、普通私聊、群聊、图片收发、批量转发和断网重连，观察接口错误率和延迟。短暂停顿也不可接受时，先按上文保留旧实例的方式演练。
4. 启动或健康检查失败时脚本尝试恢复上一镜像。若健康检查正常但业务测试失败，沿用同一配置和参数运行 `bash "$script" --rollback --require-e2ee-off`，再复测登录和消息发送。常规回滚切镜像，不恢复旧库快照，避免覆盖切换期间新增数据。该回滚只适用于尚未启用加密会话的这次兼容性验证。

真正开启试点时，在确认客户端与实际 OpenIM 链路通过验收后，将总开关和设备指纹名单传入候选 API 容器。只写宿主机 `.env` 不保证变量会进入容器；使用私有 Compose 覆盖层的 `services.api.environment` 并在候选上验证。变更环境属于配置切换，不能用要求与现网配置一致的 `redeploy.sh` 绕过指纹检查。分阶段隔离测试可以显式关闭暂时不用的子开关；总开关关闭时，任何子开关都不会启用试点。

### 设备目录试点的增量迁移

默认保持 `E2EE_PILOT_ENABLED=false`。启用封闭设备试点前，使用现有增量迁移流程执行 `076_e2ee_devices.sql`。先在隔离环境演练，下列命令使用已核对的业务库连接参数，给新表外键获取锁的等待时间设上限。事务获取锁超时后退出，留待下一个窗口重试。

```bash
PGOPTIONS='-c lock_timeout=2s -c statement_timeout=15s' \
  psql -X --single-transaction -v ON_ERROR_STOP=1 -f IM-APP-server/migrations/076_e2ee_devices.sql
```

隔离环境仅测设备目录时，在候选 API 容器设置 `E2EE_PILOT_ENABLED=true`、`E2EE_KEY_PACKAGES_ENABLED=false`、`E2EE_CONVERSATIONS_ENABLED=false` 和 `E2EE_PILOT_DEVICE_KEYS`，账号与首台设备指纹须独立核对。启用试点要求 JWT 签名密钥至少 32 字节。设备试点期间可关闭总开关或把流量切回旧实例，增量表和已登记设备保留以便复测。一旦启用加密会话，回滚目标还须支持加密历史及会话策略。

MLS 密钥包试点可用 `E2EE_KEY_PACKAGES_ENABLED` 单独收窄范围。只在隔离环境或获准的候选实例启用。按同样的单事务和短锁等待方式应用 `077_e2ee_key_packages.sql`，再给候选 API 打开该阶段。关闭或切回旧版时保留两次迁移及已领取记录，避免恢复试点时重复分发。设备目录 `076` 可单独验证和启用。

### 单聊加密策略的增量迁移

在启用 `E2EE_CONVERSATIONS_ENABLED` 之前，预发和生产数据库都必须执行 `078_e2ee_conversation_policies.sql`，并确认 `e2ee_conversation_policies`、`e2ee_conversation_proposals` 两张表及待处理提案索引存在。沿用前述短锁、单事务方式：

```bash
PGOPTIONS='-c lock_timeout=2s -c statement_timeout=15s' \
  psql -X --single-transaction -v ON_ERROR_STOP=1 -f IM-APP-server/migrations/078_e2ee_conversation_policies.sql
```

打开完整试点前，确认 `076`、`077`、`078` 均就绪，客户端密文链路已在隔离环境验收，且实际 OpenIM 单聊发送前回调已指向读取同一业务库且支持加密门禁的实例。确认 `beforeSendSingleMsg` 覆盖全部单聊消息类型并设为 `failedContinue: false`，实测回调不可用时也不会放行；后台代发等其它单聊写入入口也必须通过同一策略检查。候选 API 的 HTTP 流量切换不会自动更改 OpenIM 的回调目标。

按 [E2EE_PILOT_RUNBOOK.md](E2EE_PILOT_RUNBOOK.md) 的顺序做：先只部署管理后台，添加测试账号并在隔离环境测完加密，最后才替换线上业务 API。线上这一步使用 `redeploy.sh --require-e2ee-off`，健康检查失败会自动回到上一镜像，也可以手工 `--rollback`。这一步不开启加密路由，普通用户仍走明文。隔离测试通过之前，不要执行 `076` 至 `078`，也不要把 `E2EE_PILOT_ENABLED=true` 写进线上容器。

名单和开关保存后由业务 API 动态读取，无需重启。关闭管理后台开关或移出名单会停止新建加密会话，并暂停已有加密会话的发送；不会影响普通会话。H5、原生 iOS 和 Android 已接入试点版 MLS 消息链路。本地已完成隔离构建、互操作和 Android instrumentation 验证；正式签名包与生产 OpenIM 回调环境仍须按试点手册单独验收。生产环境的管理后台试点开关保持关闭，名单保持为空。

回滚时保留迁移和策略数据，只切回仍支持密文门禁和会话策略的兼容版本，并验证客户端仍能读取加密历史。旧版不具备门禁时，如无兼容版本，先确保受影响的会话停止发送，再切回普通业务流量；无法隔离时，保留原回调实例或暂停切换。

### 单容器恢复预案

### 切换前

1. 在隔离环境演练正常发布、候选启动失败、健康检查失败和人工回滚。上线前核对旧版登录、OpenIM 令牌、私聊、群聊、图片、转发及 WebSocket 重连。测试完成后记录可接受的中断时间及回滚时间。
2. 用 `bash /www/wwwroot/deploy/redeploy.sh --check` 检查线上实际配置。若现网使用额外的保留策略配置，每次 `--check`、发布、`--rollback` 都按现网原有顺序重复传入 `--env-file <实际私有环境文件>` 和 `--compose-override <实际覆盖文件>`。脚本会对比运行中容器的 Compose 配置指纹，要求业务 API 使用 `MIGRATIONS_MODE=verify`。缺少或带错覆盖层时，检查应中止。
3. 确认上一版支持当前生产数据库结构、OSS 配置和群保留围栏。后续加密后端的 SQL 采用增量兼容变更，单独执行并用旧镜像复测。回滚时保留已写入的表和加密数据。若旧 API 无法安全处理已经启用的加密会话，先暂停新启用和受影响的加密写入，只回到仍支持加密读取与会话策略的兼容版本。

### 执行顺序

```bash
# 运行正常发布前先执行只读检查。附上现网使用的额外参数。
bash /www/wwwroot/deploy/redeploy.sh --check
bash /www/wwwroot/deploy/redeploy.sh

# 如果应用健康但业务回归失败，按相同的附加参数手动恢复。
bash /www/wwwroot/deploy/redeploy.sh --rollback
```

发布脚本在候选镜像构建完成后，以实际运行的镜像 ID 保存上一版。容器重建失败、候选镜像不符合预期或健康检查失败时，会自动恢复并再次验证上一版。返回码 `4` 表示候选发布失败、上一版已恢复并通过健康检查；回滚也失败时，会返回错误并保留恢复记录。人工回滚使用 `/var/lib/im-app/redeploy/im-app-api.rollback` 对应的最新切换记录。恢复依赖本机保留的旧镜像与原 Compose 输入，发布窗口内保留 `rollback-*` 镜像，并协调其它会重启同一 API 的部署操作。

脚本只替换 `api`。现有单 API 容器的重建可能造成短暂重连，因此这套脚本作为单容器恢复预案。要求保护现有用户的加密首发采用上述保留旧实例的流程。消息加密一旦启用，客户端无法加密时应暂停该会话发送，避免发成明文。
