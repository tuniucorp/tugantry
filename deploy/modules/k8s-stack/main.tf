resource "random_password" "session_secret" {
  count   = var.session_secret == "" ? 1 : 0
  length  = 48
  special = false
}

resource "random_password" "bridge_token" {
  count   = var.bridge_token == "" ? 1 : 0
  length  = 48
  special = false
}

resource "random_password" "incluster_postgres" {
  count   = !var.use_external_database ? 1 : 0
  length  = 32
  special = false
}

resource "random_password" "admin_password" {
  count   = ((var.auth_mode == "builtin" || (var.auth_mode == "oidc" && var.enable_keycloak && trimspace(var.oidc_issuer) == "")) && trimspace(var.admin_password) == "") ? 1 : 0
  length  = 24
  special = false
}

resource "random_password" "keycloak_admin_password" {
  count   = (var.auth_mode == "oidc" && var.enable_keycloak && trimspace(var.oidc_issuer) == "" && trimspace(var.keycloak_admin_password) == "") ? 1 : 0
  length  = 24
  special = false
}

resource "random_password" "oidc_client_secret" {
  count   = (var.auth_mode == "oidc" && var.enable_keycloak && trimspace(var.oidc_issuer) == "" && trimspace(var.oidc_client_secret) == "") ? 1 : 0
  length  = 40
  special = false
}

resource "random_password" "connector_token_key" {
  count   = var.enable_connector_frp ? 1 : 0
  length  = 48
  special = false
}

resource "random_password" "connector_frp_plugin_token" {
  count   = var.enable_connector_frp ? 1 : 0
  length  = 48
  special = false
}

resource "random_password" "litellm_master_key" {
  count   = var.enable_litellm && trimspace(var.litellm_master_key) == "" ? 1 : 0
  length  = 40
  special = false
}

resource "random_password" "litellm_salt_key" {
  count   = var.enable_litellm ? 1 : 0
  length  = 40
  special = false
}

resource "random_password" "apisix_egress_key" {
  count   = (local.apisix_enabled && var.enable_apisix_egress) ? 1 : 0
  length  = 48
  special = false
}

