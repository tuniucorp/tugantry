variable "region" {
  description = "Alibaba Cloud region ID (e.g. cn-shanghai, cn-hangzhou, cn-beijing)."
  type        = string
  default     = "cn-shanghai"
}

variable "alicloud_access_key" {
  description = "Optional Alibaba Cloud RAM AccessKey ID. Leave empty to read ALICLOUD_ACCESS_KEY from environment."
  type        = string
  default     = ""
  sensitive   = true
}

variable "alicloud_secret_key" {
  description = "Optional Alibaba Cloud RAM AccessKey Secret. Leave empty to read ALICLOUD_SECRET_KEY from environment."
  type        = string
  default     = ""
  sensitive   = true
}

variable "name_prefix" {
  description = "Resource naming prefix (lowercase letters, digits, hyphens)."
  type        = string
  default     = "tugantry-prod"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9-]{1,30}[a-z0-9]$", var.name_prefix))
    error_message = "name_prefix must be 3-32 lowercase alphanumeric/hyphen characters."
  }
}

variable "tags" {
  description = "Common tags attached to supported Alibaba Cloud resources."
  type        = map(string)
  default     = {}
}

# ---------------------------------------------------------------------------
# VPC & Network
# ---------------------------------------------------------------------------

variable "vpc_cidr" {
  description = "CIDR block for the dedicated TuGantry VPC."
  type        = string
  default     = "10.20.0.0/16"
}

variable "public_vswitch_cidr" {
  description = "Public VSwitch CIDR inside vpc_cidr for Enhanced NAT Gateway."
  type        = string
  default     = "10.20.0.0/24"
}

variable "private_vswitch_cidrs" {
  description = "Private /20 VSwitch CIDRs for ACK worker nodes and optional RDS."
  type        = list(string)
  default     = ["10.20.16.0/20", "10.20.32.0/20"]
}

variable "pod_vswitch_cidrs" {
  description = "Dedicated /19 VSwitch CIDRs for Terway ENIIP pods when network_mode = terway-eniip."
  type        = list(string)
  default     = ["10.20.64.0/19", "10.20.96.0/19"]
}

variable "zone_ids" {
  description = "Optional explicit availability zone IDs. When empty, the first az_count available zones in var.region are used."
  type        = list(string)
  default     = []
}

variable "az_count" {
  description = "Number of availability zones for ACK private/pod VSwitches when zone_ids is empty (1 or 2 recommended)."
  type        = number
  default     = 2

  validation {
    condition     = var.az_count >= 1 && var.az_count <= 3
    error_message = "az_count must be between 1 and 3."
  }
}

variable "nat_gateway_spec" {
  description = "Enhanced NAT Gateway specification (Small, Middle, Large, XLarge.1)."
  type        = string
  default     = "Small"
}

variable "nat_eip_bandwidth_mbps" {
  description = "Peak bandwidth limit (Mbps) for NAT Gateway outbound traffic."
  type        = number
  default     = 50
}

variable "service_cidr" {
  description = "Kubernetes Service CIDR block (must not overlap with vpc_cidr)."
  type        = string
  default     = "172.30.0.0/18"
}

variable "network_mode" {
  description = "ACK pod network plugin: terway-eniip (recommended; native VPC ENI + NetworkPolicy) or flannel."
  type        = string
  default     = "terway-eniip"

  validation {
    condition     = contains(["terway-eniip", "flannel"], var.network_mode)
    error_message = "network_mode must be terway-eniip or flannel."
  }
}

variable "pod_cidr" {
  description = "Pod CIDR when network_mode = flannel (ignored when network_mode = terway-eniip)."
  type        = string
  default     = "172.24.0.0/16"
}

# ---------------------------------------------------------------------------
# ACK Cluster, Node Pool & Add-ons
# ---------------------------------------------------------------------------

variable "cluster_spec" {
  description = "ACK Managed cluster spec (ack.pro.small recommended for production SLA and full addon support, or ack.standard)."
  type        = string
  default     = "ack.pro.small"
}

variable "kubernetes_version" {
  description = "Optional ACK Kubernetes version (e.g. \"1.36.6-aliyun.1\"). Leave empty to use the region default."
  type        = string
  default     = ""
}

variable "cluster_public_access" {
  description = "Expose ACK kube-apiserver via an internet SLB so kubectl/CI can deploy from outside the VPC."
  type        = bool
  default     = true
}

