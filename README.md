# TuGantry

**English** | [简体中文](README.zh-CN.md)

**TuGantry** is an open, self-hosted, extensible Agent Workbench for teams and enterprises. Every user task executes inside an isolated Agent Runtime workspace, while the control-plane backend manages credentials, model routing, Git workflows, the Automation API, and plugin trust boundaries.

## Key Features

- **Dual-Engine Agent Runtime**: Supports `pi-runtime` (default general-purpose agent) and `codex-runtime`, running inside isolated containers or Kubernetes Pods with per-task Git worktrees to read/write workspaces, run tests, and produce structured artifacts.
- **SSO-First Production Auth & Built-in Local Admin**:
  - `AUTH_MODE=oidc` (Kubernetes / Production default): Standard OpenID Connect SSO for enterprise identity providers (Keycloak, Authelia, Dex, Okta) with role/user admin designation (`OIDC_ADMIN_ROLE`, `OIDC_ADMIN_USERS`), or zero-external-dependency bundled **Keycloak** (`deploy/k8s/keycloak.yaml`) for managing team users & passwords cleanly.
  - `AUTH_MODE=builtin`: Built-in username/password sign-in stored in PostgreSQL (or SQLite in local dev) without requiring an external IdP.
- **Multi-Provider & Custom LLM Routing**: Supports DeepSeek, Anthropic, OpenAI-compatible APIs, and LiteLLM Gateway; configure multiple selectable models via `LITELLM_MODELS` in Settings, and connect internal Ollama / vLLM endpoints with `ALLOW_PRIVATE_LLM_ENDPOINTS=true`.
- **Zero-Code Declarative Plugin Framework**: Mount internal enterprise CLIs, APIs, and isolated HTTP ToolWorkers via `TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON`, plus runtime brand/logo overrides (`APP_BRAND_*`) without modifying core code (see [Plugin Extension Guide](docs/plugins.md) and runnable [`examples/enterprise-extension/`](examples/enterprise-extension/README.md)).
- **Isolated Sidecar Workers**: Optional sidecars for headless Chromium screenshots & PDF rendering (`browser/`, using only open-source APT fonts), charts (`workers/chart-worker/`), document conversion (`workers/markitdown-worker/`), audio/video processing (`workers/media-worker/`), OCR, and messaging bots.
- **Local Computer Connector (`connector/`)**: Cross-platform Tauri desktop client paired via Device Code Flow and FRP over TLS so tasks can drive a user's local browser and transfer files with explicit Web UI FRP/download configuration (no hardcoded internal domains).
- **Automation API & Outbound SSRF Guard**: Scoped Bearer Automation API ([Automation API](docs/automation-api.md)) and dial-time IP validation in `backend/internal/netguard/` blocking loopback, link-local metadata, and private IP ranges unless explicitly allowed.

## Production Architecture (Kubernetes Multi-Tenant PVC + Enterprise Stack)

TuGantry's core production architecture runs on Kubernetes (`RUNTIME_MODE=kubernetes`), provisioning an isolated StatefulSet + `ReadWriteOnce` PVC per user alongside an in-cluster **LiteLLM Proxy** (enabled by default for per-user Virtual Keys and usage tracking) and your enterprise stack (**PostgreSQL**, **Harbor**, **OIDC SSO**, **S3/OSS/MinIO**, and **APISIX Gateway**).

Follow the step-by-step **[Kubernetes Multi-Tenant & Enterprise Infrastructure Guide](docs/kubernetes-deployment.md)** ([中文指南](docs/zh-CN/kubernetes-deployment.md)).

## Local Development

Prerequisites: Go 1.26+, Node.js 24+, Python 3.12+, Docker.

```bash
make dev            # Start local dev environment with mock runtime
make dev-pi         # Start local Backend/Frontend + containerized Pi Runtime
make dev-codex      # Start local Backend/Frontend + containerized Codex Runtime
make test           # Run Go, Frontend, Runtime, doc index, RBAC, and invariant checks
make test-workers   # Run standalone worker unit tests
```

For architecture details, Kubernetes deployment, and contribution guidelines, see the [Documentation Index](docs/README.md) ([中文文档导航](docs/zh-CN/README.md)).

## Repository Layout

- `backend/` — Go HTTP API, built-in / OIDC auth, workspace & Git orchestration, Kubernetes Runtime coordinator, plugin broker, and Automation API
- `frontend/` — Next.js web workbench UI and configurable branding
- `runtime/` — Node.js Pi / Codex Agent Runtime kernel, controlled CLI proxies, and built-in skills
- `browser/` — Isolated Chromium screenshot and PDF rendering worker (APT open-source fonts: `fonts-noto-cjk`, `fonts-wqy-zenhei`, `fonts-liberation`)
- `connector/` — Tauri desktop Local Computer Connector (local browser automation + file transfer over FRP TLS; [connector/README.md](connector/README.md))
- `workers/` — Optional isolated execution workers (`*-worker/`, `*-adapter/`, `worker-lib/`)
- `deploy/k8s/`, `deploy/volcengine/vke/`, `deploy/tencentcloud/tke/` — Generic Kubernetes deployment manifests (Kustomize), plus Volcengine VKE and Tencent Cloud TKE Terraform/OpenTofu + Apache APISIX + CR production templates
- `examples/enterprise-extension/` — Complete runnable enterprise customization example (custom branding/logo, declarative Skills, isolated HTTP worker, Kustomize overlay, VKE integration, and CI pipeline)
- `scripts/` — Local dev, security, RBAC, and documentation verification scripts
- `docs/` — Architecture, deployment, development, plugin, and API documentation ([English](docs/README.md) / [简体中文](docs/zh-CN/README.md))

## Contributing & Security

See [CONTRIBUTING.md](CONTRIBUTING.md) before opening Pull Requests and [SECURITY.md](SECURITY.md) for responsible vulnerability reporting.

## License

Copyright (c) Tuniu Corporation. Licensed under the [Apache License 2.0](LICENSE). See [NOTICE](NOTICE) and [CLA.md](CLA.md).
