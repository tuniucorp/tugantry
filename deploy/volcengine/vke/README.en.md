# Volcengine VKE Standard Production Deployment

[简体中文](README.md) | **English**

This template provisions a **production-grade Volcengine Kubernetes Engine (VKE)** environment for **TuGantry** (`RUNTIME_MODE=kubernetes`) using **OpenTofu / Terraform** (`volcengine/volcengine`) and renders a self-contained Kustomize overlay on top of [deploy/k8s/](../../k8s/kustomization.yaml).

**Model-Independent by Design:** Volcengine credentials (`VOLCENGINE_ACCESS_KEY` / `VOLCENGINE_SECRET_KEY`) manage **cloud infrastructure only** (VPC, NAT, VKE, EBS CSI, TOS, optional RDS). Your LLM provider (`DeepSeek`, `LiteLLM`, `OpenAI-compatible`, `Anthropic`, `OneAPI`, `vLLM`, or `Ollama`) stays completely independent and uncoupled.

---

## 1. Architecture & Resources Provisioned

| Layer | Volcengine Resource | Purpose |
| --- | --- | --- |
| **Network** | `volcengine_vpc`, public + multi-AZ `/20` private `volcengine_subnet`, `volcengine_nat_gateway`, `volcengine_eip_address`, `volcengine_snat_entry`, `volcengine_route_table` | Isolates worker nodes, `VpcCniShared` pods, and optional RDS in private subnets with NAT outbound egress |
| **Security** | `volcengine_security_group`, `volcengine_security_group_rule` | Intra-VPC communication + controlled outbound egress |
| **Kubernetes** | `volcengine_vke_cluster`, auto-scaling `volcengine_vke_node_pool`, `volcengine_vke_addon` (`core-dns`, `metrics-server`), `volcengine_vke_kubeconfig`, `runtime-image-cache` DaemonSet (`enable_runtime_image_cache = true`) | Managed control plane, required cluster DNS/metrics add-ons (`core-dns` tuned to `100m/170Mi` requests so 2-vCPU nodes can schedule), ECS worker pool (`100Gi` `ESSD_PL0` root disks), and node runtime/browser image pre-warming |
| **Storage CSI** | `volcengine_vke_addon` (`csi-ebs`, optional `snapshot-controller`) + `StorageClass` `tugantry-ebs-retain` | Dynamic per-user `10Gi` `ReadWriteOnce` workspace PVCs (`reclaimPolicy: Retain`, `WaitForFirstConsumer`) |
| **Object Storage** | `volcengine_tos_bucket` + scoped `volcengine_iam_user` / `volcengine_iam_policy` / `volcengine_iam_access_key` | Private TOS bucket accessed over VPC-internal `https://tos-s3-<region>.ivolces.com` with single-bucket RW credentials |
| **Database** | Bundled `postgres.yaml` on EBS PVC (default) **or** optional `volcengine_rds_postgresql_instance` | Shared control-plane PostgreSQL 16+ inside the private VPC |
| **Authentication** | `auth_mode = "oidc"` (external OIDC SSO or bundled **Keycloak 26** via `enable_keycloak = true` under `/auth`, `schema=keycloak`) | Enterprise SSO sign-in (`OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS`), or turnkey user lifecycle console at `/auth/admin` (`kcadmin`) when no external IdP exists |
| **LLM Gateway** | Bundled `tugantry-litellm` (`enable_litellm = true`, `schema=litellm` in PostgreSQL) **or** external/direct LLM (`enable_litellm = false`) | Isolates upstream provider keys (`tugantry-litellm-secrets`) while control plane mints per-user Virtual Keys and 30-day telemetry |
| **Optional Workers & Extensions** | `enable_workers = true` ([deploy/k8s/workers/](../../k8s/workers/)), `enable_video_library`, `--extension-dir` | Modular sidecar workers (`markitdown`, `chart`, `media`, `ocr-adapter`, `qichacha`, `gcx`, `video-index`, `xiaohongshu`), TOS-backed Video/Semantic Image Library, plus external extension Kustomize overlays without core code changes |
| **Registry (Optional)** | Optional `volcengine_cr_registry`, `volcengine_cr_vpc_endpoint`, `volcengine_cr_namespace`, `volcengine_cr_repository` (`enable_volcengine_cr = true`) | Private OCI registry (`Micro` or `Enterprise`) bound to VKE VPC with auto-wired `volcengine-cr-pull-secret` (covers platform + enabled worker repos + `cr_additional_repositories`) |
| **Ingress** | Optional **Apache APISIX** Helm release (`apisix` + `apisix-ingress-controller` in etcd-free `yaml` mode + Volcengine public CLB) or VKE ALB | Unified gateway: `proxy-buffering` disabled for SSE, `3600s` backend timeouts via `BackendTrafficPolicy`, WebSocket, optional L4 FRP TCP stream, and optional `key-auth`-protected `/egress/*` API relay (`enable_apisix_egress = true`) |

