# iOS APNs 消息推送配置

本次实现原生 iOS 单聊、群聊的新消息系统通知。通知使用通用文案，不包含聊天正文；前台由现有 SDK 本地提醒，远程通知前台不重复展示。点击远程通知后只打开当前登录账号对应的受校验会话。输入状态、自定义控制消息、撤回和系统事件不发送新消息提醒。好友申请、来电和 App 图标未读总数不在这次实现范围。

## Apple 与签名

1. 在 Apple Developer 对**实际安装包的显式 Bundle ID**启用 Push Notifications。工程 Debug 的 staging ID 和独立 TestFlight 的 Bundle ID 不可混用。工程可能同时由签名任务配置，最终以待安装包签名为准。
2. 创建具备 APNs 权限且覆盖目标 topic/environment 的 `.p8` 密钥，记录 Key ID、Team ID。密钥仅放服务端受限目录，不放源码、聊天、客户端包、日志。已有 `.p12` 或开发者账号本身不等于 APNs 已配置。
3. 用该 App ID 重新生成/更新 provisioning profile，确认其包含 `aps-environment`。开发 Debug 是 development；TestFlight/商店分发是 production。现有 Release/Archive 门禁不因推送而解除。
4. 工程新增 `IMNative.entitlements`，仅用于设备 SDK；Debug 对应 `NATIVE_APNS_ENVIRONMENT=sandbox` 和 `APNS_ENTITLEMENT_ENVIRONMENT=development`，TestFlight/Release 对应 production。若签名流程改变分发方式，两个值必须与**最终签名的 entitlement**一致，不能只改显示配置。
5. 在真机运行，允许系统通知。系统拒绝授权后要在 iOS 设置中重新打开，App 不能替用户强制授权。

## 业务服务端

通过服务进程环境变量配置；默认关闭，开启但配置不完整时启动失败：

```dotenv
APNS_ENABLED=true
APNS_KEY_PATH=/run/secrets/apns/AuthKey.p8
APNS_KEY_ID=<10-character-key-id>
APNS_TEAM_ID=<10-character-team-id>
APNS_TOPIC=<installed-app-bundle-id>
APNS_ENVIRONMENT=production
```

开发设备使用 `APNS_ENVIRONMENT=sandbox`；一套服务进程只服务一个 topic/environment。生产与沙盒应连接各自对应的客户端业务环境。服务出站需要访问 Apple APNs 的 443 端口并支持 HTTP/2/TLS。密钥文件权限建议 0600，只给服务运行账号读取。

需要 Redis 6.2+，开启持久化及适当的备份/恢复策略；Lua 使用跨 key 原子操作，当前实现要求单实例 Redis（不支持 Redis Cluster）。新推送登记独立于旧 `push-token` 日志桩接口，不迁移旧凭证，不改变 Android 通道。接口见 OpenAPI 和 `ios-apns.postman_collection.json`：

- `POST /api/v1/im/me/apns-token`：JSON `{deviceToken, environment, enabled}`，登录鉴权；设备令牌不记录日志。
- `POST /api/v1/im/me/apns-token/unregister`：JSON `{deviceToken, environment}`，只解绑当前账号持有的设备。

一个 token 只能属于一个业务账号；登记原子移动归属，旧账号迟到解绑、旧 APNs 拒绝结果不能删掉新登记。活跃登记保留30天，App 前台会刷新。每账号最多64个有效设备登记。退出时解绑；断网退出不能确认解绑时会显示警告，系统已排队通知也无法由服务器撤回，下一次登录成功登记会覆盖归属。通知不包含正文，点击时再次核对账号。

## OpenIM 回调：只开一个发送来源

使用 OpenIM 3.8 的 `callbackBeforeOfflinePushCommand`，**不从 afterSend 再发送 APNs**。官方 afterSend 的 CommonCallbackReq 没有 options，无法据此可靠判断禁止离线推送。离线回调在 OpenIM 在线状态、离线开关及接收设置筛选后给出 `userIDList`；业务服务再核对账号、当前全局接收选项、会话设置及群成员资格。当前全局策略通过官方 `/user/get_users_info` 的 `usersInfo[].globalRecvMsgOpt` 获取，缺少字段时停止推送而非默认允许。

