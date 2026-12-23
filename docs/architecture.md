# TuGantry 系统架构

**简体中文** | [English](en/architecture.md)

TuGantry 采用**控制面与执行面分离**的设计：用户凭证、模型密钥、数据库访问与企业系统 Token 保留在 Backend 与隔离 Worker 中；用户的智能体任务运行在最小权限、按项目 / 任务隔离的 Runtime 容器或 Kubernetes Pod 中。

## 1. 组件拓扑

```text
Web Browser / Android App (`android/`) / Automation Client
         │
         ▼
Next.js Frontend (`frontend/`) + Optional Static Download Servers (`/downloads/connector`, `/downloads/android`)
         │  /api/* 代理
         ▼
Go Backend Control Plane (backend/)
  ├── PostgreSQL (会话、用户、项目、任务、工作区元数据)
  ├── Runtime Coordinator (Docker / K8s Pod + PVC 调度)
  ├── Model Catalog & LLM Proxy Config (DeepSeek / Anthropic / LiteLLM / OpenAI-compatible)
  ├── SCM & Git PR Broker (受限差异读取与确认后建 PR)
  ├── Direct HTTP Integrations (Zhihu MCP、MiniMax 图文/H3、Hunyuan 3D Pro、腾讯联网搜索，由 Backend 经 netguard 或可选 APISIX 出口直连)
  ├── Plugin Broker (TUGANTRY_PLUGINS_FILE -> Worker /v1/execute)
  └── Built-in Auth / OIDC Auth
         │
         ├───► Agent Runtime (runtime/: pi-runtime / codex-runtime)
         │       ├── Isolated git worktree (/workspace)
         │       ├── Office Python helpers & controlled CLI shims
         │       └── Read-only subagent runner
         │
         └───► Optional Sidecar Workers (`workers/`, 重依赖/二进制/长连接状态引擎，不挂用户 PVC)
                 ├── browser/ (Chromium headless + 开源中文字体 PDF 审计)
                 ├── workers/markitdown-worker/ / ocr-adapter/ / media-worker/ / gcx-worker/
                 ├── workers/chart-worker/ / video-index-worker/ / dreamina-adapter/
                 └── 渠道与状态网关: workers/qichacha-worker/ / xiaohongshu-worker/ / wecom-worker/ / backend/cmd/dingtalk-worker/
```

## 2. 安全与信任边界

1. **凭证不进 Runtime Pod**
   - `Agent Runtime` 容器不挂载数据库密码、OIDC Client Secret、插件上游 Worker Token 或云厂商 AK/SK。
   - 外部系统调用通过 Backend Broker 或声明式 Plugin Proxy 转发，Runtime 中仅存在无凭证 CLI shim，请求均绑定当前登录主体（`X-TuGantry-Principal`）和短时桥接 Token（`RUNTIME_BRIDGE_TOKEN`）。

2. **SSRF 出站防护 (`backend/internal/netguard/`)**
   - 外部模型网关与媒体下载客户端在 DNS 解析及拨号阶段校验目标 IP，拦截回环地址（`127.0.0.0/8` / `::1`）、云元数据链路本地地址（`169.254.0.0/16`）、组播、CGNAT 与私网保留网段，同时禁用代理继承与 HTTP 重定向。
   - 仅当运维显式开启 `ALLOW_PRIVATE_LLM_ENDPOINTS=true` 时，才允许模型后端指向私有网段（适用于内网 Ollama / vLLM 或企业内网 LiteLLM 网关）。同样，知乎、MiniMax、混元生 3D、腾讯联网搜索以及 `video-index-worker` 调用的火山方舟等纯 HTTP 集成默认强制 HTTPS 与 `netguard` SSRF 防护（仅当显式开启 `ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true` 时允许通过集群内 APISIX 出口网关路由，并使用集群内共享的 `APISIX_EGRESS_KEY` 完成 `key-auth` 鉴权），生成的大体积图片、视频与 3D 模型则由 Runtime CLI 校验证书与外链后直接流式写入员工 `/workspace` PVC。

3. **只读子 Agent 与受控浏览器渲染**
   - 子 Agent 运行于受限只读沙箱，仅可读取当前工作区代码和检索信息，不继承写权限与破坏性系统操作。
   - Playwright / Chromium 不打包进用户 Runtime 镜像；网页截图与 HTML→PDF 渲染完全隔离在 `browser/` Worker Pod 中执行，且仅使用构建期从 Debian/Ubuntu APT 安装的开源字体（`fonts-noto-cjk`、`fonts-wqy-zenhei`、`fonts-liberation`），并通过 `pdffonts` 白名单审计后才允许返回 PDF 产物。

4. **Kubernetes 最小权限 (`deploy/k8s/rbac.yaml`)**
   - 仅有 Backend 使用 `ServiceAccount`（`tugantry-backend`），Role 作用域严格限定在单一命名空间内，`secrets` 权限不包含 `list`/`watch`，Frontend 显式关闭 `automountServiceAccountToken`。
   - 所有工作负载禁用特权提升（`allowPrivilegeEscalation: false`）并运行于非 root UID（`10001`）。

## 3. 工作区与持久化

- **项目与任务分支模型**：每个项目对应独立的工作区存储（本地 PVC / Bind Volume）和 Git 仓库，每个任务在独立 worktree 与分支中开发，支持提交、从主干拉取更新及确认后发起 PR。
- **插件框架 (`backend/internal/plugins` + `runtime/plugin-loader.mjs`)**：企业在部署 TuGantry 时无需改动 Go/Node 核心代码，只需编写一份 JSON 清单即可注册新的无凭证 CLI 工具与对应的 `SKILL.md` 说明目录。
