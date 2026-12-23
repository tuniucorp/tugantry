# TuGantry

[![CI](https://github.com/tuniucorp/tugantry/actions/workflows/ci.yml/badge.svg)](https://github.com/tuniucorp/tugantry/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/tuniucorp/tugantry?style=flat&color=blue)](https://github.com/tuniucorp/tugantry/releases)
[![License](https://img.shields.io/github/license/tuniucorp/tugantry?style=flat&color=0b6b47)](LICENSE)
[![Kubernetes](https://img.shields.io/badge/Kubernetes-Multi--Tenant-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/en/kubernetes-deployment.md)
[![PRs Welcome](https://img.shields.io/badge/PRs-welcome-0b6b47?style=flat)](CONTRIBUTING.en.md)

[简体中文](README.md) | **English**

**TuGantry** is an open, self-hosted, extensible Agent Workbench for teams and enterprises. Every user task executes inside an isolated Agent Runtime workspace, while the control-plane backend manages credentials, model routing, Git workflows, the Automation API, and plugin trust boundaries.

TuGantry has been deployed and running in Tuniu's production environment with solid engineering maturity and practical results. We open-sourced the core platform so teams can self-host it freely, and we welcome community feedback, criticism, and contributions to help make it even better.

> **Built Entirely by Coding Agents**: The entire codebase was developed end-to-end by **Coding Agents**, with no hand-written code. We also recommend using Agents both when **deploying** TuGantry and when **modifying or customizing** the codebase—the repository includes [AGENTS.md](AGENTS.md) guidelines alongside automated test suites and safety-invariant checks so Agents can deploy and iterate on changes reliably.

---

## Design Philosophy & Architecture Choices

### 1. Enterprise Self-Hosting First: Deploy Automatically with Just Your Cloud Account

Enterprise agent adoption requires **source code, workspace data, credentials, and execution environments to remain inside your own network boundary**:

- **Automated IaC Deployment**: Built-in **OpenTofu / Terraform + Kustomize** stacks for [Volcengine VKE](deploy/volcengine/vke/README.en.md), [Tencent Cloud TKE](deploy/tencentcloud/tke/README.en.md), and [Alibaba Cloud ACK](deploy/alicloud/ack/README.en.md). Supplying your public cloud credentials (`AK/SK`) automatically provisions a dedicated VPC, NAT Gateway, managed Kubernetes cluster, Retain block storage, private object storage with least-privilege IAM keys, Apache APISIX gateway, and all TuGantry workloads—while [deploy/k8s/](docs/en/kubernetes-deployment.md) supports any existing Kubernetes cluster.
- **Infrastructure Decoupled from Models**: Cloud credentials provision only compute, network, and storage infrastructure without locking you into any cloud provider's LLM service. Connect DeepSeek, Anthropic, any OpenAI-compatible endpoint, LiteLLM, vLLM, or on-prem Ollama independently.

### 2. Minimal Core: Compose Proven Open-Source Infrastructure Instead of Reinventing Wheels

TuGantry keeps its own codebase focused and minimal—concentrating strictly on agent runtime orchestration, tenant credential isolation, Git workspaces, and declarative tool governance—by organically combining battle-tested **open-source infrastructure** and **cloud-native building blocks** with Agent Runtimes and LLMs:

| Layer | Open-Source / Cloud Component | Role & Integration |
| :--- | :--- | :--- |
| **Compute & Tenant Isolation** | **Kubernetes** + **Cloud CSI Block Storage (`Retain` + optional `VolumeSnapshot`)** | `RUNTIME_MODE=kubernetes` provisions a dedicated StatefulSet and `10 GiB` `ReadWriteOnce` PVC per user; idle pods scale to `0` automatically, resume `/workspace` in seconds, and optionally support daily CSI snapshots (`tugantry-storage-controller`) |
| **Ingress & Egress Gateway** | **Apache APISIX** (etcd-free `yaml` mode + Ingress Controller) + **CLB / NAT** | Handles HTTPS, unbuffered SSE streaming (`3600s` timeouts), Connector FRP TCP `:7000` tunneling, and optional `key-auth` / domain-audited `/egress/*` outbound API routing |
| **SSO / Identity** | **Keycloak 26** (or external **OIDC IdP**) | Bundled out of the box with PKCE, role mapping, and user lifecycle management at `/auth/admin`—or seamlessly bypassed when pointing `oidc_issuer` at your corporate IdP |
| **LLM Routing Gateway** | **LiteLLM Proxy** | Isolates upstream provider keys inside `tugantry-litellm-secrets`, issues per-user Virtual Keys, and tracks 30-day token usage & prompt cache hit rates |
| **Control-Plane Persistence** | **PostgreSQL 16** + **Object Storage (TOS / COS / OSS / MinIO)** | Consolidates backend state, Keycloak (`schema=keycloak`), and LiteLLM (`schema=litellm`) into isolated schemas in one PostgreSQL instance alongside internal VPC S3 storage |
| **Agent Runtimes & Connector** | **Pi / Codex Runtime** + **FRP `0.71.0`** + **Tauri 2** + **`agent-browser`** + **Chromium** | Keeps heavy dependencies (e.g., `browser/` PDF rendering audited against open-source APT fonts) isolated from user pods, while `connector/` bridges a user's local browser and controlled file exchange over short-lived FRP TLS leases |
| **Zero-Code Extensions** | **Declarative Plugins (`TUGANTRY_PLUGINS_FILE`)** + **Sidecar Workers (`workers/`)** | Attach enterprise CLIs, APIs, approval gates, and custom branding without modifying TuGantry core Go/Node code |

### 3. Deep Intranet Integration: Connecting Enterprise Data & Internal APIs

A critical requirement for enterprise developers is **integrating internal data sources and intranet environments** cleanly. Using TuGantry's declarative plugin contract (`TUGANTRY_PLUGINS_FILE`), isolated HTTP ToolWorkers (`workers/`), OIDC identity delegation (`delegation`), and multi-turn confirmation gates, teams can build and connect custom internal integrations right inside the Agent without touching core platform code (see [`examples/enterprise-extension/`](examples/enterprise-extension/README.en.md)):

- **Enterprise Data Interfaces**: Connect internal databases, big-data platforms, real-time data streams, as well as observability, monitoring metrics, and alerting systems—enabling agents to query live intranet data and troubleshoot issues directly.
- **Internal System APIs**: Wrap actions and capabilities from internal systems (internal admin consoles, OA, CRM, ticketing, approvals, etc.) so users can invoke them straight from Agent conversations with proper approval boundaries.

From Tuniu's production experience, exposing internal system capabilities to Agents through standardized APIs and data interfaces removes the friction of switching across legacy UIs—freeing teams from heavy interface dependence and making daily operations significantly faster and more convenient.

### 4. Runtime Design Philosophy: Proven Open-Source Agents & Per-User Pod + Dedicated Storage

TuGantry's execution layer is shaped around two pragmatic choices:

- **Reuse Open-Source Agent Frameworks (Pi & Codex) Instead of Building Another Agent**: Runtime currently supports two selectable execution engines—**Pi** and **Codex**. Rather than writing a custom agent loop from scratch, TuGantry builds on proven open-source agent frameworks while standardizing credential isolation, workspace mounting, and controlled CLI shims around them. This directly fulfills our *"minimal core, maximize reuse of existing open-source building blocks"* philosophy. The runtime abstraction can accommodate additional agent engines in the future, though Pi and Codex already cover the vast majority of real-world engineering and productivity workloads.
- **Why Kubernetes with Per-Employee Pod + Dedicated Storage**:
  - **Strong Tenant Isolation Alongside Shared Backend Services**: Running a dedicated Runtime Pod per user in Kubernetes provides clean execution and permission isolation, while still allowing users to share centralized backend infrastructure (model gateway, SSO identity, object storage, and pre-integrated platform Skills and enterprise data/API connectors)—eliminating the setup burden for individual employees configuring skills and data APIs on their own.
  - **Why Dedicated Per-User Storage (PVC) Matters**: Every user needs a persistent workspace disk of their own so conversation history, Git worktrees, and generated artifacts stay durably stored in their own volume—allowing idle Pods to scale cleanly to zero and seamlessly re-mount the exact workspace state on resume.
  - **Daily Cloud CSI Snapshot Backups (Off by Default, Opt-In)**: TuGantry includes built-in daily PVC snapshotting and snapshot-backed restore via Kubernetes CSI `VolumeSnapshot` ([storage-controller](backend/cmd/storage-controller/main.go)), supporting Volcengine (`ebs.csi.volcengine.com`), Tencent Cloud (`com.tencent.cloud.csi.cbs`), Alibaba Cloud (`diskplugin.csi.alibabacloud.com`), and AWS (`ebs.csi.amazonaws.com`). When enabled, it staggers snapshots for idle/detached user PVCs daily during `03:00–04:00` (`Asia/Shanghai`), retains all 7 daily recovery points plus 1 weekly point for the preceding 4 ISO weeks, and keeps `RUNTIME_STORAGE_DELETE_ENABLED="false"` by default (snapshots only, without deleting source PVCs). To keep minimal deployments free of extra snapshot charges and CRD prerequisites, this feature is **disabled by default** and can be enabled as follows:
    - **Volcengine VKE** ([deploy/volcengine/vke/](deploy/volcengine/vke/README.en.md)): set `enable_storage_lifecycle = true` in `terraform.tfvars` (automatically installs the VKE `snapshot-controller` addon, `VolumeSnapshotClass`, and controller).
    - **Tencent Cloud TKE** ([deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.en.md)): ensure CSI Snapshot CRDs are installed on the cluster, then set `enable_storage_lifecycle_controller = true` in `terraform.tfvars`.
    - **Alibaba Cloud ACK** ([deploy/alicloud/ack/](deploy/alicloud/ack/README.en.md)): set `enable_storage_lifecycle = true` in `terraform.tfvars` (`variables.tf` defaults to `false`; enabled in `terraform.tfvars.example`).
    - **Generic Kubernetes** ([deploy/k8s/](deploy/k8s/storage-controller.yaml)): ensure a matching `VolumeSnapshotClass` exists, set `RUNTIME_STORAGE_LIFECYCLE_ENABLED: "true"` in [deploy/k8s/configmap.yaml](deploy/k8s/configmap.yaml), align `RUNTIME_SNAPSHOT_CLASS` in `storage-controller.yaml`, and include `storage-controller.yaml` in `kustomization.yaml`.

---

## Cost Transparency, Resource Inventory & Public Reference Pricing

### 1. Transparent Two-Part Cost vs. Per-Seat Enterprise Agent SaaS

Turnkey commercial enterprise Agent products typically charge **per seat** under a standalone subscription model—meaning companies pay a fixed monthly/annual fee for every headcount even when usage is infrequent or idle. If your organization prefers a turnkey managed SaaS, per-seat pricing is a valid option; **TuGantry offers an open-source, self-hosted alternative** with only two completely transparent cost components:

1. **Public Cloud Infrastructure** (compute, networking, and storage billed directly by your own cloud account with zero software markup);
2. **LLM Token Usage** (billed directly at upstream provider or self-hosted inference rates with per-user telemetry via LiteLLM).

Because idle per-user Runtime Pods automatically scale down to `0`—retaining only an inexpensive `10 GiB` workspace disk—adding occasional users carries minimal marginal cloud cost, making self-hosting significantly more cost-effective as teams scale.

### 2. Per-Deployment Cloud Resources & Public Reference Pricing (Pay-As-You-Go + Monthly)

The estimates below match the default HA configurations created by [deploy/volcengine/vke/](deploy/volcengine/vke/README.en.md) and [deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.en.md) in Mainland China regions (such as Shanghai/Beijing/Guangzhou) using **undiscounted public CNY list prices** for both **pay-as-you-go** and **monthly subscription** options (1-year+ commitments typically reduce compute & storage charges by an additional 30%–40%):

#### Option A: Volcengine VKE Standard Deployment

| Resource | Default Template Spec | Pay-As-You-Go Public Reference | Monthly Reference (1-Mo PrePaid / 720h Equiv.) |
| :--- | :--- | :--- | :--- |
| **VKE Control Plane** | `volcengine_vke_cluster` (Managed VKE) | Managed control plane free (`¥0/hr`) | **`¥0/mo`** (Free) |
| **Worker Node Pool** | `2 × ecs.g3i.xlarge` (4 vCPU / 16 GiB each) | ~`¥1.04/hr` per node<br>(~`¥2.08/hr` / ~`¥1,498/mo` for 2 nodes) | ~`¥507/mo` per node<br>(~**`¥1,014/mo`** for 2 nodes, 1-mo list ref) |
| **Block Storage (EBS)** | `2 × 100 GiB` OS disks + `20 GiB` Postgres disk (`ESSD_PL0`) | ~`¥0.00105–0.0016/GiB/hr`<br>(`220 GiB` total ≈ `¥0.23–0.35/hr` / `¥166–252/mo`) | Official list `¥0.50/GiB/mo`<br>(`220 GiB` ≈ **`¥110/mo`**; `¥5/mo` per active user `10 GiB` PVC) |
| **NAT Gateway & EIP** | `Small` NAT Gateway + Pay-by-Traffic EIP | NAT ~`¥0.50/hr` (`¥360/mo`) + egress ~`¥0.80/GB` | Supports PrePaid monthly (720h baseline **`¥360/mo`**; verify PrePaid rate in console) + egress |
| **CLB Load Balancer** | `small_1` Public CLB (Apache APISIX) | Spec ~`¥0.02/hr` + LCU + egress ~`¥0.80/GB` | ~**`¥14.4/mo+`** + LCU & egress / bandwidth |
| **Object Storage (TOS)** | Private TOS Bucket (Standard, VPC internal endpoint) | ~`¥0.10–0.12/GB/mo` (no VPC internal transfer fee) | Usage-based (e.g. `100 GB` ≈ **`¥10–12/mo`**) |
| **Optional (Off by Default)** | `enable_volcengine_cr` (`Micro` CR)<br>`enable_rds_postgresql` (Managed RDS PG) | `Micro` CR `¥0.08/hr` (`~¥58/mo`); RDS billed by spec | `¥0` by default (`~¥58/mo` if Micro CR enabled) |
| **Baseline Total (excl. heavy egress/RDS)** | — | **~`¥2.8–3.0/hr`**<br>(24×7 monthly ~**`¥2,000–2,200/mo`**; workday ~220h/mo schedule ~**`¥620–660/mo`**) | 1-mo compute/disk + network baseline ~**`¥1,500–1,520/mo`**<br>(~**`¥950–1,250/mo`** typical with 1-year PrePaid terms) |

#### Option B: Tencent Cloud TKE Standard Deployment

| Resource | Default Template Spec | Pay-As-You-Go Public Reference | Monthly Reference (1-Mo PrePaid / 720h Equiv.) |
| :--- | :--- | :--- | :--- |
| **TKE Control Plane** | Managed TKE `L5` cluster | ~`¥0.13–0.15/hr` | **Pay-as-you-go only** (no monthly plan; 720h ≈ **`¥94–108/mo`**) |
| **Worker Node Pool** | `2 × SA5.LARGE16` (4 vCPU / 16 GiB each) | ~`¥0.85–0.89/hr` per node<br>(~`¥1.70–1.78/hr` / ~`¥1,224–1,282/mo` for 2 nodes) | ~`¥436.8–458.4/mo` per node list<br>(~**`¥874–917/mo`** for 2 nodes 1-mo; ~`¥560–590/mo` equiv. on 1-yr term) |
| **Block Storage (CBS)** | `2 × 100 GiB` OS disks + `20 GiB` Postgres disk (`CLOUD_SSD`) | SH/GZ/BJ `¥0.0025/GiB/hr` (Nanjing `¥0.0014/GiB/hr`)<br>(`220 GiB` ≈ `¥0.31–0.55/hr` / `¥222–396/mo`) | Official list **`¥1.00/GiB/mo`**<br>(`220 GiB` = **`¥220/mo`**; `¥10/mo` per `10 GiB` PVC; `CLOUD_BSSD` is `¥0.50/GiB/mo`) |
| **NAT Gateway & EIP** | Standard V2 NAT Gateway + Pay-by-Traffic EIP | Instance `¥0.23/hr` (`¥0.195/hr` promo) + ~`¥0.195–0.23/CU·hr` + egress `¥0.80/GB` | **Pay-as-you-go only** (no monthly plan; 1–2 CU 720h ≈ **`¥281–497/mo`** + egress) |
| **CLB Load Balancer** | Public CLB (Performance Capacity) | Instance `¥0.20/hr` + ~`¥0.04/LCU·hr` + egress `¥0.80/GB` | Instance **`¥144/mo`** + LCU & bandwidth/egress |
| **Object Storage (COS)** | Private COS Bucket (Standard, VPC internal endpoint) | ~`¥0.10–0.12/GB/mo` (no VPC internal transfer fee) | Usage-based (e.g. `100 GB` ≈ **`¥10–12/mo`**) |
| **Optional (Off by Default)** | `enable_managed_cr` (TCR Enterprise Basic)<br>`enable_managed_postgres` (TencentDB PG) | TCR Basic Intl ref `$0.14/hr` (check CN console); Managed PG billed hourly | `¥0` by default (can pull public GHCR images directly without TCR) |
| **Baseline Total (excl. heavy egress/RDS)** | — | **~`¥2.8–3.4/hr`**<br>(24×7 monthly ~**`¥2,000–2,470/mo`**; workday ~220h/mo schedule ~**`¥610–750/mo`**) | 1-mo CVM/CBS/CLB + hourly TKE/NAT ~**`¥1,620–1,740/mo`**<br>(~**`¥1,200–1,350/mo`** with 1-yr CVM + `CLOUD_BSSD`) |

> Note: Figures above are undiscounted public estimates; exact charges vary by region, tiered duration, CU/LCU utilization, and outbound traffic. Verify real-time quotes in the Volcengine or Tencent Cloud pricing calculators before provisioning. Single-node test deployments can reduce compute cost further.

### 3. LLM Token Reference Pricing (Using DeepSeek Official API as Example)

With bundled LiteLLM Proxy context-cache telemetry, token costs remain completely transparent (CNY per 1M tokens):

| Model | Input (Cache Hit) | Input (Cache Miss) | Output | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **`deepseek-flash`** | Peak `¥0.04` / Off-peak `¥0.02` | Peak `¥2.00` / Off-peak `¥1.00` | Peak `¥8.00` / Off-peak `¥4.00` | Recommended high-frequency general agent model |

---

## Key Features

- **Dual-Engine Agent Runtime**: Supports `pi-runtime` (default general-purpose agent) and `codex-runtime`, running inside isolated containers or Kubernetes Pods with per-task Git worktrees to read/write workspaces, run tests, and produce structured artifacts.
- **SSO-First Production Auth & Built-in Local Admin**:
  - `AUTH_MODE=oidc` (Kubernetes / Production default): Standard OpenID Connect SSO for enterprise identity providers (Keycloak, Authelia, Dex, Okta) with role/user admin designation (`OIDC_ADMIN_ROLE`, `OIDC_ADMIN_USERS`), or zero-external-dependency bundled **Keycloak** (`deploy/k8s/keycloak.yaml`) for managing team users & passwords cleanly.
  - `AUTH_MODE=builtin`: Built-in username/password sign-in stored in PostgreSQL (or SQLite in local dev) without requiring an external IdP.
- **Multi-Provider & Custom LLM Routing**: Supports DeepSeek, Anthropic, OpenAI-compatible APIs, and LiteLLM Gateway; configure multiple selectable models via `LITELLM_MODELS` in Settings, and connect internal Ollama / vLLM endpoints with `ALLOW_PRIVATE_LLM_ENDPOINTS=true`.
- **Zero-Code Declarative Plugin Framework**: Mount internal enterprise CLIs, APIs, and isolated HTTP ToolWorkers via `TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON`, plus runtime brand/logo overrides (`APP_BRAND_*`) without modifying core code (see [Plugin Extension Guide](docs/en/plugins.md) and runnable [`examples/enterprise-extension/`](examples/enterprise-extension/README.en.md)).
- **Isolated Sidecar Workers**: Optional sidecars for headless Chromium screenshots & PDF rendering (`browser/`, using only open-source APT fonts; see [browser/FONTS.en.md](browser/FONTS.en.md)), charts (`workers/chart-worker/`), document conversion (`workers/markitdown-worker/`), audio/video processing (`workers/media-worker/`), OCR, and messaging bots.
- **Local Computer Connector (`connector/`)**: Cross-platform Tauri desktop client paired via Device Code Flow and FRP over TLS so tasks can drive a user's local browser and transfer files with explicit Web UI FRP/download configuration (no hardcoded internal domains).
- **Android Mobile App (`android/`)**: Open-source Kotlin + hardened `WebView` Android client supporting self-hosted HTTPS origins, automatic OIDC SSO detection, explicit user-confirmed `SHA-256` certificate pinning for bare-IP/self-signed clusters, `tugantry://connect` deep links, and optional in-cluster APK hosting via `enable_android_downloads` / Web Settings.
- **Automation API & Outbound SSRF Guard**: Scoped Bearer Automation API ([Automation API](docs/en/automation-api.md)) and dial-time IP validation in `backend/internal/netguard/` blocking loopback, link-local metadata, and private IP ranges unless explicitly allowed.

## Production Architecture (Kubernetes Multi-Tenant PVC + Enterprise Stack)

TuGantry's core production architecture runs on Kubernetes (`RUNTIME_MODE=kubernetes`), provisioning an isolated StatefulSet + `ReadWriteOnce` PVC per user alongside an in-cluster **LiteLLM Proxy** (enabled by default for per-user Virtual Keys and usage tracking) and your enterprise stack (**PostgreSQL**, **Harbor**, **OIDC SSO**, **S3/OSS/MinIO**, and **APISIX Gateway**).

Follow the step-by-step **[Kubernetes Multi-Tenant & Enterprise Infrastructure Guide](docs/en/kubernetes-deployment.md)** ([中文指南](docs/kubernetes-deployment.md)).

## Local Development

Prerequisites: Go 1.26+, Node.js 24+, Python 3.12+, Docker.

```bash
make dev            # Start local dev environment with mock runtime
make dev-pi         # Start local Backend/Frontend + containerized Pi Runtime
make dev-codex      # Start local Backend/Frontend + containerized Codex Runtime
make test           # Run Go, Frontend, Runtime, doc index, RBAC, and invariant checks
make test-workers   # Run standalone worker unit tests
```

For architecture details, Kubernetes deployment, and contribution guidelines, see the [Documentation Index](docs/en/README.md) ([中文文档导航](docs/README.md)).

## Repository Layout

- `backend/` — Go HTTP API, built-in / OIDC auth, workspace & Git orchestration, Kubernetes Runtime coordinator, plugin broker, and Automation API
- `frontend/` — Next.js web workbench UI and configurable branding
- `runtime/` — Node.js Pi / Codex Agent Runtime kernel, controlled CLI proxies, and built-in skills
- `browser/` — Isolated Chromium screenshot and PDF rendering worker (APT open-source fonts: `fonts-wqy-microhei`, `fonts-dejavu-core`; see [browser/FONTS.en.md](browser/FONTS.en.md))
- `connector/` — Tauri desktop Local Computer Connector (local browser automation + file transfer over FRP TLS; [connector/README.en.md](connector/README.en.md))
- `android/` — Open-source Android client app (self-hosted HTTPS origin setup, certificate fingerprint pinning, and `/downloads/android` APK hosting; [android/README.en.md](android/README.en.md))
- `workers/` — Optional isolated execution workers (`*-worker/`, `*-adapter/`, `worker-lib/`)
- `deploy/k8s/`, `deploy/volcengine/vke/`, `deploy/tencentcloud/tke/`, `deploy/alicloud/ack/` — Generic Kubernetes deployment manifests (Kustomize), plus Volcengine VKE, Tencent Cloud TKE, and Alibaba Cloud ACK Terraform/OpenTofu + Apache APISIX + CR production templates
- `examples/enterprise-extension/` — Complete runnable enterprise customization example (custom branding/logo, declarative Skills, isolated HTTP worker, Kustomize overlay, VKE integration, and CI pipeline)
- `scripts/` — Local dev, security, RBAC, and documentation verification scripts
- `docs/` — Architecture, deployment, development, plugin, and API documentation ([简体中文](docs/README.md) / [English](docs/en/README.md))

## Contributing & Security

See [CONTRIBUTING.en.md](CONTRIBUTING.en.md) before opening Pull Requests and [SECURITY.en.md](SECURITY.en.md) for responsible vulnerability reporting.

## License

Copyright (c) Tuniu Corporation. Licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) and [CLA.en.md](CLA.en.md).
