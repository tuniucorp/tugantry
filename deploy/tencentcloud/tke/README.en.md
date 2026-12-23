# TuGantry on Tencent Cloud TKE (OpenTofu / Terraform + APISIX + CBS CSI)

[简体中文](README.md) | **English**

This directory provides a **model-independent** Infrastructure-as-Code template to deploy **TuGantry** on **Tencent Kubernetes Engine (TKE)** with per-user isolated `ReadWriteOnce` workspace PVCs, **Apache APISIX** Ingress Gateway, scoped **Tencent Cloud COS (S3)** storage, optional **TencentDB for PostgreSQL**, and optional **Tencent Container Registry (TCR Enterprise)**.

LLM credentials remain completely decoupled from Tencent Cloud IAM keys (`TENCENTCLOUD_SECRET_ID` / `TENCENTCLOUD_SECRET_KEY`): you can supply DeepSeek, LiteLLM, or OpenAI-compatible keys separately in `terraform.tfvars` or enter them securely inside the TuGantry Web UI on first login.

---

## Architecture Overview

1. **Networking (`vpc.tf`)**:
   - Dedicated VPC (`10.16.0.0/16` by default), 1 public subnet, and multi-AZ private subnets (`local.zones`) backed by a NAT Gateway + EIP.
   - Least-privilege baseline security groups for TKE nodes/data plane and optional IP-restricted access to the TKE managed `kube-apiserver` public endpoint.
2. **Compute & CSI Storage (`tke.tf`, `k8s/`)**:
   - Managed TKE cluster (`MANAGED_CLUSTER`, `containerd`, `GR` or `VPC-CNI`) and an auto-fallback worker node pool (`SA2.LARGE16` + backup CVM families, `delete_keep_instance = false`).
   - Retain-mode Tencent Cloud CBS CSI `StorageClass` (`tugantry-cbs-retain`, provisioner `com.tencent.cloud.csi.cbs`, `diskType: CLOUD_SSD`, `diskChargeType: POSTPAID_BY_HOUR`, `WaitForFirstConsumer`) plus optional `VolumeSnapshotClass` (`tugantry-cbs-snapshot`), and default node image pre-warming (`tugantry-runtime-image-cache`, controlled by `enable_runtime_image_cache = true`).
3. **Ingress Gateway (`render.tf`, `deploy.sh`)**:
   - Installs **Apache APISIX** (`ingressClassName: apisix`) via Helm backed by a Tencent Cloud public CLB (`service.kubernetes.io/qcloud-loadbalancer-internet-charge-type: TRAFFIC_POSTPAID_BY_HOUR`).
   - Supports HTTPS with either an existing domain/CA secret (`tugantry_host` + `ingress_tls_secret_name`) or zero-dependency raw CLB IP HTTPS via `enable_self_signed_https = true` (generates a local Root CA + IP-SAN cert under `generated/tls/`, configures APISIX `fallbackSNI`, enables `COOKIE_SECURE=true`, and redirects `:80 -> :443` when `enable_https_redirect = true`). For public Mainland China production web services, use an ICP-filed domain with a CA-issued certificate.
   - Optional APISIX east-west egress (`enable_apisix_egress = true`): renders `/egress/{zhihu,minimax,hunyuan-3d,tencent-web-search,volc-ark}` routes with `match.hosts`, `key-auth` (`tugantry-egress-secrets` / `APISIX_EGRESS_KEY`), `retries: 0`, and domain allowlisting.
4. **Object Storage (`cos.tf`)**:
   - Private **Tencent Cloud COS** bucket (`AES256`) and a scoped **CAM API sub-user** restricted exclusively to that bucket.
   - Configured with Tencent Cloud's same-region VPC internal HTTPS S3 endpoint (`https://cos-internal.<region>.tencentcos.cn`) and virtual-hosted addressing (`VIDEO_OBJECT_PATH_STYLE=false`), keeping traffic off the public internet.
5. **Optional Managed Database & Registry (`database.tf`, `tcr.tf`)**:
   - `enable_managed_postgres = true`: Provisions private **TencentDB for PostgreSQL** in the VPC instead of running the bundled single-node in-cluster Postgres StatefulSet.
   - `enable_managed_cr = true`: Provisions a **TCR Enterprise** registry with VPC Private DNS attachment (`tencentcloud_tcr_vpc_attachment`), auto-creates image repositories, and injects `tugantry-tcr-pull` `imagePullSecrets` into TuGantry Deployments and runtime `ServiceAccount`s (`tugantry-runtime`, `tugantry-browser`).
6. **SSO Authentication (`auth_mode = "oidc"` by default)**:
   - **External Enterprise SSO**: Configure standard OIDC parameters (`oidc_issuer`, `oidc_client_id`, `oidc_client_secret`, `oidc_admin_role`, `oidc_admin_users`, optional `oidc_ca_pem`)—bundled Keycloak is skipped automatically whenever `oidc_issuer` is set.
   - **Zero-IdP Bundled Keycloak (`enable_keycloak = true`)**: When `oidc_issuer` is blank, deploys **Keycloak 26** sharing PostgreSQL (`schema=keycloak`) on `/auth` with a pre-configured `tugantry` realm, random initial `admin` and `kcadmin` console passwords (`tofu output -raw initial_admin_password` / `tofu output -raw keycloak_admin_password`), and internal APISIX routing (`OIDC_INTERNAL_ADDR` + `tugantry-oidc-ca`).
