# Deployment & Operations Guide

[简体中文](../deployment.md) | **English**

This guide covers configuration, authentication modes, Kubernetes deployment via `deploy/k8s/`, and container image builds for **TuGantry**.

> **For local hybrid source development**, use `make dev` / `make dev-pi` / `make dev-codex` / `make dev-share` ([Development Guide](development.md)). For production deployments, follow the **[Kubernetes Multi-Tenant & Enterprise Infrastructure Guide](kubernetes-deployment.md)**.

## 1. Environment Configuration Reference

Key runtime variables configured via Kubernetes `ConfigMap`/`Secret` (`deploy/k8s/configmap.yaml`, `deploy/k8s/secret.example.yaml`, or `.env.example` for local dev):

| Variable | Description | Example |
| --- | --- | --- |
| `AUTH_MODE` | Authentication mode: `oidc` (production default) / `builtin` / `dev` | `oidc` |
| `ADMIN_USERNAME` | Optional preset admin username for `builtin` mode | `admin` |
| `ADMIN_PASSWORD` | Optional preset admin password (leave blank to onboard via UI) | — |
| `SESSION_SECRET` | Session signing key (replace with >= 32 random bytes in prod) | random string |
| `BRIDGE_TOKEN` | Shared internal secret between Backend and Runtime/Sidecars | random string |
| `LLM_PROVIDER` | Primary provider: `deepseek` / `litellm` / `openai-compatible` | `litellm` |
| `LLM_BASE_URL` | DeepSeek / OpenAI-compatible or LiteLLM API base URL | `http://tugantry-litellm:4000/v1` |
| `LLM_MODEL` | Default model ID | `deepseek-flash` |
| `LITELLM_MODELS` | Comma-separated selectable models shown in Settings | `deepseek-flash` |
| `DEEPSEEK_API_KEY` | Direct DeepSeek API key (optional; can also be entered via Web UI on first login) | `sk-...` |
| `LLM_API_KEY` | Generic OpenAI-compatible / LiteLLM API key | `sk-...` |
| `LITELLM_MASTER_KEY` | Master key for bundled in-cluster `tugantry-litellm` (`deploy/k8s/litellm.yaml`) | `sk-...` |
| `LITELLM_UPSTREAM_MODEL` | Upstream model routed by `deploy/litellm/config.yaml` | `deepseek/deepseek-chat` |
| `ATTACHMENT_POLICY_VERSION` | Message attachment policy level (`4` = max 10 attachments, 50 MiB/doc, 15 MiB/image) | `4` |
| `ALLOW_PRIVATE_LLM_ENDPOINTS` | Allow private/loopback `LLM_BASE_URL` (e.g. Ollama / vLLM / in-cluster LiteLLM) | `true` |

Direct Backend HTTP integrations (`Zhihu`, `MiniMax`, `Hunyuan 3D`, `Tencent Web Search`) and optional isolated workers (`workers/qichacha-worker`, `workers/gcx-worker`, `workers/dreamina-adapter`, `workers/ocr-adapter`, `workers/video-index-worker`, `workers/markitdown-worker`, `workers/chart-worker`, `workers/media-worker`, `workers/xiaohongshu-worker`) can start with **no static API keys** configured in environment variables. Admins can configure shared platform defaults and individual users can set personal overrides under **SKILLS -> 授权配置**; credentials are AES-256-GCM encrypted in the Backend database and never enter the Agent Runtime. In production Kubernetes deployments, direct Backend integrations and `video-index-worker` can optionally route through Apache APISIX egress via `ZHIHU_BASE_URL` / `MINIMAX_BASE_URL` / `HUNYUAN_3D_BASE_URL` / `TENCENT_WEB_SEARCH_BASE_URL` / `VIDEO_ARK_BASE_URL` (+ `APISIX_EGRESS_KEY` from `tugantry-egress-secrets` or optional upstream-injecting `*_GATEWAY_KEY`, with `ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true`).

## 2. Authentication Modes

### Built-in Mode (`AUTH_MODE=builtin`)

- Credentials are securely hashed and stored in the control-plane database (PostgreSQL in Kubernetes or SQLite in local dev, `users` / `sessions`).
- Admins can add members, reset passwords, and enable/disable accounts directly in the Web UI.
- Recommended for self-hosted teams without an external SSO server. Set `COOKIE_SECURE=true` when serving over HTTPS.

### OIDC Mode (`AUTH_MODE=oidc`)

Connect Keycloak, Authelia, Okta, or any standard OpenID Connect provider:

