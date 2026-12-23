variable "tencentcloud_secret_id" {
  type        = string
  description = "Optional Tencent Cloud SecretId override. Leave empty to use TENCENTCLOUD_SECRET_ID or Tencent CLI credentials."
  default     = ""
  sensitive   = true
}

variable "tencentcloud_secret_key" {
  type        = string
  description = "Optional Tencent Cloud SecretKey override. Leave empty to use TENCENTCLOUD_SECRET_KEY or Tencent CLI credentials."
  default     = ""
  sensitive   = true
}

variable "region" {
  type        = string
  description = "Tencent Cloud region (for example ap-shanghai, ap-beijing, ap-guangzhou, ap-singapore)."
  default     = "ap-shanghai"
}

variable "name_prefix" {
  type        = string
  description = "Resource name prefix (lowercase letters, digits, and hyphens)."
  default     = "tugantry"

  validation {
    condition     = can(regex("^[a-z][a-z0-9-]{1,22}[a-z0-9]$", var.name_prefix))
    error_message = "name_prefix must start with a lowercase letter, use only lowercase letters/digits/hyphens, and be 3-24 characters long."
  }
}

variable "tags" {
  type        = map(string)
  description = "Common resource tags applied to Tencent Cloud resources."
  default = {
    managed-by = "terraform"
    app        = "tugantry"
  }
}

variable "availability_zones" {
  type        = list(string)
  description = "Optional explicit Availability Zones (for example [\"ap-shanghai-2\", \"ap-shanghai-5\"]). Leave empty to auto-select."
  default     = []
}

variable "vpc_cidr" {
  type        = string
  description = "CIDR block for the dedicated TKE VPC."
  default     = "10.16.0.0/16"
}

variable "public_subnet_cidr" {
  type        = string
  description = "Public subnet CIDR for NAT Gateway and Internet-facing CLB."
  default     = "10.16.0.0/24"
}

variable "private_subnet_cidrs" {
  type        = list(string)
  description = "Private subnet CIDRs for TKE worker nodes, Pods, and optional TencentDB for PostgreSQL / TCR VPC access."
  default     = ["10.16.16.0/20", "10.16.32.0/20"]

  validation {
    condition     = length(var.private_subnet_cidrs) >= 1
    error_message = "At least one private subnet CIDR is required."
  }
}

variable "nat_bandwidth_mbps" {
  type        = number
  description = "NAT Gateway maximum public bandwidth tier in Mbps (20, 50, 100, 200, 500, 1000, 2000, or 5000)."
  default     = 100

  validation {
    condition     = contains([20, 50, 100, 200, 500, 1000, 2000, 5000], var.nat_bandwidth_mbps)
    error_message = "nat_bandwidth_mbps must be one of 20, 50, 100, 200, 500, 1000, 2000, or 5000."
  }
}

variable "nat_eip_bandwidth_mbps" {
  type        = number
  description = "NAT EIP outbound bandwidth cap in Mbps (TRAFFIC_POSTPAID_BY_HOUR)."
  default     = 100
}

variable "nat_eip_isp" {
  type        = string
  description = "NAT EIP ISP line (BGP, CMCC, CTCC, or CUCC)."
  default     = "BGP"
}

variable "nat_product_version" {
  type        = number
  description = "NAT Gateway product version (1 = traditional NAT, 2 = standard NAT)."
  default     = 2

  validation {
    condition     = contains([1, 2], var.nat_product_version)
    error_message = "nat_product_version must be 1 or 2."
  }
}

variable "kubernetes_version" {
  type        = string
  description = "Optional TKE Kubernetes version (leave null to let Tencent Cloud select the region default)."
  default     = null
}

variable "cluster_level" {
  type        = string
  description = "Managed TKE control-plane specification level (for example L5, L20, L50, L100)."
  default     = "L5"
}

variable "auto_upgrade_cluster_level" {
  type        = bool
  description = "Automatically upgrade the Managed TKE control-plane level as node/pod scale grows."
  default     = true
}

variable "network_type" {
  type        = string
  description = "TKE container network plugin: GR (GlobalRouter) or VPC-CNI."
  default     = "GR"

  validation {
    condition     = contains(["GR", "VPC-CNI"], var.network_type)
    error_message = "network_type must be either GR or VPC-CNI."
  }
}