locals {
  apisix_enabled    = var.install_apisix_helm || var.ingress_class_name == "apisix"
  generated_dir     = var.output_dir
  generated_k8s_dir = "${local.generated_dir}/k8s"
  keycloak_enabled  = var.auth_mode == "oidc" && var.enable_keycloak && trimspace(var.oidc_issuer) == ""

  session_secret_effective = var.session_secret != "" ? var.session_secret : random_password.session_secret[0].result
  bridge_token_effective   = var.bridge_token != "" ? var.bridge_token : random_password.bridge_token[0].result
  postgres_pass_effective = var.postgres_password != "" ? var.postgres_password : (
    !var.use_external_database ? random_password.incluster_postgres[0].result : ""
  )
  database_url_effective = var.database_url != "" ? var.database_url : (
    "postgresql://${var.pg_db_name}:${local.postgres_pass_effective}@tugantry-postgres:5432/${var.pg_db_name}?sslmode=disable"
  )

  public_domain_trimmed = trimspace(var.public_domain)
  effective_tls_secret_name = (
    trimspace(var.ingress_tls_secret_name) != "" ? trimspace(var.ingress_tls_secret_name) :
    var.enable_self_signed_https ? trimspace(var.self_signed_tls_secret_name) : ""
  )
  effective_tls_fallback_sni = local.public_domain_trimmed != "" ? local.public_domain_trimmed : "ip-fallback.tugantry.local"
  effective_scheme = var.public_scheme != "" ? var.public_scheme : (
    (local.public_domain_trimmed != "" || local.effective_tls_secret_name != "") ? "https" : "http"
  )
  effective_cookie_secure      = var.cookie_secure != null ? var.cookie_secure : (local.effective_scheme == "https")
  effective_https_redirect     = var.enable_https_redirect && local.effective_scheme == "https" && local.effective_tls_secret_name != "" && var.ingress_class_name == "apisix"
  public_url                   = local.public_domain_trimmed != "" ? "${local.effective_scheme}://${local.public_domain_trimmed}" : "${local.effective_scheme}://localhost:3000"
  oidc_issuer_effective        = trimspace(var.oidc_issuer) != "" ? trimsuffix(trimspace(var.oidc_issuer), "/") : (local.keycloak_enabled ? "${local.public_url}/auth/realms/tugantry" : "")
  oidc_redirect_effective      = trimspace(var.oidc_redirect_url) != "" ? trimspace(var.oidc_redirect_url) : "${local.public_url}/api/v1/auth/callback"
  oidc_client_id_effective     = trimspace(var.oidc_client_id) != "" ? trimspace(var.oidc_client_id) : "tugantry"
  oidc_client_secret_effective = var.auth_mode == "oidc" ? (trimspace(var.oidc_client_secret) != "" ? trimspace(var.oidc_client_secret) : (local.keycloak_enabled ? random_password.oidc_client_secret[0].result : "")) : ""
  oidc_required_role_effective = trimspace(var.oidc_required_role) != "" ? trimspace(var.oidc_required_role) : (local.keycloak_enabled ? "tugantry-user" : "")
  oidc_admin_role_effective    = trimspace(var.oidc_admin_role) != "" ? trimspace(var.oidc_admin_role) : (local.keycloak_enabled ? "tugantry-admin" : "")
  use_oidc_ca_mount            = var.auth_mode == "oidc" && (trimspace(var.oidc_ca_pem) != "" || (local.keycloak_enabled && var.enable_self_signed_https && trimspace(var.ingress_tls_secret_name) == ""))
  oidc_internal_addr_effective = (local.keycloak_enabled && local.apisix_enabled) ? "${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc:${local.effective_scheme == "https" ? 443 : 80}" : ""

  kc_db_host  = var.keycloak_db_host != "" ? var.keycloak_db_host : "tugantry-postgres"
  kc_db_port  = var.keycloak_db_port != "" ? var.keycloak_db_port : "5432"
  kc_db_name  = var.keycloak_db_name != "" ? var.keycloak_db_name : var.pg_db_name
  kc_db_user  = var.keycloak_db_user != "" ? var.keycloak_db_user : var.pg_db_name
  kc_db_pass  = var.keycloak_db_password != "" ? var.keycloak_db_password : local.postgres_pass_effective
  kc_db_query = var.keycloak_db_query != "" ? var.keycloak_db_query : "sslmode=${var.pg_ssl_mode}"
  kc_jdbc_url = "jdbc:postgresql://${local.kc_db_host}:${local.kc_db_port}/${local.kc_db_name}${local.kc_db_query != "" ? "?${local.kc_db_query}" : ""}"

  effective_image_registry = (var.enable_cr && trimspace(var.image_registry) == "ghcr.io/tugantry" && trimspace(var.cr_image_registry) != "") ? (
    trimspace(var.cr_image_registry)
  ) : trimspace(var.image_registry)

  effective_image_pull_secret_name = trimspace(var.image_pull_secret_name)
  create_cr_pull_secret            = var.create_cr_pull_secret && local.effective_image_pull_secret_name != "" && length(var.cr_auths) > 0

  llm_api_key_effective = (
    trimspace(var.llm_api_key) != "" ? trimspace(var.llm_api_key) :
    trimspace(var.deepseek_api_key) != "" ? trimspace(var.deepseek_api_key) :
    trimspace(var.litellm_api_key)
  )

  effective_llm_provider                = var.enable_litellm ? "litellm" : var.llm_provider
  effective_llm_base_url                = var.enable_litellm ? "http://tugantry-litellm:4000/v1" : var.llm_base_url
  effective_allow_private_llm_endpoints = var.enable_litellm ? true : var.allow_private_llm_endpoints
  effective_litellm_master_key = var.enable_litellm ? (
    trimspace(var.litellm_master_key) != "" ? trimspace(var.litellm_master_key) : "sk-${random_password.litellm_master_key[0].result}"
  ) : trimspace(var.litellm_admin_key)
  effective_litellm_salt_key = var.enable_litellm ? random_password.litellm_salt_key[0].result : ""
  litellm_database_url_effective = (
    length(regexall("\\?", local.database_url_effective)) > 0
    ? "${local.database_url_effective}&schema=${var.litellm_db_schema}"
    : "${local.database_url_effective}?schema=${var.litellm_db_schema}"
  )

  effective_admin_password = (var.auth_mode == "builtin" || local.keycloak_enabled) ? (
    trimspace(var.admin_password) != "" ? trimspace(var.admin_password) : random_password.admin_password[0].result
  ) : ""
  effective_keycloak_admin_password = local.keycloak_enabled ? (
    trimspace(var.keycloak_admin_password) != "" ? trimspace(var.keycloak_admin_password) : random_password.keycloak_admin_password[0].result
  ) : ""

  effective_worker_tag = trimspace(var.worker_image_tag) != "" ? trimspace(var.worker_image_tag) : var.image_tag
  worker_deployments = [
    "tugantry-markitdown-worker",
    "tugantry-chart-worker",
    "tugantry-media-worker",
    "tugantry-ocr-adapter",
    "tugantry-qichacha-worker",
    "tugantry-gcx-worker",
    "tugantry-video-index-worker",
    "tugantry-xiaohongshu-worker",
  ]

  connector_frp_host_trimmed        = trimspace(var.connector_frp_host)
  connector_frp_addr_initial        = local.connector_frp_host_trimmed != "" ? local.connector_frp_host_trimmed : (local.public_domain_trimmed != "" ? local.public_domain_trimmed : "pending-clb-ip.tugantry.local")
  connector_downloads_image_trimmed = trimspace(var.connector_downloads_image)
  android_downloads_image_trimmed   = trimspace(var.android_downloads_image)
  backend_extra_volumes = concat(
    local.use_oidc_ca_mount ? [
      {
        name = "oidc-ca"
        configMap = {
          name = "tugantry-oidc-ca"
        }
      }
    ] : [],
    var.enable_connector_frp ? [
      {
        name = "connector-ca"
        configMap = {
          name = "tugantry-connector-ca"
        }
      }
    ] : [],
  )
  backend_extra_volume_mounts = concat(
    local.use_oidc_ca_mount ? [
      {
        name      = "oidc-ca"
        mountPath = "/etc/tugantry/oidc-ca"
        readOnly  = true
      }
    ] : [],
    var.enable_connector_frp ? [
      {
        name      = "connector-ca"
        mountPath = "/etc/tugantry/connector-ca"
        readOnly  = true
      }
    ] : [],
  )

  base_resources = compact([
    "./base/namespace.yaml",
    "./base/rbac.yaml",
    var.enable_runtime_image_cache ? "./base/runtime-image-cache.yaml" : "",
    "./base/configmap.yaml",
    var.use_external_database ? "" : "./base/postgres.yaml",
    local.keycloak_enabled ? "./base/keycloak.yaml" : "",
    var.enable_litellm ? "./base/litellm.yaml" : "",
    "./base/backend.yaml",
    "./base/frontend.yaml",
    "./base/ingress.yaml",
    trimspace(var.oidc_ca_pem) != "" && var.auth_mode == "oidc" ? "./oidc-ca.yaml" : "",
    var.enable_workers ? "./workers" : "",
    local.apisix_enabled ? "./base/apisix-policy.yaml" : "",
    (local.apisix_enabled && var.enable_apisix_egress) ? "./apisix-egress.yaml" : "",
    var.enable_storage_lifecycle ? "./base/storage-controller.yaml" : "",
    var.enable_connector_frp ? "./base/connector-frps.yaml" : "",
    (var.enable_connector_frp && local.apisix_enabled) ? "./connector-apisix-route.yaml" : "",
    var.enable_connector_downloads ? "./base/connector-downloads.yaml" : "",
    (var.enable_connector_downloads && local.apisix_enabled) ? "./connector-downloads-apisix-policy.yaml" : "",
    var.enable_android_downloads ? "./base/android-downloads.yaml" : "",
    (var.enable_android_downloads && local.apisix_enabled) ? "./android-downloads-apisix-policy.yaml" : "",
    var.enable_network_policy ? "./base/network-policy.yaml" : "",
    "./storage.yaml",
  ])

  kustomize_patches = concat(
    [
      { path = "patches/configmap.yaml" },
      { path = "patches/ingress.yaml" },
    ],
    local.backend_deployment_patch_needed ? [
      { path = "patches/backend.yaml" }
    ] : [],
    var.enable_workers ? [
      { path = "patches/backend-workers.yaml" }
    ] : [],
    [
      for dep in(var.enable_workers && local.effective_image_pull_secret_name != "" ? local.worker_deployments : []) : {
        target = {
          group   = "apps"
          version = "v1"
          kind    = "Deployment"
          name    = dep
        }
        patch = <<-EOT
          - op: add
            path: /spec/template/spec/imagePullSecrets
            value:
              - name: ${jsonencode(local.effective_image_pull_secret_name)}
        EOT
      }
    ],
    local.keycloak_enabled ? [
      { path = "patches/keycloak-realm.yaml" }
    ] : [],
    (local.keycloak_enabled && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/keycloak-pull-secrets.yaml" }
    ] : [],
    local.effective_image_pull_secret_name != "" ? [
      { path = "patches/frontend-pull-secrets.yaml" },
      { path = "patches/rbac-pull-secrets.yaml" },
    ] : [],
    length(local.frontend_brand_env) > 0 ? [
      { path = "patches/frontend-brand.yaml" },
    ] : [],
    (var.enable_litellm && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/litellm-pull-secrets.yaml" }
    ] : [],
    (var.enable_runtime_image_cache && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/runtime-image-cache-pull-secrets.yaml" }
    ] : [],
    (var.enable_connector_frp && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/connector-frps-pull-secrets.yaml" }
    ] : [],
    (var.enable_connector_downloads && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/connector-downloads-pull-secrets.yaml" }
    ] : [],
    (var.enable_android_downloads && local.effective_image_pull_secret_name != "") ? [
      { path = "patches/android-downloads-pull-secrets.yaml" }
    ] : [],
    !var.use_external_database ? [
      {
        target = {
          group   = "apps"
          version = "v1"
          kind    = "StatefulSet"
          name    = "tugantry-postgres"
        }
        patch = <<-EOT
          - op: add
            path: /spec/volumeClaimTemplates/0/spec/storageClassName
            value: ${jsonencode(var.storage_class_name)}
        EOT
      }
    ] : [],
    (!var.use_external_database && trimspace(var.postgres_image) != "" && local.effective_image_pull_secret_name != "") ? [
      {
        target = {
          group   = "apps"
          version = "v1"
          kind    = "StatefulSet"
          name    = "tugantry-postgres"
        }
        patch = <<-EOT
          - op: add
            path: /spec/template/spec/imagePullSecrets
            value:
              - name: ${jsonencode(local.effective_image_pull_secret_name)}
        EOT
      }
    ] : [],
    var.enable_storage_lifecycle ? [
      { path = "patches/storage-controller.yaml" }
    ] : [],
    var.namespace != "tugantry" ? [
      {
        target = {
          version = "v1"
          kind    = "Namespace"
          name    = "tugantry"
        }
        patch = yamlencode([
          {
            op    = "replace"
            path  = "/metadata/name"
            value = var.namespace
          }
        ])
      }
    ] : []
  )

  frontend_brand_env = concat(
    (trimspace(var.app_brand_name) != "" && trimspace(var.app_brand_name) != "TuGantry") ? [
      { name = "APP_BRAND_NAME", value = trimspace(var.app_brand_name) },
    ] : [],
    trimspace(var.app_brand_eyebrow) != "" ? [
      { name = "APP_BRAND_EYEBROW", value = trimspace(var.app_brand_eyebrow) },
    ] : [],
    trimspace(var.app_brand_tagline) != "" ? [
      { name = "APP_BRAND_TAGLINE", value = trimspace(var.app_brand_tagline) },
    ] : [],
    trimspace(var.app_assistant_label) != "" ? [
      { name = "APP_ASSISTANT_LABEL", value = trimspace(var.app_assistant_label) },
    ] : [],
  )

  configmap_data = merge(
    {
      APP_ENV                           = "production"
      APP_BRAND_NAME                    = trimspace(var.app_brand_name) != "" ? trimspace(var.app_brand_name) : "TuGantry"
      LISTEN_ADDR                       = ":8080"
      PUBLIC_URL                        = local.public_url
      FRONTEND_URL                      = local.public_url
      AUTH_MODE                         = var.auth_mode
      COOKIE_SECURE                     = local.effective_cookie_secure ? "true" : "false"
      RUNTIME_MODE                      = "kubernetes"
      KUBERNETES_NAMESPACE              = var.namespace
      BACKEND_SERVICE_NAME              = "tugantry-backend"
      RUNTIME_STORAGE_CLASS             = var.storage_class_name
      RUNTIME_STORAGE_LIFECYCLE_ENABLED = var.enable_storage_lifecycle ? "true" : "false"
      RUNTIME_RESOURCE_PROFILE          = var.runtime_resource_profile
      ATTACHMENT_POLICY_VERSION         = "4"
      LLM_PROVIDER                      = local.effective_llm_provider
      LLM_BASE_URL                      = local.effective_llm_base_url
      LLM_MODEL                         = var.llm_model
      LITELLM_MODELS                    = var.llm_models
      LITELLM_USER_PREFIX               = var.litellm_user_prefix
      LITELLM_MANAGE_MODELS             = var.enable_litellm ? "true" : "false"
      ALLOW_PRIVATE_LLM_ENDPOINTS       = local.effective_allow_private_llm_endpoints ? "true" : "false"
      PG_RELAX_SSL                      = var.pg_relax_ssl
      PI_RUNTIME_IMAGE                  = "${local.effective_image_registry}/tugantry-runtime-pi:${var.image_tag}"
      CODEX_RUNTIME_IMAGE               = "${local.effective_image_registry}/tugantry-runtime-codex:${var.image_tag}"
      FILE_BROWSER_IMAGE                = var.file_browser_image
      BROWSER_IMAGE                     = "${local.effective_image_registry}/tugantry-browser:${var.image_tag}"
    },
    var.enable_s3 ? {
      VIDEO_OBJECT_MODE       = "s3"
      VIDEO_OBJECT_ENDPOINT   = var.s3_endpoint
      VIDEO_OBJECT_REGION     = var.region
      VIDEO_OBJECT_BUCKET     = var.s3_bucket
      VIDEO_OBJECT_PREFIX     = var.s3_prefix
      VIDEO_OBJECT_PATH_STYLE = "false"
    } : {},
    var.auth_mode == "oidc" ? merge(
      {
        OIDC_ISSUER       = local.oidc_issuer_effective
        OIDC_CLIENT_ID    = local.oidc_client_id_effective
        OIDC_REDIRECT_URL = local.oidc_redirect_effective
      },
      var.oidc_public_issuer != "" ? { OIDC_PUBLIC_ISSUER = var.oidc_public_issuer } : {},
      local.oidc_required_role_effective != "" ? { OIDC_REQUIRED_ROLE = local.oidc_required_role_effective } : {},
      local.oidc_admin_role_effective != "" ? { OIDC_ADMIN_ROLE = local.oidc_admin_role_effective } : {},
      trimspace(var.oidc_admin_users) != "" ? { OIDC_ADMIN_USERS = trimspace(var.oidc_admin_users) } : {},
      local.use_oidc_ca_mount ? { OIDC_CA_FILE = "/etc/tugantry/oidc-ca/ca.crt" } : {},
      local.oidc_internal_addr_effective != "" ? { OIDC_INTERNAL_ADDR = local.oidc_internal_addr_effective } : {},
    ) : {},
    var.enable_connector_frp ? {
      CONNECTOR_ENABLED             = "true"
      CONNECTOR_FRP_SERVER_ADDR     = local.connector_frp_addr_initial
      CONNECTOR_FRP_SERVER_PORT     = tostring(var.connector_frp_port)
      CONNECTOR_FRP_SERVER_NAME     = local.connector_frp_addr_initial
      CONNECTOR_FRP_INTERNAL_HOST   = "tugantry-connector-frps"
      CONNECTOR_FRP_TRUSTED_CA_FILE = "/etc/tugantry/connector-ca/ca.crt"
    } : {},
    var.enable_connector_downloads ? {
      CONNECTOR_DOWNLOADS_MANIFEST_URL = "http://tugantry-connector-downloads:8080/downloads/connector/manifest.json"
    } : {},
    trimspace(var.connector_version) != "" ? { CONNECTOR_VERSION = trimspace(var.connector_version) } : {},
    trimspace(var.connector_mac_arm64_download_url) != "" ? { CONNECTOR_MAC_ARM64_DOWNLOAD_URL = trimspace(var.connector_mac_arm64_download_url) } : {},
    trimspace(var.connector_mac_x64_download_url) != "" ? { CONNECTOR_MAC_X64_DOWNLOAD_URL = trimspace(var.connector_mac_x64_download_url) } : {},
    trimspace(var.connector_win_x64_download_url) != "" ? { CONNECTOR_WIN_X64_DOWNLOAD_URL = trimspace(var.connector_win_x64_download_url) } : {},
    var.enable_android_downloads ? {
      ANDROID_DOWNLOADS_MANIFEST_URL = "http://tugantry-android-downloads:8080/downloads/android/manifest.json"
    } : {},
    trimspace(var.android_version) != "" ? { ANDROID_VERSION = trimspace(var.android_version) } : {},
    trimspace(var.android_download_url) != "" ? { ANDROID_DOWNLOAD_URL = trimspace(var.android_download_url) } : {},
    (local.apisix_enabled && var.enable_apisix_egress) ? {
      ALLOW_PRIVATE_INTEGRATION_ENDPOINTS = "true"
      ZHIHU_BASE_URL                      = "http://${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc/egress/zhihu"
      MINIMAX_BASE_URL                    = "http://${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc/egress/minimax"
      HUNYUAN_3D_BASE_URL                 = "http://${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc/egress/hunyuan-3d"
      TENCENT_WEB_SEARCH_BASE_URL         = "http://${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc/egress/tencent-web-search"
      VIDEO_ARK_BASE_URL                  = "http://${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc/egress/volc-ark/api/v3"
    } : {},
    (var.enable_workers && var.enable_video_library) ? {
      VIDEO_LIBRARY_ENABLED = "true"
      VIDEO_ASR_PROVIDER    = "volc"
    } : {},
  )

  backend_extra_env = concat(
    var.enable_s3 ? [
      {
        name = "VIDEO_OBJECT_ACCESS_KEY"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-s3-secrets"
            key  = "access-key"
          }
        }
      },
      {
        name = "VIDEO_OBJECT_SECRET_KEY"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-s3-secrets"
            key  = "secret-key"
          }
        }
      },
    ] : [],
    var.auth_mode == "oidc" ? [
      {
        name = "OIDC_CLIENT_SECRET"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-oidc-secrets"
            key  = "client-secret"
          }
        }
      },
    ] : [],
    var.enable_connector_frp ? [
      {
        name = "CONNECTOR_TOKEN_KEY"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-connector-secrets"
            key  = "token-key"
          }
        }
      },
      {
        name = "CONNECTOR_FRP_PLUGIN_TOKEN"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-connector-secrets"
            key  = "frp-plugin-token"
          }
        }
      },
    ] : [],
    (var.enable_workers && var.enable_video_library) ? [
      {
        name = "VOLC_ASR_API_KEY"
        valueFrom = {
          secretKeyRef = {
            name = "tugantry-worker-secrets"
            key  = "volc-asr-api-key"
          }
        }
      },
    ] : [],
  )

  backend_deployment_patch_needed = length(local.backend_extra_env) > 0 || local.effective_image_pull_secret_name != "" || length(local.backend_extra_volumes) > 0

  rendered_secrets = concat(
    [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-backend-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = merge(
          {
            "session-secret" = local.session_secret_effective
            "bridge-token"   = local.bridge_token_effective
            "database-url"   = local.database_url_effective
          },
          (var.auth_mode == "builtin" && local.effective_admin_password != "") ? {
            "admin-password" = local.effective_admin_password
          } : {}
        )
      },
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-model-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = var.enable_litellm ? {
          "api-key"           = ""
          "litellm-api-key"   = ""
          "deepseek-api-key"  = ""
          "anthropic-api-key" = ""
          } : {
          "api-key"           = local.llm_api_key_effective
          "litellm-api-key"   = var.litellm_api_key != "" ? var.litellm_api_key : (contains(["litellm", "openai-compatible"], var.llm_provider) ? local.llm_api_key_effective : "")
          "deepseek-api-key"  = var.deepseek_api_key != "" ? var.deepseek_api_key : (var.llm_provider == "deepseek" ? local.llm_api_key_effective : "")
          "anthropic-api-key" = var.anthropic_api_key != "" ? var.anthropic_api_key : (var.llm_provider == "anthropic" ? local.llm_api_key_effective : "")
        }
      },
    ],
    local.effective_litellm_master_key != "" ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-litellm-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = merge(
          {
            "master-key" = local.effective_litellm_master_key
          },
          var.enable_litellm ? {
            "salt-key"          = local.effective_litellm_salt_key
            "database-url"      = local.litellm_database_url_effective
            "upstream-model"    = var.litellm_upstream_model
            "upstream-base-url" = var.litellm_upstream_base_url
            "upstream-api-key"  = local.llm_api_key_effective
          } : {}
        )
      },
    ] : [],
    !var.use_external_database ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-postgres-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          POSTGRES_DB       = var.pg_db_name
          POSTGRES_USER     = var.pg_db_name
          POSTGRES_PASSWORD = local.postgres_pass_effective
        }
      },
    ] : [],
    var.enable_s3 ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-s3-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "access-key" = var.s3_access_key
          "secret-key" = var.s3_secret_key
        }
      },
    ] : [],
    var.auth_mode == "oidc" ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-oidc-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "client-secret" = local.oidc_client_secret_effective != "" ? local.oidc_client_secret_effective : "replace-with-your-oidc-client-secret"
        }
      },
    ] : [],
    local.keycloak_enabled ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-keycloak-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "db-url"                 = local.kc_jdbc_url
          "db-username"            = local.kc_db_user
          "db-password"            = local.kc_db_pass
          "db-schema"              = var.keycloak_db_schema
          "admin-username"         = "kcadmin"
          "admin-password"         = local.effective_keycloak_admin_password
          "initial-admin-password" = local.effective_admin_password
        }
      },
    ] : [],
    var.enable_connector_frp ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-connector-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "token-key"        = random_password.connector_token_key[0].result
          "frp-plugin-token" = random_password.connector_frp_plugin_token[0].result
        }
      },
    ] : [],
    (local.apisix_enabled && var.enable_apisix_egress) ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-egress-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "key" = random_password.apisix_egress_key[0].result
        }
      },
    ] : [],
    local.create_cr_pull_secret ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = local.effective_image_pull_secret_name
          namespace = var.namespace
        }
        type = "kubernetes.io/dockerconfigjson"
        stringData = {
          ".dockerconfigjson" = jsonencode({
            auths = {
              for domain, creds in var.cr_auths : domain => {
                username = creds.username
                password = creds.password
                auth     = base64encode("${creds.username}:${creds.password}")
              }
            }
          })
        }
      },
    ] : [],
    var.enable_workers ? [
      {
        apiVersion = "v1"
        kind       = "Secret"
        metadata = {
          name      = "tugantry-worker-secrets"
          namespace = var.namespace
        }
        type = "Opaque"
        stringData = {
          "volc-asr-api-key" = var.volc_asr_api_key
        }
      },
    ] : []
  )

  storage_snapshot_file = (var.enable_storage_lifecycle || var.enable_snapshot_class) ? "${local.generated_k8s_dir}/storage-snapshot.yaml" : ""
}

