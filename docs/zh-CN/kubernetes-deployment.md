# Kubernetes 多租户 PVC 部署与开源基础设施接入指南

[English](../kubernetes-deployment.md) | **简体中文**

**TuGantry** 同时支持本地源码混合调试与 Kubernetes 核心生产架构：
- **本地源码混合开发（`make dev-pi` / `docker-compose.pi.yml`）**：本地源码运行 Backend/Frontend + 容器化 Pi/Codex Runtime 进行开发联调（见 [开发与测试指南](development.md)）。
- **核心生产架构（`deploy/k8s/`，推荐）**：基于 Kubernetes 动态拉起**每用户独立 Pod + 独立 PVC**，并配合企业已有的 **PostgreSQL、Harbor、SSO（OIDC）、OSS/MinIO 对象存储、APISIX 网关与 LiteLLM** 构建完整的零信任企业智能体平台。

本文**优先带你把最核心的 Kubernetes 多租户独立 PVC 环境跑通（第一部分）**，随后再逐步接入各类外部生产基础设施（第二部分）。

---

## 第一部分（最高优先级）：Kubernetes 多租户独立 PVC 跑通

### 1.1 多租户隔离原理

当 Backend 启用 `RUNTIME_MODE=kubernetes` 时：
1. 控制面（`tugantry-backend` Deployment + PostgreSQL）统一管理用户会话、模型密钥、Git 代理和插件鉴权边界。
2. 每个用户首次进入项目或发起任务时，Backend 在指定 Namespace 自动为其创建：
   - 专属 **StatefulSet**（固定使用 `ServiceAccount: tugantry-runtime`、`automountServiceAccountToken: false`、非 root UID/FSGroup `10001`、只读根文件系统 `readOnlyRootFilesystem: true`），内含 `pi-agent`（或 `codex`）与 `file-browser` 两个容器；
   - 专属 **`10Gi` `ReadWriteOnce` PVC**（`workspace`），挂载在容器 `/workspace`，每个用户的项目源码、工作区文件与 Git Worktree 物理隔离；
   - 专属 **Secret**（`tugantry-model-<principal>`），只下发该用户隔离的内部回调 Token 与模型配置。
3. 用户空闲超时后，Backend 自动将 StatefulSet 缩容到 `0` 释放 CPU/内存并**保留 PVC**，下次打开任务自动毫秒级唤醒恢复；若启用可选 `tugantry-storage-controller`，还支持冷 PVC 通过 CSI `VolumeSnapshot` 自动归档并在登录时按需还原。

### 1.2 集群前置条件

- Kubernetes `1.26+` 集群及 Ingress / Gateway API 控制器（推荐 **Apache APISIX**；也兼容 Envoy Gateway、Traefik 或云厂商 ALB）。
- 集群具备支持 **`ReadWriteOnce`** 且兼容 `fsGroup: 10001` 权限自动赋权的 `StorageClass`（如 `local-path`、Ceph RBD、OpenEBS、阿里云云盘、火山云盘或 AWS EBS）。若集群没有设置默认 StorageClass，请在 `deploy/k8s/configmap.yaml` 中显式填写 `RUNTIME_STORAGE_CLASS`。
- 若使用**火山引擎 VKE**，可直接使用模型解耦的 Terraform + Kustomize 编排模板：[deploy/volcengine/vke/README.zh-CN.md](../../deploy/volcengine/vke/README.zh-CN.md)（用云 `AK/SK` 自动拉起 VPC、NAT、VKE、`tugantry-ebs-retain` 存储类、最小权限 TOS 密钥及可选 RDS，大模型保持独立配置）。
- 若使用**腾讯云 TKE**，可直接使用模型解耦的 Terraform + Kustomize 编排模板：[deploy/tencentcloud/tke/README.zh-CN.md](../../deploy/tencentcloud/tke/README.zh-CN.md)（自动拉起 VPC、NAT、TKE、`tugantry-cbs-retain` 存储类、最小权限 COS 密钥及可选 TencentDB PostgreSQL / TCR，大模型保持独立配置）。

### 1.3 构建并推送核心镜像