variable "vpc_cni_type" {
  type        = string
  description = "ENI mode when network_type is VPC-CNI: tke-route-eni (shared multi-IP) or tke-direct-eni."
  default     = "tke-route-eni"

  validation {
    condition     = contains(["tke-route-eni", "tke-direct-eni"], var.vpc_cni_type)
    error_message = "vpc_cni_type must be tke-route-eni or tke-direct-eni."
  }
}

variable "pod_cidr" {
  type        = string
  description = "Pod CIDR block when network_type is GR."
  default     = "172.24.0.0/16"
}

variable "service_cidr" {
  type        = string
  description = "Kubernetes Service CIDR block (must not overlap vpc_cidr or pod_cidr; prefix /17 to /27 so TKE cluster_max_service_num matches capacity)."
  default     = "172.30.0.0/20"

  validation {
    condition     = can(tonumber(split("/", var.service_cidr)[1])) && tonumber(split("/", var.service_cidr)[1]) >= 17 && tonumber(split("/", var.service_cidr)[1]) <= 27
    error_message = "service_cidr must include a prefix length between /17 and /27."
  }
}

variable "max_pods_per_node" {
  type        = number
  description = "Maximum Pods per node (4-256, powers of 2 supported by TKE)."
  default     = 64

  validation {
    condition     = var.max_pods_per_node >= 4 && var.max_pods_per_node <= 256
    error_message = "max_pods_per_node must be between 4 and 256."
  }
}

variable "delete_protection_enabled" {
  type        = bool
  description = "Enable deletion protection for TKE, node pool, COS bucket cleanup, PostgreSQL, and TCR. Set true in production."
  default     = false
}

variable "cluster_public_access" {
  type        = bool
  description = "Expose TKE kube-apiserver over a public EIP so deploy.sh can run from outside the VPC."
  default     = true
}

variable "api_server_public_cidrs" {
  type        = list(string)
  description = "Allowed public CIDRs for TKE kube-apiserver when cluster_public_access=true. Restrict to your operator IP/CIDR in production."
  default     = ["0.0.0.0/0"]
}

variable "api_server_public_bandwidth_mbps" {
  type        = number
  description = "Outbound bandwidth cap (Mbps) for TKE public kube-apiserver CLB when cluster_public_access=true."
  default     = 10
}

variable "node_instance_type" {
  type        = string
  description = "Primary CVM instance type for the TKE worker node pool (for example SA5.LARGE16, SA9.LARGE16, or S5.LARGE16, 4 vCPU / 16 GiB)."
  default     = "SA5.LARGE16"
}

variable "node_backup_instance_types" {
  type        = list(string)
  description = "Fallback CVM instance types if node_instance_type is out of stock in the selected Availability Zone."
  default     = ["SA9.LARGE16", "S9.LARGE16", "S8.LARGE16", "S5.LARGE16", "SA3.LARGE16", "S6.LARGE16", "SA2.LARGE16", "SA2.2XLARGE32", "S5.2XLARGE32"]
}

variable "node_system_disk_type" {
  type        = string
  description = "CVM node system disk type (CLOUD_PREMIUM, CLOUD_SSD, CLOUD_HSSD, or CLOUD_BSSD)."
  default     = "CLOUD_SSD"

  validation {
    condition     = contains(["CLOUD_PREMIUM", "CLOUD_SSD", "CLOUD_HSSD", "CLOUD_BSSD"], var.node_system_disk_type)
    error_message = "node_system_disk_type must be CLOUD_PREMIUM, CLOUD_SSD, CLOUD_HSSD, or CLOUD_BSSD."
  }
}

variable "node_system_disk_size" {
  type        = number
  description = "CVM node system disk size in GiB."
  default     = 100
}

variable "node_os" {
  type        = string
  description = "TKE worker node OS image identifier (defaults to ubuntu22.04x86_64 for Linux kernel >=5.15 Landlock compatibility; set null to use TKE default OS)."
  default     = "ubuntu22.04x86_64"
}

variable "node_desired_count" {
  type        = number
  description = "Initial worker node count when node_enable_auto_scale=false."
  default     = 2
}

variable "node_min_count" {
  type        = number
  description = "Minimum worker node count for the TKE node pool."
  default     = 1
}

variable "node_max_count" {
  type        = number
  description = "Maximum worker node count for the TKE node pool."
  default     = 6
}

variable "node_enable_auto_scale" {
  type        = bool
  description = "Enable TKE cluster autoscaler on the worker node pool."
  default     = false
}

