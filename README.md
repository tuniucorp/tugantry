# TuGantry

**简体中文** | [English](README.en.md)

**TuGantry** 是一个面向企业和团队自托管的开放可扩展智能体工作台（Agent Workbench）。每个用户任务都在隔离的 Agent Runtime 工作区中执行，控制面后端统一托管凭证、模型路由、Git 协作、自动化 API 与插件权限边界。

本项目已在途牛实际生产环境中长期部署并稳定运行，积累了较为成熟的工程经验与业务落地效果。我们选择将整套核心方案开源，欢迎社区下载部署、提出宝贵意见并共同完善。

---

## 设计理念与架构选型

### 1. 企业私有化部署优先：仅需公有云账号即可一键拉起

企业部署 AI Agent 最核心的诉求是**代码、业务数据、系统凭证与运行环境全部留在企业内部**：

- **全自动化 IaC 一键编排**：仓库内置基于 **OpenTofu / Terraform + Kustomize** 的公有云自动化模板（支持 [火山引擎 VKE](deploy/volcengine/vke/README.md)、[腾讯云 TKE](deploy/tencentcloud/tke/README.md) 与 [阿里云 ACK](deploy/alicloud/ack/README.md)）。企业只需提供公有云账号凭证（`AK/SK`），即可在自有 VPC 内自动完成网络底座、Kubernetes 集群、持久化云盘存储类、私有对象存储（与最小权限子账号）、APISIX 网关及全部 TuGantry 工作负载的创建与交付，同时兼容通过 [deploy/k8s/](docs/kubernetes-deployment.md) 部署到企业任意自建 K8s 集群。
- **云基础设施与大模型彻底解耦**：公有云账号仅用于构建计算、存储与网络基础设施，不绑定任何云厂商模型；大模型接口可在部署参数或 Web 设置中自由指向 DeepSeek、Anthropic、OpenAI 兼容网关、LiteLLM、vLLM 或内网 Ollama。

### 2. 极简核心：有机融合开源基础设施与云底座，不重复造轮子

TuGantry 坚持**保持核心代码最精简**的设计原则——只聚焦做精智能体运行调度、跨租户凭证边界隔离、工作区持久化与企业工具编排，不重复建设身份系统、代理网关、数据库或模型计费网关，而是充分复用业界成熟稳定的**开源基础设施**与**公有云原生能力**，将其有机组合并注入 Agent 与大模型能力：

| 层次 | 选用的开源/云原生组件 | 承担职责与融合方式 |
| :--- | :--- | :--- |
| **算力与租户隔离** | **Kubernetes** + **云厂商 CSI 云盘（`Retain`）** | 基于 `RUNTIME_MODE=kubernetes` 为每位用户动态创建独立 StatefulSet 与 `10 GiB` `ReadWriteOnce` PVC；空闲自动缩容为 `0` 释放算力，唤醒时秒级挂载恢复 `/workspace` |
| **统一网关与出口** | **Apache APISIX**（`yaml` 无 `etcd` 模式 + Ingress Controller）+ **公网 CLB / NAT** | 统一承接 Web/SSE 长连接流式输出（关闭缓冲 + `3600s` 超时）、Connector TCP `:7000` 隧道，以及可选带 `key-auth` 与白名单审计的 `/egress/*` 第三方集成出口代理 |
| **身份认证（SSO）** | **Keycloak 26**（或企业已有标准 **OIDC IdP**） | 默认开箱即用内置 Keycloak（`/auth/admin` 管理员工账号与角色），支持 PKCE 与角色权限映射；企业已有 Okta / Keycloak / Authelia 时仅需填入 `oidc_issuer` 即可自动切换 |
| **大模型路由网关** | **LiteLLM Proxy** | 独立隔离上游模型 Key（仅存在于 `tugantry-litellm-secrets`），为每位员工动态签发独立 Virtual Key，自动提供 30 天 Token 用量与上下文缓存命中统计 |
| **控制面数据存储** | **PostgreSQL 16** + **对象存储（TOS / COS / OSS / MinIO）** | 控制面业务库、Keycloak（`schema=keycloak`）与 LiteLLM（`schema=litellm`）按 Schema 复用同一套数据库实例，配合 VPC 内网 HTTPS 对象存储实现极简低运维 |
| **双引擎与连接器** | **Pi / Codex Runtime** + **FRP `0.71.0`** + **Tauri 2** + **`agent-browser`** + **Chromium** | 核心 Agent Runtime 与重依赖服务（如带开源中文字体审计的 `browser/` PDF 渲染）物理隔离；本地电脑连接器（`connector/`）通过受限短期 Lease 驱动用户本机浏览器与受控文件中转 |
| **零代码企业扩展** | **声明式 JSON 插件 (`TUGANTRY_PLUGINS_FILE`)** + **Sidecar Workers (`workers/`)** | 无需改动 TuGantry 核心 Go/Node 源码，即可挂接企业私有 CLI、HTTP API 与审批/合规边界 |

