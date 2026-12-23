# Kubernetes Multi-Tenant & Enterprise Infrastructure Guide

[简体中文](../kubernetes-deployment.md) | **English**

TuGantry supports local source development alongside Kubernetes production deployment:
- **Local Hybrid Dev (`make dev-pi` / `docker-compose.pi.yml`)**: Source-level Backend/Frontend + local containerized Pi/Codex Runtime for rapid iteration ([Development Guide](development.md)).
- **Production Architecture (`deploy/k8s/`)**: The core of TuGantry—composing Kubernetes dynamic per-user PVC isolation (`RUNTIME_MODE=kubernetes`) with your existing open-source infrastructure (**PostgreSQL**, **Harbor**, **OIDC SSO**, **S3/OSS/MinIO**, **APISIX**, and **LiteLLM**).

Start with **Part 1** to get multi-tenant per-user PVC Pods running cleanly in Kubernetes first, then progressively connect your enterprise infrastructure in **Part 2**.

---

## Part 1 (Priority): Multi-Tenant Per-User PVC Deployment

### 1.1 How Multi-Tenant Isolation Works

When `RUNTIME_MODE=kubernetes` is active:
1. `tugantry-backend` keeps credentials, sessions, project metadata, and plugin tokens inside the control plane (`PostgreSQL` + encrypted DB/K8s Secrets).
2. On a user's first workspace action (`Warm` / task start), Backend provisions:
   - A per-user **Kubernetes StatefulSet** (`ServiceAccountName: tugantry-runtime`, `automountServiceAccountToken: false`, non-root UID/FSGroup `10001`, `readOnlyRootFilesystem: true`) running `pi-agent` (or `codex`) + `file-browser` sidecar;
   - A dedicated **`10Gi` `ReadWriteOnce` PVC** (`workspace`) mounted at `/workspace`—every user owns isolated persistent storage and Git worktrees;
   - A per-user **Kubernetes Secret** (`tugantry-model-<principal>`) containing scoped internal callback tokens and optional per-user model credentials.
3. Idle Runtime StatefulSets scale cleanly to `0` replicas while retaining each user's PVC (`Retain`), and resume automatically on next login. Optional `tugantry-storage-controller` archives cold PVCs via CSI `VolumeSnapshot`s.

### 1.2 Cluster Prerequisites

- Kubernetes `1.26+` with an Ingress / Gateway API controller (Apache APISIX recommended; Envoy Gateway, Traefik, or cloud ALB also work).
- A default `StorageClass` supporting `ReadWriteOnce` volumes with `fsGroup` ownership (`10001`), such as `local-path`, Ceph RBD, OpenEBS, EBS, Alibaba Cloud Disk, or Volcengine EBS. Set `RUNTIME_STORAGE_CLASS` in `deploy/k8s/configmap.yaml` if not using the cluster default.
- For **Volcengine VKE**, see the model-independent Terraform + Kustomize template in [deploy/volcengine/vke/README.md](../../deploy/volcengine/vke/README.en.md) (provisions VPC, NAT, VKE, `csi-ebs` `tugantry-ebs-retain` StorageClass, scoped TOS S3 credentials, and optional RDS while keeping LLM configuration decoupled).
- For **Tencent Cloud TKE**, see the model-independent Terraform + Kustomize template in [deploy/tencentcloud/tke/README.md](../../deploy/tencentcloud/tke/README.en.md) (provisions VPC, NAT, TKE, `com.tencent.cloud.csi.cbs` `tugantry-cbs-retain` StorageClass, scoped COS S3 credentials, and optional TencentDB PostgreSQL / TCR while keeping LLM configuration decoupled).

### 1.3 Build & Push Required Images

`RUNTIME_MODE=kubernetes` requires these core container images (plus `filebrowser/filebrowser:v2.63.18` and `ghcr.io/berriai/litellm:v1.114.2` for the default in-cluster LiteLLM Proxy, which can be mirrored internally). You can publish them automatically via GitHub Actions ([release-images.yml](../../.github/workflows/release-images.yml)) or build and push manually from the repository root (`--platform linux/amd64` ensures Apple Silicon builds run on x86_64 cluster nodes):

```bash
export REGISTRY=harbor.example.com/tugantry   # Or your own GHCR / Volcengine CR prefix
export TAG=v0.1.0                            # Pin immutable version tags in production

./scripts/prepare-frontend-build-context.sh

docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-backend:${TAG} backend/ --push
docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-frontend:${TAG} frontend/ --push
docker buildx build --platform linux/amd64 --build-arg RUNTIME_ENGINE=pi -t ${REGISTRY}/tugantry-runtime-pi:${TAG} -f runtime/Dockerfile . --push
docker buildx build --platform linux/amd64 --build-arg RUNTIME_ENGINE=codex -t ${REGISTRY}/tugantry-runtime-codex:${TAG} -f runtime/Dockerfile . --push
docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-browser:${TAG} -f browser/Dockerfile . --push
```

