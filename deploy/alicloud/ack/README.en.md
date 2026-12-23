# Alibaba Cloud ACK Standard Production Deployment

[简体中文](README.md) | **English**

This template provisions a **production-grade Alibaba Cloud Container Service for Kubernetes (ACK Pro)** environment for **TuGantry** (`RUNTIME_MODE=kubernetes`) using **OpenTofu / Terraform** (`aliyun/alicloud`) and renders a self-contained Kustomize overlay on top of [deploy/k8s/](../../k8s/kustomization.yaml).

**Model-Independent by Design:** Alibaba Cloud RAM credentials (`ALICLOUD_ACCESS_KEY` / `ALICLOUD_SECRET_KEY`) manage **cloud infrastructure only** (VPC, NAT, ACK Pro, ESSD CSI, OSS, optional RDS/ACR). Your LLM provider (`DeepSeek`, `LiteLLM`, `OpenAI-compatible`, `Anthropic`, `OneAPI`, `vLLM`, or `Ollama`) stays completely independent and uncoupled.

---

## 1. Architecture & Resources Provisioned

| Layer | Alibaba Cloud Resource | Purpose |
| --- | --- | --- |
| **Network** | `alicloud_vpc`, public + multi-AZ `/20` node private + `/19` pod `alicloud_vswitch`, Enhanced `alicloud_nat_gateway`, `alicloud_eip_address`, `alicloud_snat_entry`, `alicloud_route_table` | Isolates ACK worker nodes, Terway ENIIP pods, and optional RDS in private VSwitches with NAT outbound egress |
| **Security** | `alicloud_security_group`, `alicloud_security_group_rule` | Intra-VPC communication, Alibaba Cloud SLB health probe CIDR (`100.64.0.0/10`), and NodePort access (`30000-32767`) |
| **Kubernetes** | `alicloud_cs_managed_kubernetes` (`ack.pro.small` + Terway ENIIP), `alicloud_cs_kubernetes_node_pool`, `data.alicloud_cs_cluster_credential`, `runtime-image-cache` DaemonSet | Managed control plane with Terway ENI `NetworkPolicy` support, ECS worker node pool (`100Gi` `cloud_essd` PL0 root disks), and node runtime/browser image pre-warming |
| **Storage CSI** | `csi-plugin` + `csi-provisioner` addons + `StorageClass` `tugantry-essd-retain` (and optional `VolumeSnapshotClass` `tugantry-essd-snapshot` via `enable_storage_lifecycle = true`) | Dynamic per-user `10Gi` `ReadWriteOnce` workspace PVCs (`diskplugin.csi.alibabacloud.com`, `reclaimPolicy: Retain`, `WaitForFirstConsumer`) |
| **Object Storage** | `alicloud_oss_bucket` + scoped `alicloud_ram_user` / `alicloud_ram_policy` / `alicloud_ram_access_key` | Private OSS bucket accessed over VPC-internal `https://oss-<region>-internal.aliyuncs.com` with single-bucket S3 RW credentials |
| **Database** | Bundled `postgres.yaml` on ESSD PVC (default) **or** optional `alicloud_db_instance` (`PostgreSQL`) | Shared control-plane PostgreSQL 16+ inside the private VPC |
| **Authentication** | `auth_mode = "oidc"` (external OIDC SSO or bundled **Keycloak 26** via `enable_keycloak = true` under `/auth`, `schema=keycloak`) | Enterprise SSO sign-in (`OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS`), or turnkey user lifecycle console at `/auth/admin` (`kcadmin`) when no external IdP exists |
| **LLM Gateway** | Bundled `tugantry-litellm` (`enable_litellm = true`, `schema=litellm` in PostgreSQL) **or** external/direct LLM (`enable_litellm = false`) | Isolates upstream provider keys (`tugantry-litellm-secrets`) while control plane mints per-user Virtual Keys and 30-day telemetry |
| **Optional Workers & Extensions** | `enable_workers = true` ([deploy/k8s/workers/](../../k8s/workers/)), `enable_video_library`, `--extension-dir` | Modular sidecar workers (`markitdown`, `chart`, `media`, `ocr-adapter`, `qichacha`, `gcx`, `video-index`, `xiaohongshu`), OSS-backed Video/Semantic Image Library, plus external extension Kustomize overlays without core code changes |
| **Registry (Optional)** | Optional `alicloud_cr_ee_instance` (`Subscription`), `alicloud_cr_vpc_endpoint_linked_vpc`, `alicloud_cr_endpoint_acl_policy`, `alicloud_cr_ee_namespace`, `alicloud_cr_ee_repo` (`enable_alicloud_cr = true`) | Private OCI ACR Enterprise registry bound to the ACK VPC with auto-wired `alicloud-cr-pull-secret` (covers platform + enabled worker repos + `cr_additional_repositories`) |
| **Ingress** | Optional **Apache APISIX** Helm release (`apisix` + `apisix-ingress-controller` in etcd-free `yaml` mode + Alibaba Cloud CLB) or ACK ALB | Unified gateway: `proxy-buffering` disabled for SSE, `3600s` backend timeouts via `BackendTrafficPolicy`, WebSocket, optional L4 FRP TCP stream, and optional `key-auth`-protected `/egress/*` API relay (`enable_apisix_egress = true`) |