保留原有 beforeSend/afterSend 审计回调配置。在 OpenIM `webhooks.yml` 的既有回调 base URL 下启用：

```yaml
# url 延用原有业务回调基址，末尾不要带具体 callbackCommand。
# 例如 https://<business-host>/internal/openim/webhooks/<existing-secret>
beforeOfflinePush:
  enable: true
  timeout: 5
  failedContinue: true
```

此回调仅负责原生 iOS 投递。回调超时或不可达时，OpenIM 应继续原有离线推送流程。回滚时先关闭 `beforeOfflinePush.enable`，再关闭 `APNS_ENABLED`，保留既有回调及旧版推送配置。

回调须来自 `OPENIM_WEBHOOK_ALLOW_CIDRS`，路径密钥与 `OPENIM_WEBHOOK_SECRET` 一致。反向代理也不得把含密钥的完整路径记入访问日志。本次路由延用现有内部回调鉴权基址约定；公开设备登记接口均使用静态 POST 路由。

业务服务提供唯一 APNs 发送通道；不要再给 OpenIM 另配同一 iOS App 的 APNs、极光、个推等供应商，否则可能重复通知。OpenIM 的 offlinePush 消息开关需要正常开启，不能为避免双发把整条离线流程关闭。原生 SDK 进入后台时仍走现有 setAppBackgroundStatus 桥接；后台状态上报失败、进程被系统挂起等情形需要真机验证。浏览器/其他设备在线时 OpenIM 的多端在线策略同样需要纳入验收。

回调成功不保证任务已入队。队列满或不可用时记录 `APNs queue enqueue unavailable`，允许 OpenIM 继续，未入队的原生通知可能漏送。4个消费者逐收件人发送，服务重启恢复 pending；每条任务最多存活1小时，队列最多10万任务。每设备消息去重24小时。429/5xx/403 的明确拒收保留任务重试；网络超时结果未知时不盲目重发，以免同条消息重复响铃。APNs 410/BadDeviceToken 条件清除无效登记，410 时间戳和登记版本均参与保护。监控 `APNs delivery incomplete`、队列积压及 `APNs queue ... unavailable`；旧任务到期后删除。

## 验证

本地隔离验证不连接生产数据库/Redis、不发送真实通知：

```sh
# 需先安装可用 redis-server；或指定隔离测试二进制路径。
IM_APNS_TEST_REDIS_SERVER=/path/to/redis-server go test ./internal/service ./internal/handler -run TestAPNs -race
```

iOS 执行工程引用检查、IMCore 推送路由测试和固定依赖 Debug 编译。模拟器 `simctl push` 只能证明通知展示/路由，不能证明 APNs、签名或送达成功。

上线前需要用两个隔离测试账号在真机完成：前台仅一次提醒；后台和锁屏单聊/群聊送达；通知点击及冷启动打开正确会话；会话/全局/本机免打扰均不响；拒绝系统通知、重新开启后恢复；退出和 A→B 切号不再打开 A 的会话；令牌变化重新登记；服务器重启恢复队列。用户强制结束 App 后的系统行为单独记录，不把后台常驻当作推送保证。

参考已核对的官方资料（2026-11-20）：

- Apple UserNotifications：Registering your app with APNs；Establishing a token-based connection to APNs；Sending notification requests to APNs。
- OpenIM `release-v3.8`：`internal/push/callback.go`、`internal/push/push_handler.go`、`pkg/callbackstruct/push.go`、`config/webhooks.yml`。部署前对照服务器实际固定提交，不能用其他平台能力代替。
- 原生固定 OpenIMSDK `3.8.3-hotfix.15` 的 `OIMDefine.h`：101–109、114、115、117 为聊天消息；113 为输入状态。本次不新增 SDK 推送注册方法，设备 token 通过业务接口管理。