7. **Bundled LiteLLM Proxy (`enable_litellm = true` by default)**:
   - Deploys `tugantry-litellm` (`ghcr.io/berriai/litellm:v1.114.2`) initialized inside a dedicated PostgreSQL schema (`schema=litellm`, compatible with both bundled PostgreSQL and **TencentDB for PostgreSQL** without requiring `CREATEDB`).
   - Isolates upstream model keys inside `tugantry-litellm-secrets` (or encrypted in PostgreSQL via `store_model_in_db: true`) while `tugantry-backend` mints per-user Virtual Keys and 30-day usage telemetry for employee Pods. Leaving `TF_VAR_llm_api_key` empty lets admins finish setup via Web UI Onboarding on first login; passing `TF_VAR_llm_api_key` pre-seeds it automatically. Override `litellm_image` with a private TCR / mainland mirror if `ghcr.io` pulls slowly, or set `enable_litellm = false` to connect direct DeepSeek or an external LiteLLM Gateway.
7. **Security Defaults**:
   - Pre-seeds a random strong `admin-password` in `tugantry-backend-secrets` whenever `auth_mode = "builtin"` so public CLB exposure never allows unauthenticated first-visitor admin registration.

---

## Prerequisites

- [OpenTofu](https://opentofu.org/) >= 1.5 (or Terraform >= 1.5)
- `kubectl` >= 1.26
- `helm` >= 3.12 (required when `enable_apisix_gateway = true`)
- `python3` (for `scripts/lint-agent-invariants.py`)
- Tencent Cloud API credentials with permissions for VPC, CVM/AS, TKE, COS, CAM (and PostgreSQL/TCR if enabled):

```bash
export TENCENTCLOUD_SECRET_ID="your-secret-id"
export TENCENTCLOUD_SECRET_KEY="your-secret-key"
```

---

## Quick Start

1. Configure variables (never commit `terraform.tfvars`):

```bash
cd deploy/tencentcloud/tke
cp terraform.tfvars.example terraform.tfvars
# Edit region, api_server_public_cidrs, tugantry_host, or optional PG/TCR toggles.
```

2. Validate the plan first (optional):

```bash
./deploy.sh --plan
```

3. Provision infrastructure and deploy TuGantry:

```bash
./deploy.sh
```

Once finished, inspect the generated URLs, SSO credentials, and LiteLLM gateway URL:

```bash
tofu -chdir=deploy/tencentcloud/tke output -raw public_url
tofu -chdir=deploy/tencentcloud/tke output -raw initial_admin_password
tofu -chdir=deploy/tencentcloud/tke output -raw keycloak_admin_url
tofu -chdir=deploy/tencentcloud/tke output -raw keycloak_admin_password
tofu -chdir=deploy/tencentcloud/tke output -raw litellm_gateway_url
```

4. Re-apply Kubernetes manifests cleanly after editing `terraform.tfvars` / `render.tf`:

```bash
./deploy.sh --k8s-only
# Optional: layer an external TuGantry extension Kustomize overlay without modifying TuGantry core manifests:
# ./deploy.sh --k8s-only --extension-dir ../../../examples/enterprise-extension/deploy/k8s --extension-image-registry <tcr-registry>/tugantry --extension-image-tag latest
```

---

## Using Managed TCR (`enable_managed_cr = true`)

If your cluster cannot pull directly from `ghcr.io/tugantry`:

1. Set in `terraform.tfvars`:

```hcl
enable_managed_cr          = true
cr_public_endpoint_enabled = true
cr_public_access_cidrs     = ["<YOUR_BUILD_HOST_IP>/32"]
```

2. Provision TCR first (or run `tofu apply` to create the registry and repositories), log in with the printed command, and push the `linux/amd64` images built from the repository root (`docs/en/kubernetes-deployment.md`; optionally mirror `ghcr.io/berriai/litellm:v1.114.2` to TCR and set `litellm_image` if cluster NAT access to GHCR is restricted).
3. Ensure `./deploy.sh` runs so `tugantry-tcr-pull` is applied and pods pull cleanly over VPC Private DNS.

---

## Standalone StorageClass Overlay (`deploy/tencentcloud/tke/k8s/`)

If you already operate an existing TKE cluster with `cbs` CSI enabled and only want the Retain-mode CBS `StorageClass`:

```bash
kubectl apply -k deploy/tencentcloud/tke/k8s/
# Optional when CSI snapshot CRDs are installed:
kubectl apply -f deploy/tencentcloud/tke/k8s/storage-snapshot.yaml
```

Then set `RUNTIME_STORAGE_CLASS: "tugantry-cbs-retain"` in [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml).

---

## Cleanup / Teardown

Always use `./deploy.sh --destroy` so Helm-managed LoadBalancer Services (CLBs created out-of-band by CCM) are uninstalled before OpenTofu destroys the VPC and security groups:

```bash
./deploy.sh --destroy
```

If `delete_protection_enabled = true`, disable protection in `terraform.tfvars` first before destroying persistent resources.
