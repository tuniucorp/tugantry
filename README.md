# TuGantry

[![CI](https://github.com/tuniucorp/tugantry/actions/workflows/ci.yml/badge.svg)](https://github.com/tuniucorp/tugantry/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/tuniucorp/tugantry?style=flat&color=blue)](https://github.com/tuniucorp/tugantry/releases)
[![License](https://img.shields.io/github/license/tuniucorp/tugantry?style=flat&color=0b6b47)](LICENSE)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-Multi--Tenant-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/kubernetes-deployment.md)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-0b6b47?style=flat)](CONTRIBUTING.md)

**简体中文** | [English](README.en.md)

**TuGantry** 是一个面向企业和团队自托管的开放可扩展智能体工作台（Agent Workbench）。每个用户任务都在隔离的 Agent Runtime 工作区中执行，控制面后端统一托管凭证、模型路由、Git 协作、自动化 API 与插件权限边界。

本项目已在途牛实际生产环境中长期部署并稳定运行，积累了较为成熟的工程经验与业务落地效果。我们选择将整套核心方案开源，欢迎社区下载部署、提出宝贵意见并共同完善。

> **由 Coding Agent 全程构建**：整个代码库全部由 **Coding Agent** 完成，没有人工手写代码。我们也同样推荐你在**部署** TuGantry 时直接使用 Agent 来进行部署，在需要**修改或二次定制**代码时也完全可以直接用 Agent 来修改——仓库已配备 [AGENTS.md](AGENTS.md) 规范与完整的自动化测试及安全不变量校验，Agent 可以可靠地完成部署与改动验证。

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
| **算力与租户隔离** | **Kubernetes** + **云厂商 CSI 云盘（`Retain` + 可选 `VolumeSnapshot`）** | 基于 `RUNTIME_MODE=kubernetes` 为每位用户动态创建独立 StatefulSet 与 `10 GiB` `ReadWriteOnce` PVC；空闲自动缩容为 `0` 释放算力，唤醒时秒级挂载恢复 `/workspace`，并可按需开启每日 CSI 云盘快照备份（`tugantry-storage-controller`） |
| **统一网关与出口** | **Apache APISIX**（`yaml` 无 `etcd` 模式 + Ingress Controller）+ **公网 CLB / NAT** | 统一承接 Web/SSE 长连接流式输出（关闭缓冲 + `3600s` 超时）、Connector TCP `:7000` 隧道，以及可选带 `key-auth` 与白名单审计的 `/egress/*` 第三方集成出口代理 |
| **身份认证（SSO）** | **Keycloak 26**（或企业已有标准 **OIDC IdP**） | 默认开箱即用内置 Keycloak（`/auth/admin` 管理员工账号与角色），支持 PKCE 与角色权限映射；企业已有 Okta / Keycloak / Authelia 时仅需填入 `oidc_issuer` 即可自动切换 |
| **大模型路由网关** | **LiteLLM Proxy** | 独立隔离上游模型 Key（仅存在于 `tugantry-litellm-secrets`），为每位员工动态签发独立 Virtual Key，自动提供 30 天 Token 用量与上下文缓存命中统计 |
| **控制面数据存储** | **PostgreSQL 16** + **对象存储（TOS / COS / OSS / MinIO）** | 控制面业务库、Keycloak（`schema=keycloak`）与 LiteLLM（`schema=litellm`）按 Schema 复用同一套数据库实例，配合 VPC 内网 HTTPS 对象存储实现极简低运维 |
| **双引擎与连接器** | **Pi / Codex Runtime** + **FRP `0.71.0`** + **Tauri 2** + **`agent-browser`** + **Chromium** | 核心 Agent Runtime 与重依赖服务（如带开源中文字体审计的 `browser/` PDF 渲染）物理隔离；本地电脑连接器（`connector/`）通过受限短期 Lease 驱动用户本机浏览器与受控文件中转 |
| **零代码企业扩展** | **声明式 JSON 插件 (`TUGANTRY_PLUGINS_FILE`)** + **Sidecar Workers (`workers/`)** | 无需改动 TuGantry 核心 Go/Node 源码，即可挂接企业私有 CLI、HTTP API 与审批/合规边界 |

### 3. 深度集成企业内网数据与内部系统 API，摆脱传统界面依赖

企业级 AI 开发还有一个非常核心的诉求——**能够安全、顺畅地连接企业内网的数据源与运行环境**。借助 TuGantry 的声明式插件（`TUGANTRY_PLUGINS_FILE`）、隔离 HTTP ToolWorker（`workers/`）、OIDC 员工身份委派透传（`delegation`）与跨轮次确认门禁，企业无需修改核心源码，即可自定义开发并接入内部能力，在 Agent 对话中直接完成业务操作（完整二开示例见 [`examples/enterprise-extension/`](examples/enterprise-extension/README.md)）：

- **数据接口接入**：能够接入企业各项内网数据接口，包括业务数据库、大数据平台、实时数据流，以及可观测性、监控指标与告警系统等，让 Agent 直接基于真实内网数据开展检索、分析与故障排查。
- **内部系统 API 接入**：能够将企业内部系统（如内部研发/运维管理系统、OA、CRM、工单与审批系统等）的操作与功能封装接入，在 Agent 内直接发起查询、执行操作并进行人工确认流转。

从途牛的生产实践经验来看，将大量原有内部系统的能力通过 API 与数据接口接入 Agent 后，员工无需在多个后台页面间反复切换，可以显著摆脱对传统操作界面的依赖，日常使用与协作会变得非常便捷。

### 4. Runtime 设计理念：复用成熟开源 Agent 与「每员工独立 Pod + 独立存储」架构

在 Agent Runtime 的选型与运行架构设计上，TuGantry 同样遵循以下两个核心原则：

- **复用开源 Agent 框架（Pi 与 Codex），不重复重写 Agent**：目前的 Runtime 提供了 **Pi** 和 **Codex** 两个可选执行引擎。我们并没有重新开发一套独立的 Agent 内核，而是直接复用社区现有成熟的开源 Agent 框架能力，并在外围统一做好凭证隔离、工作区挂载与受控 CLI 封装。这一方面贯彻了「极简核心、最大化复用现有开源组件」的理念；另一方面也保留了继续接入更多 Agent 框架的扩展空间（从目前生产实践来看，Pi 与 Codex 双引擎已足够满足绝大多数工程与办公场景需求）。
- **为什么采用 K8s「每员工独立 Pod + 独立存储」架构**：
  - **执行隔离与共享底座兼得**：在 Kubernetes 中为每位员工分配独立的 Runtime Pod 运行，既保证了不同员工之间任务执行、进程与权限边界的充分隔离，又能让所有用户共同复用集群内集中托管的共享后端服务（模型网关、OIDC 鉴权、对象存储以及平台侧统一预置的 Skills 与内部数据/API 网关），显著降低员工个人反复配置 Skill 与接入内网数据接口的门槛和复杂度。
  - **专属持久化存储（独立 PVC）**：为每位员工单独配备一块持久化存储空间是非常必要的——员工的对话记录、代码分支以及各类中间与最终产物都能安全沉淀在自己的存储卷中；即使空闲时 Pod 自动缩容释放算力，恢复使用时仍可直接挂载同一块存储延续上下文与文件工作现场。
  - **利用云底座 CSI 快照进行每日备份（默认关闭，可按需开启）**：TuGantry 已内置基于 Kubernetes CSI `VolumeSnapshot` 的每日云盘快照与按快照恢复能力（[storage-controller](backend/cmd/storage-controller/main.go)），原生兼容火山引擎（`ebs.csi.volcengine.com`）、腾讯云（`com.tencent.cloud.csi.cbs`）、阿里云（`diskplugin.csi.alibabacloud.com`）与 AWS（`ebs.csi.amazonaws.com`）。开启后控制器会在每天凌晨 `03:00–04:00`（`Asia/Shanghai`）对已缩容且卸载的员工 PVC 分散生成当日快照，默认保留最近 7 天每日恢复点及此前 4 周每周 1 个恢复点（`RUNTIME_STORAGE_DELETE_ENABLED="false"`，默认只备份不删盘）。为避免轻量化集群引入额外快照存储开销或缺少 CSI Snapshot CRD，该能力**默认保持关闭**，按以下方式即可打开：
    - **火山引擎 VKE**（[deploy/volcengine/vke/](deploy/volcengine/vke/README.md)）：在 `terraform.tfvars` 中设置 `enable_storage_lifecycle = true`（将自动安装 VKE `snapshot-controller` 插件、创建 `VolumeSnapshotClass` 并部署控制器）。
    - **腾讯云 TKE**（[deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.md)）：确保集群已安装 CSI Snapshot CRD 后，在 `terraform.tfvars` 中设置 `enable_storage_lifecycle_controller = true`。
    - **阿里云 ACK**（[deploy/alicloud/ack/](deploy/alicloud/ack/README.md)）：在 `terraform.tfvars` 中设置 `enable_storage_lifecycle = true`（`variables.tf` 默认 `false`，`terraform.tfvars.example` 中已开启示例）。
    - **通用 Kubernetes**（[deploy/k8s/](deploy/k8s/storage-controller.yaml)）：确保集群已有对应的 `VolumeSnapshotClass`，将 [deploy/k8s/configmap.yaml](deploy/k8s/configmap.yaml) 中的 `RUNTIME_STORAGE_LIFECYCLE_ENABLED` 改为 `"true"`，核对 `storage-controller.yaml` 中的 `RUNTIME_SNAPSHOT_CLASS`，并将其加入 `kustomization.yaml` 部署。

---

## 成本对比、部署资源与公有云公开参考价格清单

### 1. 透明成本结构与性价比对比（对比按席位收费方案）

当前市面上主流开箱即用的企业 Agent 产品普遍采用**按席位收费（按人头每月/每年固定订阅）**，形成了一套独立于底层算力的商业定价体系——即使用户当月只使用数次或长期低频闲置，企业仍需按席位数量持续付费。如果团队更倾向省心免运维的开箱即用商用服务，选择按席位付费产品完全是一种合理方案；而 **TuGantry 开源自部署方案为企业提供了另一个高度透明、性价比更高的可选项**，全部费用只由两笔账组成：

1. **公有云基础设施费用**（算力、网络与存储，归企业自有云账号直接按实结算，没有任何软件加价）；
2. **大模型 API 调用费用**（直接向模型提供方或自有私有化算力结算，LiteLLM 明细全透明）。

得益于每用户 Runtime Pod 在空闲时自动缩容到 `0`、仅保留按量云盘的弹性机制，新增一名低中频员工的云资源边际成本极低（主要是 `10 GiB` 工作区云盘），团队人越多，人均固定成本越低。

### 2. 一套默认生产部署所需资源与公开参考价格（无折扣：按量 + 包月）

以下严格对应仓库 [deploy/volcengine/vke/](deploy/volcengine/vke/README.md) 与 [deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.md) **默认参数创建的一套标准高可用集群资源**（中国大陆主流地域如上海/广州/北京，按**无任何商业折扣的官网公开刊例价**估算，同时列出**按量计费**与**包月预付费**参考价格；若生产长期稳定运行选用 1 年以上包年包月或节省计划，计算与存储费通常还可再降约 30%–40%）：

#### 方案 A：火山引擎（Volcengine VKE 默认标准配置）

| 资源模块 | 默认编排规格 | 按量计费公开参考 | 包月参考（1个月刊例 / 720h 折算） |
| :--- | :--- | :--- | :--- |
| **VKE 托管集群** | `volcengine_vke_cluster`（托管控制面） | 托管集群控制面免费（`0 元/小时`） | **`0 元/月`**（免费） |
| **计算节点池** | `2 × ecs.g3i.xlarge`（4核 16GiB/台） | 约 `1.04 元/小时/台`<br>（2 台合计约 `2.08 元/小时` / `1,498 元/月`） | 约 `507 元/月/台`<br>（2 台包 1 个月参考约 **`1,014 元/月`**） |
| **块存储（EBS）** | `2 × 100 GiB` 节点系统盘 + `20 GiB` Postgres 盘（`ESSD_PL0`） | 约 `0.00105～0.0016 元/GiB/小时`<br>（共 `220 GiB` 约 `0.23～0.35 元/小时` / `166～252 元/月`） | 官方刊例 `0.50 元/GiB/月`<br>（`220 GiB` 约 **`110 元/月`**；每新增 1 名用户 `10 GiB` PVC **`5 元/月`**） |
| **公网 NAT 网关与 EIP** | `Small` 小型公网 NAT + 按流量 EIP | NAT 实例费约 `0.50 元/小时`（`360 元/月`）+ 出网流量 `0.80 元/GB` | NAT 支持包年包月（按量全月基准 **`360 元/月`**，转包月以价格计算器为准）+ 出网流量费 |
| **负载均衡 CLB（APISIX）** | `small_1` 小型公网 CLB | 规格费约 `0.02 元/小时` + LCU + 出网流量 `0.80 元/GB` | 约 **`14.4 元/月`** 起 + LCU 及公网流量/带宽费 |
| **对象存储（TOS）** | 私有 TOS Bucket（标准存储 + VPC 内网读写） | 存储约 `0.10～0.12 元/GB/月`（同地域内网免流量费） | 按实际占用容量计（例如 `100 GB` 约 **`10～12 元/月`**） |
| **可选项（默认关闭）** | `enable_volcengine_cr`（`Micro` 小微版 CR）<br>`enable_rds_postgresql`（托管 RDS PG） | `Micro` CR `0.08 元/小时`（`58 元/月`）；RDS 按规格另计 | 默认 `0 元`（开启 CR 小微版全月约 `58 元/月`） |
| **基准合计（不含大流量/RDS）** | — | **约 `2.8～3.0 元/小时`**<br>（7×24 全月约 **`2,000～2,200 元/月`**；工作日 220h/月按需启停约 **`620～660 元/月`**） | 节点与云盘包 1 月 + 网络按量基准约 **`1,500～1,520 元/月`**<br>（若节点/NAT 同签 1 年期包年包月，通常可降至 **`950～1,250 元/月`** 区间） |

#### 方案 B：腾讯云（Tencent Cloud TKE 默认标准配置）

| 资源模块 | 默认编排规格 | 按量计费公开参考 | 包月参考（1个月刊例 / 720h 折算） |
| :--- | :--- | :--- | :--- |
| **TKE 托管集群** | `L5` 托管集群控制面 | 约 `0.13～0.15 元/小时` | **仅支持按量计费**（不支持包年包月，720h 约 **`94～108 元/月`**） |
| **计算节点池** | `2 × SA5.LARGE16`（4核 16GiB/台） | 约 `0.85～0.89 元/小时/台`<br>（2 台合计约 `1.70～1.78 元/小时` / `1,224～1,282 元/月`） | 标准月价约 `436.8～458.4 元/月/台`<br>（2 台包 1 个月参考约 **`874～917 元/月`**；包 1 年约 6.4 折折算约 `560～590 元/月`） |
| **云硬盘（CBS）** | `2 × 100 GiB` 节点系统盘 + `20 GiB` Postgres 盘（`CLOUD_SSD`） | 广州/上海/北京 `0.0025 元/GiB/小时`（南京 `0.0014 元/GiB/小时`）<br>（`220 GiB` 约 `0.31～0.55 元/小时` / `222～396 元/月`） | 官方刊例 `1.00 元/GiB/月`<br>（`220 GiB` 为 **`220 元/月`**；每用户 `10 GiB` PVC **`10 元/月`**；若改选 `CLOUD_BSSD` 包月为 `0.50 元/GiB/月`） |
| **标准型 NAT 网关与 EIP** | `nat_product_version = 2` + 按流量 EIP | 实例费 `0.23 元/小时`（优惠 `0.195 元/小时`）+ CU 费约 `0.195～0.23 元/CU·小时` + 出网 `0.80 元/GB` | **仅支持按量计费**（不支持包年包月；日常 1–2 CU 720h 约 **`281～497 元/月`** + 出网流量费） |
| **负载均衡 CLB（APISIX）** | 性能容量型公网 CLB | 实例费 `0.20 元/小时` + LCU 约 `0.04 元/LCU·小时` + 出网 `0.80 元/GB` | 实例费 **`144 元/月`** + LCU 及公网带宽/流量费 |
| **对象存储（COS）** | 私有 COS Bucket（标准存储 + VPC 内网读写） | 存储约 `0.10～0.12 元/GB/月`（同地域内网免流量费） | 按实际占用容量计（例如 `100 GB` 约 **`10～12 元/月`**） |
| **可选项（默认关闭）** | `enable_managed_cr`（TCR 基础版）<br>`enable_managed_postgres`（TencentDB PG） | TCR 基础版国际站参考 `$0.14/小时`（国内站以控制台为准）；托管 PG 另计 | 默认 `0 元`（可直接使用 GitHub GHCR 公开镜像免配 TCR） |
| **基准合计（不含大流量/托管 DB）** | — | **约 `2.8～3.4 元/小时`**<br>（7×24 全月约 **`2,000～2,470 元/月`**；工作日 220h/月按需启停约 **`610～750 元/月`**） | 节点/云盘/CLB 包 1 月 + TKE/NAT 按量约 **`1,620～1,740 元/月`**<br>（若节点包 1 年且云盘改选 `CLOUD_BSSD`，总计约 **`1,200～1,350 元/月`**） |

> 提示：以上费用均为无折扣官网公开价格估算（不同大区、阶梯时长、CU/LCU 消耗及实际公网流量会有波动，建议部署前在火山引擎价格计算器或腾讯云价格计算器核对实时刊例）；单人开发测试或轻量团队可将节点改为单节点运行以进一步压缩成本。

### 3. 大模型 API 调用公开参考价（以默认接入 DeepSeek 官方为例）

TuGantry 原生兼容所有常见商用与开源模型接口，内置 LiteLLM 代理可充分利用上下文缓存（KV Cache）降低长对话前缀成本。以当前 DeepSeek 官方 API 按量公开价为例（单位：元/百万 tokens）：

| 模型 | 输入（缓存命中） | 输入（缓存未命中） | 输出 | 说明 |
| :--- | :--- | :--- | :--- | :--- |
| **`deepseek-flash`** | 高峰 `0.04` / 空闲 `0.02` | 高峰 `2.00` / 空闲 `1.00` | 高峰 `8.00` / 空闲 `4.00` | 高频日常任务与轻量 Agent 默认主力模型 |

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
- **Android 手机端接入（`android/`）**：开源 Kotlin + 受限系统 `WebView` 移动客户端，支持接入任意自托管 HTTPS 集群、OIDC SSO 自动探测、纯 IP 自签名证书显式 `SHA-256` 指纹固定与 `tugantry://connect` 深度链接，并可通过 `enable_android_downloads` 与 Web UI「设置 → 手机客户端（Android）」托管下载 APK。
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
- `android/` — 开源 Android 移动端 App（自托管服务器配置、自签名证书 SHA-256 指纹固定与 `/downloads/android` APK 托管，见 [android/README.md](android/README.md)）
- `workers/` — 可选独立执行 Worker（`*-worker/`、`*-adapter/`、`worker-lib/`）
- `deploy/k8s/`、`deploy/volcengine/vke/`、`deploy/tencentcloud/tke/`、`deploy/alicloud/ack/` — 通用 Kubernetes 部署清单（Kustomize）与火山引擎 VKE、腾讯云 TKE、阿里云 ACK（OpenTofu/Terraform + APISIX + CR）生产编排模板
- `examples/enterprise-extension/` — 企业私有化与二次开发完整示例模板（自定义品牌/Logo、声明式 Skill、隔离 ToolWorker、Kustomize/VKE 叠加编排与 CI 模板）
- `scripts/` — 本地开发、安全与文档索引校验脚本
- `docs/` — 架构、部署、开发、插件与 API 文档（[简体中文](docs/README.md) / [English](docs/en/README.md)）

## 贡献与安全反馈

提交 Pull Request 前请先阅读 [CONTRIBUTING.md](CONTRIBUTING.md)；如发现安全漏洞，请遵循 [SECURITY.md](SECURITY.md) 私下反馈。

## 开源协议

Copyright (c) Tuniu Corporation. 本项目基于 [Apache License 2.0](LICENSE) 开源。另见 [NOTICE](NOTICE) 与 [CLA.md](CLA.md)。
