# 企业私有化与个性化扩展完整示例（`AcmeDock`）

**简体中文** | [English](README.en.md)

本目录提供了一套**完整可运行的企业级二次开发模板**，演示如何在**不修改 TuGantry 核心源码、也不重编核心前后端与 Runtime 镜像**的前提下，完成公司专属品牌、自定义 Logo、企业私有 Skill、Web 端授权配置表单、跨轮次确认门禁、独立隔离 ToolWorker、可选薄层 Runtime 叠加及 Compose / Kubernetes / VKE / Jenkins CI 部署。

你可以直接在当前仓库运行体验，也可以将该目录整体复制到独立的私有扩展仓（如 `../my-company-tugantry/`）与开源 `tugantry` 主仓并行维护，实现主仓平滑升级与企业定制完全解耦。

## 扩展架构分层总览

| 定制维度 | 通用扩展机制 | 本示例对应实现 | 是否需要改动核心代码 |
| :--- | :--- | :--- | :--- |
| **品牌名称、文案与 Logo** | `APP_BRAND_*` + `/custom/*` 只读挂载（`ConfigMap/tugantry-brand`、`tugantry-brand-assets`） | `AcmeDock`（`ACMEDOCK`）、`AcmeBot`、[logo.svg](deploy/k8s/brand/logo.svg) | 否 |
| **受控 CLI + 授权表单 + 确认门禁** | `TUGANTRY_PLUGINS` + `auth` + `confirmSubcommands` + Worker `POST /v1/execute` | [`acme-ticket`](skills/acme-ticket/SKILL.md) + [`acme-ticket-worker`](workers/acme-ticket-worker/server.mjs) | 否（仅构建自有 Worker） |
| **纯指导型 Skill 与参考文档包** | `"kind": "skill"` + `references/*.md` | [`acme-release-checklist`](skills/acme-release-checklist/SKILL.md) | 否 |
| **OIDC 员工身份委派透传** | `"delegation"`（RFC 8693 `X-TuGantry-Delegated-Token`） | [`plugins.delegation-and-overlay.example.json`](deploy/plugins.delegation-and-overlay.example.json) | 否 |
| **重资产脚本或预编译 CLI** | 基于 `ghcr.io/tugantry/tugantry-runtime-pi:latest` 的薄层叠加镜像 | [`runtime-overlay/Dockerfile`](runtime-overlay/Dockerfile) | 仅叠加层镜像 |
| **K8s / 云厂商 VKE / CI** | Kustomize Overlay、VKE `--extension-dir`、Jenkinsfile | [`deploy/`](deploy/) | 否 |

## 目录结构

- [`deploy/plugins.json`](deploy/plugins.json) — 声明式插件总清单源文件（保留相对路径 `skillDir`，用于渲染生成 `deploy/k8s/plugins.json`）。
- [`deploy/k8s/`](deploy/k8s/) — Kubernetes Kustomize Overlay（`kustomization.yaml`、`workers.yaml`、`secret.example.yaml`、`brand/logo.svg` 与渲染生成的 [`plugins.json`](deploy/k8s/plugins.json)）。
- [`deploy/vke/terraform.tfvars.example`](deploy/vke/terraform.tfvars.example) — 火山引擎 VKE 传入 `app_brand_name`、`extension_dir` 与扩展 CR 仓库的参数示例。
- [`deploy/jenkins/Jenkinsfile`](deploy/jenkins/Jenkinsfile) — 构建独立 Worker 镜像并发布 Kustomize Overlay 的通用 Jenkins 流水线模板。
- [`skills/`](skills/) — 自定义 Skill 文档（含 YAML frontmatter 校验与 `references/` 目录）。
- [`workers/acme-ticket-worker/`](workers/acme-ticket-worker/) — 遵循 TuGantry Worker HTTP 契约的最小隔离 Node.js 服务、单元测试与非 root `Dockerfile`。
- [`runtime-overlay/`](runtime-overlay/) — 可选薄层 Runtime 叠加示例（打包 `/opt/acme/scripts/`）。

## 快速上手

### 1. 运行扩展测试与清单校验

```bash
make -C examples/enterprise-extension test kustomize-check
```

### 2. 通过 Kustomize 部署到 Kubernetes

```bash
# 每次修改 deploy/plugins.json 或 skills/ 后重新渲染 K8s 单 ConfigMap 清单：
make -C examples/enterprise-extension render

# 先创建扩展密钥（复制 secret.example.yaml 为 secret.local.yaml 并替换真实随机密钥）：
kubectl -n tugantry apply -f examples/enterprise-extension/deploy/k8s/secret.local.yaml

# 部署 TuGantry 核心 + AcmeDock 品牌 + 自定义插件与 acme-ticket-worker：
kubectl apply -k examples/enterprise-extension/deploy/k8s
```

### 3. 叠加到火山引擎 VKE 一键编排

在 [`deploy/volcengine/vke/`](../../deploy/volcengine/vke/) 中可通过 `--extension-dir` 或 `terraform.tfvars` 直接接入本示例（参见 [`deploy/vke/terraform.tfvars.example`](deploy/vke/terraform.tfvars.example)）：

```bash
cd deploy/volcengine/vke
./deploy.sh --apply --extension-dir ../../examples/enterprise-extension/deploy/k8s
```

## 独立成企业私有仓库

若要将企业内部集成代码、私有 Skill 与运维脚本与开源 `tugantry` 完全分仓维护：

1. 将本目录复制到同级私有仓库（例如 `../my-company-tugantry/`）。
2. 复制 [`../../scripts/render-plugins-manifest.py`](../../scripts/render-plugins-manifest.py) 到私有仓库的 `scripts/`（或直接引用 `../tugantry/scripts/render-plugins-manifest.py`）。
3. 将 [`deploy/k8s/kustomization.yaml`](deploy/k8s/kustomization.yaml) 中的基础资源路径从 `../../../../deploy/k8s` 改为 `../../../tugantry/deploy/k8s`（或固定版本的远程 Kustomize Git 地址）。
4. 此后上游 `tugantry` 主仓可随时升级标签，公司定制能力零冲突独立演进。
