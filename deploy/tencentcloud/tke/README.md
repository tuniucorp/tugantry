# TuGantry 腾讯云 TKE 生产部署编排模板 (OpenTofu / Terraform + APISIX + CBS CSI)

**简体中文** | [English](README.en.md)

本目录提供一套与大模型密钥**完全解耦**的腾讯云 **TKE（Tencent Kubernetes Engine）** 基础设施与 Kubernetes 一键编排方案，自动拉起多租户独立 `ReadWriteOnce` PVC、**Apache APISIX** 统一网关、**腾讯云 COS（S3 兼容）** 最小权限对象存储，以及可选的 **TencentDB for PostgreSQL** 与 **TCR 企业版私有镜像仓库**。

大模型凭证（`DEEPSEEK_API_KEY` / `LLM_API_KEY` / `LITELLM_API_KEY`）不与腾讯云 `TENCENTCLOUD_SECRET_ID` / `TENCENTCLOUD_SECRET_KEY` 绑定，可在 `terraform.tfvars` 预配置，或在部署完成后直接在 Web UI 中引导填入。

---

## 架构与模块说明

1. **网络底座（`vpc.tf`）**：
   - 独立 VPC（默认 `10.16.0.0/16`）、1 个公网子网、多可用区私有子网（`local.zones`）以及标准 NAT 网关 + EIP。
   - 独立节点/内网安全组与可控 `kube-apiserver` 公网访问安全组（`api_server_public_cidrs`）。
2. **TKE 集群与多租户 CBS 存储（`tke.tf`、`k8s/`）**：
   - 托管集群（`MANAGED_CLUSTER`，`containerd`，支持 `GR` 与 `VPC-CNI`）及支持自动回退机型列表的节点池（`SA2.LARGE16` 起步，显式设置 `delete_keep_instance = false` 防止销毁残留 CVM）。
   - 生成 `Retain` 回收策略的 CBS CSI `StorageClass`（`tugantry-cbs-retain`，`provisioner: com.tencent.cloud.csi.cbs`、`diskType: CLOUD_SSD`、`diskChargeType: POSTPAID_BY_HOUR`、`WaitForFirstConsumer`）、可选 `VolumeSnapshotClass`（`tugantry-cbs-snapshot`），以及默认节点镜像预热守护进程集（`tugantry-runtime-image-cache`，可通过 `enable_runtime_image_cache = false` 关闭）。
3. **APISIX 统一入口网关（`render.tf`、`deploy.sh`）**：
   - 通过 Helm 部署 **Apache APISIX**（`ingressClassName: apisix`）并自动拉起腾讯云公网 CLB（`service.kubernetes.io/qcloud-loadbalancer-internet-charge-type: TRAFFIC_POSTPAID_BY_HOUR`）。
   - 支持两种 HTTPS 方式：绑定已备案域名与证书 Secret（`tugantry_host` + `ingress_tls_secret_name`），或测试/内网环境开启 `enable_self_signed_https = true`（`deploy.sh` 自动为 CLB 公网 IP 签发含 IP SAN 的本地自签 CA 与服务端证书，自动配置 APISIX `fallbackSNI`、`COOKIE_SECURE=true`，并按需启用 `:80 -> :443` 跳转；中国大陆正式对外公开服务仍请使用已备案域名与权威 CA 证书）。
   - 可选 APISIX 统一出口代理（`enable_apisix_egress = true`）：自动渲染 `/egress/{zhihu,minimax,hunyuan-3d,tencent-web-search,volc-ark}` 路由、`match.hosts` 内部主机隔离、`key-auth`（自动生成 `tugantry-egress-secrets` / `APISIX_EGRESS_KEY`）、`retries: 0` 与域名白名单审计。
4. **COS 对象存储与最小权限隔离（`cos.tf`）**：
   - 自动创建私有 **COS** 存储桶（`AES256` 加密）与仅限该桶读写的 API 子账号（禁止控制台登录），注入 `tugantry-s3-secrets`。
   - 默认通过同地域 VPC 内网 HTTPS S3 端点（`https://cos-internal.<region>.tencentcos.cn`）及 Virtual-Hosted 风格（`VIDEO_OBJECT_PATH_STYLE=false`）访问，免公网流量费且满足腾讯云新建桶策略。
5. **可选托管数据库与镜像仓库（`database.tf`、`tcr.tf`）**：
   - `enable_managed_postgres = true`：在 VPC 内创建 **TencentDB for PostgreSQL**，自动替代集群内置单副本 Postgres StatefulSet。
   - `enable_managed_cr = true`：创建 **TCR 企业版** 实例与 VPC 内网 DNS 解析绑定（`tencentcloud_tcr_vpc_attachment`），预创建 5 个核心镜像仓库并自动向 TuGantry Pod 及动态 Runtime `ServiceAccount`（`tugantry-runtime`、`tugantry-browser`）注入 `tugantry-tcr-pull` 拉取凭证。
6. **默认 SSO 单点登录（`auth_mode = "oidc"`）**：
   - **接入企业已有 SSO**：填写标准 OIDC 参数（`oidc_issuer`、`oidc_client_id`、`oidc_client_secret`、`oidc_admin_role`、`oidc_admin_users` 及可选 `oidc_ca_pem`）；一旦设置 `oidc_issuer`，模板会自动跳过内置 Keycloak。
   - **无现成 SSO 时内置 Keycloak（`enable_keycloak = true`）**：当 `oidc_issuer` 留空时自动部署 **Keycloak 26**（复用 PostgreSQL `schema=keycloak`），挂载至 APISIX `/auth` 路径并导入 `tugantry` Realm，自动随机生成初始员工 `admin` 密码（`tofu output -raw initial_admin_password`）与 Keycloak 后台 `kcadmin` 密码（`tofu output -raw keycloak_admin_password`），同时通过 `OIDC_INTERNAL_ADDR` 与 `tugantry-oidc-ca` 完成集群内闭环 HTTPS 校验。
