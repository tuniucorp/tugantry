# 火山引擎 VKE 标准生产版编排模板

**简体中文** | [English](README.en.md)

本目录提供基于 **OpenTofu / Terraform**（`volcengine/volcengine`）的**火山引擎容器服务（VKE）标准生产版**一键基础设施编排与 Kustomize 渲染模板，直接复用并叠加 [deploy/k8s/](../../k8s/kustomization.yaml) 核心多租户架构（`RUNTIME_MODE=kubernetes`）。

**坚持模型与云基建彻底解耦：** 火山云凭证（`VOLCENGINE_ACCESS_KEY` / `VOLCENGINE_SECRET_KEY`）只负责创建云基础设施（VPC、NAT、VKE、云盘 CSI、TOS、可选 RDS）；大模型层（`DeepSeek`、`LiteLLM`、`OpenAI 兼容接口`、`Anthropic`、`OneAPI`、`vLLM`、`Ollama` 等）保持完全独立，不绑定任何云厂商模型。

---

## 1. 创建的资源与架构清单

| 层次 | 火山引擎资源 | 作用说明 |
| --- | --- | --- |
| **网络层** | `volcengine_vpc`、公网子网 + 多可用区 `/20` 私有子网、`volcengine_nat_gateway`、`volcengine_eip_address`、`volcengine_snat_entry`、`volcengine_route_table` | Worker 节点、`VpcCniShared` Pod 与可选 RDS 部署在私有子网，通过 NAT 网关统一访问公网镜像与外部 API |
| **安全层** | `volcengine_security_group`、`volcengine_security_group_rule` | VPC 内网互通 + 可控出网策略 |
| **VKE 集群** | `volcengine_vke_cluster`、自动扩缩容 `volcengine_vke_node_pool`、`volcengine_vke_addon`（`core-dns`、`metrics-server`）、`volcengine_vke_kubeconfig`、`runtime-image-cache` DaemonSet（`enable_runtime_image_cache = true`） | 托管控制面、必选集群 DNS/监控组件（`core-dns` 默认已调优为 `100m/170Mi` 请求以兼容 2 vCPU 节点）、ECS 工作节点池（`100Gi` `ESSD_PL0` 系统盘）及节点运行时镜像预热 |
| **块存储 CSI** | `volcengine_vke_addon`（`csi-ebs`、可选 `snapshot-controller`）+ `StorageClass` `tugantry-ebs-retain` | 为每用户 Runtime Pod 动态挂载 `10Gi` `ReadWriteOnce` 独立云盘 PVC（`Retain` + `WaitForFirstConsumer` 支持多可用区调度） |
| **对象存储** | `volcengine_tos_bucket` + 最小权限 `volcengine_iam_user` / `volcengine_iam_policy` / `volcengine_iam_access_key` | 创建私有 TOS Bucket 与单桶读写子账号密钥，默认走同地域内网端点 `https://tos-s3-<region>.ivolces.com` |
| **数据库** | 默认内置 `postgres.yaml`（挂 EBS PVC）**或**可选 `volcengine_rds_postgresql_instance` | 私有子网控制面 PostgreSQL 16+ 数据库 |
| **身份认证** | 默认 `auth_mode = "oidc"`（对接企业已有 SSO，或默认启用内置 **Keycloak 26** `/auth` 与 `schema=keycloak`） | 支持外部 SSO 与 `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS` 指定管理员；若暂无外部 IdP，自动提供 `/auth/admin`（`kcadmin`）统一管理成员账号 |
| **LLM 网关** | 默认内置 `tugantry-litellm`（`enable_litellm = true`，复用数据库 `?schema=litellm`）**或** `enable_litellm = false` 外部/直连模式 | 上游模型 Key 隔离于 `tugantry-litellm-secrets`，控制面为每位用户动态签发 Virtual Key 与 30 天用量统计 |
| **可选 Worker 与扩展插件** | `enable_workers = true`（[deploy/k8s/workers/](../../k8s/workers/)）、`enable_video_library`、`--extension-dir` | 按需启用通用 Worker（`markitdown`、`chart`、`media`、`ocr-adapter`、`qichacha`、`gcx`、`video-index`、`xiaohongshu`）、基于 TOS 的视频/语义图片库，以及无需改动核心源码的外部扩展插件叠加 |
| **镜像仓库（可选）** | 可选 `volcengine_cr_registry`、`volcengine_cr_vpc_endpoint`、`volcengine_cr_namespace`、`volcengine_cr_repository`（`enable_volcengine_cr = true`） | 与 VKE 同 VPC 内网打通的私有 OCI 仓库（`Micro` 或 `Enterprise`），自动创建平台与 Worker 仓库（及 `cr_additional_repositories`）并注入 `volcengine-cr-pull-secret` |
| **统一网关** | 可选通过 Helm 部署 **Apache APISIX**（无 `etcd` 的 `yaml` 模式 + `apisix-ingress-controller` + 火山公网 CLB）或切换 ALB | 统一承接 Web/SSE（全局关闭 `proxy-buffering`、`BackendTrafficPolicy` `3600s` 超时）、WebSocket、可选 FRP L4 TCP 隧道，以及可选带 `key-auth` 鉴权的 `/egress/*` API 出口中转（`enable_apisix_egress = true`） |

