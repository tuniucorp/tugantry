# TuGantry 连接器（Local Computer Connector）

[English](README.md) | **简体中文**

**TuGantry Connector**（`org.tugantry.connector`）是“本地电脑使用”（`local-computer`）Skill 的 Windows 10/11 与 macOS Tauri 2 / Rust 桌面执行组件。用户可在 Web 端进入 `/skills/local-computer`（`SKILLS 配置 → 本地电脑使用`）下载安装客户端、通过设备码完成配对、查看实时在线状态或撤销已绑定设备。FRP 仅作为受控的内部 TLS 传输通道，不作为 Agent Skill、通用代理或用户可编辑隧道配置暴露。

## 核心能力

- **自定义服务器地址与设备码配对**：客户端支持填写任意 HTTPS 部署地址（以及本地开发用的 `http://127.0.0.1:*` / `http://localhost:*`），在系统浏览器完成 TuGantry 登录授权并幂等轮询换取设备凭证。
- **系统凭据库托管**：设备凭证保存在 macOS Keychain（`org.tugantry.connector`）或 Windows Credential Manager 中，仅受信任的 Rust 进程在建连时读取。
- **固定摘要校验 Sidecar**：
  - 官方 `frpc 0.71.0`（构建期校验官方 SHA-256），在清理环境变量的隔离静态子进程中运行；
  - 由固定源码与补丁构建的 `agent-browser 0.34.0` Sidecar（`npm run vendor:agent-browser`），支持标签页管理、稳定 DOM ref 快照、点击、选项状态校验、输入、上传下载、高清截图及可见 DOM 文本读取。
- **严格租约转译与零越权端口**：将后端签发的 15 分钟短期 Lease 转译为 `0600` 临时 `frpc.toml` 与 CA 文件，只允许固定 Capability Registry 的本地 loopback Adapter 端口；断开即清理临时文件。
- **本地诊断与日志导出**：仅在 `127.0.0.1:24870` 暴露带每租约 Adapter Token 校验的诊断接口；支持导出最近 7 天结构化事件离线诊断 ZIP 包。
- **独立专用 Chrome Profile**：使用连接器专属的 Chrome for Testing Profile（`~/.agent-browser/browsers/`），不读取用户日常 Chrome 数据，支持应用内一键安装。

## 本机文件交换区

用户既可直接点击打开文件交换区并将一个或多个文件拖入/复制进去，也可点击“添加本机文件”创建独立副本（重名自动按 `文件名 (1).扩展名` 递增）：

- `files list` 仅扫描交换区顶层普通文件并登记本地 SHA-256 元数据，不主动上传正文；跳过隐藏文件、符号链接、子目录、空文件、超过 **100 MiB** 的文件，以及正在写入的浏览器临时文件（`.crdownload` / `.part` / `.tmp` / `.download` 或 2 秒内修改过的文件）。
- 单次发现最多读取 **256 MiB**；协议文件名上限 **120 UTF-8 字节**，超长文件名可重命名或通过选择器复制缩名。
- `local-computer files import` 在校验大小与 SHA-256 后将文件写入当前任务受保护路径（`generated/local-computer/...`），不覆盖同名文件，也不会在 **24 小时**过期前自动删除交换区文件。
- 浏览器下载仅保存在交换区等待显式导入；浏览器上传也只接受先通过 `local-computer files export` 导出的受控交换区 ID。

## Chrome for Testing 安装超时排查

初次点击“正在下载安装”会通过内置 `agent-browser 0.34.0` 从 `googlechromelabs.github.io` / `storage.googleapis.com` 下载 Chrome for Testing（单次请求超时 120 秒、最多重试 3 次，整体等待上限 15 分钟）。

若本地网络代理较慢导致大文件下载反复超时，可待原任务结束后按当前平台执行手工安装：

```bash
# macOS（仅针对本次命令跳过慢速代理，不改动系统设置）
env -u HTTP_PROXY -u HTTPS_PROXY -u ALL_PROXY -u http_proxy -u https_proxy -u all_proxy \
  NO_PROXY='*' no_proxy='*' \
  '/Applications/TuGantry Connector.app/Contents/MacOS/agent-browser' install
```

Windows 终端（已安装 Node.js）：

```powershell
npx --yes agent-browser@0.34.0 install
```

完成后重新打开连接器，确认“Chrome for Testing 已安装”和“本机 Chrome 已就绪”均变为绿色。

## 本地源码开发

前置依赖：Node.js 24+、Rust 1.93.0+、Xcode Command Line Tools（macOS）或 Visual Studio 2022 C++ Build Tools + Windows 10 SDK（Windows）。

```bash
cd connector
npm ci
npm run vendor    # 下载/校验 frpc 并构建 agent-browser sidecar
npm test
npm run dev
```

`npm run dev` 仅使用 Vite 构建受限前端界面，核心设备配对、Keychain、HTTP、FRP 与 Chrome 生命周期全部留在 Rust 进程中。自托管部署默认关闭 Connector 服务，管理员可直接在 Web UI 的 **SKILLS 配置 → 本地电脑使用** 动态开启并配置 FRP 服务端、CA 证书、Token 与下载链接（也可通过 `CONNECTOR_ENABLED=true` 等环境变量预置）。

