# TuGantry Android 客户端

**简体中文** | [English](README.en.md)

`android/` 是 **TuGantry** 的开源 Android 原生移动壳（Kotlin + 受限系统 `WebView`），用于将自托管的 TuGantry 工作区完整接入手机端。首次打开输入企业部署后的 HTTPS 地址即可连接，支持 OIDC SSO 自动探测及纯公网 IP 自签名证书的显式 SHA-256 指纹固定信任。

## 核心能力与安全边界

- **运行时接入任意私有化部署**：首次启动输入团队服务器地址（如 `https://ai.example.com` 或 `https://14.103.208.48`），也可填入独立 SSO 域名（如 `https://sso.example.com`），或通过 `tugantry://connect?server=...` 深度链接预填；长按桌面图标支持快捷「切换服务器」。
- **严格隔离的导航与权限控制**：[NavigationPolicy.kt](app/src/main/java/org/tugantry/app/NavigationPolicy.kt) 严格限制仅在已确认的服务器与 SSO HTTPS Origin 内运行，禁止明文 `http://`、路径穿越与跨站外部注入；文件选择器、麦克风权限（语音输入）和附件下载严格限定于主站工作区。
- **自签名 / 纯 IP HTTPS 证书指纹固定**：[TlsPinning.kt](app/src/main/java/org/tugantry/app/TlsPinning.kt) 不盲从系统未知证书；连接未受系统 CA 信任的集群时，会在原生弹窗中展示证书主体与 `SHA-256` 指纹，仅在用户核对并显式信任后，将该证书指纹固定绑定至该主站用于 `WebView` 与文件下载校验。
- **安全文件预览与隐私遮罩**：支持图片缩放、原生多页 PDF 渲染（`PdfRenderer`）、禁用脚本与网络的静态 HTML 预览及受控分享保存（[FilePreviewActivity.kt](app/src/main/java/org/tugantry/app/FilePreviewActivity.kt)），退入后台时覆盖纯白隐私遮罩并禁用最近任务缩略图。
- **运行要求**：Android 10（API 29）及以上，系统 WebView Chromium 111+；当前基础版不含后台推送。

## 本地测试与构建

前置依赖：Java 17、Android SDK（Platform 36、Build Tools 35.0.0）。

```bash
export ANDROID_HOME="$HOME/Library/Android/sdk"
cd android
./gradlew --no-daemon testDebugUnitTest lintRelease assembleRelease
```

### 社区签名 / 企业持久化签名打包

```bash
# 方式 A：企业自行保管持久化密钥（支持后续同包名无缝覆盖升级）
python3 android/scripts/create-signing-key.py
python3 android/scripts/build-release.py

# 方式 B：开源构建 / 一次性签名测试（产出物可直接安装到 Android 手机）
python3 android/scripts/build-release.py --ad-hoc-ephemeral
```

产物输出到 `android/dist/`，包含 `TuGantry-Android-<version>.apk`、`tugantry-android.apk`、`manifest.json`、`SHA256SUMS.txt` 与安装引导页 `index.html`。

## CI 自动构建与企业重签名说明

- **GitHub Actions 发布（[release-android.yml](../.github/workflows/release-android.yml)）**：在推送 `v*` 或 `android-v*` 标签（或手动触发）时自动执行 `testDebugUnitTest lintRelease assembleRelease`，构建 `ghcr.io/<owner>/tugantry-android-downloads` 镜像，并上传 APK 与校验文件至 GitHub Release。
- **持久化升级密钥**：若仓库 Secrets 中未配置 `ANDROID_KEYSTORE_P12_BASE64` 与 `ANDROID_KEYSTORE_PASSWORD`（及可选 `ANDROID_KEY_ALIAS`），CI 将自动使用 `--ad-hoc-ephemeral` 生成一次性签名，确保发布的 APK 可直接安装在手机上；但不同构建密钥之间覆盖升级需先卸载旧版。企业长期分发建议在私有 Secrets 中配置统一 `.p12` Keystore，或在下载静态页 / OpenTofu 中设置 `enable_android_downloads = true` 挂载自有构建镜像。
