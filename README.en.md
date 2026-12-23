# TuGantry

[简体中文](README.md) | **English**

**TuGantry** is an open, self-hosted, extensible Agent Workbench for teams and enterprises. Every user task executes inside an isolated Agent Runtime workspace, while the control-plane backend manages credentials, model routing, Git workflows, the Automation API, and plugin trust boundaries.

TuGantry has been deployed and running in Tuniu's production environment with solid engineering maturity and practical results. We open-sourced the core platform so teams can self-host it freely, and we welcome community feedback, criticism, and contributions to help make it even better.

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
| **Compute & Tenant Isolation** | **Kubernetes** + **Cloud CSI Block Storage (`Retain`)** | `RUNTIME_MODE=kubernetes` provisions a dedicated StatefulSet and `10 GiB` `ReadWriteOnce` PVC per user; idle pods scale to `0` automatically and resume `/workspace` in seconds |
| **Ingress & Egress Gateway** | **Apache APISIX** (etcd-free `yaml` mode + Ingress Controller) + **CLB / NAT** | Handles HTTPS, unbuffered SSE streaming (`3600s` timeouts), Connector FRP TCP `:7000` tunneling, and optional `key-auth` / domain-audited `/egress/*` outbound API routing |
| **SSO / Identity** | **Keycloak 26** (or external **OIDC IdP**) | Bundled out of the box with PKCE, role mapping, and user lifecycle management at `/auth/admin`—or seamlessly bypassed when pointing `oidc_issuer` at your corporate IdP |
| **LLM Routing Gateway** | **LiteLLM Proxy** | Isolates upstream provider keys inside `tugantry-litellm-secrets`, issues per-user Virtual Keys, and tracks 30-day token usage & prompt cache hit rates |
| **Control-Plane Persistence** | **PostgreSQL 16** + **Object Storage (TOS / COS / OSS / MinIO)** | Consolidates backend state, Keycloak (`schema=keycloak`), and LiteLLM (`schema=litellm`) into isolated schemas in one PostgreSQL instance alongside internal VPC S3 storage |
| **Agent Runtimes & Connector** | **Pi / Codex Runtime** + **FRP `0.71.0`** + **Tauri 2** + **`agent-browser`** + **Chromium** | Keeps heavy dependencies (e.g., `browser/` PDF rendering audited against open-source APT fonts) isolated from user pods, while `connector/` bridges a user's local browser and controlled file exchange over short-lived FRP TLS leases |
| **Zero-Code Extensions** | **Declarative Plugins (`TUGANTRY_PLUGINS_FILE`)** + **Sidecar Workers (`workers/`)** | Attach enterprise CLIs, APIs, approval gates, and custom branding without modifying TuGantry core Go/Node code |

---

## Cost Transparency, Resource Inventory & Public Pay-As-You-Go Estimates

### 1. Transparent Two-Part Cost vs. Per-Seat Enterprise Agent SaaS

Turnkey commercial enterprise Agent products typically charge **per seat** under a standalone subscription model—meaning companies pay a fixed monthly/annual fee for every headcount even when usage is infrequent or idle. If your organization prefers a turnkey managed SaaS, per-seat pricing is a valid option; **TuGantry offers an open-source, self-hosted alternative** with only two completely transparent cost components:

1. **Public Cloud Infrastructure** (compute, networking, and storage billed directly by your own cloud account with zero software markup);
2. **LLM Token Usage** (billed directly at upstream provider or self-hosted inference rates with per-user telemetry via LiteLLM).

Because idle per-user Runtime Pods automatically scale down to `0`—retaining only an inexpensive `10 GiB` workspace disk—adding occasional users carries minimal marginal cloud cost, making self-hosting significantly more cost-effective as teams scale.

### 2. Per-Deployment Cloud Resources & Public Pay-As-You-Go Reference Pricing (No Discounts)

The estimates below match the default HA configurations created by [deploy/volcengine/vke/](deploy/volcengine/vke/README.en.md) and [deploy/tencentcloud/tke/](deploy/tencentcloud/tke/README.en.md) in Mainland China regions (such as Shanghai/Beijing/Guangzhou) using **public undiscounted pay-as-you-go list prices in CNY** (switching steady production clusters to monthly/reserved plans typically lowers compute cost by 30%–50%):

#### Option A: Volcengine VKE Standard Deployment

| Resource | Default Template Spec | Public Pay-As-You-Go Unit Reference | Estimated Hourly / Monthly Cost (720h/mo) |
| :--- | :--- | :--- | :--- |
| **VKE Control Plane** | `volcengine_vke_cluster` (Managed VKE) | Managed control plane fee free (`¥0/hr`) | `¥0/hr` |
| **Worker Node Pool** | `2 × ecs.g3i.xlarge` (4 vCPU / 16 GiB each) | ~`¥1.04/hr` per node | ~`¥2.08/hr` (~`¥1,498/mo`) |
| **Block Storage (EBS)** | `2 × 100 GiB` OS disks + `20 GiB` Postgres disk (`ESSD_PL0`) | ~`¥0.00105–0.0016/GiB/hr` | ~`¥0.23–0.35/hr` (~`¥166–252/mo`)<br>*(+`~¥8–11.5/mo` per active user `10 GiB` PVC)* |
| **NAT Gateway & EIP** | `Small` NAT Gateway + Pay-by-Traffic EIP | NAT ~`¥0.50/hr`; outbound traffic ~`¥0.80/GB` | ~`¥0.50/hr` (~`¥360/mo`) + actual egress traffic |
| **CLB Load Balancer** | `small_1` Public CLB (Apache APISIX) | Instance ~`¥0.02/hr` + LCU + egress ~`¥0.80/GB` | ~`¥0.02/hr+` + LCU & egress traffic |
| **Object Storage (TOS)** | Private TOS Bucket (Standard, VPC internal endpoint) | ~`¥0.10–0.12/GB/mo` (no VPC internal transfer fee) | Usage-based (e.g. `100 GB` ≈ `¥10–12/mo`) |
| **Optional (Off by Default)** | `enable_volcengine_cr` (`Micro` CR)<br>`enable_rds_postgresql` (Managed RDS PG) | `Micro` CR ~`¥0.08/hr` (~`¥58/mo`);<br>Managed RDS billed by selected spec | `¥0` by default (`+¥0.08/hr` if Micro CR enabled) |
| **Baseline Total (excl. heavy egress/storage)** | — | — | **~`¥2.8–3.0/hr`**<br>(24×7 monthly ~**`¥2,000–2,200/mo`**; workday ~220h/mo schedule ~**`¥620–660/mo`**) |

