# 手机单设备登录和换机补收

Android 和 iOS 共用一个手机席位。桌面网页和手机浏览器使用平台 5，继续走网页登录。手机接管先撤销旧业务会话和 SDK 票据，再等各消息网关确认断开旧手机，之后给新手机签发凭据。

## 服务端联调

- 互踢使用业务库迁移 `071_mobile_im_sessions.sql`。OpenIM Auth 和全部消息网关使用同一基线的补丁产物。两种进程均设置 `IM_APP_MOBILE_SEAT=true` 后，业务 API 才开启 `OPENIM_MOBILE_SESSION_TAKEOVER=true`。两个开关均默认关闭。`deploy/openim-retention/build-release.cjs` 和 `deploy/oss-production/build-bundle.cjs` 都会打包对应进程。
- 换机补收还需要 `072_mobile_delivery.sql` 和 `OPENIM_MOBILE_DELIVERY_SYNC=true`。仅声明支持落库确认的原生 SDK 会取得送达凭证。该凭证限用于手机送达接口，旧会话被替换后随即失效。
- 老 App 从缓存启动时可能直接连 OpenIM。上线切换前应确认在役手机端支持重新登记。新版客户端启动时使用真实原生平台向业务 API 登记，收到明确的鉴权拒绝后停止使用缓存票据。

### 正式服单账号灰度

- 业务 API、OpenIM Auth 和每个消息网关必须同时使用本次二进制及**相同**的 `IM_APP_MOBILE_SEAT_USER`。值是选定账号的内部业务 UUID 去掉连字符后的 32 位小写十六进制，不是手机号，也不由客户端传递。
- 缺少有效范围不会回退全量。`APP_ENV=oss-production` 强制单账号；隔离测试环境要跑全量，需在业务 API 和 OpenIM 都显式设置 `IM_APP_MOBILE_SEAT_ALL_USERS=true`，且都不设置单账号变量。正式服不要直接使用 staging Compose 或首次 OSS 切换脚本。
- 正式切换前保留现网 Compose 层、私密 override、签名 key、旧镜像，并做当次备份；只执行审核后的增量迁移，只切换应用服务。关闭开关或回滚旧应用镜像不会恢复已撤销的会话，不要回灌旧库。
- 验收用灰度账号和一个非灰度账号，确认后者行为不变。灰度账号在新旧手机和网页重新登录以取得新会话凭据；消息网关重启时的短时重连不属于账号互踢。

## 原生 SDK 调试构建

通过 `core/apply.cjs` 修改独立源码副本。脚本只接受 iOS `v3.8.3-yike.1` 的 `ee4469aed8e28807a90cb33d14a51282028e195b` 和 Android `v3.8.3-patch.10` 的 `322b0a9df530a6192997564e48ac4f27be6df587`。两个基线均执行以下测试。

```sh
go test -race ./pkg/delivery ./pkg/db ./internal/interaction ./internal/conversation_msg ./open_im_sdk -run '^TestMobileDelivery'
```

在临时 Go 构建环境中使用 `golang.org/x/mobile` 的 `a1d90793fc63015513ae877a689ddcc0903750ae` 构建 `gomobile` 和 `gobind`。临时源码副本的 `go.mod` 也需引用此版本的 `golang.org/x/mobile/bind`。

- iOS 使用 `gomobile bind -trimpath -iosversion=15.0 -target=ios,iossimulator -o OpenIMCore.xcframework ./open_im_sdk/ ./open_im_sdk_callback/`。将产物和一个版本仍为 `3.8.3-hotfix.15`、声明 `vendored_frameworks = 'OpenIMCore.xcframework'` 的本地 `OpenIMSDKCore.podspec` 放在同一目录。在隔离工程中设置 `IM_APP_MOBILE_CORE_POD_DIR` 后执行 `pod install` 并构建 Debug。默认 Pod 锁保持原版本。
- Android 自定义 AAR 使用上述 Android Core 基线的 gomobile 构建，保持现有 Java 包名 `open_im_sdk` 及应用需要的 ABI。Debug 构建将生成的 AAR 路径传给 `IM_APP_MOBILE_CORE_AAR`。普通构建仍使用原锁定 AAR。

## 行为与验收

消息写入 SDK SQLite 时在同一事务登记具体序号。定时批量确认后，服务器将相邻区间合并。登录时拉取当前账号的送达记录，SDK 在调用下载接口前扣除已确认的序号。历史分页同样检查区间，实时消息正常入库，网页已读和手机送达各自独立。同机本地历史仍由 SDK 直接读取。

升级时从旧手机当前保留的成功入库消息分批回填。旧手机在回填或确认前已被替换时，服务器只知道已收到确认的区间。未知序号允许补拉，避免误丢未收消息。首轮同步沿用 SDK 的每会话批量上限。历史分页先跳过已确认区间，再分批请求更早的缺口。

隔离环境验收用同一账号在 Android、iOS 和网页登录。覆盖同系统换机、双向换机、旧机断网重连、换机时网关故障重试以及网页持续收发。用旧机已落库但未读的 A 和旧机离线期间网页读过的 B，核对新机只请求缺失序号并对比下载字节数。iOS 前后台分别向免打扰群和普通群发送消息，核对红点、数字和通知横幅。
