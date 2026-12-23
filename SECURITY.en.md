# Security Policy

[简体中文](SECURITY.md) | **English**

## Reporting a Vulnerability

**Please do not report security vulnerabilities through public GitHub issues.**

If you discover a security issue in TuGantry—such as authentication bypass, secret leakage into agent runtime Pods, SSRF bypass in `backend/internal/netguard/`, privilege escalation in `deploy/k8s/`, or cross-tenant workspace access—please report it privately to the maintainers (**Tuniu Corporation**) through the repository's Private Vulnerability Reporting / Security Advisory channel (or direct maintainer contact) with:

- A clear description of the vulnerability and affected component(s)
- Minimal reproduction steps or proof-of-concept configuration
- Potential impact assessment

We will acknowledge receipt, investigate, and coordinate disclosure once a fix is verified and released.

## Security Boundaries & Hardening Expectations

TuGantry relies on the following baseline invariants (enforced automatically by `scripts/lint-agent-invariants.py` and `scripts/verify-vat-rbac.sh`):

- **No secrets inside Agent Runtime Pods**: Third-party tokens, S3/TOS keys, OIDC secrets, and DB credentials stay in the control-plane Backend or isolated ToolWorkers. Enabling `RUNTIME_MODEL_PROXY_ENABLED=true` keeps LLM/LiteLLM API keys strictly in Backend memory as well, while `RUNTIME_PREPROVISIONED_BRIDGE_SECRET=true` eliminates Coordinator per-user `Secrets` RBAC when paired with a pre-provisioned Secret (see `deploy/k8s/integrations/vault/`).
- **Internal `:8080` API boundary**: All `/internal/v1/*` Backend routes (including `/internal/v1/model-proxy/` and integration callbacks) stay cluster-internal on `:8080` behind NetworkPolicies and are never routed by public Ingress/APISIX rules.
- **No privileged containers or Docker socket mounts** in Kubernetes manifests (`allowPrivilegeEscalation: false`, non-root users, and dropped capabilities).
- **Namespaced RBAC without wildcards** (`ClusterRole`, `ClusterRoleBinding`, and `list`/`watch` on `secrets` are prohibited).
- **Tenant isolation boundary**: Kubernetes deployments (`deploy/k8s/`) enforce per-user runtime StatefulSets, workspaces, and credentials; local hybrid dev overlays (`docker-compose.pi.yml` / `docker-compose.share.yml`) run shared runtime containers bound to `127.0.0.1` strictly for source development.