`RUNTIME_MODE=kubernetes` 需要以下 5 个自构建镜像（以及 `filebrowser/filebrowser:v2.63.18` 与默认内置 LiteLLM 代理使用的 `ghcr.io/berriai/litellm:v1.114.2`，均支持转存至内部 Harbor/CR）。可通过 GitHub Actions（[release-images.yml](../../.github/workflows/release-images.yml)）自动发布到 GHCR，或在仓库根目录手动执行构建推送（加上 `--platform linux/amd64` 以兼容在 Apple Silicon Mac 上为 x86_64 节点打包）：

```bash
export REGISTRY=harbor.example.com/tugantry   # 替换为你的镜像仓库或 GHCR / 火山 CR 前缀
export TAG=v0.1.0                            # 生产建议固定语义化版本标签

./scripts/prepare-frontend-build-context.sh

docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-backend:${TAG} backend/ --push
docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-frontend:${TAG} frontend/ --push
docker buildx build --platform linux/amd64 --build-arg RUNTIME_ENGINE=pi -t ${REGISTRY}/tugantry-runtime-pi:${TAG} -f runtime/Dockerfile . --push
docker buildx build --platform linux/amd64 --build-arg RUNTIME_ENGINE=codex -t ${REGISTRY}/tugantry-runtime-codex:${TAG} -f runtime/Dockerfile . --push
docker buildx build --platform linux/amd64 -t ${REGISTRY}/tugantry-browser:${TAG} -f browser/Dockerfile . --push
```

### 1.4 准备配置与密钥

1. 复制密钥模板并填入真实密钥、数据库密码及 LiteLLM / 上游模型凭证：

```bash
cp deploy/k8s/secret.example.yaml deploy/k8s/secret.yaml
# 编辑 deploy/k8s/secret.yaml：
# - 替换 session-secret 与 bridge-token（至少 32 位随机字符）与强密码 admin-password
# - 确保 database-url 密码与 POSTGRES_PASSWORD 一致
# - tugantry-litellm-secrets：配置 >=16 位 master-key、带 ?schema=litellm 的 database-url 及 upstream-api-key
# - 使用默认内置 LiteLLM 时将 tugantry-model-secrets 各键留空 ""，保证员工 Pod 仅拿隔离虚拟 Key
```

2. 编辑 [deploy/k8s/configmap.yaml](../../deploy/k8s/configmap.yaml)：
   - 默认清单已接入内置 `tugantry-litellm`（`LLM_PROVIDER=litellm`、`LLM_BASE_URL=http://tugantry-litellm:4000/v1`、`ALLOW_PRIVATE_LLM_ENDPOINTS=true`、`LITELLM_USER_PREFIX=tugantry`）。若需改为直连 DeepSeek 或外部既有网关，可从 `kustomization.yaml` 移除 `litellm.yaml`、按需移除 `LITELLM_ADMIN_KEY`、修改 `LLM_PROVIDER`/`LLM_BASE_URL` 并改填 `tugantry-model-secrets`。
   - 将 `PUBLIC_URL` 与 `FRONTEND_URL` 改为实际 Ingress 域名（如 `https://tugantry.example.com`）；
   - 如需指定存储类，填写 `RUNTIME_STORAGE_CLASS`；
   - 保持 `BACKEND_SERVICE_NAME: "tugantry-backend"` 与 [deploy/k8s/backend.yaml](../../deploy/k8s/backend.yaml) 中的 Service 名称一致；
   - 将 `PI_RUNTIME_IMAGE`、`CODEX_RUNTIME_IMAGE`、`BROWSER_IMAGE` 及（可选）`FILE_BROWSER_IMAGE` 替换为你的镜像地址，并在 [deploy/k8s/kustomization.yaml](../../deploy/k8s/kustomization.yaml) `images:` 中覆写控制面及预热/可选镜像地址（含镜像同步后的 `ghcr.io/berriai/litellm` 以及 `runtime-image-cache.yaml` 中的运行时镜像）；若不需要节点预拉取，可从 `kustomization.yaml` 中移除 `- runtime-image-cache.yaml`。
3. 修改 [deploy/k8s/ingress.yaml](../../deploy/k8s/ingress.yaml) 中的域名。

### 1.5 部署并验收多租户 PVC 隔离

```bash
kubectl apply -f deploy/k8s/namespace.yaml
kubectl apply -f deploy/k8s/secret.yaml
kubectl apply -k deploy/k8s/

kubectl -n tugantry get pods,svc,pvc
```

