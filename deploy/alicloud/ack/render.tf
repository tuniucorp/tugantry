locals {
  kubeconfig_raw  = trimspace(try(data.alicloud_cs_cluster_credential.this.kube_config, ""))
  kubeconfig_yaml = local.kubeconfig_raw != "" ? "${local.kubeconfig_raw}\n" : ""
}

module "k8s_stack" {
  source = "../../modules/k8s-stack"

  output_dir      = "${path.module}/generated"
  k8s_source_dir  = "${path.module}/../../k8s"
  cloud_id        = "ack"
  region          = var.region
  namespace       = var.namespace
  name_prefix     = var.name_prefix
  kubeconfig_yaml = local.kubeconfig_yaml

  public_domain                  = var.public_domain
  public_scheme                  = var.public_scheme
  ingress_class_name             = var.ingress_class_name
  install_apisix_helm            = var.install_apisix_helm
  apisix_namespace               = var.apisix_namespace
  apisix_chart_version           = var.apisix_chart_version
  apisix_docker_registry         = var.apisix_docker_registry
  apisix_image_tag               = var.apisix_image_tag
  apisix_ghcr_registry           = var.apisix_ghcr_registry
  apisix_replica_count           = min(max(var.node_min_replicas, 1), 2)
  apisix_external_traffic_policy = "Local"
  apisix_service_annotations = {
    "service.beta.kubernetes.io/alibaba-cloud-loadbalancer-name"                 = "${var.name_prefix}-apisix-clb"
    "service.beta.kubernetes.io/alibaba-cloud-loadbalancer-address-type"         = "internet"
    "service.beta.kubernetes.io/alibaba-cloud-loadbalancer-instance-charge-type" = "PayBySpec"
    "service.beta.kubernetes.io/alibaba-cloud-loadbalancer-spec"                 = var.ingress_clb_spec
    "service.beta.kubernetes.io/alibaba-cloud-loadbalancer-charge-type"          = "paybytraffic"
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
  enable_network_policy            = var.enable_network_policy

  storage_class_name        = var.runtime_storage_class_name
  storage_provisioner       = "diskplugin.csi.alibabacloud.com"
  storage_class_annotations = { "storageclass.kubernetes.io/is-default-class" = "false" }
  storage_parameters = merge(
    {
      type   = var.ebs_storage_type
      fsType = "ext4"
    },
    var.ebs_storage_type == "cloud_essd" ? {
      performanceLevel = var.ebs_performance_level
    } : {},
  )
  enable_storage_lifecycle   = var.enable_storage_lifecycle
  enable_snapshot_class      = false
  snapshot_class_name        = "tugantry-essd-snapshot"
  snapshot_csi_driver_env    = "diskplugin.csi.alibabacloud.com"
  enable_runtime_image_cache = var.enable_runtime_image_cache

  use_external_database = var.enable_rds_postgresql
  database_url          = local.database_url
  postgres_password     = random_password.postgres.result
  pg_db_name            = var.enable_rds_postgresql ? var.rds_db_name : "tugantry"
  pg_ssl_mode           = var.enable_rds_postgresql ? var.rds_ssl_mode : "disable"
  pg_relax_ssl          = local.pg_relax_ssl
  keycloak_db_host      = var.enable_rds_postgresql ? local.rds_private_host : "tugantry-postgres"
  keycloak_db_port      = var.enable_rds_postgresql ? local.rds_private_port : "5432"
  keycloak_db_name      = var.enable_rds_postgresql ? var.rds_db_name : "tugantry"
  keycloak_db_user      = var.enable_rds_postgresql ? var.rds_db_user : "tugantry"
  keycloak_db_password  = random_password.postgres.result

  enable_s3     = var.enable_oss_s3
  s3_endpoint   = local.effective_oss_endpoint
  s3_bucket     = local.effective_oss_bucket
  s3_prefix     = var.oss_prefix
  s3_access_key = var.enable_oss_s3 ? alicloud_ram_access_key.oss_writer[0].id : ""
  s3_secret_key = var.enable_oss_s3 ? alicloud_ram_access_key.oss_writer[0].secret : ""

  enable_cr                = var.enable_alicloud_cr
  cr_label                 = "Alibaba Cloud ACR Enterprise"
  cr_instance_id           = var.enable_alicloud_cr ? alicloud_cr_ee_instance.this[0].id : ""
  cr_registry_domain       = local.cr_registry_domain
  cr_public_domain         = local.cr_registry_public_domain
  cr_image_registry        = local.cr_image_registry
  cr_public_image_registry = var.enable_alicloud_cr ? "${local.cr_registry_public_domain}/${var.cr_namespace_name}" : ""
  cr_registry_username     = local.cr_registry_username
  cr_registry_password     = local.effective_cr_password
  create_cr_pull_secret    = var.enable_alicloud_cr && trimspace(var.image_pull_secret_name) == ""
  image_pull_secret_name   = trimspace(var.image_pull_secret_name) != "" ? trimspace(var.image_pull_secret_name) : (var.enable_alicloud_cr ? "alicloud-cr-pull-secret" : "")
  cr_auths = var.enable_alicloud_cr ? merge(
    {
      (local.cr_registry_vpc_domain) = {
        username = local.cr_registry_username
        password = local.effective_cr_password
      }
    },
    local.cr_registry_public_domain != "" && local.cr_registry_public_domain != local.cr_registry_vpc_domain ? {
      (local.cr_registry_public_domain) = {
        username = local.cr_registry_username
        password = local.effective_cr_password
      }
    } : {},
  ) : {}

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
  oidc_issuer             = var.oidc_issuer
  oidc_public_issuer      = var.oidc_public_issuer
  oidc_client_id          = var.oidc_client_id
  oidc_client_secret      = var.oidc_client_secret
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
  llm_models                  = var.llm_models
  allow_private_llm_endpoints = var.allow_private_llm_endpoints
  llm_api_key                 = var.llm_api_key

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
