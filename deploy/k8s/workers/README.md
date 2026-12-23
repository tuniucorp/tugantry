# 可选 Sidecar Workers 叠加清单（`deploy/k8s/workers/`）

**简体中文** | [English](README.en.md)

本目录存放重依赖及有状态 TuGantry Sidecar Workers 的可选 Kubernetes 清单，与最小核心基座清单（`deploy/k8s/`）保持解耦：

- 通用工具引擎（无需公网）：
  - `markitdown-worker.yaml`（`:8794`）
  - `chart-worker.yaml`（`:8802`）
  - `media-worker.yaml`（`:8793`）
- 外部 API / 媒体流水线：
  - `ocr-adapter.yaml`（`:8792`）
  - `qichacha-worker.yaml`（`:8805`）
  - `gcx-worker.yaml`（`:8797`）
  - `video-index-worker.yaml`（`:8799`）
  - `xiaohongshu-worker.yaml`（`:8795`，个人扫码/短信登录）

所有 Worker Pod 均强制配置 `automountServiceAccountToken: false`、`runAsNonRoot: true`、UID/GID `10001`、`seccompProfile: RuntimeDefault`、`allowPrivilegeEscalation: false`、`readOnlyRootFilesystem: true`、`capabilities.drop: ["ALL"]`，以及仅限临时 `/tmp` 挂载的 `emptyDir` 空间。

## 使用方式

### 配合 OpenTofu 编排（`deploy/volcengine/vke/` 或 `deploy/tencentcloud/tke/`）

在 `terraform.tfvars` 中设置 `enable_workers = true`（如启用视频库与 ASR 能力，可一并开启 `enable_video_library = true` 并提供 `volc_asr_api_key`）。

### 独立 Kustomize 叠加

在你的 Overlay `kustomization.yaml` 中同时引入 `deploy/k8s/` 与 `deploy/k8s/workers/`：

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
