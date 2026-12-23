# 浏览器 Worker 字体策略

**简体中文** | [English](FONTS.en.md)

浏览器 PDF 渲染 Worker 在 Docker 构建期仅通过 Debian/Ubuntu 官方 APT 软件源安装开源发行版字体：

- `fonts-wqy-microhei`（文泉驿微米黑 `WenQuanYi Micro Hei` / `WenQuanYi Micro Hei Mono`，Apache-2.0 协议）— 构建期由 [prepare-oss-fonts.mjs](prepare-oss-fonts.mjs) 解包为独立的 Regular/Bold `.ttf` 字体文件，使 Chromium/Skia 嵌入规范的 CID TrueType 子集，而非未命名的 Type 3 轮廓字形；
- `fonts-dejavu-core`（`DejaVu Sans`、`DejaVu Serif`、`DejaVu Sans Mono`）。

镜像构建时会通过 `fc-scan` 枚举 `/usr/local/share/fonts/tugantry-oss` 与 `/usr/share/fonts/truetype/dejavu` 下的全部受审 `.ttf` 字体并写入 `/opt/tugantry/browser/approved-fonts.txt`；`browser/worker.mjs` 在返回 PDF 产物前会用 `pdffonts` 对齐白名单完成审计校验。本仓库不存储也不分发任何商业专有字体文件。