resource "local_sensitive_file" "kubeconfig" {
  content         = var.kubeconfig_yaml
  filename        = "${local.generated_dir}/kubeconfig"
  file_permission = "0600"
}

resource "local_sensitive_file" "k8s_secrets" {
  content         = join("---\n", [for doc in local.rendered_secrets : yamlencode(doc)])
  filename        = "${local.generated_k8s_dir}/secret.yaml"
  file_permission = "0600"
}

resource "local_file" "storage_class" {
  filename        = "${local.generated_k8s_dir}/storage.yaml"
  file_permission = "0644"
  content = yamlencode(merge(
    {
      apiVersion = "storage.k8s.io/v1"
      kind       = "StorageClass"
      metadata = merge(
        { name = var.storage_class_name },
        length(var.storage_class_annotations) > 0 ? { annotations = var.storage_class_annotations } : {}
      )
      provisioner          = var.storage_provisioner
      reclaimPolicy        = "Retain"
      volumeBindingMode    = "WaitForFirstConsumer"
      allowVolumeExpansion = true
      parameters           = var.storage_parameters
    }
  ))
}

resource "local_file" "storage_snapshot" {
  count           = (var.enable_storage_lifecycle || var.enable_snapshot_class) ? 1 : 0
  filename        = local.storage_snapshot_file
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "snapshot.storage.k8s.io/v1"
    kind       = "VolumeSnapshotClass"
    metadata = {
      name = var.snapshot_class_name
    }
    driver         = var.storage_provisioner
    deletionPolicy = "Retain"
  })
}