#### Option B: Tencent Cloud TKE Standard Deployment

| Resource | Default Template Spec | Public Pay-As-You-Go Unit Reference | Estimated Hourly / Monthly Cost (720h/mo) |
| :--- | :--- | :--- | :--- |
| **TKE Control Plane** | Managed TKE `L5` cluster | ~`¥0.13/hr` | ~`¥0.13/hr` (~`¥94/mo`) |
| **Worker Node Pool** | `2 × SA5.LARGE16` (4 vCPU / 16 GiB each) | ~`¥0.85–0.89/hr` per node | ~`¥1.70–1.78/hr` (~`¥1,224–1,282/mo`) |
| **Block Storage (CBS)** | `2 × 100 GiB` OS disks + `20 GiB` Postgres disk (`CLOUD_SSD`) | ~`¥0.0003–0.0004/GiB/hr` | ~`¥0.07–0.09/hr` (~`¥50–65/mo`)<br>*(+`~¥2.2–3/mo` per active user `10 GiB` PVC)* |
| **NAT Gateway & EIP** | Standard V2 NAT Gateway + Pay-by-Traffic EIP | Instance ~`¥0.23/hr` + ~`¥0.23/CU·hr` + egress ~`¥0.80/GB` | ~`¥0.46–0.69/hr` (1–2 CU) + actual egress traffic |
| **CLB Load Balancer** | Pay-As-You-Go Public CLB (Apache APISIX) | Instance ~`¥0.02–0.20/hr` + ~`¥0.04/LCU·hr` + egress ~`¥0.80/GB` | ~`¥0.06–0.24/hr+` + actual egress traffic |
| **Object Storage (COS)** | Private COS Bucket (Standard, VPC internal endpoint) | ~`¥0.10–0.12/GB/mo` (no VPC internal transfer fee) | Usage-based (e.g. `100 GB` ≈ `¥10–12/mo`) |
| **Optional (Off by Default)** | `enable_managed_cr` (TCR Enterprise Basic)<br>`enable_managed_postgres` (TencentDB PG) | TCR Basic Intl ref `$0.14/hr` (verify regional CN console rate); Managed PG tiered hourly | `¥0` by default (can pull public GHCR images directly without TCR) |
| **Baseline Total (excl. heavy egress/storage)** | — | — | **~`¥2.4–2.8/hr`**<br>(24×7 monthly ~**`¥1,750–2,050/mo`**; workday ~220h/mo schedule ~**`¥530–620/mo`**) |

> Note: Figures above are undiscounted public pay-as-you-go estimates; exact charges vary by region, tiered runtime duration, and outbound traffic. Verify real-time quotes in the Volcengine or Tencent Cloud pricing calculators before provisioning. Single-node test deployments can reduce compute cost further.

### 3. LLM Token Reference Pricing (Using DeepSeek Official API as Example)

With bundled LiteLLM Proxy context-cache telemetry, token costs remain completely transparent (CNY per 1M tokens):

| Model | Input (Cache Hit) | Input (Cache Miss) | Output | Notes |
| :--- | :--- | :--- | :--- | :--- |
| **`deepseek-flash`** | Peak `¥0.04` / Off-peak `¥0.02` | Peak `¥2.00` / Off-peak `¥1.00` | Peak `¥8.00` / Off-peak `¥4.00` | Recommended high-frequency general agent model |
| **`deepseek-v4-pro`** | Peak `¥0.30` / Off-peak `¥0.15` | Peak `¥9.00` / Off-peak `¥4.50` | Peak `¥27.00` / Off-peak `¥13.50` | Complex reasoning, multi-file refactoring & orchestration |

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
- `workers/` — Optional isolated execution workers (`*-worker/`, `*-adapter/`, `worker-lib/`)
- `deploy/k8s/`, `deploy/volcengine/vke/`, `deploy/tencentcloud/tke/`, `deploy/alicloud/ack/` — Generic Kubernetes deployment manifests (Kustomize), plus Volcengine VKE, Tencent Cloud TKE, and Alibaba Cloud ACK Terraform/OpenTofu + Apache APISIX + CR production templates
- `examples/enterprise-extension/` — Complete runnable enterprise customization example (custom branding/logo, declarative Skills, isolated HTTP worker, Kustomize overlay, VKE integration, and CI pipeline)
- `scripts/` — Local dev, security, RBAC, and documentation verification scripts
- `docs/` — Architecture, deployment, development, plugin, and API documentation ([简体中文](docs/README.md) / [English](docs/en/README.md))

## Contributing & Security

See [CONTRIBUTING.en.md](CONTRIBUTING.en.md) before opening Pull Requests and [SECURITY.en.md](SECURITY.en.md) for responsible vulnerability reporting.

## License

Copyright (c) Tuniu Corporation. Licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) and [CLA.en.md](CLA.en.md).