多租户实测验收步骤：
1. 浏览器访问 `https://tugantry.example.com`，初始化管理员账号并在 **设置 → 成员管理** 中新建两个用户（例如 `alice` 与 `bob`）。
2. 先用 `alice` 登录并新建任务发送一条对话，查看集群内动态拉起的资源：

```bash
kubectl -n tugantry get sts,pods,pvc,secrets -l app.kubernetes.io/part-of=tugantry
```

你会观察到系统自动为 `alice` 创建了独立 StatefulSet、状态为 `Bound` 的专属 `10Gi` `workspace` PVC，以及绑定了 `tugantry-runtime` ServiceAccount 的双容器 Pod（`pi-agent` + `file-browser`）。
3. 再换另一个浏览器/无痕窗口用 `bob` 登录并新建任务，确认集群内创建了**第二个完全独立**的 StatefulSet 和第二个独立 PVC，两个用户的 `/workspace` 目录和会话文件彻底隔离。

可选安全加固与冷存储生命周期：
- 若集群 CNI 支持 `NetworkPolicy`（Calico / Cilium），可应用基础隔离策略：`kubectl apply -f deploy/k8s/network-policy.yaml`。
- 若需要长期不活跃用户 PVC 自动转 CSI 快照归档释放块存储配额，将 `configmap.yaml` 的 `RUNTIME_STORAGE_LIFECYCLE_ENABLED` 改为 `"true"`，在 [deploy/k8s/storage-controller.yaml](../../deploy/k8s/storage-controller.yaml) 配置集群对应的 `RUNTIME_SNAPSHOT_CLASS`，然后执行 `kubectl apply -f deploy/k8s/storage-controller.yaml`。

---

## 第二部分：分步接入企业已有开源基础设施

核心 K8s 多租户跑通后，可按需逐步把内置占位组件切换为你现有的生产级基础设施。

### 2.1 接入 Harbor 私有镜像仓库

由于每个用户的 Runtime Pod 与临时 Browser Pod 都是由 `tugantry-backend` 动态创建的，拉取凭证应直接绑定到 ServiceAccount 上：

1. 在 `tugantry` 命名空间创建 Harbor Pull Secret：

```bash
kubectl -n tugantry create secret docker-registry harbor-pull-secret \
  --docker-server=harbor.example.com \
  --docker-username='<robot-account>' \
  --docker-password='<robot-token>'
```

2. 取消注释 [deploy/k8s/rbac.yaml](../../deploy/k8s/rbac.yaml) 中四个 ServiceAccount（`tugantry-backend`、`tugantry-runtime`、`tugantry-browser`、`tugantry-storage-controller`）下的 `imagePullSecrets: [{ name: harbor-pull-secret }]`（以及 `runtime-image-cache.yaml` / `backend.yaml` / `frontend.yaml` 的对应项），执行 `kubectl apply -k deploy/k8s/`。
3. 若企业内网无法直连公网软件源，可在构建各镜像时传入 `--build-arg GOPROXY=...`、`NPM_REGISTRY=...`、`PIP_INDEX_URL=...`、`DEBIAN_MIRROR=...` 指向企业内部代理仓库。

### 2.2 接入外部高可用 PostgreSQL

将内置单副本 `postgres.yaml` 切换为企业外部 HA PostgreSQL 16+（或云 RDS）：

1. 在 `tugantry-backend-secrets` 的 `database-url` 中填写带完整证书校验的连接串：
   `postgresql://<user>:<password>@pg-ha.example.internal:5432/tugantry?sslmode=verify-full`；同时更新 `tugantry-litellm-secrets#database-url` 并保留 `&schema=litellm`（使 LiteLLM 的 Prisma 表与 TuGantry 主库隔离在独立 Schema 内，无需 `CREATEDB` 权限）。
2. 在 `deploy/k8s/configmap.yaml` 中将 `PG_RELAX_SSL` 设为 `"false"`（若使用私有 CA 签发的 Postgres 证书，通过 ConfigMap/Volume 挂载并配置 `SSL_CERT_FILE`）。
3. 从 `deploy/k8s/kustomization.yaml` 中移除 `- postgres.yaml`。
4. 若需要把早期 Docker Compose 单机版 SQLite 数据迁入 PostgreSQL，可直接运行打包在 `tugantry-backend` 镜像内的 `/migrate-control-db`（源码位于 `backend/cmd/migrate-control-db`）。

