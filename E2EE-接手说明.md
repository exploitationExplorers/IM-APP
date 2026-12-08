# `codex/e2ee` 接手说明

这个分支做封闭试点的端到端加密：后台名单里的测试账号走 MLS 单聊文字密文，普通用户继续走明文。生产默认关闭，`E2EE_PILOT_ENABLED=false`，后台开关关闭、名单为空。

详细部署命令见 [deploy/E2EE_PILOT_RUNBOOK.md](deploy/E2EE_PILOT_RUNBOOK.md)。方案背景见 [docs/IM端到端加密开发方案.md](docs/IM端到端加密开发方案.md)。独立协议验证见 [verification/e2ee/README.md](verification/e2ee/README.md)。

## 当前状态

- 业务 API、管理后台、原生 iOS / Android、H5 设备页都已经接到试点链路。
- 验收范围仍是名单内两个测试账号之间的**新建单聊文字**。群聊、媒体、多设备、正式包都还没做。
- 隔离环境的双端实机收发、离线历史、杀进程恢复、真实 Compose 回滚还没跑过。
- 不要把本机 Debug APK 或 iOS 模拟器构建当正式发布包。普通 Debug / Release 默认关闭 MLS 数据面。

## 这次补上的缺口

- Android 拉历史和本地记录时，按 SDK 会话 ID 和 OpenIM `clientMsgID` 解密。Welcome 在读历史时完成加入，不进时间线。自己发出的密文用发送时留下的明文恢复。
- Android 领取密钥包后核对账号、设备公钥、有效期，并用对端设备公钥验签名。iOS 原本已有这组校验。
- 两边同时发起时，用户 ID 较大的一方先等对方 Welcome。提案冲突就稍后重试。Welcome 发出后如果对方还没确认，下次发送会重发 Welcome。
- 设备激活后把未领取的一次性密钥包补到 4 份。上传响应里的 `available` 是还剩几份；达到限额后暂停 15 分钟再试。
- iOS 收消息时用 SDK 的 `getConversationIDBySessionType` 得到会话 ID，再和密文里的会话 ID、消息 ID 比对。对不上就拒绝解密。
- 密钥包上传接口现在返回 `packageHash` 和 `available`。

## 关键入口

| 位置 | 作用 |
|---|---|
| `IM-APP-server/internal/handler/e2ee_*.go` | 试点状态、设备、密钥包、会话提案 |
| `IM-APP-server/migrations/076_e2ee_devices.sql` 起三条 | 试点表，只加表不删旧数据 |
| `IM-APP-admin/` 的 `e2ee_pilot` 与 `migrations/017_e2ee_pilot_permissions.sql` | 后台名单和开关 |
| `IM-APP-system/src/components/EncryptionPilotSettings.vue` | 后台页面：功能开关 → 端到端加密试点 |
| `IM-APP-ios/IMNative/NativeE2EE.swift`、`NativeIMService.swift` | iOS 登记、握手、收发 |
| `IM-APP-android/.../security/NativeE2EE.kt`、`chat/OpenIMGateway.kt` | Android 登记、握手、历史解密 |
| `IM-APP-e2ee/` | 共享 OpenMLS 核心，默认不链进正式包 |
| `deploy/redeploy.sh` | 只替换业务 API；`--require-e2ee-off` 用于关闭试点的兼容发布 |

## 建议开发顺序

1. 先只部署管理后台（管理 API + 管理前端），执行 `017` 权限迁移。不要重建业务 API，不要跑 `076`–`078`。
2. 在后台添加两个互为好友的测试账号内部 UUID，先不要打开「允许名单内的账号试点」。
3. 用独立 OpenIM、业务 API、数据库测加密。不要把测试容器接到线上流量。
4. 隔离通过后，用 `bash deploy/redeploy.sh --require-e2ee-off` 替换线上业务 API。健康检查失败会自动回到上一镜像；业务回归失败用同一套参数 `--rollback`。这一步不开启加密路由。
5. 线上普通聊天正常后，才在低峰执行 `076`–`078`，再通过 Compose 覆盖层把试点路由写进 **api 容器**。只改宿主机 `.env` 不会生效。后台开关先保持关着。
6. 已经有加密会话之后，不能退回不认识密文的旧镜像。出问题先关后台开关，让这些会话暂停发送，不要退回明文。

`redeploy.sh` 不能跨 Compose 配置切换。现网如果还有私有 `--env-file` / `--compose-override`，检查、发布、回滚都要按同样顺序带上。

## 还没做完

- 带 MLS 的 iOS、Android 测试包要重编并安装，保留 Release / Archive 门禁。
- 两对专用账号分别从 iOS 和 Android 发起首条消息：后台名单、设备登记、双向密文、离线历史、杀进程恢复、去重。
- 普通账号单聊和群聊回归；关闭后台开关后已有加密会话不得退回明文。
- 群聊、图片语音视频、多设备、正式签名包都不在本轮范围。