variable "node_ssh_key_ids" {
  type        = list(string)
  description = "Optional Tencent Cloud CVM SSH KeyPair IDs (skey-xxxx) for node login. Leave empty to generate a random password."
  default     = []
}

variable "install_cbs_addon" {
  type        = bool
  description = "Explicitly manage the TKE cbs addon via OpenTofu (leave false if your TKE cluster already preinstalls CBS CSI)."
  default     = false
}

variable "install_metrics_server_addon" {
  type        = bool
  description = "Install the TKE metrics-server addon via OpenTofu."
  default     = false
}

variable "cbs_storage_class_name" {
  type        = string
  description = "Name of the Retain CBS StorageClass rendered for per-user workspace PVCs."
  default     = "tugantry-cbs-retain"
}

variable "cbs_storage_type" {
  type        = string
  description = "Tencent Cloud CBS diskType used in the generated StorageClass (CLOUD_PREMIUM, CLOUD_SSD, CLOUD_HSSD, CLOUD_TSSD, or CLOUD_BASIC)."
  default     = "CLOUD_SSD"

  validation {
    condition     = contains(["CLOUD_PREMIUM", "CLOUD_SSD", "CLOUD_HSSD", "CLOUD_TSSD", "CLOUD_BASIC"], var.cbs_storage_type)
    error_message = "cbs_storage_type must be a supported Tencent Cloud CBS disk type."
  }
}

variable "enable_cbs_snapshot_class" {
  type        = bool
  description = "Include a CBS VolumeSnapshotClass in generated manifests (requires CSI snapshot CRDs installed in TKE)."
  default     = false
}

variable "cbs_volume_snapshot_class_name" {
  type        = string
  description = "Name of the CBS VolumeSnapshotClass when enable_cbs_snapshot_class=true."
  default     = "tugantry-cbs-snapshot"
}

variable "enable_storage_lifecycle_controller" {
  type        = bool
  description = "Deploy tugantry-storage-controller alongside CBS VolumeSnapshotClass for idle PVC archival."
  default     = false
}

variable "enable_runtime_image_cache" {
  type        = bool
  description = "Deploy the tugantry-runtime-image-cache DaemonSet to pre-warm runtime and browser images on every Linux node."
  default     = true
}

variable "enable_apisix_gateway" {
  type        = bool
  description = "Have deploy.sh install Apache APISIX Ingress/Gateway via Helm backed by a Tencent Cloud CLB."
  default     = true
}

variable "apisix_namespace" {
  type        = string
  description = "Kubernetes namespace for Apache APISIX."
  default     = "ingress-apisix"
}

variable "apisix_release_name" {
  type        = string
  description = "Helm release name for Apache APISIX."
  default     = "apisix"
}

variable "apisix_chart_version" {
  type        = string
  description = "Optional Apache APISIX Helm chart version from https://apache.github.io/apisix-helm-chart (leave empty for latest 3.x)."
  default     = ""
}

variable "apisix_docker_registry" {
  type        = string
  description = "Optional registry mirror overriding Docker Hub for APISIX images (apache/apisix and apache/apisix-ingress-controller). In Mainland China set e.g. swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io (with apisix_image_tag = \"3.21.0-debian\")."
  default     = ""
}

variable "apisix_image_tag" {
  type        = string
  description = "Optional explicit image tag override for Apache APISIX (for example 3.21.0-debian when using SWR mirrors)."
  default     = ""
}

variable "apisix_ghcr_registry" {
  type        = string
  description = "Optional mirror/registry prefix overriding ghcr.io for the APISIX ADC sidecar (ghcr.io/api7/adc), e.g. swr.cn-north-4.myhuaweicloud.com/ddn-k8s/ghcr.io."
  default     = ""
}

variable "apisix_clb_charge_type" {
  type        = string
  description = "Tencent Cloud CLB billing mode for APISIX LoadBalancer Service."
  default     = "TRAFFIC_POSTPAID_BY_HOUR"

  validation {
    condition     = contains(["TRAFFIC_POSTPAID_BY_HOUR", "BANDWIDTH_POSTPAID_BY_HOUR"], var.apisix_clb_charge_type)
    error_message = "apisix_clb_charge_type must be TRAFFIC_POSTPAID_BY_HOUR or BANDWIDTH_POSTPAID_BY_HOUR."
  }
}

variable "apisix_clb_bandwidth_mbps" {
  type        = number
  description = "Outbound bandwidth limit in Mbps for the APISIX Internet-facing CLB."
  default     = 50
}