### 1.4 Configure Manifests & Secrets

1. Copy the secret template and populate strong random tokens + your LiteLLM / upstream LLM credentials:

```bash
cp deploy/k8s/secret.example.yaml deploy/k8s/secret.yaml
# Edit deploy/k8s/secret.yaml:
# - session-secret & bridge-token (>=32 random chars), admin-password, matching database-url passwords
# - tugantry-litellm-secrets: master-key (>=16 chars), database-url (?schema=litellm), and upstream-api-key
# - Leave tugantry-model-secrets blank ("") when using bundled LiteLLM so employee Pods receive isolated Virtual Keys
```

2. Update [deploy/k8s/configmap.yaml](../../deploy/k8s/configmap.yaml):
   - Default `deploy/k8s/` routes through bundled `tugantry-litellm` (`LLM_PROVIDER=litellm`, `LLM_BASE_URL=http://tugantry-litellm:4000/v1`, `ALLOW_PRIVATE_LLM_ENDPOINTS=true`, `LITELLM_USER_PREFIX=tugantry`). To call DeepSeek directly or point at an external gateway instead, remove `litellm.yaml` from `kustomization.yaml`, remove `LITELLM_ADMIN_KEY` (if not using external LiteLLM), update `LLM_PROVIDER` / `LLM_BASE_URL`, and populate `tugantry-model-secrets`.
   - Set `PUBLIC_URL` and `FRONTEND_URL` to your Ingress URL (e.g., `https://tugantry.example.com`).
   - Set `RUNTIME_STORAGE_CLASS` if your cluster lacks a default `ReadWriteOnce` StorageClass.
   - Update `PI_RUNTIME_IMAGE`, `CODEX_RUNTIME_IMAGE`, `BROWSER_IMAGE`, and (optionally) `FILE_BROWSER_IMAGE` to match your registry, and update `images:` in [deploy/k8s/kustomization.yaml](../../deploy/k8s/kustomization.yaml) (including `ghcr.io/berriai/litellm` and the pre-warmed images in `runtime-image-cache.yaml` if mirrored). Remove `runtime-image-cache.yaml` from `kustomization.yaml` only if you want on-demand cold pulls instead of node pre-warming.
3. Update host in [deploy/k8s/ingress.yaml](../../deploy/k8s/ingress.yaml).

### 1.5 Deploy & Verify Multi-Tenant Per-User PVC

```bash
kubectl apply -f deploy/k8s/namespace.yaml
kubectl apply -f deploy/k8s/secret.yaml
kubectl apply -k deploy/k8s/

kubectl -n tugantry get pods,svc,pvc
```

Verify true multi-tenant isolation:
1. Open `https://tugantry.example.com`, create the initial admin user, and create two accounts (`alice` and `bob`) under **Settings -> Members**.
2. Sign in as `alice` and run a task; inspect K8s objects:

```bash
kubectl -n tugantry get sts,pods,pvc,secrets -l app.kubernetes.io/part-of=tugantry
```

You should see `alice`'s dedicated StatefulSet, a `Bound` `10Gi` PVC (`workspace-<sts>-0`), and a Pod running with `serviceAccountName: tugantry-runtime` (`1/1` or `2/2` containers ready including `pi-agent` and `file-browser`).
3. Sign in as `bob` in a separate browser session and start a task—verify a **second** independent StatefulSet and **second** `Bound` `workspace` PVC are provisioned without access to `alice`'s workspace.

Optional hardening & storage lifecycle:
- Apply baseline network isolation on Calico/Cilium clusters: `kubectl apply -f deploy/k8s/network-policy.yaml`.
- Enable cold-PVC CSI snapshot archiving/restore by setting `RUNTIME_STORAGE_LIFECYCLE_ENABLED: "true"` in `configmap.yaml`, updating `RUNTIME_SNAPSHOT_CLASS` in [deploy/k8s/storage-controller.yaml](../../deploy/k8s/storage-controller.yaml), and applying `kubectl apply -f deploy/k8s/storage-controller.yaml`.

---

## Part 2: Integrating Your Existing Enterprise Infrastructure

Once multi-tenant PVC pods run cleanly, connect each core open-source component step-by-step.

### 2.1 Harbor Private Registry (`imagePullSecrets`)

Because user Runtime Pods and ephemeral Browser Pods are created dynamically by `tugantry-backend`, bind pull credentials directly to the ServiceAccounts rather than hardcoding them per user Pod:

1. Create the Docker registry secret in namespace `tugantry`:

```bash
kubectl -n tugantry create secret docker-registry harbor-pull-secret \
  --docker-server=harbor.example.com \
  --docker-username='<robot-account>' \
  --docker-password='<robot-token>'
```

