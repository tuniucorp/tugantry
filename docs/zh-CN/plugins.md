# 使用自定义 Skill 与 Worker 插件扩展 TuGantry（解耦架构）

[English](../plugins.md) | **简体中文**

TuGantry 支持**零代码声明式插件**，帮助开源用户与企业团队（例如单独维护的企业私有扩展仓库）在不修改 TuGantry 核心源码、也不重新构建核心 Runtime 镜像的前提下，接入自定义 Skill、`SKILL.md`、CLI 命令、前端「授权配置」表单、跨轮次确认门禁及隔离 HTTP ToolWorker。

## 1. 双仓库松耦合架构

你可以将 `tugantry`（开源主仓）与 `tugantry-extensions`（企业定制仓 / 本地私有插件仓）完全分离，仅通过标准运行时契约对接：

1. **插件清单只留在 Backend（`TUGANTRY_PLUGINS_FILE` / `TUGANTRY_PLUGINS_JSON` / `/etc/tugantry/plugins/plugins.json`）**：
   上游 Worker 地址（`workerUrl`）、Worker 鉴权密钥环境变量（`workerTokenEnv`）以及用户凭证定义（`auth`）**仅在 Backend 加载与校验**（`backend/internal/plugins`）。员工 Pod 永远拿不到 Worker 地址和明文密钥。
2. **零镜像构建下发 `SKILL.md`（`skillMarkdown` / `skillDir`）**：
   只需在清单里提供 `skillMarkdown`，或在 Backend 可读的 `skillDir` 下放置 `SKILL.md`（相对路径会按 `TUGANTRY_PLUGINS_FILE` 所在目录解析），Backend 会自动将其注入无密运行时清单。**Pi** 与 **Codex** 双引擎启动/运行时会自动物化并加载对应 `SKILL.md`，切换/禁用插件即时生效。
3. **Runtime 受控 CLI 代理与双引擎对齐（Kubernetes + 本地混合开发）**：
   `runtime/plugin-cli-proxy.mjs` 会在 `PATH` 自动创建对应 CLI shim，通过回环代理 `127.0.0.1:8787/internal/v1/tool-proxy/plugin/<id>` 转发给 Backend `POST /internal/v1/plugins/{pluginID}/execute`。
   - **Kubernetes**：Backend 创建员工 Pod 时注入清单与每用户 Token 密钥，并在 `deploy/k8s/backend.yaml` 预留了可选 ConfigMap `tugantry-plugins`（挂载到 `/etc/tugantry/plugins`）。
   - **本地混合开发（`bridge` 模式）**：Backend 启动并处理 `Skills` / 对话轮次时，通过 `TUGANTRY_INTERNAL_BACKEND_URL` 与 `POST /v1/plugins` 自动将清单、后端地址及按用户隔离的 HMAC Token 同步到本地 `runtime` 容器。

## 2. 完整插件清单格式

创建 `plugins.json`（K8s 中挂载到 `/etc/tugantry/plugins/plugins.json`，或设置 `TUGANTRY_PLUGINS_FILE`）：

```json
[
  {
    "id": "jira-sync",
    "name": "Jira 工单助手",
    "cli": "jira",
    "version": "1.2.0",
    "description": "查询并创建内部 Jira 工单。",
    "availability": "所有已支持模型",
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
      "actionLabel": "创建 Jira 工单",
      "summaryTitle": "确认创建 Jira 工单？"
    },
    "auth": {
      "displayName": "Jira 工作区",
      "eyebrow": "INTERNAL EXTENSION",
      "summary": "配置内部 Jira 访问 Token，支持管理员系统默认与个人覆盖。",
      "securityNote": "凭据使用 AES-256-GCM 加密存储在 Backend 数据库，仅透传给隔离 jira-worker，不进入 Runtime。",
      "credentialEnv": "JIRA_DEFAULT_TOKEN",
      "fields": [
        { "key": "apiToken", "label": "API Token", "type": "password", "required": true },
        { "key": "site", "label": "Jira 域名", "type": "text", "required": false, "placeholder": "jira.example.com" }
      ]
    },
    "skillDir": "./skills/jira-sync"
  }
]
```

并在 Backend 环境变量中配置 Worker 共享密钥（至少 32 个字符）：

```sh
JIRA_WORKER_TOKEN="replace-with-at-least-32-chars-random-secret"
JIRA_DEFAULT_TOKEN="optional-platform-env-fallback-token"
```

## 3. 声明式前端「授权配置」（`auth`）

