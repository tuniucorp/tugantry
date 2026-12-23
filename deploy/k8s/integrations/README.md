# 可选 Kubernetes 集成模板

**简体中文** | [English](README.en.md)

`deploy/k8s/integrations/` 下的可选配置模板默认处于关闭状态，除非显式应用，否则不会改变基础 `deploy/k8s/` 清单行为：

- [harbor/](harbor/build-and-push.sh)：参数化的 Harbor / OCI 镜像构建推送脚本（`build-and-push.sh`），输出 `tugantry-backend`、`tugantry-frontend` 与 `tugantry-pi-runtime` 的不可变 `@sha256` 摘要。
- [object-storage/](object-storage/env.example)：通用 S3 / 阿里云 OSS / 火山引擎 TOS / MinIO 对象存储环境变量模板，用于持久化存储 `task_artifacts` 与视频库资产（`OBJECT_STORAGE_*`）。
- [vault/](vault/README.md)：HashiCorp Vault KV v2 策略（`tugantry-read.hcl`）与 `VaultStaticSecret` 模板（`vault-static-secret.example.yaml`），支持可选的零 `Secrets` RBAC 运行模式（`RUNTIME_MODEL_PROXY_ENABLED=true` + `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true`）。
