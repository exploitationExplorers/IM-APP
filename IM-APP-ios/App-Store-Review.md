# 易可聊 iOS 送审核对记录

2026 年 12 月 8 日 · `codex/ios-app-store-release` · 基线 `955d1d3`

Apple 拒绝的是 1.0.166（Build 283）。拒审消息引用 Guideline 5.6，但没有指出具体页面或复现条件。此前的 Ad Hoc Build 298 是另一份构建。下列修正和核对不能单独证明 5.6 的触发原因已消除。

| 排查项 | 结果 |
| --- | --- |
| 动态配置 | 本上架分支删除 iOS 对 `config/features` 的读取。打开群聊时按固定流程同步群名称与可见范围；群主、管理员和成员的正常权限差异保留。服务端实际运行的配置尚未核对。 |
| 外部更新 | 删除更新检查入口、外部安装跳转、清单下载解析、外部分发脚本及独立测试配置。通过 App Store Connect 分发的构建可以继续走 Apple TestFlight。 |
| 远程通知 | 删除 APNs capability、entitlements、设备注册和通知跳转。保留前台本地提醒。固定版 OpenIM 在转发远程媒体时仍需非空 JSON 结构；该结构没有推送文案、声音或角标。 |
| WebView 和隐藏入口 | App 内协议与隐私政策从本地资源加载，禁用 JavaScript，导航限于包内法律文档。已核对客户端未匹配到群发助手、内部诊断、远程更新或远程推送注册入口；此结论不覆盖运营后台的实时配置。 |
| 隐私清单 | 修正 MJExtension 3.4.2 清单中空的 `NSPrivacyAccessedAPITypes`，保留其余声明和 App 自身的清单。CocoaPods 生成的资源目标直接引用修正清单，未改已签名的包。 |

已用 `mjmirza/app-store-compliance`（规则 v2.5.7）扫描上架分支，检查 Debug 模拟器产物的 Info.plist、二进制与两个隐私清单。Xcode 模拟器已安装并启动；工程检查 9 项、IMCore 215 项通过。源码扫描中的隐私政策提示需结合包内文件和商店后台核验；出口合规题应按实际加密使用答复。扫描、编译和启动均不能代替实际账号、网络及签名归档验证。

送审前确认：

1. 用约定审核账号，在 iPhone 和 iPad 上走登录、私聊、群聊、媒体与转发、举报、拉黑，以及进入注销流程；不要实际注销共享的审核账号。记录审核入口和角色前置条件，并用候选版本更新商店截图。
2. 确认对外支持、隐私政策链接及业务后端在无 VPN 环境可用。App Store 隐私表单按实际数据流核对手机号、站内消息、用户标识等项目，并核实姓名是否确实用于 Apple 定义的跨 App／网站追踪。未发布后台改动。
3. 使用 [正式归档脚本](scripts/archive_appstore.sh) 生成签名候选版本。重新核对签名包的权限、二进制、隐私清单，再用 Xcode Organizer 验证，避免把模拟器版本当作正式送审包。

## 原审核消息回复草稿

Hello App Review Team,

Your feedback on version 1.0.166 (build 283) cited Guideline 5.6 and indicated that a feature may have been hidden during review. We are preparing a new App Store build that removes external installation and update code, remote push registration and routing, and a server-configured switch for group information refresh. The in-app terms and privacy policy are bundled documents; their viewer does not execute JavaScript or navigate to remote web content.

After signing in with the credentials in App Review Information, reviewers can find direct and group conversations under 聊天 (Chats). To report a group member, touch and hold a message from that member and choose 检举 (Report). To block a contact, open their profile and choose 加入黑名单 (Block) from the top-right menu. Account deletion is under 我的 (Me) > 安全 (Security) > 注销账号 (Delete Account). Group administration controls depend on the user's group role.

Could you identify the feature or screen that triggered this finding and share the steps you used? If the behavior depended on account state, storefront, device, or iOS version, please include that context. A screenshot or recording, if available, would help us reproduce the issue. Thank you.
