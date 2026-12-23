locals {
  kubeconfig_raw_candidate = trimspace(var.cluster_public_access ? tencentcloud_kubernetes_cluster_endpoint.this.kube_config : tencentcloud_kubernetes_cluster_endpoint.this.kube_config_intranet)
  kubeconfig_yaml = startswith(local.kubeconfig_raw_candidate, "apiVersion:") ? (
    "${local.kubeconfig_raw_candidate}\n"
    ) : (
    local.kubeconfig_raw_candidate != "" ? "${base64decode(local.kubeconfig_raw_candidate)}\n" : ""
  )

  external_pg_match = var.external_database_url != "" ? try(regex("^postgres(?:ql)?://([^:/@]+):([^@]+)@([^:/?#]+)(?::([0-9]+))?/([^?]+)(?:\\?(.*))?$", var.external_database_url), null) : null
  kc_db_host        = local.external_pg_match != null ? local.external_pg_match[2] : (var.enable_managed_postgres ? local.managed_pg_host : "tugantry-postgres")
  kc_db_port        = local.external_pg_match != null ? coalesce(local.external_pg_match[3], "5432") : (var.enable_managed_postgres ? local.managed_pg_port : "5432")
  kc_db_name        = local.external_pg_match != null ? local.external_pg_match[4] : var.pg_db_name
  kc_db_username    = local.external_pg_match != null ? local.external_pg_match[0] : (var.enable_managed_postgres ? var.pg_username : var.pg_db_name)
  kc_db_password    = local.external_pg_match != null ? local.external_pg_match[1] : (var.enable_managed_postgres ? random_password.postgres[0].result : random_password.incluster_postgres.result)
  kc_db_raw_query   = local.external_pg_match != null && local.external_pg_match[5] != null && local.external_pg_match[5] != "" ? local.external_pg_match[5] : "sslmode=${var.enable_managed_postgres ? var.pg_ssl_mode : "disable"}"
  kc_db_query       = trimprefix(trimsuffix(replace(replace(local.kc_db_raw_query, "&sslrootcert=system", ""), "sslrootcert=system", ""), "&"), "&")
}

module "k8s_stack" {
  source = "../../modules/k8s-stack"

  output_dir      = "${path.module}/generated"
  k8s_source_dir  = "${path.module}/../../k8s"
  cloud_id        = "tke"
  region          = var.region
  namespace       = var.k8s_namespace
  name_prefix     = var.name_prefix
  kubeconfig_yaml = local.kubeconfig_yaml

  public_domain                  = var.tugantry_host
  public_scheme                  = var.public_scheme
  cookie_secure                  = var.cookie_secure
  ingress_class_name             = "apisix"
  install_apisix_helm            = var.enable_apisix_gateway
  apisix_namespace               = var.apisix_namespace
  apisix_release_name            = var.apisix_release_name
  apisix_chart_version           = var.apisix_chart_version
  apisix_docker_registry         = var.apisix_docker_registry
  apisix_image_tag               = var.apisix_image_tag
  apisix_ghcr_registry           = var.apisix_ghcr_registry
  apisix_replica_count           = var.apisix_gateway_replica_count
  apisix_external_traffic_policy = "Cluster"
  apisix_tls_explicit_enabled    = true
  apisix_service_annotations = {
    "service.kubernetes.io/qcloud-loadbalancer-internet-charge-type"       = var.apisix_clb_charge_type
    "service.kubernetes.io/qcloud-loadbalancer-internet-max-bandwidth-out" = tostring(var.apisix_clb_bandwidth_mbps)
  }
  enable_apisix_egress             = var.enable_apisix_egress
  enable_https_redirect            = var.enable_https_redirect
  ingress_tls_secret_name          = var.ingress_tls_secret_name
  enable_self_signed_https         = var.enable_self_signed_https
  self_signed_tls_secret_name      = var.self_signed_tls_secret_name
  enable_connector_frp             = var.enable_connector_frp
  connector_frp_host               = var.connector_frp_host
  connector_frp_port               = var.connector_frp_port
  enable_connector_downloads       = var.enable_connector_downloads
  connector_downloads_image        = var.connector_downloads_image
  connector_version                = var.connector_version
  connector_mac_arm64_download_url = var.connector_mac_arm64_download_url
  connector_mac_x64_download_url   = var.connector_mac_x64_download_url
  connector_win_x64_download_url   = var.connector_win_x64_download_url
  enable_android_downloads         = var.enable_android_downloads
  android_downloads_image          = var.android_downloads_image
  android_version                  = var.android_version
  android_download_url             = var.android_download_url
  enable_network_policy            = false

  storage_class_name  = var.cbs_storage_class_name
  storage_provisioner = "com.tencent.cloud.csi.cbs"
  storage_parameters = {
    diskType       = var.cbs_storage_type
    diskChargeType = "POSTPAID_BY_HOUR"
    fsType         = "ext4"
  }
  enable_storage_lifecycle   = var.enable_storage_lifecycle_controller
  enable_snapshot_class      = var.enable_cbs_snapshot_class || var.enable_storage_lifecycle_controller
  snapshot_class_name        = var.cbs_volume_snapshot_class_name
  snapshot_csi_driver_env    = "com.tencent.cloud.csi.cbs"
  runtime_resource_profile   = var.runtime_resource_profile
  enable_runtime_image_cache = var.enable_runtime_image_cache

