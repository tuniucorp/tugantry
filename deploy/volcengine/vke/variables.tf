variable "region" {
  description = "Volcengine region ID (e.g. cn-beijing, cn-shanghai, cn-guangzhou)."
  type        = string
  default     = "cn-beijing"
}

variable "volcengine_access_key" {
  description = "Optional Volcengine IAM AccessKey ID. Leave empty to read VOLCENGINE_ACCESS_KEY from environment."
  type        = string
  default     = ""
  sensitive   = true
}

variable "volcengine_secret_key" {
  description = "Optional Volcengine IAM SecretAccessKey. Leave empty to read VOLCENGINE_SECRET_KEY from environment."
  type        = string
  default     = ""
  sensitive   = true
}

variable "project_name" {
  description = "Volcengine IAM project name for resource attribution."
  type        = string
  default     = "default"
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
  description = "Common tags attached to supported Volcengine resources."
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

variable "public_subnet_cidr" {
  description = "Public subnet CIDR inside vpc_cidr for NAT Gateway and public CLB."
  type        = string
  default     = "10.20.0.0/24"
}

variable "private_subnet_cidrs" {
  description = "Private /20 subnet CIDRs for VKE nodes, VpcCniShared pods, and optional RDS."
  type        = list(string)
  default     = ["10.20.16.0/20", "10.20.32.0/20"]
}

variable "zone_ids" {
  description = "Optional explicit availability zone IDs. When empty, the first az_count available zones in var.region are used."
  type        = list(string)
  default     = []
}

variable "az_count" {
  description = "Number of availability zones for private VKE/Pod subnets when zone_ids is empty (1 or 2 recommended)."
  type        = number
  default     = 2

  validation {
    condition     = var.az_count >= 1 && var.az_count <= 3
    error_message = "az_count must be between 1 and 3."
  }
}

variable "nat_gateway_spec" {
  description = "NAT Gateway specification (Small, Medium, Large, Extra_Large)."
  type        = string
  default     = "Small"
}

variable "nat_gateway_billing_type" {
  description = "NAT Gateway billing mode (PostPaid or PrePaid)."
  type        = string
  default     = "PostPaid"
}

variable "nat_eip_billing_type" {
  description = "NAT Gateway EIP billing type (PostPaidByTraffic or PostPaidByBandwidth)."
  type        = string
  default     = "PostPaidByTraffic"

  validation {
    condition     = contains(["PostPaidByTraffic", "PostPaidByBandwidth"], var.nat_eip_billing_type)
    error_message = "nat_eip_billing_type must be PostPaidByTraffic or PostPaidByBandwidth."
  }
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

# ---------------------------------------------------------------------------
# VKE Cluster, Node Pool & Add-ons
# ---------------------------------------------------------------------------

variable "kubernetes_version" {
  description = "Optional VKE Kubernetes version (e.g. \"1.30\"). Leave empty to use the VKE region default."
  type        = string
  default     = ""
}

variable "cluster_public_access" {
  description = "Expose VKE Kubernetes API server via a dedicated EIP so kubectl/CI can deploy from outside the VPC."
  type        = bool
  default     = true
}

variable "api_server_eip_bandwidth_mbps" {
  description = "Peak bandwidth limit (Mbps) for the VKE API server EIP when cluster_public_access is true."
  type        = number
  default     = 5
}

variable "delete_protection_enabled" {
  description = "Enable VKE cluster deletion protection (recommended true for production; set false before terraform destroy)."
  type        = bool
  default     = true
}

variable "node_instance_type_ids" {
  description = "ECS instance flavors for the multi-tenant worker node pool (e.g. [\"ecs.g3i.xlarge\"] = 4C16G)."
  type        = list(string)
  default     = ["ecs.g3i.xlarge"]
}

variable "node_auto_scaling_enabled" {
  description = "Enable VKE Cluster Autoscaler on the worker node pool."
  type        = bool
  default     = true
}

variable "node_desired_replicas" {
  description = "Initial desired worker node count."
  type        = number
  default     = 2
}

variable "node_min_replicas" {
  description = "Minimum worker node count."
  type        = number
  default     = 2
}

variable "node_max_replicas" {
  description = "Maximum worker node count for auto-scaling."
  type        = number
  default     = 10
}

variable "node_system_volume_type" {
  description = "System disk cloud disk type for worker nodes (ESSD_PL0, ESSD_PL1, ESSD_FlexPL)."
  type        = string
  default     = "ESSD_PL0"
}

variable "node_system_volume_size_gb" {
  description = "Worker node OS/containerd root disk size in GiB (100Gi+ recommended for runtime + browser images)."
  type        = number
  default     = 100
}

variable "node_ssh_key_pair_name" {
  description = "Optional Volcengine ECS SSH key pair name for worker nodes. If empty, node_ssh_password (or generated password) is used."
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
  description = "Manage VKE core-dns add-on in Terraform (required for in-cluster Service DNS; VKE clusters created via OpenAPI do not auto-install it unless specified)."
  type        = bool
  default     = true
}

variable "coredns_addon_version" {
  description = "Optional explicit version for core-dns addon (empty = VKE default for cluster version)."
  type        = string
  default     = ""
}

variable "coredns_addon_config" {
  description = "Optional raw JSON config string passed to volcengine_vke_addon.core_dns. Defaults to 100m/170Mi requests so 2-vCPU nodes (e.g. ecs.g3i.large) can schedule CoreDNS; set to VKE high-QPS values on larger production nodes if needed."
  type        = string
  default     = "{\"Resources\":{\"Requests\":{\"Cpu\":\"100m\",\"Memory\":\"170Mi\"},\"Limits\":{\"Cpu\":\"500m\",\"Memory\":\"512Mi\"}}}"
}

variable "install_metrics_server_addon" {
  description = "Manage VKE metrics-server add-on in Terraform (recommended by VKE for kubectl top and HPA)."
  type        = bool
  default     = true
}

variable "metrics_server_addon_version" {
  description = "Optional explicit version for metrics-server addon (empty = VKE default for cluster version)."
  type        = string
  default     = ""
}

variable "install_csi_ebs_addon" {
  description = "Manage VKE csi-ebs add-on in Terraform. Set false if already pre-installed by default in your VKE cluster."
  type        = bool
  default     = true
}

variable "csi_ebs_addon_version" {
  description = "Optional explicit version for csi-ebs addon (empty = VKE default for cluster version)."
  type        = string
  default     = ""
}

variable "install_apisix_helm" {
  description = "Install Apache APISIX + apisix-ingress-controller (etcd-free API-driven yaml mode) via Helm in deploy.sh using Volcengine CLB LoadBalancer annotations. Set false when bringing an external APISIX or VKE ALB."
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
  description = "Optional registry mirror overriding Docker Hub for APISIX images (apache/apisix and apache/apisix-ingress-controller). In Mainland China set e.g. swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io (with apisix_image_tag = \"3.21.0-debian\") or docker.m.daocloud.io."
  type        = string
  default     = ""
}

variable "apisix_image_tag" {
  description = "Optional explicit tag override for the Apache APISIX data-plane image (empty = chart default, e.g. set \"3.21.0-debian\" when mirroring via SWR ddn-k8s)."
  type        = string
  default     = ""
}

variable "apisix_ghcr_registry" {
  description = "Optional mirror/CR/Harbor prefix overriding ghcr.io for the APISIX ADC sidecar (ghcr.io/api7/adc). In Mainland China set e.g. swr.cn-north-4.myhuaweicloud.com/ddn-k8s/ghcr.io or your private CR."
  type        = string
  default     = ""
}

variable "enable_apisix_egress" {
  description = "Route Zhihu, MiniMax, Hunyuan 3D, Tencent Web Search, and Volcengine Ark outbound calls through the in-cluster Apache APISIX egress gateway (deploy/k8s/apisix-egress.example.yaml)."
  type        = bool
  default     = false
}

variable "ingress_class_name" {
  description = "Kubernetes ingressClassName patched into deploy/k8s/ingress.yaml."
  type        = string
  default     = "apisix"
}

variable "ingress_clb_spec" {
  description = "Volcengine CLB spec used by the APISIX gateway LoadBalancer Service (small_1, small_2, medium_1, ...)."
  type        = string
  default     = "small_1"
}

variable "ingress_clb_bandwidth_mbps" {
  description = "Peak public EIP bandwidth (Mbps) for the APISIX gateway CLB."
  type        = number
  default     = 20
}

variable "ebs_storage_type" {
  description = "Volcengine EBS disk tier used by TuGantry per-user Runtime PVCs (ESSD_PL0, ESSD_PL1, ESSD_FlexPL)."
  type        = string
  default     = "ESSD_PL0"
}

variable "runtime_storage_class_name" {
  description = "StorageClass name referenced by RUNTIME_STORAGE_CLASS for per-user workspace PVCs."
  type        = string
  default     = "tugantry-ebs-retain"
}

variable "enable_storage_lifecycle" {
  description = "Enable cold-PVC CSI VolumeSnapshot archiving (installs snapshot-controller addon, VolumeSnapshotClass, and tugantry-storage-controller)."
  type        = bool
  default     = false
}

variable "enable_runtime_image_cache" {
  description = "Deploy the tugantry-runtime-image-cache DaemonSet to pre-warm runtime and browser images on every Linux node."
  type        = bool
  default     = true
}

variable "snapshot_controller_addon_version" {
  description = "Optional explicit version for snapshot-controller addon when enable_storage_lifecycle is true."
  type        = string
  default     = ""
}

# ---------------------------------------------------------------------------
# TOS S3 Object Storage (Infrastructure Only - No LLM Coupling)
# ---------------------------------------------------------------------------

variable "enable_tos_s3" {
  description = "Create a private Volcengine TOS bucket and least-privilege IAM sub-user key for media/semantic asset storage."
  type        = bool
  default     = true
}

variable "tos_bucket_name" {
  description = "Optional globally unique TOS bucket name. When empty, a unique name with var.name_prefix is generated."
  type        = string
  default     = ""
}

variable "tos_storage_class" {
  description = "TOS bucket storage class (STANDARD, IA, ARCHIVE_FR, COLD_ARCHIVE)."
  type        = string
  default     = "STANDARD"
}

variable "tos_prefix" {
  description = "Object key prefix inside the TOS bucket (e.g. prod/videos)."
  type        = string
  default     = "prod/videos"
}

variable "tos_use_internal_endpoint" {
  description = "Use Volcengine same-region internal S3 endpoint (https://tos-s3-<region>.ivolces.com) from inside VKE pods."
  type        = bool
  default     = true
}

# ---------------------------------------------------------------------------
# Database: Bundled StatefulSet vs Managed Volcengine RDS PostgreSQL
# ---------------------------------------------------------------------------

variable "enable_rds_postgresql" {
  description = "Provision managed Volcengine RDS for PostgreSQL instead of the bundled in-cluster postgres.yaml StatefulSet."
  type        = bool
  default     = false
}

variable "rds_db_engine_version" {
  description = "Volcengine RDS PostgreSQL engine version (e.g. PostgreSQL_15, PostgreSQL_16)."
  type        = string
  default     = "PostgreSQL_16"
}

variable "rds_node_spec" {
  description = "Volcengine RDS PostgreSQL instance spec (e.g. rds.postgres.1c2g, rds.postgres.2c4g)."
  type        = string
  default     = "rds.postgres.1c2g"
}

variable "rds_storage_space_gb" {
  description = "Volcengine RDS PostgreSQL storage in GiB."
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
# Optional Managed Volcengine Container Registry (CR)
# ---------------------------------------------------------------------------

variable "enable_volcengine_cr" {
  description = "Provision an optional managed Volcengine Container Registry (CR) instance, namespace, private VPC endpoint, and auto-wired Kubernetes imagePullSecret."
  type        = bool
  default     = false
}

variable "cr_registry_name" {
  description = "Optional Volcengine CR instance name (3-30 lowercase alphanumeric/hyphen chars). Leave empty to generate <name_prefix>-cr-<suffix>."
  type        = string
  default     = ""

  validation {
    condition     = trimspace(var.cr_registry_name) == "" || can(regex("^[a-z0-9][a-z0-9-]{1,28}[a-z0-9]$", trimspace(var.cr_registry_name)))
    error_message = "cr_registry_name must be empty or 3-30 lowercase alphanumeric/hyphen characters."
  }
}

variable "cr_registry_type" {
  description = "Volcengine CR edition when enable_volcengine_cr is true: Micro (cost-effective starter/500GiB) or Enterprise (99.9% SLA and P2P acceleration)."
  type        = string
  default     = "Micro"

  validation {
    condition     = contains(["Micro", "Enterprise"], var.cr_registry_type)
    error_message = "cr_registry_type must be Micro or Enterprise."
  }
}

variable "cr_registry_password" {
  description = "Optional static password for the Volcengine CR user (8-20 chars mixing uppercase, lowercase, digits, and special chars). Leave empty to auto-generate into Terraform state and secret.yaml."
  type        = string
  default     = ""
  sensitive   = true
}

variable "cr_namespace_name" {
  description = "Volcengine CR namespace created inside the registry when enable_volcengine_cr is true."
  type        = string
  default     = "tugantry"

  validation {
    condition     = can(regex("^[a-z0-9][a-z0-9._-]{0,88}[a-z0-9]$", var.cr_namespace_name))
    error_message = "cr_namespace_name must be 2-90 lowercase alphanumeric, dot, underscore, or hyphen characters."
  }
}

variable "cr_public_endpoint_enabled" {
  description = "Enable the Volcengine CR public internet endpoint (keep false for VPC-only access; set true with cr_public_endpoint_acl_cidrs when pushing images from outside the VPC)."
  type        = bool
  default     = false
}

variable "cr_public_endpoint_acl_cidrs" {
  description = "CIDR allowlist entries permitted to reach the CR public endpoint when enable_volcengine_cr and cr_public_endpoint_enabled are true (e.g. [\"203.0.113.10/32\"])."
  type        = list(string)
  default     = []
}

variable "cr_create_repositories" {
  description = "Pre-create private Volcengine CR repositories for the five core TuGantry images (plus cr_additional_repositories)."
  type        = bool
  default     = true
}

variable "cr_additional_repositories" {
  description = "Optional extra private CR repository names to pre-create under cr_namespace_name (e.g. [\"filebrowser\"])."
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
  description = "Container image registry prefix hosting tugantry-backend, tugantry-frontend, tugantry-runtime-*, and tugantry-browser. When enable_volcengine_cr is true and this keeps the default ghcr.io/tugantry, workloads automatically target the provisioned CR namespace."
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
  description = "Optional image override for bundled postgres.yaml (for example swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io/postgres:16-alpine or a Volcengine CR mirror)."
  type        = string
  default     = ""
}

variable "image_pull_secret_name" {
  description = "Optional docker-registry Secret name in var.namespace for private Harbor or external CR pulls. When enable_volcengine_cr is true and this is empty, Terraform renders and wires volcengine-cr-pull-secret automatically."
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
  description = "Container image reference for bundled Keycloak (override with a private Volcengine CR mirror if quay.io is slow)."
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
  description = "OIDC Issuer URL reachable from tugantry-backend (required when auth_mode = oidc)."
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
  description = "OIDC confidential client secret (required when auth_mode = oidc)."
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
  description = "Comma-separated OIDC usernames, emails, or subject IDs granted TuGantry admin privileges (for example alice@example.com,bob)."
  type        = string
  default     = ""
}

variable "oidc_ca_pem" {
  description = "Optional custom PEM CA certificate trusted by tugantry-backend when validating external OIDC_ISSUER HTTPS endpoints."
  type        = string
  default     = ""
}

variable "enable_network_policy" {
  description = "Include deploy/k8s/network-policy.yaml (enable only when cluster CNI supports NetworkPolicy enforcement)."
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
  description = "Container image reference for in-cluster LiteLLM Proxy (override with a private Volcengine CR or mainland mirror if ghcr.io is slow)."
  type        = string
  default     = "ghcr.io/berriai/litellm:v1.114.2"
}

variable "litellm_db_schema" {
  description = "PostgreSQL schema name used exclusively by LiteLLM inside TuGantry's PostgreSQL database."
  type        = string
  default     = "litellm"
}

variable "litellm_upstream_model" {
  description = "Upstream LiteLLM model target routed for platform model alias deepseek-flash (for example deepseek/deepseek-chat or openai/qwen-max)."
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
  description = "Optional external LiteLLM Admin key when enable_litellm=false and connecting to an existing enterprise LiteLLM gateway."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_user_prefix" {
  description = "Lowercase DNS-safe user prefix passed as LITELLM_USER_PREFIX to isolate virtual keys across deployments."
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
  description = "Independent LLM API base URL when enable_litellm=false (e.g. https://api.deepseek.com/v1, LiteLLM, OneAPI, vLLM, or Ollama)."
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
  description = "Independent LLM API key injected into tugantry-litellm-secrets (or tugantry-model-secrets when enable_litellm=false). Kept separate from Volcengine AK/SK; leave empty at infra-provision time to fill generated/k8s/secret.yaml before kubectl apply."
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
  description = "Enable Video Library and Semantic Image Library (requires enable_workers=true, enable_tos_s3=true, and volc_asr_api_key)."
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
  description = "Optional path to an external TuGantry extension Kustomize directory (e.g. ../../../examples/enterprise-extension/deploy/k8s) applied on top of VKE manifests by deploy.sh."
  type        = string
  default     = ""
}

variable "extension_image_registry" {
  description = "Optional container registry prefix override for extension Deployments when extension_dir is set (keeps extension manifest images unchanged when empty)."
  type        = string
  default     = ""
}

variable "extension_image_tag" {
  description = "Optional tag override for extension Deployments when extension_dir is set (defaults to worker_image_tag / image_tag when extension_image_registry is set, or keeps manifest tags otherwise)."
  type        = string
  default     = ""
}

variable "extension_secret_file" {
  description = "Optional path to an extension Secrets YAML applied before extension Kustomize manifests (defaults to <extension_dir>/secret.local.yaml if present)."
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
