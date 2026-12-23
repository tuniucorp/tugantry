resource "random_id" "cr_suffix" {
  count       = var.enable_volcengine_cr && trimspace(var.cr_registry_name) == "" ? 1 : 0
  byte_length = 2
}

resource "random_password" "cr_registry" {
  count            = var.enable_volcengine_cr && trimspace(var.cr_registry_password) == "" ? 1 : 0
  length           = 20
  special          = true
  override_special = "@#%^*()-_=+"
  min_upper        = 2
  min_lower        = 2
  min_numeric      = 2
  min_special      = 2
}

locals {
  effective_cr_prefix = trimsuffix(substr(var.name_prefix, 0, min(length(var.name_prefix), 22)), "-")
  effective_cr_registry_name = var.enable_volcengine_cr ? (
    trimspace(var.cr_registry_name) != "" ? trimspace(var.cr_registry_name) : "${local.effective_cr_prefix}-cr-${random_id.cr_suffix[0].hex}"
  ) : ""

  effective_cr_password = var.enable_volcengine_cr ? (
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
  cr_repositories_effective     = var.enable_volcengine_cr && var.cr_create_repositories ? toset(concat(local.cr_default_repositories, local.worker_repositories, local.connector_repositories, var.cr_additional_repositories)) : toset([])
  cr_public_acl_cidrs_effective = var.enable_volcengine_cr && var.cr_registry_type == "Enterprise" && var.cr_public_endpoint_enabled ? toset(var.cr_public_endpoint_acl_cidrs) : toset([])

  cr_registry_domain = var.enable_volcengine_cr ? coalesce(
    try([for d in try(volcengine_cr_registry.this[0].domains, []) : d.domain if lower(try(d.type, "")) == "vpc"][0], ""),
    try([for d in try(volcengine_cr_registry.this[0].domains, []) : d.domain if lower(try(d.type, "")) == "default"][0], ""),
    try(volcengine_cr_registry.this[0].domains[0].domain, ""),
    "${local.effective_cr_registry_name}-${var.region}.cr.volces.com",
  ) : ""

  cr_image_registry = var.enable_volcengine_cr ? "${local.cr_registry_domain}/${var.cr_namespace_name}" : ""
  cr_registry_username = (
    var.enable_volcengine_cr && try(volcengine_cr_registry.this[0].username, null) != null
    ? volcengine_cr_registry.this[0].username
    : ""
  )
}

resource "volcengine_cr_registry" "this" {
  count = var.enable_volcengine_cr ? 1 : 0

  name               = local.effective_cr_registry_name
  type               = var.cr_registry_type
  project            = var.project_name
  password           = local.effective_cr_password
  delete_immediately = !var.delete_protection_enabled

  dynamic "resource_tags" {
    for_each = local.common_tags
    content {
      key   = resource_tags.key
      value = resource_tags.value
    }
  }
}

resource "volcengine_cr_vpc_endpoint" "this" {
  count = var.enable_volcengine_cr && var.cr_registry_type == "Enterprise" ? 1 : 0

  registry = volcengine_cr_registry.this[0].name

  vpcs {
    vpc_id    = volcengine_vpc.this.id
    subnet_id = local.private_subnet_ids[0]
  }
}

resource "volcengine_cr_endpoint" "this" {
  count = var.enable_volcengine_cr && var.cr_registry_type == "Enterprise" ? 1 : 0

  registry = volcengine_cr_registry.this[0].name
  enabled  = var.cr_public_endpoint_enabled
}

resource "volcengine_cr_endpoint_acl_policy" "public" {
  for_each = local.cr_public_acl_cidrs_effective

  registry    = volcengine_cr_registry.this[0].name
  type        = "Public"
  entry       = each.value
  description = "TuGantry Terraform-managed public CR access from ${each.value}"

  depends_on = [volcengine_cr_endpoint.this]
}

resource "volcengine_cr_namespace" "this" {
  count = var.enable_volcengine_cr ? 1 : 0

  registry                        = volcengine_cr_registry.this[0].name
  name                            = var.cr_namespace_name
  project                         = var.project_name
  repository_default_access_level = "Private"
}

resource "volcengine_cr_repository" "platform" {
  for_each = local.cr_repositories_effective

  registry     = volcengine_cr_registry.this[0].name
  namespace    = volcengine_cr_namespace.this[0].name
  name         = each.value
  access_level = "Private"
  description  = "TuGantry container image repository: ${each.value}"
}