  use_external_database = local.use_external_database
  database_url          = local.database_url_effective
  postgres_password     = var.enable_managed_postgres ? random_password.postgres[0].result : random_password.incluster_postgres.result
  pg_db_name            = var.pg_db_name
  pg_ssl_mode           = var.pg_ssl_mode
  pg_relax_ssl          = tostring(local.pg_relax_ssl_effective)
  keycloak_db_host      = local.kc_db_host
  keycloak_db_port      = local.kc_db_port
  keycloak_db_name      = local.kc_db_name
  keycloak_db_user      = local.kc_db_username
  keycloak_db_password  = local.kc_db_password
  keycloak_db_query     = local.kc_db_query

  enable_s3     = var.enable_cos_bucket
  s3_endpoint   = var.enable_cos_bucket ? local.cos_endpoint_effective : ""
  s3_bucket     = var.enable_cos_bucket ? tencentcloud_cos_bucket.media[0].bucket : ""
  s3_prefix     = var.cos_object_prefix
  s3_access_key = var.enable_cos_bucket ? tencentcloud_cam_user.cos_rw[0].secret_id : ""
  s3_secret_key = var.enable_cos_bucket ? tencentcloud_cam_user.cos_rw[0].secret_key : ""

  enable_cr              = var.enable_managed_cr
  cr_label               = "Tencent Cloud TCR"
  cr_instance_id         = var.enable_managed_cr ? tencentcloud_tcr_instance.this[0].id : ""
  cr_registry_domain     = local.cr_registry_domain
  cr_image_registry      = local.cr_image_registry
  cr_registry_username   = var.enable_managed_cr ? tencentcloud_tcr_token.this[0].user_name : ""
  cr_registry_password   = var.enable_managed_cr ? tencentcloud_tcr_token.this[0].token : ""
  create_cr_pull_secret  = local.use_cr_pull_secret
  image_pull_secret_name = local.use_cr_pull_secret ? var.cr_image_pull_secret_name : ""
  cr_auths = (local.use_cr_pull_secret && local.cr_registry_domain != "") ? {
    (local.cr_registry_domain) = {
      username = tencentcloud_tcr_token.this[0].user_name
      password = tencentcloud_tcr_token.this[0].token
    }
  } : {}

  image_registry     = var.image_registry
  image_tag          = var.image_tag
  worker_image_tag   = var.worker_image_tag
  file_browser_image = var.file_browser_image
  postgres_image     = var.postgres_image

  auth_mode               = var.auth_mode
  enable_keycloak         = var.enable_keycloak
  keycloak_image          = var.keycloak_image
  keycloak_db_schema      = var.keycloak_db_schema
  keycloak_admin_password = var.keycloak_admin_password
  admin_password          = var.admin_password
  session_secret          = var.session_secret
  bridge_token            = var.bridge_token
  oidc_issuer             = var.oidc_issuer
  oidc_client_id          = var.oidc_client_id
  oidc_client_secret      = var.oidc_client_secret
  oidc_redirect_url       = var.oidc_redirect_url
  oidc_required_role      = var.oidc_required_role
  oidc_admin_role         = var.oidc_admin_role
  oidc_admin_users        = var.oidc_admin_users
  oidc_ca_pem             = var.oidc_ca_pem

  enable_litellm              = var.enable_litellm
  litellm_image               = var.litellm_image
  litellm_db_schema           = var.litellm_db_schema
  litellm_upstream_model      = var.litellm_upstream_model
  litellm_upstream_base_url   = var.litellm_upstream_base_url
  litellm_master_key          = var.litellm_master_key
  litellm_admin_key           = var.litellm_admin_key
  litellm_user_prefix         = var.litellm_user_prefix
  llm_provider                = var.llm_provider
  llm_base_url                = var.llm_base_url
  llm_model                   = var.llm_model
  llm_models                  = var.litellm_models
  allow_private_llm_endpoints = var.allow_private_llm_endpoints
  llm_api_key                 = var.llm_api_key
  deepseek_api_key            = var.deepseek_api_key
  litellm_api_key             = var.litellm_api_key
  anthropic_api_key           = var.anthropic_api_key

  enable_workers       = var.enable_workers
  enable_video_library = var.enable_video_library
  volc_asr_api_key     = var.volc_asr_api_key

  app_brand_name      = var.app_brand_name
  app_brand_eyebrow   = var.app_brand_eyebrow
  app_brand_tagline   = var.app_brand_tagline
  app_assistant_label = var.app_assistant_label

  extension_dir            = var.extension_dir
  extension_image_registry = var.extension_image_registry
  extension_image_tag      = var.extension_image_tag
  extension_secret_file    = var.extension_secret_file
}