配置 `auth` 后无需改任何前端或数据库代码：
- Backend 自动开放 `GET/PUT/DELETE /api/v1/settings/integrations/plugin:<id>`，并在 Web 端 **Skills -> 授权配置** 动态渲染表单与状态角标。
- 支持**系统默认凭证**（管理员配置，全员共享）与**个人专属凭证**（个人优先覆盖），AES-256-GCM 加密存入 `integration_credentials` 表，或回退到 `credentialEnv`。
- 未完成授权前，插件执行会安全拒绝（`403 plugin_not_authorized`）。
- 授权生效后，Backend 仅在服务端请求隔离 Worker 时通过以下请求头传入解密凭据：
  - `X-TuGantry-Plugin-Credentials`：JSON 对象，例如 `{"apiToken":"...","site":"..."}`
  - `X-TuGantry-Upstream-Credential`：单字段或主密钥快捷字符串（如 `apiKey`/`token`/`accessSecret`/`secretKey`/`apiToken`）

## 4. 跨轮次确认门禁（`requiresConfirmation` / `confirmSubcommands`）

启用 `requiresConfirmation: true`（或通过 `confirmSubcommands` 指定需要确认的写入子命令）后：
1. 在第 N 轮调用受保护命令不会触发 Worker，Backend 会把请求参数、凭证指纹版本绑定到当前 `(principal, taskId, runId)` 写入 `integration_operations`，向 Agent 返回 `{"pendingConfirmation": true, "confirmationKey": "...", "command": "tugantry-confirm confirm --confirmation-key ..."}`。
2. 同一轮内尝试自动确认会被拒绝（`409 confirmation_requires_later_turn`）。
3. 必须等待用户在第 N+1 轮明确同意后，由 Agent 执行 `tugantry-confirm confirm --confirmation-key <key>`，Backend 才会原子认领并调用 Worker 执行一次（且不可重放）。

- **无 Worker 纯 Skill 插件（`"kind": "skill"`）**：无需配置 `workerUrl` 与 `workerTokenEnv`，可用于声明纯指导型 Skill 或多文件指南包（`skillFiles`，例如 `references/*.md`、`agents/*.yaml`），Runtime 不会生成多余的 CLI shim。
- **OIDC 身份委派透传（`"delegation"`）**：声明 `{ "audience": "...", "scope": "...", "requiredClientRole": "...", "requireNumericUid": true }` 后，Backend 会以员工登录态通过 RFC 8693 兑换目标受众短期 Token，并在服务端转发给隔离 Worker（`X-TuGantry-Delegated-Token`）。

## 5. Worker HTTP 协议

任意语言（Go / Python / Node.js / Rust / Java）只需提供 HTTP 接口即可接入：

- **`POST /v1/execute`（必填）**
  - 请求头：`Authorization: Bearer <workerToken>`，服务端信任身份头 `X-TuGantry-Actor-Username` / `X-TuGantry-Actor-Email` / `X-TuGantry-Actor-Subject`；如有 `delegation` 附带 `X-TuGantry-Delegated-Token`；如有 `auth` 附带 `X-TuGantry-Plugin-Credentials` / `X-TuGantry-Upstream-Credential`
  - 请求体 JSON：`{"principal": "<employee-resource-key>", "argv": ["list"]}`
  - 响应体 JSON：`{"exitCode": 0, "stdout": "...", "stderr": ""}`
- **`GET /v1/status`（可选）**
  - 响应体 JSON：`{"envConfigured": true}`（用于在前端识别 Worker 是否已有默认环境变量兜底）

## 6. 通过 Kustomize Overlay 部署企业品牌、Skill 与 Worker（完整示例见 `examples/enterprise-extension/`）

如需参考可直接运行的企业二次开发全栈模板（包含自定义品牌名与矢量 Logo、隔离 Node.js HTTP ToolWorker、带 `references/` 的纯指导型 Skill、可选薄层 Runtime 镜像、火山云 VKE `--extension-dir` 以及 Jenkins CI 模板），请查看 **[examples/enterprise-extension/](../../examples/enterprise-extension/README.zh-CN.md)**。

推荐在独立的企业私有扩展仓库中通过叠加方式维护，无需修改开源主仓 `deploy/k8s/*`：

1. 使用 [`scripts/render-plugins-manifest.py`](../../scripts/render-plugins-manifest.py) 将 `deploy/plugins.json` 与本地 `skills/` 目录打包为单个符合 ConfigMap 1 MiB 上限的 `deploy/k8s/plugins.json`（保留容器内置 `/opt/...` `skillDir` 路径，其余内联为 `skillMarkdown` + `skillFiles`）：

```sh
python3 scripts/render-plugins-manifest.py \
  --src ../my-company-tugantry/deploy/plugins.json \
  --out ../my-company-tugantry/deploy/k8s/plugins.json
```

2. 通过 `kustomization.yaml` 叠加品牌、Logo、插件清单与私有 Worker：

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

`deploy/k8s/backend.yaml` 已内置挂载可选 `ConfigMap/tugantry-plugins` 至 `/etc/tugantry/plugins`，`backend.yaml` 与 `frontend.yaml` 也已预留可选 `ConfigMap/tugantry-brand`（`envFrom`）与 `ConfigMap/tugantry-brand-assets`（挂载至 `/app/public/custom`），无需重构前后端或核心 Runtime 镜像即可实现完整的公司私有化与个性化部署。