---

## 2. 前置条件

1. **本地工具**：`terraform`（`>= 1.5`）或 `tofu`（OpenTofu）、`kubectl`，以及（当 `install_apisix_helm = true` 时）`helm`。
2. **火山云 IAM 凭证**：具备 VPC、ECS/VKE、NAT/EIP/CLB、TOS、IAM 子账号与策略管理权限（开启 `enable_rds_postgresql = true` 或 `enable_volcengine_cr = true` 时还需对应 RDS / CR 权限）。
3. **容器镜像**：按 [Kubernetes 多租户部署指南](../../../docs/kubernetes-deployment.md) 构建并推送镜像至已有 Harbor、GHCR，或在本模板中设置 `enable_volcengine_cr = true` 自动创建并接入火山引擎容器镜像服务（CR）；如需通过 Jenkins（Kaniko）远程构建推送，可直接复用根目录 [Jenkinsfile](../../../Jenkinsfile) 与 [Jenkins 发布指南](../../jenkins/README.md)。
4. **独立大模型 API Key（支持 Web 首次引导配置）**：默认内置 `tugantry-litellm` 已启用数据库模型存储（`store_model_in_db: true`）。若部署时暂不传入 `TF_VAR_llm_api_key`，首次访问 Web 端会直接弹出 Onboarding 引导管理员配置 DeepSeek / 兼容模型 Key；也可通过 `TF_VAR_llm_api_key` 预先注入 `tugantry-litellm-secrets`（或在 `enable_litellm = false` 时注入 `tugantry-model-secrets`）。

---

## 3. 快速部署

```bash
cd deploy/volcengine/vke
cp terraform.tfvars.example terraform.tfvars
# 按需修改 terraform.tfvars 中的 public_domain、image_registry 及独立模型参数

export VOLCENGINE_ACCESS_KEY="<你的火山云_AK>"
export VOLCENGINE_SECRET_KEY="<你的火山云_SK>"

# 独立传入大模型 API Key（与火山云凭证完全解耦）
export TF_VAR_llm_api_key="<你的_DeepSeek_或兼容模型_API_Key>"

./deploy.sh
```

