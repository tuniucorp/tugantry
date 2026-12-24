# 部署与运维指南

**简体中文** | [English](en/deployment.md)

本文说明 **TuGantry** 的核心环境变量、认证模式、Kubernetes 通用清单部署与容器镜像构建规范。

> **本地源码混合调试**请使用 `make dev` / `make dev-pi` / `make dev-codex` / `make dev-share`（见 [开发与测试指南](development.md)）；**生产或完整多租户部署**请优先阅读专题文档 **[Kubernetes 多租户 PVC 部署与开源基础设施接入指南](kubernetes-deployment.md)**。

## 1. 核心环境变量参考

通过 Kubernetes `ConfigMap`/`Secret`（[deploy/k8s/configmap.yaml](../deploy/k8s/configmap.yaml)、[deploy/k8s/secret.example.yaml](../deploy/k8s/secret.example.yaml)）或本地开发 `.env` 注入的核心配置如下：

| 变量名 | 说明 | 示例 |
| --- | --- | --- |
| `AUTH_MODE` | 认证模式：`oidc`（生产默认）/ `builtin`（内置账号密码）/ `dev` | `oidc` |
| `ADMIN_USERNAME` | `builtin` 模式可选预设管理员用户名 | `admin` |
| `ADMIN_PASSWORD` | `builtin` 模式可选预设管理员密码（留空则可在网页首次创建） | — |
| `SESSION_SECRET` | 会话签名密钥（生产环境请替换为至少 32 字节随机串） | 随机生成 |
| `BRIDGE_TOKEN` | Backend 与 Agent Runtime / Sidecar 内部通信密钥 | 随机生成 |
| `LLM_PROVIDER` | 主模型提供方：`deepseek` / `litellm` / `openai-compatible` | `litellm` |
| `LLM_BASE_URL` | DeepSeek / OpenAI 兼容或 LiteLLM 接口地址 | `http://tugantry-litellm:4000/v1` |
| `LLM_MODEL` | 默认模型 ID | `deepseek-flash` |
| `LITELLM_MODELS` | 前端可选模型列表（逗号分隔） | `deepseek-flash` |
| `DEEPSEEK_API_KEY` | DeepSeek API Key（可选预置；留空时首次登录会在 Web UI 引导输入） | `sk-...` |
| `LLM_API_KEY` | 通用大模型 / LiteLLM API Key | `sk-...` |
| `LITELLM_MASTER_KEY` | 集群内置 `tugantry-litellm`（`deploy/k8s/litellm.yaml`）使用的 Proxy 主密钥 | `sk-...` |
| `LITELLM_UPSTREAM_MODEL` | `deploy/litellm/config.yaml` 映射的上游模型名 | `deepseek/deepseek-chat` |
| `ATTACHMENT_POLICY_VERSION` | 消息附件策略版本（默认 `4`：单次最多 10 个附件，单文档 50 MiB，单图 15 MiB） | `4` |
| `ALLOW_PRIVATE_LLM_ENDPOINTS` | 是否允许 `LLM_BASE_URL` 指向内网 / 本机 IP（如 Ollama / vLLM / 集群内 LiteLLM） | `true` |

由 Backend 直接承接的纯 HTTP 集成（知乎、MiniMax、混元生 3D、腾讯联网搜索）以及各重依赖/独立进程 Worker（`workers/qichacha-worker`、`workers/gcx-worker`、`workers/dreamina-adapter`、`workers/ocr-adapter`、`workers/video-index-worker`、`workers/markitdown-worker`、`workers/chart-worker`、`workers/media-worker`、`workers/xiaohongshu-worker`）均支持**零静态密钥直接启动**。管理员可在 Web UI 的 **SKILLS 配置 → 授权配置** 中设置全员共享的系统默认凭证，普通用户也可设置个人专属凭证覆盖系统默认；所有凭证均在后端通过 AES-256-GCM 加密持久化，绝不进入 Agent Runtime。Kubernetes 生产环境还可通过 `ZHIHU_BASE_URL` / `MINIMAX_BASE_URL` / `HUNYUAN_3D_BASE_URL` / `TENCENT_WEB_SEARCH_BASE_URL` / `VIDEO_ARK_BASE_URL`（搭配 `tugantry-egress-secrets` 提供的 `APISIX_EGRESS_KEY` 或可选的网关托管 `*_GATEWAY_KEY`，以及 `ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true`）将直连外呼统一收口至 APISIX 出口网关。

## 2. 认证模式说明

### Built-in 模式 (`AUTH_MODE=builtin`)

- 账户凭据安全散列存储于控制面数据库（Kubernetes 模式使用 PostgreSQL，本地源码开发模式可用 SQLite，`users` / `sessions` 表）。
- 管理员可在 Web UI 直接新增用户、重置密码、启用或停用账号。
- 适合没有企业 SSO 的开源团队开箱使用；对外公网提供 HTTPS 时请将 `COOKIE_SECURE=true`。

### OIDC 模式 (`AUTH_MODE=oidc`)

设置以下变量即可对接 Keycloak、Authelia、Okta 等标准 OIDC Identity Provider：