---

## 成本对比、部署资源与公有云公开按量价格清单

### 1. 透明成本结构与性价比对比（对比按席位收费方案）

当前市面上主流开箱即用的企业 Agent 产品普遍采用**按席位收费（按人头每月/每年固定订阅）**，形成了一套独立于底层算力的商业定价体系——即使用户当月只使用数次或长期低频闲置，企业仍需按席位数量持续付费。如果团队更倾向省心免运维的开箱即用商用服务，选择按席位付费产品完全是一种合理方案；而 **TuGantry 开源自部署方案为企业提供了另一个高度透明、性价比更高的可选项**，全部费用只由两笔账组成：

1. **公有云基础设施费用**（算力、网络与存储，归企业自有云账号直接按实结算，没有任何软件加价）；
2. **大模型 API 调用费用**（直接向模型提供方或自有私有化算力结算，LiteLLM 明细全透明）。

得益于每用户 Runtime Pod 在空闲时自动缩容到 `0`、仅保留按量云盘的弹性机制，新增一名低中频员工的云资源边际成本极低（主要是 `10 GiB` 工作区云盘），团队人越多，人均固定成本越低。

### 2. 一套默认生产部署所需资源与公开按量参考价（无折扣）

以下严格对应仓库 [deploy/volcengine/vke/](deploy/volcengine/vke/README.md) 与 [deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.md) **默认参数创建的一套标准高可用集群资源**（中国大陆主流地域如上海/广州/北京，按**无任何商业折扣的官网按量计费公开刊例价**估算；若生产长期稳定运行改用包年包月或节省计划，通常还可降低约 30%–50%）：

#### 方案 A：火山引擎（Volcengine VKE 默认标准配置）

| 资源模块 | 默认编排规格 | 按量计费公开参考单价 | 估算小时费（720h/月参考） |
| :--- | :--- | :--- | :--- |
| **VKE 托管集群** | `volcengine_vke_cluster`（托管控制面） | 托管集群控制面免费（`0 元/小时`） | `0 元/小时` |
| **计算节点池** | `2 × ecs.g3i.xlarge`（4核 16GiB/台） | 约 `1.04 元/小时/台` | 约 `2.08 元/小时`（约 `1,498 元/月`） |
| **块存储（EBS）** | `2 × 100 GiB` 节点系统盘 + `20 GiB` Postgres 盘（`ESSD_PL0`） | 约 `0.00105～0.0016 元/GiB/小时` | 约 `0.23～0.35 元/小时`（约 `166～252 元/月`）<br>*（每新增 1 名活跃用户 `10 GiB` PVC 约 `8～11.5 元/月`）* |
| **公网 NAT 网关与 EIP** | `Small` 小型公网 NAT + 按流量 EIP | NAT 实例费约 `0.50 元/小时`；出网流量约 `0.80 元/GB` | 约 `0.50 元/小时`（约 `360 元/月`）+ 实际出网流量费 |
| **负载均衡 CLB（APISIX）** | `small_1` 小型公网 CLB | 实例费约 `0.02 元/小时` + LCU + 出网流量约 `0.80 元/GB` | 约 `0.02 元/小时` 起 + 少量 LCU 与出网流量费 |
| **对象存储（TOS）** | 私有 TOS Bucket（标准存储 + VPC 内网读写） | 存储约 `0.10～0.12 元/GB/月`（同地域内网免流量费） | 按实际占用容量计（例如 `100 GB` 约 `10～12 元/月`） |
| **可选项（默认关闭）** | `enable_volcengine_cr`（`Micro` 小微版 CR）<br>`enable_rds_postgresql`（托管 RDS PG） | CR 小微版约 `0.08 元/小时`（约 `58 元/月`）；<br>RDS 按所选规格另计 | 默认 `0 元`（开启 CR 微版仅多约 `0.08 元/小时`） |
| **基准合计（不含大流量/大存储）** | — | — | **约 `2.8～3.0 元/小时`**<br>（7×24 全月连续运行约 **`2,000～2,200 元/月`**；按工作日每天 10 小时开机 ≈ 220h/月 约 **`620～660 元/月`**） |

#### 方案 B：腾讯云（Tencent Cloud TKE 默认标准配置）