resource "local_file" "apisix_egress" {
  count           = (local.apisix_enabled && var.enable_apisix_egress) ? 1 : 0
  filename        = "${local.generated_k8s_dir}/apisix-egress.yaml"
  file_permission = "0644"
  content = replace(
    replace(
      file("${var.k8s_source_dir}/apisix-egress.example.yaml"),
      "  namespace: tugantry",
      "  namespace: ${var.namespace}",
    ),
    "apisix-gateway.ingress-apisix.svc",
    "${var.apisix_release_name}-gateway.${var.apisix_namespace}.svc",
  )
}

resource "local_file" "kustomization" {
  filename        = "${local.generated_k8s_dir}/kustomization.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "kustomize.config.k8s.io/v1beta1"
    kind       = "Kustomization"
    namespace  = var.namespace
    resources  = local.base_resources
    images = concat(
      [
        {
          name    = "ghcr.io/tugantry/tugantry-backend"
          newName = "${local.effective_image_registry}/tugantry-backend"
          newTag  = var.image_tag
        },
        {
          name    = "ghcr.io/tugantry/tugantry-frontend"
          newName = "${local.effective_image_registry}/tugantry-frontend"
          newTag  = var.image_tag
        },
      ],
      var.enable_litellm && trimspace(var.litellm_image) != "" ? [
        {
          name    = "ghcr.io/berriai/litellm"
          newName = element(try(regex("^(.+):([^:/]+)$", trimspace(var.litellm_image)), [trimspace(var.litellm_image), "v1.114.2"]), 0)
          newTag  = element(try(regex("^(.+):([^:/]+)$", trimspace(var.litellm_image)), [trimspace(var.litellm_image), "v1.114.2"]), 1)
        }
      ] : [],
      local.keycloak_enabled && trimspace(var.keycloak_image) != "" ? [
        {
          name    = "quay.io/keycloak/keycloak"
          newName = element(try(regex("^(.+):([^:/]+)$", trimspace(var.keycloak_image)), [trimspace(var.keycloak_image), "26.1.4"]), 0)
          newTag  = element(try(regex("^(.+):([^:/]+)$", trimspace(var.keycloak_image)), [trimspace(var.keycloak_image), "26.1.4"]), 1)
        }
      ] : [],
      !var.use_external_database && trimspace(var.postgres_image) != "" ? [
        {
          name    = "postgres"
          newName = element(try(regex("^(.+):([^:/]+)$", trimspace(var.postgres_image)), [trimspace(var.postgres_image), "16-alpine"]), 0)
          newTag  = element(try(regex("^(.+):([^:/]+)$", trimspace(var.postgres_image)), [trimspace(var.postgres_image), "16-alpine"]), 1)
        }
      ] : [],
      var.enable_runtime_image_cache ? [
        {
          name    = "ghcr.io/tugantry/tugantry-runtime-pi"
          newName = "${local.effective_image_registry}/tugantry-runtime-pi"
          newTag  = var.image_tag
        },
        {
          name    = "ghcr.io/tugantry/tugantry-runtime-codex"
          newName = "${local.effective_image_registry}/tugantry-runtime-codex"
          newTag  = var.image_tag
        },
        {
          name    = "ghcr.io/tugantry/tugantry-browser"
          newName = "${local.effective_image_registry}/tugantry-browser"
          newTag  = var.image_tag
        },
      ] : [],
      var.enable_workers ? [
        for repo in local.worker_deployments : {
          name    = "ghcr.io/tugantry/${repo}"
          newName = "${local.effective_image_registry}/${repo}"
          newTag  = local.effective_worker_tag
        }
      ] : [],
      var.enable_connector_downloads ? [
        {
          name    = "ghcr.io/tugantry/tugantry-connector-downloads"
          newName = local.connector_downloads_image_trimmed != "" ? element(try(regex("^(.+):([^:/]+)$", local.connector_downloads_image_trimmed), [local.connector_downloads_image_trimmed, var.image_tag]), 0) : "${local.effective_image_registry}/tugantry-connector-downloads"
          newTag  = local.connector_downloads_image_trimmed != "" ? element(try(regex("^(.+):([^:/]+)$", local.connector_downloads_image_trimmed), [local.connector_downloads_image_trimmed, var.image_tag]), 1) : var.image_tag
        }
      ] : [],
      var.enable_android_downloads ? [
        {
          name    = "ghcr.io/tugantry/tugantry-android-downloads"
          newName = local.android_downloads_image_trimmed != "" ? element(try(regex("^(.+):([^:/]+)$", local.android_downloads_image_trimmed), [local.android_downloads_image_trimmed, var.image_tag]), 0) : "${local.effective_image_registry}/tugantry-android-downloads"
          newTag  = local.android_downloads_image_trimmed != "" ? element(try(regex("^(.+):([^:/]+)$", local.android_downloads_image_trimmed), [local.android_downloads_image_trimmed, var.image_tag]), 1) : var.image_tag
        }
      ] : []
    )
    patches = local.kustomize_patches
  })

  lifecycle {
    precondition {
      condition     = !var.enable_video_library || (var.enable_workers && var.enable_s3 && length(trimspace(var.volc_asr_api_key)) >= 8)
      error_message = "enable_video_library=true requires enable_workers=true, S3 object storage enabled, and volc_asr_api_key (>= 8 characters)."
    }
  }
}