variable "apisix_clb_ingress_cidrs" {
  type        = list(string)
  description = "Source CIDRs permitted through the cluster NodePort security group (TCP 30000-32767) when enable_apisix_gateway=true (CLB preserves client IP when SnatPro is disabled)."
  default     = ["0.0.0.0/0"]
}

variable "apisix_enable_admin" {
  type        = bool
  description = "Keep false unless explicitly integrating an internal APISIX admin control loop."
  default     = false
}

variable "apisix_gateway_replica_count" {
  type        = number
  description = "Replica count for APISIX data-plane gateway Pods."
  default     = 2
}

variable "enable_cos_bucket" {
  type        = bool
  description = "Create a private Tencent Cloud COS bucket plus a scoped CAM sub-user for S3 media object storage."
  default     = true
}

variable "cos_bucket_name" {
  type        = string
  description = "Optional custom COS bucket prefix (without -<APPID>) or full <name>-<appid>. Leave blank to auto-generate."
  default     = ""
}

variable "cos_use_internal_endpoint" {
  type        = bool
  description = "Use Tencent Cloud same-region VPC internal COS HTTPS endpoint (https://cos-internal.<region>.tencentcos.cn)."
  default     = true
}

variable "cos_object_prefix" {
  type        = string
  description = "Key prefix under the COS bucket for TuGantry media objects."
  default     = "prod/videos"
}

variable "enable_managed_postgres" {
  type        = bool
  description = "Provision a managed TencentDB for PostgreSQL instance inside the TKE VPC instead of in-cluster PostgreSQL."
  default     = false
}

variable "pg_version" {
  type        = string
  description = "TencentDB for PostgreSQL major version (12, 13, 14, 15, or 16)."
  default     = "16"

  validation {
    condition     = contains(["12", "13", "14", "15", "16"], var.pg_version)
    error_message = "pg_version must be 12, 13, 14, 15, or 16."
  }
}

variable "pg_cpu" {
  type        = number
  description = "CPU cores for managed TencentDB for PostgreSQL (must match an offered spec in the target zone)."
  default     = 2
}

variable "pg_memory_gb" {
  type        = number
  description = "Memory in GiB for managed TencentDB for PostgreSQL."
  default     = 4
}

variable "pg_storage_gb" {
  type        = number
  description = "Disk size in GiB for managed TencentDB for PostgreSQL (multiples of 10)."
  default     = 50
}

variable "pg_storage_type" {
  type        = string
  description = "TencentDB for PostgreSQL storage type (CLOUD_PREMIUM, CLOUD_SSD, CLOUD_HSSD, or PHYSICAL_LOCAL_SSD)."
  default     = "CLOUD_SSD"

  validation {
    condition     = contains(["CLOUD_PREMIUM", "CLOUD_SSD", "CLOUD_HSSD", "PHYSICAL_LOCAL_SSD"], var.pg_storage_type)
    error_message = "pg_storage_type must be CLOUD_PREMIUM, CLOUD_SSD, CLOUD_HSSD, or PHYSICAL_LOCAL_SSD."
  }
}

variable "pg_db_name" {
  type        = string
  description = "PostgreSQL database name created on managed TencentDB for PostgreSQL."
  default     = "tugantry"
}

variable "pg_username" {
  type        = string
  description = "PostgreSQL application account created on managed TencentDB for PostgreSQL."
  default     = "tugantry"
}

variable "pg_ssl_mode" {
  type        = string
  description = "PostgreSQL sslmode appended to DATABASE_URL when enable_managed_postgres=true (disable, require, verify-ca, verify-full)."
  default     = "require"

  validation {
    condition     = contains(["disable", "require", "verify-ca", "verify-full"], var.pg_ssl_mode)
    error_message = "pg_ssl_mode must be disable, require, verify-ca, or verify-full."
  }
}

variable "pg_relax_ssl" {
  type        = bool
  description = "Optional override for PG_RELAX_SSL in tugantry-config (defaults to true for in-cluster/require SSL, false for verify-ca/verify-full)."
  default     = null
}

variable "external_database_url" {
  type        = string
  description = "Bring-your-own PostgreSQL connection string when enable_managed_postgres=false and you want to bypass in-cluster postgres.yaml."
  default     = ""
  sensitive   = true
}

