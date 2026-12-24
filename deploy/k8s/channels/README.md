# 可选协同通道编排（`deploy/k8s/channels/`）

**简体中文** | [English](README.en.md)

本目录提供独立隔离、经过安全加固的 Kubernetes 通道 Worker 清单，用于按需接入企业协同工具：

- `dingtalk-worker.yaml`（`:8806`，复用 `tugantry-backend` 镜像并以 `command: ["/dingtalk-worker"]` 启动）—— 钉钉 Stream 模式机器人桥接（支持单聊绑定、AI 卡片流式回复与群聊共享任务）。
- `wecom-worker.yaml`（`:8805`，`tugantry-wecom-worker` 镜像）—— 企业微信智能机器人（AIBot）WebSocket 长连接与受控 `wecom-cli` 执行 Worker（支持单聊绑定、流式回复、只读查询、人工确认外发与任务文件发本人）。

两个 Pod 均将上游机器人密钥严格隔离在独立通道 Worker 中（不进入 `tugantry-backend` 与员工 Runtime Pod），默认启用 `automountServiceAccountToken: false`、`runAsNonRoot: true`、`seccompProfile: RuntimeDefault`、`allowPrivilegeEscalation: false`、`readOnlyRootFilesystem: true`、`capabilities.drop: ["ALL"]`，并采用 `strategy.type: Recreate` 确保滚动更新时仅保持单条 Stream 长连接。

## 使用步骤

1. 在仓库外复制 `secret.example.yaml`，填入真实机器人凭据及 32 位以上随机 `worker-token` 后应用：

```bash
kubectl -n tugantry apply -f secret.yaml
```

2. 在你的 Kustomize overlay 中组合 `deploy/k8s/` 与 `deploy/k8s/channels/`：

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

如仅需启用单一通道，可仅引用 `dingtalk-worker.yaml` + `backend-dingtalk-patch.yaml`，或仅引用 `wecom-worker.yaml` + `backend-wecom-patch.yaml`。

完整接入说明请参考 [docs/channels.md](../../../docs/channels.md)（[English](../../../docs/en/channels.md)）。
