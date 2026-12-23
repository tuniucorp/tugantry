# 可选零 Secrets RBAC 模式与 HashiCorp Vault 集成

**简体中文** | [English](README.en.md)

在默认清单（`deploy/k8s/rbac.yaml`）中，`tugantry-runtime-coordinator` 仅以最小权限管理按用户隔离的 Kubernetes Secrets（允许 `get`/`create`/`update`/`patch`/`delete`，严禁 `list`/`watch`），用于下发派生的运行时桥接 Token 以及可选用户集成凭据（LiteLLM 虚拟 Key、钉钉、Codex OAuth）。

当需要配合外部密钥管理系统（如 HashiCorp Vault）启用**零密钥模型代理模式**时：

1. 在 `tugantry-backend` 开启后端模型代理与预置 Bridge Secret 模式：
   ```env
   RUNTIME_MODEL_PROXY_ENABLED=true
   RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true
   BRIDGE_SECRET_NAME=tugantry-backend-secrets
   ```
   在此模式下：
   - `tugantry-backend` 将所有大模型 / LiteLLM API Key 严格保留在控制面进程内存中。
   - Runtime Coordinator 不再创建或更新按用户划分的 `*-model` Secret。
   - 每个 Runtime Pod 直接从预置的 `tugantry-backend-secrets` Secret（`bridge-runtime-token` 键）获取 `BRIDGE_TOKEN`，其余可选工具 Secret 引用均标记为 `optional: true`。

2. 使用 `vault-static-secret.example.yaml` 与 `tugantry-read.hcl` 从 Vault 同步 `tugantry-backend-secrets`：
   ```bash
   vault policy write tugantry-read deploy/k8s/integrations/vault/tugantry-read.hcl
   ```
   应用前请先替换 `vault-static-secret.example.yaml` 中的 `spec.vaultAuthRef` 与 `spec.path`。

3. 启用 `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true`（且无需为按用户工具变更 Secret）后，你可以在集群 Kustomize Overlay 中移除 `tugantry-runtime-coordinator` `Role` 下的 `secrets` 规则，从而让 Backend Pod 实现**零 Kubernetes `Secrets` API 访问权限**。