variable "enable_managed_cr" {
  type        = bool
  description = "Provision a managed Tencent Container Registry (TCR) Enterprise instance with VPC DNS attachment and pull credentials."
  default     = false
}

variable "cr_instance_name" {
  type        = string
  description = "Optional TCR instance name (globally unique, lowercase alphanumeric only). Leave blank to auto-generate."
  default     = ""

  validation {
    condition     = var.cr_instance_name == "" || can(regex("^[a-z0-9]{2,45}$", var.cr_instance_name))
    error_message = "cr_instance_name must be empty or contain only 2-45 lowercase letters and digits."
  }
}

variable "cr_instance_type" {
  type        = string
  description = "TCR Enterprise specification tier: basic, standard, or premium."
  default     = "basic"

  validation {
    condition     = contains(["basic", "standard", "premium"], var.cr_instance_type)
    error_message = "cr_instance_type must be basic, standard, or premium."
  }
}

variable "cr_namespace_name" {
  type        = string
  description = "TCR namespace created inside the managed CR instance."
  default     = "tugantry"
}

variable "cr_repositories" {
  type        = list(string)
  description = "TCR repositories to pre-create inside cr_namespace_name."
  default = [
    "tugantry-backend",
    "tugantry-frontend",
    "tugantry-runtime-pi",
    "tugantry-runtime-codex",
    "tugantry-browser",
    "tugantry-keycloak",
  ]
}

variable "cr_additional_repositories" {
  type        = list(string)
  description = "Optional extra TCR repository names to create inside cr_namespace_name (for example filebrowser or postgres mirrors)."
  default     = []
}

variable "cr_public_endpoint_enabled" {
  type        = bool
  description = "Enable public internet push/pull access on the managed TCR instance."
  default     = false
}

variable "cr_public_access_cidrs" {
  type        = list(string)
  description = "CIDR allowlist for public TCR endpoint access when cr_public_endpoint_enabled=true (the cluster NAT EIP is appended automatically when non-empty)."
  default     = []
}

variable "cr_enable_vpc_domain_dns" {
  type        = bool
  description = "Enable Private DNS (PrivateZone) resolution on the TCR VPC attachment. Keep false unless PrivateZone is activated in your Tencent Cloud account."
  default     = false
}

variable "cr_create_pull_secret" {
  type        = bool
  description = "Render a Kubernetes dockerconfigjson Secret (imagePullSecrets) for TuGantry Pods when enable_managed_cr=true."
  default     = true
}

variable "cr_image_pull_secret_name" {
  type        = string
  description = "Kubernetes imagePullSecret name created in k8s_namespace when enable_managed_cr=true and cr_create_pull_secret=true."
  default     = "tugantry-tcr-pull"
}

variable "k8s_namespace" {
  type        = string
  description = "Target Kubernetes namespace for TuGantry control plane and per-user runtime Pods."
  default     = "tugantry"
}

variable "tugantry_host" {
  type        = string
  description = "Public domain name routed to TuGantry (for example tugantry.example.com). Leave blank to route by path / CLB IP."
  default     = ""
}

variable "public_scheme" {
  type        = string
  description = "Public URL scheme (http or https). Leave blank to pick https when tugantry_host, ingress_tls_secret_name, or enable_self_signed_https is set, else http."
  default     = ""

  validation {
    condition     = contains(["", "http", "https"], var.public_scheme)
    error_message = "public_scheme must be empty, http, or https."
  }
}

variable "ingress_tls_secret_name" {
  type        = string
  description = "Existing Kubernetes TLS Secret in k8s_namespace for HTTPS Ingress termination (leave blank to use HTTP-only or enable_self_signed_https)."
  default     = ""
}

variable "enable_self_signed_https" {
  type        = bool
  description = "Auto-generate a local self-signed CA and leaf TLS certificate (with IP SAN for the APISIX CLB or DNS SAN for tugantry_host) in deploy.sh when ingress_tls_secret_name is blank."
  default     = false
}

variable "self_signed_tls_secret_name" {
  type        = string
  description = "Kubernetes TLS Secret name created in k8s_namespace when enable_self_signed_https=true."
  default     = "tugantry-self-signed-tls"
}

variable "enable_https_redirect" {
  type        = bool
  description = "Redirect HTTP (:80) requests to HTTPS (:443) via Apache APISIX when HTTPS Ingress TLS is enabled."
  default     = true
}