variable "api_server_slb_spec" {
  description = "SLB spec for kube-apiserver endpoint (slb.s1.small, slb.s2.small, ...)."
  type        = string
  default     = "slb.s1.small"
}

variable "kubeconfig_temp_duration_minutes" {
  description = "Optional temporary kubeconfig validity in minutes (0 = standard cluster client certificate)."
  type        = number
  default     = 0
}

variable "delete_protection_enabled" {
  description = "Enable ACK/NAT/RDS deletion protection (recommended true for production; set false before terraform destroy)."
  type        = bool
  default     = true
}

variable "node_instance_types" {
  description = "Ordered ECS instance types for the multi-tenant ACK worker node pool (e.g. [\"ecs.g9i.xlarge\", \"ecs.g7nex.xlarge\"] = 4C16G)."
  type        = list(string)
  default     = ["ecs.g9i.xlarge", "ecs.g7nex.xlarge"]
}

variable "node_auto_scaling_enabled" {
  description = "Enable ACK worker node pool auto-scaling."
  type        = bool
  default     = false
}

variable "node_desired_replicas" {
  description = "Desired worker node count when node_auto_scaling_enabled is false."
  type        = number
  default     = 2
}

variable "node_min_replicas" {
  description = "Minimum worker node count when node_auto_scaling_enabled is true (also caps APISIX replica count 1..2)."
  type        = number
  default     = 2
}

variable "node_max_replicas" {
  description = "Maximum worker node count when node_auto_scaling_enabled is true."
  type        = number
  default     = 10
}

variable "node_system_disk_category" {
  description = "System disk category for worker nodes (cloud_essd, cloud_auto)."
  type        = string
  default     = "cloud_essd"
}

variable "node_system_disk_performance_level" {
  description = "System disk ESSD performance level for worker nodes (PL0, PL1, PL2, PL3)."
  type        = string
  default     = "PL0"
}

variable "node_system_disk_size_gb" {
  description = "Worker node OS/containerd root disk size in GiB (100Gi+ recommended for runtime + browser images)."
  type        = number
  default     = 100
}

variable "node_ssh_key_pair_name" {
  description = "Optional Alibaba Cloud ECS key pair name for worker nodes. If empty, node_ssh_password (or generated password) is used."
  type        = string
  default     = ""
}

variable "node_ssh_password" {
  description = "Optional plaintext SSH password for worker nodes (ignored when node_ssh_key_pair_name is set; auto-generated if both are empty)."
  type        = string
  default     = ""
  sensitive   = true
}

variable "install_coredns_addon" {
  description = "Ensure CoreDNS is installed in the ACK cluster."
  type        = bool
  default     = true
}

variable "install_metrics_server_addon" {
  description = "Install metrics-server addon in the ACK cluster."
  type        = bool
  default     = true
}

variable "install_csi_addon" {
  description = "Install Alibaba Cloud csi-plugin and csi-provisioner addons (required for ESSD PVC + VolumeSnapshot)."
  type        = bool
  default     = true
}

variable "install_apisix_helm" {
  description = "Install Apache APISIX + apisix-ingress-controller (etcd-free yaml mode) via Helm in deploy.sh using Alibaba Cloud CLB LoadBalancer annotations."
  type        = bool
  default     = true
}

variable "apisix_namespace" {
  description = "Kubernetes namespace for Apache APISIX and apisix-ingress-controller when install_apisix_helm is true."
  type        = string
  default     = "ingress-apisix"
}

variable "apisix_chart_version" {
  description = "Optional explicit version for the apisix/apisix Helm chart (empty = latest)."
  type        = string
  default     = ""
}

variable "apisix_docker_registry" {
  description = "Optional registry mirror overriding Docker Hub for APISIX images (apache/apisix and apache/apisix-ingress-controller)."
  type        = string
  default     = ""
}

variable "apisix_image_tag" {
  description = "Optional explicit tag override for the Apache APISIX data-plane image."
  type        = string
  default     = ""
}

variable "apisix_ghcr_registry" {
  description = "Optional mirror/CR prefix overriding ghcr.io for the APISIX ADC sidecar (ghcr.io/api7/adc)."
  type        = string
  default     = ""
}

variable "apisix_clb_ingress_cidrs" {
  description = "Source CIDRs permitted to reach APISIX NodePorts via Alibaba Cloud CLB pass-through."
  type        = list(string)
  default     = ["0.0.0.0/0"]
}