resource "local_file" "k8s_backend_workers_patch" {
  count           = var.enable_workers ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/backend-workers.yaml"
  file_permission = "0644"
  content         = file("${var.k8s_source_dir}/workers/backend-env-patch.yaml")
}

resource "local_file" "patch_configmap" {
  filename        = "${local.generated_k8s_dir}/patches/configmap.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "v1"
    kind       = "ConfigMap"
    metadata = {
      name      = "tugantry-config"
      namespace = "tugantry"
    }
    data = local.configmap_data
  })
}

resource "local_file" "patch_ingress" {
  filename        = "${local.generated_k8s_dir}/patches/ingress.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "networking.k8s.io/v1"
    kind       = "Ingress"
    metadata = merge(
      {
        name      = "tugantry"
        namespace = "tugantry"
      },
      local.effective_https_redirect ? {
        annotations = {
          "k8s.apisix.apache.org/http-to-https" = "true"
        }
      } : {}
    )
    spec = merge(
      {
        ingressClassName = var.ingress_class_name
        rules = [
          merge(
            local.public_domain_trimmed != "" ? { host = local.public_domain_trimmed } : {},
            {
              http = {
                paths = concat(
                  [
                    {
                      path     = "/api"
                      pathType = "Prefix"
                      backend = {
                        service = {
                          name = "tugantry-backend"
                          port = { number = 8080 }
                        }
                      }
                    },
                  ],
                  local.keycloak_enabled ? [
                    {
                      path     = "/auth"
                      pathType = "Prefix"
                      backend = {
                        service = {
                          name = "tugantry-keycloak"
                          port = { number = 8080 }
                        }
                      }
                    },
                  ] : [],
                  var.enable_connector_downloads ? [
                    {
                      path     = "/downloads/connector"
                      pathType = "Prefix"
                      backend = {
                        service = {
                          name = "tugantry-connector-downloads"
                          port = { number = 8080 }
                        }
                      }
                    },
                  ] : [],
                  var.enable_android_downloads ? [
                    {
                      path     = "/downloads/android"
                      pathType = "Prefix"
                      backend = {
                        service = {
                          name = "tugantry-android-downloads"
                          port = { number = 8080 }
                        }
                      }
                    },
                  ] : [],
                  [
                    {
                      path     = "/"
                      pathType = "Prefix"
                      backend = {
                        service = {
                          name = "tugantry-frontend"
                          port = { number = 3000 }
                        }
                      }
                    },
                  ],
                )
              }
            }
          )
        ]
      },
      local.effective_tls_secret_name != "" ? {
        tls = [
          {
            hosts      = [local.effective_tls_fallback_sni]
            secretName = local.effective_tls_secret_name
          }
        ]
      } : {}
    )
  })
}