### 2.3 接入企业 SSO（OIDC — 自有 IdP 或内置 Keycloak）

Kubernetes 清单与云厂商模板默认启用 `AUTH_MODE: "oidc"`，提供两条认证路径：

- **方案一：接入企业已有 SSO（Keycloak / Authelia / Dex / Okta 等标准 OIDC）**：
  在企业 IdP 中创建一个 Confidential Client：
  - **Valid Redirect URIs**：`https://tugantry.example.com/api/v1/auth/callback`
  - **Post Logout Redirect URIs**：`https://tugantry.example.com`
  - **Scopes**：`openid profile email offline_access`（如需角色准入或管理员识别，请包含 `roles` 或 `groups` Claim）
  随后在 `deploy/k8s/kustomization.yaml` 移除 `- keycloak.yaml`（或在云端 Terraform 中填写 `oidc_issuer` / 设置 `enable_keycloak = false`），更新以下配置：
  - `AUTH_MODE: "oidc"`
  - `OIDC_ISSUER`：Backend 可直接访问的 Issuer 地址（如 `https://sso.example.com/realms/team`）
  - `OIDC_PUBLIC_ISSUER`（可选）：当集群内后端访问地址与浏览器公网访问域名不一致时单独配置（同 Realm 路径）
  - `OIDC_CLIENT_ID`：例如 `tugantry`
  - `OIDC_REDIRECT_URL`：`https://tugantry.example.com/api/v1/auth/callback`
  - `OIDC_REQUIRED_ROLE`（可选）：仅允许持有指定角色/用户组的用户登录
  - `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS`（可选）：通过 IdP 角色/用户组或逗号分隔的用户名、邮箱、`sub` 指定 TuGantry 平台管理员
  - `OIDC_CA_FILE`（可选）：私有 CA 或测试自签 HTTPS 证书的挂载 PEM 文件路径
  - `OIDC_INTERNAL_ADDR`（可选）：集群内直连网关地址（如 `apisix-gateway.ingress-apisix.svc:443`），在保持严格 TLS 证书/IP SAN 校验的同时绕开公网 CLB 回环限制
  - `OIDC_CLIENT_SECRET`：通过 `tugantry-oidc-secrets#client-secret` 挂载注入 `tugantry-backend`。

- **方案二：暂无现成 SSO（默认启用内置 [deploy/k8s/keycloak.yaml](../../deploy/k8s/keycloak.yaml)）**：
  内置 Keycloak 26 自动复用现有 PostgreSQL 实例（独立 Schema `keycloak`），并通过 APISIX `/auth` 统一路径暴露：
  - 自动导入 `tugantry` Realm（开启 PKCE `S256`、`offline_access`、`roles` Mapper、`tugantry-user` 默认角色、`tugantry-admin` 管理员角色及初始 `admin` 账号）。
  - 后续员工账号新增、禁用、重置密码等用户生命周期管理统一在 Keycloak 管理控制台（`/auth/admin`，管理员账号 `kcadmin`）完成。

### 2.4 接入 OSS / MinIO / TOS / S3 兼容对象存储

在多副本集群部署下启用媒体资产、语义图库/视频库持久存储时，切换为 `VIDEO_OBJECT_MODE=s3`（实现基于 `aws-sdk-go-v2`，位于 `backend/internal/videoobjects/s3.go`）：

- 在 `configmap.yaml` / `backend.yaml` 配置：
  - `VIDEO_OBJECT_MODE: "s3"`
  - `VIDEO_OBJECT_ENDPOINT`：优先填同地域 VPC 内网 HTTPS 地址（如 `https://minio.example.internal:9000`、`https://oss-cn-shanghai-internal.aliyuncs.com`、`https://tos-s3-cn-shanghai.ivolces.com` 或 `https://cos-internal.ap-shanghai.tencentcos.cn`）
  - `VIDEO_OBJECT_REGION`：`us-east-1` / `cn-shanghai` / `ap-shanghai` 等
  - `VIDEO_OBJECT_BUCKET` 与 `VIDEO_OBJECT_PREFIX`（环境前缀隔离，如 `prod/videos`）
  - `VIDEO_OBJECT_PATH_STYLE`：MinIO / Ceph RGW 设为 `"true"`；阿里云 OSS / 火山 TOS / 腾讯云 COS / AWS S3 设为 `"false"`
