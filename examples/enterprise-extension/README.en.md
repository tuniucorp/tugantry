# Enterprise & Private Customization Example (`AcmeDock`)

[简体中文](README.md) | **English**

This directory is a complete, runnable blueprint showing how to build a **private, company-specific deployment** (custom brand name/logo, internal Skills, Web UI credential forms, cross-turn confirmation gates, isolated HTTP ToolWorkers, optional thin Runtime overlays, and CI/CD pipelines) **without modifying upstream TuGantry source code**.

You can run it directly from this repository for evaluation, or copy this directory out as a standalone private repository alongside `tugantry/` so upstream upgrades never conflict with your company extensions.

## Architecture Overview

| Customization Layer | Extension Mechanism | Included Example | Requires Core Code/Rebuild? |
| :--- | :--- | :--- | :--- |
| **Brand Name, Copy & Logo** | `APP_BRAND_*` + `/custom/*` mount (`ConfigMap/tugantry-brand`, `tugantry-brand-assets`) | `AcmeDock` (`ACMEDOCK`), `AcmeBot`, [logo.svg](deploy/k8s/brand/logo.svg) | No |
| **Worker-Backed CLI Skill + UI Auth + Confirm Gate** | `TUGANTRY_PLUGINS` + `auth` + `confirmSubcommands` + `POST /v1/execute` | [`acme-ticket`](skills/acme-ticket/SKILL.md) + [`acme-ticket-worker`](workers/acme-ticket-worker/server.mjs) | No (build only your worker) |
| **Pure Instruction / Reference Skill** | `"kind": "skill"` + `references/*.md` | [`acme-release-checklist`](skills/acme-release-checklist/SKILL.md) | No |
| **OIDC Token Delegation** | `"delegation"` (RFC 8693 `X-TuGantry-Delegated-Token`) | [`plugins.delegation-and-overlay.example.json`](deploy/plugins.delegation-and-overlay.example.json) | No |
| **Heavy Scripts / Prebuilt CLIs** | Thin derived Runtime image (`FROM ghcr.io/tugantry/tugantry-runtime-pi:latest`) | [`runtime-overlay/Dockerfile`](runtime-overlay/Dockerfile) | Only thin overlay image |
| **K8s / Cloud VKE / CI** | Kustomize overlay, VKE `--extension-dir`, Jenkinsfile | [`deploy/`](deploy/) | No |

## Directory Structure

- [`deploy/plugins.json`](deploy/plugins.json) — Canonical declarative plugin manifest source (`skillDir` paths stay relative; rendered into `deploy/k8s/plugins.json`).
- [`deploy/k8s/`](deploy/k8s/) — Kubernetes Kustomize overlay (`kustomization.yaml`, `workers.yaml`, `secret.example.yaml`, `brand/logo.svg`, and rendered [`plugins.json`](deploy/k8s/plugins.json)).
- [`deploy/vke/terraform.tfvars.example`](deploy/vke/terraform.tfvars.example) — Volcengine VKE example wiring `app_brand_name`, `extension_dir`, and extra CR worker repos.
- [`deploy/jenkins/Jenkinsfile`](deploy/jenkins/Jenkinsfile) — Generic CI/CD pipeline building isolated extension workers and applying Kustomize overlays.
- [`skills/`](skills/) — Custom Skill definitions (`SKILL.md` + `references/`).
- [`workers/acme-ticket-worker/`](workers/acme-ticket-worker/) — Minimal hardened Node.js ToolWorker with unit tests (`worker.test.mjs`) and non-root `Dockerfile`.
- [`runtime-overlay/`](runtime-overlay/) — Optional thin Runtime overlay for custom Python/CLI tooling under `/opt/acme/`.

## Quick Start

### 1. Run Automated Extension Checks & Worker Tests

```bash
make -C examples/enterprise-extension test kustomize-check
```

### 2. Deploy to Kubernetes with Kustomize

```bash
# Re-render deploy/k8s/plugins.json whenever deploy/plugins.json or skills/ change:
make -C examples/enterprise-extension render

# Create extension Secrets first (copy secret.example.yaml -> secret.local.yaml and replace tokens):
kubectl -n tugantry apply -f examples/enterprise-extension/deploy/k8s/secret.local.yaml

# Apply TuGantry core + AcmeDock brand + custom plugins + acme-ticket-worker:
kubectl apply -k examples/enterprise-extension/deploy/k8s
```

### 3. Layer onto Volcengine VKE Provisioning

In [`deploy/volcengine/vke/`](../../deploy/volcengine/vke/README.en.md), pass `--extension-dir` or set `extension_dir` in `terraform.tfvars` (see [`deploy/vke/terraform.tfvars.example`](deploy/vke/terraform.tfvars.example)):

```bash
cd deploy/volcengine/vke
./deploy.sh --apply --extension-dir ../../examples/enterprise-extension/deploy/k8s
```

## Extracting into a Separate Private Repository

To keep internal workers, corporate skills, and secrets completely outside upstream `tugantry`:

1. Copy this directory into a sibling repository (for example `../my-company-tugantry/`).
2. Copy [`../../scripts/render-plugins-manifest.py`](../../scripts/render-plugins-manifest.py) into `scripts/render-plugins-manifest.py` (or invoke `../tugantry/scripts/render-plugins-manifest.py`).
3. Update the upstream base resource path in [`deploy/k8s/kustomization.yaml`](deploy/k8s/kustomization.yaml) from `../../../../deploy/k8s` to `../../../tugantry/deploy/k8s` (or a versioned remote Kustomize URL).
4. Upgrade upstream `tugantry` freely via Git / container tags while maintaining your private workers and brand independently.