resource "local_file" "patch_backend" {
  count           = local.backend_deployment_patch_needed ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/backend.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-backend"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = merge(
          local.effective_image_pull_secret_name != "" ? {
            imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
          } : {},
          length(local.backend_extra_volumes) > 0 ? {
            volumes = local.backend_extra_volumes
          } : {},
          (length(local.backend_extra_env) > 0 || length(local.backend_extra_volume_mounts) > 0) ? {
            containers = [
              merge(
                { name = "backend" },
                length(local.backend_extra_env) > 0 ? { env = local.backend_extra_env } : {},
                length(local.backend_extra_volume_mounts) > 0 ? {
                  volumeMounts = local.backend_extra_volume_mounts
                } : {},
              )
            ]
          } : {}
        )
      }
    }
  })
}

resource "local_file" "oidc_ca_configmap" {
  count           = var.auth_mode == "oidc" && trimspace(var.oidc_ca_pem) != "" ? 1 : 0
  filename        = "${local.generated_k8s_dir}/oidc-ca.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "v1"
    kind       = "ConfigMap"
    metadata = {
      name      = "tugantry-oidc-ca"
      namespace = var.namespace
    }
    data = {
      "ca.crt" = trimspace(var.oidc_ca_pem)
    }
  })
}

resource "local_file" "patch_keycloak_realm" {
  count           = local.keycloak_enabled ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/keycloak-realm.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "v1"
    kind       = "ConfigMap"
    metadata = {
      name      = "tugantry-keycloak-realm"
      namespace = "tugantry"
    }
    data = {
      "root-url"     = local.public_url
      "redirect-url" = local.oidc_redirect_effective
      "kc-hostname"  = "${local.public_url}/auth"
    }
  })
}