---

## 2. Prerequisites

1. **CLI Tools**: `terraform` (`>= 1.5`) or `tofu` (`OpenTofu`), `kubectl`, and optionally `helm` (`install_apisix_helm = true`).
2. **Volcengine IAM Credentials**: A Volcengine `AccessKey ID` and `SecretAccessKey` permitted to create VPC, ECS/VKE, NAT/EIP/CLB, TOS, IAM sub-users/policies, and (when enabled) RDS PostgreSQL or Container Registry (CR).
3. **Container Images**: Build and push the platform images (`tugantry-backend`, `tugantry-frontend`, `tugantry-runtime-pi`, `tugantry-runtime-codex`, `tugantry-browser`) to your existing Harbor, GHCR, or an optional Volcengine CR instance enabled via `enable_volcengine_cr = true` — see [Kubernetes Guide](../../../docs/en/kubernetes-deployment.md) or use the K8s/Kaniko pipeline in [Jenkins Guide](../../jenkins/README.en.md).
4. **Independent LLM API Key (Supports Web Onboarding)**: Bundled `tugantry-litellm` runs with `store_model_in_db: true` by default—if `TF_VAR_llm_api_key` is omitted during initial deployment, Web UI Onboarding lets the admin configure a DeepSeek / OpenAI-compatible key on first visit; or pre-seed via `TF_VAR_llm_api_key` (into `tugantry-litellm-secrets`, or `tugantry-model-secrets` when `enable_litellm = false`).

---

## 3. Quick Start

```bash
cd deploy/volcengine/vke
cp terraform.tfvars.example terraform.tfvars
# Edit terraform.tfvars: set public_domain, image_registry, and any independent LLM settings.

export VOLCENGINE_ACCESS_KEY="<your-volcengine-ak>"
export VOLCENGINE_SECRET_KEY="<your-volcengine-sk>"

# Optional: pass your independent LLM API key at deploy time
export TF_VAR_llm_api_key="<your-deepseek-or-llm-key>"

./deploy.sh
```

What `./deploy.sh` does:
1. Runs `terraform init` and `terraform apply` to provision VKE, VPC, TOS, and optional RDS.
2. Renders secret-free/secret-separated manifests into gitignored `generated/k8s/` (mode `0600` on `kubeconfig` and `secret.yaml`), defaulting to `auth_mode = "oidc"` with bundled Keycloak (auto-skipped if external `oidc_issuer` is set) and pre-generating random `admin_initial_password` (`admin`) and `keycloak_admin_password` (`kcadmin`).
3. Copies `deploy/k8s/*.yaml` into `generated/k8s/base/` so `kubectl apply -k generated/k8s/` works natively under Kustomize `LoadRestrictionsRootOnly`.
4. Optionally installs **Apache APISIX** (`etcd.enabled = false`, API-driven `yaml` mode + `apisix-ingress-controller`) via Helm with Volcengine public CLB annotations, then applies secrets and Kustomize manifests (including `BackendTrafficPolicy`) after running `scripts/verify-vat-rbac.sh`.

### Split Mode (Provision Infra First, Apply Kubernetes Later)

If `cluster_public_access = false` or you want to fill `generated/k8s/secret.yaml` manually before starting the backend:

```bash
./deploy.sh --infra-only
# Inspect/edit generated/k8s/secret.yaml (set your LLM key and optional TLS/OIDC secrets)
./deploy.sh --k8s-only
```

---

## 4. Using Standalone Volcengine EBS Storage on an Existing VKE Cluster

If you already operate a VKE cluster (with `csi-ebs` installed) and only need the Volcengine `ReadWriteOnce` StorageClass for per-user workspace isolation:

```bash
kubectl apply -k deploy/volcengine/vke/k8s/
# Optional (requires snapshot-controller CRD):
# kubectl apply -f deploy/volcengine/vke/k8s/storage-snapshot.yaml
```

Then set `RUNTIME_STORAGE_CLASS: "tugantry-ebs-retain"` in [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml).

---

## 5. Independent LLM Provider Examples

TuGantry binds zero cloud-provider LLM credentials. Configure any provider in `terraform.tfvars`:

- **Default In-Cluster LiteLLM Proxy (`enable_litellm = true`, recommended)**:
  ```hcl
  enable_litellm            = true
  litellm_upstream_model    = "deepseek/deepseek-chat"
  litellm_upstream_base_url = "https://api.deepseek.com/v1"
  llm_model                 = "deepseek-flash"
  llm_models                = "deepseek-flash"
  ```
- **DeepSeek Direct (disabling bundled LiteLLM)**:
  ```hcl
  enable_litellm              = false
  llm_provider                = "deepseek"
  llm_base_url                = "https://api.deepseek.com/v1"
  llm_model                   = "deepseek-flash"
  llm_models                  = "deepseek-flash"
  allow_private_llm_endpoints = false
  ```