| 资源模块 | 默认编排规格 | 按量计费公开参考单价 | 估算小时费（720h/月参考） |
| :--- | :--- | :--- | :--- |
| **TKE 托管集群** | `L5` 托管集群控制面 | 控制面管理费约 `0.13 元/小时` | 约 `0.13 元/小时`（约 `94 元/月`） |
| **计算节点池** | `2 × SA5.LARGE16`（4核 16GiB/台） | 约 `0.85～0.89 元/小时/台` | 约 `1.70～1.78 元/小时`（约 `1,224～1,282 元/月`） |
| **云硬盘（CBS）** | `2 × 100 GiB` 节点系统盘 + `20 GiB` Postgres 盘（`CLOUD_SSD`） | 约 `0.0003～0.0004 元/GiB/小时` | 约 `0.07～0.09 元/小时`（约 `50～65 元/月`）<br>*（每新增 1 名活跃用户 `10 GiB` PVC 约 `2.2～3 元/月`）* |
| **标准型 NAT 网关与 EIP** | `nat_product_version = 2` + 按流量 EIP | 实例费约 `0.23 元/小时` + CU 费约 `0.23 元/CU·小时` + 出网约 `0.80 元/GB` | 按日常 1–2 CU 约 `0.46～0.69 元/小时` + 实际出网流量费 |
| **负载均衡 CLB（APISIX）** | 按量计费公网 CLB | 实例费约 `0.02～0.20 元/小时` + LCU 约 `0.04 元/LCU·小时` + 出网约 `0.80 元/GB` | 约 `0.06～0.24 元/小时` 起 + 实际出网流量费 |
| **对象存储（COS）** | 私有 COS Bucket（标准存储 + VPC 内网读写） | 存储约 `0.10～0.12 元/GB/月`（同地域内网免流量费） | 按实际占用容量计（例如 `100 GB` 约 `10～12 元/月`） |
| **可选项（默认关闭）** | `enable_managed_cr`（TCR 企业版基础版）<br>`enable_managed_postgres`（TencentDB PG） | TCR 基础版国际站参考 `$0.14/小时`（国内站以控制台为准）；托管 PG 按阶梯时长计 | 默认 `0 元`（可直接使用 GitHub GHCR 镜像免配 TCR） |
| **基准合计（不含大流量/大存储）** | — | — | **约 `2.4～2.8 元/小时`**<br>（7×24 全月连续运行约 **`1,750～2,050 元/月`**；按工作日 220h/月按需启停约 **`530～620 元/月`**） |

> 提示：以上费用均为无折扣官网按量计费估算（不同大区、阶梯时长及实际公网流量会有波动，建议部署前在火山引擎价格计算器或腾讯云价格计算器核对实时刊例）；单人开发测试或轻量团队可将节点改为单节点运行以进一步压缩成本。

### 3. 大模型 API 调用公开参考价（以默认接入 DeepSeek 官方为例）

TuGantry 原生兼容所有常见商用与开源模型接口，内置 LiteLLM 代理可充分利用上下文缓存（KV Cache）降低长对话前缀成本。以当前 DeepSeek 官方 API 按量公开价为例（单位：元/百万 tokens）：

| 模型 | 输入（缓存命中） | 输入（缓存未命中） | 输出 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| **`deepseek-flash`** | 高峰 `0.04` / 空闲 `0.02` | 高峰 `2.00` / 空闲 `1.00` | 高峰 `8.00` / 空闲 `4.00` | 高频日常任务与轻量 Agent 默认主力模型 |
| **`deepseek-v4-pro`** | 高峰 `0.30` / 空闲 `0.15` | 高峰 `9.00` / 空闲 `4.50` | 高峰 `27.00` / 空闲 `13.50` | 复杂推理、全仓库重构与深度编排 |

*(空闲时段指工作日非高峰时段及周末、法定节假日全天；实际模型计费以对应模型服务商官网最新定价为准。)*

---

## 核心特性

- **双引擎 Agent Runtime**：支持 `pi-runtime`（默认通用 Agent）与 `codex-runtime`，在独立容器 / Kubernetes Pod 与隔离 Git worktree 中运行代码、读写工作区并产出结构化产物。
- **生产级 SSO 优先认证与内置账号模式**：
  - `AUTH_MODE=oidc`（Kubernetes / 生产默认）：对接企业已有标准 OIDC SSO（Keycloak、Authelia、Dex、Okta 等），支持通过 `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS` 指定 TuGantry 管理员；若暂无现成 SSO，Kubernetes 清单自带开箱即用的内置 **Keycloak**（`deploy/k8s/keycloak.yaml`），直接在 `/auth/admin` 管理员工账号与密码，无需 TuGantry 自行维护用户管理界面。
  - `AUTH_MODE=builtin`：免外部 IdP 的内置用户名/密码认证（存储于 PostgreSQL 或本地开发 SQLite）。
