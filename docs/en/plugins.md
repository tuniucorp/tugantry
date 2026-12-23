# Extending TuGantry with Custom Skills & Workers (Decoupled Plugins)

[简体中文](../plugins.md) | **English**

TuGantry supports **zero-code declarative plugins** so open-source adopters and enterprise teams (such as maintaining a separate private internal extension repository) can integrate custom Skills, CLIs, Web UI authorization forms, cross-turn confirmation gates, and isolated HTTP Workers **without modifying TuGantry core source code or rebuilding core Runtime images**.

## 1. Two-Repository Decoupled Architecture

Keep `tugantry` (upstream public core) and `tugantry-extensions` (your private CLI/Skill/Worker repository) loosely coupled across clean runtime contracts:

1. **Manifest stays on Backend (`TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON` / `/etc/tugantry/plugins/plugins.json`)**:
   Worker URLs (`workerUrl`), worker shared secrets (`workerTokenEnv`), and optional user credential definitions (`auth`) are loaded **only inside TuGantry Backend** (`backend/internal/plugins`). Agent Pods never receive upstream endpoints or secrets.
2. **Zero-rebuild Skill delivery (`skillMarkdown` / `skillDir`)**:
   When a plugin declares `skillMarkdown` — or when Backend can read `<skillDir>/SKILL.md` (relative `skillDir` paths resolve relative to `TUGANTRY_PLUGINS_FILE`) — Backend hydrates the markdown into the secret-free runtime manifest (`RuntimeManifestJSON`), and both **Pi** (`sdk-runtime.mjs`) and **Codex** (`codex-runtime.mjs`) materialize `SKILL.md` dynamically per runtime/pod. No Runtime Dockerfile edit or image rebuild is needed.
3. **Runtime CLI shims (`runtime/plugin-cli-proxy.mjs`) & Kubernetes / Local Bridge relay**:
   Both Pi and Codex create controlled CLI executables on `PATH` that relay via `127.0.0.1:8787/internal/v1/tool-proxy/plugin/<id>` -> Backend `POST /internal/v1/plugins/{pluginID}/execute`.
   - In **Kubernetes**, Backend injects `TUGANTRY_PLUGINS` + `TUGANTRY_PLUGIN_*` env vars into employee Pods and auto-mounts the optional ConfigMap `tugantry-plugins` at `/etc/tugantry/plugins`.
   - In **local `bridge` mode (`make dev-pi`)**, Backend automatically syncs the active plugin manifest, `TUGANTRY_INTERNAL_BACKEND_URL`, and per-principal HMAC tokens to the local runtime container via `POST /v1/plugins`.

## 2. Full Manifest Schema

Create `plugins.json` (mounted at `/etc/tugantry/plugins/plugins.json` in K8s or pointed to by `TUGANTRY_PLUGINS_FILE` in local dev):

```json
[
  {
    "id": "jira-sync",
    "name": "Jira Sync",
    "cli": "jira",
    "version": "1.2.0",
    "description": "Search and create internal Jira issues.",
    "availability": "All supported models",
    "internalOnly": false,
    "workerUrl": "http://jira-worker.tugantry-extensions.svc:8899",
    "workerTokenEnv": "JIRA_WORKER_TOKEN",
    "timeoutSeconds": 30,
    "maxArgv": 32,
    "maxArgBytes": 16384,
    "allowedSubcommands": ["list", "get", "create"],
    "confirmSubcommands": ["create"],
    "confirmation": {
      "serviceLabel": "Jira",
      "actionLabel": "Create Jira Issue",
      "summaryTitle": "Confirm creating Jira issue?"
    },
    "auth": {
      "displayName": "Jira Workspace",
      "eyebrow": "INTERNAL EXTENSION",
      "summary": "Configure Jira API Token (supports Platform Default and Personal Override).",
      "securityNote": "Encrypted with AES-256-GCM on Backend and delivered only to jira-worker.",
      "credentialEnv": "JIRA_DEFAULT_TOKEN",
      "fields": [
        { "key": "apiToken", "label": "API Token", "type": "password", "required": true },
        { "key": "site", "label": "Jira Site", "type": "text", "required": false, "placeholder": "jira.example.com" }
      ]
    },
    "skillDir": "./skills/jira-sync"
  }
]
```

Export worker secret(s) (minimum 32 characters) in Backend env:

```sh
JIRA_WORKER_TOKEN="replace-with-at-least-32-chars-random-secret"
JIRA_DEFAULT_TOKEN="optional-platform-env-fallback-token"
```

## 3. Declarative Web UI Authorization (`auth`)

When `auth` is present:
- TuGantry automatically exposes `plugin:<id>` on `GET/PUT/DELETE /api/v1/settings/integrations` and dynamically renders a **授权配置 (Authorization Settings)** card under **Skills** without editing frontend code.
- Credentials support **Platform Default** (admin-configured, shared) and **Personal Override** (employee-configured), stored AES-256-GCM encrypted in `integration_credentials`, or fallback to Backend env `credentialEnv`.
- Execution fails closed (`403 plugin_not_authorized`) until credentials are configured.
- On execution, Backend injects decrypted credentials strictly server-to-worker via headers:
  - `X-TuGantry-Plugin-Credentials`: JSON object `{ "apiToken": "...", "site": "..." }`
  - `X-TuGantry-Upstream-Credential`: primary scalar secret (convenience header when a single key or `apiKey`/`token`/`accessSecret`/`secretKey`/`apiToken` exists)