variable "enable_connector_frp" {
  type        = bool
  description = "Deploy Local Computer Connector FRP relay (deploy/k8s/connector-frps.yaml) and APISIX TCP :7000 stream route; auto-binds to the provisioned CLB IP when connector_frp_host and tugantry_host are blank."
  default     = true
}

variable "connector_frp_host" {
  type        = string
  description = "Optional explicit hostname/IP for Connector FRP clients (defaults to tugantry_host, or the provisioned APISIX CLB IP at deploy time)."
  default     = ""
}

variable "connector_frp_port" {
  type        = number
  description = "Public TCP port for Connector FRP relay (default 7000)."
  default     = 7000
}

variable "enable_connector_downloads" {
  type        = bool
  description = "Deploy tugantry-connector-downloads server and expose /downloads/connector Ingress path for Mac/Windows desktop installers."
  default     = true
}

variable "connector_downloads_image" {
  type        = string
  description = "Optional full image reference override for tugantry-connector-downloads."
  default     = ""
}

variable "connector_version" {
  type        = string
  description = "Optional Connector client version label displayed on the Web UI download page."
  default     = ""
}

variable "connector_mac_arm64_download_url" {
  type        = string
  description = "Optional explicit download URL (or /downloads/... path) for macOS Apple Silicon DMG."
  default     = ""
}

variable "connector_mac_x64_download_url" {
  type        = string
  description = "Optional explicit download URL (or /downloads/... path) for macOS Intel x64 DMG."
  default     = ""
}

variable "connector_win_x64_download_url" {
  type        = string
  description = "Optional explicit download URL (or /downloads/... path) for Windows x64 installer."
  default     = ""
}

variable "enable_android_downloads" {
  type        = bool
  description = "Deploy tugantry-android-downloads server and expose /downloads/android Ingress path for Android APK installers."
  default     = false
}

variable "android_downloads_image" {
  type        = string
  description = "Optional full image reference override for tugantry-android-downloads."
  default     = ""
}

variable "android_version" {
  type        = string
  description = "Optional Android client version label displayed on the download page."
  default     = ""
}

variable "android_download_url" {
  type        = string
  description = "Optional explicit download URL (or /downloads/... path) for the Android APK."
  default     = ""
}

variable "auth_mode" {
  type        = string
  description = "Authentication mode: oidc (recommended; bundled Keycloak or external SSO), builtin, or dev."
  default     = "oidc"

  validation {
    condition     = contains(["builtin", "oidc", "dev"], var.auth_mode)
    error_message = "auth_mode must be builtin, oidc, or dev."
  }
}

variable "enable_keycloak" {
  type        = bool
  description = "Deploy bundled in-cluster Keycloak (deploy/k8s/keycloak.yaml) when auth_mode=oidc and oidc_issuer is left blank. Automatically skipped if oidc_issuer is configured for external SSO."
  default     = true
}

variable "keycloak_image" {
  type        = string
  description = "Container image reference for bundled Keycloak (override with a private TCR mirror if quay.io is slow)."
  default     = "quay.io/keycloak/keycloak:26.1.4"
}

variable "keycloak_db_schema" {
  type        = string
  description = "PostgreSQL schema name used exclusively by bundled Keycloak inside TuGantry's PostgreSQL database."
  default     = "keycloak"

  validation {
    condition     = can(regex("^[a-z0-9_]+$", var.keycloak_db_schema))
    error_message = "keycloak_db_schema must contain lowercase letters, digits, or underscores only."
  }
}

variable "keycloak_admin_password" {
  type        = string
  description = "Bootstrap admin password for Keycloak Admin Console (/auth/admin, user kcadmin). Auto-generated if omitted."
  default     = ""
  sensitive   = true
}

variable "cookie_secure" {
  type        = bool
  description = "Override COOKIE_SECURE in tugantry-config (defaults to true only when public_scheme is https)."
  default     = null
}

variable "admin_password" {
  type        = string
  description = "Initial admin password pre-seeded for bundled Keycloak (user admin) or AUTH_MODE=builtin (auto-generated randomly when left blank)."
  default     = ""
  sensitive   = true
}

variable "session_secret" {
  type        = string
  description = "Optional SESSION_SECRET (>=32 chars). Auto-generated if omitted."
  default     = ""
  sensitive   = true
}

variable "bridge_token" {
  type        = string
  description = "Optional RUNTIME_BRIDGE_TOKEN (>=32 chars). Auto-generated if omitted."
  default     = ""
  sensitive   = true
}

