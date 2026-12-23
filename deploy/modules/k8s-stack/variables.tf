variable "output_dir" {
  description = "Directory where rendered kubeconfig, k8s/, apisix-values.yaml, and deploy.env are written."
  type        = string
}

variable "k8s_source_dir" {
  description = "Path to deploy/k8s source directory for template files (e.g. apisix-egress.example.yaml, workers/backend-env-patch.yaml)."
  type        = string
}

variable "cloud_id" {
  description = "Short cloud identifier passed through to deploy.env (vke | ack | tke)."
  type        = string
}

variable "region" {
  description = "Cloud provider region."
  type        = string
}

variable "namespace" {
  description = "Target Kubernetes namespace for TuGantry workloads."
  type        = string
  default     = "tugantry"
}

variable "name_prefix" {
  description = "Resource name prefix."
  type        = string
}

variable "kubeconfig_yaml" {
  description = "Rendered cluster kubeconfig YAML content."
  type        = string
  sensitive   = true
}

variable "public_domain" {
  description = "Public hostname (empty when using IP-only CLB access)."
  type        = string
  default     = ""
}

variable "public_scheme" {
  description = "Explicit URL scheme (http or https), or empty to auto-detect."
  type        = string
  default     = ""
}

variable "cookie_secure" {
  description = "Optional explicit override for COOKIE_SECURE (null = auto from effective scheme)."
  type        = bool
  default     = null
}

variable "ingress_class_name" {
  description = "Kubernetes IngressClass name."
  type        = string
  default     = "apisix"
}

variable "install_apisix_helm" {
  description = "Whether deploy.sh installs Apache APISIX via Helm."
  type        = bool
  default     = true
}

variable "apisix_namespace" {
  description = "Kubernetes namespace for Apache APISIX."
  type        = string
  default     = "ingress-apisix"
}

variable "apisix_release_name" {
  description = "Helm release name for Apache APISIX."
  type        = string
  default     = "apisix"
}

variable "apisix_chart_version" {
  description = "Optional Apache APISIX Helm chart version."
  type        = string
  default     = ""
}

variable "apisix_docker_registry" {
  description = "Optional mirror registry for APISIX images."
  type        = string
  default     = ""
}

variable "apisix_image_tag" {
  description = "Optional image tag override for APISIX."
  type        = string
  default     = ""
}

variable "apisix_ghcr_registry" {
  description = "Optional mirror registry for ghcr.io images used by APISIX (api7/adc)."
  type        = string
  default     = ""
}

variable "apisix_replica_count" {
  description = "Replica count for APISIX gateway Pods."
  type        = number
  default     = 1
}

variable "apisix_external_traffic_policy" {
  description = "LoadBalancer Service externalTrafficPolicy (Local | Cluster)."
  type        = string
  default     = "Local"
}

variable "apisix_service_annotations" {
  description = "Cloud-specific LoadBalancer annotations for APISIX gateway Service."
  type        = map(string)
  default     = {}
}

variable "apisix_tls_explicit_enabled" {
  description = "Whether APISIX Helm service.tls includes an explicit enabled flag tied to effective TLS secret."
  type        = bool
  default     = false
}

variable "enable_apisix_egress" {
  description = "Whether to render APISIX egress routes and inject egress base URLs into tugantry-config."
  type        = bool
  default     = false
}

variable "enable_https_redirect" {
  description = "Whether to add APISIX http-to-https redirect annotation when TLS is enabled."
  type        = bool
  default     = false
}

variable "ingress_tls_secret_name" {
  description = "Pre-existing TLS Secret name in target namespace."
  type        = string
  default     = ""
}

variable "enable_self_signed_https" {
  description = "Whether deploy.sh generates a self-signed TLS Secret."
  type        = bool
  default     = false
}

variable "self_signed_tls_secret_name" {
  description = "Secret name for self-signed HTTPS certificate."
  type        = string
  default     = "tugantry-self-signed-tls"
}

variable "enable_connector_frp" {
  description = "Whether to enable bundled connector FRP StatefulSet and APISIX TCP stream."
  type        = bool
  default     = false
}

variable "connector_frp_host" {
  description = "External hostname for connector FRP clients."
  type        = string
  default     = ""
}