## 跨平台构建与分发

开源仓库默认通过 [`.github/workflows/release-connector.yml`](../.github/workflows/release-connector.yml) 构建并发布**未附带商业代码签名**的三端安装包，同时随版本提供 `SHA256SUMS.txt` 与 `manifest.json` 供校验摘要；如有需要，用户或企业也可按下方命令自行签名与公证：

- **macOS (`*.dmg`)**：将 `TuGantry Connector.app` 拖入「应用程序」后，在「系统设置 → 隐私与安全性」点击「仍要打开」，或执行 `xattr -dr com.apple.quarantine "/Applications/TuGantry Connector.app"`。
- **Windows (`*-setup.exe`)**：遇到 Microsoft Defender SmartScreen 提示时，先对照 `SHA256SUMS.txt` 校验哈希后点击「更多信息 → 仍要运行」。

### macOS Apple Silicon / Intel（本地构建与可选自签名）

直接构建本地 DMG：

```bash
cd connector
npm ci
npm run dist:mac:arm64
# 如需在 Apple Silicon 上交叉构建 Intel x64 版本（需先执行 rustup target add x86_64-apple-darwin）：
CONNECTOR_BUILD_PLATFORM=darwin-x64 npm run dist:mac:x64
```

如需使用自己的 Apple Developer ID 证书签名并提交 Apple 公证（可选）：

```bash
xcrun notarytool store-credentials my-notary-profile \
  --apple-id '<your-apple-id>' \
  --team-id '<YOUR_TEAM_ID>'

cd connector
CI=true APPLE_SIGNING_IDENTITY="Developer ID Application: Your Org (<TEAM_ID>)" \
  TUGANTRY_NOTARY_PROFILE=my-notary-profile \
  npm run dist:mac:notarized
```

### Windows 10 / 11 x64

支持在 Windows 10/11 原生构建 NSIS 安装包（`connector-*-windows10-x64-setup.exe`），也支持在 macOS 通过 `cargo-xwin`、LLVM/LLD、NSIS 与 7-Zip 交叉构建：

```powershell
# Windows 原生构建（干净检出目录）：
.\connector\scripts\build-windows.ps1 -SourceCommit '<40位完整commit-sha>'
```

```bash
# macOS 交叉构建 Windows x64 安装包：
rustup target add --toolchain 1.93.0 x86_64-pc-windows-msvc
cd connector
npm run build:windows:cross -- '<40位完整commit-sha>'
```

Windows 实机验收流程请见 [Windows 验收检查清单](docs/windows-acceptance.zh-CN.md)（[English](docs/windows-acceptance.md)）。构建完成并上传至任意对象存储或 HTTPS 文件站后，管理员即可在 **SKILLS 配置 → 本地电脑使用** 直接填入各平台下载 URL，无需重新编译前端。

## Backend 通信协议

客户端仅调用以下版本化接口：

```text
POST   /api/v1/connectors/device-authorizations
POST   /api/v1/connectors/device-token
GET    /api/v1/connectors/lease
POST   /api/v1/connectors/heartbeat
DELETE /api/v1/connectors/lease
DELETE /api/v1/connectors/current
GET    /api/v1/settings/connectors
PUT    /api/v1/settings/connectors/config          (管理员保存服务端配置)
DELETE /api/v1/settings/connectors/config          (管理员清空服务端配置)
GET    /api/v1/settings/connectors/pairing/{user-code}
POST   /api/v1/settings/connectors/pairing/{user-code}/approve
DELETE /api/v1/settings/connectors/{connector-id}
```

FRP 0.71.0 HTTP Plugin 不支持自定义请求头鉴权，因此 Kubernetes 中 `frps` 必须与 `/connector-frp-plugin` 同 Pod 部署（参考 `deploy/k8s/connector-frps.yaml`）。`frps` 仅调用 Sidecar 回环地址 `/handler`，Sidecar 再携带 Backend 专用 `CONNECTOR_FRP_PLUGIN_TOKEN` 请求 `/internal/v1/connectors/frp/auth`，严禁把该 Token 下发给任何桌面端或写入 URL。

## 安全边界

- Web Renderer 无 Node.js、任意文件系统、Shell 或直连网络权限；CSP 默认禁止外联请求，IPC 仅限强类型白名单命令。
- 系统浏览器仅允许打开用户在连接器中配置的 TuGantry Origin 下的 `/skills/local-computer` 配对链接。
- 不提供 SSH、SOCKS、HTTP CONNECT、任意 URL 转发、任意端口映射或自定义 FRP 配置功能。
- 连接后每 **30 秒**发送空正文认证心跳；异常断开超过 **90 秒**无心跳自动判为离线并收回 Lease。
- Agent Runtime 永远无法读取设备凭证、FRP Token、Adapter Token、客户端 IP 或隧道端口号。
