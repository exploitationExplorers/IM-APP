# Mac 上发 wgt（给接手的 AI）

仓库已经在 Mac 上拉过这个分支。按本文发资源包，不要重打 APK，也不要打开 HBuilderX。

操作背景仍见 [wgt热更新发布.md](./wgt热更新发布.md) 和 [测试环境与发布门禁.md](./测试环境与发布门禁.md)。那两篇里「本机要有 Python」「Windows 的 `py -3` / `tar`」已经过时：`scripts/pack-wgt.cjs` 自己写 zip，Mac 不用装 Python，也不要自己用 `zip` 或 `tar` 打包。

## 先看清两件事

写本文时，`src/manifest.json` 是 **1.0.201（versionCode 301）**。打包脚本会自动 +1，不要手改。

客户手机上的原生壳 `versionCode` 仍是 **100**。命令里的 `--min-native=100` 对的是这只壳，不是 wgt 自己的 301。不要把 100 改成 301，否则客户检测不到更新。

这个分支**只发内部 canary**。客户壳请求的是 `channel=test`，canary 包不会装进客户手机。没有人明确说「发给客户」时，不要跑 `pack:wgt:customer`。

## 发之前

在仓库里确认就在已拉下来的分支上（门禁文档里写的是 `feat/chat-image-speed`，以 `git branch --show-current` 为准）。不要切到 `main` 再打包。先拉一次远程，避免和另一台电脑抢同一个 `versionCode`。

```bash
git status
git pull
node -v
```

`node -v` 需要 **18 或 20**。Vite 5 在更老的 Node 上会直接失败。没有的话装 nodejs.org 的 LTS，不要用系统自带的旧 `node`。

然后只在前端目录装依赖：

```bash
cd IM-APP-fronend
npm install
```

### 两个 `.env` 不在 git 里

`git pull` 不会带来它们。从 Windows 那台机器原样拷到 Mac 的同一相对路径。不要自己编密钥，也不要把密钥写进文档或提交。

| 文件 | 作用 |
|---|---|
| `IM-APP-fronend/.env` | 构建时写入接口地址 |
| `IM-APP-server/.env` | 发布时读取 `IM_INTERNAL_API_KEY`；预签名上传失败时还会用到 `MINIO_ACCESS_KEY`、`MINIO_SECRET_KEY`、`MINIO_BUCKET` |

前端这份保持现在 Windows 上的内容即可，**不要**用 `.env.canary.example` 覆盖它：

```env
VITE_API_BASE_URL=http://8.154.44.197/api/v1
VITE_WS_BASE_URL=ws://8.154.44.197/openim-ws
```

地址是纯 IP、永久 HTTP。不要改成 `https`。

`.env.canary.example` 只给以后单独打内部原生壳（APK/IPA）用。wgt 会把 `VITE_UPDATE_CHANNEL` 编译进资源包。现在这份 `.env` 不写渠道，打出来的包默认仍是 `test`。谁能收到这个包，由下面命令里的 `--channel=canary` 决定，不由 `.env` 决定。用 canary 环境打出来再发给客户，客户装完会改去拉 canary。

## 发内部包

在 `IM-APP-fronend/` 下执行。zsh 里说明文字用单引号包住，避免空格被拆开：

```bash
cd IM-APP-fronend
npm run pack:wgt:canary -- --changelog='这里写自己能看懂的说明'
```

这条命令等于：

```bash
node scripts/pack-wgt.cjs --build --publish --channel=canary --min-native=100 --changelog='这里写自己能看懂的说明'
```

脚本会：

1. 把 `src/manifest.json` 的 `versionCode` 加 1，补丁号加 1（例如 1.0.201 / 301 → 1.0.202 / 302）
2. 执行 `uni build -p app-plus`（Mac 上调的是 `npm`，不是 `npm.cmd`）
3. 把构建产物里的版本改成和新号一致
4. 打成 `unpackage/release/im-<versionCode>.wgt`（根目录就是 `manifest.json`）
5. 上传到 `http://8.154.44.197`，同时写入 **android 和 ios** 两条 canary 记录

成功时输出类似：

```text
已提升版本: 1.0.202 (302)
使用构建产物目录: .../dist/build/app
wgt 已生成: .../unpackage/release/im-302.wgt
wgt 校验通过: __UNI__EC9D1AE 1.0.202 (302)
已发布 android canary wgt 1.0.202 (302)
已发布 ios canary wgt 1.0.202 (302)
```

`使用构建产物目录` 必须指向刚编出来的 `dist/build/app`。内部壳还没装好之前，这包没有手机会弹更新，这是预期结果，不是失败。

## 发完把版本号推回去

成功后 `src/manifest.json` 的版本号已经变了。只提交这一个文件并推回当前分支，否则另一台电脑再发会报「该版本号已发布」。

不要提交 `.env`、`dist/`、`unpackage/`、`*.wgt`。

```bash
git add IM-APP-fronend/src/manifest.json
git commit -m "提升 wgt 版本号，避免下次发布撞号"
git push
```

提交说明用简体中文，写清这次为什么升版本。

## 发给客户（默认不要）

只有人明确要求，并且这包已经在 canary 真机上冷启动过，才发客户渠道。发之前确认前端 `.env` **没有** `VITE_UPDATE_CHANNEL=canary`，然后：

```bash
cd IM-APP-fronend
npm run pack:wgt:customer -- --changelog='客户能看懂的更新说明'
```

脚本会先打印大段警告。`changelog` 会出现在客户手机弹窗里，写人话，不要写分支名。

客户验收：完全划掉 App，再打开，弹窗版本号要等于刚发布的号；点更新并自动重启后，关于页变成新号，且不再弹更新。

## 失败时

| 输出 | 处理 |
|---|---|
| `该版本号已发布` | 不要手改 `versionCode`。先 `git pull` 拿到最新 `src/manifest.json`，再重跑带 `--build` 的命令 |
| `发布需要 --key` 或找不到 `IM_INTERNAL_API_KEY` | `IM-APP-server/.env` 没拷过来。从 Windows 原样拷贝，不要新写一把 key |
| `请求 ... 失败` / `fetch failed` | 确认 `VITE_API_BASE_URL=http://8.154.44.197/api/v1`。源站 IP 变了才改环境变量 `IM_APP_ORIGIN_IP`，不要改脚本里的默认 IP 碰运气 |
| `wgt 内是 1.0.x，不能按 … 发布` | 用仓库里当前的 `scripts/pack-wgt.cjs`，并且命令里带着 `--build`。不要 `--no-bump --file=旧wgt` |
| `未找到 .../dist/build/app` | 依赖没装好，或 `npm run build:app` 失败。看上面的编译报错，修完再发 |
| 上传对象存储失败 | 服务器 `.env` 里要有 `MINIO_ACCESS_KEY`、`MINIO_SECRET_KEY`。脚本只会在预签名 PUT 失败时走 `http://8.154.44.197/minio`，不要改去直连 `:9000` |

## 不要做

- 不要对已发布的号再用 `--no-bump` 发一次。
- 不要用 HBuilderX 导出 wgt 再手动上传。
- 不要用 macOS 的 `zip` / `tar` 自己打包。
- 不要把 `--min-native` 改成比客户壳更大的数。
- 不要在 H5 里验收热更新。只有真机 App 会检查。
- 只改了 Go 后端时，部署 `im-app-api`，不要发 wgt。线上 api 走 OSS，按仓库根目录《部署操作手册》用 `dc-api` 重建，不要裸 `docker compose up api`。
