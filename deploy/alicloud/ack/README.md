# 阿里云 ACK 标准生产版编排模板

**简体中文** | [English](README.en.md)

本目录提供基于 **OpenTofu / Terraform**（`aliyun/alicloud`）的**阿里云容器服务 Kubernetes 版（ACK Pro）**一键基础设施编排与 Kustomize 渲染模板，直接复用并叠加 [deploy/k8s/](../../k8s/kustomization.yaml) 核心多租户架构（`RUNTIME_MODE=kubernetes`）。

**坚持模型与云基建彻底解耦：** 阿里云 RAM 凭证（`ALICLOUD_ACCESS_KEY` / `ALICLOUD_SECRET_KEY`）只负责创建云基础设施（VPC、NAT、ACK Pro、云盘 CSI、OSS、可选 RDS/ACR）；大模型层（`DeepSeek`、`LiteLLM`、`OpenAI 兼容接口`、`Anthropic`、`OneAPI`、`vLLM`、`Ollama` 等）保持完全独立，不绑定任何云厂商模型。

---

## 1. 创建的资源与架构清单

| 层次 | 阿里云资源 | 作用说明 |
| --- | --- | --- |
| **网络层** | `alicloud_vpc`、公网交换机 + 多可用区 `/20` 节点私有交换机 + `/19` Pod 交换机、增强型 `alicloud_nat_gateway`、`alicloud_eip_address`、`alicloud_snat_entry`、`alicloud_route_table` | Worker 节点、Terway ENIIP Pod 与可选 RDS 部署在私有交换机中，节点与 Pod 交换机均通过 SNAT 访问公网与外部 API |
| **安全层** | `alicloud_security_group`、`alicloud_security_group_rule` | VPC 内网互通、阿里云 SLB 健康检查网段（`100.64.0.0/10`）及 NodePort（`30000-32767`）放行 |
| **ACK 集群** | `alicloud_cs_managed_kubernetes`（`ack.pro.small` + Terway ENIIP）、`alicloud_cs_kubernetes_node_pool`、`data.alicloud_cs_cluster_credential`、`runtime-image-cache` DaemonSet | 托管控制面（支持 Terway `NetworkPolicy`）、ECS 工作节点池（默认 4C16G `ecs.g9i.xlarge`/`ecs.g7nex.xlarge` + `100Gi` `cloud_essd` PL0 系统盘）及运行时/浏览器镜像预热 |
| **块存储 CSI** | `csi-plugin` 与 `csi-provisioner` 插件 + `StorageClass` `tugantry-essd-retain`（开启 `enable_storage_lifecycle = true` 时额外创建 `VolumeSnapshotClass` `tugantry-essd-snapshot`） | 为每用户 Runtime Pod 动态挂载 `10Gi` `ReadWriteOnce` 独立云盘 PVC（`diskplugin.csi.alibabacloud.com`，`Retain` + `WaitForFirstConsumer`） |
| **对象存储** | `alicloud_oss_bucket` + 最小权限 `alicloud_ram_user` / `alicloud_ram_policy` / `alicloud_ram_access_key` | 创建私有 OSS Bucket 与单桶读写子账号 AK/SK，集群内走同地域免流量内网端点 `https://oss-<region>-internal.aliyuncs.com` |
| **数据库** | 默认内置 `postgres.yaml`（挂 ESSD PVC）**或**可选 `alicloud_db_instance`（PostgreSQL） | 私有网络内的控制面 PostgreSQL 16+ 数据库 |
| **身份认证** | 默认 `auth_mode = "oidc"`（对接企业已有 SSO，或默认启用内置 **Keycloak 26** `/auth` 与 `schema=keycloak`） | 支持外部 SSO 与 `OIDC_ADMIN_ROLE` / `OIDC_ADMIN_USERS` 指定管理员；无外部 IdP 时自动提供 `/auth/admin`（`kcadmin`）管理成员账号 |
| **LLM 网关** | 默认内置 `tugantry-litellm`（`enable_litellm = true`，复用数据库 `?schema=litellm`）**或** `enable_litellm = false` 外部/直连模式 | 上游模型 Key 隔离在 `tugantry-litellm-secrets`，控制面为每位用户签发 Virtual Key 与 30 天用量统计 |
| **可选 Worker 与扩展插件** | `enable_workers = true`（[deploy/k8s/workers/](../../k8s/workers/)）、`enable_video_library`、`--extension-dir` | 按需启用 8 个通用 Worker、基于 OSS 的视频/语义图片库，以及无需修改 TuGantry 核心源码的外部扩展 Kustomize 叠加层（例如 [examples/enterprise-extension](../../../examples/enterprise-extension/)） |
| **镜像仓库（可选）** | 可选 `alicloud_cr_ee_instance`（包年包月 `Subscription`）、`alicloud_cr_vpc_endpoint_linked_vpc`、`alicloud_cr_endpoint_acl_policy`、`alicloud_cr_ee_namespace`、`alicloud_cr_ee_repo` | 与当前 VPC 内网 PrivateZone 打通的私有 ACR 企业版实例，按需配置公网 ACL 白名单供 Jenkins 推包，并自动生成 `alicloud-cr-pull-secret` |
| **统一网关** | 可选 Helm 部署 **Apache APISIX**（无 `etcd` 的 `yaml` 模式 + `apisix-ingress-controller` + 阿里云 CLB）或切换 ALB | 统一承接 Web/SSE（全局关闭 `proxy-buffering`、`BackendTrafficPolicy` `3600s` 超时）、WebSocket、可选 FRP L4 TCP 隧道，以及可选带 `key-auth` 鉴权的 `/egress/*` 出口中转 |