`./deploy.sh` 会自动完成以下步骤：
1. 执行 `terraform init` / `terraform apply` 拉起 VPC、VKE、TOS 及可选 RDS。
2. 在 git 忽略的 `generated/` 目录生成 `kubeconfig`（`0600`）和 `generated/k8s/secret.yaml`（`0600`）；默认采用 `auth_mode = "oidc"` 并自动启用内置 Keycloak（填写外部 `oidc_issuer` 时自动跳过），随机预生成初始账号密码（`tofu output -raw admin_initial_password`）与 Keycloak 控制台管理员密码（`tofu output -raw keycloak_admin_password`）。
3. 把 `deploy/k8s/*.yaml` 同步进 `generated/k8s/base/`，确保 `kubectl apply -k generated/k8s/` 原生符合 Kustomize 根目录加载规范。
4. 可选通过 Helm 安装带火山 CLB 注解的 **Apache APISIX**（无 `etcd` 模式 + `apisix-ingress-controller`），校验 RBAC 后应用密钥与 Kustomize 清单（含 `BackendTrafficPolicy`）并等待核心组件就绪。

### 分步执行（先拉基础设施、后人工填 Key 或内网发布）

若设为私有 API Server（`cluster_public_access = false`），或暂未传入 `TF_VAR_llm_api_key` 想先拉起集群：

```bash
./deploy.sh --infra-only
# 编辑 generated/k8s/secret.yaml 填入真实大模型 Key / TLS / OIDC 密钥
./deploy.sh --k8s-only
```

---

## 4. 已有 VKE 集群仅补充多租户 EBS 存储类

如果你的企业已有 VKE 集群（已装好 `csi-ebs`），只需直接补充兼容 `deploy/k8s/` 的保留型 EBS StorageClass：

```bash
kubectl apply -k deploy/volcengine/vke/k8s/
# 可选（需集群已安装 snapshot-controller CRD）：
# kubectl apply -f deploy/volcengine/vke/k8s/storage-snapshot.yaml
```

随后在 [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml) 中设置 `RUNTIME_STORAGE_CLASS: "tugantry-ebs-retain"` 即可。

---

## 5. 独立模型配置示例

在 `terraform.tfvars` 中自由切换任意模型接入方式，无需依赖火山云模型服务：

- **默认内置集群 LiteLLM Proxy 网关（推荐，`enable_litellm = true`）**：
  ```hcl
  enable_litellm            = true
  litellm_upstream_model    = "deepseek/deepseek-chat"
  litellm_upstream_base_url = "https://api.deepseek.com/v1"
  llm_model                 = "deepseek-flash"
  llm_models                = "deepseek-flash"
  ```
- **DeepSeek 官方直连（关闭内置 LiteLLM）**：
  ```hcl
  enable_litellm              = false
  llm_provider                = "deepseek"
  llm_base_url                = "https://api.deepseek.com/v1"
  llm_model                   = "deepseek-flash"
  llm_models                  = "deepseek-flash"
  allow_private_llm_endpoints = false
  ```
- **已有外部 LiteLLM / OneAPI / vLLM 网关**：
  ```hcl
  enable_litellm              = false
  llm_provider                = "openai-compatible" # 若接入外部企业 LiteLLM 管理端，可设为 "litellm" 并填写 litellm_admin_key
  llm_base_url                = "https://llm-gateway.example.com/v1"
  llm_model                   = "deepseek-chat"
  llm_models                  = "deepseek-chat"
  allow_private_llm_endpoints = false # 若网关在 VPC 内网可改为 true
  ```

---

## 6. 生产运维注意事项

