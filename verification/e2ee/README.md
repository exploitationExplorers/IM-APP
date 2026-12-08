# MLS 单聊原型

用固定版本的 `ts-mls` 和 Node.js Web Crypto 验证加密信封的发送、接收及设备撤销。测试使用内存状态与临时密钥，发送队列只接触序列化后的 MLS 密文。项目当前将 OpenMLS 作为原生端预研候选；本目录的 TypeScript 实现用来验证本地行为。`ts-mls` 上游说明该库尚未经过正式安全审计。

```bash
npm --prefix verification/e2ee ci --ignore-scripts
npm --prefix verification/e2ee test
```

需要 Node.js 22 或更高版本。直接声明 `@noble/hashes` 是因为当前锁定的 `ts-mls` 发布包会在运行时导入它。

测试覆盖两台设备的双向文字收发、对端晚些读取队列中的消息、重放和篡改拒绝、跨会话绑定校验，以及提交成员变更后移除设备无法解密新消息。上述单元测试由 Node.js 单进程模拟设备。下方的独立探针再验证 Rust 和 TypeScript 两种实现之间的协议互通；协议库选型在真机、浏览器、持久化和安全审查完成后冻结。

参考：[MLS RFC 9420](https://www.rfc-editor.org/rfc/rfc9420.html) · [ts-mls](https://github.com/LukaJCB/ts-mls)

## OpenIM 历史往返探针

固定版 OpenIM 启动在临时环境的 `127.0.0.1:11002` 后，可用 Node.js 22 和 Go 1.25 执行以下命令。使用独立测试密钥，测试实例管理员为 `imAdmin`。该探针每次注册两个新的 OpenIM 测试用户，因此需要使用可丢弃的数据卷。第一步用独立 OpenIM 验证传输，业务 Webhook 对真实业务账号的授权留到联调测试。

```bash
# 先在当前 shell 设置临时实例的 E2EE_OPENIM_TEST_SECRET。
npm --prefix verification/e2ee run test:openim
```

Node 设备在本地建立 MLS 会话。Go 探针接收密文，复用业务后端的 OpenIM 客户端，将 `110` 自定义消息和普通文字发给接收方。接收方保持离线，探针从接收方的历史读取数据，逐字比较加密信封并在 Node 端解密，同时核对普通消息的内容。测试只重试历史读取，避免发送结果不确定时重复投递。探针覆盖 HTTP 发送和历史读取。在线 WebSocket 投递、App 和 H5 桥接、真实业务鉴权和数据库持久化仍需单独联调。


## OpenMLS 与 TypeScript 互通

Rust 探针固定 OpenMLS `0.9.2` 和 RustCrypto `0.6.0`，两端协商 MLS 的 `MLS_128_DHKEMX25519_AES128GCM_SHA256_Ed25519` 套件。探针与 TypeScript 原型使用临时密钥和内存状态，以 MLS 编码传递 KeyPackage、Welcome 和 PrivateMessage。会话 ID、消息 ID、双方同意的 transcript hash 和策略版本在两端以同一 JSON 数组编码放入认证数据。测试分别让 Rust 或 TypeScript 发起单聊，验证对端能收消息并回复，也核对篡改、跨会话和重放的拒绝结果。当前 ID 与策略用于测试。生产版还需接入经授权的设备目录、持久化和收发状态恢复。

```bash
# macOS 原生探针与 Node.js
cargo build --locked --manifest-path verification/e2ee/openmls/Cargo.toml
npm --prefix verification/e2ee run test:interop

# Apple Silicon 上用现有 iPhone 模拟器和独立 Chrome 会话验证。
# 启动前，在当前 shell 设置 E2EE_IOS_SIMULATOR 为已启动的测试设备 UDID。
# Chrome 验证复用 IM-APP-fronend 已安装的 esbuild，前端依赖需就绪。
rustup target add aarch64-apple-ios-sim
IPHONEOS_DEPLOYMENT_TARGET=15.0 cargo build --locked --target aarch64-apple-ios-sim --manifest-path verification/e2ee/openmls/Cargo.toml
E2EE_OPENMLS_PROBE="$PWD/verification/e2ee/openmls/target/aarch64-apple-ios-sim/debug/im-e2ee-openmls-probe" \
E2EE_CHROME_PATH="/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  npm --prefix verification/e2ee run test:interop

# Android ARM64 只做 Rust 目标检查。链接 JNI 库和运行需另备 NDK 及测试设备。
rustup target add aarch64-linux-android
cargo check --locked --target aarch64-linux-android --manifest-path verification/e2ee/openmls/Cargo.toml
```

2026-12-06 验证结果。macOS ARM64 和 Xcode 27.2 的 iPhone 17 模拟器分别与 Node.js 通过两种建会话方向的测试。iPhone 17 模拟器与 Chrome 浏览器也通过同一组互通和异常用例。Android ARM64 通过 `cargo check`。探针独立于易可聊的 Swift、Kotlin 和 uni-app 应用。正式客户端桥接、Safari、Android 运行、OpenIM 实际投递及生产发布演练仍待验证。

互通脚本另有跨进程恢复用例：重新启动探针后用原 KeyPackage 加入会话，接收消息后再次重启，验证拒绝旧密文并继续正常收发。用例只在临时目录保存测试密钥，文件权限为 `0600`，运行结束后清理。该快照未加密，不能用于 App 存储；真机仍需验证系统密钥保护、账号隔离和强制退出后的恢复。

## 设备目录试点

准备独立的 PostgreSQL 17 临时实例和 `im_e2ee_test` 数据库，使用本地 Unix socket。测试会应用最小业务迁移及 `076_e2ee_devices.sql`，并创建临时账号和会话。`E2EE_TEST_DATABASE_URL` 仅指向这个临时数据库。

试点好友设备通过 `GET /api/v1/e2ee/peer-devices?userId=<业务账号 UUID>` 查询。接口要求双方都在试点名单、互为好友且未拉黑，只返回 active 设备、公钥和其 SHA-256 指纹；客户端在独立核验指纹前不得领取该设备的 KeyPackage。

```bash
cd IM-APP-server
go test -count=1 ./internal/handler ./internal/repository ./internal/config ./cmd/server
go test -race -count=1 -run 'TestE2EE(Device|PeerDevice|KeyPackage)' -v ./internal/handler
```

2026-12-06 本地 PostgreSQL 验证覆盖默认关闭、首台设备指纹与持有证明、并发首登、同账号不同会话和跨账号重放、过期挑战、注销和凭证轮换、第二台审批、撤销和注销账号后的级联清理。另一业务会话反复申请登记挑战后，可信设备仍可撤销。

旧版 `76aebd6` 与候选版使用同一隔离数据库。加表前两版都能读已登录账号的资料，开启试点的候选会因缺表拒绝启动。加表后，关闭试点的接口仍返回 `404`，开启试点的候选能读取目录，退出候选后原实例继续提供资料接口。另一事务持有用户表写锁时，迁移约两秒后退出，两张新表均未留下。此轮验证使用 Go 二进制和本机回环端口。实际 Compose、Nginx 切流和 OpenIM 消息链路另行演练。

## MLS 密钥包签名、领取与解密

沿用上面的本地 `im_e2ee_test`。构建 OpenMLS 原型后，使用生产 HTTP handler 和隔离 PostgreSQL 验证领取，再把收到的包交回原型建会话。设置 `E2EE_OPENMLS_TEST_PROBE` 才会运行真实协议探针。

```bash
cargo build --locked --manifest-path verification/e2ee/openmls/Cargo.toml
export E2EE_OPENMLS_TEST_PROBE="$PWD/verification/e2ee/openmls/target/debug/im-e2ee-openmls-probe"
cd IM-APP-server
go test -race -count=1 -run 'TestE2EEKeyPackageDirectory' -v ./internal/handler
```

2026-12-06 实测通过签名篡改、跨账号和跨会话、非好友、拉黑、错误公钥指纹、密钥包不能重复消费、并发争抢、同请求重试、库存和领取配额、设备撤销和清除已注销领取者身份。真实 OpenMLS 包经 HTTP 与 PostgreSQL 往返后，通过 P-256 签名、MLS 凭证和有效期校验。错误的对端设备、已过期或超出 MLS 包有效期的绑定均被拒绝。两台探针用领取到的包建立会话并解密测试文字。

本地旧版设备目录 API 与新版候选共用同一业务库。禁用密钥包时新版可以在 `077` 之前启动。启用且缺表时新版拒绝启动。加表后两版均能查询资料和设备目录，密钥包接口只在开启的候选上注册。退出候选后，原 API 仍能服务。设备表被写事务锁住时，`077` 在约两秒后退出，没有留下新表。此次密文交换经探针完成，真实 OpenIM 投递、客户端持久化和生产切流待测。

## 原生试点设备和本机存储

原生 iOS 和 Android 的「我的 → 安全 → 加密设备」只在业务 API 返回账号已加入试点时出现。设备指纹用于管理员核对，登记由系统保护的 P-256 密钥签署后端挑战。空指纹名单项可以读取本机指纹，登记要在后台填入指纹后重新打开安全页。设备登记返回 active 或 pending。普通账号打开安全页时不会生成加密设备密钥。

共享 OpenMLS 核心以设备保存多份单聊状态，每段 MLS 会话绑定单独的会话 ID，领取后的 KeyPackage 私钥由加入流程消费。验证覆盖并行单聊、重复消费拒绝、重启恢复、会话路由和发送设备核对。原生客户端尚未接入密钥包发布、加密会话握手和 OpenIM 密文收发，原生包仅用于本机调试，设备登记与原生聊天联调只在隔离环境进行。

Apple Silicon 模拟器可运行 `bash IM-APP-e2ee/ios/build-simulator.sh /绝对路径/临时目录` 构建独立的 `NativeMLSVaultFixture.app`，生产 App 按常规 Xcode 流程使用脚本生成的 `NativeMLSSimulator.xcconfig`。独立 App 使用测试 bundle ID 和本地模拟器 Keychain 配置。安装后传入同一个测试标识和操作 UUID，分别启动 `write`、`restore`、`verify-tamper`。每次启动后等 `Documents/result.txt` 更新，前两次应得到相同的摘要，最后一次应显示 `tamper rejected`。进程用 `xcrun simctl launch --terminate-running-process` 启动，数据目录可用 `xcrun simctl get_app_container <设备 UDID> com.im.nativebootstrap.mlssimulatorfixture data` 查询。

Android 用 `IM-APP-e2ee/android/build.sh` 生成 ARM64 JNI 库，指定 `-PNATIVE_ABIS=arm64-v8a`、`-PNATIVE_MLS_JNI_DIR=<产物目录>` 执行 `:app:assembleDebug :app:assembleDebugAndroidTest`。将两份 Debug APK 安装到本地 ARM64 模拟器并运行 `adb shell am instrument -w com.im.nativebootstrap.staging.test/com.im.nativebootstrap.security.NativeMLSInstrumentation`。
