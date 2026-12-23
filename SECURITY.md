# 安全政策（Security Policy）

**简体中文** | [English](SECURITY.en.md)

## 漏洞反馈

**请勿通过公开的 GitHub Issue 披露安全漏洞。**

如果你在 TuGantry 中发现任何安全问题——例如认证绕过、凭证泄露进 Agent Runtime Pod、`backend/internal/netguard/` SSRF 防护绕过、`deploy/k8s/` 权限提升风险或跨租户工作区越权访问——请通过仓库的 Private Vulnerability Reporting / Security Advisory 通道（或直接联系维护者 **Tuniu Corporation**）私下报告，并附上：

- 漏洞及受影响组件的清晰说明
- 最小可复现步骤或 PoC 配置
- 潜在安全影响评估

我们在收到反馈后会及时确认、排查验证并在修复发布后协同披露。

## 安全边界与加固基线

TuGantry 依赖以下基线不变量（由 `scripts/lint-agent-invariants.py` 与 `scripts/verify-vat-rbac.sh` 自动门禁校验）：

- **凭证不进 Agent Runtime Pod**：三方服务 Token、S3/TOS 密钥、OIDC 密钥与数据库凭据全部留在控制面 Backend 或隔离 ToolWorker 中。开启 `RUNTIME_MODEL_PROXY_ENABLED=true` 可让大模型 / LiteLLM API Key 也仅驻留在 Backend 内存中；配合 `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true` 与预置 Secret（参见 `deploy/k8s/integrations/vault/`）可进一步消除 Coordinator 按用户操作 `Secrets` 的 RBAC 权限。
- **内部 `:8080` API 边界**：全部 `/internal/v1/*` Backend 内部路由（含 `/internal/v1/model-proxy/` 与集成回调）均仅在集群内部 `:8080` 端口及 NetworkPolicy 内暴露，永不由公网 Ingress / APISIX 规则对外代理。
- **禁止特权容器与挂载 Docker Socket**：Kubernetes 清单强制要求 `allowPrivilegeEscalation: false`、非 root 用户运行并丢弃全部 Linux Capabilities。
- **严格限制在命名空间内的最小权限 RBAC**：禁止使用 `ClusterRole`、`ClusterRoleBinding` 以及对 `secrets` 的 `list`/`watch` 权限。
- **租户隔离边界**：Kubernetes 部署（`deploy/k8s/`）对每位用户强制分配独立 StatefulSet、工作区 PVC 与凭据；`docker-compose.pi.yml` / `docker-compose.share.yml` 仅作为绑定于 `127.0.0.1` 的本地源码混合开发工具，不用于生产。