variable "runtime_resource_profile" {
  type        = string
  description = "Per-user runtime resource profile: compact or standard."
  default     = "standard"

  validation {
    condition     = contains(["compact", "standard"], var.runtime_resource_profile)
    error_message = "runtime_resource_profile must be compact or standard."
  }
}

variable "oidc_issuer" {
  type        = string
  description = "OIDC discovery issuer base URL when auth_mode=oidc."
  default     = ""
}

variable "oidc_client_id" {
  type        = string
  description = "OIDC client ID when auth_mode=oidc."
  default     = ""
}

variable "oidc_client_secret" {
  type        = string
  description = "OIDC client secret when auth_mode=oidc."
  default     = ""
  sensitive   = true
}

variable "oidc_redirect_url" {
  type        = string
  description = "Optional explicit OIDC callback URL (defaults to <PUBLIC_URL>/api/v1/auth/callback)."
  default     = ""
}

variable "oidc_required_role" {
  type        = string
  description = "Optional required OIDC role/group claim when auth_mode=oidc (defaults to tugantry-user when bundled Keycloak is enabled)."
  default     = ""
}

variable "oidc_admin_role" {
  type        = string
  description = "Optional OIDC role/group claim value that grants TuGantry admin privileges (defaults to tugantry-admin when bundled Keycloak is enabled)."
  default     = ""
}

variable "oidc_admin_users" {
  type        = string
  description = "Comma-separated OIDC usernames, emails, or subject IDs granted TuGantry admin privileges (for example alice@company.com,bob)."
  default     = ""
}

variable "oidc_ca_pem" {
  type        = string
  description = "Optional custom PEM CA certificate trusted by tugantry-backend when validating external OIDC_ISSUER HTTPS endpoints."
  default     = ""
}

variable "image_registry" {
  type        = string
  description = "Container image registry prefix (leave ghcr.io/tugantry for public images, or omit to use managed TCR when enable_managed_cr=true)."
  default     = "ghcr.io/tugantry"
}

variable "image_tag" {
  type        = string
  description = "Pinned image tag for TuGantry containers."
  default     = "v0.1.0"
}

variable "file_browser_image" {
  type        = string
  description = "FileBrowser sidecar image reference."
  default     = "filebrowser/filebrowser:v2.63.18"
}

variable "postgres_image" {
  type        = string
  description = "Optional image override for bundled postgres.yaml (for example swr.cn-north-4.myhuaweicloud.com/ddn-k8s/docker.io/postgres:16-alpine)."
  default     = ""
}

# Model configuration stays completely independent from Tencent Cloud SecretId/SecretKey.
variable "enable_litellm" {
  type        = bool
  description = "Deploy the in-cluster LiteLLM Proxy backed by PostgreSQL (schema=litellm) for per-user virtual keys, usage telemetry, and unified routing."
  default     = true
}

variable "litellm_image" {
  type        = string
  description = "Container image reference for in-cluster LiteLLM Proxy (override with a private TCR or mainland mirror if ghcr.io is slow)."
  default     = "ghcr.io/berriai/litellm:v1.114.2"
}

variable "litellm_db_schema" {
  type        = string
  description = "PostgreSQL schema name used exclusively by LiteLLM inside TuGantry's PostgreSQL database."
  default     = "litellm"
}

variable "litellm_upstream_model" {
  type        = string
  description = "Upstream LiteLLM model target routed for platform model alias deepseek-flash (for example deepseek/deepseek-chat or openai/qwen-max)."
  default     = "deepseek/deepseek-chat"
}

variable "litellm_upstream_base_url" {
  type        = string
  description = "Upstream provider API base URL configured inside the bundled LiteLLM Proxy."
  default     = "https://api.deepseek.com/v1"
}

variable "litellm_master_key" {
  type        = string
  description = "Optional LITELLM_MASTER_KEY / LITELLM_ADMIN_KEY for bundled LiteLLM Proxy (auto-generated when left blank)."
  default     = ""
  sensitive   = true
}

variable "litellm_admin_key" {
  type        = string
  description = "Optional external LiteLLM Admin key when enable_litellm=false and connecting to an existing enterprise LiteLLM gateway."
  default     = ""
  sensitive   = true
}

variable "litellm_user_prefix" {
  type        = string
  description = "Lowercase DNS-safe user prefix passed as LITELLM_USER_PREFIX to isolate virtual keys across deployments."
  default     = "tugantry"
}

