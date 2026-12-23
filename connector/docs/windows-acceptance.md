# Windows 安装包验收检查清单（x64）

**简体中文** | [English](windows-acceptance.en.md)

本清单用于跟踪 `connector-<version>-windows10-x64-setup.exe` 在 **Windows 10** 与 **Windows 11** 实机（或干净虚拟机）上的安装、覆盖升级、设备配对及浏览器功能验收。所有项目初始均为**待执行**，禁止用 macOS 交叉构建通过直接代替 Windows 实机验收。

## 构建与环境信息

- 安装包文件名与 SHA-256：从同目录 `build-manifest.json` 及 `.sha256` 填入
- 源码提交 SHA：从 `build-manifest.json` 填入
- 执行人、验收时间、机器或虚拟机标识：待填写
- Windows 系统版本、OS Build 与 x64 架构（附 `winver` 截图）：待填写
- 本机 WebView2 运行时版本：待填写
- Node.js / npm 检查（`Get-Command node,npm -ErrorAction SilentlyContinue`）：干净安装测试机必须未安装 Node.js
- `:1420` 端口检查（`Get-NetTCPConnection -State Listen -LocalPort 1420 -ErrorAction SilentlyContinue`）：必须无监听
- 测试账号与非共享个人任务名：仅记任务名，严禁保存 Token、设备码、Cookie 等凭据

## 逐项检查矩阵

| 检查项 | 操作与通过标准 | 结果 | 证据 |
| --- | --- | --- | --- |
| 错误发布反例 | 未传 `tauri/custom-protocol` 时构建日志明确出现 `WINDOWS_RELEASE_REQUIRES_CUSTOM_PROTOCOL` panic。 | 待执行 | 构建日志 |
| 正式打包 | 构建脚本退出码为 0，单测与 PE 资源静态核对全部通过并对齐 `build-manifest.json`。 | 待执行 | `build-manifest.json`、日志 |
| Windows 资源实测 | 在 Windows 上执行 `release_assets_tests::packaged_frontend_matches_renderer`，实测 `1 passed`。 | 待执行 | `win10-installed.json`、`win11-installed.json` |
| Windows 10 干净安装 | 标准用户安装（已具 WebView2、无 Node.js、无 1420 服务）；断网启动并在 30 秒内正常展示完整设置界面。 | 待执行 | `win10-offline.png`、耗时记录 |
| 覆盖升级 | 保留旧版非敏感配置和绑定状态，先退出托盘进程后直接覆盖安装（不先卸载）；配置保留且原已绑定设备无需重新配对。 | 待执行 | `win10-upgrade.png`、前后对比 |
| 安装产物摘要核对 | 安装包、主程序、`frpc.exe`、`agent-browser.exe` 均与 `build-manifest.json` 摘要一致（Win10 / Win11 均测）。 | 待执行 | `win10-installed.json`、`win11-installed.json` |
| 设备配对 | 联网后填入 TuGantry 服务器地址并保存，点击“连接这台电脑”，在浏览器批准后两端均显示“已连接”。 | 待执行 | 脱敏状态截图 |
| 本机浏览器任务 | 完成 Chrome for Testing 一键安装；在非共享个人任务中让助手打开 `https://example.com`、读取真实标题并截图返回。 | 待执行 | `browser-task.png`、任务结果 |
| 托盘退出与重启恢复 | 从系统托盘退出并确认旧进程终止；重新打开客户端后自动恢复“已连接”，并再次执行网页读取通过。 | 待执行 | 重启前后截图与任务记录 |
| Windows 11 核心复测 | 在 Windows 11 x64 重复离线启动、摘要核对、配对、浏览器读取与托盘重启恢复。 | 待执行 | `win11-offline.png`、状态截图 |
| 开发态兼容性 | 确认 `npm run dev`、macOS 现有单测及前端构建仍全部通过。 | 待执行 | 命令输出 |

## 核对已安装二进制摘要

在 Windows 测试机从交付目录执行下方脚本（无需 Node.js 或 Rust）：

```powershell
powershell.exe -NoProfile -ExecutionPolicy Bypass -File .\verify-windows-install.ps1 `
  -ManifestPath .\build-manifest.json `
  -InstallerPath .\connector-0.4.2-windows10-x64-setup.exe `
  -InstallDirectory '<连接器实际安装目录>' `
  -OutputPath .\win10-installed.json
```

Windows 11 请将输出参数改为 `win11-installed.json`。若任意文件缺失或 SHA-256 不一致，脚本会返回非零退出码并严禁标记通过。

## 验收结论规范

- 仅当全部核心项实测通过后才可填写 **验收通过**，并附执行人、时间、安装包 SHA-256 与脱敏证据目录。
- 若任一核心项失败，需详细记录复现步骤、期望与实际现象及脱敏日志；修复并重新构建后须基于新产物摘要重新完整验收。