variable "enable_apisix_egress" {
  description = "Route Zhihu, MiniMax, Hunyuan 3D, Tencent Web Search, and Volcengine Ark outbound calls through the in-cluster Apache APISIX egress gateway."
  type        = bool
  default     = false
}

variable "ingress_class_name" {
  description = "Kubernetes ingressClassName patched into deploy/k8s/ingress.yaml."
  type        = string
  default     = "apisix"
}

variable "ingress_clb_spec" {
  description = "Alibaba Cloud CLB spec for the APISIX gateway LoadBalancer Service (slb.s1.small, slb.s2.small, ...)."
  type        = string
  default     = "slb.s1.small"
}

variable "ebs_storage_type" {
  description = "Alibaba Cloud disk type used by TuGantry per-user Runtime PVCs (cloud_essd, cloud_ssd, cloud_auto)."
  type        = string
  default     = "cloud_essd"
}

variable "ebs_performance_level" {
  description = "Alibaba Cloud ESSD performance level for per-user Runtime PVCs (PL0, PL1, PL2, PL3)."
  type        = string
  default     = "PL0"
}

variable "runtime_storage_class_name" {
  description = "StorageClass name referenced by RUNTIME_STORAGE_CLASS for per-user workspace PVCs."
  type        = string
  default     = "tugantry-essd-retain"
}

variable "enable_storage_lifecycle" {
  description = "Enable cold-PVC CSI VolumeSnapshot archiving (creates VolumeSnapshotClass and deploys tugantry-storage-controller)."
  type        = bool
  default     = false
}

variable "enable_runtime_image_cache" {
  description = "Deploy the tugantry-runtime-image-cache DaemonSet to pre-warm runtime and browser images on every Linux node."
  type        = bool
  default     = true
}

# ---------------------------------------------------------------------------
# OSS S3 Object Storage (Infrastructure Only - No LLM Coupling)
# ---------------------------------------------------------------------------

variable "enable_oss_s3" {
  description = "Create a private Alibaba Cloud OSS bucket and least-privilege RAM sub-user key for media/semantic asset storage."
  type        = bool
  default     = true
}

variable "oss_bucket_name" {
  description = "Optional globally unique OSS bucket name. When empty, a unique name with var.name_prefix is generated."
  type        = string
  default     = ""
}

variable "oss_storage_class" {
  description = "OSS bucket storage class (Standard, IA, Archive, ColdArchive)."
  type        = string
  default     = "Standard"
}

variable "oss_prefix" {
  description = "Object key prefix inside the OSS bucket (e.g. prod/videos)."
  type        = string
  default     = "prod/videos"
}

variable "oss_use_internal_endpoint" {
  description = "Use Alibaba Cloud same-region internal S3-compatible endpoint (https://oss-<region>-internal.aliyuncs.com) from inside ACK pods."
  type        = bool
  default     = true
}

# ---------------------------------------------------------------------------
# Database: Bundled StatefulSet vs Managed ApsaraDB RDS PostgreSQL
# ---------------------------------------------------------------------------

variable "enable_rds_postgresql" {
  description = "Provision managed ApsaraDB RDS for PostgreSQL instead of the bundled in-cluster postgres.yaml StatefulSet."
  type        = bool
  default     = false
}

variable "rds_engine_version" {
  description = "ApsaraDB RDS PostgreSQL engine version (e.g. \"15.0\", \"16.0\")."
  type        = string
  default     = "16.0"
}

variable "rds_instance_type" {
  description = "ApsaraDB RDS PostgreSQL instance class (e.g. pg.n2.1c.1m, pg.n2.2c.2m)."
  type        = string
  default     = "pg.n2.1c.1m"
}

variable "rds_category" {
  description = "ApsaraDB RDS PostgreSQL edition category (Basic, HighAvailability)."
  type        = string
  default     = "Basic"
}

variable "rds_storage_type" {
  description = "ApsaraDB RDS PostgreSQL storage type (cloud_essd, cloud_essd2, cloud_essd3)."
  type        = string
  default     = "cloud_essd"
}

variable "rds_storage_space_gb" {
  description = "ApsaraDB RDS PostgreSQL storage in GiB."
  type        = number
  default     = 40
}

variable "rds_db_name" {
  description = "PostgreSQL database name."
  type        = string
  default     = "tugantry"
}

variable "rds_db_user" {
  description = "PostgreSQL account username."
  type        = string
  default     = "tugantry"
}

