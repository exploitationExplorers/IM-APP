# 易可聊 iOS 送审核对记录

2026 年 12 月 8 日 · `codex/ios-app-store-release` · 基线 `955d1d3` · 模拟器验证代码 `16d1142`

Apple 拒绝的是 1.0.166（Build 283）。已在 App Store Connect 核对 2026 年 12 月 1 日和 12 月 7 日的反馈，两条均引用 Guideline 5.6，指出有功能似乎在审核期间被隐藏。两条反馈均未列出功能名称、页面或复现步骤。2026 年 12 月 8 日后台已有一条请求 Apple 澄清的消息。Ad Hoc Build 298 属于另一条分发流程。

| 排查项 | 结果 |
| --- | --- |
| 动态配置 | 本上架分支删除 iOS 对 `config/features` 的读取。打开群聊时按固定流程同步群名称与可见范围；群主、管理员和成员的正常权限差异保留。服务端实际运行的配置尚未核对。 |
| 外部更新 | 删除更新检查入口、外部安装跳转、清单下载解析、外部分发脚本及独立测试配置。通过 App Store Connect 分发的构建可以继续走 Apple TestFlight。 |
| 远程通知 | 删除 APNs capability、entitlements、设备注册和通知跳转。保留前台本地提醒。固定版 OpenIM 在转发远程媒体时仍需非空 JSON 结构；该结构没有推送文案、声音或角标。 |
| WebView 和隐藏入口 | App 内协议与隐私政策从本地资源加载，禁用 JavaScript，导航限于包内法律文档。已核对客户端未匹配到群发助手、内部诊断、远程更新或远程推送注册入口；此结论不覆盖运营后台的实时配置。 |
| 隐私清单 | 修正 MJExtension 3.4.2 清单中空的 `NSPrivacyAccessedAPITypes`，保留其余声明和 App 自身的清单。CocoaPods 生成的资源目标直接引用修正清单，未改已签名的包。 |

已用 `mjmirza/app-store-compliance`（规则 v2.5.7）扫描上架分支，检查 Debug 模拟器产物的 Info.plist、二进制与两个隐私清单。Xcode 模拟器已安装并启动；工程检查 9 项、IMCore 215 项通过。源码扫描中的隐私政策提示需结合包内文件和商店后台核验；出口合规题应按实际加密使用答复。扫描、编译和启动均不能代替实际账号、网络及签名归档验证。

## 模拟器回归

候选代码为 `3bf1b62`。iPhone 和 iPad 均使用独立的 Debug 包和从空会话登录的尾号 8612 测试账号，iPhone 重启后恢复原会话。

| 流程 | 实测结果 |
| --- | --- |
| 私聊和群聊 | iPhone 打开 `QA1129` 私聊和 `TestGroup-1129` 群聊并看到历史消息。上翻后点击「↓ 最新」回到会话底部。iPad 打开「初心帮123」，从顶部公告进入公告列表。 |
| 媒体和转发 | iPhone 打开群聊历史原图，向 `TestGroup-1129` 发送一条文字、一张合成图片和两秒合成 MP4，均显示发送回执，本机可播放视频。把测试文字转发到 `QA1129` 后，目标会话显示该文字和回执，另发一条私聊测试文字也有回执。iPad 同版候选包从空会话登录后看到这五条新消息和媒体缩略图。多目标只验证选择操作，未实际批量发送。 |
| 检举和黑名单 | `TestGroup-1129` → 右上角「⋯」→「检举」→「垃圾广告」可打开说明和截图表单。`QA1129` 好友详情 → 右上角菜单 →「加入黑名单」显示确认框。只验证到表单或确认入口。 |
| 好友、群和注销 | 已打开添加朋友、按群号添加群聊和创建群聊的选人页面。iPhone「我的」→「编辑资料」→「注销帐号」可到注销页面。实际添加、建群和注销均未提交。 |

`TestGroup-1129` 为两人测试群，公告为 `announcement-test-1129`。本次跨设备检查使用同一个账号，未登录对方账号核对接收。iPad 上同名旧包的结果已用候选包重测。

iPad 初次打开已同步的视频时，播放器报 `AVFoundationErrorDomain -11828`。同一 MP4 的服务器完整响应与发送文件字节一致，完整及分段响应分别是 200 和 206，媒体类型均为 `application/octet-stream`。AVFoundation 对同一远端地址指定 `video/mp4` 后可识别出一条视频轨道，时长两秒。候选分支复用 `AVURLAssetOverrideMIMETypeKey`，根据已知聊天对象的扩展名确定类型。iOS 15–16 先尝试流式播放，仅在播放器无法识别格式时按现有大小限制下载。OpenIM 消息格式、上传和服务端配置均沿用现有实现。工程检查 9 项及 IMCore 测试 216 项通过。带模拟器签名的修复包在 iPad 上重新打开原视频，确认画面播放到末尾。一次无应用签名的 Debug 安装被模拟器钥匙串拒绝（`-34018`）；恢复模拟器签名后原会话正常恢复。当前可用模拟器为 iOS/iPadOS 27.2，iOS 15–16 的下载路径仅执行了代码审查。

## 商店资料和正式构建