---

## 2. Prerequisites

1. **CLI Tools**: `tofu` (`OpenTofu >= 1.6`) or `terraform` (`>= 1.5`), `kubectl`, `python3` (with `PyYAML` if using `--extension-dir`), `openssl` (when `enable_self_signed_https = true`), and optionally `helm` (`install_apisix_helm = true`).
2. **Alibaba Cloud RAM Credentials**: A RAM user AccessKey permitted to manage VPC, NAT, EIP, ECS, CS (ACK), SLB/CLB, OSS, RAM sub-users/policies, and (when enabled) RDS PostgreSQL or ACR Enterprise (`cr:*`). Note that ACK Service Roles (`AliyunCSClusterRole`, `AliyunCSDefaultRole`, `AliyunCSManagedCsi*`, `AliyunCSManagedNetworkRole`) and the OOS node-pool lifecycle role (`AliyunOOSLifecycleHook4CSRole` trusted by `oos.aliyuncs.com` with `AliyunOOSLifecycleHook4CSRolePolicy`) must exist in the account.
3. **Container Images**: Push TuGantry platform/worker images (`tugantry-backend`, `tugantry-frontend`, `tugantry-runtime-pi`, `tugantry-runtime-codex`, `tugantry-browser`, plus enabled workers) to your Harbor, GHCR, or optional ACR Enterprise instance enabled via `enable_alicloud_cr = true` — see [Jenkins Guide](../../jenkins/README.en.md).
4. **Independent LLM API Key**: Optional at initial bootstrap (`llm_api_key` defaults to empty so infrastructure & pods roll out first and admins can configure DeepSeek / OpenAI-compatible keys in the Web Onboarding UI); or pre-seed via `TF_VAR_llm_api_key`.

---

## 3. Quick Start

```bash
cd deploy/alicloud/ack
cp terraform.tfvars.example terraform.tfvars
# Edit terraform.tfvars: set public_domain, zone_ids / az_count, image_registry, and LLM settings.

export ALICLOUD_ACCESS_KEY="<your-alicloud-ak>"
export ALICLOUD_SECRET_KEY="<your-alicloud-sk>"

# Optional: pass your independent LLM API key at deploy time (or patch post-deploy)
export TF_VAR_llm_api_key="<your-deepseek-or-llm-key>"

./deploy.sh
```