variable "rds_ssl_mode" {
  description = "PostgreSQL sslmode appended to DATABASE_URL when enable_rds_postgresql is true (require or verify-full)."
  type        = string
  default     = "require"

  validation {
    condition     = contains(["require", "verify-full"], var.rds_ssl_mode)
    error_message = "rds_ssl_mode must be require or verify-full."
  }
}

# ---------------------------------------------------------------------------
# Optional Managed Alibaba Cloud Container Registry Enterprise (ACR EE)
# ---------------------------------------------------------------------------

variable "enable_alicloud_cr" {
  description = "Provision an optional Alibaba Cloud Container Registry Enterprise (ACR EE) instance, namespace, private VPC endpoint, and auto-wired Kubernetes imagePullSecret."
  type        = bool
  default     = false
}

variable "cr_instance_name" {
  description = "Optional ACR Enterprise instance name (3-30 lowercase alphanumeric/hyphen chars). Leave empty to generate <name_prefix>-cr-<suffix>."
  type        = string
  default     = ""

  validation {
    condition     = trimspace(var.cr_instance_name) == "" || can(regex("^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$", trimspace(var.cr_instance_name)))
    error_message = "cr_instance_name must be empty or 3-30 lowercase alphanumeric/hyphen characters."
  }
}

variable "cr_instance_type" {
  description = "ACR Enterprise edition when enable_alicloud_cr is true (Economy, Basic, Standard, Advanced)."
  type        = string
  default     = "Economy"

  validation {
    condition     = contains(["Economy", "Basic", "Standard", "Advanced"], var.cr_instance_type)
    error_message = "cr_instance_type must be Economy, Basic, Standard, or Advanced."
  }
}

variable "cr_payment_type" {
  description = "ACR Enterprise billing mode (Alibaba Cloud ACR EE requires Subscription)."
  type        = string
  default     = "Subscription"

  validation {
    condition     = var.cr_payment_type == "Subscription"
    error_message = "Alibaba Cloud ACR Enterprise Edition (alicloud_cr_ee_instance) only supports Subscription billing."
  }
}

variable "cr_subscription_period_months" {
  description = "Subscription duration in months when cr_payment_type = Subscription."
  type        = number
  default     = 1
}

variable "cr_registry_username" {
  description = "Optional explicit ACR login username (leave empty to infer <ram_user>@<account_id> or <account_id> from caller identity)."
  type        = string
  default     = ""
}

variable "cr_registry_password" {
  description = "Optional static password for the ACR EE instance (8-32 chars mixing uppercase, lowercase, digits, and special chars). Leave empty to auto-generate into Terraform state and secret.yaml."
  type        = string
  default     = ""
  sensitive   = true
}

variable "cr_namespace_name" {
  description = "ACR Enterprise namespace created inside the instance when enable_alicloud_cr is true."
  type        = string
  default     = "tugantry"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9._-]{0,88}[a-z0-9]$", var.cr_namespace_name))
    error_message = "cr_namespace_name must be 2-90 lowercase alphanumeric, dot, underscore, or hyphen characters."
  }
}

variable "cr_public_endpoint_enabled" {
  description = "Enable the ACR Enterprise public internet endpoint (keep false for VPC-only access; set true with cr_public_endpoint_acl_cidrs when pushing images from outside the VPC)."
  type        = bool
  default     = false
}

variable "cr_public_endpoint_acl_cidrs" {
  description = "CIDR allowlist entries permitted to reach the ACR public endpoint when enable_alicloud_cr and cr_public_endpoint_enabled are true."
  type        = list(string)
  default     = []
}

variable "cr_create_repositories" {
  description = "Pre-create private ACR Enterprise repositories for core TuGantry images (plus worker images and cr_additional_repositories)."
  type        = bool
  default     = true
}

variable "cr_additional_repositories" {
  description = "Optional extra private ACR repository names to pre-create under cr_namespace_name (e.g. [\"litellm\", \"filebrowser\"])."
  type        = list(string)
  default     = []
}

# ---------------------------------------------------------------------------
# TuGantry Application, Images & Model-Independent LLM Settings
# ---------------------------------------------------------------------------

variable "namespace" {
  description = "Target Kubernetes namespace."
  type        = string
  default     = "tugantry"
}