- **VKE 核心 Add-on（`core-dns`、`metrics-server`、`csi-ebs`）**：通过 OpenAPI / Terraform 创建的 VKE 集群不会自动安装 `core-dns` 与 `metrics-server`，且 VKE 内置的 `core-dns` 默认请求 `2C / 4GiB`（在 `ecs.g3i.large` 等 2 vCPU 节点上会 `Insufficient cpu` 无法调度）。本模板会在部署 `csi-ebs` 之前自动安装 `core-dns`（通过 `coredns_addon_config` 默认设置 `100m/170Mi` 请求、`500m/512Mi` 上限）和 `metrics-server`。如遇地域/版本已预装组件，可设 `install_<addon>_addon = false` 或用 `terraform import` 纳管（`<cluster_id>:<addon_name>`）。
- **租户云盘 Retain 保护**：`tugantry-ebs-retain` 采用 `reclaimPolicy: Retain`，删除 PVC 后底层火山 EBS 卷不会自动销毁（PV 保持 `Released` 状态），需运维确认后再快照归档或释放。
- **域名备案与 HTTPS**：中国大陆地域开放公网 `80`/`443` 服务需使用已完成 ICP 备案的域名，并配置 `ingress_tls_secret_name`（或结合 cert-manager / CLB 证书终止 TLS）。若仅用于内网或无域名纯 CLB IP 临时验证（`public_domain = ""`），可开启 `enable_self_signed_https = true`，由 `deploy.sh` 自动签发带 IP SAN 的本地自签 CA 与服务端证书（生成在 `generated/tls/`）、配置 APISIX `fallbackSNI`、启用 `COOKIE_SECURE=true` 及 `:80 -> :443` 跳转。
- **替换网关**：如果复用企业现有的 **APISIX** 集群或火山 **ALB / Envoy Gateway**，将 `install_apisix_helm = false` 即可。
- **国内网络加速与镜像源**：国内地域 NAT 出网访问 Docker Hub（`apache/apisix`、`apache/apisix-ingress-controller`）与 `ghcr.io`（`api7/adc`、`ghcr.io/berriai/litellm`）容易被限速或超时，建议在 `terraform.tfvars` 中设置 `apisix_docker_registry = "swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io"`、`apisix_image_tag = "3.21.0-debian"` 与 `apisix_ghcr_registry = "swr.cn-north-4.myhuaweicloud.com/ddn-k8s/ghcr.io"`（并将 `litellm_image` 覆写为私有火山 CR 或国内镜像），业务镜像 `image_registry` 指向火山引擎 CR 或 Harbor，并配置 Terraform/OpenTofu Provider 国内镜像。
- **火山 IAM 子账号最终一致性**：偶尔在首次创建 `volcengine_iam_user.tos_writer[0]` 后立刻回查会报 `root object was present, but now absent`；等待数秒重试或执行 `terraform import 'volcengine_iam_user.tos_writer[0]' <name_prefix>-tos-rw` 后再 `apply` 即可。
- **RDS 证书模式**：启用 `enable_rds_postgresql = true` 时默认使用 VPC 内加密直连（`rds_ssl_mode = "require"` + `PG_RELAX_SSL=true`）；如需严格校验证书链（`sslmode=verify-full`），挂载火山 RDS CA 根证书后切换 `rds_ssl_mode = "verify-full"`。
- **可选托管火山引擎 CR（`enable_volcengine_cr = true`）**：自动创建私有 CR 实例（默认 `cr_registry_type = "Micro"` 小微版用于轻量验证/中小团队，生产需要 99.9% SLA 与 P2P 分发可设为 `"Enterprise"`）、绑定当前 VKE 的 `volcengine_cr_vpc_endpoint`（内网拉取免走 NAT 公网）、创建 `cr_namespace_name` 命名空间及 5 个平台核心镜像仓库，并在保持默认 `image_registry` 时自动切换镜像前缀与生成挂载 `volcengine-cr-pull-secret`。首次开通空白 CR 建议按分步模式执行：先 `./deploy.sh --infra-only`（若需在 VPC 外机器 `docker push`，同时打开 `cr_public_endpoint_enabled = true` 并填写 `cr_public_endpoint_acl_cidrs`），按输出把 5 个镜像推入 `cr_image_registry` 后再执行 `./deploy.sh --k8s-only`。当 `delete_protection_enabled = false` 时，销毁 CR 会启用 `delete_immediately = true` 以便立即释放测试实例。
- **资源销毁**：生产默认开启 `delete_protection_enabled = true`。确认下线时先在 `terraform.tfvars` 改为 `false` 并 `apply`，随后先卸载 CCM 托管的 CLB 并清理工作负载（`helm uninstall apisix -n ingress-apisix`、`kubectl delete ns tugantry`，必要时再清理 `Released` PV / 底层 EBS 盘），最后执行 `./deploy.sh --destroy`。
