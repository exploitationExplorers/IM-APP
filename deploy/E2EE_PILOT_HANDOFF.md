# E2EE 原生试点交接（2026-12-07）

从 `codex/e2ee` 接手。当前没有部署线上，也未达到开启试点的门槛。生产保持 `E2EE_PILOT_ENABLED=false`、后台试点关闭、名单为空。后续同学入口见仓库根目录 `E2EE-接手说明.md`。

## 已接入和已验证

- 业务 API 和管理后台已接入内部用户 UUID 名单、试点开关、设备指纹登记、密钥包发布与领取、单聊加密策略。当前验收范围是名单内测试账号之间的单聊文字。
- 原生 iOS 和 Android 已接入设备激活后发布密钥包、从设备存储取出私钥处理 Welcome、等待对端确认再发正文密文的流程。主要入口见 `IM-APP-ios/IMNative/NativeE2EE.swift`、`IM-APP-ios/IMNative/NativeIMService.swift`、`IM-APP-android/app/src/main/java/com/im/nativebootstrap/security/NativeE2EE.kt` 和同一应用下的 `chat/OpenIMGateway.kt`。
- iOS 工程静态检查 9 项通过。带 MLS 的 ARM64 模拟器构建命令曾退出 0，产物目录有 `IMNative.app`，但日志有 Xcode 诊断，仍需重新构建并安装验证。Android 的 MLS Kotlin 编译通过早于最后一批设备级密钥包改动，也要重跑。构建与独立验证入口见 [E2EE 验证说明](../verification/e2ee/README.md)。
- 本机 Docker API 在交接前未连通。真实 OpenIM 双端投递、离线历史、进程重启恢复和实际 Compose 回滚未验收。

## 这次补上的缺口

- Android 历史和本地记录会按 SDK 会话 ID、OpenIM `clientMsgID` 解密；Welcome 会在拉历史时完成加入，不进时间线。本机发出的密文用发送时留下的明文恢复。
- Android 领取密钥包后核对账号、设备公钥、有效期，并用对端设备公钥验证上传签名。iOS 原本已有这组校验。
- 两端在提案冲突时等待对方的 Welcome，而不是各建一套会话。Welcome 发出后如果对方还没确认，下次发送会重发 Welcome，而不是直接失败。
- 设备激活后把未领取密钥包补到 4 份。上传响应里的 `available` 表示还剩几份；达到每日限额后停止。
- iOS 收消息时用 SDK 的 `getConversationIDBySessionType` 得到会话 ID，再和密文里的会话 ID、消息 ID 比对。对不上就拒绝解密。

隔离环境的双端实机收发、离线历史和杀进程恢复还没在这次跑过。线上仍保持试点关闭。测试顺序见 [宝塔试点手册](E2EE_PILOT_RUNBOOK.md)：先部署管理后台，添加测试账号，在隔离环境测加密，最后才用可回滚的关闭试点版本替换线上业务 API。

## 还要你这边做的验收

1. 重编并安装带 MLS 的 iOS、Android 测试包。保留 Release 和 Archive 门禁，不要把这次 Debug 包当正式包。
2. 用独立 OpenIM、业务 API 和数据库，准备两对互为好友的专用账号，分别从 iOS 和 Android 发起首条消息。实测后台名单、设备登记、双向密文、离线历史、杀进程恢复和去重。确认普通账号单聊和群聊照常，关闭后台开关后已有加密会话不会退回明文。
3. 按手册演练默认关闭的兼容部署。`redeploy.sh` 不能跨 Compose 配置切换。已有加密会话时，回滚目标必须保留加密策略和密文门禁。记录隔离验收证据后再安排线上低峰试点。