variable "public_domain" {
  description = "Public hostname configured in Ingress, PUBLIC_URL, and FRONTEND_URL (e.g. tugantry.example.com). Leave blank to route directly by APISIX CLB IP."
  type        = string
  default     = "tugantry.example.com"
}

variable "public_scheme" {
  description = "Public URL scheme (http or https). Leave blank to pick https when public_domain, ingress_tls_secret_name, or enable_self_signed_https is set, else http."
  type        = string
  default     = ""

  validation {
    condition     = contains(["", "http", "https"], var.public_scheme)
    error_message = "public_scheme must be empty, http, or https."
  }
}

variable "ingress_tls_secret_name" {
  description = "Optional existing Kubernetes TLS secret name in var.namespace for Ingress HTTPS termination."
  type        = string
  default     = ""
}

variable "enable_self_signed_https" {
  description = "Auto-generate a local self-signed CA and leaf TLS certificate (with IP SAN for the APISIX CLB or DNS SAN for public_domain) in deploy.sh when ingress_tls_secret_name is blank."
  type        = bool
  default     = false
}

variable "self_signed_tls_secret_name" {
  description = "Kubernetes TLS Secret name created in var.namespace when enable_self_signed_https=true."
  type        = string
  default     = "tugantry-self-signed-tls"
}

variable "enable_https_redirect" {
  description = "Redirect HTTP (:80) requests to HTTPS (:443) via Apache APISIX when HTTPS Ingress TLS is enabled."
  type        = bool
  default     = true
}

variable "image_registry" {
  description = "Container image registry prefix hosting tugantry-backend, tugantry-frontend, tugantry-runtime-*, and tugantry-browser. When enable_alicloud_cr is true and this keeps the default ghcr.io/tugantry, workloads automatically target the provisioned ACR VPC namespace."
  type        = string
  default     = "ghcr.io/tugantry"
}

variable "image_tag" {
  description = "Container image tag for all TuGantry platform images."
  type        = string
  default     = "latest"
}

variable "file_browser_image" {
  description = "FileBrowser sidecar image for user runtime workspace pods."
  type        = string
  default     = "filebrowser/filebrowser:v2.63.18"
}

variable "postgres_image" {
  description = "Optional image override for bundled postgres.yaml (for example swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io/postgres:16-alpine or an ACR mirror)."
  type        = string
  default     = ""
}

variable "image_pull_secret_name" {
  description = "Optional docker-registry Secret name in var.namespace for private Harbor or external CR pulls. When enable_alicloud_cr is true and this is empty, Terraform renders and wires alicloud-cr-pull-secret automatically."
  type        = string
  default     = ""
}

variable "auth_mode" {
  description = "Authentication mode: oidc (recommended; bundled Keycloak or external SSO) or builtin."
  type        = string
  default     = "oidc"

  validation {
    condition     = contains(["builtin", "oidc"], var.auth_mode)
    error_message = "auth_mode must be builtin or oidc."
  }
}

variable "enable_keycloak" {
  description = "Deploy bundled in-cluster Keycloak (deploy/k8s/keycloak.yaml) when auth_mode=oidc and oidc_issuer is left blank. Automatically skipped if oidc_issuer is configured for external SSO."
  type        = bool
  default     = true
}

variable "keycloak_image" {
  description = "Container image reference for bundled Keycloak (override with a private ACR mirror if quay.io is slow)."
  type        = string
  default     = "quay.io/keycloak/keycloak:26.1.4"
}

variable "keycloak_db_schema" {
  description = "PostgreSQL schema name used exclusively by bundled Keycloak inside TuGantry's PostgreSQL database."
  type        = string
  default     = "keycloak"

  validation {
    condition     = can(regex("^[a-z0-9_]+$", var.keycloak_db_schema))
    error_message = "keycloak_db_schema must contain lowercase letters, digits, or underscores only."
  }
}

variable "keycloak_admin_password" {
  description = "Bootstrap admin password for Keycloak Admin Console (/auth/admin, user kcadmin). Auto-generated if omitted."
  type        = string
  default     = ""
  sensitive   = true
}

variable "admin_password" {
  description = "Initial password pre-seeded for bundled Keycloak (user admin) or AUTH_MODE=builtin (8-256 chars; auto-generated if empty)."
  type        = string
  default     = ""
  sensitive   = true

  validation {
    condition     = trimspace(var.admin_password) == "" || (length(trimspace(var.admin_password)) >= 8 && length(trimspace(var.admin_password)) <= 256)
    error_message = "admin_password must be empty or between 8 and 256 characters."
  }
}

