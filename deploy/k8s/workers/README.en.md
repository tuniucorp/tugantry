# Optional Sidecar Workers Overlay (`deploy/k8s/workers/`)

[简体中文](README.md) | **English**

This directory contains optional Kubernetes manifests for heavy-dependency and stateful TuGantry sidecar workers, kept separate from the minimal base manifests (`deploy/k8s/`):

- Utility engines (no external network required):
  - `markitdown-worker.yaml` (`:8794`)
  - `chart-worker.yaml` (`:8802`)
  - `media-worker.yaml` (`:8793`)
- API-backed / media pipelines:
  - `ocr-adapter.yaml` (`:8792`)
  - `qichacha-worker.yaml` (`:8805`)
  - `gcx-worker.yaml` (`:8797`)
  - `video-index-worker.yaml` (`:8799`)
  - `xiaohongshu-worker.yaml` (`:8795`, personal QR/SMS account login)

All worker Pods enforce `automountServiceAccountToken: false`, `runAsNonRoot: true`, UID/GID `10001`, `seccompProfile: RuntimeDefault`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: ["ALL"]`, and ephemeral `/tmp` `emptyDir` scratch volumes.

## Usage

### With OpenTofu (`deploy/volcengine/vke/` or `deploy/tencentcloud/tke/`)

Set `enable_workers = true` in `terraform.tfvars` (and optionally `enable_video_library = true` and `volc_asr_api_key`).

### Standalone Kustomize

Combine `deploy/k8s/` and `deploy/k8s/workers/` in your overlay `kustomization.yaml`:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: tugantry
resources:
  - ../base
  - ../base/workers
patches:
  - path: ../base/workers/backend-env-patch.yaml
```
