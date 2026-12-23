data "alicloud_caller_identity" "current" {}

resource "random_id" "cr_suffix" {
  count       = var.enable_alicloud_cr && trimspace(var.cr_instance_name) == "" ? 1 : 0
  byte_length = 2
}

resource "random_password" "cr_registry" {
  count            = var.enable_alicloud_cr && trimspace(var.cr_registry_password) == "" ? 1 : 0
  length           = 20
  special          = true
  override_special = "@#%^*()-_=+"
  min_upper        = 2
  min_lower        = 2
  min_numeric      = 2
  min_special      = 2
}

locals {
  cr_name_clean       = lower(replace(var.name_prefix, "/[^a-z0-9-]/", "-"))
  effective_cr_prefix = trimsuffix(substr(local.cr_name_clean, 0, min(length(local.cr_name_clean), 22)), "-")
  effective_cr_instance_name = var.enable_alicloud_cr ? (
    trimspace(var.cr_instance_name) != "" ? trimspace(var.cr_instance_name) : "${local.effective_cr_prefix}-cr-${random_id.cr_suffix[0].hex}"
  ) : ""

  effective_cr_password = var.enable_alicloud_cr ? (
    trimspace(var.cr_registry_password) != "" ? trimspace(var.cr_registry_password) : random_password.cr_registry[0].result
  ) : ""

  cr_default_repositories = [
    "tugantry-backend",
    "tugantry-frontend",
    "tugantry-runtime-pi",
    "tugantry-runtime-codex",
    "tugantry-browser",
    "tugantry-keycloak",
  ]
  worker_repositories = var.enable_workers ? [
    "tugantry-markitdown-worker",
    "tugantry-chart-worker",
    "tugantry-media-worker",
    "tugantry-ocr-adapter",
    "tugantry-qichacha-worker",
    "tugantry-gcx-worker",
    "tugantry-video-index-worker",
    "tugantry-xiaohongshu-worker",
  ] : []
  connector_repositories        = compact([var.enable_connector_downloads ? "tugantry-connector-downloads" : "", var.enable_android_downloads ? "tugantry-android-downloads" : ""])
  cr_repositories_effective     = var.enable_alicloud_cr && var.cr_create_repositories ? toset(concat(local.cr_default_repositories, local.worker_repositories, local.connector_repositories, var.cr_additional_repositories)) : toset([])
  cr_public_acl_cidrs_effective = var.enable_alicloud_cr && var.cr_public_endpoint_enabled ? toset(var.cr_public_endpoint_acl_cidrs) : toset([])

  cr_vpc_endpoint = var.enable_alicloud_cr ? try([
    for ep in try(alicloud_cr_ee_instance.this[0].instance_endpoints, []) : ep
    if lower(try(ep.endpoint_type, "")) == "vpc"
  ][0], null) : null

  cr_internet_endpoint = var.enable_alicloud_cr ? try([
    for ep in try(alicloud_cr_ee_instance.this[0].instance_endpoints, []) : ep
    if lower(try(ep.endpoint_type, "")) == "internet"
  ][0], null) : null

  cr_registry_vpc_domain = var.enable_alicloud_cr ? coalesce(
    try([for d in try(local.cr_vpc_endpoint.domains, []) : d.domain if lower(try(d.type, "")) == "vpc"][0], ""),
    try(local.cr_vpc_endpoint.domains[0].domain, ""),
    "${local.effective_cr_instance_name}-registry-vpc.${var.region}.cr.aliyuncs.com",
  ) : ""

  cr_registry_public_domain = var.enable_alicloud_cr ? coalesce(
    try([for d in try(local.cr_internet_endpoint.domains, []) : d.domain if lower(try(d.type, "")) == "internet"][0], ""),
    try(local.cr_internet_endpoint.domains[0].domain, ""),
    "${local.effective_cr_instance_name}-registry.${var.region}.cr.aliyuncs.com",
  ) : ""

  cr_registry_domain = local.cr_registry_vpc_domain
  cr_image_registry  = var.enable_alicloud_cr ? "${local.cr_registry_domain}/${var.cr_namespace_name}" : ""

  caller_ram_parts      = split(":user/", data.alicloud_caller_identity.current.arn)
  inferred_ram_username = length(local.caller_ram_parts) == 2 ? "${local.caller_ram_parts[1]}@${data.alicloud_caller_identity.current.account_id}" : data.alicloud_caller_identity.current.account_id
  cr_registry_username = var.enable_alicloud_cr ? (
    trimspace(var.cr_registry_username) != "" ? trimspace(var.cr_registry_username) : local.inferred_ram_username
  ) : ""
}

resource "alicloud_cr_ee_instance" "this" {
  count = var.enable_alicloud_cr ? 1 : 0

  instance_name  = local.effective_cr_instance_name
  instance_type  = var.cr_instance_type
  payment_type   = var.cr_payment_type
  period         = var.cr_payment_type == "Subscription" ? var.cr_subscription_period_months : null
  renewal_status = var.cr_payment_type == "Subscription" ? "ManualRenewal" : null
  password       = local.effective_cr_password
  image_scanner  = var.cr_instance_type == "Economy" ? "DISABLE" : "ACR"
  tags           = local.common_tags
}

resource "alicloud_cr_vpc_endpoint_linked_vpc" "this" {
  count = var.enable_alicloud_cr ? 1 : 0

  instance_id                      = alicloud_cr_ee_instance.this[0].id
  vpc_id                           = alicloud_vpc.this.id
  vswitch_id                       = local.private_vswitch_ids[0]
  module_name                      = "Registry"
  enable_create_dns_record_in_pvzt = true
}

data "alicloud_cr_endpoint_acl_service" "internet" {
  count = var.enable_alicloud_cr ? 1 : 0

  instance_id   = alicloud_cr_ee_instance.this[0].id
  endpoint_type = "internet"
  enable        = var.cr_public_endpoint_enabled
  module_name   = "Registry"
}

resource "alicloud_cr_endpoint_acl_policy" "public" {
  for_each = local.cr_public_acl_cidrs_effective

  instance_id   = alicloud_cr_ee_instance.this[0].id
  endpoint_type = "internet"
  module_name   = "Registry"
  entry         = each.value
  description   = "TuGantry Terraform-managed public CR access from ${each.value}"

  depends_on = [data.alicloud_cr_endpoint_acl_service.internet]
}

resource "alicloud_cr_ee_namespace" "this" {
  count = var.enable_alicloud_cr ? 1 : 0

  instance_id        = alicloud_cr_ee_instance.this[0].id
  name               = var.cr_namespace_name
  auto_create        = false
  default_visibility = "PRIVATE"
}

resource "alicloud_cr_ee_repo" "platform" {
  for_each = local.cr_repositories_effective

  instance_id = alicloud_cr_ee_instance.this[0].id
  namespace   = alicloud_cr_ee_namespace.this[0].name
  name        = each.value
  repo_type   = "PRIVATE"
  summary     = "TuGantry container image repository: ${each.value}"
}