variable "oidc_issuer" {
  description = "OIDC Issuer URL reachable from tugantry-backend (required when auth_mode = oidc unless bundled Keycloak is enabled)."
  type        = string
  default     = ""
}

variable "oidc_public_issuer" {
  description = "Optional browser-facing OIDC issuer alias if cluster-internal issuer differs from external URL."
  type        = string
  default     = ""
}

variable "oidc_client_id" {
  description = "OIDC client ID."
  type        = string
  default     = "tugantry"
}

variable "oidc_client_secret" {
  description = "OIDC confidential client secret."
  type        = string
  default     = ""
  sensitive   = true
}

variable "oidc_required_role" {
  description = "Optional role/group claim required for OIDC sign-in (defaults to tugantry-user when bundled Keycloak is enabled)."
  type        = string
  default     = ""
}

variable "oidc_admin_role" {
  description = "Optional OIDC role/group claim value that grants TuGantry admin privileges (defaults to tugantry-admin when bundled Keycloak is enabled)."
  type        = string
  default     = ""
}

variable "oidc_admin_users" {
  description = "Comma-separated OIDC usernames, emails, or subject IDs granted TuGantry admin privileges."
  type        = string
  default     = ""
}

variable "oidc_ca_pem" {
  description = "Optional custom PEM CA certificate trusted by tugantry-backend when validating external OIDC_ISSUER HTTPS endpoints."
  type        = string
  default     = ""
}

variable "enable_network_policy" {
  description = "Include deploy/k8s/network-policy.yaml (enabled automatically or opt-in when network_mode = terway-eniip)."
  type        = bool
  default     = false
}

variable "enable_connector_frp" {
  description = "Deploy optional Local Computer Connector FRP relay (deploy/k8s/connector-frps.yaml)."
  type        = bool
  default     = false
}

variable "connector_frp_host" {
  description = "Public hostname for Connector FRP relay when enable_connector_frp is true."
  type        = string
  default     = ""
}

variable "connector_frp_port" {
  description = "Public TCP port for Connector FRP relay (default 7000)."
  type        = number
  default     = 7000
}

variable "enable_connector_downloads" {
  description = "Deploy tugantry-connector-downloads server and expose /downloads/connector Ingress path for desktop installers."
  type        = bool
  default     = false
}

variable "connector_downloads_image" {
  description = "Optional full image reference override for tugantry-connector-downloads."
  type        = string
  default     = ""
}

variable "connector_version" {
  description = "Optional Connector client version label displayed on the download page."
  type        = string
  default     = ""
}

variable "connector_mac_arm64_download_url" {
  description = "Optional explicit download URL (or /downloads/... path) for macOS Apple Silicon DMG."
  type        = string
  default     = ""
}

variable "connector_mac_x64_download_url" {
  description = "Optional explicit download URL (or /downloads/... path) for macOS Intel x64 DMG."
  type        = string
  default     = ""
}

variable "connector_win_x64_download_url" {
  description = "Optional explicit download URL (or /downloads/... path) for Windows x64 installer."
  type        = string
  default     = ""
}

variable "enable_android_downloads" {
  description = "Deploy tugantry-android-downloads server and expose /downloads/android Ingress path for Android APK installers."
  type        = bool
  default     = false
}

variable "android_downloads_image" {
  description = "Optional full image reference override for tugantry-android-downloads."
  type        = string
  default     = ""
}

variable "android_version" {
  description = "Optional Android client version label displayed on the download page."
  type        = string
  default     = ""
}

variable "android_download_url" {
  description = "Optional explicit download URL (or /downloads/... path) for the Android APK."
  type        = string
  default     = ""
}

# Model-independent LLM configuration (decoupled from cloud provider credentials)
variable "enable_litellm" {
  description = "Deploy the in-cluster LiteLLM Proxy backed by PostgreSQL (schema=litellm) for per-user virtual keys, usage telemetry, and unified routing."
  type        = bool
  default     = true
}

variable "litellm_image" {
  description = "Container image reference for in-cluster LiteLLM Proxy (override with a private ACR or mainland mirror if ghcr.io is slow)."
  type        = string
  default     = "ghcr.io/berriai/litellm:v1.114.2"
}

variable "litellm_db_schema" {
  description = "PostgreSQL schema name used exclusively by LiteLLM inside TuGantry's PostgreSQL database."
  type        = string
  default     = "litellm"
}