---

## 2. 前置条件

1. **本地工具**：`tofu`（OpenTofu `>= 1.6`）或 `terraform`（`>= 1.5`）、`kubectl`、`python3`（叠加 `--extension-dir` 时需 `PyYAML`）、`openssl`（当 `enable_self_signed_https = true`），以及（`install_apisix_helm = true` 时）`helm`。
2. **阿里云 RAM 凭证**：具备 VPC、NAT、EIP、ECS、CS（ACK）、SLB/CLB、OSS、RAM 子账号与策略权限；启用 RDS 或 ACR 企业版时还需对应 RDS / CR 权限，且账号需预先授权 ACK 服务角色（`AliyunCSClusterRole`、`AliyunCSDefaultRole`、`AliyunCSManagedCsi*`、`AliyunCSManagedNetworkRole`）以及节点池所需的 OOS 生命周期钩子角色（`AliyunOOSLifecycleHook4CSRole`，受信主体 `oos.aliyuncs.com` 绑定系统策略 `AliyunOOSLifecycleHook4CSRolePolicy`）。
3. **容器镜像**：按 [Jenkins 发布指南](../../jenkins/README.md) 通过 Jenkins Kaniko（或其它 CI）把核心平台与 Worker 镜像推送至已有 Harbor、GHCR 或本模板自动创建的阿里云 ACR 企业版。
4. **独立大模型 API Key**：初始化阶段允许不填写（默认内置 `tugantry-litellm` 已启用数据库模型存储，部署完成后可通过 Web 首次 Onboarding 引导配置），也可随时通过 `TF_VAR_llm_api_key` 预先注入。

---

## 3. 快速部署

```bash
cd deploy/alicloud/ack
cp terraform.tfvars.example terraform.tfvars
# 按需修改 terraform.tfvars 中的 public_domain、zone_ids / az_count、image_registry 及模型参数

export ALICLOUD_ACCESS_KEY="<你的阿里云_AK>"
export ALICLOUD_SECRET_KEY="<你的阿里云_SK>"

# 可选：现在传入独立大模型 Key，或等集群跑起来后再 patch Secret
export TF_VAR_llm_api_key="<你的_DeepSeek_或兼容模型_API_Key>"

./deploy.sh
```