## 4. Cross-Turn Confirmation Gate (`requiresConfirmation` / `confirmSubcommands`)

When `requiresConfirmation: true` (or `confirmSubcommands` matches `argv[0]`):
1. Calling the plugin CLI in Turn N does **not** invoke the external Worker. Instead, Backend records a pending operation bound to `(principal, taskId, preparedRunId, inputDigest, credentialVersion)` and returns JSON with `"pendingConfirmation": true`, `"confirmationKey": "..."`, and `"command": "tugantry-confirm confirm --confirmation-key ..."`.
2. Attempting to confirm in the same Turn fails closed (`409 confirmation_requires_later_turn`).
3. After explicit user approval in Turn N+1, the agent runs `tugantry-confirm confirm --confirmation-key <key>`, which claims the operation once and invokes the Worker with the stored `argv` and credentials.

- **Workerless / pure-skill plugins (`"kind": "skill"`)**: Omit `workerUrl` and `workerTokenEnv` to register instruction-only Skills or multi-file guide bundles (`skillFiles`, e.g. `references/*.md`, `agents/*.yaml`) with zero CLI shim created on `PATH`.
- **OIDC Token Delegation (`"delegation"`)**: Configure `{ "audience": "...", "scope": "...", "requiredClientRole": "...", "requireNumericUid": true }` so Backend exchanges the signed-in employee's OIDC token via RFC 8693 and forwards the short-lived delegated JWT on `X-TuGantry-Delegated-Token`.

## 5. Worker HTTP Contract (`POST /v1/execute`)

Any language (Go, Python, Node.js, Rust, Java) works by exposing:

- `POST /v1/execute`
  - **Request Headers**:
    - `Authorization: Bearer <workerToken>`
    - `X-TuGantry-Actor-Username`, `X-TuGantry-Actor-Email`, `X-TuGantry-Actor-Subject`: trusted employee identity headers resolved on Backend (when known)
    - `X-TuGantry-Delegated-Token`: short-lived employee OIDC delegated JWT (if `delegation` configured)
    - `X-TuGantry-Plugin-Credentials`: JSON credential map (if `auth` configured)
    - `X-TuGantry-Upstream-Credential`: primary secret string (if applicable)
  - **Request JSON**: `{"principal": "<resource-key>", "argv": ["list"]}`
  - **Response JSON**: `{"exitCode": 0, "stdout": "...", "stderr": ""}`
- Optional `GET /v1/status`
  - **Response JSON**: `{"envConfigured": true}` (used by Integration status badge to check worker-side env fallback).

## 6. Deploying Brand, Skills & Workers via Kustomize Overlay (`examples/enterprise-extension/`)

For a complete runnable secondary-development blueprint (including custom brand copy/logo, isolated Node.js HTTP worker, instruction-only Skill with `references/`, optional thin Runtime overlay, VKE `--extension-dir`, and Jenkins CI pipeline), see **[examples/enterprise-extension/](../../examples/enterprise-extension/README.en.md)**.

Maintain your private extensions in a separate repository without patching upstream `deploy/k8s/*`:

1. Render a self-contained single-ConfigMap manifest from your `deploy/plugins.json` + local `skills/` directories using [`scripts/render-plugins-manifest.py`](../../scripts/render-plugins-manifest.py) (which preserves container-baked `/opt/...` `skillDir` paths while inlining local `SKILL.md` + `references/` under the 1 MiB ConfigMap limit):

```sh
python3 scripts/render-plugins-manifest.py \
  --src ../my-company-tugantry/deploy/plugins.json \
  --out ../my-company-tugantry/deploy/k8s/plugins.json
```

2. Layer branding, logos, plugins, secrets, and worker Deployments with Kustomize:

```yaml
# my-company-tugantry/deploy/k8s/kustomization.yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: tugantry
resources:
  - ../../../tugantry/deploy/k8s
  - workers.yaml
configMapGenerator:
  - name: tugantry-brand
    literals:
      - APP_BRAND_NAME=AcmeDock
      - APP_BRAND_EYEBROW=ACMEDOCK
      - APP_BRAND_LOGO=/custom/logo.svg
      - APP_ASSISTANT_LABEL=AcmeBot
    options:
      disableNameSuffixHash: true
  - name: tugantry-brand-assets
    files:
      - logo.svg=brand/logo.svg
    options:
      disableNameSuffixHash: true
  - name: tugantry-plugins
    files:
      - plugins.json
    options:
      disableNameSuffixHash: true
```

`deploy/k8s/backend.yaml` automatically mounts optional `ConfigMap/tugantry-plugins` at `/etc/tugantry/plugins`, and both `deploy/k8s/backend.yaml` and `deploy/k8s/frontend.yaml` optionally read `ConfigMap/tugantry-brand` (`envFrom`) plus `ConfigMap/tugantry-brand-assets` (`/app/public/custom`), enabling full corporate rebranding and Skill/Worker extensions with zero core code changes or image rebuilds.