2. Uncomment `imagePullSecrets: [{ name: harbor-pull-secret }]` under all four ServiceAccounts (`tugantry-backend`, `tugantry-runtime`, `tugantry-browser`, `tugantry-storage-controller`) in [deploy/k8s/rbac.yaml](../../deploy/k8s/rbac.yaml), plus `runtime-image-cache.yaml` / `backend.yaml` / `frontend.yaml`, and re-apply `kubectl apply -k deploy/k8s/`.
3. During image builds in restricted networks, override `GOPROXY`, `NPM_REGISTRY`, `PIP_INDEX_URL`, and `DEBIAN_MIRROR` build args across the Dockerfiles.

### 2.2 External High-Availability PostgreSQL

To replace the bundled single-replica `postgres.yaml` with an external HA PostgreSQL 16+ instance:

1. Update `database-url` in `tugantry-backend-secrets` (and `tugantry-litellm-secrets`, keeping `&schema=litellm` so LiteLLM's Prisma tables stay isolated from TuGantry's `public` schema without requiring `CREATEDB`) to require verified TLS:
   `postgresql://<user>:<password>@pg-ha.example.internal:5432/tugantry?sslmode=verify-full` (and `...?sslmode=verify-full&schema=litellm` for `tugantry-litellm-secrets`).
2. Set `PG_RELAX_SSL: "false"` in `deploy/k8s/configmap.yaml` and mount your custom root CA if using an internal CA (`SSL_CERT_FILE`).
3. Remove `postgres.yaml` from `deploy/k8s/kustomization.yaml` when relying strictly on external PostgreSQL.
4. Migrating existing Docker Compose SQLite data to PostgreSQL: use the built-in `/migrate-control-db` binary packaged inside `tugantry-backend` (`backend/cmd/migrate-control-db`).

### 2.3 Enterprise SSO (OIDC — Existing IdP or Bundled Keycloak)

Kubernetes deployments default to `AUTH_MODE: "oidc"`:

- **Path A — Connect Your Existing Enterprise SSO (Keycloak / Authelia / Dex / Okta)**:
  Configure a confidential OIDC client with:
  - **Valid Redirect URIs**: `https://tugantry.example.com/api/v1/auth/callback`
  - **Post Logout Redirect URIs**: `https://tugantry.example.com`
  - **Scopes**: `openid profile email offline_access` (emit `roles` / `groups` claim if enforcing login or admin roles)
  Update `configmap.yaml`, remove `keycloak.yaml` from `deploy/k8s/kustomization.yaml` (or set `enable_keycloak = false` / `oidc_issuer` in cloud Terraform templates), and configure:
  - `AUTH_MODE: "oidc"`
  - `OIDC_ISSUER`: HTTPS issuer URL reachable from `tugantry-backend` (e.g., `https://sso.example.com/realms/team`)
  - `OIDC_PUBLIC_ISSUER` (optional): Browser-facing issuer URL if internal DNS differs from external ingress (same realm path)
  - `OIDC_CLIENT_ID`: e.g. `tugantry`
  - `OIDC_REDIRECT_URL`: `https://tugantry.example.com/api/v1/auth/callback`
  - `OIDC_REQUIRED_ROLE` (optional): restrict sign-in to a specific role/group claim
  - `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS` (optional): designate platform administrators via an IdP role/group claim or comma-separated usernames/emails/subjects
  - `OIDC_CA_FILE` (optional): path to a mounted PEM CA bundle when trusting a private enterprise CA or self-signed IP HTTPS cert
  - `OIDC_INTERNAL_ADDR` (optional): `host:port` cluster dial override (e.g. `apisix-gateway.ingress-apisix.svc:443`) while preserving TLS certificate/host verification
  - `OIDC_CLIENT_SECRET`: mount via `tugantry-oidc-secrets#client-secret` in [deploy/k8s/backend.yaml](../../deploy/k8s/backend.yaml)

- **Path B — No External SSO Yet (Bundled Keycloak in `deploy/k8s/keycloak.yaml`)**:
  [deploy/k8s/keycloak.yaml](../../deploy/k8s/keycloak.yaml) deploys Keycloak 26 sharing TuGantry's PostgreSQL database under a dedicated schema (`keycloak`), exposed at `/auth` through APISIX Ingress:
  - Pre-imports the `tugantry` realm (`offline_access`, PKCE `S256`, `roles` mapper, `tugantry-user` default role, `tugantry-admin` admin role, and initial `admin` user).
  - Manage employees, passwords, and MFA natively in Keycloak Admin Console (`/auth/admin`, bootstrap user `kcadmin`) instead of maintaining user tables inside TuGantry.

### 2.4 S3 / OSS / MinIO / Volcengine TOS Object Storage