7. **默认内置 LiteLLM Proxy 网关（`enable_litellm = true`）**：
   - 自动部署 `tugantry-litellm`（`ghcr.io/berriai/litellm:v1.114.2`），并在同一 PostgreSQL 实例中通过独立 Schema（`schema=litellm`）完成 Prisma 建表，兼容内置 Postgres 与 **TencentDB for PostgreSQL**（无需 `CREATEDB` 权限）。
   - 上游模型 API Key 仅存放在 `tugantry-litellm-secrets`（或在 PostgreSQL 中由 LiteLLM 加密存储），控制面为每位用户动态签发隔离 Virtual Key 并展示 30 天用量与缓存命中统计；若部署时未预设 `TF_VAR_llm_api_key`，管理员可通过 Web 首次 Onboarding 引导页面在线配置并随时更新模型密钥；若集群拉取 `ghcr.io` 较慢可覆写 `litellm_image` 至 TCR 或国内镜像源，若需直连 DeepSeek 或接入已有外部网关可设 `enable_litellm = false`。
7. **生产安全加固**：
   - 当 `auth_mode = "builtin"` 时，自动预生成高强度初始 `admin-password` 并写入 `tugantry-backend-secrets`，防止公网 CLB 暴露后被首位访客抢占管理员初始化。

---

## 前置依赖

- [OpenTofu](https://opentofu.org/) >= 1.5（或 Terraform >= 1.5）
- `kubectl` >= 1.26
- `helm` >= 3.12（当 `enable_apisix_gateway = true` 时需要）
- `python3`（用于执行 `scripts/lint-agent-invariants.py`）
- 具备 VPC、CVM/AS、TKE、COS、CAM（及按需 PG/TCR）权限的腾讯云凭证：

```bash
export TENCENTCLOUD_SECRET_ID="your-secret-id"
export TENCENTCLOUD_SECRET_KEY="your-secret-key"
```

---

## 快速上手

1. 复制并修改变量配置（`terraform.tfvars` 已被 `.gitignore` 忽略，切勿提交到仓库）：

```bash
cd deploy/tencentcloud/tke
cp terraform.tfvars.example terraform.tfvars
# 按需修改 region、api_server_public_cidrs、tugantry_host 或开启托管 PG / TCR
```

2. 预览执行计划（可选）：

```bash
./deploy.sh --plan
```

3. 一键拉起基础设施并部署 TuGantry：

```bash
./deploy.sh
```

部署完成后查看访问地址、SSO 初始凭证与有效 LLM 网关地址：

```bash
tofu -chdir=deploy/tencentcloud/tke output -raw public_url
tofu -chdir=deploy/tencentcloud/tke output -raw initial_admin_password
tofu -chdir=deploy/tencentcloud/tke output -raw keycloak_admin_url
tofu -chdir=deploy/tencentcloud/tke output -raw keycloak_admin_password
tofu -chdir=deploy/tencentcloud/tke output -raw litellm_gateway_url
```

4. 仅重新渲染并应用 Kubernetes 资源（不重建云基础设施）：

```bash
./deploy.sh --k8s-only
# 可选：在不改动 TuGantry 核心清单的前提下叠加外部扩展插件层：
# ./deploy.sh --k8s-only --extension-dir ../../../examples/enterprise-extension/deploy/k8s --extension-image-registry <tcr-registry>/tugantry --extension-image-tag latest
```

---

## 使用托管 TCR 私有仓库（`enable_managed_cr = true`）

如果集群节点拉取 `ghcr.io/tugantry` 受限，可启用内置 TCR：

1. 在 `terraform.tfvars` 开启：

```hcl
enable_managed_cr          = true
cr_public_endpoint_enabled = true
cr_public_access_cidrs     = ["<你的构建机公网IP>/32"]
```

2. 先执行部署创建实例后，使用输出命令登录并推送根目录构建的 `linux/amd64` 镜像（构建命令见 [Kubernetes 部署指南](../../../docs/kubernetes-deployment.md)；若节点访问 GHCR 受限，也可把 `ghcr.io/berriai/litellm:v1.114.2` 一并转存到 TCR 并设置 `litellm_image`），集群内 Pod 与动态员工 Runtime 会通过 VPC 内网域名拉取镜像。

---

## 仅安装独立 CBS StorageClass（`deploy/tencentcloud/tke/k8s/`）

如果你已有启用 `cbs` CSI 插件的 TKE 集群，可直接应用独立存储类清单：

```bash
kubectl apply -k deploy/tencentcloud/tke/k8s/
# 如集群已安装 CSI Snapshot CRD，可额外应用快照类：
kubectl apply -f deploy/tencentcloud/tke/k8s/storage-snapshot.yaml
```

随后在 [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml) 设置 `RUNTIME_STORAGE_CLASS: "tugantry-cbs-retain"` 即可。

---

## 清理与回收

请务必使用 `./deploy.sh --destroy` 进行回收：脚本会先卸载 Helm APISIX 释放由 CCM 动态创建的公网 CLB，再执行 `tofu destroy`，避免 CLB 残留阻塞 VPC 与安全组销毁：

```bash
./deploy.sh --destroy
```

若启用了 `delete_protection_enabled = true`，销毁前请先在 `terraform.tfvars` 将其改回 `false` 并 `apply`。