- **External LiteLLM / OneAPI / OpenAI-Compatible Gateway** (inside the VPC or external):
  ```hcl
  enable_litellm              = false
  llm_provider                = "openai-compatible" # or "litellm" + litellm_admin_key
  llm_base_url                = "https://llm-gateway.example.com/v1"
  llm_model                   = "deepseek-chat"
  llm_models                  = "deepseek-chat"
  allow_private_llm_endpoints = false # set true only for VPC/private HTTP(S) gateways
  ```

---

## 6. Production Operational Notes

- **VKE Core Add-ons (`core-dns`, `metrics-server`, `csi-ebs`)**: VKE clusters created via OpenAPI/Terraform do not install `core-dns` or `metrics-server` automatically, and VKE's built-in `core-dns` default requests `2` vCPU / `4Gi` per replica (which fails to schedule on 2-vCPU nodes such as `ecs.g3i.large`). This template installs `core-dns` (defaulting `coredns_addon_config` to `100m/170Mi` requests, `500m/512Mi` limits) and `metrics-server` before `csi-ebs`. If an addon already exists in your VKE region/version, set `install_<addon>_addon = false` or run `terraform import` (`<cluster_id>:<addon_name>`).
- **Retained Tenant EBS Volumes**: `tugantry-ebs-retain` sets `reclaimPolicy: Retain` so deleting a PVC preserves the underlying Volcengine EBS disk (`PV` moves to `Released`) until an operator explicitly reclaims or snapshots it.
- **Domain, ICP Filing & HTTPS**: Mainland China public HTTP/HTTPS services on ports `80`/`443` require an ICP-filed domain and TLS secret (`ingress_tls_secret_name`, or cert-manager / CLB TLS termination). For internal or temporary raw CLB IP evaluation (`public_domain = ""`), set `enable_self_signed_https = true` so `deploy.sh` generates a local Root CA + IP-SAN TLS secret under `generated/tls/`, configures APISIX `fallbackSNI`, enables `COOKIE_SECURE=true`, and redirects `:80 -> :443` when `enable_https_redirect = true`.
- **Ingress Alternatives**: Set `install_apisix_helm = false` when connecting an existing enterprise **APISIX** cluster or **Volcengine ALB / Envoy Gateway**.
- **Mainland Network Mirrors**: Because Docker Hub (`apache/apisix`, `apache/apisix-ingress-controller`) and `ghcr.io` (`api7/adc`, `ghcr.io/berriai/litellm`) can be throttled from Mainland China VPC NAT egress, set `apisix_docker_registry = "swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io"`, `apisix_image_tag = "3.21.0-debian"`, and `apisix_ghcr_registry = "swr.cn-north-4.myhuaweicloud.com/ddn-k8s/ghcr.io"` (plus optional `litellm_image` pointing to your private Volcengine CR / Harbor mirror) in `terraform.tfvars`, override `image_registry` for Volcengine CR / Harbor, and configure provider mirrors if Terraform Registry access is slow.
- **Volcengine IAM Eventual Consistency**: Occasionally `volcengine_iam_user.tos_writer[0]` reports `root object was present, but now absent` immediately after creation; wait a few seconds or run `terraform import 'volcengine_iam_user.tos_writer[0]' <name_prefix>-tos-rw` and re-run `apply`.
- **RDS TLS**: With `enable_rds_postgresql = true`, default `rds_ssl_mode = "require"` encrypts traffic inside the VPC (`PG_RELAX_SSL=true`). For strict `sslmode=verify-full`, mount the Volcengine RDS CA bundle (`SSL_CERT_FILE`) and set `rds_ssl_mode = "verify-full"`.
- **Optional Managed Volcengine CR (`enable_volcengine_cr = true`)**: Provisions a private Volcengine CR instance (`cr_registry_type = "Micro"` by default, or `"Enterprise"` for 99.9% SLA and P2P acceleration), binds a `volcengine_cr_vpc_endpoint` to the VKE VPC, pre-creates the `cr_namespace_name` namespace and 5 platform repositories, switches `image_registry` automatically (unless overridden), and renders `volcengine-cr-pull-secret` into `generated/k8s/secret.yaml` and all TuGantry pods/ServiceAccounts. On first provisioning with a brand-new CR, run `./deploy.sh --infra-only`, enable `cr_public_endpoint_enabled = true` with `cr_public_endpoint_acl_cidrs` if pushing from outside the VPC, push the 5 images to the `cr_image_registry` output, and then run `./deploy.sh --k8s-only`. When `delete_protection_enabled = false`, destroying CR sets `delete_immediately = true` so test instances are removed immediately.
- **Teardown**: Set `delete_protection_enabled = false` in `terraform.tfvars`, apply once, remove CCM-managed LoadBalancer and workload resources first (`helm uninstall apisix -n ingress-apisix`, `kubectl delete ns tugantry`, and any `Released` PVs/EBS volumes you no longer need), then run `./deploy.sh --destroy`.