- 将仅含目标前缀 `Get/Put/Delete` 权限的 `VIDEO_OBJECT_ACCESS_KEY` 与 `VIDEO_OBJECT_SECRET_KEY` 通过 `tugantry-s3-secrets` 只挂载给 Backend，严禁进入 Agent Runtime。

### 2.5 接入 APISIX 统一网关（南北向 + 东西向）

在企业架构中，**APISIX** 承担了 TuGantry 周边最关键的三条流量治理链路：

1. **南北向 Web 与 SSE 流式网关**：
   - 将 `/api/*` 代理至 `tugantry-backend:8080`，`/*` 代理至 `tugantry-frontend:3000`；
   - 对 SSE 长连接关闭代理缓冲（`proxy_buffering = off`）并调大读写超时（推荐 `3600s`），避免长任务流式输出中途断开；
   - 对未鉴权的连接器配对接口（`/api/v1/connectors/device-authorizations`、`/api/v1/connectors/device-token`）配置独立限流插件（如 `limit-req`）。
2. **本地电脑连接器 FRP 隧道接入（TCP `7000`）**：
   - 应用 [deploy/k8s/connector-frps.yaml](../../deploy/k8s/connector-frps.yaml) 与 [deploy/k8s/network-policy.yaml](../../deploy/k8s/network-policy.yaml)；
   - 在 APISIX 开启 Stream Proxy，仅将 **TCP 7000** 端口转发至集群的 `tugantry-connector-frps-control:30700`（NodePort）；
   - **安全红线**：`24000–24999` Capability 隧道端口段严禁通过 APISIX 或公网负载均衡暴露，只允许集群内 `tugantry-backend` 访问；随后可在 Web UI **SKILLS 配置 → 本地电脑使用** 填入公网域名、CA 证书、Plugin Token 与客户端下载地址即可启用。
3. **东西向大模型、外部 API 出口与企业内部服务收口**：
   - 集群内已通过 [deploy/k8s/litellm.yaml](../../deploy/k8s/litellm.yaml) 默认拉起 **LiteLLM Proxy**（`http://tugantry-litellm:4000/v1`、`LITELLM_ADMIN_KEY`）为每位员工 Pod 签发独立虚拟 Key 与用量统计；若企业已有部署在 APISIX 后方的集中 LiteLLM Gateway，可停用内置部署并直接将 `LLM_BASE_URL` / `LITELLM_ADMIN_KEY` 指向它；
   - 知乎 MCP、MiniMax 图文/视频、混元生 3D、腾讯联网搜索以及 `video-index-worker` 调用的火山方舟可参考 [deploy/k8s/apisix-egress.example.yaml](../../deploy/k8s/apisix-egress.example.yaml) 将出口统一收口至 APISIX，实现域名白名单、内部 `match.hosts` 隔离、`key-auth`（由 `tugantry-egress-secrets` 挂载集群内 `APISIX_EGRESS_KEY` 并开启 `hide_credentials: true`）、基于 Consumer 的 `limit-req` 限流、`retries: 0` 防重复扣费以及集中审计（开启 `ALLOW_PRIVATE_INTEGRATION_ENDPOINTS=true`）；其中 `APISIX_EGRESS_KEY` 仅鉴权集群内网关跳，不会在 Web UI 中误显示为“已授权”。同时生成的图片、视频与 3D 模型由员工 Pod 校验外链后直接流式写入 `/workspace` PVC，密钥永不进入 Pod；
   - 业务系统侧把企业内部 ERP/CRM/数据查询接口接入 APISIX（由 APISIX 统一做密钥注入、审计、限流），再由隔离 Sidecar Worker 通过 [TUGANTRY_PLUGINS_FILE 插件框架](plugins.md) 注册给 TuGantry Agent 调用——这样无论是 APISIX 网关密钥还是业务系统凭证，都不会出现在用户 Runtime Pod 内。

---

## 安全基线与上线前静态校验

在提交自己的 Kustomize 覆盖配置或变更后，建议在部署前运行仓库内置的两项静态安全校验与 Kustomize Dry-Run：

```bash
scripts/verify-vat-rbac.sh deploy/k8s/rbac.yaml
python3 scripts/lint-agent-invariants.py
kubectl apply --dry-run=client -k deploy/k8s/
```