variable "litellm_upstream_model" {
  description = "Upstream LiteLLM model target routed for platform model alias deepseek-flash."
  type        = string
  default     = "deepseek/deepseek-chat"
}

variable "litellm_upstream_base_url" {
  description = "Upstream provider API base URL configured inside the bundled LiteLLM Proxy."
  type        = string
  default     = "https://api.deepseek.com/v1"
}

variable "litellm_master_key" {
  description = "Optional LITELLM_MASTER_KEY / LITELLM_ADMIN_KEY for bundled LiteLLM Proxy (auto-generated when left blank)."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_admin_key" {
  description = "Optional external LiteLLM Admin key when enable_litellm=false."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_user_prefix" {
  description = "Lowercase DNS-safe user prefix passed as LITELLM_USER_PREFIX."
  type        = string
  default     = "tugantry"
}

variable "llm_provider" {
  description = "Independent LLM provider when enable_litellm=false: deepseek, openai-compatible, litellm, or anthropic."
  type        = string
  default     = "litellm"

  validation {
    condition     = contains(["deepseek", "openai-compatible", "litellm", "anthropic"], var.llm_provider)
    error_message = "llm_provider must be deepseek, openai-compatible, litellm, or anthropic."
  }
}

variable "llm_base_url" {
  description = "Independent LLM API base URL when enable_litellm=false."
  type        = string
  default     = "http://tugantry-litellm:4000/v1"
}

variable "llm_model" {
  description = "Default model ID served by var.llm_provider."
  type        = string
  default     = "deepseek-flash"
}

variable "llm_models" {
  description = "Comma-separated list of selectable model IDs exposed to TuGantry."
  type        = string
  default     = "deepseek-flash"
}

variable "llm_api_key" {
  description = "Optional independent LLM API key injected into tugantry-litellm-secrets / tugantry-model-secrets. Leave empty to configure after deployment."
  type        = string
  default     = ""
  sensitive   = true
}

variable "allow_private_llm_endpoints" {
  description = "Allow private/internal HTTP(S) LLM_BASE_URL endpoints (automatically enabled when enable_litellm=true)."
  type        = bool
  default     = true
}

# Optional modular sidecar workers & external plugin extensions
variable "enable_workers" {
  description = "Deploy optional modular sidecar workers (markitdown, chart, media, ocr-adapter, qichacha, gcx, video-index, xiaohongshu)."
  type        = bool
  default     = false
}

variable "worker_image_tag" {
  description = "Optional tag override for worker images in deploy/k8s/workers/ (defaults to image_tag)."
  type        = string
  default     = ""
}

variable "enable_video_library" {
  description = "Enable Video Library and Semantic Image Library (requires enable_workers=true, enable_oss_s3=true, and volc_asr_api_key)."
  type        = bool
  default     = false
}

variable "volc_asr_api_key" {
  description = "Optional Volcengine BigModel ASR API Key required when enable_video_library=true."
  type        = string
  default     = ""
  sensitive   = true
}

variable "extension_dir" {
  description = "Optional path to an external TuGantry extension Kustomize directory (e.g. ../../../examples/enterprise-extension/deploy/k8s) applied on top of ACK manifests by deploy.sh."
  type        = string
  default     = ""
}

variable "extension_image_registry" {
  description = "Optional container registry prefix override for extension Deployments when extension_dir is set."
  type        = string
  default     = ""
}

variable "extension_image_tag" {
  description = "Optional tag override for extension Deployments when extension_dir is set."
  type        = string
  default     = ""
}

variable "extension_secret_file" {
  description = "Optional path to an extension Secrets YAML applied before extension Kustomize manifests."
  type        = string
  default     = ""
}

variable "app_brand_name" {
  description = "Runtime UI/backend brand name (defaults to TuGantry for open-source deployments; override for internal company deployments)."
  type        = string
  default     = "TuGantry"
}

variable "app_brand_eyebrow" {
  description = "Optional runtime eyebrow label above brand headings (defaults to uppercased app_brand_name when blank)."
  type        = string
  default     = ""
}

variable "app_brand_tagline" {
  description = "Optional runtime tagline displayed on login and help pages."
  type        = string
  default     = ""
}

variable "app_assistant_label" {
  description = "Optional runtime assistant label (defaults to Agent when blank)."
  type        = string
  default     = ""
}