variable "llm_provider" {
  type        = string
  description = "Default LLM provider when enable_litellm=false (model keys stay decoupled from Tencent Cloud credentials): deepseek, litellm, or openai-compatible."
  default     = "litellm"

  validation {
    condition     = contains(["deepseek", "litellm", "openai-compatible"], var.llm_provider)
    error_message = "llm_provider must be deepseek, litellm, or openai-compatible."
  }
}

variable "llm_base_url" {
  type        = string
  description = "Base URL of your independent DeepSeek / OpenAI-compatible / LiteLLM endpoint (used when enable_litellm=false)."
  default     = "http://tugantry-litellm:4000/v1"
}

variable "llm_model" {
  type        = string
  description = "Default LLM model ID."
  default     = "deepseek-flash"
}

variable "litellm_models" {
  type        = string
  description = "Comma-separated model list displayed in Settings."
  default     = "deepseek-flash"
}

variable "allow_private_llm_endpoints" {
  type        = bool
  description = "Set true when routing LLM_BASE_URL to an internal cluster or private VPC gateway (automatically enabled when enable_litellm=true)."
  default     = true
}

variable "llm_api_key" {
  type        = string
  description = "Optional generic LLM API key (can also be entered in the Web UI after deployment)."
  default     = ""
  sensitive   = true
}

variable "deepseek_api_key" {
  type        = string
  description = "Optional DeepSeek API key (independent from Tencent Cloud; can also be entered in the Web UI after deployment)."
  default     = ""
  sensitive   = true
}

variable "litellm_api_key" {
  type        = string
  description = "Optional LiteLLM proxy/virtual API key."
  default     = ""
  sensitive   = true
}

variable "anthropic_api_key" {
  type        = string
  description = "Optional Anthropic-compatible API key."
  default     = ""
  sensitive   = true
}

variable "enable_apisix_egress" {
  type        = bool
  description = "Route Zhihu, MiniMax, Hunyuan 3D, Tencent Web Search, and Volcengine Ark outbound calls through the in-cluster Apache APISIX egress gateway (deploy/k8s/apisix-egress.example.yaml)."
  default     = false
}

variable "enable_workers" {
  type        = bool
  description = "Deploy optional modular sidecar workers (markitdown, chart, media, ocr-adapter, qichacha, gcx, video-index, xiaohongshu)."
  default     = false
}

variable "worker_image_tag" {
  type        = string
  description = "Optional tag override for worker images in deploy/k8s/workers/ (defaults to image_tag)."
  default     = ""
}

variable "enable_video_library" {
  type        = bool
  description = "Enable Video Library and Semantic Image Library (requires enable_workers=true, enable_cos_bucket=true, and volc_asr_api_key)."
  default     = false
}

variable "volc_asr_api_key" {
  type        = string
  description = "Optional Volcengine BigModel ASR API Key required when enable_video_library=true."
  default     = ""
  sensitive   = true
}

variable "app_brand_name" {
  type        = string
  description = "Runtime UI/backend brand name (defaults to TuGantry for open-source deployments; override for internal company deployments)."
  default     = "TuGantry"
}

variable "app_brand_eyebrow" {
  type        = string
  description = "Optional runtime eyebrow label above brand headings (defaults to uppercased app_brand_name when blank)."
  default     = ""
}

variable "app_brand_tagline" {
  type        = string
  description = "Optional runtime tagline displayed on login and help pages."
  default     = ""
}

variable "app_assistant_label" {
  type        = string
  description = "Optional runtime assistant label (defaults to Agent when blank)."
  default     = ""
}

variable "extension_dir" {
  type        = string
  description = "Optional path to an external TuGantry extension Kustomize directory (e.g. ../../../examples/enterprise-extension/deploy/k8s) layered on top of generated/k8s."
  default     = ""
}

variable "extension_image_registry" {
  type        = string
  description = "Optional image registry prefix override applied to Deployments loaded from extension_dir (leave empty to keep extension_dir defaults)."
  default     = ""
}

variable "extension_image_tag" {
  type        = string
  description = "Optional image tag override applied to Deployments loaded from extension_dir (leave empty to keep extension_dir defaults)."
  default     = ""
}

variable "extension_secret_file" {
  type        = string
  description = "Optional path to an extension Secret YAML applied before extension manifests (defaults to <extension_dir>/secret.local.yaml if present)."
  default     = ""
}
