# TuGantry System Architecture

[简体中文](../architecture.md) | **English**

TuGantry separates the **control plane** from the **execution plane**: user credentials, model API keys, database access, and external enterprise tokens remain inside Backend and isolated workers, while user agent tasks execute inside least-privilege, project- and task-isolated Runtime containers or Kubernetes Pods.

## 1. Component Topology

```text
Web Browser / Android App (`android/`) / Automation Client
         │
         ▼
Next.js Frontend (`frontend/`) + Optional Static Download Servers (`/downloads/connector`, `/downloads/android`)
         │  /api/* proxy
         ▼
Go Backend Control Plane (backend/)
  ├── PostgreSQL (sessions, users, projects, tasks, workspace metadata)
  ├── Runtime Coordinator (Docker / K8s Pod + PVC orchestration)
  ├── Model Catalog & LLM Proxy Config (DeepSeek / Anthropic / LiteLLM / OpenAI-compatible)
  ├── SCM & Git PR Broker (bounded diff inspection and confirmed PR creation)
  ├── Direct HTTP Integrations (Zhihu MCP, MiniMax Image/H3, Hunyuan 3D Pro, Tencent Web Search via netguard / optional APISIX egress)
  ├── Plugin Broker (TUGANTRY_PLUGINS_FILE -> Worker /v1/execute)
  └── Built-in Auth / OIDC Auth
         │
         ├───► Agent Runtime (runtime/: pi-runtime / codex-runtime)
         │       ├── Isolated Git worktree (/workspace)
         │       ├── Office Python helpers & controlled CLI shims
         │       └── Read-only subagent runner
         │
         └───► Optional Sidecar Workers (`workers/`, heavy binary/CLI/stateful engines, no user PVC)
                 ├── browser/ (Headless Chromium + open-source font PDF audit)
                 ├── workers/markitdown-worker/ / ocr-adapter/ / media-worker/ / gcx-worker/
                 ├── workers/chart-worker/ / video-index-worker/ / dreamina-adapter/
                 └── Channel & stateful gateways: workers/qichacha-worker/ / xiaohongshu-worker/ / wecom-worker/ / backend/cmd/dingtalk-worker/
```

## 2. Security & Trust Boundaries

1. **No Sensitive Credentials Inside Runtime Pods**
   - `Agent Runtime` containers never mount database credentials, OIDC client secrets, plugin upstream tokens, or cloud provider access keys.
   - Outbound calls to enterprise tools flow through Backend brokers or declarative plugin proxies. Runtime pods contain only credential-free CLI shims bound to the authenticated principal (`X-TuGantry-Principal`) and a scoped `RUNTIME_BRIDGE_TOKEN`.

2. **Outbound SSRF Protection (`backend/internal/netguard/`)**
   - External LLM gateway and media download transports validate destination IP addresses after DNS resolution at dial time, blocking loopback (`127.0.0.0/8`, `::1`), cloud metadata link-local addresses (`169.254.0.0/16`), multicast, CGNAT, and private RFC1918/ULA ranges while disabling proxy inheritance and HTTP redirects.
   - Private/loopback LLM endpoints are allowed only when `ALLOW_PRIVATE_LLM_ENDPOINTS=true` is explicitly enabled (for self-hosted Ollama, vLLM, or private LiteLLM gateways). Likewise, pure-HTTP external integrations (`zhihu`, `minimax`, `hunyuan-3d`, `tencent-web-search`, and `video-index-worker`'s `volc-ark`) default to strict HTTPS inside Backend (`netguard`) / worker clients and allow in-cluster APISIX egress URLs (authenticated with cluster-internal `APISIX_EGRESS_KEY` via `key-auth`) only when `ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true`, while large media assets stream directly into the employee `/workspace` PVC without buffering through Backend.

3. **Read-Only Subagents & Isolated Browser Rendering**
   - Subagents operate in a read-only sandbox restricted to workspace inspection and cannot inherit write permissions or mutating tool capabilities.
   - Chromium/Playwright binaries are excluded from user Runtime images. Screenshots and HTML-to-PDF conversion run inside the dedicated `browser/` worker using only Debian/Ubuntu APT open-source fonts (`fonts-noto-cjk`, `fonts-wqy-zenhei`, `fonts-liberation`), audited via `pdffonts` before artifacts are returned.

4. **Kubernetes Least Privilege (`deploy/k8s/rbac.yaml`)**
   - Only Backend binds a `ServiceAccount` (`tugantry-backend`) with a single-namespace `Role` whose `secrets` rules exclude `list` and `watch`. Frontend explicitly sets `automountServiceAccountToken: false`.
   - Workload Pods forbid privilege escalation (`allowPrivilegeEscalation: false`) and run under non-root UID `10001`.

## 3. Workspaces & Extensibility

- **Project & Task Branches**: Each project maps to dedicated workspace storage and a Git repository. Each task runs in its own Git worktree and branch, supporting pull/sync from the base branch and user-confirmed PR creation.
- **Declarative Plugins (`backend/internal/plugins` + `runtime/plugin-loader.mjs`)**: Deployers can register new internal CLIs and accompanying `SKILL.md` directories via JSON configuration without modifying core Go or Node.js code.