`./deploy.sh` 会自动完成：
1. 执行 `tofu init` / `tofu apply` 拉起 VPC、NAT、ACK Pro、节点池、OSS 及可选 RDS / ACR 企业版。
2. 在 git 忽略的 `generated/` 目录生成 `kubeconfig`（`0600`）和 `generated/k8s/secret.yaml`（`0600`），默认采用 `auth_mode = "oidc"` + 内置 Keycloak（配置外部 `oidc_issuer` 时自动跳过）并随机生成 `admin_initial_password` 与 `keycloak_admin_password`。
3. 把 `deploy/k8s/*.yaml` 同步进 `generated/k8s/base/`，并在配置 `--extension-dir` 时动态生成临时合并 Kustomize 叠加层（自动剥离重复引用的核心基座资源并注入 `imagePullSecrets` 与扩展 Secret）。
4. 可选通过 Helm 安装带阿里云 CLB 注解的 **Apache APISIX**，校验 RBAC 与 Agent 安全不变量后，使用 `--server-side --force-conflicts` 下发清单并等待核心平台及扩展 Worker 就绪。

### 分步执行（先拉起基础设施和 ACR、推镜像后再部署 K8s）

```bash
./deploy.sh --infra-only --yes
# 完成 ACR 镜像推送（Jenkins / skopeo）后执行：
./deploy.sh --k8s-only
```

---

## 4. 已有 ACK 集群仅补充多租户 ESSD 存储类

若已有 ACK 集群（已安装 `diskplugin.csi.alibabacloud.com`），只需补充 `Retain` 存储类或快照类：

```bash
kubectl apply -k deploy/alicloud/ack/k8s/
# 可选（需集群已安装 VolumeSnapshotClass CRD）：
# kubectl apply -f deploy/alicloud/ack/k8s/storage-snapshot.yaml
```

随后在 [deploy/k8s/configmap.yaml](../../k8s/configmap.yaml) 中设置 `RUNTIME_STORAGE_CLASS: "tugantry-essd-retain"`。

---

## 5. 生产运维注意事项

- **Terway ENIIP Pod 交换机**：Terway 会从独立的 `pod_vswitch_ids`（`/19`）为 Pod 分配弹性网卡辅 IP，与节点私有交换机（`/20`）分离。两类交换机均已绑定 NAT 网关 SNAT 条目以保障出网访问。
- **租户云盘 Retain 保护**：`tugantry-essd-retain` 采用 `reclaimPolicy: Retain`，且快照类 `tugantry-essd-snapshot` 默认 `deletionPolicy: Retain`，删除 PVC 或命名空间后底层 ESSD 云盘和快照均会保留至运维手动确认释放。
- **域名备案与 HTTPS**：中国大陆公网 `80`/`443` 端口服务需使用已完成 ICP 备案的域名与 TLS Secret（`ingress_tls_secret_name`）。若暂用于无域名 CLB IP 快速验证（`public_domain = ""`），保留 `enable_self_signed_https = true`，`deploy.sh` 会自动签发带 CLB IP SAN 的本地 CA 与证书、配置 APISIX `fallbackSNI`、启用 `COOKIE_SECURE=true` 并开启 `:80 -> :443` 重定向。
- **可选 ACR 企业版（`enable_alicloud_cr = true`）**：阿里云 ACR 企业版仅支持包年包月预付费（`cr_payment_type = "Subscription"`，默认 `Economy` 经济版，不支持 `PayAsYouGo` 按量付费；测试后包月实例在到期前不会通过 `tofu destroy` 直接退订），自动绑定当前 VPC 的 PrivateZone 内网解析；若从外部 Jenkins 构建机推送，开启 `cr_public_endpoint_enabled = true` 并填写 `cr_public_endpoint_acl_cidrs`。
- **国内镜像加速**：国内 VPC 出网访问 Docker Hub 与 `ghcr.io` 易被限速，建议开启 `apisix_docker_registry` / `apisix_ghcr_registry` / `postgres_image` 国内镜像前缀，并将 `litellm`、`keycloak`、`filebrowser` 一并同步至私有 ACR 企业版。
- **资源销毁**：生产默认开启 `delete_protection_enabled = true`。确认回收时先在 `terraform.tfvars` 中改为 `false` 并 `apply` 一次，再运行 `./deploy.sh --destroy --yes`（脚本会自动卸载 APISIX Helm 以释放阿里云 CLB 并删除 `tugantry` 命名空间，随后执行 `tofu destroy`）。