App Store Connect 原技术支持页为 `/official/`，隐私政策页为 `/legal/`。当前 Mac 直连检查中，两个地址和正式后端的公开国家区号接口均返回 HTTP 200。检查覆盖公开页面和接口，实际审核网络、登录、消息网关和媒体上传另行验证。原支持页含旧版 iOS 站外下载入口。[独立技术支持页](../官网/support.html)已备好，可部署到 `/official/support.html`，上线后核对 HTTPS 和邮箱入口，再将后台技术支持 URL 指向该页。此前看到的线上群内容、旧下载入口和下述灰度配置，均无证据表明是 Apple 的 5.6 触发点。

### 生产配置核对

服务端有 OpenIM 移动端会话接管及消息同步的账号灰度。仓库默认值为关闭。启用后，[移动端灰度配置](../IM-APP-server/internal/config/mobile_seat.go)按业务账号 ID 匹配，[登录会话](../IM-APP-server/internal/handler/auth.go)和 [IM 令牌](../IM-APP-server/internal/service/im.go)执行不同的会话控制。部署时只核对 `OPENIM_MOBILE_SESSION_TAKEOVER`、`OPENIM_MOBILE_DELIVERY_SYNC` 的开关，以及 `IM_APP_MOBILE_SEAT_USER` 是否匹配审核账号，记录匹配结果即可。生产实际值待核对。若审核账号被单独纳入灰度，应以普通用户的正式配置验证审核流程，再决定是否调整灰度范围。此项涉及会话和投递，修改需先核对生产版本与影响。

### 隐私标签核对

现有商店标签只声明姓名、音频、照片或视频。姓名标为追踪，媒体标为不关联用户。下表是基于仓库证据的填写草稿，发布前按正在运行的后端、服务商用途和留存确认。参考 [Apple 的 App Privacy Details](https://developer.apple.com/app-store/app-privacy-details/) 和[包内隐私政策](IMNative/Legal/privacy.html)。

| Apple 数据类别 | 仓库证据与待确认项 |
| --- | --- |
| 电话号码、用户 ID | [业务账号模型](../IM-APP-server/internal/models/models.go)含手机号及用户 ID。用于注册、鉴权及消息功能，关联账号。 |
| 设备 ID | [登录会话](../IM-APP-server/internal/handler/auth.go)存入设备标识、账号 ID、IP、User-Agent 和平台。设备标识用于登录会话管理，关联账号。另核对 IP 及运行日志实际留存和用途后确认适用类别。 |
| 电子邮件或短信 | 站内私信和群消息含正文和参与者标识，用于投递、历史和同步。本轮跨设备实测可重新取回聊天文字。 |
| 照片或视频、音频数据 | [文件记录](../IM-APP-server/internal/repository/file.go)包含上传者与对象存储信息，[收藏记录](../IM-APP-server/internal/repository/favorite.go)可带发送者、会话和媒体信息。复核现有「不关联用户」标记，按头像、聊天媒体、举报或反馈附件的实际关联和留存填写。 |
| 其他用户内容、客户支持 | 个人简介、通用文件、举报说明等按用途核对其他用户内容。[反馈记录](../IM-APP-server/internal/repository/feedback.go)可关联用户、联系方式、正文和附件。核对客户支持是否符合 Apple 的可选披露条件。 |
| 姓名及追踪 | [业务账号模型](../IM-APP-server/internal/models/models.go)提供昵称字段。核对是否另行要求真实姓名。当前源码和固定依赖清单未找到广告追踪 SDK 或 ATT 调用；商店现有追踪声明须结合实际跨 App／网站广告、广告衡量及数据代理用途核实。 |

### 正式归档

App Store Connect 的 1.0.166 构建列表在 12 月 8 日显示最高为 283，进入分发详情时后台要求重新登录。正式归档前确认版本和可用构建号。前后端冻结并完成设备回归后，使用[正式归档脚本](scripts/archive_appstore.sh)打包。本机正式归档配置有匹配的分发证书和 App Store 描述文件。描述文件允许生产 APNs，导出后检查 IPA 实际签入的权限，确认无 `aps-environment` 和调试权限，并核对图标、发布配置、二进制和隐私清单，再用 Xcode Organizer 验证。当前尚未归档、上传或重新送审，后台标签和线上站点尚未更新。

## 原审核消息回复草稿

Hello App Review Team,

Your feedback on version 1.0.166 (build 283) cited Guideline 5.6 and indicated that a feature may have been hidden during review. We are preparing a new App Store build that removes external installation and update code, remote push registration and routing, and a server-configured switch for group information refresh. The in-app terms and privacy policy are bundled documents. Their viewer only opens the bundled legal pages. We also corrected remote video playback for supported formats when the storage service responds with a generic content type.

After signing in with the credentials in App Review Information, reviewers can find direct and group conversations under 聊天 (Chats). To report a group, open TestGroup-1129, tap the top-right menu to open group details, then select 检举 (Report). To find the block option, open the QA1129 contact profile and select 加入黑名单 (Block) from its top-right menu. Account deletion is under 我的 (Me) > 编辑资料 (Edit Profile) > 注销帐号 (Delete Account). Group administration controls depend on the user's group role.

Could you identify the feature or screen that triggered this finding and share the steps you used? If the behavior depended on account state, storefront, device, or iOS version, please include that context. A screenshot or recording, if available, would help us reproduce the issue. Thank you.