- `OIDC_ISSUER`：服务发现基准 Issuer URL
- `OIDC_CLIENT_ID` / `OIDC_CLIENT_SECRET`
- `OIDC_REDIRECT_URL`：例如 `https://tugantry.example.com/api/v1/auth/callback`
- `OIDC_REQUIRED_ROLE`（可选）：限制仅拥有指定角色的用户登录

## 3. Kubernetes 部署 (`deploy/k8s/`)

> **强烈建议优先阅读**：完整的 **每用户独立 PVC 多租户跑通步骤** 以及 **PostgreSQL、Harbor、OIDC SSO、OSS/MinIO、APISIX 接入教程**，请直接查看专题文档 **[Kubernetes 多租户 PVC 部署与开源基础设施接入指南](kubernetes-deployment.md)**。

仓库 `deploy/k8s/` 提供完整的 Kustomize 通用部署清单，包含：

- `namespace.yaml`：默认命名空间 `tugantry`
- `rbac.yaml`：`tugantry-backend`、`tugantry-runtime`、`tugantry-browser`、`tugantry-storage-controller` ServiceAccount 与最小权限 Role / RoleBinding（禁止通配符与 `list/watch secrets`）
- `configmap.yaml`：非敏感运行环境变量（含 `RUNTIME_MODE=kubernetes`、`BACKEND_SERVICE_NAME=tugantry-backend`、`RUNTIME_STORAGE_CLASS`）及品牌配置模板
- `secret.example.yaml`：密钥模板（复制并填入真实值后应用，切勿直接提交实密）
- `postgres.yaml` / `litellm.yaml` / `backend.yaml` / `frontend.yaml` / `ingress.yaml`（默认内置自建 LiteLLM Proxy，挂载 `deploy/litellm/config.yaml` 并复用 PostgreSQL `?schema=litellm` 隔离库表）
- `runtime-image-cache.yaml`：在每台 Linux 工作节点常驻预拉取 `tugantry-runtime-pi`、`tugantry-runtime-codex`、`tugantry-browser` 镜像的 DaemonSet，避免员工首次唤醒容器时拉取超时
- `network-policy.yaml` / `storage-controller.yaml` / `connector-frps.yaml` / `android-downloads.yaml`：可选的基础网络策略、CSI 快照冷存生命周期控制器、本地电脑连接器 FRP 中继与鉴权插件清单（启用前需准备 TLS Secret `tugantry-connector-frp-tls` 与 `tugantry-connector-secrets`），以及 Android APK 静态下载托管服务（`/downloads/android`）
- `kustomization.yaml`：镜像标签与资源入口

### 可选：本地电脑连接器与 Android 客户端

- **本地电脑连接器（Local Computer Connector）**：无需硬编码任何内部域名：管理员既可通过环境变量预置（`CONNECTOR_ENABLED=true`、`CONNECTOR_FRP_*`、`CONNECTOR_*_DOWNLOAD_URL`），也可直接进入 Web UI 的 **SKILLS 配置 → 本地电脑使用** 页面动态配置 FRP 服务端、可信 CA 证书、鉴权 Token 与各平台安装包下载链接。客户端打包与自定义服务器地址配对请见 [connector/README.md](../connector/README.md)。
- **Android 手机端（`android/`）**：在 OpenTofu 中开启 `enable_android_downloads = true`（或配置 `ANDROID_DOWNLOADS_MANIFEST_URL` / `ANDROID_DOWNLOAD_URL` / `ANDROID_VERSION`）后，集群会在 `/downloads/android/` 托管签名 APK 与安装引导页；管理员也可在 Web UI **设置 → 手机客户端（Android）** 中覆写下载链接，用户可直接复制服务器地址或通过 `tugantry://connect` 一键填入连接。详情见 [android/README.md](../android/README.md)。
- **钉钉与企业微信通道（`deploy/k8s/channels/`）**：通过独立 Kubernetes overlay（[deploy/k8s/channels/README.md](../deploy/k8s/channels/README.md)）或 `docker-compose.pi.yml` 的 `--profile channels` 按需启用钉钉机器人（`dingtalk-worker`）与企业微信（`wecom-worker`），完整配置与绑定步骤见 [协同通道接入指南](channels.md)。

部署与安全校验步骤：

```bash
# 1. 根据 secret.example.yaml 生成实际 Secret 或使用 External Secrets
kubectl apply -k deploy/k8s/

# 2. 校验镜像与 RBAC 不变量
scripts/verify-vat-rbac.sh
python3 scripts/lint-agent-invariants.py
```

## 4. 镜像构建参数

所有核心镜像与 Worker Dockerfile 均使用公共默认源（Docker Hub、`mcr.microsoft.com/playwright`、`registry.npmjs.org`、`deb.debian.org`、`pypi.org`），可通过构建参数按需覆盖：

- `NPM_REGISTRY`：npm registry 镜像地址（默认 `https://registry.npmjs.org/`）
- `DEBIAN_MIRROR` / `PIP_INDEX_URL`：APT 与 Python 包索引地址
- `GOPROXY`：Go 模块代理地址（`backend/Dockerfile` 支持构建参数覆盖）
- `NODE_BASE_IMAGE` / `PLAYWRIGHT_IMAGE`：基础镜像覆盖
