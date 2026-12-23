# Optional Secret-Free Runtime Coordinator RBAC + HashiCorp Vault Integration

[简体中文](README.md) | **English**

By default (`deploy/k8s/rbac.yaml`), `tugantry-runtime-coordinator` maintains per-user Kubernetes Secrets (`get`/`create`/`update`/`patch`/`delete` — never `list`/`watch`) for derived runtime bridge tokens and optional user integration tokens (LiteLLM virtual keys, DingTalk, Codex OAuth).

When running in **zero-key model proxy mode** alongside an external secret manager such as HashiCorp Vault:

1. Enable Backend model proxying and pre-provisioned Bridge Secret mode on `tugantry-backend`:
   ```env
   RUNTIME_MODEL_PROXY_ENABLED=true
   RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true
   BRIDGE_SECRET_NAME=tugantry-backend-secrets
   ```
   In this mode:
   - `tugantry-backend` keeps all LLM/LiteLLM API keys strictly in Backend memory.
   - Runtime Coordinator skips creating or updating per-user `*-model` Secrets.
   - Every runtime Pod receives `BRIDGE_TOKEN` directly from the pre-provisioned `tugantry-backend-secrets` Secret (`bridge-runtime-token` key), and optional per-user tool Secret refs are marked `optional: true`.

2. Sync `tugantry-backend-secrets` from Vault using `vault-static-secret.example.yaml` and `tugantry-read.hcl`:
   ```bash
   vault policy write tugantry-read deploy/k8s/integrations/vault/tugantry-read.hcl
   ```
   Update `spec.vaultAuthRef` and `spec.path` in `vault-static-secret.example.yaml` before applying.

3. With `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true` (and no per-user DWS/Codex/integration Secret mutations required), you may remove the `secrets` rule from the `tugantry-runtime-coordinator` `Role` in your cluster overlay so the Backend Pod has **zero Kubernetes `Secrets` API permissions**.