- `OIDC_ISSUER`: Discovery issuer base URL
- `OIDC_CLIENT_ID` / `OIDC_CLIENT_SECRET`: OIDC client credentials
- `OIDC_REDIRECT_URL`: e.g. `https://tugantry.example.com/api/v1/auth/callback`
- `OIDC_REQUIRED_ROLE` (optional): Restrict sign-in to users holding a specific role claim

## 3. Kubernetes Deployment (`deploy/k8s/`)

> **Recommended Priority**: For full step-by-step instructions to get **multi-tenant per-user PVC Pods** running first and then integrate **Harbor, external HA PostgreSQL, OIDC SSO, S3/OSS/MinIO, and APISIX**, follow the dedicated **[Kubernetes Multi-Tenant & Enterprise Infrastructure Guide](kubernetes-deployment.md)**.

The `deploy/k8s/` directory provides Kustomize manifests for Kubernetes deployments:

- `namespace.yaml`: Default `tugantry` namespace
- `rbac.yaml`: `tugantry-backend`, `tugantry-runtime`, `tugantry-browser`, and `tugantry-storage-controller` ServiceAccounts plus least-privilege Roles/RoleBindings (no wildcards, no `list`/`watch` on secrets)
- `configmap.yaml`: Non-secret runtime configuration (`RUNTIME_MODE=kubernetes`, `BACKEND_SERVICE_NAME=tugantry-backend`, `RUNTIME_STORAGE_CLASS`), model defaults, and UI brand settings
- `secret.example.yaml`: Secret template (copy to `secret.yaml` externally; never commit live secrets)
- `postgres.yaml` / `litellm.yaml` / `backend.yaml` / `frontend.yaml` / `ingress.yaml` (bundled self-hosted LiteLLM Proxy backed by `schema=litellm` inside PostgreSQL, plus [deploy/litellm/config.yaml](../../deploy/litellm/config.yaml))
- `runtime-image-cache.yaml`: DaemonSet that pre-warms `tugantry-runtime-pi`, `tugantry-runtime-codex`, and `tugantry-browser` on every Linux worker node so first-login tenant Pods start quickly
- `network-policy.yaml` / `storage-controller.yaml` / `connector-frps.yaml` / `android-downloads.yaml`: Optional baseline NetworkPolicies, CSI snapshot lifecycle controller, Local Computer Connector FRP relay (`frps` + `/connector-frp-plugin`), and Android APK static downloads deployment (`/downloads/android`)
- `kustomization.yaml`: Image overrides and resource composition

### Optional: Local Computer Connector & Android App

- **Local Computer Connector**: Configure `local-computer` either via environment variables (`CONNECTOR_ENABLED=true`, `CONNECTOR_FRP_*`, `CONNECTOR_*_DOWNLOAD_URL`) or dynamically at runtime under **SKILLS -> 本地电脑使用** without hardcoding internal domains. See [connector/README.md](../../connector/README.en.md) for desktop client packaging and custom Server URL pairing.
- **Android Client App (`android/`)**: Set `enable_android_downloads = true` in OpenTofu (or configure `ANDROID_DOWNLOADS_MANIFEST_URL` / `ANDROID_DOWNLOAD_URL` / `ANDROID_VERSION`) to host signed APK installers under `/downloads/android/`, or configure custom external release URLs under Web **Settings -> 手机客户端（Android）**. See [android/README.en.md](../../android/README.en.md) for signing and CI release details.
- **DingTalk & WeCom Channels (`deploy/k8s/channels/`)**: Enable DingTalk Stream Bot (`dingtalk-worker`) and/or WeCom AIBot (`wecom-worker`) via the isolated Kubernetes overlay ([deploy/k8s/channels/README.en.md](../../deploy/k8s/channels/README.en.md)) or optional Docker Compose `--profile channels` services. See [Chat Channels Guide](channels.md) for setup and pairing steps.

Deploy and verify security invariants:

```bash
# 1. Provision real Secrets from secret.example.yaml or External Secrets, then apply
kubectl apply -k deploy/k8s/

# 2. Verify RBAC and Dockerfile invariants
scripts/verify-vat-rbac.sh
python3 scripts/lint-agent-invariants.py
```

## 4. Container Build Arguments

All Dockerfiles default to standard public registries and mirrors (Docker Hub, `mcr.microsoft.com/playwright`, `registry.npmjs.org`, `deb.debian.org`, `pypi.org`) and accept build-arg overrides where supported:

- `NPM_REGISTRY`: npm registry URL (default `https://registry.npmjs.org/`)
- `DEBIAN_MIRROR` / `PIP_INDEX_URL`: APT and Python package mirrors
- `GOPROXY`: Go module proxy override in `backend/Dockerfile`
- `NODE_BASE_IMAGE` / `PLAYWRIGHT_IMAGE`: Base image overrides
