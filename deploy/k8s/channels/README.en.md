# Optional Chat Channels Overlay (`deploy/k8s/channels/`)

[简体中文](README.md) | **English**

This directory provides isolated, hardened Kubernetes manifests for optional enterprise chat channel integrations:

- `dingtalk-worker.yaml` (`:8806`, reuses `tugantry-backend` image with `command: ["/dingtalk-worker"]`) — DingTalk Stream Mode robot bridge (single-chat pairing, streaming AI Card replies, and shared group tasks).
- `wecom-worker.yaml` (`:8805`, `tugantry-wecom-worker` image) — WeCom AIBot WebSocket stream + controlled `wecom-cli` execution worker (single-chat pairing, streaming replies, read-only queries, human-confirmed messages, and send-self files).

Both Pods keep upstream bot secrets completely isolated from `tugantry-backend` and employee Runtime Pods, enforce `automountServiceAccountToken: false`, `runAsNonRoot: true`, `seccompProfile: RuntimeDefault`, `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true`, `capabilities.drop: ["ALL"]`, and `strategy.type: Recreate` so only one Stream client holds the upstream connection during rollouts.

## Usage

1. Copy `secret.example.yaml` outside Git, populate real credentials + 32-char random worker tokens, and apply:

```bash
kubectl -n tugantry apply -f secret.yaml
```

2. Combine `deploy/k8s/` and `deploy/k8s/channels/` in your Kustomize overlay:

```yaml
apiVersion: kustomize.config.k8s.io/v1beta1
kind: Kustomization
namespace: tugantry
resources:
  - ../base
  - ../base/channels
patches:
  - path: ../base/channels/backend-env-patch.yaml
```

To enable **only one** channel, reference only `dingtalk-worker.yaml` + `backend-dingtalk-patch.yaml`, or only `wecom-worker.yaml` + `backend-wecom-patch.yaml`.

See [docs/en/channels.md](../../../docs/en/channels.md) ([简体中文](../../../docs/channels.md)) for full setup and verification instructions.
