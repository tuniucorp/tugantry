# TuGantry

[English](README.md) | **简体中文**

**TuGantry** 是一个面向企业和团队自托管的开放可扩展智能体工作台（Agent Workbench）。每个用户任务都在隔离的 Agent Runtime 工作区中执行，控制面后端统一托管凭证、模型路由、Git 协作、自动化 API 与插件权限边界。

## 核心特性

- **双引擎 Agent Runtime**：支持 `pi-runtime`（默认通用 Agent）与 `codex-runtime`，在独立容器 / Kubernetes Pod 与隔离 Git worktree 中运行代码、读写工作区并产出结构化产物。
- **生产级 SSO 优先认证与内置账号模式**：
  - `AUTH_MODE=oidc`（Kubernetes / 生产默认）：对接企业已有标准 OIDC SSO（Keycloak、Authelia、Dex、Okta 等），支持通过 `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS` 指定 TuGantry 管理员；若暂无现成 SSO，Kubernetes 清单自带开箱即用的内置 **Keycloak**（`deploy/k8s/keycloak.yaml`），直接在 `/auth/admin` 管理员工账号与密码，无需 TuGantry 自行维护用户管理界面。
  - `AUTH_MODE=builtin`：免外部 IdP 的内置用户名/密码认证（存储于 PostgreSQL 或本地开发 SQLite）。
- **多模型与自定义模型接入**：原生支持 DeepSeek、Anthropic、OpenAI 兼容接口及 LiteLLM Gateway；支持通过 `LITELLM_MODELS` 声明多模型目录并在前端设置中切换，支持通过 `ALLOW_PRIVATE_LLM_ENDPOINTS=true` 接入内网 Ollama / vLLM。
- **零侵入声明式插件与品牌定制框架**：通过 `TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON` 挂载企业内部 CLI、API 与隔离 HTTP ToolWorker，并通过 `APP_BRAND_*` 运行时覆盖品牌名称与 Logo（详见 [插件扩展指南](docs/zh-CN/plugins.md) 与可运行示例 [`examples/enterprise-extension/`](examples/enterprise-extension/README.zh-CN.md)）。
- **独立隔离 Sidecar Workers**：可选挂载浏览器截图与 PDF 渲染（`browser/`，仅使用开源 APT 字体）、图表（`workers/chart-worker/`）、文档解析（`workers/markitdown-worker/`）、音视频处理（`workers/media-worker/`）、OCR 与常见三方渠道网关。
- **本地电脑连接器（`connector/`）**：跨平台 Tauri 桌面客户端，通过设备授权码与 FRP over TLS 将用户本机浏览器与受控文件中转接入任务，支持在 Web UI（`SKILLS 配置 → 本地电脑使用`）动态配置服务端与下载链接，无内网域名硬编码。
- **个人自动化与出站 SSRF 防护**：提供受限 Scope 的 Bearer 自动化 API（[Automation API](docs/zh-CN/automation-api.md)），并通过 `backend/internal/netguard/` 在拨号期拦截未放行的私网、回环和云元数据地址。

## 生产架构：Kubernetes 多租户独立 PVC 与开源基础设施接入

TuGantry 的核心架构运行在 **Kubernetes（`RUNTIME_MODE=kubernetes`）** 上，为每位用户动态挂载独立的 `ReadWriteOnce` PVC 与 StatefulSet 执行空间，默认内置 **LiteLLM Proxy 网关** 签发 per-user 虚拟 Key 与用量统计，并可逐步接入企业现有的 **PostgreSQL、Harbor 私有镜像仓、SSO（OIDC）、OSS/MinIO 对象存储与 APISIX 网关**。

请优先阅读 **[Kubernetes 多租户 PVC 部署与开源基础设施接入指南](docs/zh-CN/kubernetes-deployment.md)**（[English Guide](docs/kubernetes-deployment.md)）。

## 本地源码开发

前置依赖：Go 1.26+、Node.js 24+、Python 3.12+、Docker。

```bash
# 查看所有 Make 目标
make dev            # 启动 mock runtime 本地开发环境
make dev-pi         # 启动本地 Backend/Frontend + 容器化 Pi Runtime
make dev-codex      # 启动本地 Backend/Frontend + 容器化 Codex Runtime
make test           # 运行 Go / Node / Frontend / 文档与不变量检查
make test-workers   # 运行独立 Worker 单元测试
```

更多目录说明、Kubernetes 部署与开发规范，请查阅 [文档导航](docs/zh-CN/README.md)（[English Documentation](docs/README.md)）。

## 目录结构

- `backend/` — Go HTTP API、内置认证 / OIDC、工作区与 Git 协调、Kubernetes Runtime 调度、插件与自动化路由
- `frontend/` — Next.js Web 工作台界面与品牌配置
- `runtime/` — Node.js Pi / Codex Agent Runtime、受控 CLI 代理与内置 Skills
- `browser/` — 隔离 Chromium 截图与 PDF 渲染 Worker（基于开源字体 `fonts-noto-cjk`、`fonts-wqy-zenhei`、`fonts-liberation`）
- `connector/` — 跨平台 Tauri 本地电脑连接器（经 FRP TLS 接入本地浏览器与文件中转，见 [connector/README.zh-CN.md](connector/README.zh-CN.md)）
- `workers/` — 可选独立执行 Worker（`*-worker/`、`*-adapter/`、`worker-lib/`）
- `deploy/k8s/`、`deploy/volcengine/vke/`、`deploy/tencentcloud/tke/` — 通用 Kubernetes 部署清单（Kustomize）与火山引擎 VKE、腾讯云 TKE（OpenTofu/Terraform + APISIX + CR）生产编排模板
- `examples/enterprise-extension/` — 企业私有化与二次开发完整示例模板（自定义品牌/Logo、声明式 Skill、隔离 ToolWorker、Kustomize/VKE 叠加编排与 CI 模板）
- `scripts/` — 本地开发、安全与文档索引校验脚本
- `docs/` — 架构、部署、开发、插件与 API 文档（[English](docs/README.md) / [简体中文](docs/zh-CN/README.md)）

## 贡献与安全反馈

提交 Pull Request 前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)；如发现安全漏洞，请遵循 [SECURITY.md](SECURITY.md) 私下反馈。

## 开源协议

Copyright (c) Tuniu Corporation. 本项目基于 [Apache License 2.0](LICENSE) 开源。另见 [NOTICE](NOTICE) 与 [CLA.md](CLA.md)。