resource "local_file" "patch_keycloak_pull_secrets" {
  count           = (local.keycloak_enabled && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/keycloak-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-keycloak"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_frontend_pull_secrets" {
  count           = local.effective_image_pull_secret_name != "" ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/frontend-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-frontend"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_frontend_brand" {
  count           = length(local.frontend_brand_env) > 0 ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/frontend-brand.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-frontend"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          containers = [
            {
              name = "frontend"
              env  = local.frontend_brand_env
            }
          ]
        }
      }
    }
  })
}

resource "local_file" "patch_litellm_pull_secrets" {
  count           = (var.enable_litellm && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/litellm-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-litellm"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_runtime_image_cache_pull_secrets" {
  count           = (var.enable_runtime_image_cache && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/runtime-image-cache-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "DaemonSet"
    metadata = {
      name      = "tugantry-runtime-image-cache"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_connector_frps_pull_secrets" {
  count           = (var.enable_connector_frp && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/connector-frps-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "StatefulSet"
    metadata = {
      name      = "tugantry-connector-frps"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_connector_downloads_pull_secrets" {
  count           = (var.enable_connector_downloads && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/connector-downloads-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-connector-downloads"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "patch_android_downloads_pull_secrets" {
  count           = (var.enable_android_downloads && local.effective_image_pull_secret_name != "") ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/android-downloads-pull-secrets.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-android-downloads"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
        }
      }
    }
  })
}

resource "local_file" "connector_apisix_route" {
  count           = (var.enable_connector_frp && local.apisix_enabled) ? 1 : 0
  filename        = "${local.generated_k8s_dir}/connector-apisix-route.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apisix.apache.org/v2"
    kind       = "ApisixRoute"
    metadata = {
      name      = "tugantry-connector-frp"
      namespace = var.namespace
    }
    spec = {
      ingressClassName = var.ingress_class_name
      stream = [
        {
          name     = "connector-frp-tcp"
          protocol = "TCP"
          match = {
            ingressPort = var.connector_frp_port
          }
          backend = {
            serviceName = "tugantry-connector-frps-control"
            servicePort = 7000
          }
        }
      ]
    }
  })
}

resource "local_file" "connector_downloads_apisix_policy" {
  count           = (var.enable_connector_downloads && local.apisix_enabled) ? 1 : 0
  filename        = "${local.generated_k8s_dir}/connector-downloads-apisix-policy.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apisix.apache.org/v1alpha1"
    kind       = "BackendTrafficPolicy"
    metadata = {
      name      = "tugantry-connector-downloads-timeouts"
      namespace = var.namespace
    }
    spec = {
      targetRefs = [
        {
          group = ""
          kind  = "Service"
          name  = "tugantry-connector-downloads"
        }
      ]
      timeout = {
        connect = "60s"
        read    = "3600s"
        send    = "3600s"
      }
    }
  })
}

resource "local_file" "android_downloads_apisix_policy" {
  count           = (var.enable_android_downloads && local.apisix_enabled) ? 1 : 0
  filename        = "${local.generated_k8s_dir}/android-downloads-apisix-policy.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apisix.apache.org/v1alpha1"
    kind       = "BackendTrafficPolicy"
    metadata = {
      name      = "tugantry-android-downloads-timeouts"
      namespace = var.namespace
    }
    spec = {
      targetRefs = [
        {
          group = ""
          kind  = "Service"
          name  = "tugantry-android-downloads"
        }
      ]
      timeout = {
        connect = "60s"
        read    = "3600s"
        send    = "3600s"
      }
    }
  })
}

resource "local_file" "patch_rbac_pull_secrets" {
  count           = local.effective_image_pull_secret_name != "" ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/rbac-pull-secrets.yaml"
  file_permission = "0644"
  content = join("---\n", [
    for sa in concat(
      ["tugantry-backend", "tugantry-runtime", "tugantry-browser", "tugantry-storage-controller"],
      var.enable_runtime_image_cache ? ["tugantry-runtime-image-cache"] : [],
      ) : yamlencode({
        apiVersion = "v1"
        kind       = "ServiceAccount"
        metadata = {
          name      = sa
          namespace = "tugantry"
        }
        imagePullSecrets = [{ name = local.effective_image_pull_secret_name }]
    })
  ])
}

resource "local_file" "patch_storage_controller" {
  count           = var.enable_storage_lifecycle ? 1 : 0
  filename        = "${local.generated_k8s_dir}/patches/storage-controller.yaml"
  file_permission = "0644"
  content = yamlencode({
    apiVersion = "apps/v1"
    kind       = "Deployment"
    metadata = {
      name      = "tugantry-storage-controller"
      namespace = "tugantry"
    }
    spec = {
      template = {
        spec = {
          containers = [
            {
              name = "controller"
              env = concat(
                [
                  {
                    name  = "RUNTIME_SNAPSHOT_CLASS"
                    value = var.snapshot_class_name
                  }
                ],
                var.snapshot_csi_driver_env != "" ? [
                  {
                    name  = "RUNTIME_STORAGE_CSI_DRIVERS"
                    value = var.snapshot_csi_driver_env
                  }
                ] : [],
              )
            }
          ]
        }
      }
    }
  })
}