- **多模型与自定义模型接入**：原生支持 DeepSeek、Anthropic、OpenAI 兼容接口及 LiteLLM Gateway；支持通过 `LITELLM_MODELS` 声明多模型目录并在前端设置中切换，支持通过 `ALLOW_PRIVATE_LLM_ENDPOINTS=true` 接入内网 Ollama / vLLM。
- **零侵入声明式插件与品牌定制框架**：通过 `TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON` 挂载企业内部 CLI、API 与隔离 HTTP ToolWorker，并通过 `APP_BRAND_*` 运行时覆盖品牌名称与 Logo（详见 [插件扩展指南](docs/plugins.md) 与可运行示例 [`examples/enterprise-extension/`](examples/enterprise-extension/README.md)）。
- **独立隔离 Sidecar Workers**：可选挂载浏览器截图与 PDF 渲染（`browser/`，仅使用开源 APT 字体）、图表（`workers/chart-worker/`）、文档解析（`workers/markitdown-worker/`）、音视频处理（`workers/media-worker/`）、OCR 与常见三方渠道网关。
- **本地电脑连接器（`connector/`）**：跨平台 Tauri 桌面客户端，通过设备授权码与 FRP over TLS 将用户本机浏览器与受控文件中转接入任务，支持在 Web UI（`SKILLS 配置 → 本地电脑使用`）动态配置服务端与下载链接，无内网域名硬编码。
- **个人自动化与出站 SSRF 防护**：提供受限 Scope 的 Bearer 自动化 API（[Automation API](docs/automation-api.md)），并通过 `backend/internal/netguard/` 在拨号期拦截未放行的私网、回环和云元数据地址。

## 生产架构：Kubernetes 多租户独立 PVC 与开源基础设施接入

TuGantry 的核心架构运行在 **Kubernetes（`RUNTIME_MODE=kubernetes`）** 上，为每位用户动态挂载独立的 `ReadWriteOnce` PVC 与 StatefulSet 执行空间，默认内置 **LiteLLM Proxy 网关** 签发 per-user 虚拟 Key 与用量统计，并可逐步接入企业现有的 **PostgreSQL、Harbor 私有镜像仓、SSO（OIDC）、OSS/MinIO 对象存储与 APISIX 网关**。

请优先阅读 **[Kubernetes 多租户 PVC 部署与开源基础设施接入指南](docs/kubernetes-deployment.md)**（[English Guide](docs/en/kubernetes-deployment.md)）。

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

更多目录说明、Kubernetes 部署与开发规范，请查阅 [文档导航](docs/README.md)（[English Documentation](docs/en/README.md)）。

## 目录结构

- `backend/` — Go HTTP API、内置认证 / OIDC、工作区与 Git 协调、Kubernetes Runtime 调度、插件与自动化路由
- `frontend/` — Next.js Web 工作台界面与品牌配置
- `runtime/` — Node.js Pi / Codex Agent Runtime、受控 CLI 代理与内置 Skills
- `browser/` — 隔离 Chromium 截图与 PDF 渲染 Worker（基于开源字体 `fonts-wqy-microhei`、`fonts-dejavu-core`；见 [browser/FONTS.md](browser/FONTS.md)）
- `connector/` — 跨平台 Tauri 本地电脑连接器（经 FRP TLS 接入本地浏览器与文件中转，见 [connector/README.md](connector/README.md)）
- `workers/` — 可选独立执行 Worker（`*-worker/`、`*-adapter/`、`worker-lib/`）
- `deploy/k8s/`、`deploy/volcengine/vke/`、`deploy/tencentcloud/tke/`、`deploy/alicloud/ack/` — 通用 Kubernetes 部署清单（Kustomize）与火山引擎 VKE、腾讯云 TKE、阿里云 ACK（OpenTofu/Terraform + APISIX + CR）生产编排模板
- `examples/enterprise-extension/` — 企业私有化与二次开发完整示例模板（自定义品牌/Logo、声明式 Skill、隔离 ToolWorker、Kustomize/VKE 叠加编排与 CI 模板）
- `scripts/` — 本地开发、安全与文档索引校验脚本
- `docs/` — 架构、部署、开发、插件与 API 文档（[简体中文](docs/README.md) / [English](docs/en/README.md)）

## 贡献与安全反馈

提交 Pull Request 前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)；如发现安全漏洞，请遵循 [SECURITY.md](SECURITY.md) 私下反馈。

## 开源协议

Copyright (c) Tuniu Corporation. 本项目基于 [Apache License 2.0](LICENSE) 开源。另见 [NOTICE](NOTICE) 与 [CLA.md](CLA.md)。
