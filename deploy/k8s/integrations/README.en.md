# Optional Kubernetes Integrations

[简体中文](README.md) | **English**

Optional configuration templates under `deploy/k8s/integrations/` are disabled by default and do not alter base `deploy/k8s/` manifests unless explicitly applied:

- [harbor/](harbor/build-and-push.sh): Parameterized Harbor / OCI registry build-and-push script (`build-and-push.sh`) printing immutable `@sha256` digests for `tugantry-backend`, `tugantry-frontend`, and `tugantry-pi-runtime`.
- [object-storage/](object-storage/env.example): Generic S3 / Aliyun OSS / Volcengine TOS / MinIO environment configuration for durable `task_artifacts` and video library storage (`OBJECT_STORAGE_*`).
- [vault/](vault/README.en.md): HashiCorp Vault KV v2 policy (`tugantry-read.hcl`) and `VaultStaticSecret` template (`vault-static-secret.example.yaml`) supporting optional zero-`Secrets`-RBAC operation (`RUNTIME_MODEL_PROXY_ENABLED=true` + `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true`).