What `./deploy.sh` does:
1. Runs `tofu init` and `tofu apply` to provision VPC, NAT, ACK Pro, worker node pool, OSS, and optional RDS / ACR EE.
2. Renders secret-free/secret-separated manifests into gitignored `generated/` (`0600` on `kubeconfig` and `generated/k8s/secret.yaml`), defaulting to `auth_mode = "oidc"` with bundled Keycloak (auto-skipped if external `oidc_issuer` is set) and pre-generating random `admin_initial_password` (`admin`) and `keycloak_admin_password` (`kcadmin`).
3. Copies `deploy/k8s/*.yaml` into `generated/k8s/base/` so `kubectl kustomize` stays self-contained under Kustomize `LoadRestrictionsRootOnly`.
4. Optionally installs **Apache APISIX** (`etcd.enabled = false`, API-driven `yaml` mode + `apisix-ingress-controller`) via Helm with Alibaba Cloud CLB annotations, runs `scripts/verify-vat-rbac.sh` + `scripts/lint-agent-invariants.py`, applies CRDs/secrets/manifests with `--server-side --force-conflicts`, and waits for all deployments to roll out.

### Split Mode (Provision Infra First, Push Images to ACR, Apply Kubernetes Later)

```bash
./deploy.sh --infra-only --yes
# Build/push images via Jenkins or mirror to ACR Enterprise, then deploy workloads:
./deploy.sh --k8s-only
```

---

## 4. Using Standalone Alibaba Cloud ESSD Storage on an Existing ACK Cluster

If you already operate an ACK cluster (with `diskplugin.csi.alibabacloud.com` installed) and only need TuGantry's Retain StorageClass / VolumeSnapshotClass:

```bash
kubectl apply -k deploy/alicloud/ack/k8s/
# Optional (requires VolumeSnapshotClass CRD):
# kubectl apply -f deploy/alicloud/ack/k8s/storage-snapshot.yaml
```

Then set `RUNTIME_STORAGE_CLASS: "tugantry-essd-retain"` in [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml).

---

## 5. Production Operational Notes

- **Terway ENIIP Pod VSwitches**: ACK Terway assigns ENI secondary IPs from `pod_vswitch_ids` (`/19`), separate from `private_vswitch_ids` (`/20`). Both VSwitch tiers are added to SNAT entries on the Enhanced NAT Gateway so pods can reach external registries/APIs directly.
- **Retained Tenant ESSD Volumes**: `tugantry-essd-retain` uses `reclaimPolicy: Retain` (`VolumeSnapshotClass` `tugantry-essd-snapshot` also sets `deletionPolicy: Retain`), preserving tenant workspace disks and snapshots across PVC deletion until explicitly reclaimed.
- **Domain, ICP Filing & HTTPS**: Mainland China public HTTP/HTTPS on `80`/`443` requires an ICP-filed domain and TLS secret (`ingress_tls_secret_name`). For raw CLB IP verification without an ICP domain (`public_domain = ""`), keep `enable_self_signed_https = true` so `deploy.sh` creates a local CA + IP-SAN TLS secret under `generated/tls/` and wires APISIX `fallbackSNI`, `COOKIE_SECURE=true`, and `:80 -> :443` redirect.
- **Optional Managed ACR Enterprise (`enable_alicloud_cr = true`)**: Alibaba Cloud ACR Enterprise requires prepaid `Subscription` billing (`cr_payment_type = "Subscription"`, `Economy` by default or `Basic`/`Standard`/`Advanced`; `PayAsYouGo` is not offered for ACR EE). It binds a VPC PrivateZone endpoint (`alicloud_cr_vpc_endpoint_linked_vpc`), optionally opens an ACL-restricted internet endpoint (`cr_public_endpoint_enabled = true` + `cr_public_endpoint_acl_cidrs`) for Jenkins pushes, pre-creates repositories, and auto-configures `alicloud-cr-pull-secret`. Subscription instances remain active until their billing term ends.
- **Mainland China Image Mirrors**: Docker Hub and `ghcr.io` pulls from VPC NAT can be throttled in Mainland China. Set `apisix_docker_registry`, `apisix_ghcr_registry`, and `postgres_image` to domestic mirrors (or mirror `litellm`, `keycloak`, and `filebrowser` into ACR Enterprise via `cr_additional_repositories`).
- **Teardown**: Set `delete_protection_enabled = false` in `terraform.tfvars` and apply once, then run `./deploy.sh --destroy --yes` (which automatically uninstalls the APISIX Helm release to release the Alibaba Cloud CLB and removes the `tugantry` namespace before destroying VPC/ACK resources).