resource "local_file" "apisix_helm_values" {
  count           = var.install_apisix_helm ? 1 : 0
  filename        = "${local.generated_dir}/apisix-values.yaml"
  file_permission = "0644"
  content = yamlencode(merge(
    (var.apisix_docker_registry != "" || var.apisix_image_tag != "") ? {
      image = merge(
        var.apisix_docker_registry != "" ? {
          repository = "${var.apisix_docker_registry}/apache/apisix"
        } : {},
        var.apisix_image_tag != "" ? {
          tag = var.apisix_image_tag
        } : {}
      )
    } : {},
    {
      replicaCount = var.apisix_replica_count
      etcd = {
        enabled = false
      }
      apisix = {
        deployment = {
          mode = "traditional"
          role = "traditional"
          role_traditional = {
            config_provider = "yaml"
          }
        }
        ssl = merge(
          {
            enabled = true
          },
          local.effective_tls_secret_name != "" ? {
            fallbackSNI = local.effective_tls_fallback_sni
          } : {}
        )
        pluginAttrs = {
          redirect = {
            https_port = 443
          }
        }
        nginx = {
          keepaliveTimeout = "3600s"
          http = {
            clientMaxBodySize = "256m"
            sendTimeout       = "3600s"
          }
        }
      }
      service = merge(
        {
          type                  = "LoadBalancer"
          externalTrafficPolicy = var.apisix_external_traffic_policy
          annotations           = var.apisix_service_annotations
          http = {
            enabled       = true
            servicePort   = 80
            containerPort = 9080
          }
          tls = merge(
            {
              servicePort = 443
            },
            var.apisix_tls_explicit_enabled ? {
              enabled = local.effective_tls_secret_name != ""
            } : {},
          )
        },
        var.enable_connector_frp ? {
          stream = {
            enabled = true
            tcp     = [var.connector_frp_port]
          }
        } : {}
      )
      "ingress-controller" = {
        enabled = true
        apisix = {
          adminService = {
            namespace = var.apisix_namespace
            name      = "${var.apisix_release_name}-admin"
            port      = 9180
          }
        }
        config = {
          provider = {
            type = "apisix-standalone"
          }
          kubernetes = {
            ingressClass        = var.ingress_class_name
            defaultIngressClass = true
          }
        }
        gatewayProxy = {
          publishService = "${var.apisix_namespace}/${var.apisix_release_name}-gateway"
          plugins = [
            {
              name    = "proxy-buffering"
              enabled = true
              config = {
                disable_proxy_buffering = true
              }
            }
          ]
        }
        deployment = merge(
          var.apisix_docker_registry != "" ? {
            image = {
              repository = "${var.apisix_docker_registry}/apache/apisix-ingress-controller"
            }
          } : {},
          var.apisix_ghcr_registry != "" ? {
            adcContainer = {
              image = {
                repository = "${var.apisix_ghcr_registry}/api7/adc"
              }
            }
          } : {}
        )
      }
    }
  ))
}

resource "local_sensitive_file" "deploy_env" {
  filename        = "${local.generated_dir}/deploy.env"
  file_permission = "0600"
  content         = <<-EOT
    CLOUD_ID=${jsonencode(var.cloud_id)}
    NAMESPACE=${jsonencode(var.namespace)}
    RUNTIME_STORAGE_CLASS=${jsonencode(var.storage_class_name)}
    ENABLE_LITELLM=${jsonencode(tostring(var.enable_litellm))}
    ENABLE_KEYCLOAK=${jsonencode(tostring(local.keycloak_enabled))}
    AUTH_MODE=${jsonencode(var.auth_mode)}
    ENABLE_RUNTIME_IMAGE_CACHE=${jsonencode(tostring(var.enable_runtime_image_cache))}
    ENABLE_STORAGE_LIFECYCLE=${jsonencode(tostring(var.enable_storage_lifecycle))}
    ENABLE_SNAPSHOT_CLASS=${jsonencode(tostring(var.enable_storage_lifecycle || var.enable_snapshot_class))}
    ENABLE_CONNECTOR_FRP=${jsonencode(tostring(var.enable_connector_frp))}
    CONNECTOR_FRP_HOST=${jsonencode(local.connector_frp_host_trimmed)}
    CONNECTOR_FRP_PORT=${jsonencode(tostring(var.connector_frp_port))}
    ENABLE_CONNECTOR_DOWNLOADS=${jsonencode(tostring(var.enable_connector_downloads))}
    ENABLE_ANDROID_DOWNLOADS=${jsonencode(tostring(var.enable_android_downloads))}
    ENABLE_WORKERS=${jsonencode(tostring(var.enable_workers))}
    ENABLE_VIDEO_LIBRARY=${jsonencode(tostring(var.enable_workers && var.enable_video_library))}
    WORKER_IMAGE_TAG=${jsonencode(local.effective_worker_tag)}
    IMAGE_PULL_SECRET_NAME=${jsonencode(local.effective_image_pull_secret_name)}
    EXTENSION_DIR=${jsonencode(trimspace(var.extension_dir))}
    EXTENSION_IMAGE_REGISTRY=${jsonencode(trimspace(var.extension_image_registry))}
    EXTENSION_IMAGE_TAG=${jsonencode(trimspace(var.extension_image_tag))}
    EXTENSION_SECRET_FILE=${jsonencode(trimspace(var.extension_secret_file))}
    INSTALL_APISIX_HELM=${jsonencode(tostring(var.install_apisix_helm))}
    ENABLE_MANAGED_CR=${jsonencode(tostring(var.enable_cr))}
    CR_LABEL=${jsonencode(var.cr_label)}
    CR_INSTANCE_ID=${jsonencode(var.cr_instance_id)}
    CR_REGISTRY_DOMAIN=${jsonencode(var.cr_registry_domain)}
    CR_PUBLIC_DOMAIN=${jsonencode(var.cr_public_domain)}
    CR_PUBLIC_IMAGE_REGISTRY=${jsonencode(var.cr_public_image_registry)}
    CR_REGISTRY_USERNAME=${jsonencode(var.cr_registry_username)}
    IMAGE_REGISTRY=${jsonencode(local.effective_image_registry)}
    IMAGE_TAG=${jsonencode(var.image_tag)}
    APISIX_NAMESPACE=${jsonencode(var.apisix_namespace)}
    APISIX_RELEASE_NAME=${jsonencode(var.apisix_release_name)}
    APISIX_CHART_VERSION=${jsonencode(var.apisix_chart_version)}
    INGRESS_CLASS_NAME=${jsonencode(var.ingress_class_name)}
    PUBLIC_DOMAIN=${jsonencode(local.public_domain_trimmed)}
    PUBLIC_SCHEME=${jsonencode(local.effective_scheme)}
    PUBLIC_URL=${jsonencode(local.public_url)}
    ENABLE_SELF_SIGNED_HTTPS=${jsonencode(tostring(var.enable_self_signed_https && trimspace(var.ingress_tls_secret_name) == ""))}
    SELF_SIGNED_TLS_SECRET_NAME=${jsonencode(trimspace(var.self_signed_tls_secret_name))}
    INGRESS_TLS_SECRET_NAME=${jsonencode(local.effective_tls_secret_name)}
    TLS_FALLBACK_SNI=${jsonencode(local.effective_tls_fallback_sni)}
  EOT
}
