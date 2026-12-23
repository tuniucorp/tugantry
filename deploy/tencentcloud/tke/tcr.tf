resource "random_id" "tcr_suffix" {
  count       = var.enable_managed_cr ? 1 : 0
  byte_length = 3
}

locals {
  tcr_prefix_clean  = lower(replace(var.name_prefix, "/[^a-z0-9]/", ""))
  tcr_prefix_safe   = local.tcr_prefix_clean != "" ? local.tcr_prefix_clean : "tugantry"
  tcr_default_name  = "${substr(local.tcr_prefix_safe, 0, min(length(local.tcr_prefix_safe), 20))}${try(random_id.tcr_suffix[0].hex, "000000")}"
  tcr_instance_name = var.enable_managed_cr ? (var.cr_instance_name != "" ? var.cr_instance_name : local.tcr_default_name) : ""

  cr_registry_domain = var.enable_managed_cr ? (
    try(tencentcloud_tcr_instance.this[0].public_domain, "") != "" ? tencentcloud_tcr_instance.this[0].public_domain : "${local.tcr_instance_name}.tencentcloudcr.com"
  ) : ""

  cr_image_registry = (
    var.enable_managed_cr && var.image_registry == "ghcr.io/tugantry"
  ) ? "${local.cr_registry_domain}/${var.cr_namespace_name}" : var.image_registry

  use_cr_pull_secret = var.enable_managed_cr && var.cr_create_pull_secret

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

  connector_repositories = compact([
    var.enable_connector_downloads ? "tugantry-connector-downloads" : "",
    var.enable_android_downloads ? "tugantry-android-downloads" : "",
  ])
}

resource "tencentcloud_tcr_instance" "this" {
  count = var.enable_managed_cr ? 1 : 0

  name                  = local.tcr_instance_name
  instance_type         = var.cr_instance_type
  registry_charge_type  = 1
  deletion_protection   = var.delete_protection_enabled
  delete_bucket         = !var.delete_protection_enabled
  open_public_operation = var.cr_public_endpoint_enabled
  tags                  = var.tags

  dynamic "security_policy" {
    for_each = var.cr_public_endpoint_enabled && length(var.cr_public_access_cidrs) > 0 ? distinct(concat(
      var.cr_public_access_cidrs,
      ["${tencentcloud_eip.nat.public_ip}/32"],
    )) : []
    content {
      cidr_block  = security_policy.value
      description = "Authorized TuGantry TCR public push/pull CIDR"
    }
  }
}

resource "tencentcloud_tcr_vpc_attachment" "this" {
  count = var.enable_managed_cr ? 1 : 0

  instance_id              = tencentcloud_tcr_instance.this[0].id
  vpc_id                   = tencentcloud_vpc.this.id
  subnet_id                = local.private_subnet_ids[0]
  enable_vpc_domain_dns    = var.cr_enable_vpc_domain_dns
  enable_public_domain_dns = false
}

resource "tencentcloud_tcr_namespace" "this" {
  count = var.enable_managed_cr ? 1 : 0

  instance_id = tencentcloud_tcr_instance.this[0].id
  name        = var.cr_namespace_name
  is_public   = false
}

resource "tencentcloud_tcr_repository" "images" {
  for_each = var.enable_managed_cr ? toset(concat(var.cr_repositories, local.worker_repositories, local.connector_repositories, var.cr_additional_repositories)) : toset([])

  instance_id    = tencentcloud_tcr_instance.this[0].id
  namespace_name = tencentcloud_tcr_namespace.this[0].name
  name           = each.value
  brief_desc     = "TuGantry container image ${each.value}"
  description    = "TuGantry container image ${each.value}"
  force_delete   = !var.delete_protection_enabled
}

resource "tencentcloud_tcr_token" "this" {
  count = var.enable_managed_cr ? 1 : 0

  instance_id = tencentcloud_tcr_instance.this[0].id
  enable      = true
  description = "TuGantry OpenTofu-managed TKE image pull token"
}