variable "connector_frp_port" {
  description = "External TCP port for connector FRP."
  type        = number
  default     = 7000
}

variable "enable_connector_downloads" {
  description = "Whether to deploy tugantry-connector-downloads server and expose /downloads/connector Ingress path."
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
  description = "Whether to deploy tugantry-android-downloads server and expose /downloads/android Ingress path."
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

variable "enable_network_policy" {
  description = "Whether to include base/network-policy.yaml in Kustomize."
  type        = bool
  default     = true
}

variable "storage_class_name" {
  description = "Runtime PVC StorageClass name."
  type        = string
}

variable "storage_provisioner" {
  description = "CSI provisioner driver name for the runtime StorageClass."
  type        = string
}

variable "storage_class_annotations" {
  description = "Optional metadata annotations on the StorageClass."
  type        = map(string)
  default     = {}
}

variable "storage_parameters" {
  description = "Cloud-specific CSI StorageClass parameters."
  type        = map(string)
}

variable "enable_storage_lifecycle" {
  description = "Whether to deploy tugantry-storage-controller."
  type        = bool
  default     = false
}

variable "enable_snapshot_class" {
  description = "Whether to render storage-snapshot.yaml VolumeSnapshotClass manifest."
  type        = bool
  default     = false
}

variable "snapshot_class_name" {
  description = "VolumeSnapshotClass resource name."
  type        = string
  default     = "tugantry-ebs-snapshot"
}

variable "snapshot_csi_driver_env" {
  description = "Optional RUNTIME_STORAGE_CSI_DRIVERS env value for storage-controller (empty omits env override)."
  type        = string
  default     = ""
}

variable "runtime_resource_profile" {
  description = "RUNTIME_RESOURCE_PROFILE value in tugantry-config."
  type        = string
  default     = "standard"
}

variable "enable_runtime_image_cache" {
  description = "Whether to include DaemonSet runtime-image-cache."
  type        = bool
  default     = true
}

variable "use_external_database" {
  description = "Whether PostgreSQL is external/managed instead of bundled tugantry-postgres StatefulSet."
  type        = bool
  default     = false
}

variable "database_url" {
  description = "Database URL wired into tugantry-backend-secrets (empty uses generated bundled postgres URL)."
  type        = string
  default     = ""
  sensitive   = true
}

variable "postgres_password" {
  description = "Managed database password when use_external_database = true without explicit external URL (or explicit bundled postgres password)."
  type        = string
  default     = ""
  sensitive   = true
}

variable "pg_db_name" {
  description = "PostgreSQL database name."
  type        = string
  default     = "tugantry"
}

variable "pg_ssl_mode" {
  description = "Default PostgreSQL sslmode."
  type        = string
  default     = "disable"
}

variable "pg_relax_ssl" {
  description = "Value of PG_RELAX_SSL in tugantry-config."
  type        = string
  default     = "true"
}

variable "keycloak_db_host" {
  description = "Explicit Keycloak PostgreSQL host override (empty defaults to tugantry-postgres when bundled)."
  type        = string
  default     = ""
}

variable "keycloak_db_port" {
  description = "Explicit Keycloak PostgreSQL port override."
  type        = string
  default     = "5432"
}

variable "keycloak_db_name" {
  description = "Explicit Keycloak PostgreSQL DB name override."
  type        = string
  default     = ""
}

variable "keycloak_db_user" {
  description = "Explicit Keycloak PostgreSQL user override."
  type        = string
  default     = ""
}

variable "keycloak_db_password" {
  description = "Explicit Keycloak PostgreSQL password override (empty uses effective postgres password)."
  type        = string
  default     = ""
  sensitive   = true
}

variable "keycloak_db_query" {
  description = "Query string (without leading ?) for Keycloak JDBC URL."
  type        = string
  default     = ""
}

variable "enable_s3" {
  description = "Whether object storage (TOS/OSS/COS S3) is enabled."
  type        = bool
  default     = false
}

variable "s3_endpoint" {
  description = "S3-compatible endpoint URL."
  type        = string
  default     = ""
}

variable "s3_bucket" {
  description = "Provisioned bucket name."
  type        = string
  default     = ""
}

variable "s3_prefix" {
  description = "Object key prefix."
  type        = string
  default     = "tugantry"
}

variable "s3_access_key" {
  description = "Scoped IAM/RAM/CAM access key for S3 bucket."
  type        = string
  default     = ""
  sensitive   = true
}

variable "s3_secret_key" {
  description = "Scoped IAM/RAM/CAM secret key for S3 bucket."
  type        = string
  default     = ""
  sensitive   = true
}

variable "enable_cr" {
  description = "Whether cloud-managed container registry is enabled."
  type        = bool
  default     = false
}

variable "cr_label" {
  description = "Human label for managed CR in deploy summary (e.g. Volcengine CR, Alibaba Cloud ACR Enterprise, Tencent Cloud TCR)."
  type        = string
  default     = "Managed CR"
}

variable "cr_instance_id" {
  description = "Optional cloud CR instance ID."
  type        = string
  default     = ""
}

variable "cr_registry_domain" {
  description = "Private/VPC CR domain used in cluster."
  type        = string
  default     = ""
}

variable "cr_public_domain" {
  description = "Optional public CR domain for CI push."
  type        = string
  default     = ""
}

variable "cr_image_registry" {
  description = "Full CR registry/namespace prefix when enable_cr = true."
  type        = string
  default     = ""
}

variable "cr_public_image_registry" {
  description = "Optional public CR registry/namespace prefix for CI push."
  type        = string
  default     = ""
}

variable "cr_registry_username" {
  description = "CR login username."
  type        = string
  default     = ""
}

variable "cr_registry_password" {
  description = "Optional CR login password for deploy hints / Secret creation."
  type        = string
  default     = ""
  sensitive   = true
}

variable "create_cr_pull_secret" {
  description = "Whether to render dockerconfigjson pull Secret when using managed CR."
  type        = bool
  default     = false
}

variable "image_pull_secret_name" {
  description = "Effective Kubernetes imagePullSecret name (empty disables imagePullSecrets patches)."
  type        = string
  default     = ""
}

variable "cr_auths" {
  description = "Map of registry domain -> {username, password} encoded into dockerconfigjson pull Secret."
  type = map(object({
    username = string
    password = string
  }))
  default   = {}
  sensitive = true
}

variable "image_registry" {
  description = "User-configured image_registry variable."
  type        = string
  default     = "ghcr.io/tugantry"
}

variable "image_tag" {
  description = "Container image tag for platform components."
  type        = string
  default     = "latest"
}

variable "worker_image_tag" {
  description = "Optional override tag for worker deployments."
  type        = string
  default     = ""
}

variable "file_browser_image" {
  description = "filebrowser container image."
  type        = string
}

variable "postgres_image" {
  description = "Optional mirror/override for bundled postgres image."
  type        = string
  default     = ""
}

variable "auth_mode" {
  description = "Authentication mode (oidc | builtin)."
  type        = string
  default     = "oidc"
}

variable "enable_keycloak" {
  description = "Whether to deploy bundled Keycloak when oidc_issuer is empty."
  type        = bool
  default     = true
}

variable "keycloak_image" {
  description = "Keycloak container image."
  type        = string
  default     = ""
}

variable "keycloak_db_schema" {
  description = "Database schema for Keycloak."
  type        = string
  default     = "keycloak"
}

variable "keycloak_admin_password" {
  description = "Optional explicit Keycloak admin password."
  type        = string
  default     = ""
  sensitive   = true
}

variable "admin_password" {
  description = "Optional explicit platform admin password."
  type        = string
  default     = ""
  sensitive   = true
}

variable "session_secret" {
  description = "Optional explicit backend session secret."
  type        = string
  default     = ""
  sensitive   = true
}

variable "bridge_token" {
  description = "Optional explicit runtime bridge token."
  type        = string
  default     = ""
  sensitive   = true
}

variable "oidc_issuer" {
  description = "External OIDC issuer URL (empty uses bundled Keycloak if enabled)."
  type        = string
  default     = ""
}

variable "oidc_public_issuer" {
  description = "Optional browser-facing OIDC issuer URL."
  type        = string
  default     = ""
}

variable "oidc_client_id" {
  description = "OIDC client ID."
  type        = string
  default     = ""
}

variable "oidc_client_secret" {
  description = "OIDC client secret."
  type        = string
  default     = ""
  sensitive   = true
}

variable "oidc_redirect_url" {
  description = "Optional explicit OIDC callback URL (empty uses <public_url>/api/v1/auth/callback)."
  type        = string
  default     = ""
}

variable "oidc_required_role" {
  description = "Optional required OIDC role."
  type        = string
  default     = ""
}

variable "oidc_admin_role" {
  description = "Optional admin OIDC role."
  type        = string
  default     = ""
}

variable "oidc_admin_users" {
  description = "Comma-separated bootstrap OIDC admin usernames."
  type        = string
  default     = ""
}

variable "oidc_ca_pem" {
  description = "Custom CA certificate PEM for OIDC issuer."
  type        = string
  default     = ""
}

variable "enable_litellm" {
  description = "Whether to deploy bundled LiteLLM Proxy."
  type        = bool
  default     = true
}

variable "litellm_image" {
  description = "LiteLLM container image."
  type        = string
  default     = ""
}

variable "litellm_db_schema" {
  description = "Database schema for LiteLLM."
  type        = string
  default     = "litellm"
}

variable "litellm_upstream_model" {
  description = "Default upstream model exposed through LiteLLM."
  type        = string
  default     = ""
}

variable "litellm_upstream_base_url" {
  description = "Upstream OpenAI-compatible base URL for LiteLLM."
  type        = string
  default     = ""
}

variable "litellm_master_key" {
  description = "Optional explicit LiteLLM master key."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_admin_key" {
  description = "Optional external LiteLLM admin key."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_user_prefix" {
  description = "LiteLLM virtual key user prefix."
  type        = string
  default     = ""
}

variable "llm_provider" {
  description = "Direct LLM provider when LiteLLM is disabled."
  type        = string
  default     = "deepseek"
}

variable "llm_base_url" {
  description = "Direct LLM API base URL when LiteLLM is disabled."
  type        = string
  default     = ""
}

variable "llm_model" {
  description = "Default LLM model ID."
  type        = string
  default     = "deepseek-chat"
}

variable "llm_models" {
  description = "Comma-separated LiteLLM model list."
  type        = string
  default     = ""
}

variable "allow_private_llm_endpoints" {
  description = "Whether private/cluster LLM endpoints are permitted."
  type        = bool
  default     = true
}

variable "llm_api_key" {
  description = "Primary upstream LLM API key."
  type        = string
  default     = ""
  sensitive   = true
}

variable "deepseek_api_key" {
  description = "Optional explicit DeepSeek API key fallback when LiteLLM is disabled."
  type        = string
  default     = ""
  sensitive   = true
}

variable "litellm_api_key" {
  description = "Optional explicit LiteLLM API key fallback when LiteLLM is disabled."
  type        = string
  default     = ""
  sensitive   = true
}

variable "anthropic_api_key" {
  description = "Optional explicit Anthropic API key when LiteLLM is disabled."
  type        = string
  default     = ""
  sensitive   = true
}

variable "enable_workers" {
  description = "Whether optional isolated worker deployments are enabled."
  type        = bool
  default     = false
}

variable "enable_video_library" {
  description = "Whether Video Library & Semantic Image Library are enabled."
  type        = bool
  default     = false
}

variable "volc_asr_api_key" {
  description = "Volcengine ASR API key required when enable_video_library = true."
  type        = string
  default     = ""
  sensitive   = true
}

variable "app_brand_name" {
  description = "Frontend/backend brand display name."
  type        = string
  default     = "TuGantry"
}

variable "app_brand_eyebrow" {
  description = "Frontend login/nav brand eyebrow text."
  type        = string
  default     = ""
}

variable "app_brand_tagline" {
  description = "Frontend login subtitle text."
  type        = string
  default     = ""
}

variable "app_assistant_label" {
  description = "Frontend assistant display label."
  type        = string
  default     = ""
}

variable "extension_dir" {
  description = "Optional external enterprise extension Kustomize directory."
  type        = string
  default     = ""
}

variable "extension_image_registry" {
  description = "Optional extension container image registry override."
  type        = string
  default     = ""
}

variable "extension_image_tag" {
  description = "Optional extension container image tag override."
  type        = string
  default     = ""
}

variable "extension_secret_file" {
  description = "Optional extension Secret YAML path."
  type        = string
  default     = ""
}