For Semantic Image/Video Library and large media assets in multi-replica deployments, enable `VIDEO_OBJECT_MODE=s3` (`backend/internal/videoobjects/s3.go`):

- Non-secret settings in `configmap.yaml` / `backend.yaml`:
  - `VIDEO_OBJECT_MODE: "s3"`
  - `VIDEO_OBJECT_ENDPOINT`: Internal VPC HTTPS S3 endpoint (e.g., `https://minio.example.internal:9000` or `https://oss-cn-shanghai-internal.aliyuncs.com` / `https://tos-s3-cn-shanghai.ivolces.com` / `https://cos-internal.ap-shanghai.tencentcos.cn`)
  - `VIDEO_OBJECT_REGION`: e.g., `us-east-1` / `cn-shanghai` / `ap-shanghai`
  - `VIDEO_OBJECT_BUCKET`: target bucket name
  - `VIDEO_OBJECT_PREFIX`: environment prefix (e.g., `prod/videos`)
  - `VIDEO_OBJECT_PATH_STYLE`: `"true"` for MinIO / Ceph RGW, `"false"` for virtual-hosted OSS / TOS / COS / AWS S3
- Credentials (`VIDEO_OBJECT_ACCESS_KEY`, `VIDEO_OBJECT_SECRET_KEY`): mount from `tugantry-s3-secrets`, scoped strictly to `Get/Put/Delete` under the environment prefix.

### 2.5 APISIX Unified Gateway (North-South + East-West)

Apache APISIX serves three complementary roles around TuGantry:

1. **North-South Web & Streaming Ingress**:
   - Route `/api` -> `tugantry-backend:8080` and `/` -> `tugantry-frontend:3000`.
   - Disable proxy response buffering (`proxy_buffering = off`) and raise read/send timeouts (`3600s`) so SSE turn streams and long-running file downloads never truncate.
   - Apply rate limiting (`limit-req` / `limit-count`) on unauthenticated Device Flow endpoints (`/api/v1/connectors/device-authorizations`, `/api/v1/connectors/device-token`).
2. **Local Computer Connector FRP Stream (`TCP 7000`)**:
   - Deploy [deploy/k8s/connector-frps.yaml](../../deploy/k8s/connector-frps.yaml) + [deploy/k8s/network-policy.yaml](../../deploy/k8s/network-policy.yaml).
   - Configure an APISIX L4 Stream Route listening on TCP `7000` -> `tugantry-connector-frps-control:30700` (with health checks).
   - **Critical security rule**: never expose capability ports `24000–24999` through APISIX or LoadBalancers—only `tugantry-backend` dials those ports inside the cluster.
   - Enable and configure public host, TLS CA PEM, FRP Plugin Token, and desktop download URLs either via env vars or dynamically in Web UI **SKILLS -> Local Computer**.
3. **East-West LLM & External/Internal API Broker**:
   - By default `deploy/k8s/litellm.yaml` deploys an in-cluster **LiteLLM Proxy** (`http://tugantry-litellm:4000/v1`, `LITELLM_ADMIN_KEY`) for per-user Virtual Keys and 30-day usage telemetry; if your organization already operates a centralized LiteLLM Gateway behind APISIX, disable the bundled Deployment and point `LLM_BASE_URL` / `LITELLM_ADMIN_KEY` at it.
   - Route external HTTP integrations (`Zhihu MCP`, `MiniMax Image/H3`, `Hunyuan 3D`, `Tencent Web Search`, and `video-index-worker`'s `Volcengine Ark`) cleanly through an APISIX Egress Gateway using [deploy/k8s/apisix-egress.example.yaml](../../deploy/k8s/apisix-egress.example.yaml) for domain allowlisting, `match.hosts` internal host isolation, `key-auth` (`APISIX_EGRESS_KEY` from `tugantry-egress-secrets`, with `hide_credentials: true`), `limit-req` per-consumer rate limiting, `retries: 0`, and central audit logs (`ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true`). Using `APISIX_EGRESS_KEY` authenticates only the cluster-internal hop without falsely marking integrations as authorized in the Web UI. Employee Pods stay free of API secrets while streaming large generated assets directly into their `/workspace` PVCs.
   - Expose internal enterprise microservices cleanly behind APISIX (`jwt-auth` / API key / ACL plugins), connect isolated ToolWorkers to those APISIX endpoints, and register them declaratively via `TUGANTRY_PLUGINS_FILE` ([Plugin Integration Guide](plugins.md)) so Agent Runtime Pods never hold upstream secrets.

---

## Security & Pre-Flight Verification

Run repository invariant and RBAC checks before applying custom Kustomize overlays:

```bash
scripts/verify-vat-rbac.sh deploy/k8s/rbac.yaml
python3 scripts/lint-agent-invariants.py
kubectl apply --dry-run=client -k deploy/k8s/
```
